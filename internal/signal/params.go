package signal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/shopspring/decimal"
)

// Params is the fitted basis distribution for one symbol.
// basis = perp_mid/spot_mid - 1, expressed as a fraction (not bp).
type Params struct {
	Symbol      string  `json:"symbol"`
	Median      float64 `json:"median"`
	Sigma       float64 `json:"sigma"`
	Bars        int     `json:"bars"`
	GeneratedMS int64   `json:"generated_ms"`
	// BasisBP carries the last window of 1-minute basis samples in basis
	// points, oldest first. The probe uses it to run a rolling 1440-minute
	// window instead of freezing the distribution at fit time.
	BasisBP []int32 `json:"basis_bp,omitempty"`
	// Opportunity stats from replaying the entry gate over the fitted history.
	OppsPerDay  float64 `json:"opps_per_day"`
	QualifyMin  int     `json:"qualify_minutes"`
	EvalMinutes int     `json:"eval_minutes"`
	MaxDislocBP float64 `json:"max_disloc_bp"`
	MaxZ        float64 `json:"max_z"`
}

// Gate is the entry condition, shared by the replay and the live runner so the
// two can never disagree.
type Gate struct {
	MinZ        float64
	MaxZ        float64
	MinDislocBP float64
}

// ParamsFile is the on-disk cache so a restart never re-fetches klines from the
// venue. MEXC rate-limits (and can block) REST polling, so this file is
// produced by `cmd/fitparams` on a machine that is allowed to call REST.
type ParamsFile struct {
	Version     int               `json:"version"`
	GeneratedMS int64             `json:"generated_ms"`
	Source      string            `json:"source"`
	MinSigmaBP  float64           `json:"min_sigma_bp,omitempty"`
	WindowMin   int               `json:"window_minutes,omitempty"`
	Symbols     map[string]Params `json:"symbols"`
	// Rejected records symbols that were fitted but not selected, with the
	// reason, so the universe decision is auditable.
	Rejected map[string]string `json:"rejected,omitempty"`
}

const ParamsVersion = 2

// RequestPause throttles consecutive kline requests inside Fit. MEXC allows
// roughly 20 requests/s per IP for public endpoints; a burst of chunked kline
// calls is what gets an IP throttled.
var RequestPause = 120 * time.Millisecond

// FitSeries fetches 1m klines for the last `minutes` minutes on both venues and
// returns the ordered basis series in basis points (oldest first).
func FitSeries(ctx context.Context, mc *mexc.Client, bc *binance.Client, symbol string, minutes int) ([]float64, error) {
	if minutes < 300 {
		minutes = 300
	}
	now := time.Now().UnixMilli()
	end := (now / 60000) * 60000
	start := end - int64(minutes+60)*60000

	mk, err := mexcKlinesRange(ctx, mc, symbol, start, end)
	if err != nil {
		return nil, fmt.Errorf("fit %s: mexc klines: %w", symbol, err)
	}
	if RequestPause > 0 {
		time.Sleep(RequestPause)
	}
	bk, err := binanceKlinesRange(ctx, bc, symbol, start, end)
	if err != nil {
		return nil, fmt.Errorf("fit %s: binance klines: %w", symbol, err)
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
	var ts []int64
	for t := range mcMap {
		if _, ok := bcMap[t]; ok {
			ts = append(ts, t)
		}
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
	series := make([]float64, 0, len(ts))
	for _, t := range ts {
		sf := mcMap[t].InexactFloat64()
		pf := bcMap[t].InexactFloat64()
		if sf > 0 && pf > 0 {
			series = append(series, (pf/sf-1)*10000)
		}
	}
	if len(series) < 300 {
		return nil, fmt.Errorf("fit %s: chỉ %d nến chung", symbol, len(series))
	}
	if len(series) > minutes {
		series = series[len(series)-minutes:]
	}
	return series, nil
}

// Summarize replays the gate over the fitted series with the same rolling
// window the live runner uses, so the universe is chosen by how often the coin
// can actually qualify — not by a guess.
func Summarize(symbol string, series []float64, window int, g Gate, evalMinutes int) Params {
	if window <= 0 {
		window = DefaultWindowMinutes
	}
	seed := series
	if len(seed) > window {
		seed = seed[len(seed)-window:]
	}
	start := len(series) - evalMinutes
	if start < window {
		start = window
	}
	if start >= len(series) {
		start = len(series) - 1
	}

	qualify, evaluated := 0, 0
	maxDisloc, maxZ := 0.0, 0.0
	for i := start; i < len(series); i++ {
		med, sig := medianSigma(series[i-window : i])
		if sig <= 0 {
			continue
		}
		disloc := series[i] - med
		z := disloc / sig
		evaluated++
		if disloc > maxDisloc {
			maxDisloc = disloc
		}
		if z > maxZ {
			maxZ = z
		}
		if z >= g.MinZ && z <= g.MaxZ && disloc >= g.MinDislocBP {
			qualify++
		}
	}

	bp := make([]int32, len(seed))
	for i, v := range seed {
		bp[i] = int32(math.Round(v))
	}
	med, sig := medianSigma(seed)
	opssDay := 0.0
	if evaluated > 0 {
		opssDay = float64(qualify) / (float64(evaluated) / 1440)
	}
	return Params{
		Symbol: symbol, Median: med / 10000, Sigma: sig / 10000, Bars: len(seed),
		GeneratedMS: time.Now().UnixMilli(), BasisBP: bp,
		OppsPerDay: opssDay, QualifyMin: qualify, EvalMinutes: evaluated,
		MaxDislocBP: maxDisloc, MaxZ: maxZ,
	}
}

func medianSigma(x []float64) (float64, float64) {
	if len(x) == 0 {
		return 0, 0
	}
	cp := make([]float64, len(x))
	copy(cp, x)
	sort.Float64s(cp)
	n := len(cp)
	med := cp[n/2]
	if n%2 == 0 {
		med = (cp[n/2-1] + cp[n/2]) / 2
	}
	if n < 2 {
		return med, 0
	}
	var ss float64
	for _, v := range cp {
		d := v - med
		ss += d * d
	}
	return med, math.Sqrt(ss / float64(n-1))
}

func mexcKlinesRange(ctx context.Context, c *mexc.Client, symbol string, startMS, endMS int64) ([]mexc.Kline, error) {
	var out []mexc.Kline
	first := true
	for cur := startMS; cur < endMS; {
		chunkEnd := cur + 500*60000 - 1
		if chunkEnd > endMS {
			chunkEnd = endMS
		}
		if !first && RequestPause > 0 {
			time.Sleep(RequestPause)
		}
		first = false
		ks, err := c.Klines(ctx, symbol, "1m", cur, chunkEnd, 500)
		if err != nil {
			return nil, err
		}
		out = append(out, ks...)
		if len(ks) == 0 {
			break
		}
		cur = chunkEnd + 1
	}
	return out, nil
}

func binanceKlinesRange(ctx context.Context, c *binance.Client, symbol string, startMS, endMS int64) ([]binance.Kline, error) {
	var out []binance.Kline
	for cur := startMS; cur < endMS; {
		chunkEnd := cur + 1500*60000 - 1
		if chunkEnd > endMS {
			chunkEnd = endMS
		}
		if RequestPause > 0 {
			time.Sleep(RequestPause)
		}
		ks, err := c.Klines(ctx, symbol, "1m", cur, chunkEnd, 1500)
		if err != nil {
			return nil, err
		}
		out = append(out, ks...)
		if len(ks) == 0 {
			break
		}
		last := ks[len(ks)-1].OpenTime
		if last < cur {
			break
		}
		cur = last + 60000
	}
	return out, nil
}

// LoadParams reads a params file; a missing file is reported as os.ErrNotExist.
func LoadParams(path string) (*ParamsFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pf ParamsFile
	if err := json.Unmarshal(b, &pf); err != nil {
		return nil, fmt.Errorf("params %s: %w", path, err)
	}
	if pf.Version != ParamsVersion {
		return nil, fmt.Errorf("params %s: version %d không hỗ trợ (cần %d)", path, pf.Version, ParamsVersion)
	}
	if len(pf.Symbols) == 0 {
		return nil, errors.New("params: không có symbol nào")
	}
	return &pf, nil
}

// Save writes the params file atomically.
func (pf *ParamsFile) Save(path string) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(pf, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AgeMS returns how old the fit is.
func (pf *ParamsFile) AgeMS(nowMS int64) int64 { return nowMS - pf.GeneratedMS }
