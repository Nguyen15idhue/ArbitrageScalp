package probe

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/marketdata"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
	"github.com/shopspring/decimal"
)

var (
	ErrRiskStop = errors.New("risk stop")
)

type Engine struct {
	cfg     *config.Config
	mc      *mexc.Client
	bc      *binance.Client
	book    *marketdata.Book
	perp    *binance.PerpBook
	run     *journal.Run
	stats   *Stats
	sig     *signal.Monitor
	filter  Filters
	lastZ   float64
	lastZMS int64

	baseAsset      string
	startBase      decimal.Decimal
	consecutiveErr int
	lastBalanceMS  int64

	activeOrderID string
	activeSide    string
	activeQty     decimal.Decimal
}

type Filters struct {
	PriceDecimals int
	QtyStep       decimal.Decimal
	QtyDecimals   int
	MinNotional   decimal.Decimal
	MaxQuote      decimal.Decimal
}

func New(cfg *config.Config, mc *mexc.Client, bc *binance.Client, book *marketdata.Book, run *journal.Run) *Engine {
	s := NewStats(run.ID, cfg.Symbol, cfg.Mode, cfg.DryRun, time.Now().UnixMilli())
	s.PriceFraction = cfg.PriceFraction
	s.PriceOffsetTicks = cfg.PriceOffsetTicks
	s.PriceRandom = cfg.PriceRandom
	return &Engine{
		cfg: cfg, mc: mc, bc: bc, book: book, perp: binance.NewPerpBook(), run: run,
		stats: s,
	}
}

func (e *Engine) Stats() *Stats { return e.stats }

func (e *Engine) Run(ctx context.Context) error {
	if err := e.preflight(ctx); err != nil {
		_ = e.run.AppendEvent("error", "preflight_failed", err.Error(), nil)
		return err
	}
	defer e.cleanup()

	wsCtx, wsCancel := context.WithCancel(ctx)
	defer wsCancel()
	go func() {
		_ = mexc.RunWS(wsCtx, mexc.WSOptions{
			URL:    e.cfg.MEXCWSURL,
			Symbol: e.cfg.Symbol,
			OnBook: func(bt mexc.WSBookTicker) {
				e.book.Update(marketdata.Tick{
					TimeMS: time.Now().UnixMilli(),
					Bid:    bt.BidPrice, Ask: bt.AskPrice,
					BidQty: bt.BidQuantity, AskQty: bt.AskQuantity,
				})
			},
			OnEvent: func(level, event, msg string, fields map[string]any) {
				_ = e.run.AppendEvent(level, event, msg, fields)
			},
		})
	}()
	go func() {
		_ = binance.RunPerpWS(wsCtx, e.cfg.BinanceWSURL, e.cfg.Symbol, e.perp,
			func(level, event, msg string, fields map[string]any) {
				_ = e.run.AppendEvent(level, event, msg, fields)
			})
	}()

	// Wait for the first book tick.
	deadline := time.Now().Add(15 * time.Second)
	for e.book.LastUpdateMS() == 0 {
		if time.Now().After(deadline) {
			return fmt.Errorf("không nhận được bookTicker sau 15s")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		time.Sleep(100 * time.Millisecond)
	}

	perpDeadline := time.Now().Add(10 * time.Second)
	for e.perp.LastUpdateMS() == 0 && time.Now().Before(perpDeadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		time.Sleep(100 * time.Millisecond)
	}

	if e.cfg.Mode == "signal" || e.cfg.RecordSignal {
		sig, err := signal.New(ctx, e.mc, e.bc, e.cfg.Symbol)
		if err != nil {
			if e.cfg.Mode == "signal" {
				return fmt.Errorf("signal init: %w", err)
			}
			_ = e.run.AppendEvent("warn", "signal_init_error", err.Error(), nil)
		} else {
			e.sig = sig
			med, sd := sig.Params()
			_ = e.run.AppendEvent("info", "signal_ready", "Đã tính median/sigma basis 24h", map[string]any{
				"median": med, "sigma": sd,
			})
		}
	}

	tracker := NewTracker(e.cfg, e.book, e.perp, e.run, e.stats)
	trackerCtx, trackerCancel := context.WithCancel(ctx)
	defer trackerCancel()
	go tracker.Run(trackerCtx)

	next := time.Now()
	placed := 0
	attempts := 0
	for placed < e.cfg.MaxCount {
		if ctx.Err() != nil {
			break
		}
		if e.stopRequested() {
			_ = e.run.AppendEvent("warn", "stop_file", "Phát hiện file STOP, dừng probe", nil)
			break
		}
		if attempts > e.maxAttempts() {
			return fmt.Errorf("vượt quá số lần thử (%d) mà chưa đủ probe", attempts)
		}
		if d := time.Until(next); d > 0 {
			if !sleepCtx(ctx, d) {
				break
			}
		}
		attempts++

		if e.sig != nil {
			nowZ := time.Now().UnixMilli()
			if e.cfg.Mode == "signal" || nowZ-e.lastZMS > 5000 {
				z, err := e.sig.Z(ctx)
				if err != nil {
					e.stats.MarkError(err.Error())
					_ = e.run.AppendEvent("warn", "signal_error", err.Error(), nil)
					if e.cfg.Mode == "signal" {
						next = time.Now().Add(time.Second)
						continue
					}
				} else {
					e.lastZ = z
					e.lastZMS = nowZ
					e.stats.SetZ(z)
				}
			}
			if e.cfg.Mode == "signal" && e.lastZ < e.cfg.SignalZEntry {
				next = time.Now().Add(500 * time.Millisecond)
				continue
			}
		}

		bookTick, ok := e.book.Last()
		if !ok {
			next = time.Now().Add(500 * time.Millisecond)
			continue
		}
		age := time.Now().UnixMilli() - e.book.LastUpdateMS()
		if age > int64(e.cfg.StaleMS) {
			_ = e.run.AppendEvent("warn", "stale_book", "Book stale, bỏ qua probe", map[string]any{"age_ms": age})
			next = time.Now().Add(500 * time.Millisecond)
			continue
		}

		side := e.sideFor(placed)
		size := e.sizeFor(placed)
		if err := e.checkBalance(ctx, size, side); err != nil {
			return err
		}

		e.stats.MarkStarted()
		t0 := time.Now().UnixMilli()
		rec, fatal, err := e.executeProbe(ctx, placed, side, size, bookTick, t0)
		if err != nil {
			e.consecutiveErr++
			e.stats.MarkError(err.Error())
			_ = e.run.AppendEvent("error", "probe_error", err.Error(), map[string]any{
				"probe_index": placed, "side": side, "consecutive": e.consecutiveErr,
			})
			if fatal || e.consecutiveErr >= 3 {
				return fmt.Errorf("3 lỗi liên tiếp hoặc lỗi nghiêm trọng: %w", err)
			}
			next = time.Now().Add(time.Duration(e.cfg.IntervalMS) * time.Millisecond)
			continue
		}
		e.consecutiveErr = 0
		tracker.Add(rec, t0)
		placed++
		next = time.Now().Add(time.Duration(e.cfg.IntervalMS) * time.Millisecond)
	}

	// Wait for the 60s marks of the last probes. On interrupt, don't block cleanup.
	waitDur := 70 * time.Second
	if ctx.Err() != nil {
		waitDur = 3 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), waitDur)
	defer cancel()
	tracker.Wait(waitCtx)
	trackerCancel()
	_ = e.run.AppendEvent("info", "run_finished", "Kết thúc probe", map[string]any{
		"placed": placed, "fills": e.stats.FillCount(),
	})
	return nil
}

func (e *Engine) preflight(ctx context.Context) error {
	info, err := e.mc.APIKeyInfo(ctx, e.cfg.MEXCAPIKey)
	if err != nil {
		return fmt.Errorf("apiKeyInfo: %w", err)
	}
	if strings.Contains(info.Permissions, "SPOT_WITHDRAW") {
		return fmt.Errorf("API key có quyền rút tiền, dừng")
	}
	fee, err := e.mc.TradeFee(ctx, e.cfg.Symbol)
	if err != nil {
		return fmt.Errorf("tradeFee: %w", err)
	}
	if fee.MakerCommission.GreaterThan(decimal.Zero) {
		return fmt.Errorf("maker fee = %s > 0, dừng để tính lại ngân sách", fee.MakerCommission)
	}

	ei, err := e.mc.ExchangeInfo(ctx, e.cfg.Symbol)
	if err != nil || len(ei.Symbols) == 0 {
		return fmt.Errorf("exchangeInfo %s: %w", e.cfg.Symbol, err)
	}
	si := ei.Symbols[0]
	e.baseAsset = si.BaseAsset
	priceDec := si.QuotePrecision
	if priceDec <= 0 {
		priceDec = si.QuoteAssetPrecision
	}
	if priceDec <= 0 {
		priceDec = 2
	}
	step, _ := decimal.NewFromString(si.BaseSizePrecision)
	if step.LessThanOrEqual(decimal.Zero) {
		if si.BaseAssetPrecision > 0 && si.BaseAssetPrecision <= 8 {
			step = decimal.New(1, -int32(si.BaseAssetPrecision))
		} else {
			step, _ = decimal.NewFromString("0.000001")
		}
	}
	qtyDec := decimalsOf(step)
	if si.BaseAssetPrecision > 0 && qtyDec > si.BaseAssetPrecision {
		qtyDec = si.BaseAssetPrecision
	}
	maxQuote, _ := decimal.NewFromString(si.MaxQuoteAmount)
	e.filter = Filters{
		PriceDecimals: priceDec,
		QtyStep:       step,
		QtyDecimals:   qtyDec,
		MinNotional:   decimal.NewFromInt(5),
		MaxQuote:      maxQuote,
	}
	_ = e.run.AppendEvent("info", "preflight_ok", "Preflight đạt", map[string]any{
		"symbol": e.cfg.Symbol, "maker_fee": fee.MakerCommission.String(),
		"taker_fee": fee.TakerCommission.String(), "base_asset": si.BaseAsset,
		"price_decimals": e.filter.PriceDecimals, "qty_step": step.String(),
		"min_notional": e.filter.MinNotional.String(), "dry_run": e.cfg.DryRun,
	})
	acc, err := e.mc.Account(ctx)
	if err != nil {
		return fmt.Errorf("account: %w", err)
	}
	e.startBase = acc.Free(e.baseAsset)
	side := e.cfg.SideMode
	if side == "alternate" {
		side = "BUY"
	}
	return e.checkBalance(ctx, e.cfg.SizeUSDT, side)
}

func (e *Engine) checkBalance(ctx context.Context, size decimal.Decimal, side string) error {
	now := time.Now().UnixMilli()
	if now-e.lastBalanceMS < 10_000 {
		return nil
	}
	acc, err := e.mc.Account(ctx)
	if err != nil {
		return fmt.Errorf("account: %w", err)
	}
	e.lastBalanceMS = now
	if side == "SELL" {
		free := acc.Free(e.baseAsset)
		bt, err := e.mc.BookTicker(ctx, e.cfg.Symbol)
		if err != nil {
			return fmt.Errorf("book: %w", err)
		}
		mid := bt.BidPrice.Add(bt.AskPrice).Div(decimal.NewFromInt(2))
		_ = e.run.AppendEvent("info", "balance_base", "Số dư base", map[string]any{
			"asset": e.baseAsset, "free": free.String(), "value_usdt": free.Mul(mid).String(),
		})
		if free.Mul(mid).LessThan(size.Add(decimal.NewFromInt(2))) {
			return fmt.Errorf("%s free %s (~%s USDT) < size %s", e.baseAsset, free, free.Mul(mid), size)
		}
		return nil
	}
	free := acc.Free("USDT")
	_ = e.run.AppendEvent("info", "balance", "Số dư USDT", map[string]any{"free": free.String()})
	if free.LessThan(size.Add(decimal.NewFromInt(2))) {
		return fmt.Errorf("USDT free %s < size %s + đệm", free, size)
	}
	return nil
}

func (e *Engine) stopRequested() bool {
	_, err := os.Stat(e.cfg.KillFile)
	return err == nil
}

func (e *Engine) maxAttempts() int {
	if e.cfg.Mode == "signal" {
		return e.cfg.MaxCount * 2000
	}
	return e.cfg.MaxCount * 200
}

func (e *Engine) sideFor(i int) string {
	switch e.cfg.SideMode {
	case "buy":
		return "BUY"
	case "sell":
		return "SELL"
	default:
		if i%2 == 0 {
			return "BUY"
		}
		return "SELL"
	}
}

func (e *Engine) sizeFor(i int) decimal.Decimal {
	if e.cfg.Mode != "size-ladder" || len(e.cfg.SizeLadder) == 0 {
		return e.cfg.SizeUSDT
	}
	return e.cfg.SizeLadder[i%len(e.cfg.SizeLadder)]
}

func (e *Engine) executeProbe(ctx context.Context, idx int, side string, size decimal.Decimal,
	bt marketdata.Tick, t0 int64) (journal.ProbeRecord, bool, error) {

	mid := bt.Mid()
	price := bt.Bid
	if side == "SELL" {
		price = bt.Ask
	}
	fracF := e.cfg.PriceFraction
	if e.cfg.PriceRandom {
		fracF = rand.Float64() * 0.95
	}
	if fracF > 0 {
		frac := decimal.NewFromFloat(fracF)
		tick := decimal.New(1, -int32(e.filter.PriceDecimals))
		spread := bt.Ask.Sub(bt.Bid)
		if side == "BUY" {
			price = bt.Bid.Add(spread.Mul(frac))
			if price.GreaterThanOrEqual(bt.Ask) {
				price = bt.Ask.Sub(tick)
			}
		} else {
			price = bt.Ask.Sub(spread.Mul(frac))
			if price.LessThanOrEqual(bt.Bid) {
				price = bt.Bid.Add(tick)
			}
		}
	}
	price = price.Truncate(int32(e.filter.PriceDecimals))
	if price.LessThanOrEqual(decimal.Zero) {
		return journal.ProbeRecord{}, false, fmt.Errorf("giá không hợp lệ")
	}
	if e.cfg.PriceOffsetTicks > 0 {
		tick := decimal.New(1, -int32(e.filter.PriceDecimals))
		off := tick.Mul(decimal.NewFromInt(int64(e.cfg.PriceOffsetTicks)))
		if side == "BUY" {
			if p := price.Add(off); p.LessThan(bt.Ask) {
				price = p
			}
		} else {
			if p := price.Sub(off); p.GreaterThan(bt.Bid) {
				price = p
			}
		}
	}
	qty := size.Div(price)
	qty = qty.Div(e.filter.QtyStep).Ceil().Mul(e.filter.QtyStep)
	notional := qty.Mul(price)
	if notional.LessThan(e.filter.MinNotional) {
		return journal.ProbeRecord{}, false, fmt.Errorf("notional %s < minNotional %s", notional, e.filter.MinNotional)
	}
	if notional.GreaterThan(e.cfg.MaxNotionalUSDT) {
		return journal.ProbeRecord{}, false, fmt.Errorf("notional %s > max %s", notional, e.cfg.MaxNotionalUSDT)
	}
	if e.filter.MaxQuote.GreaterThan(decimal.Zero) && notional.GreaterThan(e.filter.MaxQuote) {
		return journal.ProbeRecord{}, false, fmt.Errorf("notional %s > maxQuote %s", notional, e.filter.MaxQuote)
	}
	if side == "SELL" {
		free, err := e.freeBase(ctx)
		if err != nil {
			return journal.ProbeRecord{}, false, err
		}
		if free.LessThan(qty) {
			return journal.ProbeRecord{}, true, fmt.Errorf("thiếu base: free %s < qty %s", free, qty)
		}
	}

	midCopy := mid
	perpTick, hasPerp := e.perp.Snapshot()
	rec := journal.ProbeRecord{
		ProbeID: fmt.Sprintf("%s-%06d", e.run.ID, idx),
		Coin:    e.cfg.Symbol, Venue: "MEXC", Side: side, Mode: e.cfg.Mode,
		TPlace: t0, PLimit: price, Size: size,
		BookAtPlace: journal.BookSnapshot{
			Bid: bt.Bid, Ask: bt.Ask, Mid: mid, SpreadBP: bt.SpreadBP(),
			DepthTop: topNotional(bt),
		},
		MidT0:         &midCopy,
		DryRun:        e.cfg.DryRun,
		PriceFraction: fracF,
	}
	if hasPerp {
		pm := perpTick.Mid()
		rec.PerpBidT0 = perpTick.Bid
		rec.PerpAskT0 = perpTick.Ask
		rec.PerpMidT0 = pm
		if mid.GreaterThan(decimal.Zero) {
			rec.BasisT0BP, _ = pm.Sub(mid).Div(mid).Mul(decimal.NewFromInt(10000)).Float64()
		}
	}
	if e.sig != nil {
		rec.TSignal = time.Now().UnixMilli()
		rec.Z = e.lastZ
	}
	if e.cfg.DryRun {
		rec.Note = "dry-run: không gửi lệnh"
		return rec, false, nil
	}

	if orders, err := e.mc.OpenOrders(ctx, e.cfg.Symbol); err == nil {
		for _, o := range orders {
			_, _ = e.mc.CancelOrder(ctx, e.cfg.Symbol, o.OrderID, "")
		}
	}

	req := mexc.OrderRequest{
		Symbol: e.cfg.Symbol, Side: side, Type: "LIMIT_MAKER",
		Quantity:         formatDec(qty, e.filter.QtyDecimals),
		Price:            formatDec(price, e.filter.PriceDecimals),
		NewClientOrderID: fmt.Sprintf("pb-%d-%06d", time.Now().UnixNano()/1e6, idx),
	}
	order, err := e.mc.PlaceOrder(ctx, req)
	if err != nil {
		return rec, false, fmt.Errorf("place: %w", err)
	}
	if order.OrderID == "" {
		return rec, true, fmt.Errorf("place: không có orderId")
	}
	e.activeOrderID = order.OrderID
	e.activeSide = side
	e.activeQty = qty
	_ = e.run.AppendEvent("info", "order_placed", "Đã đặt LIMIT_MAKER", map[string]any{
		"order_id": order.OrderID, "side": side, "price": req.Price, "qty": req.Quantity,
	})

	fill, err := e.waitFill(ctx, order.OrderID, time.Duration(e.cfg.TimeoutMS)*time.Millisecond)
	if err != nil {
		return rec, false, err
	}
	if fill == nil {
		co, cerr := e.cancelWithRetry(ctx, order.OrderID)
		if cerr != nil {
			od, gerr := e.mc.GetOrder(ctx, e.cfg.Symbol, order.OrderID, "")
			if gerr == nil && isFilled(od) {
				fill = od
			} else {
				return rec, true, fmt.Errorf("không hủy được lệnh %s: %w", order.OrderID, cerr)
			}
		} else if isFilled(co) {
			fill = co
		} else {
			rec.TCancel = time.Now().UnixMilli()
			e.activeOrderID = ""
			e.stats.MarkCancel()
			return rec, false, nil
		}
	}

	rec.TFill = time.Now().UnixMilli()
	rec.PFill = fill.AvgPrice()
	if rec.PFill.IsZero() {
		rec.PFill = rec.PLimit
	}
	rec.QtyFill = fill.Executed()
	if rec.QtyFill.IsZero() {
		rec.QtyFill = qty
	}
	rec.IsPartial = strings.EqualFold(fill.Status, "PARTIALLY_FILLED") || rec.QtyFill.LessThan(qty)
	e.stats.MarkFill(rec.IsPartial)

	if rec.IsPartial {
		_, _ = e.cancelWithRetry(ctx, order.OrderID)
	}

	closeSide := "SELL"
	if side == "SELL" {
		closeSide = "BUY"
	}
	closeQty := rec.QtyFill
	if free, err := e.freeBase(ctx); err == nil {
		if free.LessThan(closeQty) {
			closeQty = free
		}
	} else {
		_ = e.run.AppendEvent("warn", "free_base_error", err.Error(), nil)
	}
	closeQty = floorToStep(closeQty, e.filter.QtyStep)
	refPrice := bt.Bid
	if closeSide == "BUY" {
		refPrice = bt.Ask
	}
	if closeQty.LessThanOrEqual(decimal.Zero) || closeQty.Mul(refPrice).LessThan(e.filter.MinNotional) {
		rec.Note = "close_skipped_dust"
		_ = e.run.AppendEvent("warn", "close_dust", "Fill nhỏ hơn minNotional, giữ dust để cleanup", map[string]any{
			"qty_fill": rec.QtyFill.String(), "close_qty": closeQty.String(),
		})
		e.activeOrderID = ""
		return rec, false, nil
	}

	closeIDs := []string{}
	totalExec := decimal.Zero
	totalQuote := decimal.Zero
	remaining := closeQty
	for attempt := 0; attempt < 4 && remaining.GreaterThan(decimal.Zero); attempt++ {
		if remaining.Mul(refPrice).LessThan(e.filter.MinNotional) {
			break
		}
		co, err := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
			Symbol: e.cfg.Symbol, Side: closeSide, Type: "MARKET",
			Quantity:         formatDec(remaining, e.filter.QtyDecimals),
			NewClientOrderID: fmt.Sprintf("pc-%d-%06d-%d", time.Now().UnixNano()/1e6, idx, attempt),
		})
		if err != nil {
			if attempt < 3 {
				time.Sleep(300 * time.Millisecond)
				continue
			}
			return rec, true, fmt.Errorf("đóng market thất bại: %w", err)
		}
		closeIDs = append(closeIDs, co.OrderID)
		done, werr := e.waitFilledQty(ctx, co.OrderID, remaining, 3*time.Second)
		if done == nil {
			return rec, true, fmt.Errorf("đóng market không xác nhận: %w", werr)
		}
		ex := done.Executed()
		if ex.GreaterThan(remaining) {
			ex = remaining
		}
		if ex.GreaterThan(decimal.Zero) {
			avg := done.AvgPrice()
			if avg.IsZero() {
				avg = refPrice
			}
			totalExec = totalExec.Add(ex)
			totalQuote = totalQuote.Add(avg.Mul(ex))
			rec.TClose = time.Now().UnixMilli()
			remaining = remaining.Sub(ex)
		}
		if remaining.GreaterThan(decimal.Zero) && strings.EqualFold(done.Status, "PARTIALLY_FILLED") {
			_, _ = e.cancelWithRetry(ctx, done.OrderID)
		}
		if closeSide == "SELL" {
			if free, ferr := e.freeBase(ctx); ferr == nil {
				rem := free.Sub(e.startBase)
				if rem.LessThanOrEqual(e.filter.QtyStep) {
					remaining = decimal.Zero
				} else {
					remaining = rem
				}
			}
		}
		if ex.IsZero() {
			time.Sleep(300 * time.Millisecond)
		}
	}
	if totalExec.GreaterThan(decimal.Zero) {
		rec.PClose = totalQuote.Div(totalExec)
	} else {
		rec.TClose = time.Now().UnixMilli()
		if closeSide == "SELL" {
			rec.PClose = bt.Bid
		} else {
			rec.PClose = bt.Ask
		}
	}
	rec.FeePaid = e.sumFees(ctx, append([]string{order.OrderID}, closeIDs...)...)
	if midClose, _, ok := e.book.MidAt(rec.TClose); ok {
		rec.SlippageCostUSDT = midClose.Sub(rec.PClose).Abs().Mul(totalExec)
	}
	rec.CloseCostBP = e.closeCostBP(rec, closeSide)
	if free, err := e.freeBase(ctx); err == nil {
		excess := free.Sub(e.startBase)
		if excess.GreaterThan(e.filter.QtyStep) && excess.Mul(bt.Bid).GreaterThanOrEqual(e.filter.MinNotional) {
			return rec, true, fmt.Errorf("đóng chưa hết: base free %s > start %s", free, e.startBase)
		}
	}
	e.activeOrderID = ""
	return rec, false, nil
}

func (e *Engine) waitFilledQty(ctx context.Context, orderID string, qty decimal.Decimal, timeout time.Duration) (*mexc.Order, error) {
	deadline := time.Now().Add(timeout)
	var last *mexc.Order
	var lastErr error
	for time.Now().Before(deadline) {
		if !sleepCtx(ctx, 100*time.Millisecond) {
			return nil, ctx.Err()
		}
		o, err := e.mc.GetOrder(ctx, e.cfg.Symbol, orderID, "")
		if err != nil {
			lastErr = err
			continue
		}
		last = o
		if o.Executed().GreaterThanOrEqual(qty) || strings.EqualFold(o.Status, "FILLED") {
			return o, nil
		}
		if strings.EqualFold(o.Status, "CANCELED") || strings.EqualFold(o.Status, "EXPIRED") {
			return o, nil
		}
	}
	if last != nil {
		return last, nil
	}
	return nil, lastErr
}

func (e *Engine) waitFill(ctx context.Context, orderID string, timeout time.Duration) (*mexc.Order, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if !sleepCtx(ctx, 150*time.Millisecond) {
			return nil, ctx.Err()
		}
		od, err := e.mc.GetOrder(ctx, e.cfg.Symbol, orderID, "")
		if err != nil {
			lastErr = err
			continue
		}
		if isFilled(od) || strings.EqualFold(od.Status, "CANCELED") || strings.EqualFold(od.Status, "EXPIRED") {
			if isFilled(od) {
				return od, nil
			}
			return nil, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func (e *Engine) cancelWithRetry(ctx context.Context, orderID string) (*mexc.Order, error) {
	var lastErr error
	for i := 0; i < 3; i++ {
		o, err := e.mc.CancelOrder(ctx, e.cfg.Symbol, orderID, "")
		if err == nil {
			return o, nil
		}
		lastErr = err
		if ae, ok := err.(*mexc.APIError); ok && (ae.Code == -2011 || strings.Contains(strings.ToLower(ae.Msg), "cancel")) {
			if od, gerr := e.mc.GetOrder(ctx, e.cfg.Symbol, orderID, ""); gerr == nil {
				s := strings.ToUpper(od.Status)
				if s == "CANCELED" || s == "EXPIRED" {
					return od, nil
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, lastErr
}

func (e *Engine) retryClose(ctx context.Context, qty decimal.Decimal, side string, idx int) error {
	var lastErr error
	for i := 0; i < 3; i++ {
		o, err := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
			Symbol: e.cfg.Symbol, Side: side, Type: "MARKET",
			Quantity:         formatDec(qty, e.filter.QtyDecimals),
			NewClientOrderID: fmt.Sprintf("pc-%d-%06d-%d", time.Now().UnixNano()/1e6, idx, i),
		})
		if err == nil {
			if isFilled(o) {
				return nil
			}
			co, werr := e.waitFill(ctx, o.OrderID, 2*time.Second)
			if werr == nil && co != nil && isFilled(co) {
				return nil
			}
			if werr == nil {
				lastErr = fmt.Errorf("lệnh đóng không khớp")
			} else {
				lastErr = werr
			}
			continue
		}
		lastErr = err
		time.Sleep(300 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("đóng market thất bại")
	}
	return lastErr
}

func (e *Engine) sumFees(ctx context.Context, orderIDs ...string) decimal.Decimal {
	total := decimal.Zero
	for _, oid := range orderIDs {
		if oid == "" {
			continue
		}
		trades, err := e.mc.MyTrades(ctx, e.cfg.Symbol, oid, 100)
		if err != nil {
			_ = e.run.AppendEvent("warn", "my_trades_error", err.Error(), map[string]any{"order_id": oid})
			continue
		}
		for _, t := range trades {
			fee := t.Commission
			if strings.EqualFold(t.CommissionAsset, e.baseAsset) {
				fee = fee.Mul(t.Price)
			}
			total = total.Add(fee)
		}
	}
	return total
}

func (e *Engine) closeCostBP(rec journal.ProbeRecord, closeSide string) float64 {
	mid, _, ok := e.book.MidAt(rec.TClose)
	if !ok {
		return 0
	}
	mc, _ := mid.Float64()
	pc, _ := rec.PClose.Float64()
	if mc <= 0 {
		return 0
	}
	var bp float64
	if closeSide == "SELL" {
		bp = (mc - pc) / mc * 10000
	} else {
		bp = (pc - mc) / mc * 10000
	}
	if rec.FeePaid.GreaterThan(decimal.Zero) {
		q := rec.QtyFill
		if notional := rec.PClose.Mul(q); notional.GreaterThan(decimal.Zero) {
			f, _ := rec.FeePaid.Div(notional).Mul(decimal.NewFromInt(10000)).Float64()
			bp += f
		}
	}
	return bp
}

func (e *Engine) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	orders, err := e.mc.OpenOrders(ctx, e.cfg.Symbol)
	if err != nil {
		_ = e.run.AppendEvent("warn", "cleanup_open_orders_error", err.Error(), nil)
	} else {
		for _, o := range orders {
			if _, err := e.mc.CancelOrder(ctx, e.cfg.Symbol, o.OrderID, ""); err != nil {
				_ = e.run.AppendEvent("warn", "cleanup_cancel_error", err.Error(), map[string]any{"order_id": o.OrderID})
			}
		}
	}

	if e.baseAsset == "" {
		return
	}
	if e.stats.FillCount() == 0 && e.activeOrderID == "" {
		return
	}
	acc, err := e.mc.Account(ctx)
	if err != nil {
		_ = e.run.AppendEvent("warn", "cleanup_account_error", err.Error(), nil)
		return
	}
	free := acc.Free(e.baseAsset)
	bt, err := e.mc.BookTicker(ctx, e.cfg.Symbol)
	if err != nil {
		_ = e.run.AppendEvent("error", "cleanup_no_book", err.Error(), map[string]any{"free": free.String()})
		return
	}
	if free.LessThan(e.startBase) {
		need := e.startBase.Sub(free)
		if bt.AskPrice.Mul(need).GreaterThanOrEqual(e.filter.MinNotional) {
			bo, berr := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
				Symbol: e.cfg.Symbol, Side: "BUY", Type: "MARKET",
				Quantity:         formatDec(need, e.filter.QtyDecimals),
				NewClientOrderID: fmt.Sprintf("cleanup-restore-%d", time.Now().UnixNano()/1e6),
			})
			if berr != nil {
				_ = e.run.AppendEvent("error", "cleanup_restore_failed", berr.Error(), map[string]any{"need": need.String()})
				return
			}
			_, _ = e.waitFill(ctx, bo.OrderID, 3*time.Second)
			_ = e.run.AppendEvent("warn", "cleanup_restored", "Đã mua lại base về mức ban đầu", map[string]any{
				"asset": e.baseAsset, "qty": need.String(),
			})
		}
		return
	}
	excess := free.Sub(e.startBase)
	if excess.LessThanOrEqual(decimal.Zero) {
		return
	}
	qty := excess.Div(e.filter.QtyStep).Floor().Mul(e.filter.QtyStep)
	if qty.LessThanOrEqual(decimal.Zero) {
		return
	}
	if bt.BidPrice.Mul(qty).LessThan(e.filter.MinNotional) {
		need := e.filter.MinNotional.Mul(decimal.NewFromFloat(1.15)).Sub(bt.BidPrice.Mul(qty))
		if need.GreaterThan(decimal.Zero) {
			buyQty := need.Div(bt.AskPrice).Div(e.filter.QtyStep).Ceil().Mul(e.filter.QtyStep)
			bo, berr := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
				Symbol: e.cfg.Symbol, Side: "BUY", Type: "MARKET",
				Quantity:         formatDec(buyQty, e.filter.QtyDecimals),
				NewClientOrderID: fmt.Sprintf("cleanup-topup-%d", time.Now().UnixNano()/1e6),
			})
			if berr != nil {
				_ = e.run.AppendEvent("warn", "cleanup_dust_topup_failed", berr.Error(), map[string]any{"free": free.String()})
				return
			}
			_, _ = e.waitFill(ctx, bo.OrderID, 3*time.Second)
			acc, err = e.mc.Account(ctx)
			if err != nil {
				return
			}
			free = acc.Free(e.baseAsset)
			qty = free.Sub(e.startBase)
			_ = e.run.AppendEvent("warn", "cleanup_dust_topup", "Đã mua thêm để đủ minNotional", map[string]any{
				"free": free.String(), "buy_qty": buyQty.String(),
			})
		}
	}
	if qty.LessThanOrEqual(decimal.Zero) {
		return
	}
	o, err := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
		Symbol: e.cfg.Symbol, Side: "SELL", Type: "MARKET",
		Quantity:         qty.String(),
		NewClientOrderID: fmt.Sprintf("cleanup-%d", time.Now().UnixNano()/1e6),
	})
	if err != nil {
		_ = e.run.AppendEvent("error", "cleanup_close_failed", err.Error(), map[string]any{"free": free.String()})
		return
	}
	_, _ = e.waitFill(ctx, o.OrderID, 3*time.Second)
	_ = e.run.AppendEvent("warn", "cleanup_closed", "Đã đóng base còn lại khi thoát", map[string]any{
		"asset": e.baseAsset, "qty": qty.String(),
	})
}

func isFilled(o *mexc.Order) bool {
	if o == nil {
		return false
	}
	if o.Executed().GreaterThan(decimal.Zero) {
		return true
	}
	s := strings.ToUpper(o.Status)
	return s == "FILLED" || s == "PARTIALLY_FILLED"
}

func topNotional(t marketdata.Tick) float64 {
	a := t.Bid.Mul(t.BidQty).InexactFloat64()
	b := t.Ask.Mul(t.AskQty).InexactFloat64()
	if a < b {
		return a
	}
	return b
}

func (e *Engine) freeBase(ctx context.Context) (decimal.Decimal, error) {
	acc, err := e.mc.Account(ctx)
	if err != nil {
		return decimal.Zero, err
	}
	return acc.Free(e.baseAsset), nil
}

func floorToStep(v, step decimal.Decimal) decimal.Decimal {
	return v.Div(step).Floor().Mul(step)
}

func formatDec(d decimal.Decimal, places int) string {
	return d.StringFixed(int32(places))
}

func decimalsOf(d decimal.Decimal) int {
	s := d.String()
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
