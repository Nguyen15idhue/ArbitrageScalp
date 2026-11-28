package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/shopspring/decimal"
)

func main() {
	symbol := flag.String("symbol", "ENAUSDT", "coin")
	size := flag.String("size", "5", "notional USDT")
	flag.Parse()

	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	if cfg.BinanceAPIKey == "" || cfg.BinanceSecret == "" {
		fail("thiếu BINANCE_API_KEY / BINANCE_API_SECRET")
	}
	sz, err := decimal.NewFromString(*size)
	if err != nil || sz.LessThan(decimal.NewFromInt(5)) {
		fail("size phải >= 5 USDT")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	c := binance.NewTradeClient(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceSecret, cfg.BinanceRecvWindow)
	off, err := c.SyncClock(ctx)
	if err != nil {
		fail("clock: " + err.Error())
	}
	fmt.Printf("Clock lệch: %+d ms\n", off)

	acc, err := c.Account(ctx)
	if err != nil {
		fail("account: " + err.Error())
	}
	w, a := acc.USDT()
	fmt.Printf("USDT futures: wallet=%s available=%s\n", w, a)
	if !acc.CanTrade {
		fail("canTrade=false")
	}

	ei, err := c.ExchangeInfo(ctx, *symbol)
	if err != nil {
		fail("exchangeInfo: " + err.Error())
	}
	var si *binance.SymbolInfo
	for i := range ei.Symbols {
		if ei.Symbols[i].Symbol == *symbol {
			si = &ei.Symbols[i]
			break
		}
	}
	if si == nil {
		fail("không thấy symbol " + *symbol)
	}
	tick, step, minNotional := decimal.Zero, decimal.Zero, decimal.NewFromInt(5)
	for _, f := range si.Filters {
		switch f.FilterType {
		case "PRICE_FILTER":
			tick, _ = decimal.NewFromString(f.TickSize)
		case "LOT_SIZE":
			step, _ = decimal.NewFromString(f.StepSize)
		case "MIN_NOTIONAL":
			minNotional, _ = decimal.NewFromString(f.Notional)
		}
	}
	if tick.IsZero() || step.IsZero() {
		fail("thiếu tick/step")
	}
	fmt.Printf("%s: tick=%s step=%s minNotional=%s pricePrec=%d qtyPrec=%d\n",
		si.Symbol, tick, step, minNotional, si.PricePrecision, si.QuantityPrecision)

	if err := c.SetLeverage(ctx, *symbol, 2); err != nil {
		fail("set leverage 2x: " + err.Error())
	}
	fmt.Println("Leverage: 2x")

	fee, err := c.CommissionRate(ctx, *symbol)
	if err != nil {
		fail("commissionRate: " + err.Error())
	}
	fmt.Printf("Fee: maker=%s%% taker=%s%%\n",
		fee.Maker.Mul(decimal.NewFromInt(100)), fee.Taker.Mul(decimal.NewFromInt(100)))

	book, err := c.BookTicker(ctx, *symbol)
	if err != nil {
		fail("bookTicker: " + err.Error())
	}
	fmt.Printf("Book: bid=%s ask=%s\n", book.BidPrice, book.AskPrice)

	qty := ceilStep(sz.Div(book.AskPrice), step)
	if qty.Mul(book.AskPrice).LessThan(minNotional) {
		qty = ceilStep(minNotional.Div(book.AskPrice), step)
	}
	fmt.Printf("Size test: qty=%s @ %s ~= %s USDT\n", qty, book.AskPrice, qty.Mul(book.AskPrice))

	// 1) 10 GTX tại ask, hủy ngay.
	okCount := 0
	for i := 0; i < 10; i++ {
		o, err := c.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: *symbol, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(qty, si.QuantityPrecision), Price: format(book.AskPrice, priceDec(tick)),
			NewClientOrderID: fmt.Sprintf("lock-%d-%d", time.Now().UnixMilli(), i),
		})
		if err != nil {
			fmt.Printf("  GTX %d: LỖI %v\n", i+1, err)
			continue
		}
		if o.Status == "NEW" && o.Executed().IsZero() {
			okCount++
		}
		if o.Executed().GreaterThan(decimal.Zero) {
			fmt.Printf("  GTX %d: KHỚP NGAY qty=%s — đóng\n", i+1, o.ExecutedQty)
			closePosition(ctx, c, *symbol, o.Executed())
		}
		_, _ = c.CancelOrder(ctx, *symbol, o.OrderID)
	}
	fmt.Printf("GTX tại ask: %d/10 NEW, không fill\n", okCount)
	if okCount != 10 {
		fail("lock test: không đủ 10 lệnh NEW")
	}

	// 2) GTX giá crossing: phải reject -5022, không fill.
	crossPrice := book.BidPrice.Mul(decimal.NewFromFloat(0.99))
	crossQty := ceilStep(decimal.NewFromInt(6).Div(crossPrice), step)
	if crossQty.Mul(crossPrice).LessThan(minNotional) {
		crossQty = ceilStep(minNotional.Mul(decimal.NewFromInt(11)).Div(decimal.NewFromInt(10)).Div(crossPrice), step)
	}
	co, err := c.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: *symbol, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
		Quantity: format(crossQty, si.QuantityPrecision), Price: format(crossPrice, priceDec(tick)),
		NewClientOrderID: fmt.Sprintf("cross-%d", time.Now().UnixMilli()),
	})
	if err != nil {
		ae, ok := err.(*binance.TradeAPIError)
		if ok && ae.Code == -5022 {
			fmt.Println("Crossing GTX: reject -5022 đúng kỳ vọng")
		} else {
			fmt.Printf("Crossing GTX: lỗi khác (vẫn không fill): %v\n", err)
		}
	} else {
		fmt.Printf("Crossing GTX: KHÔNG reject, status=%s executed=%s — hủy\n", co.Status, co.ExecutedQty)
		_, _ = c.CancelOrder(ctx, *symbol, co.OrderID)
		if co.Executed().GreaterThan(decimal.Zero) {
			closePosition(ctx, c, *symbol, co.Executed())
		}
		fail("GTX bị chuyển thành taker")
	}

	// 3) GTX tại ask, chờ 2s; nếu khớp audit maker.
	fo, err := c.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: *symbol, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
		Quantity: format(qty, si.QuantityPrecision), Price: format(book.AskPrice, priceDec(tick)),
		NewClientOrderID: fmt.Sprintf("fill-%d", time.Now().UnixMilli()),
	})
	if err != nil {
		fail("GTX fill test: " + err.Error())
	}
	filled := waitFilled(ctx, c, *symbol, fo.OrderID, 2*time.Second)
	if filled != nil && filled.Executed().GreaterThan(decimal.Zero) {
		fmt.Printf("GTX fill: qty=%s\n", filled.ExecutedQty)
		var trades []binance.UserTrade
		var uerr error
		for i := 0; i < 6; i++ {
			trades, uerr = c.UserTrades(ctx, *symbol, fo.OrderID, 20)
			if uerr == nil && len(trades) > 0 {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if uerr != nil {
			fmt.Printf("  userTrades lỗi: %v\n", uerr)
		}
		if len(trades) == 0 {
			fail("không đọc được userTrades để xác nhận maker")
		}
		for _, t := range trades {
			fmt.Printf("  trade maker=%v fee=%s %s\n", t.Maker, t.Commission, t.CommissionAsset)
			if !t.Maker {
				fail("ENTRY BỊ TAKER — kill switch")
			}
		}
		closePosition(ctx, c, *symbol, filled.Executed())
	} else {
		fmt.Println("GTX fill: không khớp trong 2s — hủy, không taker")
		_, _ = c.CancelOrder(ctx, *symbol, fo.OrderID)
	}

	// 4) Sạch lệnh/vị thế.
	orders, _ := c.OpenOrders(ctx, *symbol)
	for _, o := range orders {
		_, _ = c.CancelOrder(ctx, *symbol, o.OrderID)
	}
	pr, _ := c.PositionRisk(ctx, *symbol)
	for _, p := range pr {
		amt, _ := decimal.NewFromString(p.PositionAmt)
		if !amt.IsZero() {
			fail(fmt.Sprintf("còn vị thế %s", p.PositionAmt))
		}
	}
	fmt.Println("KẾT LUẬN: lock test đạt — không taker, không vị thế.")
}

func waitFilled(ctx context.Context, c *binance.TradeClient, symbol string, id int64, d time.Duration) *binance.TradeOrder {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		o, err := c.GetOrder(ctx, symbol, id)
		if err != nil {
			continue
		}
		if o.Executed().GreaterThan(decimal.Zero) || strings.EqualFold(o.Status, "FILLED") {
			return o
		}
	}
	return nil
}

func closePosition(ctx context.Context, c *binance.TradeClient, symbol string, qty decimal.Decimal) {
	o, err := c.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: symbol, Side: "BUY", Type: "MARKET",
		Quantity: format(qty, 0), ReduceOnly: true,
		NewClientOrderID: fmt.Sprintf("close-%d", time.Now().UnixMilli()),
	})
	if err != nil {
		fmt.Printf("  ĐÓNG VỊ THẾ LỖI: %v — KIỂM TRA TAY\n", err)
		return
	}
	_ = waitFilled(ctx, c, symbol, o.OrderID, 3*time.Second)
	fmt.Println("  Đã đóng vị thế")
}

func ceilStep(v, step decimal.Decimal) decimal.Decimal {
	if step.IsZero() {
		return v
	}
	return v.Div(step).Ceil().Mul(step)
}

func priceDec(tick decimal.Decimal) int {
	s := tick.String()
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}

func format(d decimal.Decimal, places int) string {
	return d.StringFixed(int32(places))
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}
