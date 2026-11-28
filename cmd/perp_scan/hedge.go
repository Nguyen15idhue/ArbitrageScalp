package main

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/store"
	"github.com/shopspring/decimal"
)

// spotMeta caches the MEXC filters needed to size a spot order.
type spotMeta struct {
	lot  decimal.Decimal
	minQ decimal.Decimal
}

func loadSpotMeta(ctx context.Context, mc *mexc.Client, sym string) (spotMeta, error) {
	ei, err := mc.ExchangeInfo(ctx, sym)
	if err != nil {
		return spotMeta{}, err
	}
	for _, s := range ei.Symbols {
		if s.Symbol != sym {
			continue
		}
		lot := decimal.NewFromInt(1)
		if d, e := decimal.NewFromString(s.BaseSizePrecision); e == nil && d.IsPositive() {
			lot = d
		}
		return spotMeta{lot: lot, minQ: lot}, nil
	}
	return spotMeta{}, fmt.Errorf("mexc: không thấy %s", sym)
}

// buySpot sends a market buy for exactly qty (already rounded to lot).
func buySpot(ctx context.Context, mc *mexc.Client, sym string, qty decimal.Decimal, lot decimal.Decimal, mid decimal.Decimal) (filled decimal.Decimal, px decimal.Decimal, fee decimal.Decimal, orderID string, err error) {
	q := floorStep(qty, lot)
	if q.IsZero() {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", fmt.Errorf("spot qty = 0")
	}
	o, err := mc.PlaceOrder(ctx, mexc.OrderRequest{
		Symbol: sym, Side: "BUY", Type: "MARKET", Quantity: q.String(),
		NewClientOrderID: fmt.Sprintf("sp-%s-%d", sym, time.Now().UnixMilli()),
	})
	if err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", err
	}
	filled = o.Executed()
	px = o.AvgPrice()
	if px.IsZero() {
		px = mid
	}
	fee = spotFee(ctx, mc, sym, o.OrderID)
	return filled, px, fee, o.OrderID, nil
}

// sellSpotExit tries a post-only limit sell at the ask (MEXC maker fee is 0%),
// then falls back to a market sell if it is not filled in time. Every remaining
// piece is sold, so the spot leg always ends flat.
func sellSpotExit(ctx context.Context, mc *mexc.Client, sym string, qty, lot, ask, mid decimal.Decimal, wait time.Duration) (filled, px, fee decimal.Decimal, orderIDs []string, err error) {
	remaining := floorStep(qty, lot)
	if remaining.IsZero() {
		return decimal.Zero, decimal.Zero, decimal.Zero, nil, nil
	}
	price := ask
	if price.IsZero() {
		price = mid
	}
	o, lerr := mc.PlaceOrder(ctx, mexc.OrderRequest{
		Symbol: sym, Side: "SELL", Type: "LIMIT_MAKER", Quantity: remaining.String(),
		Price: format(price, 8), NewClientOrderID: fmt.Sprintf("sx-%s-%d", sym, time.Now().UnixMilli()),
	})
	if lerr == nil {
		orderIDs = append(orderIDs, o.OrderID)
		filled = o.Executed()
		px = o.AvgPrice()
		if !filled.IsZero() {
			fee = fee.Add(spotFee(ctx, mc, sym, o.OrderID))
		}
		remaining = remaining.Sub(filled)
		// Wait for the rest of the post-only order.
		deadline := time.Now().Add(wait)
		for remaining.IsPositive() && time.Now().Before(deadline) {
			sleep(ctx, 400*time.Millisecond)
			cur, gerr := mc.GetOrder(ctx, sym, o.OrderID, "")
			if gerr != nil {
				continue
			}
			now := cur.Executed()
			if now.GreaterThan(filled) {
				delta := now.Sub(filled)
				ppx := cur.AvgPrice()
				if ppx.IsZero() {
					ppx = price
				}
				fee = fee.Add(spotFee(ctx, mc, sym, o.OrderID))
				filled = now
				remaining = floorStep(qty, lot).Sub(filled)
				_ = delta
				if !ppx.IsZero() {
					px = ppx
				}
			}
			if strings.EqualFold(cur.Status, "FILLED") || strings.EqualFold(cur.Status, "CANCELED") {
				break
			}
		}
		if remaining.IsPositive() {
			_, _ = mc.CancelOrder(ctx, sym, o.OrderID, "")
		}
	}
	if remaining.IsPositive() {
		// Fallback: taker sell the remainder, whatever it costs.
		o2, merr := mc.PlaceOrder(ctx, mexc.OrderRequest{
			Symbol: sym, Side: "SELL", Type: "MARKET", Quantity: remaining.String(),
			NewClientOrderID: fmt.Sprintf("sm-%s-%d", sym, time.Now().UnixMilli()),
		})
		if merr != nil {
			return filled, px, fee, orderIDs, merr
		}
		orderIDs = append(orderIDs, o2.OrderID)
		f2 := o2.Executed()
		p2 := o2.AvgPrice()
		if p2.IsZero() {
			p2 = mid
		}
		fee = fee.Add(spotFee(ctx, mc, sym, o2.OrderID))
		if f2.IsPositive() {
			// Weighted average of both pieces.
			total := filled.Add(f2)
			if total.IsPositive() && !px.IsZero() {
				px = px.Mul(filled).Add(p2.Mul(f2)).Div(total)
			} else {
				px = p2
			}
			filled = total
		}
	}
	return filled, px, fee, orderIDs, nil
}

// spotFee reads the commission actually charged for one MEXC order.
func spotFee(ctx context.Context, mc *mexc.Client, sym, orderID string) decimal.Decimal {
	for i := 0; i < 3; i++ {
		trades, err := mc.MyTrades(ctx, sym, orderID, 20)
		if err == nil && len(trades) > 0 {
			fee := decimal.Zero
			for _, t := range trades {
				fee = fee.Add(t.Commission)
			}
			if fee.IsPositive() {
				return fee
			}
		}
		sleep(ctx, 150*time.Millisecond)
	}
	return decimal.Zero
}

// runHedgedPair replaces tryProbe when --hedge is on: perp maker entry, spot
// taker hedge, then unwind both legs.
func runHedgedPair(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, run *journal.Run,
	st *stats, si *binance.SymbolInfo, sm spotMeta, sig *signal.Live, sym string,
	g gateCfg, step, tick, minNotional decimal.Decimal, z, disloc float64,
	ticks <-chan struct{}) bool {

	nowMS := time.Now().UnixMilli()
	spot, perp, err := sig.Snapshot(nowMS)
	if err != nil {
		st.error(sym, err.Error())
		return false
	}
	// MEXC must be reachable, otherwise the perp leg would be naked.
	if !st.mexcOK() {
		return false
	}

	price := floorToTick(perp.Ask, tick)
	if price.IsZero() {
		return false
	}
	qty := ceilStep(g.Size.Div(price), step)
	if qty.Mul(price).LessThan(minNotional) {
		qty = ceilStep(minNotional.Div(price), step)
	}

	st.attempt(sym)
	nowMS = time.Now().UnixMilli()
	o, err := btc.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
		Quantity: format(qty, si.QuantityPrecision), Price: format(price, priceDec(si)),
		NewClientOrderID: fmt.Sprintf("%s-%d", sym, time.Now().UnixMilli()),
	})
	tPlace := time.Now().UnixMilli()
	latencyMS := tPlace - perp.RecvMS
	if err != nil {
		st.error(sym, err.Error())
		st.logAttempt(store.Attempt{RunID: run.ID, Coin: sym, TMS: tPlace, Z: z,
			DislocBP: disloc, LatencyMS: latencyMS, Result: "reject", Reason: err.Error()})
		return false
	}
	st.activeOn(sym, price, tPlace, disloc, o.OrderID)
	defer st.activeOff(sym)

	fill := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
	if fill == nil || fill.Executed().IsZero() {
		_, _ = btc.CancelOrder(ctx, sym, o.OrderID)
		st.logAttempt(store.Attempt{RunID: run.ID, Coin: sym, TMS: tPlace, Z: z,
			DislocBP: disloc, LatencyMS: latencyMS, Result: "miss", OrderID: o.OrderID})
		return false
	}
	tFill := time.Now().UnixMilli()
	pf, _ := decimal.NewFromString(fill.AvgPrice)
	if pf.IsZero() {
		pf = price
	}
	perpQty := fill.Executed()
	notional := pf.Mul(perpQty)
	maker, entryFee := settleFees(ctx, btc, sym, o.OrderID, 2, notional)
	if !maker {
		_, _ = closeMarket(ctx, btc, sym, perpQty, si.QuantityPrecision)
		st.error(sym, "ENTRY TAKER — dừng coin này")
		return false
	}

	// Hedge: buy the same amount on MEXC spot, rounded down to the lot step.
	spotQty := floorStep(perpQty, sm.lot)
	spotMid := spot.Mid()
	spotFill, spotPx, spotFeeEntry, spotOrderID, herr := buySpot(ctx, mc, sym, spotQty, sm.lot, spotMid)
	if herr != nil || spotFill.LessThan(spotQty.Mul(decimal.NewFromFloat(0.95))) {
		// Unwind immediately: never stay naked short perp.
		_, _ = closeMarket(ctx, btc, sym, perpQty, si.QuantityPrecision)
		reason := "hedge fail"
		if herr != nil {
			reason += ": " + herr.Error()
		} else {
			reason += ": spot khớp thiếu"
		}
		st.error(sym, reason)
		st.hedgeFail()
		st.logAttempt(store.Attempt{RunID: run.ID, Coin: sym, TMS: tPlace, Z: z,
			DislocBP: disloc, LatencyMS: latencyMS, Result: "reject", Reason: reason})
		return false
	}

	probeID := fmt.Sprintf("%s-%d", run.ID, o.OrderID)
	spotSlipEntry := 0.0
	if !spotMid.IsZero() {
		spotSlipEntry = spotPx.Sub(spotMid).Div(spotMid).Mul(decimal.NewFromInt(10000)).InexactFloat64()
	}
	basisEntry := signal.BasisBP(spot, perp)

	st.addLeg(store.Leg{PairID: probeID, Seq: 1, Venue: "binance", Side: "SELL", Type: "GTX",
		OrderID: fmt.Sprint(o.OrderID), TReqMS: tPlace, TFillMS: tFill,
		PIntended: price.String(), PFill: pf.String(), Qty: perpQty.String(),
		Notional: notional.String(), FeeUSDT: entryFee.String(), Maker: true})
	st.addLeg(store.Leg{PairID: probeID, Seq: 2, Venue: "mexc", Side: "BUY", Type: "MARKET",
		OrderID: spotOrderID, TReqMS: tFill, TFillMS: time.Now().UnixMilli(),
		PIntended: spotMid.String(), PFill: spotPx.String(), Qty: spotFill.String(),
		Notional: spotPx.Mul(spotFill).String(), FeeUSDT: spotFeeEntry.String(),
		SlipBP: spotSlipEntry, Maker: false})

	pos := store.Position{
		ProbeID: probeID, RunID: run.ID, Coin: sym, TOpenMS: tFill,
		POpen: pf.String(), Qty: perpQty.String(), Notional: notional.String(),
		Z: z, DislocBP: disloc, OrderID: o.OrderID, FeeEntry: entryFee.String(),
		LatencyMS: latencyMS, Maker: true,
		Hedged: true, SpotEntryPx: spotPx.String(), SpotQty: spotFill.String(),
		FeeSpotEntry: spotFeeEntry.String(), SpotSlipEntryBP: spotSlipEntry,
		BasisEntryBP: basisEntry,
	}
	st.openPosition(pos)

	// Exit on the basis (the pair is market neutral). Four ways out.
	d0 := disloc
	deadline := tFill + g.MaxHold.Milliseconds()
	reason := "timeout"
	var mid10, mid60 decimal.Decimal
	var basisExit float64

	for {
		now := time.Now().UnixMilli()
		if mid10.IsZero() && now >= tFill+10_000 {
			if sp, pp, e := sig.Snapshot(now); e == nil {
				mid10 = pp.Mid()
				_ = sp
			}
		}
		if now >= deadline {
			break
		}
		select {
		case <-ctx.Done():
			reason = "ctx"
		case <-ticks:
		case <-time.After(200 * time.Millisecond):
		}
		if ctx.Err() != nil {
			reason = "ctx"
			break
		}
		sp, pp, e := sig.Snapshot(time.Now().UnixMilli())
		if e != nil {
			continue
		}
		nowDisloc := signal.BasisBP(sp, pp) - (basisEntry - disloc)
		// Gross PnL of the pair, in bp of notional.
		gross := (pf.InexactFloat64()-pp.Mid().InexactFloat64())/pf.InexactFloat64()*10000 +
			(sp.Mid().InexactFloat64()-spotPx.InexactFloat64())/spotPx.InexactFloat64()*10000
		fees := entryFee.Add(spotFeeEntry).InexactFloat64() / notional.InexactFloat64() * 10000
		if nowDisloc <= g.MinResidualBP {
			reason = "converged"
			break
		}
		if gross-fees >= g.TargetNetBP {
			reason = "profit_target"
			break
		}
		if nowDisloc >= d0+g.BasisStopBP {
			reason = "basis_stop"
			break
		}
	}

	tClose := time.Now().UnixMilli()
	// Close perp first: bounded, and leaves only spot (no liquidation risk).
	closeOrder, closeErr := closePerpMaker(ctx, btc, sym, perpQty, si.QuantityPrecision, g)
	if closeErr != nil {
		st.error(sym, "close perp: "+closeErr.Error())
	}
	closePx := decimal.Zero
	closeID := int64(0)
	if closeOrder != nil {
		closeID = closeOrder.OrderID
		closePx, _ = decimal.NewFromString(closeOrder.AvgPrice)
	}
	exitFee := decimal.Zero
	if closeID != 0 {
		_, exitFee = settleFees(ctx, btc, sym, closeID, 5, closePx.Mul(perpQty))
	}

	// Then unwind spot: post-only first (0% fee), market fallback.
	spNow, ppNow, _ := sig.Snapshot(time.Now().UnixMilli())
	spotAsk := spNow.Ask
	soldQty, spotExitPx, spotFeeExit, spotOrderIDs, serr := sellSpotExit(ctx, mc, sym, spotFill, sm.lot, spotAsk, spNow.Mid(), g.SpotExitWait)
	if serr != nil {
		st.error(sym, "close spot: "+serr.Error())
	}
	_ = spotOrderIDs
	if spotExitPx.IsZero() {
		spotExitPx = spNow.Bid
	}
	if !ppNow.Mid().IsZero() {
		basisExit = signal.BasisBP(spNow, ppNow)
	}

	// Marks for the study.
	if tFill+60_000 > time.Now().UnixMilli() {
		waitUntil(ctx, tFill+60_000)
	}
	if _, pp, e := sig.Snapshot(time.Now().UnixMilli()); e == nil {
		mid60 = pp.Mid()
	}

	// PnL: perp leg + spot leg, minus all fees.
	perpGross := (pf.InexactFloat64() - closePx.InexactFloat64()) / pf.InexactFloat64() * 10000
	spotGross := 0.0
	if !spotPx.IsZero() {
		spotGross = (spotExitPx.InexactFloat64() - spotPx.InexactFloat64()) / spotPx.InexactFloat64() * 10000
	}
	feeTotal := entryFee.Add(exitFee).Add(spotFeeEntry).Add(spotFeeExit)
	feeBP := 0.0
	if n := notional.InexactFloat64(); n > 0 {
		feeBP = feeTotal.InexactFloat64() / n * 10000
	}
	netBP := perpGross + spotGross - feeBP
	netUSDT := notional.Mul(decimal.NewFromFloat(netBP)).Div(decimal.NewFromInt(10000))

	pfF, _ := pf.Float64()
	m10, _ := mid10.Float64()
	m60, _ := mid60.Float64()
	mo10, mo60 := 0.0, 0.0
	if pfF > 0 && m10 > 0 {
		mo10 = (pfF - m10) / pfF * 10000
	}
	if pfF > 0 && m60 > 0 {
		mo60 = (pfF - m60) / pfF * 10000
	}
	spotSlipExit := 0.0
	if !spNow.Mid().IsZero() && !spotExitPx.IsZero() {
		spotSlipExit = (spNow.Mid().InexactFloat64() - spotExitPx.InexactFloat64()) / spNow.Mid().InexactFloat64() * 10000
	}

	st.addLeg(store.Leg{PairID: probeID, Seq: 3, Venue: "binance", Side: "BUY", Type: "GTX",
		OrderID: fmt.Sprint(closeID), TReqMS: tClose, TFillMS: time.Now().UnixMilli(),
		PIntended: "", PFill: closePx.String(), Qty: perpQty.String(),
		Notional: closePx.Mul(perpQty).String(), FeeUSDT: exitFee.String(), Maker: true})
	st.addLeg(store.Leg{PairID: probeID, Seq: 4, Venue: "mexc", Side: "SELL", Type: "LIMIT_MAKER",
		TReqMS: tClose, TFillMS: time.Now().UnixMilli(),
		PFill: spotExitPx.String(), Qty: soldQty.String(),
		Notional: spotExitPx.Mul(soldQty).String(), FeeUSDT: spotFeeExit.String(),
		SlipBP: spotSlipExit, Maker: true})

	rec := journal.ProbeRecord{
		ProbeID: probeID, Coin: sym, Venue: "Binance+MEXC", Side: "SELL",
		Mode: "perp-hedge", TSignal: tPlace, Z: z, TPlace: tPlace, PLimit: price, Size: g.Size,
		TFill: tFill, PFill: pf, QtyFill: perpQty, MidT0: &mid10,
		PerpBidT0: perp.Bid, PerpAskT0: perp.Ask, PerpMidT0: perp.Mid(),
		BasisT0BP: basisEntry, DislocT0BP: disloc,
		MidT10s: &mid10, MidT60s: &mid60,
		TClose: tClose, PClose: closePx, FeePaid: entryFee, ExitFeePaid: exitFee,
		SignalToOrderMS: latencyMS, HoldMS: tClose - tFill, ExitReason: reason, NetBP: netBP,
	}
	_ = run.AppendProbe(rec)

	pos.TCloseMS = tClose
	pos.PClose = closePx.String()
	pos.CloseOrder = closeID
	pos.FeeEntry = entryFee.String()
	pos.FeeExit = exitFee.String()
	pos.FeeSpotEntry = spotFeeEntry.String()
	pos.FeeSpotExit = spotFeeExit.String()
	pos.SpotExitPx = spotExitPx.String()
	pos.SpotSlipExitBP = spotSlipExit
	pos.BasisExitBP = basisExit
	pos.HedgedGrossBP = basisEntry - basisExit
	pos.LegRiskBP = basisEntry - basisExit - (perpGross + spotGross)
	pos.NetBP = netBP
	pos.NetUSDT = netUSDT.String()
	pos.Markout10 = mo10
	pos.Markout60 = mo60
	pos.TTFms = tFill - tPlace
	pos.HoldMS = tClose - tFill
	pos.ExitReason = reason
	st.closePosition(pos)

	st.fill(sym, fillRow{Time: tFill, Symbol: sym, Z: z, DislocBP: disloc, PFill: pf.String(),
		Qty: perpQty.String(), TTFms: tFill - tPlace, Markout10: mo10, Markout60: mo60,
		Fee: feeTotal.String(), Maker: true, LatencyMS: latencyMS,
		HoldMS: tClose - tFill, ExitReason: reason, NetBP: netBP, NetUSDT: netUSDT.String(),
		OrderID: o.OrderID, CloseOrdID: closeID, Hedged: true,
		SpotEntryPx: spotPx.String(), SpotExitPx: spotExitPx.String()})
	return true
}

// closePerpMaker buys back with a post-only order at the bid, then falls back to
// market so the position can never be left open.
func closePerpMaker(ctx context.Context, btc *binance.TradeClient, sym string, qty decimal.Decimal, prec int, g gateCfg) (*binance.TradeOrder, error) {
	var rest decimal.Decimal
	if bk, err := btc.BookTicker(ctx, sym); err == nil && !bk.BidPrice.IsZero() {
		o, perr := btc.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: sym, Side: "BUY", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(qty, prec), Price: bk.BidPrice.String(), ReduceOnly: true,
			NewClientOrderID: fmt.Sprintf("px-%s-%d", sym, time.Now().UnixMilli()),
		})
		if perr == nil {
			f := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
			if f != nil && f.Executed().Equal(qty) {
				return f, nil
			}
			if f != nil {
				rest = qty.Sub(f.Executed())
			} else {
				rest = qty
			}
			_, _ = btc.CancelOrder(ctx, sym, o.OrderID)
		}
	} else {
		rest = qty
	}
	if rest.IsPositive() {
		return closeMarket(ctx, btc, sym, rest, prec)
	}
	return nil, nil
}

// floorStep rounds down to the step, never up: over-buying spot would leave an
// unhedged long.
func floorStep(v, step decimal.Decimal) decimal.Decimal {
	if step.IsZero() {
		return v
	}
	return v.Div(step).Floor().Mul(step)
}

// hedgeFail counts a failed spot hedge (used by the guard).
func (s *stats) hedgeFail() {
	s.mu.Lock()
	s.HedgeFails++
	s.mu.Unlock()
}

func (s *stats) addLeg(l store.Leg) {
	if s.db == nil {
		return
	}
	if err := s.db.AddLeg(l); err != nil {
		fmt.Println("store leg:", err)
	}
}

func (s *stats) mexcOK() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mexcRest.OK
}

var _ = math.Max
var _ = live.Quote{}
