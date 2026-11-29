package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/shopspring/decimal"
)

// universe builds the candidate list for the perp-maker probe: every symbol
// that exists and is tradable on both MEXC spot and Binance USDⓈ-M perp.
//
// Only tradeability is checked here. Spread and top-of-book are deliberately
// NOT filters: both vary 0.3x-5x within hours for the same coin, so filtering
// on a single snapshot silently removes the coins that dislocate the most (that
// is how BULLA, DYM and JST were lost). Those two conditions are enforced at
// entry time from the live websocket quote instead.
//
// It only uses bulk endpoints (2 calls per venue), so it never looks like
// scraping. A threshold of 0 disables that filter.
type row struct {
	Symbol       string  `json:"symbol"`
	MEXCVolM     float64 `json:"mexc_vol_m_usdt"`
	PerpVolM     float64 `json:"perp_vol_m_usdt"`
	SpotSpreadBP float64 `json:"spot_spread_bp"`
	PerpSpreadBP float64 `json:"perp_spread_bp"`
	TopUSDT      float64 `json:"top_usdt"`
}

type outFile struct {
	GeneratedMS int64    `json:"generated_ms"`
	Filters     filters  `json:"filters"`
	Symbols     []string `json:"symbols"`
	Rows        []row    `json:"rows"`
}

type filters struct {
	MinMEXCVolM     float64 `json:"min_mexc_vol_m_usdt"`
	MinPerpVolM     float64 `json:"min_perp_vol_m_usdt"`
	MaxSpotSpreadBP float64 `json:"max_spot_spread_bp"`
	MaxPerpSpreadBP float64 `json:"max_perp_spread_bp"`
	MinTopUSDT      float64 `json:"min_top_usdt"`
	MinPerpTrades   int64   `json:"min_perp_trades"`
	Limit           int     `json:"limit"`
}

// stableBase skips stablecoin pairs: their basis is peg noise, not a
// dislocation, and they would poison the markout sample.
var stableBase = map[string]bool{
	"USDC": true, "USDP": true, "TUSD": true, "FDUSD": true, "DAI": true,
	"BUSD": true, "EUR": true, "AEUR": true, "USDE": true, "PYUSD": true,
}

func main() {
	var (
		minMEXCVol  = flag.Float64("min-mexc-vol", 50_000, "MEXC spot 24h quote volume tối thiểu (USDT), 0 = tắt")
		minPerpVol  = flag.Float64("min-perp-vol", 200_000, "Binance perp 24h quote volume tối thiểu (USDT), 0 = tắt")
		maxSpotSprd = flag.Float64("max-spot-spread-bp", 0, "spread spot MEXC tối đa (bp), 0 = tắt")
		maxPerpSprd = flag.Float64("max-perp-spread-bp", 0, "spread perp Binance tối đa (bp), 0 = tắt")
		minTop      = flag.Float64("min-top-usdt", 0, "notional top-of-book tối thiểu mỗi bên (USDT), 0 = tắt")
		minTrades   = flag.Int64("min-perp-trades", 500, "số lệnh khớp 24h tối thiểu trên perp, 0 = tắt")
		limit       = flag.Int("limit", 0, "số symbol tối đa, 0 = tất cả")
		outJSON     = flag.String("out", "data/universe.json", "file JSON đầu ra")
		outTXT      = flag.String("out-txt", "data/universe.txt", "file danh sách symbol")
	)
	flag.Parse()

	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	mc := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	bc := binance.NewClient(cfg.BinanceBaseURL)

	fmt.Println("Đang tải exchangeInfo + ticker 24h...")
	mi, err := mc.ExchangeInfo(ctx, "")
	if err != nil {
		fail("MEXC exchangeInfo: " + err.Error())
	}
	mtArr, err := mc.AllTickers(ctx)
	if err != nil {
		fail("MEXC ticker: " + err.Error())
	}
	bi, err := bc.ExchangeInfo(ctx)
	if err != nil {
		fail("Binance exchangeInfo: " + err.Error())
	}
	btArr, err := bc.Ticker24h(ctx)
	if err != nil {
		fail("Binance ticker: " + err.Error())
	}
	bbArr, err := bc.BookTickers(ctx)
	if err != nil {
		fail("Binance bookTicker: " + err.Error())
	}

	mt := map[string]mexc.Ticker24h{}
	for _, t := range mtArr {
		mt[t.Symbol] = t
	}
	bt := map[string]binance.Ticker24h{}
	for _, t := range btArr {
		bt[t.Symbol] = t
	}
	bb := map[string]binance.BookTicker{}
	for _, t := range bbArr {
		bb[t.Symbol] = t
	}

	spotOK := map[string]bool{}
	for _, s := range mi.Symbols {
		if s.QuoteAsset == "USDT" && s.Status == "1" && s.IsSpotTradingAllowed && !stableBase[s.BaseAsset] {
			spotOK[s.Symbol] = true
		}
	}
	perpOK := map[string]bool{}
	for _, s := range bi.Symbols {
		if s.QuoteAsset == "USDT" && s.ContractType == "PERPETUAL" && s.Status == "TRADING" {
			perpOK[s.Symbol] = true
		}
	}

	var rows []row
	for sym := range spotOK {
		if !perpOK[sym] {
			continue
		}
		m, ok := mt[sym]
		if !ok {
			continue
		}
		b, ok := bt[sym]
		if !ok {
			continue
		}
		bk, ok := bb[sym]
		if !ok {
			continue
		}
		mVol := m.QuoteVolume.InexactFloat64()
		bVol := b.QuoteVolume.InexactFloat64()
		if *minMEXCVol > 0 && mVol < *minMEXCVol {
			continue
		}
		if *minPerpVol > 0 && bVol < *minPerpVol {
			continue
		}
		if *minTrades > 0 && b.Count < *minTrades {
			continue
		}
		ss := spreadBP(m.BidPrice, m.AskPrice)
		ps := spreadBP(bk.BidPrice, bk.AskPrice)
		if *maxSpotSprd > 0 && ss > *maxSpotSprd {
			continue
		}
		if *maxPerpSprd > 0 && ps > *maxPerpSprd {
			continue
		}
		top := minF(topNotionalMEXC(m), topNotionalBin(bk))
		if *minTop > 0 && top < *minTop {
			continue
		}
		rows = append(rows, row{sym, mVol / 1e6, bVol / 1e6, ss, ps, top})
	}

	// Rank by the weaker of the two venues' volume so a symbol has to be
	// liquid on both legs, not just one.
	sort.Slice(rows, func(i, j int) bool {
		a, b := minF(rows[i].MEXCVolM, rows[i].PerpVolM), minF(rows[j].MEXCVolM, rows[j].PerpVolM)
		if a == b {
			return rows[i].Symbol < rows[j].Symbol
		}
		return a > b
	})
	total := len(rows)
	if *limit > 0 && len(rows) > *limit {
		rows = rows[:*limit]
	}

	symbols := make([]string, len(rows))
	for i, r := range rows {
		symbols[i] = r.Symbol
	}
	o := outFile{
		GeneratedMS: time.Now().UnixMilli(),
		Filters: filters{
			MinMEXCVolM:     *minMEXCVol / 1e6,
			MinPerpVolM:     *minPerpVol / 1e6,
			MaxSpotSpreadBP: *maxSpotSprd,
			MaxPerpSpreadBP: *maxPerpSprd,
			MinTopUSDT:      *minTop,
			MinPerpTrades:   *minTrades,
			Limit:           *limit,
		},
		Symbols: symbols,
		Rows:    rows,
	}
	if err := writeJSON(*outJSON, o); err != nil {
		fail("ghi JSON: " + err.Error())
	}
	if err := writeLines(*outTXT, symbols); err != nil {
		fail("ghi txt: " + err.Error())
	}

	fmt.Printf("\n%-12s %10s %10s %8s %8s %10s\n", "SYMBOL", "MEXCm$", "PERPm$", "SPOTbp", "PERPbp", "TOP$")
	for _, r := range rows {
		fmt.Printf("%-12s %10.1f %10.1f %8.1f %8.1f %10.0f\n",
			r.Symbol, r.MEXCVolM, r.PerpVolM, r.SpotSpreadBP, r.PerpSpreadBP, r.TopUSDT)
	}
	fmt.Printf("\nỨng viên: %d (tổng %d trước khi cắt) → %s\n", len(rows), total, *outJSON)
}

func spreadBP(bid, ask decimal.Decimal) float64 {
	if bid.LessThanOrEqual(decimal.Zero) || ask.LessThanOrEqual(decimal.Zero) || ask.LessThan(bid) {
		return 1e9
	}
	mid := bid.Add(ask).Div(decimal.NewFromInt(2))
	return ask.Sub(bid).Div(mid).Mul(decimal.NewFromInt(10000)).InexactFloat64()
}

func topNotionalMEXC(t mexc.Ticker24h) float64 {
	return minF(t.BidPrice.Mul(t.BidQty).InexactFloat64(), t.AskPrice.Mul(t.AskQty).InexactFloat64())
}

func topNotionalBin(t binance.BookTicker) float64 {
	return minF(t.BidPrice.Mul(t.BidQty).InexactFloat64(), t.AskPrice.Mul(t.AskQty).InexactFloat64())
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func writeLines(path string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b []byte
	for _, l := range lines {
		b = append(b, l...)
		b = append(b, '\n')
	}
	return os.WriteFile(path, b, 0o644)
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}
