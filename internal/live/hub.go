// Package live keeps the latest best bid/ask per symbol and venue, fed by
// websocket streams. It replaces REST bookTicker polling, which MEXC's edge
// blocks when polled per-symbol in a tight loop.
package live

import (
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

// Quote is the latest top-of-book for one symbol on one venue.
type Quote struct {
	Venue  string
	Symbol string
	TimeMS int64 // venue event time
	RecvMS int64 // local receive time, used for staleness
	Bid    decimal.Decimal
	Ask    decimal.Decimal
	BidQty decimal.Decimal
	AskQty decimal.Decimal
}

// Mid returns (bid+ask)/2. Zero when the quote is empty or crossed.
func (q Quote) Mid() decimal.Decimal {
	if q.Bid.IsZero() || q.Ask.IsZero() || q.Ask.LessThan(q.Bid) {
		return decimal.Zero
	}
	return q.Bid.Add(q.Ask).Div(decimal.NewFromInt(2))
}

// SpreadBP returns the spread in basis points, 0 when the quote is invalid.
func (q Quote) SpreadBP() float64 {
	mid := q.Mid()
	if mid.IsZero() {
		return 0
	}
	return q.Ask.Sub(q.Bid).Div(mid).Mul(decimal.NewFromInt(10000)).InexactFloat64()
}

// AgeMS returns how long ago the quote was received, in milliseconds.
func (q Quote) AgeMS(nowMS int64) int64 {
	if q.RecvMS == 0 {
		return 1 << 62
	}
	return nowMS - q.RecvMS
}

// Hub holds the last spot (MEXC) and perp (Binance) quote per symbol.
// Safe for concurrent use; one writer per venue is expected.
type Hub struct {
	mu     sync.RWMutex
	spot   map[string]Quote
	perp   map[string]Quote
	subs   map[string]chan struct{}
	rateMu sync.Mutex
	rates  map[string]*rate
	sUpd   uint64
	pUpd   uint64
	sLast  int64
	pLast  int64
}

func NewHub() *Hub {
	return &Hub{
		spot:  map[string]Quote{},
		perp:  map[string]Quote{},
		subs:  map[string]chan struct{}{},
		rates: map[string]*rate{},
	}
}

// Subscribe returns a coalescing wake-up channel for one symbol: a send happens
// at most once per pending notification, so a slow consumer never blocks the
// feed and never builds a backlog.
func (h *Hub) Subscribe(symbol string) <-chan struct{} {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	h.subs[symbol] = ch
	h.mu.Unlock()
	return ch
}

func (h *Hub) notify(symbol string) {
	h.mu.RLock()
	ch, ok := h.subs[symbol]
	h.mu.RUnlock()
	if !ok {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (h *Hub) SetSpot(q Quote) {
	if q.RecvMS == 0 {
		q.RecvMS = time.Now().UnixMilli()
	}
	q.Venue = "mexc"
	h.mu.Lock()
	h.spot[q.Symbol] = q
	h.sUpd++
	h.sLast = q.RecvMS
	h.mu.Unlock()
	h.notify(q.Symbol)
}

func (h *Hub) SetPerp(q Quote) {
	if q.RecvMS == 0 {
		q.RecvMS = time.Now().UnixMilli()
	}
	q.Venue = "binance"
	h.mu.Lock()
	h.perp[q.Symbol] = q
	h.pUpd++
	h.pLast = q.RecvMS
	h.mu.Unlock()
	h.notify(q.Symbol)
}

func (h *Hub) Spot(symbol string) (Quote, bool) {
	h.mu.RLock()
	q, ok := h.spot[symbol]
	h.mu.RUnlock()
	return q, ok
}

func (h *Hub) Perp(symbol string) (Quote, bool) {
	h.mu.RLock()
	q, ok := h.perp[symbol]
	h.mu.RUnlock()
	return q, ok
}

// rate tracks activity per symbol in 60 one-second buckets. It is the cheapest
// honest liquidity measure: a dead book cannot fill a maker order, and the coins
// with under 60 trades/minute lost money on every fill we observed.
type rate struct {
	buckets [60]int32
	sec     int64
}

// AddTrade records one trade at the given venue timestamp.
func (h *Hub) AddTrade(symbol string, tsMS int64) {
	if tsMS == 0 {
		tsMS = time.Now().UnixMilli()
	}
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	r := h.rates[symbol]
	if r == nil {
		r = &rate{sec: tsMS / 1000}
		h.rates[symbol] = r
	}
	sec := tsMS / 1000
	h.advance(r, sec)
	r.buckets[sec%60]++
}

// TradesPerMin reports how many trades printed in the last 60 seconds.
func (h *Hub) TradesPerMin(symbol string, nowMS int64) int {
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	r := h.rates[symbol]
	if r == nil {
		return 0
	}
	h.advance(r, nowMS/1000)
	sum := 0
	for _, v := range r.buckets {
		sum += int(v)
	}
	return sum
}

// advance zeroes the buckets skipped since the last trade.
func (h *Hub) advance(r *rate, sec int64) {
	if r.sec == 0 {
		r.sec = sec
		return
	}
	if sec <= r.sec {
		return
	}
	gap := sec - r.sec
	if gap >= 60 {
		r.buckets = [60]int32{}
		r.sec = sec
		return
	}
	for s := r.sec + 1; s <= sec; s++ {
		r.buckets[s%60] = 0
	}
	r.sec = sec
}

// Health reports feed liveness so the dashboard can show data problems.
type Health struct {
	SpotUpdates   uint64 `json:"spot_updates"`
	PerpUpdates   uint64 `json:"perp_updates"`
	SpotLastAgeMS int64  `json:"spot_last_age_ms"`
	PerpLastAgeMS int64  `json:"perp_last_age_ms"`
}

func (h *Hub) Health(nowMS int64) Health {
	h.mu.RLock()
	defer h.mu.RUnlock()
	age := func(ts int64) int64 {
		if ts == 0 {
			return -1
		}
		return nowMS - ts
	}
	return Health{
		SpotUpdates:   h.sUpd,
		PerpUpdates:   h.pUpd,
		SpotLastAgeMS: age(h.sLast),
		PerpLastAgeMS: age(h.pLast),
	}
}
