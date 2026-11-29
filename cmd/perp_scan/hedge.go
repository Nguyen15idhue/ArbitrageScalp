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
	// Per-symbol commissions in bp: MEXC charges 0 maker and 5 or 8 bp taker
	// depending on the symbol. A flat 5 understated half the universe.
	makerBP float64
	takerBP float64
}

// loadSpotMetas reads the MEXC filters for every symbol in one request.
// Calling exchangeInfo per symbol would be 450+ requests in a startup burst,
// which is exactly the pattern that got this VPS IP blocked by MEXC's edge.
func loadSpotMetas(ctx context.Context, mc *mexc.Client) (map[string]spotMeta, error) {
	ei, err := mc.ExchangeInfo(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make(map[string]spotMeta, len(ei.Symbols))
	for _, s := range ei.Symbols {
		lot := decimal.NewFromInt(1)
		if d, e := decimal.NewFromString(s.BaseSizePrecision); e == nil && d.IsPositive() {
			lot = d
		}
		mk, _ := decimal.NewFromString(s.MakerCommission)
		tk, _ := decimal.NewFromString(s.TakerCommission)
		out[s.Symbol] = spotMeta{lot: lot, minQ: lot,
			makerBP: mk.InexactFloat64() * 10000, takerBP: tk.InexactFloat64() * 10000}
	}
	return out, nil
}

// execMode is how the pair is entered.
type execMode int

const (
	// modeMakerPerpTaker is the default: perp post-only, spot taken the moment
	// the perp fills. Only one leg must fill, and the hedge has no time gap.
	modeMakerPerpTaker execMode = 2
	// modeTakerBoth takes both legs at once; reserved for rare, large edges.
	modeTakerBoth execMode = 3
)

func (m execMode) String() string {
	if m == modeTakerBoth {
		return "taker-both"
	}
	return "perp-maker-spot-taker"
}

// Fee per leg in bp (measured: MEXC maker 0, MEXC taker 5, Binance maker 2,
// Binance taker 5).
const (
	spotMakerFee = 0.0
	spotTakerFee = 5.0
	perpMakerFee = 2.0
	perpTakerFee = 5.0
	// exitResidualBP is the dislocation we still hold when the exit rule fires.
	exitResidualBP = 5.0
	// slipBufferBP covers one-tick improvements, rounding and depth walk.
	slipBufferBP = 1.5
)

// netEstimate is the expected net profit of one pair, in bp of notional:
//
//	net = disloc - residual - entryFees - exitFees - spreadPaid - slip
//
// Entry fees depend on the mode; the exit is always maker (perp GTX + spot
// LIMIT_MAKER), which is why exitFees is the same for both modes.
func netEstimate(mode execMode, dislocBP, spotSpreadBP, perpSpreadBP, spotTakerBP float64) float64 {
	entryFees := perpMakerFee + spotTakerBP
	spreadCost := spotSpreadBP / 2
	if mode == modeTakerBoth {
		entryFees = perpTakerFee + spotTakerBP
		spreadCost = (spotSpreadBP + perpSpreadBP) / 2
	}
	// Exit is always perp maker + spot maker.
	return dislocBP - exitResidualBP - entryFees - perpMakerFee - spreadCost - slipBufferBP
}

// pickMode chooses the cheapest mode whose expected net clears its own floor.
// Taker is checked first because it is the only one that catches a spike, but it
// is only allowed when the edge survives the spread it has to cross.
// spotTakerBP returns the venue taker fee in bp, defaulting to 5 when unknown.
func spotTakerBP(sm spotMeta) float64 {
	if sm.takerBP > 0 {
		return sm.takerBP
	}
	return spotTakerFee
}

func pickMode(g gateCfg, dislocBP, spotSpreadBP, perpSpreadBP, spotTakerBP float64) (execMode, float64, bool) {
	// Dual taker pays two spreads and two taker fees: only for rare, large edges.
	if v := netEstimate(modeTakerBoth, dislocBP, spotSpreadBP, perpSpreadBP, spotTakerBP); v >= g.MinNetTaker {
		return modeTakerBoth, v, true
	}
	if v := netEstimate(modeMakerPerpTaker, dislocBP, spotSpreadBP, perpSpreadBP, spotTakerBP); v >= g.MinNetDefault {
		return modeMakerPerpTaker, v, true
	}
	return 0, 0, false
}

// pairEntry is everything the exit stage needs from the entry stage.
type pairEntry struct {
	perpQty, spotQty decimal.Decimal
	perpPx, spotPx   decimal.Decimal
	perpFee, spotFee decimal.Decimal
	perpID           int64
	spotIDs          []string
	tPerpFill        int64
	tSpotFill        int64
	perpMaker        bool
	spotMaker        bool
	requotes         int
	takerLegs        int
	tPlaceMS         int64
	latencyMS        int64
	gapMS            int64
	moveBP           float64
	spotSlipBP       float64
	basisEntry       float64
	reason           string
	mode             string
}

// spotFree returns the free balance of one MEXC asset. MEXC charges the
// commission of a BUY in the base asset, so the sellable amount is slightly
// below what we bought; selling the raw quantity fails with 30005 Oversold.
func spotFree(ctx context.Context, mc *mexc.Client, asset string) decimal.Decimal {
	acc, err := mc.Account(ctx)
	if err != nil || acc == nil {
		return decimal.Zero
	}
	for _, b := range acc.Balances {
		if b.Asset == asset {
			v, _ := decimal.NewFromString(b.Free)
			return v
		}
	}
	return decimal.Zero
}

// settleSpotOrder waits for a just-placed MEXC order to report its fill.
// MEXC regularly answers a MARKET order with executedQty=0 and fills it a moment
// later; treating that as a failure is what closed the perp while the spot leg
// was bought anyway (MANTRA 4917 and FOLKS 8 were stranded this way).
func settleSpotOrder(ctx context.Context, mc *mexc.Client, sym, id string, wait time.Duration) (decimal.Decimal, decimal.Decimal) {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		f, px, st := spotState(ctx, mc, sym, id)
		if f.IsPositive() {
			return f, px
		}
		if strings.EqualFold(st, "CANCELED") || strings.EqualFold(st, "EXPIRED") {
			return decimal.Zero, decimal.Zero
		}
		sleep(ctx, 200*time.Millisecond)
	}
	return decimal.Zero, decimal.Zero
}

// buySpot sends a market buy for exactly qty (already rounded to lot). Kept for
// the taker fallback and for --spot-taker.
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
	if !filled.IsPositive() {
		if f2, p2 := settleSpotOrder(ctx, mc, sym, o.OrderID, 2*time.Second); f2.IsPositive() {
			filled = f2
			if !p2.IsZero() {
				px = p2
			}
		}
	}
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
	if free := spotFree(ctx, mc, strings.TrimSuffix(sym, "USDT")); free.IsPositive() {
		// Sell everything we hold, floored to the lot. Keeping a fixed 0.1 %
		// left a whole lot behind on coarse-lot coins (1 coin can be dollars),
		// which then sat on the exchange as unsellable dust.
		if sellable := floorStep(free, lot); sellable.LessThan(remaining) {
			remaining = sellable
		}
	}
	if remaining.IsZero() {
		return decimal.Zero, decimal.Zero, decimal.Zero, nil, nil
	}
	price := ask
	if price.IsZero() {
		price = mid
	}
	placeMakerSell := func(px decimal.Decimal, tag string) (*mexc.Order, error) {
		return mc.PlaceOrder(ctx, mexc.OrderRequest{
			Symbol: sym, Side: "SELL", Type: "LIMIT_MAKER", Quantity: remaining.String(),
			Price: px.String(), NewClientOrderID: fmt.Sprintf("sx-%s-%d-%s", sym, time.Now().UnixMilli(), tag),
		})
	}
	o, lerr := placeMakerSell(price, "a")
	if lerr != nil && strings.Contains(errText(lerr), "30005") && remaining.GreaterThan(lot) {
		// The buy commission is taken in the base asset: one lot less is safe.
		remaining = floorStep(remaining.Sub(lot), lot)
		o, lerr = placeMakerSell(price, "c")
	}
	if lerr != nil {
		// A rejected post-only sell used to fall straight through to a market
		// sell without a word (AKE paid 36 bp of slippage that way). Retry one
		// tick above the ask, which is always post-only, and keep the reason.
		retryPx := price.Add(quoteTick(price))
		o2, lerr2 := placeMakerSell(retryPx, "b")
		if lerr2 == nil {
			o, lerr, price = o2, nil, retryPx
		} else {
			fmt.Printf("%s sellSpotExit: maker tu choi (%v), retry (%v) -> market\n", sym, lerr, lerr2)
		}
	}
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
				ppx := cur.AvgPrice()
				if ppx.IsZero() {
					ppx = price
				}
				fee = fee.Add(spotFee(ctx, mc, sym, o.OrderID))
				filled = now
				remaining = floorStep(qty, lot).Sub(filled)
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
		// A market sell into a thin book costs more than the whole edge
		// (LDO paid 8 bp fee + 17 bp slip). Leave the rest to the 5 s janitor,
		// which retries with a fresh book, and only cross when it is cheap.
		slip, e := spotSlipBP(ctx, mc, sym, remaining.Mul(price).InexactFloat64(), 20)
		if e != nil || slip > 15 {
			fmt.Printf("%s sellSpotExit: giu %s lai, so mong (%.1fbp)\n", sym, remaining, slip)
			return filled, px, fee, orderIDs, nil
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

// spotFee reads the commission actually charged for one MEXC order and values
// it in USDT. MEXC often charges in the base asset (or MX), so summing the raw
// commission mixed units and inflated the reported fee by an order of magnitude.
func spotFee(ctx context.Context, mc *mexc.Client, sym, orderID string) decimal.Decimal {
	base := strings.TrimSuffix(sym, "USDT")
	for i := 0; i < 3; i++ {
		trades, err := mc.MyTrades(ctx, sym, orderID, 20)
		if err == nil && len(trades) > 0 {
			fee := decimal.Zero
			for _, t := range trades {
				switch {
				case strings.EqualFold(t.CommissionAsset, "USDT"):
					fee = fee.Add(t.Commission)
				case strings.EqualFold(t.CommissionAsset, base):
					fee = fee.Add(t.Commission.Mul(t.Price))
				default:
					// MX/BNB discount token: value it at a conservative 0.1 % of
					// the traded notional instead of guessing a price.
					fee = fee.Add(t.QuoteQty.Mul(decimal.NewFromFloat(0.001)))
				}
			}
			return fee
		}
		sleep(ctx, 150*time.Millisecond)
	}
	return decimal.Zero
}

// insideTick returns a post-only price one tick better than the touch, so the
// order stands at the front of the queue instead of behind the whole level.
//
// Why this matters: measured 2026-11-29, 9 of 11 maker entries never filled in
// the 5 s window while resting at the best ask. The order was last in line
// behind the displayed size, so it only filled when a trade swept the entire
// level. One tick inside the spread costs a fraction of a basis point and makes
// any trade at the touch fill us first.
func insideTick(touch, tick, opposite decimal.Decimal, buy bool) decimal.Decimal {
	if tick.IsZero() {
		return touch
	}
	if buy {
		p := touch.Add(tick)
		if p.LessThan(opposite) {
			return p
		}
		return touch
	}
	p := touch.Sub(tick)
	if p.GreaterThan(opposite) {
		return p
	}
	return touch
}

// quoteTick infers the venue price step from the decimal scale of a quote. MEXC
// publishes prices already rounded to the tick, so the last digit is the step.
func quoteTick(px decimal.Decimal) decimal.Decimal {
	e := px.Exponent()
	if e >= 0 || e < -12 {
		return decimal.Zero
	}
	return decimal.New(1, e)
}

// perpSpreadBP is the perp spread in bp for the round-trip estimate.
func perpSpreadBP(spot, perp live.Quote) float64 { return perp.SpreadBP() }

// topUSDT is the notional standing at the best bid/ask, the amount that can be
// filled without eating into the next price level. Read from the websocket
// quote, so it costs nothing and reflects this second, not a snapshot from
// yesterday's universe scan.
func topUSDT(q live.Quote) float64 {
	bid := q.Bid.Mul(q.BidQty).InexactFloat64()
	ask := q.Ask.Mul(q.AskQty).InexactFloat64()
	if bid <= 0 || ask <= 0 {
		return 0
	}
	if bid < ask {
		return bid
	}
	return ask
}

// spotSlipBP returns the worst-side slippage, in basis points, of crossing the
// MEXC spot book with `usd` worth of order. Level 1 alone is a bad proxy: BULLA
// showed $14 at the touch while $200 cost 0.2 bp, because levels 2-4 sat less
// than 0.1 bp apart.
func spotSlipBP(ctx context.Context, mc *mexc.Client, sym string, usd float64, limit int) (float64, error) {
	d, err := mc.Depth(ctx, sym, limit)
	if err != nil {
		return 1e9, err
	}
	buy := walkSlip(d.Asks, usd, true)
	sell := walkSlip(d.Bids, usd, false)
	if buy > sell {
		return buy, nil
	}
	return sell, nil
}

// walkSlip returns the VWAP slippage in bp of taking `usd` from the levels.
func walkSlip(levels []mexc.DepthLevel, usd float64, buy bool) float64 {
	if len(levels) == 0 || usd <= 0 {
		return 1e9
	}
	first := levels[0].Price.InexactFloat64()
	if first <= 0 {
		return 1e9
	}
	rem, cost, got := usd, 0.0, 0.0
	for _, l := range levels {
		p, q := l.Price.InexactFloat64(), l.Qty.InexactFloat64()
		if p <= 0 || q <= 0 {
			continue
		}
		take := math.Min(rem, p*q)
		cost += take
		got += take / p
		rem -= take
		if rem <= 1e-9 {
			break
		}
	}
	if got <= 0 || rem > 1e-9 {
		// The visible book cannot absorb the size at any price: treat as worst.
		return 1e9
	}
	vwap := cost / got
	if buy {
		return (vwap/first - 1) * 10000
	}
	return (1 - vwap/first) * 10000
}

// spotState polls one MEXC order and reports what has actually filled.
func spotState(ctx context.Context, mc *mexc.Client, sym, id string) (filled, px decimal.Decimal, status string) {
	o, err := mc.GetOrder(ctx, sym, id, "")
	if err != nil || o == nil {
		return decimal.Zero, decimal.Zero, ""
	}
	return o.Executed(), o.AvgPrice(), o.Status
}

// cancelSpot cancels and then re-reads, because a cancel that races a fill must
// never be read as "nothing happened".
func cancelSpot(ctx context.Context, mc *mexc.Client, sym, id string) (filled, px decimal.Decimal) {
	_, _ = mc.CancelOrder(ctx, sym, id, "")
	filled, px, _ = spotState(ctx, mc, sym, id)
	return filled, px
}

// fallbackAction is what to do when only one leg of the pair filled.
type fallbackAction int

const (
	actMiss fallbackAction = iota
	actCompleteSpot
	actCompletePerp
	actUnwindPerp
	actUnwindSpot
)

// decideFallback is the whole safety rule of the dual-maker entry, kept pure so
// it can be tested without a venue: a leg that never fills must end flat, but
// the hedge is only completed while the dislocation that justified the entry is
// still there.
func decideFallback(perpFilled, spotFilled, stillGood bool) fallbackAction {
	switch {
	case perpFilled && spotFilled:
		return actMiss // caller treats the pair as complete
	case !perpFilled && !spotFilled:
		return actMiss
	case spotFilled:
		if stillGood {
			return actCompletePerp
		}
		return actUnwindSpot
	default:
		if stillGood {
			return actCompleteSpot
		}
		return actUnwindPerp
	}
}

// enterPair is the Phase 2B entry: both legs post-only at the same time.
//
// Why simultaneous: the spot leg is the expensive one (5 bp taker), so waiting
// for the perp fill first means the spot order arrives after the price moved
// and almost never earns the maker rebate. Placing both at once puts the spot
// bid in the queue at the moment the dislocation exists.
//
// Why the fallback is bounded: a leg that never fills must not become a naked
// position, but it also must not turn every attempt into a taker. The order is
// maker 5s -> maker re-quote 3s -> at most one taker leg, and only while the
// dislocation is still above the gate.
// enterPair picks the execution mode. Dual maker is retired: it needed both
// legs to fill, which almost never happened, and the waiting time cost more in
// slippage than the maker rebate saved.
func enterPair(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, st *stats,
	si *binance.SymbolInfo, sm spotMeta, sig *signal.Live, sym string, g gateCfg,
	mode execMode, step, tick, minNotional decimal.Decimal, z, disloc float64) (*pairEntry, bool) {

	switch mode {
	case modeTakerBoth:
		return enterTakerPair(ctx, btc, mc, st, si, sm, sig, sym, g, step, minNotional, z, disloc)
	default:
		return enterPerpMakerSpotTaker(ctx, btc, mc, st, si, sm, sig, sym, g, step, tick, minNotional, z, disloc)
	}
}

// enterDualMaker is the retired two-sided maker path, kept only as a reference.
func enterDualMaker(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, st *stats,
	si *binance.SymbolInfo, sm spotMeta, sig *signal.Live, sym string, g gateCfg,
	mode execMode, step, tick, minNotional decimal.Decimal, z, disloc float64) (*pairEntry, bool) {

	snapMS := time.Now().UnixMilli()
	spot, perp, err := sig.Snapshot(snapMS)
	if err != nil {
		st.error(sym, err.Error())
		return nil, false
	}
	// MEXC must be reachable, otherwise the perp leg would be naked.
	if !st.mexcOK() {
		st.skip(sym, "MEXC REST dang loi")
		return nil, false
	}
	// Liquidity is checked here, on the live book, instead of being baked into
	// the universe snapshot hours earlier.
	if g.MinTopMult > 0 {
		need := g.Size.Mul(decimal.NewFromFloat(g.MinTopMult)).InexactFloat64()
		if t := topUSDT(spot); t < need {
			st.skip(sym, fmt.Sprintf("top spot %.0f$ < %.0f$", t, need))
			return nil, false
		}
		if t := topUSDT(perp); t < need {
			st.skip(sym, fmt.Sprintf("top perp %.0f$ < %.0f$", t, need))
			return nil, false
		}
	}
	// Level 1 is a floor, not the depth: a book can show $14 at the touch and
	// still absorb $200 inside 1 bp. Maker entry itself never crosses, but the
	// taker fallback and the spot exit do, so require the real book to swallow
	// the order within a small slippage budget.
	if g.MaxEntrySlipBP > 0 {
		bp, derr := spotSlipBP(ctx, mc, sym, g.Size.InexactFloat64(), 20)
		if derr != nil {
			st.skip(sym, "depth loi: "+derr.Error())
			return nil, false
		}
		if bp > g.MaxEntrySlipBP {
			st.skip(sym, fmt.Sprintf("depth slip %.1fbp > %.0f", bp, g.MaxEntrySlipBP))
			return nil, false
		}
		// Round trip: we cross this book on the way out as well, and pay fees on
		// both legs. A dislocation smaller than that is a guaranteed loss, which
		// is exactly what the first 8 pairs showed.
		need := 2*bp + 2*perpSpreadBP(spot, perp) + 15
		if disloc < need {
			st.skip(sym, fmt.Sprintf("chi phí vòng %.0fbp > disloc %.0fbp", need, disloc))
			return nil, false
		}
	}

	perpTouch := floorToTick(perp.Ask, tick)
	perpPx := insideTick(perpTouch, tick, perp.Bid, false)
	if perpPx.IsZero() {
		return nil, false
	}
	spotTouch := spot.Bid
	spotPx := insideTick(spotTouch, quoteTick(spotTouch), spot.Ask, true)
	perpQty, spotQty, okQty := pairQty(g.Size, perpPx, step, sm.lot, minNotional)
	if !okQty || spotPx.IsZero() {
		return nil, false
	}
	if spotQty.Mul(spotPx).LessThan(decimal.NewFromInt(1)) {
		return nil, false
	}

	st.skip(sym, "")
	st.attempt(sym)
	ent := &pairEntry{perpPx: perpPx, spotPx: spotPx, basisEntry: signal.BasisBP(spot, perp), mode: "dual-maker"}
	// Diagnostics: record the touch, the price actually sent, whether the
	// improvement survived, and which leg filled first. Without this an attempt
	// can only report "miss", which is how 11 attempts were spent guessing.
	var spotFallback, perpFallback bool
	var legFirst string
	var legGapMS int64
	att := func(result, reason string, orderID int64) store.Attempt {
		return store.Attempt{
			RunID: runIDOf(st), Coin: sym, TMS: snapMS, Z: z, DislocBP: disloc,
			Result: result, Reason: reason, OrderID: orderID,
			Mode:    ent.mode,
			PxTouch: perpTouch.String(), PxUsed: perpPx.String(),
			SpotTouch: spotTouch.String(), SpotUsed: spotPx.String(),
			Improved: !perpPx.Equal(perpTouch) || !spotPx.Equal(spotTouch),
			Fallback: spotFallback || perpFallback,
			LegFirst: legFirst, LegGapMS: legGapMS, TakerLegs: ent.takerLegs,
		}
	}
	// The spot order goes first: if MEXC rejects it nothing is at risk yet.
	sID := fmt.Sprintf("eb-%s-%d", sym, time.Now().UnixMilli())
	placeSpot := func(px decimal.Decimal, id string) (*mexc.Order, error) {
		return mc.PlaceOrder(ctx, mexc.OrderRequest{
			Symbol: sym, Side: "BUY", Type: "LIMIT_MAKER", Quantity: spotQty.String(),
			Price: px.String(), NewClientOrderID: id,
		})
	}
	sOrd, sErr := placeSpot(spotPx, sID)
	if sErr != nil && !spotPx.Equal(spot.Bid) {
		// The improved price was rejected (step not aligned): fall back to the
		// plain touch rather than losing the attempt.
		spotPx = spot.Bid
		spotFallback = true
		sOrd, sErr = placeSpot(spotPx, sID+"r")
	}
	if sErr != nil {
		st.logAttempt(att("reject", "spot maker: "+sErr.Error(), 0))
		return nil, false
	}
	ent.spotIDs = append(ent.spotIDs, sOrd.OrderID)

	placePerp := func(px decimal.Decimal) (*binance.TradeOrder, error) {
		return btc.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(perpQty, si.QuantityPrecision), Price: format(px, priceDec(si)),
			NewClientOrderID: fmt.Sprintf("%s-%d", sym, time.Now().UnixMilli()),
		})
	}
	pOrd, pErr := placePerp(perpPx)
	if pErr != nil {
		if plain := floorToTick(perp.Ask, tick); !plain.IsZero() && !plain.Equal(perpPx) {
			perpPx = plain
			perpFallback = true
			pOrd, pErr = placePerp(perpPx)
		}
	}
	if pErr != nil {
		// The perp leg never existed: flatten whatever spot filled right away.
		sf, _ := cancelSpot(ctx, mc, sym, sOrd.OrderID)
		if sf.IsPositive() {
			_, _, _ = unwindSpot(ctx, mc, st, sym, sf, spot.Mid())
		}
		st.error(sym, pErr.Error())
		st.logAttempt(att("reject", "perp: "+pErr.Error(), 0))
		return nil, false
	}
	ent.perpID = pOrd.OrderID
	ent.tPlaceMS = time.Now().UnixMilli()
	ent.latencyMS = ent.tPlaceMS - perp.RecvMS
	st.activeOn(sym, perpPx, ent.tPlaceMS, disloc, pOrd.OrderID)
	// Every early return from here on is a failed entry: it must clear the
	// flag, otherwise the dashboard keeps a ghost position forever.
	entered := false
	defer func() {
		if !entered {
			st.activeOff(sym)
		}
	}()

	// Phase 1: hold both maker orders.
	pFill, sFill, pPx, sPx, tP, tS := pollPair(ctx, btc, mc, sym, pOrd.OrderID, sOrd.OrderID, g.EntryWait)
	switch {
	case pFill.IsPositive() && !sFill.IsPositive():
		legFirst = "perp"
	case sFill.IsPositive() && !pFill.IsPositive():
		legFirst = "spot"
	}
	if tP > 0 && tS > 0 {
		legGapMS = tP - tS
		if legGapMS < 0 {
			legGapMS = -legGapMS
		}
	}
	if pFill.IsPositive() && sFill.IsPositive() {
		e2, ok2 := finishEntry(ctx, btc, mc, st, ent, sm, sym, spot, perp, g, si, pFill, sFill, pPx, sPx, tP, tS)
		entered = ok2
		return e2, ok2
	}

	// Phase 2: one side only. Cancel the empty one and re-quote it once at the
	// new best price. The dislocation rarely survives long, so chasing beyond
	// one re-quote just pays the spread twice.
	if pFill.IsPositive() != sFill.IsPositive() {
		ent.requotes = 1
		if pFill.IsPositive() {
			if f, px := cancelSpot(ctx, mc, sym, sOrd.OrderID); f.IsPositive() {
				sFill, sPx, tS = f, px, time.Now().UnixMilli()
			}
			// No re-quote: measured spot entry slippage was 26-64 bp because the
			// hedge waited 3-8 s after the perp filled. Completing at market right
			// away costs ~5 bp plus half a spread, far less than the drift.
		} else {
			co, cerr := btc.CancelOrder(ctx, sym, pOrd.OrderID)
			if cerr == nil && co != nil && co.Executed().IsPositive() {
				// Cancel raced a fill: the pair is complete after all.
				pFill = co.Executed()
				if v, _ := decimal.NewFromString(co.AvgPrice); !v.IsZero() {
					pPx = v
				}
				tP = time.Now().UnixMilli()
			}
			if !pFill.IsPositive() {
				if p2, _, e := sig.Snapshot(time.Now().UnixMilli()); e == nil && !p2.Ask.IsZero() {
					px := floorToTick(p2.Ask, tick)
					o2, e2 := btc.PlaceOrder(ctx, binance.OrderRequest{
						Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
						Quantity: format(perpQty, si.QuantityPrecision), Price: format(px, priceDec(si)),
						NewClientOrderID: fmt.Sprintf("er-%s-%d", sym, time.Now().UnixMilli()),
					})
					if e2 == nil {
						f := waitFill(ctx, btc, sym, o2.OrderID, g.RequoteWait)
						if f != nil && f.Executed().IsPositive() {
							pFill = f.Executed()
							if v, _ := decimal.NewFromString(f.AvgPrice); !v.IsZero() {
								pPx = v
							}
							tP = time.Now().UnixMilli()
							ent.perpID = o2.OrderID
						} else {
							_, _ = btc.CancelOrder(ctx, sym, o2.OrderID)
						}
					}
				}
			}
		}
	}

	// Cancel whatever is still open and read the truth back from the venue. A
	// cancel can race a fill, and reporting "miss" on a real fill is how a
	// naked leg appears.
	if !pFill.IsPositive() {
		if co, cerr := btc.CancelOrder(ctx, sym, pOrd.OrderID); cerr == nil && co != nil && co.Executed().IsPositive() {
			pFill = co.Executed()
			if v, _ := decimal.NewFromString(co.AvgPrice); !v.IsZero() {
				pPx = v
			}
			tP = time.Now().UnixMilli()
		}
	}
	if !sFill.IsPositive() {
		if f, px := cancelSpot(ctx, mc, sym, sOrd.OrderID); f.IsPositive() {
			sFill, sPx, tS = f, px, time.Now().UnixMilli()
		}
	}
	if pFill.IsPositive() && sFill.IsPositive() {
		e2, ok2 := finishEntry(ctx, btc, mc, st, ent, sm, sym, spot, perp, g, si, pFill, sFill, pPx, sPx, tP, tS)
		entered = ok2
		return e2, ok2
	}

	// Phase 3: still one-legged. Complete the hedge only while the edge that
	// justified the entry is still there; otherwise flatten what we hold.
	_, nowDisloc, spNow, ppNow, eErr := sig.Evaluate(time.Now().UnixMilli())
	stillGood := eErr == nil && nowDisloc >= g.MinDislocBP

	switch decideFallback(pFill.IsPositive(), sFill.IsPositive(), stillGood) {
	case actCompleteSpot, actUnwindPerp:
		if stillGood {
			ent.takerLegs = 1
			f, px, fee, _, herr := buySpot(ctx, mc, sym, pFill, sm.lot, spNow.Mid())
			if herr != nil || f.IsZero() {
				// Cannot hedge: never leave a naked short, and never leave a
				// spot long behind if the hedge landed after our timeout.
				co, cerr := closeMarket(ctx, btc, sym, pFill, si.QuantityPrecision)
				cpx, cfee := orderFill(co, cerr, ppNow.Bid, pFill)
				if ff, _ := settleSpotOrder(ctx, mc, sym, sOrd.OrderID, time.Second); ff.IsPositive() {
					_, _, _ = unwindSpot(ctx, mc, st, sym, ff, spNow.Bid)
				}
				st.recordAborted(sym, z, disloc, "perp", pFill, pPx, cpx, ent.perpFee, cfee,
					"hedge_fail", pOrd.OrderID)
				st.hedgeFail()
				st.error(sym, "hedge fail: "+errText(herr))
				st.logAttempt(att("reject", "hedge fail: spot market", pOrd.OrderID))
				return nil, false
			}
			sFill, sPx, ent.spotFee = f, px, fee
			tS = time.Now().UnixMilli()
		} else {
			ent.reason = "disloc_gone"
			closeO, cerr := closeMarket(ctx, btc, sym, pFill, si.QuantityPrecision)
			cpx, cfee := orderFill(closeO, cerr, ppNow.Bid, pFill)
			st.recordAborted(sym, z, disloc, "perp", pFill, pPx, cpx, ent.perpFee, cfee,
				"unwind", pOrd.OrderID)
			st.logAttempt(att("unwind",
				fmt.Sprintf("perp filled, spot not; disloc %.1f < %.0f", nowDisloc, g.MinDislocBP),
				pOrd.OrderID))
			return nil, false
		}
	case actCompletePerp, actUnwindSpot:
		if stillGood {
			ent.takerLegs = 1
			px := floorToTick(ppNow.Bid, tick)
			o, oerr := btc.PlaceOrder(ctx, binance.OrderRequest{
				Symbol: sym, Side: "SELL", Type: "MARKET",
				Quantity:         format(pFillIfZero(pFill, spotQty, sm.lot), si.QuantityPrecision),
				NewClientOrderID: fmt.Sprintf("eph-%s-%d", sym, time.Now().UnixMilli()),
			})
			if oerr != nil {
				_, _, _ = unwindSpot(ctx, mc, st, sym, sFill, spNow.Bid)
				st.hedgeFail()
				st.logAttempt(att("reject", "hedge fail: perp market: "+oerr.Error(), 0))
				return nil, false
			}
			_ = px
			f := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
			if f == nil || !f.Executed().IsPositive() {
				_, _, _ = unwindSpot(ctx, mc, st, sym, sFill, spNow.Bid)
				st.hedgeFail()
				return nil, false
			}
			pFill = f.Executed()
			if v, _ := decimal.NewFromString(f.AvgPrice); !v.IsZero() {
				pPx = v
			}
			ent.perpID = o.OrderID
			tP = time.Now().UnixMilli()
		} else {
			ent.reason = "disloc_gone"
			okU, upx, ufee := unwindSpot(ctx, mc, st, sym, sFill, spNow.Bid)
			if !okU {
				ent.reason = "unwind_failed"
			}
			st.recordAborted(sym, z, disloc, "spot", sFill, sPx, upx, ent.spotFee, ufee,
				"unwind", 0)
			st.logAttempt(att("unwind",
				fmt.Sprintf("spot filled, perp not; disloc %.1f < %.0f", nowDisloc, g.MinDislocBP), 0))
			return nil, false
		}
	default:
		// Both orders were cancelled above and neither filled.
		st.logAttempt(att("miss",
			fmt.Sprintf("no fill trong %s + %s", g.EntryWait, g.RequoteWait), pOrd.OrderID))
		return nil, false
	}

	e2, ok2 := finishEntry(ctx, btc, mc, st, ent, sm, sym, spot, perp, g, si, pFill, sFill, pPx, sPx, tP, tS)
	entered = ok2
	return e2, ok2
}

// enterTakerPair takes both legs with market orders, back to back. This is the
// only way to capture a dislocation that lives for a second: the maker path
// measures its fill in seconds, and by then the spike is gone.
func enterTakerPair(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, st *stats,
	si *binance.SymbolInfo, sm spotMeta, sig *signal.Live, sym string, g gateCfg,
	step, minNotional decimal.Decimal, z, disloc float64) (*pairEntry, bool) {

	snapMS := time.Now().UnixMilli()
	spot, perp, err := sig.Snapshot(snapMS)
	if err != nil {
		st.error(sym, err.Error())
		return nil, false
	}
	if !st.mexcOK() {
		st.skip(sym, "MEXC REST đang lỗi")
		return nil, false
	}
	// Dual taker pays two spreads and needs real depth: SIREN went in on a
	// shallow top and exited 1 % below mid.
	need := g.Size.Mul(decimal.NewFromInt(10)).InexactFloat64()
	if topUSDT(spot) < need || topUSDT(perp) < need {
		st.skip(sym, "sổ mỏng cho taker 2 chân (cần top ≥ 10× size)")
		return nil, false
	}
	if g.MaxEntrySlipBP > 0 {
		bp, derr := spotSlipBP(ctx, mc, sym, g.Size.InexactFloat64(), 20)
		if derr != nil || bp > 3 {
			st.skip(sym, fmt.Sprintf("depth slip %.1fbp cho taker", bp))
			return nil, false
		}
		fees := spotTakerBP(sm) + perpTakerFee + perpMakerFee
		slip := st.slipFloor(sym, bp)
		round := (slip + slip + fees + exitResidualBP + slipBufferBP) * 1.3
		if disloc < round {
			st.skip(sym, fmt.Sprintf("chi phi vong %.0fbp > disloc %.0fbp", round, disloc))
			return nil, false
		}
	}

	perpQty, spotQty, okQty := pairQty(g.Size, perp.Bid, step, sm.lot, minNotional)
	if !okQty {
		return nil, false
	}

	st.attempt(sym)
	ent := &pairEntry{mode: modeTakerBoth.String(), basisEntry: signal.BasisBP(spot, perp)}
	baseAtt := func(result, reason string) store.Attempt {
		return store.Attempt{
			RunID: runIDOf(st), Coin: sym, TMS: snapMS, Z: z, DislocBP: disloc,
			Result: result, Reason: reason, Mode: ent.mode,
			PxTouch: perp.Ask.String(), PxUsed: perp.Bid.String(),
			SpotTouch: spot.Bid.String(), SpotUsed: spot.Ask.String(),
			TakerLegs: 2,
		}
	}

	// Spot first: if the hedge fails we are left long spot, which cannot be
	// liquidated, instead of naked short perp.
	sf, spx, sfee, sid, serr := buySpot(ctx, mc, sym, spotQty, sm.lot, spot.Mid())
	if serr != nil || sf.IsZero() {
		st.logAttempt(baseAtt("reject", "taker spot: "+errText(serr)))
		return nil, false
	}
	tSpot := time.Now().UnixMilli()
	ent.spotIDs = append(ent.spotIDs, sid)
	ent.spotFee = sfee

	o, perr := btc.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "SELL", Type: "MARKET",
		Quantity:         format(perpQty, si.QuantityPrecision),
		NewClientOrderID: fmt.Sprintf("tp-%s-%d", sym, time.Now().UnixMilli()),
	})
	if perr != nil {
		_, _, _ = unwindSpot(ctx, mc, st, sym, sf, spot.Bid)
		st.logAttempt(baseAtt("reject", "taker perp: "+perr.Error()))
		return nil, false
	}
	f := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
	if f == nil || !f.Executed().IsPositive() {
		_, _, _ = unwindSpot(ctx, mc, st, sym, sf, spot.Bid)
		st.logAttempt(baseAtt("reject", "taker perp không khớp trong 2s"))
		return nil, false
	}
	tPerp := time.Now().UnixMilli()

	pf, _ := decimal.NewFromString(f.AvgPrice)
	if pf.IsZero() {
		pf = perp.Bid
	}
	perpFill := f.Executed()
	notional := pf.Mul(perpFill)
	maker, fee := settleFees(ctx, btc, sym, o.OrderID, perpTakerFee, notional)

	// A partial spot fill would leave us slightly short: top it up once.
	if sf.LessThan(spotQty.Mul(decimal.NewFromFloat(0.98))) {
		missing := spotQty.Sub(sf)
		if f2, px2, fee2, sid2, e2 := buySpot(ctx, mc, sym, missing, sm.lot, spot.Mid()); e2 == nil && f2.IsPositive() {
			total := sf.Add(f2)
			if total.IsPositive() && !spx.IsZero() {
				spx = spx.Mul(sf).Add(px2.Mul(f2)).Div(total)
			}
			sf = total
			sfee = sfee.Add(fee2)
			if sid2 != "" {
				ent.spotIDs = append(ent.spotIDs, sid2)
			}
		}
	}

	ent.perpQty, ent.perpPx = perpFill, pf
	ent.spotQty, ent.spotPx = sf, spx
	ent.perpFee, ent.perpMaker = fee, maker
	entered := false
	defer func() {
		if !entered {
			st.activeOff(sym)
		}
	}()
	ent.perpID = o.OrderID
	ent.tPerpFill, ent.tSpotFill = tPerp, tSpot
	ent.tPlaceMS = snapMS
	ent.latencyMS = tSpot - spot.RecvMS
	ent.takerLegs = 2
	ent.gapMS = tPerp - tSpot
	if !spot.Mid().IsZero() && !spx.IsZero() {
		ent.spotSlipBP = spx.Sub(spot.Mid()).Div(spot.Mid()).Mul(decimal.NewFromInt(10000)).InexactFloat64()
	}
	st.activeOn(sym, pf, snapMS, disloc, o.OrderID)
	entered = true
	return ent, true
}

// enterPerpMakerSpotTaker is the default entry: sell perp post-only, and the
// moment it fills buy the spot hedge at market. Only one leg has to fill, and
// the hedge happens in the same second, so the spot price has no time to run.
func enterPerpMakerSpotTaker(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, st *stats,
	si *binance.SymbolInfo, sm spotMeta, sig *signal.Live, sym string, g gateCfg,
	step, tick, minNotional decimal.Decimal, z, disloc float64) (*pairEntry, bool) {

	snapMS := time.Now().UnixMilli()
	spot, perp, err := sig.Snapshot(snapMS)
	if err != nil {
		st.error(sym, err.Error())
		return nil, false
	}
	if !st.mexcOK() {
		st.skip(sym, "MEXC REST đang lỗi")
		return nil, false
	}
	// The spot leg will cross the book, so it needs real depth at the touch.
	need := g.Size.Mul(decimal.NewFromInt(3)).InexactFloat64()
	if topUSDT(spot) < need {
		st.skip(sym, "sổ spot mỏng cho taker (cần top ≥ 3× size)")
		return nil, false
	}
	if g.MinTopMult > 0 && topUSDT(perp) < g.Size.Mul(decimal.NewFromFloat(g.MinTopMult)).InexactFloat64() {
		st.skip(sym, "sổ perp mỏng")
		return nil, false
	}
	if g.MaxEntrySlipBP > 0 {
		bp, derr := spotSlipBP(ctx, mc, sym, g.Size.InexactFloat64(), 20)
		if derr != nil {
			st.skip(sym, "depth loi: "+derr.Error())
			return nil, false
		}
		if bp > g.MaxEntrySlipBP {
			st.skip(sym, fmt.Sprintf("depth slip %.1fbp > %.0f", bp, g.MaxEntrySlipBP))
			return nil, false
		}
		// Round trip in both directions: cross the spot book on the way in and
		// again on the way out, pay the real taker fee, give up the residual we
		// always leave, and require a 30 % margin.
		fees := spotTakerBP(sm) + 2*perpMakerFee
		slip := st.slipFloor(sym, bp)
		round := (slip + slip + fees + exitResidualBP + slipBufferBP) * 1.3
		if disloc < round {
			st.skip(sym, fmt.Sprintf("chi phí vòng %.0fbp > disloc %.0fbp", round, disloc))
			return nil, false
		}
	}

	perpTouch := floorToTick(perp.Ask, tick)
	perpPx := insideTick(perpTouch, tick, perp.Bid, false)
	if perpPx.IsZero() {
		return nil, false
	}
	perpQty, spotQty, okQty := pairQty(g.Size, perpPx, step, sm.lot, minNotional)
	if !okQty {
		return nil, false
	}

	st.attempt(sym)
	ent := &pairEntry{perpPx: perpPx, spotPx: spot.Bid,
		basisEntry: signal.BasisBP(spot, perp), mode: modeMakerPerpTaker.String()}
	att := func(result, reason string, orderID int64) store.Attempt {
		return store.Attempt{
			RunID: runIDOf(st), Coin: sym, TMS: snapMS, Z: z, DislocBP: disloc,
			Result: result, Reason: reason, OrderID: orderID, Mode: ent.mode,
			PxTouch: perpTouch.String(), PxUsed: perpPx.String(),
			SpotTouch: spot.Bid.String(), SpotUsed: spot.Ask.String(),
		}
	}

	place := func(px decimal.Decimal) (*binance.TradeOrder, error) {
		return btc.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(perpQty, si.QuantityPrecision), Price: format(px, priceDec(si)),
			NewClientOrderID: fmt.Sprintf("pm-%s-%d", sym, time.Now().UnixMilli()),
		})
	}
	o, perr := place(perpPx)
	if perr != nil && !perpPx.Equal(perpTouch) {
		perpPx = perpTouch
		o, perr = place(perpPx)
	}
	if perr != nil {
		st.logAttempt(att("reject", "perp maker: "+perr.Error(), 0))
		return nil, false
	}
	ent.perpID = o.OrderID
	ent.tPlaceMS = time.Now().UnixMilli()
	ent.latencyMS = ent.tPlaceMS - perp.RecvMS
	st.activeOn(sym, perpPx, ent.tPlaceMS, disloc, o.OrderID)
	entered := false
	defer func() {
		if !entered {
			st.activeOff(sym)
		}
	}()

	fill := waitFill(ctx, btc, sym, o.OrderID, g.EntryWait)
	if fill == nil || !fill.Executed().IsPositive() {
		if co, cerr := btc.CancelOrder(ctx, sym, o.OrderID); cerr == nil && co != nil && co.Executed().IsPositive() {
			fill = co
		} else {
			st.logAttempt(att("miss", fmt.Sprintf("perp không khớp trong %s", g.EntryWait), o.OrderID))
			return nil, false
		}
	}
	tFill := time.Now().UnixMilli()
	pf, _ := decimal.NewFromString(fill.AvgPrice)
	if pf.IsZero() {
		pf = perpPx
	}
	perpFill := fill.Executed()
	// A GTX order can fill partially. Hedging the intended size would leave an
	// unhedged long spot (AUSDT: 137 filled, 167 bought). Cancel the rest and
	// hedge exactly what filled.
	if perpFill.LessThan(perpQty) {
		_, _ = btc.CancelOrder(ctx, sym, o.OrderID)
		spotQty = floorStep(perpFill, sm.lot)
		if spotQty.IsZero() {
			_, _ = closeMarket(ctx, btc, sym, perpFill, si.QuantityPrecision)
			return nil, false
		}
	}
	notional := pf.Mul(perpFill)
	maker, fee := settleFees(ctx, btc, sym, o.OrderID, perpMakerFee, notional)
	if !maker {
		_, _ = closeMarket(ctx, btc, sym, perpFill, si.QuantityPrecision)
		st.error(sym, "ENTRY TAKER — dừng coin này")
		st.logAttempt(att("reject", "perp vào bằng taker", o.OrderID))
		return nil, false
	}

	// The perp may have taken seconds to fill. If the spot has moved with it,
	// the dislocation we wanted is gone: buying now would pay the convergence.
	// LDO filled the perp, spot ran 98 bp, and the hedged pair lost 75 bp.
	if _, nowDisloc, spNow, _, e := sig.Evaluate(time.Now().UnixMilli()); e == nil {
		// A parallel move keeps the basis intact but makes the hedge price far
		// from the signal price: RIVER bought spot 88 bp above the mid we sized
		// against. Judge the spot move itself, not just the dislocation.
		ran := 0.0
		if sm := spot.Mid(); !sm.IsZero() && !spNow.Mid().IsZero() {
			ran = spNow.Mid().Sub(sm).Div(sm).Mul(decimal.NewFromInt(10000)).InexactFloat64()
		}
		if nowDisloc < g.MinDislocBP || nowDisloc < disloc-20 || ran > 15 {
			co, cerr := closeMarket(ctx, btc, sym, perpFill, si.QuantityPrecision)
			cpx, cfee := orderFill(co, cerr, perp.Bid, perpFill)
			st.recordAborted(sym, z, disloc, "perp", perpFill, pf, cpx, fee, cfee, "edge_gone", o.OrderID)
			st.logAttempt(att("unwind", fmt.Sprintf("edge tan (disloc %.0f -> %.0f, spot chay %.0fbp) — huỷ cặp", disloc, nowDisloc, ran), o.OrderID))
			return nil, false
		}
	}

	// Re-check the book at the exact moment we are about to cross it. The gate
	// read it before the order; AKE still slipped 46 bp because the book moved
	// in the meantime. If it is no longer cheap, unwind instead of chasing.
	if g.MaxEntrySlipBP > 0 {
		if nowSlip, e := spotSlipBP(ctx, mc, sym, g.Size.InexactFloat64(), 20); e != nil || nowSlip > g.MaxEntrySlipBP {
			co, cerr := closeMarket(ctx, btc, sym, perpFill, si.QuantityPrecision)
			cpx, cfee := orderFill(co, cerr, perp.Bid, perpFill)
			st.recordAborted(sym, z, disloc, "perp", perpFill, pf, cpx, fee, cfee, "book_gone", o.OrderID)
			st.logAttempt(att("unwind", fmt.Sprintf("sổ spot xấu (%.0fbp) — huỷ cặp", nowSlip), o.OrderID))
			return nil, false
		}
	}

	// Hedge now, at market: every second of delay was measured as tens of bp.
	sf, spx, sfee, sid, herr := buySpot(ctx, mc, sym, spotQty, sm.lot, spot.Mid())
	if herr != nil || sf.IsZero() {
		co, cerr := closeMarket(ctx, btc, sym, perpFill, si.QuantityPrecision)
		cpx, cfee := orderFill(co, cerr, perp.Bid, perpFill)
		ff := decimal.Zero
		if sid != "" {
			ff, _ = settleSpotOrder(ctx, mc, sym, sid, time.Second)
		}
		if ff.IsPositive() {
			_, _, _ = unwindSpot(ctx, mc, st, sym, ff, spot.Bid)
		}
		st.recordAborted(sym, z, disloc, "perp", perpFill, pf, cpx, fee, cfee, "hedge_fail", o.OrderID)
		st.hedgeFail()
		st.error(sym, "hedge fail: "+errText(herr))
		st.logAttempt(att("reject", "hedge fail: spot market "+errText(herr), o.OrderID))
		return nil, false
	}

	ent.perpQty, ent.perpPx = perpFill, pf
	ent.spotQty, ent.spotPx = sf, spx
	ent.perpFee, ent.perpMaker = fee, maker
	ent.spotFee = sfee
	if sid != "" {
		ent.spotIDs = append(ent.spotIDs, sid)
	}
	ent.tPerpFill, ent.tSpotFill = tFill, time.Now().UnixMilli()
	ent.gapMS = ent.tSpotFill - tFill
	ent.takerLegs = 1
	if !spot.Mid().IsZero() && !spx.IsZero() {
		ent.spotSlipBP = spx.Sub(spot.Mid()).Div(spot.Mid()).Mul(decimal.NewFromInt(10000)).InexactFloat64()
	}
	entered = true
	return ent, true
}

// finishEntry trims any hedge mismatch and settles the real fees.
func finishEntry(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, st *stats,
	ent *pairEntry, sm spotMeta, sym string, spot, perp live.Quote, g gateCfg, si *binance.SymbolInfo,
	pFill, sFill, pPx, sPx decimal.Decimal, tP, tS int64) (*pairEntry, bool) {

	// The two legs were sized off the same notional but from different steps,
	// so one lot can differ. Buy/sell that lot back rather than run a slightly
	// off-ratio hedge.
	if sFill.LessThan(pFill.Mul(decimal.NewFromFloat(0.98))) {
		delta := pFill.Sub(sFill)
		f, px, fee, _, herr := buySpot(ctx, mc, sym, delta, sm.lot, spot.Mid())
		if herr == nil && f.IsPositive() {
			sFill = sFill.Add(f)
			ent.spotFee = ent.spotFee.Add(fee)
			if !px.IsZero() && !sPx.IsZero() {
				sPx = sPx.Mul(sFill.Sub(f)).Add(px.Mul(f)).Div(sFill)
			}
			ent.takerLegs++
		}
	}

	ent.perpQty, ent.spotQty = pFill, sFill
	ent.perpPx, ent.spotPx = pPx, sPx
	ent.tPerpFill, ent.tSpotFill = tP, tS
	ent.gapMS = tP - tS
	if ent.gapMS < 0 {
		ent.gapMS = -ent.gapMS
	}
	if !spot.Mid().IsZero() {
		ent.spotSlipBP = sPx.Sub(spot.Mid()).Div(spot.Mid()).Mul(decimal.NewFromInt(10000)).InexactFloat64()
	}
	notional := pPx.Mul(pFill)
	makerIn, entryFee := settleFees(ctx, btc, sym, ent.perpID, 2, notional)
	ent.perpMaker = makerIn
	ent.perpFee = entryFee
	if !makerIn && ent.mode != modeTakerBoth.String() {
		// A GTX order that came back taker means the exchange ignored
		// post-only; flatten and stop using this coin.
		_, _ = closeMarket(ctx, btc, sym, pFill, si.QuantityPrecision)
		st.error(sym, "ENTRY TAKER — dừng coin này")
		return nil, false
	}
	// Spot maker fee: 0 on MEXC, so a non-zero commission means the order
	// actually crossed. Record it either way; the waterfall uses the real fee.
	if ent.spotFee.IsZero() {
		for _, id := range ent.spotIDs {
			ent.spotFee = ent.spotFee.Add(spotFee(ctx, mc, sym, id))
		}
	}
	ent.spotMaker = ent.spotFee.IsZero()
	return ent, true
}

// pollPair watches both orders until both are filled or the window closes.
func pollPair(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, sym string,
	perpID int64, spotID string, wait time.Duration) (pF, sF, pPx, sPx decimal.Decimal, tP, tS int64) {

	deadline := time.Now().Add(wait)
	for {
		// 400 ms: with 8 concurrent entries this is 20 req/s per venue, inside
		// the documented order-query limits. 250 ms would spike past them.
		sleep(ctx, 400*time.Millisecond)
		now := time.Now().UnixMilli()
		if pF.IsZero() {
			if o, err := btc.GetOrder(ctx, sym, perpID); err == nil && o != nil {
				if x := o.Executed(); x.IsPositive() {
					pF = x
					tP = now
					if v, _ := decimal.NewFromString(o.AvgPrice); !v.IsZero() {
						pPx = v
					}
				}
			}
		}
		if sF.IsZero() {
			if f, px, _ := spotState(ctx, mc, sym, spotID); f.IsPositive() {
				sF, tS = f, now
				if !px.IsZero() {
					sPx = px
				}
			}
		}
		if (pF.IsPositive() && sF.IsPositive()) || time.Now().After(deadline) {
			return
		}
	}
}

// waitSpotFill waits for one MEXC order to fill within the window.
func waitSpotFill(ctx context.Context, mc *mexc.Client, sym, id string, wait time.Duration) (decimal.Decimal, decimal.Decimal, int64) {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		sleep(ctx, 400*time.Millisecond)
		f, px, st := spotState(ctx, mc, sym, id)
		if f.IsPositive() {
			return f, px, time.Now().UnixMilli()
		}
		if strings.EqualFold(st, "CANCELED") || strings.EqualFold(st, "EXPIRED") {
			return decimal.Zero, decimal.Zero, 0
		}
	}
	return decimal.Zero, decimal.Zero, 0
}

// unwindSpot sells a spot long that must never be left open. Three tries, then
// it goes on the pending list and the janitor keeps retrying every 5 s: a failed
// unwind is never swallowed again (it left 145.8 OP unhedged on 2026-11-29).
func unwindSpot(ctx context.Context, mc *mexc.Client, st *stats, sym string, qty, mid decimal.Decimal) (bool, decimal.Decimal, decimal.Decimal) {
	need := qty.Mul(decimal.NewFromFloat(0.98))
	for i := 1; i <= 3; i++ {
		f, px, fee, _, err := sellSpotMarket(ctx, mc, sym, qty, mid)
		if err == nil && f.GreaterThanOrEqual(need) {
			return true, px, fee
		}
		st.error(sym, fmt.Sprintf("unwind spot lần %d: %v", i, err))
		sleep(ctx, 300*time.Millisecond)
	}
	st.addPendingUnwind(pendingUnwind{Sym: sym, Qty: qty, Mid: mid})
	st.raiseAlert("warn", "không bán được spot "+sym+" — đã xếp hàng thử lại mỗi 5s")
	return false, decimal.Zero, decimal.Zero
}

// orderFill turns a close order into a price and a fee, falling back to the
// snapshot price when the venue left avgPrice empty.
func orderFill(o *binance.TradeOrder, err error, fallbackPx, qty decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	if err != nil || o == nil {
		return fallbackPx, decimal.Zero
	}
	px, _ := decimal.NewFromString(o.AvgPrice)
	if px.IsZero() {
		px, _ = decimal.NewFromString(o.Price)
	}
	if px.IsZero() {
		px = fallbackPx
	}
	return px, px.Mul(qty).Mul(decimal.NewFromFloat(perpTakerFee)).Div(decimal.NewFromInt(10000))
}

// recordAborted writes a one-legged entry that had to be closed. Without this
// the trade existed on the exchange but nowhere in the database: the dashboard
// showed a position for a few seconds and then it vanished with no fill.
func (s *stats) recordAborted(sym string, z, disloc float64, leg string,
	qty, entryPx, exitPx, feeEntry, feeExit decimal.Decimal, reason string, orderID int64) {

	if s.db == nil || qty.IsZero() || entryPx.IsZero() || exitPx.IsZero() {
		return
	}
	gross := exitPx.Sub(entryPx).Div(entryPx).Mul(decimal.NewFromInt(10000)).InexactFloat64()
	if leg == "perp" {
		gross = -gross // short
	}
	notional := entryPx.Mul(qty)
	feeBP := 0.0
	if n := notional.InexactFloat64(); n > 0 {
		feeBP = feeEntry.Add(feeExit).InexactFloat64() / n * 10000
	}
	netBP := gross - feeBP
	netUSDT := notional.Mul(decimal.NewFromFloat(netBP)).Div(decimal.NewFromInt(10000))
	now := time.Now().UnixMilli()
	probeID := fmt.Sprintf("%s-ab-%s-%d", runIDOf(s), sym, now)
	pos := store.Position{
		ProbeID: probeID, RunID: runIDOf(s), Coin: sym, TOpenMS: now,
		POpen: entryPx.String(), Qty: qty.String(), Notional: notional.String(),
		Z: z, DislocBP: disloc, OrderID: orderID, FeeEntry: feeEntry.String(),
		Hedged: false, Maker: false,
	}
	s.openPosition(pos)
	pos.TCloseMS = now
	pos.PClose = exitPx.String()
	pos.FeeExit = feeExit.String()
	pos.NetBP = netBP
	pos.NetUSDT = netUSDT.String()
	pos.ExitReason = reason
	pos.HoldMS = 0
	s.closePosition(pos)
	s.fill(sym, fillRow{
		Time: now, Symbol: sym, Z: z, DislocBP: disloc, PFill: entryPx.String(),
		Qty: qty.String(), NetBP: netBP, NetUSDT: netUSDT.String(),
		Fee: feeEntry.Add(feeExit).String(), ExitReason: reason, OrderID: orderID,
	})
}

// sellSpotMarket flattens a spot long immediately (taker).
func sellSpotMarket(ctx context.Context, mc *mexc.Client, sym string, qty, mid decimal.Decimal) (filled, px, fee decimal.Decimal, orderID string, err error) {
	if !qty.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", nil
	}
	if free := spotFree(ctx, mc, strings.TrimSuffix(sym, "USDT")); free.IsPositive() {
		safe := floorStep(free.Mul(decimal.NewFromFloat(0.999)), decimal.New(1, -8))
		if safe.LessThan(qty) {
			qty = safe
		}
	}
	o, err := mc.PlaceOrder(ctx, mexc.OrderRequest{
		Symbol: sym, Side: "SELL", Type: "MARKET", Quantity: qty.String(),
		NewClientOrderID: fmt.Sprintf("fu-%s-%d", sym, time.Now().UnixMilli()),
	})
	if err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", err
	}
	filled, px = o.Executed(), o.AvgPrice()
	if !filled.IsPositive() {
		if f2, p2 := settleSpotOrder(ctx, mc, sym, o.OrderID, 2*time.Second); f2.IsPositive() {
			filled = f2
			if !p2.IsZero() {
				px = p2
			}
		}
	}
	return filled, px, spotFee(ctx, mc, sym, o.OrderID), o.OrderID, nil
}

func pFillIfZero(p decimal.Decimal, q, lot decimal.Decimal) decimal.Decimal {
	if p.IsPositive() {
		return p
	}
	return floorStep(q, lot)
}

func errText(err error) string {
	if err == nil {
		return "spot khớp 0"
	}
	return err.Error()
}

// runHedgedPair is the Phase 2 pair: dual-maker entry, then a basis-based exit.
func runHedgedPair(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, run *journal.Run,
	st *stats, si *binance.SymbolInfo, sm spotMeta, sig *signal.Live, sym string,
	g gateCfg, mode execMode, step, tick, minNotional decimal.Decimal, z, disloc float64,
	ticks <-chan struct{}) bool {

	ent, ok := enterPair(ctx, btc, mc, st, si, sm, sig, sym, g, mode, step, tick, minNotional, z, disloc)
	if !ok {
		return false
	}
	// The coin is "active" until the pair is closed, not just until the entry
	// returns. The guard uses this flag to spot orphans and stale positions.
	defer st.activeOff(sym)
	if ent.perpQty.IsZero() || ent.spotQty.IsZero() {
		return false
	}

	perpQty, spotQty := ent.perpQty, ent.spotQty
	pf, spotPx := ent.perpPx, ent.spotPx
	entryFee, spotFeeEntry := ent.perpFee, ent.spotFee
	notional := pf.Mul(perpQty)
	tFill := ent.tPerpFill
	tPlace := ent.tPlaceMS
	latencyMS := ent.latencyMS

	probeID := fmt.Sprintf("%s-%d", run.ID, ent.perpID)
	st.addLeg(store.Leg{PairID: probeID, Seq: 1, Venue: "binance", Side: "SELL", Type: "GTX",
		OrderID: fmt.Sprint(ent.perpID), TReqMS: tPlace, TFillMS: ent.tPerpFill,
		PIntended: pf.String(), PFill: pf.String(), Qty: perpQty.String(),
		Notional: notional.String(), FeeUSDT: entryFee.String(), Maker: ent.perpMaker})
	st.addLeg(store.Leg{PairID: probeID, Seq: 2, Venue: "mexc", Side: "BUY", Type: "LIMIT_MAKER",
		OrderID: strings.Join(ent.spotIDs, ","), TReqMS: tPlace, TFillMS: ent.tSpotFill,
		PIntended: spotPx.String(), PFill: spotPx.String(), Qty: spotQty.String(),
		Notional: spotPx.Mul(spotQty).String(), FeeUSDT: spotFeeEntry.String(),
		SlipBP: ent.spotSlipBP, Maker: ent.spotMaker})

	pos := store.Position{
		ProbeID: probeID, RunID: run.ID, Coin: sym, TOpenMS: tFill,
		POpen: pf.String(), Qty: perpQty.String(), Notional: notional.String(),
		Z: z, DislocBP: disloc, OrderID: ent.perpID, FeeEntry: entryFee.String(),
		LatencyMS: latencyMS, Maker: ent.perpMaker,
		Hedged: true, SpotEntryPx: spotPx.String(), SpotQty: spotQty.String(),
		FeeSpotEntry: spotFeeEntry.String(), SpotSlipEntryBP: ent.spotSlipBP,
		BasisEntryBP: ent.basisEntry,
		LegGapMS:     ent.gapMS, TakerLegs: ent.takerLegs, SpotEntryMaker: ent.spotMaker,
	}
	st.openPosition(pos)

	// Exit on the basis (the pair is market neutral). Four ways out.
	d0 := disloc
	deadline := tFill + g.MaxHold.Milliseconds()
	// Mark-to-market of the pair while we hold it. Without this there is no way
	// to answer whether exiting early leaves money on the table.
	mfe, mae := 0.0, 0.0
	var tMFE, tMAE int64
	var lastBookCheckMS int64
	thinWarned := false
	reason := "timeout"
	var mid10, mid60 decimal.Decimal
	var basisExit float64

	for {
		now := time.Now().UnixMilli()
		if mid10.IsZero() && now >= tFill+10_000 {
			if _, pp, e := sig.Snapshot(now); e == nil {
				mid10 = pp.Mid()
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
		nowDisloc := signal.BasisBP(sp, pp) - (ent.basisEntry - disloc)
		// Gross PnL of the pair, in bp of notional.
		gross := (pf.InexactFloat64()-pp.Mid().InexactFloat64())/pf.InexactFloat64()*10000 +
			(sp.Mid().InexactFloat64()-spotPx.InexactFloat64())/spotPx.InexactFloat64()*10000
		fees := entryFee.Add(spotFeeEntry).InexactFloat64() / notional.InexactFloat64() * 10000
		netNow := gross - fees
		if netNow > mfe {
			mfe, tMFE = netNow, now
		}
		if -netNow > mae {
			mae, tMAE = -netNow, now
		}
		want := ""
		switch {
		case nowDisloc <= g.MinResidualBP:
			want = "converged"
		case gross-fees >= g.TargetNetBP:
			want = "profit_target"
		case nowDisloc >= d0+g.BasisStopBP:
			want = "basis_stop"
		}
		if want != "" {
			// Do not leave the pair into a thin spot book: crossing it can cost
			// more than the whole edge (SIREN sold 102 bp below mid). We are
			// hedged, so waiting is cheap; max-hold still forces the exit.
			limit := g.MaxExitSlipBP
			if want == "basis_stop" {
				limit *= 2
			}
			if limit > 0 && now-lastBookCheckMS >= 5000 {
				lastBookCheckMS = now
				if slip, e := spotSlipBP(ctx, mc, sym, notional.InexactFloat64(), 20); e == nil && slip > limit {
					if !thinWarned {
						st.error(sym, fmt.Sprintf("sổ spot mỏng (%.0fbp) — giữ lệnh, chờ thoát", slip))
						thinWarned = true
					}
					break
				}
			}
			reason = want
			break
		}
	}

	tClose := time.Now().UnixMilli()
	// Close perp first: bounded, and leaves only spot (no liquidation risk).
	closeOrder, closeErr := closePerpMaker(ctx, btc, sym, perpQty, si.QuantityPrecision, g)
	if closeErr != nil {
		st.error(sym, "close perp: "+closeErr.Error())
	}
	// The exchange is the only source of truth: if the perp is still open, the
	// pair is still hedged and must NOT be reported closed.
	flat, known := perpFlat(ctx, btc, sym)
	if known && !flat && closeOrder == nil {
		if o2, e2 := closeMarket(ctx, btc, sym, perpQty, si.QuantityPrecision); e2 == nil {
			closeOrder = o2
		}
		flat, known = perpFlat(ctx, btc, sym)
	}
	if known && !flat {
		// Keep the spot leg: selling it now would leave a naked short.
		st.raiseAlert("warn", "không đóng được perp "+sym+" — vị thế vẫn mở, giữ nguyên hedge")
		st.error(sym, "KHÔNG đóng được perp — vị thế vẫn mở")
		pos.Status = "open"
		pos.ExitReason = "close_failed"
		st.closePositionFailed(pos)
		return false
	}
	closePx := decimal.Zero
	closeID := int64(0)
	if closeOrder != nil {
		closeID = closeOrder.OrderID
		closePx, _ = decimal.NewFromString(closeOrder.AvgPrice)
		if closePx.IsZero() {
			// Binance leaves avgPrice empty for some filled LIMIT orders; the
			// limit price is then the real fill price. Without this fallback the
			// close was recorded as 0 and the pair "earned" 10 000 bp.
			closePx, _ = decimal.NewFromString(closeOrder.Price)
		}
	}
	if closePx.IsZero() {
		if _, pp, e := sig.Snapshot(time.Now().UnixMilli()); e == nil {
			closePx = pp.Bid
		}
	}
	exitFee := decimal.Zero
	if closeID != 0 && !closePx.IsZero() {
		_, exitFee = settleFees(ctx, btc, sym, closeID, perpTakerFee, closePx.Mul(perpQty))
	}

	// Then unwind spot: post-only first (0% fee), market fallback.
	spNow, ppNow, _ := sig.Snapshot(time.Now().UnixMilli())
	spotAsk := spNow.Ask
	soldQty, spotExitPx, spotFeeExit, _, serr := sellSpotExit(ctx, mc, sym, spotQty, sm.lot, spotAsk, spNow.Mid(), g.SpotExitWait)
	if soldQty.LessThan(spotQty.Mul(decimal.NewFromFloat(0.98))) {
		rest := spotQty.Sub(soldQty)
		if rest.IsPositive() {
			st.addPendingUnwind(pendingUnwind{Sym: sym, Qty: rest, Mid: spNow.Mid()})
			st.raiseAlert("warn", "chờ sổ tốt để bán nốt spot "+sym)
		}
	}
	if serr != nil {
		st.error(sym, "close spot: "+serr.Error())
	}
	if spotExitPx.IsZero() {
		spotExitPx = spNow.Bid
	}
	if spotExitPx.IsZero() {
		spotExitPx = spotPx
	}
	if !ppNow.Mid().IsZero() {
		basisExit = signal.BasisBP(spNow, ppNow)
	}
	// Both legs are flat now: clear the flag before the 60 s markout wait, so
	// the dashboard and the guard do not see a closed pair as still active.
	st.activeOff(sym)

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
		SlipBP: spotSlipExit, Maker: !spotFeeExit.IsPositive()})

	rec := journal.ProbeRecord{
		ProbeID: probeID, Coin: sym, Venue: "Binance+MEXC", Side: "SELL",
		Mode: "perp-hedge", TSignal: tPlace, Z: z, TPlace: tPlace, PLimit: pf, Size: g.Size,
		TFill: tFill, PFill: pf, QtyFill: perpQty, MidT0: &mid10,
		PerpBidT0: ppNow.Bid, PerpAskT0: ppNow.Ask, PerpMidT0: ppNow.Mid(),
		BasisT0BP: ent.basisEntry, DislocT0BP: disloc,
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
	pos.HedgedGrossBP = ent.basisEntry - basisExit
	pos.LegRiskBP = ent.basisEntry - basisExit - (perpGross + spotGross)
	// How far the two legs differ, in USDT. Zero means the hedge is exactly 1:1.
	hedgeDiff := perpQty.Sub(spotQty).Abs().Mul(spotPx)
	pos.HedgeDiffUSDT = hedgeDiff.String()
	pos.NetBP = netBP
	pos.NetUSDT = netUSDT.String()
	pos.MFEBP = mfe
	pos.MAEBP = mae
	pos.TMFEms = tMFE
	pos.TMAEms = tMAE
	pos.Markout10 = mo10
	pos.Markout60 = mo60
	pos.TTFms = tFill - tPlace
	pos.HoldMS = tClose - tFill
	pos.ExitReason = reason
	st.closePosition(pos)

	st.fill(sym, fillRow{Time: tFill, Symbol: sym, Z: z, DislocBP: disloc, PFill: pf.String(),
		Qty: perpQty.String(), TTFms: tFill - tPlace, Markout10: mo10, Markout60: mo60,
		Fee: feeTotal.String(), Maker: ent.perpMaker, LatencyMS: latencyMS,
		HoldMS: tClose - tFill, ExitReason: reason, NetBP: netBP, NetUSDT: netUSDT.String(),
		MFEBP: mfe, MAEBP: mae, TMFEms: tMFE, TMAEms: tMAE,
		OrderID: ent.perpID, CloseOrdID: closeID, Hedged: true,
		SpotEntryPx: spotPx.String(), SpotExitPx: spotExitPx.String(),
		Notional: notional.String(), HedgeDiff: hedgeDiff.String()})
	return true
}

// perpFlat reports whether the perp position for sym is really zero. The second
// return is false when the venue could not be asked: an API error must never be
// read as "still open" either, or a flat pair is kept as an open position
// forever (that is how the web showed positions the exchange did not have).
func perpFlat(ctx context.Context, btc *binance.TradeClient, sym string) (flat bool, known bool) {
	for i := 0; i < 3; i++ {
		ps, err := btc.PositionRisk(ctx, sym)
		if err == nil {
			for _, p := range ps {
				if v, _ := decimal.NewFromString(p.PositionAmt); !v.IsZero() {
					return false, true
				}
			}
			return true, true
		}
		sleep(ctx, 200*time.Millisecond)
	}
	return false, false
}

// closePerpMaker buys back with a post-only order at the bid, then falls back to
// market so the position can never be left open.
func closePerpMaker(ctx context.Context, btc *binance.TradeClient, sym string, qty decimal.Decimal, prec int, g gateCfg) (*binance.TradeOrder, error) {
	var rest decimal.Decimal
	bk, err := btc.BookTicker(ctx, sym)
	if err != nil || bk.BidPrice.IsZero() {
		rest = qty
	} else {
		o, perr := btc.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: sym, Side: "BUY", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(qty, prec), Price: bk.BidPrice.String(), ReduceOnly: true,
			NewClientOrderID: fmt.Sprintf("px-%s-%d", sym, time.Now().UnixMilli()),
		})
		if perr != nil {
			// A rejected GTX (price would cross, -5022, ...) used to leave rest
			// at zero, so this function returned (nil, nil) and the caller
			// recorded the position as closed while the perp was still open.
			rest = qty
		} else {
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
	}
	if rest.IsPositive() {
		return closeMarket(ctx, btc, sym, rest, prec)
	}
	return nil, nil
}

// pairQty sizes both legs on the coarser of the two steps, so the hedge is
// exactly 1:1 in coins (the only way to cancel price risk: matching USDT would
// leave a net position equal to the dislocation). It rounds to the NEAREST lot
// rather than down, and refuses coins whose lot grid cannot get within 10 % of
// the requested size (FOLKS has a 1-coin lot worth 25 % of a $10 order).
func pairQty(size, refPx, perpStep, spotLot, minNotional decimal.Decimal) (perp, spot decimal.Decimal, ok bool) {
	unit := perpStep
	if spotLot.GreaterThan(unit) {
		unit = spotLot
	}
	if unit.IsZero() || refPx.IsZero() || size.IsZero() {
		return decimal.Zero, decimal.Zero, false
	}
	q := size.Div(refPx).Div(unit).Round(0).Mul(unit)
	if q.IsZero() {
		q = unit
	}
	cushion := minNotional.Mul(decimal.NewFromFloat(1.05))
	if q.Mul(refPx).LessThan(cushion) {
		q = ceilStep(cushion.Div(refPx), unit)
	}
	dev := q.Mul(refPx).Sub(size).Abs()
	if dev.GreaterThan(size.Mul(decimal.NewFromFloat(0.10))) {
		return decimal.Zero, decimal.Zero, false
	}
	return q, q, true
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

// runIDOf returns the active run id so entry failures are attributable too.
func runIDOf(s *stats) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runID
}
