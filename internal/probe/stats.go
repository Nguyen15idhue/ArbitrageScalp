package probe

import (
	"sync"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/shopspring/decimal"
)

type Stats struct {
	mu sync.RWMutex

	RunID     string
	Symbol    string
	Mode      string
	DryRun    bool
	StartedAt int64

	ProbesStarted    int
	ProbesDone       int
	Fills            int
	PartialFills     int
	Cancels          int
	Errors           int
	LastError        string
	SignalZ          float64
	PriceFraction    float64
	PriceOffsetTicks int
	PriceRandom      bool

	TotalFeeUSDT       decimal.Decimal
	TotalSlippageUSDT  decimal.Decimal
	TotalCostUSDT      decimal.Decimal
	FilledNotionalUSDT decimal.Decimal

	Recent []journal.ProbeRecord
}

func NewStats(runID, symbol, mode string, dryRun bool, startedAt int64) *Stats {
	return &Stats{RunID: runID, Symbol: symbol, Mode: mode, DryRun: dryRun, StartedAt: startedAt}
}

func (s *Stats) MarkStarted() {
	s.mu.Lock()
	s.ProbesStarted++
	s.mu.Unlock()
}

func (s *Stats) MarkFill(partial bool) {
	s.mu.Lock()
	s.Fills++
	if partial {
		s.PartialFills++
	}
	s.mu.Unlock()
}

func (s *Stats) MarkCancel() {
	s.mu.Lock()
	s.Cancels++
	s.mu.Unlock()
}

func (s *Stats) MarkError(msg string) {
	s.mu.Lock()
	s.Errors++
	s.LastError = msg
	s.mu.Unlock()
}

func (s *Stats) SetZ(z float64) {
	s.mu.Lock()
	s.SignalZ = z
	s.mu.Unlock()
}

func (s *Stats) AddDone(p journal.ProbeRecord) {
	s.mu.Lock()
	s.ProbesDone++
	s.TotalFeeUSDT = s.TotalFeeUSDT.Add(p.FeePaid)
	s.TotalSlippageUSDT = s.TotalSlippageUSDT.Add(p.SlippageCostUSDT)
	s.TotalCostUSDT = s.TotalCostUSDT.Add(p.FeePaid).Add(p.SlippageCostUSDT)
	if p.TFill != 0 {
		s.FilledNotionalUSDT = s.FilledNotionalUSDT.Add(p.PClose.Mul(p.QtyFill))
	}
	s.Recent = append(s.Recent, p)
	if len(s.Recent) > 50 {
		s.Recent = append([]journal.ProbeRecord(nil), s.Recent[len(s.Recent)-50:]...)
	}
	s.mu.Unlock()
}

func (s *Stats) RecentCopy(limit int) []journal.ProbeRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := len(s.Recent)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]journal.ProbeRecord, n)
	copy(out, s.Recent[len(s.Recent)-n:])
	return out
}

func (s *Stats) Snapshot() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fillRate := 0.0
	if s.ProbesStarted > 0 {
		fillRate = float64(s.Fills) / float64(s.ProbesStarted) * 100
	}
	fillRateDone := 0.0
	if s.ProbesDone > 0 {
		fillRateDone = float64(s.Fills) / float64(s.ProbesDone) * 100
	}
	var sum float64
	var n int
	fillsDone := 0
	latestMarkout := 0.0
	latestID := ""
	for _, p := range s.Recent {
		if p.TFill != 0 {
			fillsDone++
		}
		if p.TFill != 0 && p.MidT10s != nil && !p.PFill.IsZero() {
			sign := 1.0
			if p.Side == "SELL" {
				sign = -1
			}
			m, _ := p.MidT10s.Float64()
			f, _ := p.PFill.Float64()
			if f > 0 {
				v := sign * (m - f) / f * 10000
				sum += v
				n++
				latestMarkout = v
				latestID = p.ProbeID
			}
		}
	}
	avgMarkout := 0.0
	if n > 0 {
		avgMarkout = sum / float64(n)
	}
	totalCost, _ := s.TotalCostUSDT.Float64()
	costPerProbe := 0.0
	if s.ProbesDone > 0 {
		costPerProbe = totalCost / float64(s.ProbesDone)
	}
	costBP := 0.0
	if s.FilledNotionalUSDT.GreaterThan(decimal.Zero) {
		costBP, _ = s.TotalCostUSDT.Div(s.FilledNotionalUSDT).Mul(decimal.NewFromInt(10000)).Float64()
	}
	avgCostFill := 0.0
	if s.Fills > 0 {
		avgCostFill = totalCost / float64(s.Fills)
	}
	fee, _ := s.TotalFeeUSDT.Float64()
	slippage, _ := s.TotalSlippageUSDT.Float64()
	notional, _ := s.FilledNotionalUSDT.Float64()
	return map[string]any{
		"run_id":                     s.RunID,
		"symbol":                     s.Symbol,
		"mode":                       s.Mode,
		"dry_run":                    s.DryRun,
		"started_at_ms":              s.StartedAt,
		"probes_started":             s.ProbesStarted,
		"probes_done":                s.ProbesDone,
		"fills":                      s.Fills,
		"partial_fills":              s.PartialFills,
		"cancels":                    s.Cancels,
		"errors":                     s.Errors,
		"fill_rate_pct":              fillRate,
		"fill_rate_done_pct":         fillRateDone,
		"fills_done":                 fillsDone,
		"latest_markout_10s_bp":      latestMarkout,
		"latest_markout_probe":       latestID,
		"last_error":                 s.LastError,
		"signal_z":                   s.SignalZ,
		"price_fraction":             s.PriceFraction,
		"price_offset_ticks":         s.PriceOffsetTicks,
		"price_random":               s.PriceRandom,
		"avg_markout_10s_bp_recent":  avgMarkout,
		"recent_fills":               n,
		"total_fee_usdt":             fee,
		"total_slippage_usdt":        slippage,
		"total_cost_usdt":            totalCost,
		"cost_per_probe_usdt":        costPerProbe,
		"avg_cost_per_fill_usdt":     avgCostFill,
		"cost_bp_of_filled_notional": costBP,
		"filled_notional_usdt":       notional,
	}
}

func (s *Stats) FillCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Fills
}
