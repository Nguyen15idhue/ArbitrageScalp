package main

import (
	"testing"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

// bullaBook is a real MEXC spot snapshot for BULLAUSDT: $14 at the touch but
// levels 2-4 within 0.1 bp, then an 18-30 bp gap. It is the case that showed
// level-1 "top of book" is the wrong liquidity measure.
func bullaBook() ([]mexc.DepthLevel, []mexc.DepthLevel) {
	bids := [][2]string{
		{"0.047907", "283.63"}, {"0.047906", "104.37"}, {"0.047905", "283.63"},
		{"0.047904", "5000.00"}, {"0.047820", "1608.39"}, {"0.047819", "8342.00"},
		{"0.047756", "8342.00"}, {"0.047700", "419.28"}, {"0.047676", "2216.60"},
		{"0.047675", "144.00"},
	}
	asks := [][2]string{
		{"0.048049", "513.38"}, {"0.048050", "5000.00"}, {"0.048196", "821.83"},
		{"0.048197", "985.71"}, {"0.048203", "8304.00"}, {"0.048269", "8304.00"},
		{"0.048635", "1078.21"}, {"0.048655", "370.00"}, {"0.048745", "710.36"},
		{"0.048748", "1045.00"},
	}
	to := func(rows [][2]string) []mexc.DepthLevel {
		out := make([]mexc.DepthLevel, 0, len(rows))
		for _, r := range rows {
			out = append(out, mexc.DepthLevel{Price: dec(r[0]), Qty: dec(r[1])})
		}
		return out
	}
	return to(bids), to(asks)
}

func TestWalkSlipSmallOrdersAreFree(t *testing.T) {
	bids, asks := bullaBook()
	for _, usd := range []float64{10, 25, 50, 100, 200} {
		if bp := walkSlip(asks, usd, true); bp > 1.0 {
			t.Fatalf("mua $%.0f trượt %.2f bp, phải <= 1 bp", usd, bp)
		}
		if bp := walkSlip(bids, usd, false); bp > 1.0 {
			t.Fatalf("bán $%.0f trượt %.2f bp, phải <= 1 bp", usd, bp)
		}
	}
}

func TestWalkSlipLargeOrderHitsTheGap(t *testing.T) {
	bids, asks := bullaBook()
	// $500 must eat through the 18-30 bp gap: this is the number that says
	// "do not scale size on this book", not the $14 at the touch.
	if bp := walkSlip(asks, 500, true); bp < 5 {
		t.Fatalf("mua $500 trượt %.2f bp, phải >= 5 bp", bp)
	}
	if bp := walkSlip(bids, 500, false); bp < 5 {
		t.Fatalf("bán $500 trượt %.2f bp, phải >= 5 bp", bp)
	}
}

func TestWalkSlipRejectsSizeBeyondVisibleBook(t *testing.T) {
	_, asks := bullaBook()
	if bp := walkSlip(asks, 1e6, true); bp < 1e8 {
		t.Fatalf("size vượt sổ phải trả về xấu nhất, nhận %.1f", bp)
	}
	if bp := walkSlip(nil, 10, true); bp < 1e8 {
		t.Fatalf("sổ rỗng phải trả về xấu nhất, nhận %.1f", bp)
	}
}

func TestDecideFallback(t *testing.T) {
	cases := []struct {
		name               string
		perp, spot, inGate bool
		want               fallbackAction
	}{
		{"cả hai khớp", true, true, true, actMiss},
		{"cả hai khớp, disloc mất", true, true, false, actMiss},
		{"không chân nào khớp", false, false, true, actMiss},
		{"chỉ perp, còn edge", true, false, true, actCompleteSpot},
		{"chỉ perp, edge mất", true, false, false, actUnwindPerp},
		{"chỉ spot, còn edge", false, true, true, actCompletePerp},
		{"chỉ spot, edge mất", false, true, false, actUnwindSpot},
	}
	for _, c := range cases {
		if got := decideFallback(c.perp, c.spot, c.inGate); got != c.want {
			t.Errorf("%s: nhận %v, cần %v", c.name, got, c.want)
		}
	}
}

func TestTopUSDTTakesTheThinnerSide(t *testing.T) {
	q := live.Quote{
		Bid: dec("1"), BidQty: dec("100"),
		Ask: dec("1.001"), AskQty: dec("5"),
	}
	// Ask side is thinner: 5 * 1.001 = 5.005.
	if got := topUSDT(q); got < 5.0 || got > 5.01 {
		t.Fatalf("topUSDT = %.3f, cần 5.005", got)
	}
	// Crossed / empty book must read as zero, never as a number.
	if got := topUSDT(live.Quote{}); got != 0 {
		t.Fatalf("sổ rỗng trả về %.3f, cần 0", got)
	}
}

func TestNetEstimate(t *testing.T) {
	// net = disloc - exitResidual - entryFees - perpMakerFee - spreadCost - slipBuffer
	cases := []struct {
		mode      execMode
		d, ss, ps float64
		taker     float64
		want      float64
	}{
		{modeMakerPerpTaker, 60, 30, 2, 5, 60 - 5 - (2 + 5) - 2 - 15 - 1.5},
		{modeTakerBoth, 60, 30, 2, 5, 60 - 5 - (5 + 5) - 2 - 16 - 1.5},
		{modeTakerBoth, 200, 30, 2, 5, 200 - 5 - (5 + 5) - 2 - 16 - 1.5},
	}
	for _, c := range cases {
		if got := netEstimate(c.mode, c.d, c.ss, c.ps, c.taker); got != c.want {
			t.Errorf("%v d=%.0f: nhan %.2f, can %.2f", c.mode, c.d, got, c.want)
		}
	}
}

func TestPickMode(t *testing.T) {
	g := gateCfg{MinNetTaker: 25, MinNetDefault: 8}
	mode, _, ok := pickMode(g, 45, 30, 2, 5)
	if !ok || mode != modeMakerPerpTaker {
		t.Fatalf("d=45: nhan %v ok=%v, can perp-maker/spot-taker", mode, ok)
	}
	mode, _, ok = pickMode(g, 60, 30, 2, 5)
	if !ok || mode != modeTakerBoth {
		t.Fatalf("d=60: nhan %v ok=%v, can taker-both", mode, ok)
	}
	mode, _, ok = pickMode(g, 200, 30, 2, 5)
	if !ok || mode != modeTakerBoth {
		t.Fatalf("d=200: nhan %v ok=%v, can taker-both", mode, ok)
	}
	if _, _, ok := pickMode(g, 20, 30, 2, 5); ok {
		t.Fatal("d=20 phai bi tu choi")
	}
}

func TestPairQtyIsAlwaysOneToOne(t *testing.T) {
	cases := []struct {
		name                        string
		size, px, step, lot, minNot string
		want                        string
		ok                          bool
	}{
		{"INJ lot 1, chia het", "10", "5", "0.1", "1", "5", "2", true},
		{"lot nho", "10", "5", "0.1", "0.001", "5", "2", true},
		{"FOLKS lam tron len", "10", "2.547", "0.001", "1", "5", "4", true},
		{"minNotional qua xa", "3", "100", "0.001", "0.001", "5", "", false},
	}
	for _, c := range cases {
		perp, spot, ok := pairQty(dec(c.size), dec(c.px), dec(c.step), dec(c.lot), dec(c.minNot))
		if ok != c.ok {
			t.Fatalf("%s: ok=%v, can %v", c.name, ok, c.ok)
		}
		if !ok {
			continue
		}
		if !perp.Equal(spot) {
			t.Fatalf("%s: perp %s != spot %s", c.name, perp, spot)
		}
		if !perp.Equal(dec(c.want)) {
			t.Errorf("%s: nhan %s, can %s", c.name, perp, c.want)
		}
	}
}
