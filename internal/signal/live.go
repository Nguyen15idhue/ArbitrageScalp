package signal

import (
	"fmt"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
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
// Staleness thresholds differ per venue because the feeds differ:
//   - MEXC spot pushes every 100ms, so a quiet venue is a real problem.
//   - Binance perp bookTicker is edge-triggered: it only sends when the best
//     bid/ask changes. A thin symbol (ORDI, OP) legitimately goes 2-4s with no
//     message, and the quote is still correct. Measured p95 gaps: 0.1-1.4s,
//     max 4.1s.
type Live struct {
	symbol string
	median float64
	sigma  float64
	src    Source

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
	return &Live{
		symbol: p.Symbol, median: p.Median, sigma: p.Sigma, src: src,
		maxSpotAgeMS: maxSpotAgeMS, maxPerpAgeMS: maxPerpAgeMS,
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

// Z returns the basis z-score from the latest websocket quotes.
func (m *Live) Z() (float64, error) {
	z, _, _, err := m.Evaluate(time.Now().UnixMilli())
	return z, err
}

// Evaluate returns the z-score plus the quotes it was computed from, so callers
// do not read the hub twice and can reuse the same snapshot.
func (m *Live) Evaluate(nowMS int64) (float64, live.Quote, live.Quote, error) {
	spot, perp, err := m.Snapshot(nowMS)
	if err != nil {
		return 0, spot, perp, err
	}
	if m.sigma == 0 {
		return 0, spot, perp, fmt.Errorf("sigma bằng 0")
	}
	basis := perp.Mid().Div(spot.Mid()).InexactFloat64() - 1
	return (basis - m.median) / m.sigma, spot, perp, nil
}

func (m *Live) Params() (median, sigma float64) { return m.median, m.sigma }

// Median returns the fitted basis median, as a fraction.
func (m *Live) Median() float64 { return m.median }

// Sigma returns the fitted basis standard deviation, as a fraction.
func (m *Live) Sigma() float64 { return m.sigma }

func (m *Live) Symbol() string { return m.symbol }

// MaxSpotAgeMS reports the spot staleness limit in milliseconds.
func (m *Live) MaxSpotAgeMS() int64 { return m.maxSpotAgeMS }

// MaxPerpAgeMS reports the perp staleness limit in milliseconds.
func (m *Live) MaxPerpAgeMS() int64 { return m.maxPerpAgeMS }
