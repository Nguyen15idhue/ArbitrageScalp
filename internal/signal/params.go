package signal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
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
}

// ParamsFile is the on-disk cache so a restart never re-fetches klines from the
// venue. MEXC rate-limits (and can block) REST polling, so this file is
// produced by `cmd/fitparams` on a machine that is allowed to call REST.
type ParamsFile struct {
	Version     int               `json:"version"`
	GeneratedMS int64             `json:"generated_ms"`
	Source      string            `json:"source"`
	Symbols     map[string]Params `json:"symbols"`
}

const ParamsVersion = 1

// Fit pulls 1m klines from both venues and fits median/sigma of the basis.
func Fit(ctx context.Context, mc *mexc.Client, bc *binance.Client, symbol string, days int) (Params, error) {
	if days <= 0 {
		days = 30
	}
	now := time.Now().UnixMilli()
	end := (now / 60000) * 60000
	start := end - int64(days)*1440*60000

	var mk []mexc.Kline
	for cur := start; cur < end; {
		chunkEnd := cur + 500*60000 - 1
		if chunkEnd > end {
			chunkEnd = end
		}
		ks, err := mc.Klines(ctx, symbol, "1m", cur, chunkEnd, 500)
		if err != nil {
			return Params{}, fmt.Errorf("fit %s: mexc klines: %w", symbol, err)
		}
		mk = append(mk, ks...)
		if len(ks) == 0 {
			break
		}
		cur = chunkEnd + 1
	}
	need := days*1440/2 + 500
	bk, err := bc.Klines(ctx, symbol, "1m", 0, 0, minInt(need, 1500))
	if err != nil {
		return Params{}, fmt.Errorf("fit %s: binance klines: %w", symbol, err)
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
		return Params{}, fmt.Errorf("fit %s: chỉ %d nến chung", symbol, len(basis))
	}
	med := median(basis)
	var ss float64
	for _, v := range basis {
		d := v - med
		ss += d * d
	}
	return Params{
		Symbol:      symbol,
		Median:      med,
		Sigma:       math.Sqrt(ss / float64(len(basis)-1)),
		Bars:        len(basis),
		GeneratedMS: time.Now().UnixMilli(),
	}, nil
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
		return nil, fmt.Errorf("params %s: version %d không hỗ trợ", path, pf.Version)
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
	b, err := json.MarshalIndent(pf, "", "  ")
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

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
