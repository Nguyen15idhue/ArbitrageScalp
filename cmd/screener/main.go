package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/shopspring/decimal"
)

type candidate struct {
	Symbol        string  `json:"symbol"`
	SigmaPct      float64 `json:"sigma_basis_pct"`
	HalfLifeMin   float64 `json:"half_life_min"`
	SpotSpreadBP  float64 `json:"spot_spread_bp"`
	PerpSpreadBP  float64 `json:"perp_spread_bp"`
	MEXCVolumeM   float64 `json:"mexc_volume_m_usdt"`
	BinVolumeM    float64 `json:"binance_volume_m_usdt"`
	MEXCDepthUSDT float64 `json:"mexc_depth_02pct_usdt"`
	BinDepthUSDT  float64 `json:"binance_depth_02pct_usdt"`
	TopUSDT       float64 `json:"top_of_book_usdt"`
	Candles       int     `json:"candles"`
	Pass          bool    `json:"pass"`
	Fail          string  `json:"fail,omitempty"`
}

func main() {
	var (
		size          = flag.Float64("size", 40, "probe notional USDT")
		fundingHours  = flag.Int("funding-hours", 4, "required Binance funding interval hours")
		minDepthMEXC  = flag.Float64("min-depth", 30000, "min MEXC depth @0.2% USDT")
		minVolumeMEXC = flag.Float64("min-volume-mexc", 3_000_000, "min MEXC spot 24h quote volume USDT")
		minVolumeBin  = flag.Float64("min-volume-binance", 3_000_000, "min Binance perp 24h quote volume USDT")
		topN          = flag.Int("top", 3, "number of candidates to print")
		jsonOut       = flag.Bool("json", false, "print JSON")
	)
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	mc := mexc.NewClient("https://api.mexc.com", "", "", 5000)
	bc := binance.NewClient("https://fapi.binance.com")

	fmt.Println("Đang tải exchangeInfo / ticker / funding...")
	mi, err := mc.ExchangeInfo(ctx, "")
	check(err, "MEXC exchangeInfo")
	bi, err := bc.ExchangeInfo(ctx)
	check(err, "Binance exchangeInfo")
	fi, err := bc.FundingInfo(ctx)
	check(err, "Binance fundingInfo")

	mtArr, err := mc.AllTickers(ctx)
	check(err, "MEXC ticker")
	mt := map[string]mexc.Ticker24h{}
	for _, t := range mtArr {
		mt[t.Symbol] = t
	}
	btArr, err := bc.Ticker24h(ctx)
	check(err, "Binance ticker")
	bt := map[string]binance.Ticker24h{}
	for _, t := range btArr {
		bt[t.Symbol] = t
	}
	bbArr, err := bc.BookTickers(ctx)
	check(err, "Binance bookTicker")
	bb := map[string]binance.BookTicker{}
	for _, t := range bbArr {
		bb[t.Symbol] = t
	}

	mSymbols := map[string]bool{}
	for _, s := range mi.Symbols {
		if s.QuoteAsset == "USDT" && s.Status == "1" && s.IsSpotTradingAllowed {
			mSymbols[s.Symbol] = true
		}
	}
	bSymbols := map[string]bool{}
	for _, s := range bi.Symbols {
		if s.QuoteAsset == "USDT" && s.ContractType == "PERPETUAL" && s.Status == "TRADING" {
			bSymbols[s.Symbol] = true
		}
	}
	f4 := map[string]bool{}
	for _, f := range fi {
		if f.FundingIntervalHours == *fundingHours {
			f4[f.Symbol] = true
		}
	}

	var pre []string
	for sym := range mSymbols {
		if !bSymbols[sym] || !f4[sym] {
			continue
		}
		m, ok1 := mt[sym]
		b, ok2 := bt[sym]
		bk, ok3 := bb[sym]
		if !ok1 || !ok2 || !ok3 {
			continue
		}
		if b.QuoteVolume.InexactFloat64() < *minVolumeBin {
			continue
		}
		if m.BidPrice.InexactFloat64() <= 0 || m.AskPrice.InexactFloat64() <= 0 {
			continue
		}
		if spreadBPF(m.BidPrice, m.AskPrice) > 10 {
			continue
		}
		if spreadBPF(bk.BidPrice, bk.AskPrice) > 5 {
			continue
		}
		if topNotional(m) < 20 || topNotionalBin(bk) < 20 {
			continue
		}
		if m.QuoteVolume.InexactFloat64() < *minVolumeMEXC {
			continue
		}
		pre = append(pre, sym)
	}
	sort.Strings(pre)
	fmt.Printf("Universe 4h=%d | prefilter=%d\n", len(f4), len(pre))

	results := make([]candidate, 0, len(pre))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, sym := range pre {
		wg.Add(1)
		go func(sym string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := scan(ctx, mc, bc, sym, mt[sym], bt[sym], bb[sym], *minDepthMEXC)
			mu.Lock()
			results = append(results, r)
			mu.Unlock()
		}(sym)
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		if results[i].Pass != results[j].Pass {
			return results[i].Pass
		}
		return results[i].SigmaPct > results[j].SigmaPct
	})

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(results)
		return
	}

	fmt.Printf("\n%-12s %8s %8s %7s %7s %9s %9s %8s %s\n",
		"SYMBOL", "SIGMA%", "HL(ph)", "SPOTbp", "PERPbp", "MEXCdep", "BINdep", "TOP$", "KẾT QUẢ")
	pass := 0
	for i, r := range results {
		if r.Pass {
			pass++
		}
		if i >= *topN && !r.Pass {
			continue
		}
		status := "ĐẠT"
		if !r.Pass {
			status = "loại: " + r.Fail
		}
		fmt.Printf("%-12s %8.3f %8.1f %7.1f %7.1f %9.0f %9.0f %8.0f %s\n",
			r.Symbol, r.SigmaPct, r.HalfLifeMin, r.SpotSpreadBP, r.PerpSpreadBP,
			r.MEXCDepthUSDT, r.BinDepthUSDT, r.TopUSDT, status)
	}
	fmt.Printf("\nTổng đạt: %d/%d (size=$%.0f, min depth MEXC=$%.0f)\n", pass, len(results), *size, *minDepthMEXC)
	if pass == 0 {
		os.Exit(1)
	}
}

func check(err error, what string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "LỖI %s: %v\n", what, err)
		os.Exit(2)
	}
}

func topNotional(m mexc.Ticker24h) float64 {
	a := m.BidPrice.Mul(m.BidQty).InexactFloat64()
	b := m.AskPrice.Mul(m.AskQty).InexactFloat64()
	if a < b {
		return a
	}
	return b
}

func topNotionalBin(b binance.BookTicker) float64 {
	x := b.BidPrice.Mul(b.BidQty).InexactFloat64()
	y := b.AskPrice.Mul(b.AskQty).InexactFloat64()
	if x < y {
		return x
	}
	return y
}

func spreadBPF(bid, ask decimal.Decimal) float64 {
	if bid.LessThanOrEqual(decimal.Zero) || ask.LessThanOrEqual(decimal.Zero) || ask.LessThan(bid) {
		return 1e9
	}
	mid := bid.Add(ask).Div(decimal.NewFromInt(2))
	return ask.Sub(bid).Div(mid).Mul(decimal.NewFromInt(10000)).InexactFloat64()
}

func mexcKlines(ctx context.Context, c *mexc.Client, sym string, need int) ([]mexc.Kline, error) {
	now := time.Now().UnixMilli()
	end := (now / 60000) * 60000
	start := end - int64(need)*60000
	var out []mexc.Kline
	for cur := start; cur < end; {
		chunkEnd := cur + 500*60000 - 1
		if chunkEnd > end {
			chunkEnd = end
		}
		ks, err := c.Klines(ctx, sym, "1m", cur, chunkEnd, 500)
		if err != nil {
			return nil, err
		}
		out = append(out, ks...)
		if len(ks) == 0 {
			break
		}
		cur = chunkEnd + 1
	}
	seen := map[int64]bool{}
	var dedup []mexc.Kline
	for _, k := range out {
		if k.CloseTime < now && !seen[k.OpenTime] {
			seen[k.OpenTime] = true
			dedup = append(dedup, k)
		}
	}
	sort.Slice(dedup, func(i, j int) bool { return dedup[i].OpenTime < dedup[j].OpenTime })
	if len(dedup) > need {
		dedup = dedup[len(dedup)-need:]
	}
	return dedup, nil
}

func scan(ctx context.Context, mc *mexc.Client, bc *binance.Client, sym string,
	m mexc.Ticker24h, b binance.Ticker24h, bk binance.BookTicker, minDepthMEXC float64) candidate {
	r := candidate{Symbol: sym, SpotSpreadBP: spreadBPF(m.BidPrice, m.AskPrice), PerpSpreadBP: spreadBPF(bk.BidPrice, bk.AskPrice)}
	r.MEXCVolumeM = m.QuoteVolume.InexactFloat64() / 1e6
	r.BinVolumeM = b.QuoteVolume.InexactFloat64() / 1e6
	r.TopUSDT = math.Min(topNotional(m), topNotionalBin(bk))

	mk, err := mexcKlines(ctx, mc, sym, 1441)
	if err != nil {
		r.Fail = "mexc klines: " + err.Error()
		return r
	}
	now := time.Now().UnixMilli()
	bkl, err := bc.Klines(ctx, sym, "1m", 0, 0, 1500)
	if err != nil {
		r.Fail = "binance klines: " + err.Error()
		return r
	}
	mcMap := map[int64]decimal.Decimal{}
	for _, k := range mk {
		if k.CloseTime < now {
			mcMap[k.OpenTime] = k.Close
		}
	}
	bcMap := map[int64]decimal.Decimal{}
	for _, k := range bkl {
		if k.CloseTime < now {
			bcMap[k.OpenTime] = k.Close
		}
	}
	var ts []int64
	for t := range mcMap {
		if _, ok := bcMap[t]; ok {
			ts = append(ts, t)
		}
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
	if len(ts) < 1000 {
		r.Fail = fmt.Sprintf("chỉ %d nến chung", len(ts))
		return r
	}
	basis := make([]float64, 0, len(ts))
	for _, t := range ts {
		s := mcMap[t].InexactFloat64()
		p := bcMap[t].InexactFloat64()
		if s > 0 && p > 0 {
			basis = append(basis, p/s-1)
		}
	}
	r.Candles = len(basis)
	r.SigmaPct, r.HalfLifeMin = stdevHalfLife(basis)

	md, err := mc.Depth(ctx, sym, 500)
	if err != nil {
		r.Fail = "mexc depth: " + err.Error()
		return r
	}
	bd, err := bc.Depth(ctx, sym, 500)
	if err != nil {
		r.Fail = "binance depth: " + err.Error()
		return r
	}
	mid := m.BidPrice.Add(m.AskPrice).Div(decimal.NewFromInt(2))
	r.MEXCDepthUSDT = depthSum(md.Bids, mid, md.Asks).InexactFloat64()
	bmid := bk.BidPrice.Add(bk.AskPrice).Div(decimal.NewFromInt(2))
	r.BinDepthUSDT = depthSumBin(bd.Bids, bmid, bd.Asks).InexactFloat64()

	r.Fail = ""
	if r.SigmaPct < 0.10 {
		r.Fail = fmt.Sprintf("sigma %.3f%% < 0.10%%", r.SigmaPct)
	} else if r.HalfLifeMin < 1 {
		r.Fail = fmt.Sprintf("half-life %.1f < 1 phút", r.HalfLifeMin)
	} else if r.SpotSpreadBP > 10 {
		r.Fail = fmt.Sprintf("spot spread %.1fbp > 10", r.SpotSpreadBP)
	} else if r.PerpSpreadBP > 5 {
		r.Fail = fmt.Sprintf("perp spread %.1fbp > 5", r.PerpSpreadBP)
	} else if r.MEXCDepthUSDT < minDepthMEXC {
		r.Fail = fmt.Sprintf("depth MEXC %.0f < %.0f", r.MEXCDepthUSDT, minDepthMEXC)
	} else if r.BinDepthUSDT < 30000 {
		r.Fail = fmt.Sprintf("depth Binance %.0f < 30000", r.BinDepthUSDT)
	} else if r.TopUSDT < 20 {
		r.Fail = fmt.Sprintf("top %.0f < 20", r.TopUSDT)
	} else {
		r.Pass = true
	}
	return r
}

func stdevHalfLife(x []float64) (float64, float64) {
	n := len(x)
	if n < 3 {
		return 0, 0
	}
	var sum float64
	for _, v := range x {
		sum += v
	}
	mu := sum / float64(n)
	var ss float64
	for _, v := range x {
		d := v - mu
		ss += d * d
	}
	sd := math.Sqrt(ss / float64(n-1))
	var num, den float64
	for i := 1; i < n; i++ {
		num += (x[i] - mu) * (x[i-1] - mu)
		den += (x[i-1] - mu) * (x[i-1] - mu)
	}
	if den == 0 {
		return sd * 100, math.Inf(1)
	}
	phi := num / den
	if phi <= 0 || phi >= 1 {
		return sd * 100, math.Inf(1)
	}
	return sd * 100, -math.Log(2) / math.Log(phi)
}

func depthSum(bids []mexc.DepthLevel, mid decimal.Decimal, asks []mexc.DepthLevel) decimal.Decimal {
	lo := mid.Mul(decimal.NewFromFloat(0.998))
	hi := mid.Mul(decimal.NewFromFloat(1.002))
	total := decimal.Zero
	for _, l := range bids {
		if l.Price.GreaterThanOrEqual(lo) && l.Price.LessThanOrEqual(hi) {
			total = total.Add(l.Price.Mul(l.Qty))
		}
	}
	for _, l := range asks {
		if l.Price.GreaterThanOrEqual(lo) && l.Price.LessThanOrEqual(hi) {
			total = total.Add(l.Price.Mul(l.Qty))
		}
	}
	return total
}

func depthSumBin(bids []binance.DepthLevel, mid decimal.Decimal, asks []binance.DepthLevel) decimal.Decimal {
	lo := mid.Mul(decimal.NewFromFloat(0.998))
	hi := mid.Mul(decimal.NewFromFloat(1.002))
	total := decimal.Zero
	for _, l := range bids {
		if l.Price.GreaterThanOrEqual(lo) && l.Price.LessThanOrEqual(hi) {
			total = total.Add(l.Price.Mul(l.Qty))
		}
	}
	for _, l := range asks {
		if l.Price.GreaterThanOrEqual(lo) && l.Price.LessThanOrEqual(hi) {
			total = total.Add(l.Price.Mul(l.Qty))
		}
	}
	return total
}
