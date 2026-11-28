package marketdata

import (
	"sort"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

type Tick struct {
	TimeMS int64
	Bid    decimal.Decimal
	Ask    decimal.Decimal
	BidQty decimal.Decimal
	AskQty decimal.Decimal
}

func (t Tick) Mid() decimal.Decimal {
	return t.Bid.Add(t.Ask).Div(decimal.NewFromInt(2))
}

func (t Tick) SpreadBP() float64 {
	if t.Bid.IsZero() || t.Ask.IsZero() || t.Ask.LessThan(t.Bid) {
		return 0
	}
	mid := t.Mid()
	return t.Ask.Sub(t.Bid).Div(mid).Mul(decimal.NewFromInt(10000)).InexactFloat64()
}

type Book struct {
	mu    sync.RWMutex
	ticks []Tick
	max   int
	last  int64
}

func New(max int) *Book {
	if max <= 0 {
		max = 20000
	}
	return &Book{max: max}
}

func (b *Book) Update(t Tick) {
	if t.TimeMS == 0 {
		t.TimeMS = time.Now().UnixMilli()
	}
	b.mu.Lock()
	b.ticks = append(b.ticks, t)
	if len(b.ticks) > b.max {
		b.ticks = append([]Tick(nil), b.ticks[len(b.ticks)-b.max:]...)
	}
	b.last = t.TimeMS
	b.mu.Unlock()
}

func (b *Book) Last() (Tick, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.ticks) == 0 {
		return Tick{}, false
	}
	return b.ticks[len(b.ticks)-1], true
}

func (b *Book) LastUpdateMS() int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.last
}

func (b *Book) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.ticks)
}

// MidAt returns the mid of the latest tick at or before targetMS.
// If no tick is old enough, it falls back to the first tick after targetMS.
func (b *Book) MidAt(targetMS int64) (decimal.Decimal, int64, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.ticks) == 0 {
		return decimal.Zero, 0, false
	}
	i := sort.Search(len(b.ticks), func(i int) bool { return b.ticks[i].TimeMS > targetMS })
	if i == 0 {
		return b.ticks[0].Mid(), b.ticks[0].TimeMS, true
	}
	t := b.ticks[i-1]
	return t.Mid(), t.TimeMS, true
}

// MidGapMS returns how far the chosen tick is from targetMS.
func (b *Book) MidGapMS(targetMS int64) int64 {
	_, ts, ok := b.MidAt(targetMS)
	if !ok {
		return 1 << 62
	}
	gap := targetMS - ts
	if gap < 0 {
		gap = -gap
	}
	return gap
}
