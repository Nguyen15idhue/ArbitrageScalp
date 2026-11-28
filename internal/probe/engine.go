package probe

import (
	"context"
	"errors"
	"fmt"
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
	cfg    *config.Config
	mc     *mexc.Client
	bc     *binance.Client
	book   *marketdata.Book
	run    *journal.Run
	stats  *Stats
	sig    *signal.Monitor
	filter Filters

	baseAsset      string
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
	return &Engine{
		cfg: cfg, mc: mc, bc: bc, book: book, run: run,
		stats: NewStats(run.ID, cfg.Symbol, cfg.Mode, cfg.DryRun, time.Now().UnixMilli()),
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

	if e.cfg.Mode == "signal" {
		sig, err := signal.New(ctx, e.mc, e.bc, e.cfg.Symbol)
		if err != nil {
			return fmt.Errorf("signal init: %w", err)
		}
		e.sig = sig
		med, sd := sig.Params()
		_ = e.run.AppendEvent("info", "signal_ready", "Đã tính median/sigma basis 24h", map[string]any{
			"median": med, "sigma": sd,
		})
	}

	tracker := NewTracker(e.cfg, e.book, e.run, e.stats)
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
		if attempts > e.cfg.MaxCount*200 {
			return fmt.Errorf("vượt quá số lần thử (%d) mà chưa đủ probe", attempts)
		}
		if d := time.Until(next); d > 0 {
			if !sleepCtx(ctx, d) {
				break
			}
		}
		attempts++

		if e.cfg.Mode == "signal" {
			z, err := e.sig.Z(ctx)
			if err != nil {
				e.stats.MarkError(err.Error())
				_ = e.run.AppendEvent("warn", "signal_error", err.Error(), nil)
				next = time.Now().Add(time.Second)
				continue
			}
			e.stats.SetZ(z)
			if z < e.cfg.SignalZEntry {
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
		if err := e.checkBalance(ctx, size); err != nil {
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
		step, _ = decimal.NewFromString("0.000001")
	}
	maxQuote, _ := decimal.NewFromString(si.MaxQuoteAmount)
	e.filter = Filters{
		PriceDecimals: priceDec,
		QtyStep:       step,
		QtyDecimals:   decimalsOf(step),
		MinNotional:   decimal.NewFromInt(5),
		MaxQuote:      maxQuote,
	}
	_ = e.run.AppendEvent("info", "preflight_ok", "Preflight đạt", map[string]any{
		"symbol": e.cfg.Symbol, "maker_fee": fee.MakerCommission.String(),
		"taker_fee": fee.TakerCommission.String(), "base_asset": si.BaseAsset,
		"price_decimals": e.filter.PriceDecimals, "qty_step": step.String(),
		"min_notional": e.filter.MinNotional.String(), "dry_run": e.cfg.DryRun,
	})
	return e.checkBalance(ctx, e.cfg.SizeUSDT)
}

func (e *Engine) checkBalance(ctx context.Context, size decimal.Decimal) error {
	now := time.Now().UnixMilli()
	if now-e.lastBalanceMS < 10_000 {
		return nil
	}
	acc, err := e.mc.Account(ctx)
	if err != nil {
		return fmt.Errorf("account: %w", err)
	}
	free := acc.Free("USDT")
	e.lastBalanceMS = now
	_ = e.run.AppendEvent("info", "balance", "Số dư USDT", map[string]any{"free": free.String()})
	if free.LessThan(size.Add(decimal.NewFromInt(1))) {
		return fmt.Errorf("USDT free %s < size %s + đệm", free, size)
	}
	return nil
}

func (e *Engine) stopRequested() bool {
	_, err := os.Stat(e.cfg.KillFile)
	return err == nil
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
	price = price.Truncate(int32(e.filter.PriceDecimals))
	if price.LessThanOrEqual(decimal.Zero) {
		return journal.ProbeRecord{}, false, fmt.Errorf("giá không hợp lệ")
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

	midCopy := mid
	rec := journal.ProbeRecord{
		ProbeID: fmt.Sprintf("%s-%06d", e.run.ID, idx),
		Coin:    e.cfg.Symbol, Venue: "MEXC", Side: side, Mode: e.cfg.Mode,
		TPlace: t0, PLimit: price, Size: size,
		BookAtPlace: journal.BookSnapshot{
			Bid: bt.Bid, Ask: bt.Ask, Mid: mid, SpreadBP: bt.SpreadBP(),
			DepthTop: topNotional(bt),
		},
		MidT0:  &midCopy,
		DryRun: e.cfg.DryRun,
	}
	if e.cfg.Mode == "signal" {
		rec.TSignal = time.Now().UnixMilli()
		rec.Z = e.stats.Snapshot()["signal_z"].(float64)
	}
	if e.cfg.DryRun {
		rec.Note = "dry-run: không gửi lệnh"
		return rec, false, nil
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
	closeOrder, err := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
		Symbol: e.cfg.Symbol, Side: closeSide, Type: "MARKET",
		Quantity:         formatDec(rec.QtyFill, e.filter.QtyDecimals),
		NewClientOrderID: fmt.Sprintf("pc-%d-%06d", time.Now().UnixNano()/1e6, idx),
	})
	if err != nil {
		if cerr := e.retryClose(ctx, rec.QtyFill, closeSide, idx); cerr != nil {
			return rec, true, fmt.Errorf("đóng market thất bại: %w", cerr)
		}
		closeOrder = nil
	}
	if closeOrder != nil {
		if !isFilled(closeOrder) {
			co, err := e.waitFill(ctx, closeOrder.OrderID, 2*time.Second)
			if err != nil || co == nil {
				if cerr := e.retryClose(ctx, rec.QtyFill, closeSide, idx); cerr != nil {
					return rec, true, fmt.Errorf("đóng market không xác nhận: %w", cerr)
				}
			} else {
				closeOrder = co
			}
		}
	}
	if closeOrder != nil {
		rec.TClose = time.Now().UnixMilli()
		rec.PClose = closeOrder.AvgPrice()
		if rec.PClose.IsZero() {
			if closeSide == "SELL" {
				rec.PClose = bt.Bid
			} else {
				rec.PClose = bt.Ask
			}
		}
	} else {
		rec.TClose = time.Now().UnixMilli()
		rec.PClose = bt.Ask
		if closeSide == "SELL" {
			rec.PClose = bt.Bid
		}
	}
	rec.FeePaid = e.sumFees(ctx, order.OrderID)
	if midClose, _, ok := e.book.MidAt(rec.TClose); ok {
		rec.SlippageCostUSDT = midClose.Sub(rec.PClose).Abs().Mul(rec.QtyFill)
	}
	rec.CloseCostBP = e.closeCostBP(rec, closeSide)
	e.activeOrderID = ""
	return rec, false, nil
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
			if werr == nil && co != nil {
				return nil
			}
			lastErr = werr
			continue
		}
		lastErr = err
		time.Sleep(300 * time.Millisecond)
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
	if free.LessThanOrEqual(decimal.Zero) {
		return
	}
	qty := free.Div(e.filter.QtyStep).Floor().Mul(e.filter.QtyStep)
	if qty.LessThanOrEqual(decimal.Zero) {
		return
	}
	bt, err := e.mc.BookTicker(ctx, e.cfg.Symbol)
	if err != nil {
		_ = e.run.AppendEvent("error", "cleanup_no_book", err.Error(), map[string]any{"free": free.String()})
		return
	}
	if bt.BidPrice.Mul(qty).LessThan(e.filter.MinNotional) {
		_ = e.run.AppendEvent("warn", "cleanup_dust", "Bỏ qua số dư base nhỏ hơn minNotional", map[string]any{"free": free.String()})
		return
	}
	o, err := e.mc.PlaceOrder(ctx, mexc.OrderRequest{
		Symbol: e.cfg.Symbol, Side: "SELL", Type: "MARKET",
		Quantity:         formatDec(qty, e.filter.QtyDecimals),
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
