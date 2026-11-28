package signal

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/shopspring/decimal"
)

type Monitor struct {
	symbol string
	median float64
	sigma  float64
	mc     *mexc.Client
	bc     *binance.Client
}

func New(ctx context.Context, mc *mexc.Client, bc *binance.Client, symbol string) (*Monitor, error) {
	now := time.Now().UnixMilli()
	end := (now / 60000) * 60000
	start := end - 1441*60000

	var mk []mexc.Kline
	for cur := start; cur < end; {
		chunkEnd := cur + 500*60000 - 1
		if chunkEnd > end {
			chunkEnd = end
		}
		ks, err := mc.Klines(ctx, symbol, "1m", cur, chunkEnd, 500)
		if err != nil {
			return nil, err
		}
		mk = append(mk, ks...)
		if len(ks) == 0 {
			break
		}
		cur = chunkEnd + 1
	}
	bk, err := bc.Klines(ctx, symbol, "1m", 0, 0, 1500)
	if err != nil {
		return nil, err
	}

	mcMap := map[int64]decimal.Decimal{}
	for _, k := range mk {
		if k.CloseTime < now {
			mcMap[k.OpenTime] = k.Close
		}
	}
	bcMap := map[int64]decimal.Decimal{}
	for _, k := range bk {
		if k.CloseTime < now {
			bcMap[k.OpenTime] = k.Close
		}
	}
	var basis []float64
	for t, s := range mcMap {
		p, ok := bcMap[t]
		if !ok {
			continue
		}
		sf, pf := s.InexactFloat64(), p.InexactFloat64()
		if sf > 0 && pf > 0 {
			basis = append(basis, pf/sf-1)
		}
	}
	if len(basis) < 500 {
		return nil, fmt.Errorf("signal: chỉ %d nến chung", len(basis))
	}
	med := median(basis)
	var ss float64
	for _, v := range basis {
		d := v - med
		ss += d * d
	}
	sd := math.Sqrt(ss / float64(len(basis)-1))
	return &Monitor{symbol: symbol, median: med, sigma: sd, mc: mc, bc: bc}, nil
}

func (m *Monitor) Z(ctx context.Context) (float64, error) {
	mb, err := m.mc.BookTicker(ctx, m.symbol)
	if err != nil {
		return 0, err
	}
	bb, err := m.bc.BookTicker(ctx, m.symbol)
	if err != nil {
		return 0, err
	}
	sm := mb.BidPrice.Add(mb.AskPrice).Div(decimal.NewFromInt(2)).InexactFloat64()
	pm := bb.BidPrice.Add(bb.AskPrice).Div(decimal.NewFromInt(2)).InexactFloat64()
	if sm <= 0 || pm <= 0 {
		return 0, fmt.Errorf("signal: mid không hợp lệ")
	}
	if m.sigma == 0 {
		return 0, nil
	}
	basis := pm/sm - 1
	return (basis - m.median) / m.sigma, nil
}

func (m *Monitor) Params() (median, sigma float64) { return m.median, m.sigma }

func median(x []float64) float64 {
	cp := append([]float64(nil), x...)
	sort.Float64s(cp)
	n := len(cp)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2
}
