package marketdata

import (
	"testing"

	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func tick(ms int64, bid, ask string) Tick {
	return Tick{TimeMS: ms, Bid: dec(bid), Ask: dec(ask), BidQty: dec("1"), AskQty: dec("1")}
}

func TestMidAt(t *testing.T) {
	b := New(10)
	b.Update(tick(1000, "100", "102"))
	b.Update(tick(2000, "101", "103"))

	mid, ts, ok := b.MidAt(1500)
	if !ok || ts != 1000 || !mid.Equal(dec("101")) {
		t.Fatalf("MidAt(1500) = %s at %d ok=%v", mid, ts, ok)
	}
	mid, ts, ok = b.MidAt(2500)
	if !ok || ts != 2000 || !mid.Equal(dec("102")) {
		t.Fatalf("MidAt(2500) = %s at %d ok=%v", mid, ts, ok)
	}
	mid, ts, ok = b.MidAt(500)
	if !ok || ts != 1000 || !mid.Equal(dec("101")) {
		t.Fatalf("MidAt(500) fallback = %s at %d ok=%v", mid, ts, ok)
	}
}

func TestSpreadBP(t *testing.T) {
	tr := tick(1, "100", "101")
	if got := tr.SpreadBP(); got < 99.0 || got > 100.0 {
		t.Fatalf("SpreadBP = %f, want ~99.5", got)
	}
}
