package signal

import (
	"fmt"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/shopspring/decimal"
)

// Source is a read-only quote feed, normally backed by websockets.
type Source interface {
	Spot(symbol string) (live.Quote, bool)
	Perp(symbol string) (live.Quote, bool)
}

// Live computes the basis z-score from websocket quotes instead of REST
// polling. REST bookTicker polling per symbol is what triggered MEXC's edge
// block, so the hot path must never call REST.
//
// The distribution comes from a rolling 1440-minute window seeded with the
// samples shipped in the params file and extended by the live basis once per
// minute. That keeps z meaningful when the coin's normal basis drifts during a
// multi-day run, instead of freezing it at fit time.
//
// Staleness thresholds differ per venue because the feeds differ:
//   - MEXC spot pushes every 100ms, so a quiet venue is a real problem.
//   - Binance perp bookTicker is edge-triggered: it only sends when the best
//     bid/ask changes. A thin symbol (ORDI, OP) legitimately goes 2-4s with no
//     message, and the quote is still correct. Measured p95 gaps: 0.1-1.4s,
//     max 4.1s.
type Live struct {
	symbol string
	src    Source
	win    *Window

	// Static fallback used only when the window has too few samples (old params
	// file, or a symbol that has not traded long enough).
	staticMedian float64
	staticSigma  float64

	maxSpotAgeMS int64
	maxPerpAgeMS int64
}

func NewLive(p Params, src Source, maxSpotAgeMS, maxPerpAgeMS int64) *Live {
	if maxSpotAgeMS <= 0 {
		maxSpotAgeMS = 2000
	}
	if maxPerpAgeMS <= 0 {
		maxPerpAgeMS = 5000
	}
	seed := make([]float64, len(p.BasisBP))
	for i, v := range p.BasisBP {
		seed[i] = float64(v)
	}
	return &Live{
		symbol:       p.Symbol,
		src:          src,
		win:          NewWindow(DefaultWindowMinutes, seed),
		staticMedian: p.Median,
		staticSigma:  p.Sigma,
		maxSpotAgeMS: maxSpotAgeMS,
		maxPerpAgeMS: maxPerpAgeMS,
	}
}

// StaleError marks a quote that is too old to trade on.
type StaleError struct {
	Venue string
	AgeMS int64
}

func (e *StaleError) Error() string {
	return fmt.Sprintf("giá %s stale %dms", e.Venue, e.AgeMS)
}

// Snapshot returns both quotes after a staleness check.
func (m *Live) Snapshot(nowMS int64) (spot, perp live.Quote, err error) {
	spot, ok := m.src.Spot(m.symbol)
	if !ok {
		return spot, perp, fmt.Errorf("chưa có giá spot từ WS")
	}
	perp, ok = m.src.Perp(m.symbol)
	if !ok {
		return spot, perp, fmt.Errorf("chưa có giá perp từ WS")
	}
	if age := spot.AgeMS(nowMS); age > m.maxSpotAgeMS {
		return spot, perp, &StaleError{Venue: "spot", AgeMS: age}
	}
	if age := perp.AgeMS(nowMS); age > m.maxPerpAgeMS {
		return spot, perp, &StaleError{Venue: "perp", AgeMS: age}
	}
	if spot.Mid().IsZero() || perp.Mid().IsZero() {
		return spot, perp, fmt.Errorf("mid không hợp lệ")
	}
	return spot, perp, nil
}

// Evaluate returns the z-score, the dislocation in bp, and the quotes they were
// computed from. Callers reuse the same snapshot so the dashboard and the order
// price never disagree.
func (m *Live) Evaluate(nowMS int64) (z, dislocBP float64, spot, perp live.Quote, err error) {
	spot, perp, err = m.Snapshot(nowMS)
	if err != nil {
		return 0, 0, spot, perp, err
	}
	basisBP := BasisBP(spot, perp)
	m.win.Add(basisBP, nowMS)

	medianBP, sigmaBP := m.staticMedian*10000, m.staticSigma*10000
	if m.win.Ready() {
		medianBP, sigmaBP, _ = m.win.Stats()
	}
	if sigmaBP <= 0 {
		return 0, 0, spot, perp, fmt.Errorf("sigma bằng 0")
	}
	dislocBP = basisBP - medianBP
	return dislocBP / sigmaBP, dislocBP, spot, perp, nil
}

// Z returns only the z-score, for callers that do not need the rest.
func (m *Live) Z() (float64, error) {
	z, _, _, _, err := m.Evaluate(time.Now().UnixMilli())
	return z, err
}

// Stats returns the current distribution in basis points.
func (m *Live) Stats() (medianBP, sigmaBP float64) {
	medianBP, sigmaBP = m.staticMedian*10000, m.staticSigma*10000
	if m.win.Ready() {
		medianBP, sigmaBP, _ = m.win.Stats()
	}
	return medianBP, sigmaBP
}

// Score evaluates a quote pair against the current distribution without
// appending to the window. Used to re-validate the gate on a freshly fetched
// book right before placing an order.
func (m *Live) Score(spot, perp live.Quote) (z, dislocBP float64) {
	medianBP, sigmaBP := m.Stats()
	if sigmaBP <= 0 {
		return 0, 0
	}
	dislocBP = BasisBP(spot, perp) - medianBP
	return dislocBP / sigmaBP, dislocBP
}

// BasisBP converts a spot/perp quote pair into the basis in basis points.
func BasisBP(spot, perp live.Quote) float64 {
	sm := spot.Mid()
	if sm.IsZero() {
		return 0
	}
	return perp.Mid().Div(sm).Sub(decimal.NewFromInt(1)).Mul(decimal.NewFromInt(10000)).InexactFloat64()
}

func (m *Live) Symbol() string { return m.symbol }

// WindowLen reports how many samples back the current distribution.
func (m *Live) WindowLen() int { return m.win.Len() }

// MaxSpotAgeMS reports the spot staleness limit in milliseconds.
func (m *Live) MaxSpotAgeMS() int64 { return m.maxSpotAgeMS }

// MaxPerpAgeMS reports the perp staleness limit in milliseconds.
func (m *Live) MaxPerpAgeMS() int64 { return m.maxPerpAgeMS }
