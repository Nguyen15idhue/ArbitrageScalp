// Package live keeps the latest best bid/ask per symbol and venue, fed by
// websocket streams. It replaces REST bookTicker polling, which MEXC's edge
// blocks when polled per-symbol in a tight loop.
//
// The hub is sharded by symbol: at 450+ coins the feeds push >10k updates per
// second, and a single global lock turns every quote into a contention point
// between the writers and the 450 workers reading it.
package live

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"
)

const shards = 16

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

type shard struct {
	mu   sync.RWMutex
	spot map[string]Quote
	perp map[string]Quote
	subs map[string]chan struct{}
}

// Hub holds the last spot (MEXC) and perp (Binance) quote per symbol.
// Safe for concurrent use; one writer per venue is expected.
type Hub struct {
	sh    [shards]shard
	t0    time.Time
	sUpd  atomic.Uint64
	pUpd  atomic.Uint64
	sLast atomic.Int64
	pLast atomic.Int64

	rateMu sync.Mutex
	rates  map[string]*rate
}

func NewHub() *Hub {
	h := &Hub{t0: time.Now(), rates: map[string]*rate{}}
	for i := range h.sh {
		h.sh[i].spot = map[string]Quote{}
		h.sh[i].perp = map[string]Quote{}
		h.sh[i].subs = map[string]chan struct{}{}
	}
	return h
}

// shardOf is FNV-1a over the symbol, inlined to avoid an allocation per quote.
func shardOf(sym string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(sym); i++ {
		h ^= uint32(sym[i])
		h *= 16777619
	}
	return h % shards
}

func (h *Hub) shard(sym string) *shard { return &h.sh[shardOf(sym)] }

// Subscribe returns a coalescing wake-up channel for one symbol: a send happens
// at most once per pending notification, so a slow consumer never blocks the
// feed and never builds a backlog.
func (h *Hub) Subscribe(symbol string) <-chan struct{} {
	ch := make(chan struct{}, 1)
	sh := h.shard(symbol)
	sh.mu.Lock()
	sh.subs[symbol] = ch
	sh.mu.Unlock()
	return ch
}

func (h *Hub) notify(symbol string) {
	sh := h.shard(symbol)
	sh.mu.RLock()
	ch, ok := sh.subs[symbol]
	sh.mu.RUnlock()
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
	sh := h.shard(q.Symbol)
	sh.mu.Lock()
	sh.spot[q.Symbol] = q
	sh.mu.Unlock()
	h.sUpd.Add(1)
	h.sLast.Store(q.RecvMS)
	h.notify(q.Symbol)
}

func (h *Hub) SetPerp(q Quote) {
	if q.RecvMS == 0 {
		q.RecvMS = time.Now().UnixMilli()
	}
	q.Venue = "binance"
	sh := h.shard(q.Symbol)
	sh.mu.Lock()
	sh.perp[q.Symbol] = q
	sh.mu.Unlock()
	h.pUpd.Add(1)
	h.pLast.Store(q.RecvMS)
	h.notify(q.Symbol)
}

func (h *Hub) Spot(symbol string) (Quote, bool) {
	sh := h.shard(symbol)
	sh.mu.RLock()
	q, ok := sh.spot[symbol]
	sh.mu.RUnlock()
	return q, ok
}

func (h *Hub) Perp(symbol string) (Quote, bool) {
	sh := h.shard(symbol)
	sh.mu.RLock()
	q, ok := sh.perp[symbol]
	sh.mu.RUnlock()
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
	SpotUpdates   uint64  `json:"spot_updates"`
	PerpUpdates   uint64  `json:"perp_updates"`
	SpotLastAgeMS int64   `json:"spot_last_age_ms"`
	PerpLastAgeMS int64   `json:"perp_last_age_ms"`
	UptimeS       int64   `json:"uptime_s"`
	SyncPerS      float64 `json:"sync_per_s"`
}

func (h *Hub) Health(nowMS int64) Health {
	age := func(ts int64) int64 {
		if ts == 0 {
			return -1
		}
		return nowMS - ts
	}
	up := h.sUpd.Load()
	pp := h.pUpd.Load()
	upS := int64(time.Since(h.t0).Seconds())
	rate := 0.0
	if upS > 0 {
		rate = float64(up+pp) / float64(upS)
	}
	return Health{
		SpotUpdates:   up,
		PerpUpdates:   pp,
		SpotLastAgeMS: age(h.sLast.Load()),
		PerpLastAgeMS: age(h.pLast.Load()),
		UptimeS:       upS,
		SyncPerS:      rate,
	}
}
