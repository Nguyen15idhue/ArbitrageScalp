package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	osSignal "os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/probe"
	sigpkg "github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/web"
	"github.com/shopspring/decimal"
)

func main() {
	symbol := flag.String("symbol", "ENAUSDT", "coin")
	size := flag.String("size", "5", "notional USDT")
	count := flag.Int("count", 20, "số fill cần đo")
	minutes := flag.Int("minutes", 480, "giới hạn thời gian")
	dry := flag.Bool("dry-run", false, "chỉ log, không đặt lệnh")
	flag.Parse()

	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	cfg.Symbol = *symbol
	cfg.Mode = "perp-markout"
	sz, _ := decimal.NewFromString(*size)
	if sz.LessThan(decimal.NewFromInt(5)) {
		fail("size >= 5")
	}
	if cfg.BinanceAPIKey == "" || cfg.BinanceSecret == "" {
		fail("thiếu Binance key")
	}

	ctx, stop := osSignal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *minutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*minutes)*time.Minute)
		defer cancel()
	}

	btc := binance.NewTradeClient(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceSecret, cfg.BinanceRecvWindow)
	off, err := btc.SyncClock(ctx)
	if err != nil {
		fail("binance clock: " + err.Error())
	}
	mc := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	bc := binance.NewClient("https://fapi.binance.com")
	sig, err := sigpkg.New(ctx, mc, bc, *symbol)
	if err != nil {
		fail("signal: " + err.Error())
	}

	ei, err := btc.ExchangeInfo(ctx, *symbol)
	if err != nil {
		fail("exchangeInfo: " + err.Error())
	}
	si := findSymbol(ei, *symbol)
	if si == nil {
		fail("không thấy symbol")
	}
	step := decimal.NewFromInt(1)
	minNotional := decimal.NewFromInt(5)
	for _, f := range si.Filters {
		switch f.FilterType {
		case "LOT_SIZE":
			step, _ = decimal.NewFromString(f.StepSize)
		case "MIN_NOTIONAL":
			minNotional, _ = decimal.NewFromString(f.Notional)
		}
	}
	if *dry {
		fmt.Println("DRY-RUN: không đặt lệnh")
	}
	if err := btc.SetLeverage(ctx, *symbol, 1); err != nil {
		fmt.Println("CẢNH BÁO leverage:", err)
	}

	run, err := journal.NewRun(cfg.DataDir, cfg)
	if err != nil {
		fail("journal: " + err.Error())
	}
	defer run.Close()
	stats := probe.NewStats(run.ID, *symbol, "perp-markout", *dry, time.Now().UnixMilli())
	stats.PriceFraction = 0
	stats.PriceOffsetTicks = 0
	webSrv, err := web.Start(ctx, cfg.WebAddr, stats)
	if err != nil {
		fmt.Println("CẢNH BÁO web:", err)
	} else {
		defer webSrv.Close()
		fmt.Println("Monitor:", "http://localhost"+cfg.WebAddr)
	}

	fmt.Printf("Phase 0.5 | %s | size=%s | count=%d | clock=%+dms\n", *symbol, sz, *count, off)
	fills := 0
	attempts := 0
	for fills < *count {
		if ctx.Err() != nil {
			break
		}
		z, err := sig.Z(ctx)
		if err != nil {
			stats.MarkError(err.Error())
			time.Sleep(2 * time.Second)
			continue
		}
		stats.SetZ(z)
		if z < cfg.SignalZEntry {
			time.Sleep(2 * time.Second)
			continue
		}
		attempts++
		stats.MarkStarted()
		book, err := btc.BookTicker(ctx, *symbol)
		if err != nil {
			stats.MarkError(err.Error())
			time.Sleep(2 * time.Second)
			continue
		}
		price := book.AskPrice
		qty := ceilStep(sz.Div(price), step)
		if qty.Mul(price).LessThan(minNotional) {
			qty = ceilStep(minNotional.Div(price), step)
		}
		o, err := btc.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: *symbol, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(qty, si.QuantityPrecision), Price: format(price, priceDec(si)),
			NewClientOrderID: fmt.Sprintf("markout-%d", time.Now().UnixMilli()),
		})
		if err != nil {
			fmt.Printf("GTX reject: %v\n", err)
			stats.MarkError(err.Error())
			time.Sleep(2 * time.Second)
			continue
		}
		tPlace := time.Now().UnixMilli()
		fill := waitFill(ctx, btc, *symbol, o.OrderID, 2*time.Second)
		if fill == nil || fill.Executed().IsZero() {
			_, _ = btc.CancelOrder(ctx, *symbol, o.OrderID)
			fmt.Printf("z=%.1f không khớp, hủy\n", z)
			time.Sleep(2 * time.Second)
			continue
		}
		tFill := time.Now().UnixMilli()
		maker := true
		fee := decimal.Zero
		trades, uerr := btc.UserTrades(ctx, *symbol, o.OrderID, 20)
		if uerr == nil {
			for _, t := range trades {
				if !t.Maker {
					maker = false
				}
				fee = fee.Add(t.Commission)
			}
		}
		if !maker {
			_ = closeMarket(ctx, btc, *symbol, fill.Executed(), si.QuantityPrecision)
			fail("ENTRY TAKER — kill switch")
		}
		fmt.Printf("FILL z=%.1f qty=%s p=%s t=%dms fee=%s\n", z, fill.ExecutedQty, fill.AvgPrice, tFill-tPlace, fee)

		mid10, mid60 := decimal.Zero, decimal.Zero
		time.Sleep(10 * time.Second)
		if b, e := btc.BookTicker(ctx, *symbol); e == nil {
			mid10 = b.BidPrice.Add(b.AskPrice).Div(decimal.NewFromInt(2))
		}
		time.Sleep(50 * time.Second)
		if b, e := btc.BookTicker(ctx, *symbol); e == nil {
			mid60 = b.BidPrice.Add(b.AskPrice).Div(decimal.NewFromInt(2))
		}
		tClose := time.Now().UnixMilli()
		closePrice := decimal.Zero
		if b, e := btc.BookTicker(ctx, *symbol); e == nil {
			closePrice = b.BidPrice
		}
		_ = closeMarket(ctx, btc, *symbol, fill.Executed(), si.QuantityPrecision)
		if pr, e := btc.PositionRisk(ctx, *symbol); e == nil {
			for _, p := range pr {
				amt, _ := decimal.NewFromString(p.PositionAmt)
				if !amt.IsZero() {
					fail("còn vị thế sau close: " + p.PositionAmt)
				}
			}
		}
		pf, _ := decimal.NewFromString(fill.AvgPrice)
		if pf.IsZero() {
			pf = price
		}
		m10, _ := mid10.Float64()
		m60, _ := mid60.Float64()
		pfF, _ := pf.Float64()
		mark10, mark60 := 0.0, 0.0
		if pfF > 0 && m10 > 0 {
			mark10 = (pfF - m10) / pfF * 10000
		}
		if pfF > 0 && m60 > 0 {
			mark60 = (pfF - m60) / pfF * 10000
		}
		rec := journal.ProbeRecord{
			ProbeID: fmt.Sprintf("%s-%06d", run.ID, fills),
			Coin:    *symbol, Venue: "Binance", Side: "SELL", Mode: "perp-markout",
			TPlace: tPlace, PLimit: price, Size: sz, TFill: tFill, PFill: pf, QtyFill: fill.Executed(),
			MidT0: &price, MidT10s: &mid10, MidT60s: &mid60,
			TClose: tClose, PClose: closePrice, FeePaid: fee,
			BookAtPlace: journal.BookSnapshot{Bid: book.BidPrice, Ask: book.AskPrice, Mid: book.BidPrice.Add(book.AskPrice).Div(decimal.NewFromInt(2))},
			DryRun:      *dry,
		}
		_ = run.AppendProbe(rec)
		stats.MarkFill(false)
		stats.AddDone(rec)
		fills++
		fmt.Printf("  markout10=%.2fbp markout60=%.2fbp (tổng fills=%d)\n", mark10, mark60, fills)
	}
	fmt.Printf("KẾT THÚC: attempts=%d fills=%d\n", attempts, fills)
}

func findSymbol(ei *binance.ExchangeInfo, sym string) *binance.SymbolInfo {
	for i := range ei.Symbols {
		if ei.Symbols[i].Symbol == sym {
			return &ei.Symbols[i]
		}
	}
	return nil
}

func waitFill(ctx context.Context, c *binance.TradeClient, sym string, id int64, d time.Duration) *binance.TradeOrder {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		o, err := c.GetOrder(ctx, sym, id)
		if err == nil && (o.Executed().GreaterThan(decimal.Zero) || strings.EqualFold(o.Status, "FILLED")) {
			return o
		}
	}
	return nil
}

func closeMarket(ctx context.Context, c *binance.TradeClient, sym string, qty decimal.Decimal, qtyPrec int) error {
	o, err := c.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "BUY", Type: "MARKET", Quantity: format(qty, qtyPrec), ReduceOnly: true,
		NewClientOrderID: fmt.Sprintf("mo-close-%d", time.Now().UnixMilli()),
	})
	if err != nil {
		return err
	}
	_ = waitFill(ctx, c, sym, o.OrderID, 3*time.Second)
	return nil
}

func ceilStep(v, step decimal.Decimal) decimal.Decimal {
	if step.IsZero() {
		return v
	}
	return v.Div(step).Ceil().Mul(step)
}

func priceDec(si *binance.SymbolInfo) int {
	for _, f := range si.Filters {
		if f.FilterType == "PRICE_FILTER" {
			d, _ := decimal.NewFromString(f.TickSize)
			s := d.String()
			if i := strings.IndexByte(s, '.'); i >= 0 {
				return len(s) - i - 1
			}
		}
	}
	return si.PricePrecision
}

func format(d decimal.Decimal, p int) string { return d.StringFixed(int32(p)) }

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}
