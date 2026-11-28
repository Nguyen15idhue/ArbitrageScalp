package probe

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/marketdata"
	"github.com/shopspring/decimal"
)

type pendingProbe struct {
	rec     journal.ProbeRecord
	t0      int64
	set     map[int64]bool
	gtxDone bool
}

type Tracker struct {
	cfg   *config.Config
	book  *marketdata.Book
	perp  *binance.PerpBook
	run   *journal.Run
	stats *Stats

	mu    sync.Mutex
	items map[string]*pendingProbe
}

func NewTracker(cfg *config.Config, book *marketdata.Book, perp *binance.PerpBook, run *journal.Run, stats *Stats) *Tracker {
	return &Tracker{cfg: cfg, book: book, perp: perp, run: run, stats: stats, items: map[string]*pendingProbe{}}
}

func (t *Tracker) Add(rec journal.ProbeRecord, t0 int64) {
	t.mu.Lock()
	t.items[rec.ProbeID] = &pendingProbe{rec: rec, t0: t0, set: map[int64]bool{}}
	t.mu.Unlock()
}

func (t *Tracker) Run(ctx context.Context) {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			t.step(now.UnixMilli())
		}
	}
}

func (t *Tracker) step(now int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	maxOff := t.maxOffset()
	for id, p := range t.items {
		for _, off := range t.cfg.MidOffsetsMS {
			if p.set[off] || now < p.t0+off {
				continue
			}
			mid, _, ok := t.book.MidAt(p.t0 + off)
			if !ok {
				continue
			}
			gap := t.book.MidGapMS(p.t0 + off)
			if gap > int64(t.cfg.StaleMS) {
				continue
			}
			t.setMark(p, off, mid)
		}
		if !p.gtxDone && now >= p.t0+1000 {
			p.gtxDone = true
			ask := p.rec.PerpAskT0
			if ask.GreaterThan(decimal.Zero) {
				trades := t.perp.TradesBetween(p.t0, p.t0+1000)
				count := 0
				first := decimal.Zero
				fill200, fill1s := false, false
				for _, tr := range trades {
					if !tr.BuyerMaker && tr.Price.GreaterThanOrEqual(ask) {
						count++
						if first.IsZero() {
							first = tr.Price
						}
						if tr.TimeMS <= p.t0+200 {
							fill200 = true
						}
						fill1s = true
					}
				}
				p.rec.GTXFill200ms = fill200
				p.rec.GTXFill1s = fill1s
				p.rec.GTXFillPrice = first
				p.rec.GTXTradeCount1s = count
			}
		}
		for _, off := range []int64{10000, 60000} {
			pm, _, ok := t.perp.MidAt(p.t0 + off)
			if !ok {
				continue
			}
			sm, _, sok := t.book.MidAt(p.t0 + off)
			if !sok || sm.IsZero() {
				continue
			}
			basis, _ := pm.Sub(sm).Div(sm).Mul(decimal.NewFromInt(10000)).Float64()
			m := pm
			b := basis
			if off == 10000 {
				p.rec.PerpMidT10s = &m
				p.rec.BasisT10sBP = &b
			} else {
				p.rec.PerpMidT60s = &m
				p.rec.BasisT60sBP = &b
			}
		}
		if now >= p.t0+maxOff+1000 {
			if err := t.run.AppendProbe(p.rec); err == nil {
				t.stats.AddDone(p.rec)
			}
			delete(t.items, id)
		}
	}
}

func (t *Tracker) maxOffset() int64 {
	if len(t.cfg.MidOffsetsMS) == 0 {
		return 0
	}
	cp := append([]int64(nil), t.cfg.MidOffsetsMS...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return cp[len(cp)-1]
}

func (t *Tracker) setMark(p *pendingProbe, off int64, mid decimal.Decimal) {
	p.set[off] = true
	m := mid
	switch off {
	case 200:
		p.rec.MidT200 = &m
	case 1000:
		p.rec.MidT1s = &m
	case 2000:
		p.rec.MidT2s = &m
	case 5000:
		p.rec.MidT5s = &m
	case 10000:
		p.rec.MidT10s = &m
	case 30000:
		p.rec.MidT30s = &m
	case 60000:
		p.rec.MidT60s = &m
	}
}

func (t *Tracker) Wait(ctx context.Context) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		t.mu.Lock()
		n := len(t.items)
		t.mu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
