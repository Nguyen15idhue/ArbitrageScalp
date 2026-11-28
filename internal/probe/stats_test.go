package probe

import (
	"testing"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/shopspring/decimal"
)

func TestStatsCostAccumulates(t *testing.T) {
	s := NewStats("run", "TAOUSDT", "random", false, 0)
	p := journal.ProbeRecord{
		Side: "BUY", TFill: 1, PClose: decimal.RequireFromString("185"),
		QtyFill:          decimal.RequireFromString("0.2"),
		FeePaid:          decimal.RequireFromString("0.0185"),
		SlippageCostUSDT: decimal.RequireFromString("0.004"),
	}
	s.AddDone(p)
	s.AddDone(p)
	snap := s.Snapshot()
	if got := snap["total_cost_usdt"].(float64); got < 0.0449 || got > 0.0451 {
		t.Fatalf("total cost = %v", got)
	}
	if got := snap["cost_per_probe_usdt"].(float64); got < 0.0224 || got > 0.0226 {
		t.Fatalf("cost/probe = %v", got)
	}
	if got := snap["filled_notional_usdt"].(float64); got < 73.99 || got > 74.01 {
		t.Fatalf("notional = %v", got)
	}
}
