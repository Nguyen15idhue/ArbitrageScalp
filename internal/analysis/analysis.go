package analysis

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/shopspring/decimal"
)

type Point struct {
	OffsetMS int64   `json:"offset_ms"`
	MeanBP   float64 `json:"mean_bp"`
	CI95     float64 `json:"ci95_bp"`
	N        int     `json:"n"`
}

type Group struct {
	Name   string  `json:"name"`
	N      int     `json:"n"`
	MeanBP float64 `json:"mean_bp"`
	CI95   float64 `json:"ci95_bp"`
}

type Summary struct {
	Runs               []string `json:"runs"`
	Count              int      `json:"count"`
	Filled             int      `json:"filled"`
	Cancelled          int      `json:"cancelled"`
	DryRun             int      `json:"dry_run"`
	FillRate           float64  `json:"fill_rate_pct"`
	Markouts           []Point  `json:"markouts"`
	FillEdge           float64  `json:"fill_edge_bp"`
	Adverse10          float64  `json:"adverse_10s_bp"`
	Toxicity10         float64  `json:"toxicity_10s_bp"`
	TotalFeeUSDT       float64  `json:"total_fee_usdt"`
	TotalSlippageUSDT  float64  `json:"total_slippage_usdt"`
	TotalCostUSDT      float64  `json:"total_cost_usdt"`
	CostPerProbeUSDT   float64  `json:"cost_per_probe_usdt"`
	AvgCostPerFillUSDT float64  `json:"avg_cost_per_fill_usdt"`
	CostBP             float64  `json:"cost_bp_of_filled_notional"`
	FilledNotionalUSDT float64  `json:"filled_notional_usdt"`
	BySide             []Group  `json:"by_side"`
	BySize             []Group  `json:"by_size"`
	FilledVsUnfilled   []Group  `json:"filled_vs_unfilled"`
}

var offsets = []int64{200, 1000, 2000, 5000, 10000, 30000, 60000}

func LoadDirs(dirs []string) ([]journal.ProbeRecord, error) {
	var out []journal.ProbeRecord
	for _, d := range dirs {
		ps, err := journal.ReadProbes(d)
		if err != nil {
			return nil, err
		}
		out = append(out, ps...)
	}
	return out, nil
}

func Summarize(runs []string, probes []journal.ProbeRecord) Summary {
	s := Summary{Runs: runs, Count: len(probes)}
	var filled, cancelled, dry int
	var filledVals, unfilledVals []float64
	var fillEdges, adverseVals []float64
	bySide := map[string][]float64{}
	bySize := map[string][]float64{}

	for _, p := range probes {
		if p.DryRun {
			dry++
		}
		fee, _ := p.FeePaid.Float64()
		s.TotalFeeUSDT += fee
		slip, _ := p.SlippageCostUSDT.Float64()
		s.TotalSlippageUSDT += slip
		if p.TFill != 0 {
			notional, _ := p.PClose.Mul(p.QtyFill).Float64()
			s.FilledNotionalUSDT += notional
		}
		if p.TFill != 0 && p.PFill.GreaterThan(decimal.Zero) {
			filled++
			if p.MidT0 != nil {
				sign := signOf(p.Side)
				m0, _ := p.MidT0.Float64()
				pf, _ := p.PFill.Float64()
				if m0 > 0 && pf > 0 {
					fillEdges = append(fillEdges, sign*(m0-pf)/m0*10000)
					if p.MidT10s != nil {
						m10, _ := p.MidT10s.Float64()
						adv := sign * (m10 - m0) / m0 * 10000
						adverseVals = append(adverseVals, adv)
					}
				}
			}
			if v, ok := markoutAt(p, 10000); ok {
				filledVals = append(filledVals, v)
				bySide[p.Side] = append(bySide[p.Side], v)
				bySize[sizeBucket(p)] = append(bySize[sizeBucket(p)], v)
			}
		} else if p.TCancel != 0 {
			cancelled++
			if v, ok := counterfactualAt(p, 10000); ok {
				unfilledVals = append(unfilledVals, v)
			}
		}
	}
	s.Filled, s.Cancelled, s.DryRun = filled, cancelled, dry
	if s.Count > 0 {
		s.FillRate = float64(filled) / float64(s.Count) * 100
		s.CostPerProbeUSDT = (s.TotalFeeUSDT + s.TotalSlippageUSDT) / float64(s.Count)
	}
	s.TotalCostUSDT = s.TotalFeeUSDT + s.TotalSlippageUSDT
	if s.Filled > 0 {
		s.AvgCostPerFillUSDT = s.TotalCostUSDT / float64(s.Filled)
	}
	if s.FilledNotionalUSDT > 0 {
		s.CostBP = s.TotalCostUSDT / s.FilledNotionalUSDT * 10000
	}
	for _, off := range offsets {
		var vals []float64
		for _, p := range probes {
			if v, ok := markoutAt(p, off); ok {
				vals = append(vals, v)
			}
		}
		mean, ci := meanCI(vals)
		s.Markouts = append(s.Markouts, Point{OffsetMS: off, MeanBP: mean, CI95: ci, N: len(vals)})
	}
	s.FillEdge, _ = meanCI(fillEdges)
	s.Adverse10, _ = meanCI(adverseVals)
	fm, _ := meanCI(filledVals)
	um, _ := meanCI(unfilledVals)
	s.Toxicity10 = fm - um
	s.FilledVsUnfilled = []Group{
		{Name: "filled", N: len(filledVals), MeanBP: fm},
		{Name: "unfilled (counterfactual)", N: len(unfilledVals), MeanBP: um},
	}
	for _, side := range []string{"BUY", "SELL"} {
		if vals := bySide[side]; len(vals) > 0 {
			m, ci := meanCI(vals)
			s.BySide = append(s.BySide, Group{Name: side, N: len(vals), MeanBP: m, CI95: ci})
		}
	}
	for _, name := range []string{"<=35", "35-70", ">70"} {
		if vals := bySize[name]; len(vals) > 0 {
			m, ci := meanCI(vals)
			s.BySize = append(s.BySize, Group{Name: name, N: len(vals), MeanBP: m, CI95: ci})
		}
	}
	return s
}

func markoutAt(p journal.ProbeRecord, off int64) (float64, bool) {
	if p.TFill == 0 || !p.PFill.GreaterThan(decimal.Zero) {
		return 0, false
	}
	mid := midAt(p, off)
	if mid == nil {
		return 0, false
	}
	m, _ := mid.Float64()
	f, _ := p.PFill.Float64()
	if m <= 0 || f <= 0 {
		return 0, false
	}
	return signOf(p.Side) * (m - f) / f * 10000, true
}

func counterfactualAt(p journal.ProbeRecord, off int64) (float64, bool) {
	if !p.PLimit.GreaterThan(decimal.Zero) {
		return 0, false
	}
	mid := midAt(p, off)
	if mid == nil {
		return 0, false
	}
	m, _ := mid.Float64()
	pl, _ := p.PLimit.Float64()
	if m <= 0 || pl <= 0 {
		return 0, false
	}
	return signOf(p.Side) * (m - pl) / pl * 10000, true
}

func midAt(p journal.ProbeRecord, off int64) *decimal.Decimal {
	switch off {
	case 200:
		return p.MidT200
	case 1000:
		return p.MidT1s
	case 2000:
		return p.MidT2s
	case 5000:
		return p.MidT5s
	case 10000:
		return p.MidT10s
	case 30000:
		return p.MidT30s
	case 60000:
		return p.MidT60s
	}
	return nil
}

func signOf(side string) float64 {
	if strings.EqualFold(side, "SELL") {
		return -1
	}
	return 1
}

func sizeBucket(p journal.ProbeRecord) string {
	v, _ := p.Size.Float64()
	switch {
	case v <= 35:
		return "<=35"
	case v <= 70:
		return "35-70"
	default:
		return ">70"
	}
}

func meanCI(vals []float64) (float64, float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / float64(len(vals))
	if len(vals) < 2 {
		return mean, 0
	}
	var ss float64
	for _, v := range vals {
		ss += (v - mean) * (v - mean)
	}
	sd := math.Sqrt(ss / float64(len(vals)-1))
	return mean, 1.96 * sd / math.Sqrt(float64(len(vals)))
}

func WriteOutputs(outDir string, s Summary, probes []journal.ProbeRecord) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "summary.json"), b, 0o644); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(outDir, "markout.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"offset_ms", "mean_bp", "ci95_bp", "n"})
	for _, p := range s.Markouts {
		_ = w.Write([]string{fmt.Sprint(p.OffsetMS), fmt.Sprintf("%.4f", p.MeanBP), fmt.Sprintf("%.4f", p.CI95), fmt.Sprint(p.N)})
	}
	w.Flush()
	_ = f.Close()
	if err := os.WriteFile(filepath.Join(outDir, "report.md"), []byte(Report(s)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outDir, "report.html"), []byte(HTMLReport(s)), 0o644)
}

func Report(s Summary) string {
	var b strings.Builder
	b.WriteString("# BÁO CÁO PHASE B\n\n")
	b.WriteString(fmt.Sprintf("- Runs: %s\n", strings.Join(s.Runs, ", ")))
	b.WriteString(fmt.Sprintf("- Probe: %d | Filled: %d | Cancelled: %d | Dry-run: %d\n", s.Count, s.Filled, s.Cancelled, s.DryRun))
	b.WriteString(fmt.Sprintf("- Fill rate: %.2f%%\n", s.FillRate))
	b.WriteString(fmt.Sprintf("- Fill edge: %.2f bp | Adverse@10s: %.2f bp\n", s.FillEdge, s.Adverse10))
	b.WriteString(fmt.Sprintf("- Markout@10s: %.2f bp | Toxicity filled-unfilled: %.2f bp\n\n", pointMean(s.Markouts, 10000), s.Toxicity10))
	b.WriteString(fmt.Sprintf("- Chi phí: $%.4f (phí $%.4f + trượt $%.4f) | $%.4f/probe | $%.4f/fill | %.2f bp notional\n\n",
		s.TotalCostUSDT, s.TotalFeeUSDT, s.TotalSlippageUSDT, s.CostPerProbeUSDT, s.AvgCostPerFillUSDT, s.CostBP))
	b.WriteString("## Markout theo mốc\n\n| Mốc | Mean (bp) | CI95 (bp) | n |\n|---|---:|---:|---:|\n")
	for _, p := range s.Markouts {
		b.WriteString(fmt.Sprintf("| %d ms | %.2f | %.2f | %d |\n", p.OffsetMS, p.MeanBP, p.CI95, p.N))
	}
	b.WriteString("\n## Filled vs Unfilled (counterfactual)\n\n| Nhóm | n | Mean (bp) |\n|---|---:|---:|\n")
	for _, g := range s.FilledVsUnfilled {
		b.WriteString(fmt.Sprintf("| %s | %d | %.2f |\n", g.Name, g.N, g.MeanBP))
	}
	b.WriteString("\n## Theo phía / size\n\n| Nhóm | n | Mean (bp) | CI95 (bp) |\n|---|---:|---:|---:|\n")
	for _, g := range append(append([]Group{}, s.BySide...), s.BySize...) {
		b.WriteString(fmt.Sprintf("| %s | %d | %.2f | %.2f |\n", g.Name, g.N, g.MeanBP, g.CI95))
	}
	b.WriteString("\n## Hạn chế\n\n")
	b.WriteString("- Phase B chạy BUY-only; chưa đo SELL-side.\n")
	b.WriteString("- Không lọc ±3 phút quanh funding trong phiên bản này; cần bổ sung nếu chạy qua mốc funding.\n")
	b.WriteString("- Mốc +200 ms bị nhiễu do latency VN ~120–150 ms; không dùng để kết luận.\n")
	return b.String()
}

func pointMean(ps []Point, off int64) float64 {
	for _, p := range ps {
		if p.OffsetMS == off {
			return p.MeanBP
		}
	}
	return 0
}

func HTMLReport(s Summary) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Phase B Report</title><style>
:root{--bg:#0d1117;--p:#161b22;--l:#30363d;--t:#e6edf3;--d:#8b949e;--ok:#3fb950;--bad:#f85149}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--t);font:14px/1.5 "Segoe UI",system-ui,sans-serif}
main{max-width:1000px;margin:0 auto;padding:24px}h1{font-size:20px;margin:0 0 4px}h2{font-size:15px;margin:24px 0 8px;color:#c9d1d9}
small{color:var(--d)}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px;margin:16px 0}
.card{background:var(--p);border:1px solid var(--l);border-radius:8px;padding:10px}.k{color:var(--d);font-size:12px}.v{font-size:19px;font-weight:600}
table{width:100%;border-collapse:collapse;background:var(--p);border:1px solid var(--l);border-radius:8px;overflow:hidden}
th,td{padding:7px 9px;border-bottom:1px solid var(--l);text-align:right;font-variant-numeric:tabular-nums}th:first-child,td:first-child{text-align:left}th{color:var(--d);font-size:12px;font-weight:500}
tr:last-child td{border-bottom:0}.ok{color:var(--ok)}.bad{color:var(--bad)}ul{color:var(--d)}
</style></head><body><main>`)
	b.WriteString(`<h1>BÁO CÁO PHASE B — TAOUSDT</h1><small>` + strings.Join(s.Runs, ", ") + `</small><div class="grid">`)
	b.WriteString(fmt.Sprintf(`<div class="card"><div class="k">Probe</div><div class="v">%d</div></div>`, s.Count))
	b.WriteString(fmt.Sprintf(`<div class="card"><div class="k">Fills</div><div class="v ok">%d</div></div>`, s.Filled))
	b.WriteString(fmt.Sprintf(`<div class="card"><div class="k">Fill rate</div><div class="v">%.2f%%</div></div>`, s.FillRate))
	b.WriteString(fmt.Sprintf(`<div class="card"><div class="k">Markout@10s</div><div class="v %s">%.2f bp</div></div>`,
		cls(pointMean(s.Markouts, 10000)), pointMean(s.Markouts, 10000)))
	b.WriteString(fmt.Sprintf(`<div class="card"><div class="k">Chi phí</div><div class="v">$%.4f</div><div class="k">$%.5f/probe</div></div>`,
		s.TotalCostUSDT, s.CostPerProbeUSDT))
	b.WriteString(`</div><h2>Markout theo mốc</h2><table><tr><th>Mốc</th><th>Mean (bp)</th><th>CI95 (bp)</th><th>n</th></tr>`)
	for _, p := range s.Markouts {
		b.WriteString(fmt.Sprintf(`<tr><td>%d ms</td><td class="%s">%.2f</td><td>%.2f</td><td>%d</td></tr>`,
			p.OffsetMS, cls(p.MeanBP), p.MeanBP, p.CI95, p.N))
	}
	b.WriteString(`</table><h2>Filled vs unfilled</h2><table><tr><th>Nhóm</th><th>n</th><th>Mean (bp)</th></tr>`)
	for _, g := range s.FilledVsUnfilled {
		b.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%d</td><td>%.2f</td></tr>`, g.Name, g.N, g.MeanBP))
	}
	b.WriteString(`</table><h2>Theo phía / size</h2><table><tr><th>Nhóm</th><th>n</th><th>Mean (bp)</th><th>CI95</th></tr>`)
	for _, g := range append(append([]Group{}, s.BySide...), s.BySize...) {
		b.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%d</td><td>%.2f</td><td>%.2f</td></tr>`, g.Name, g.N, g.MeanBP, g.CI95))
	}
	b.WriteString(`</table><h2>Hạn chế</h2><ul><li>Phase B chạy BUY-only; chưa đo SELL-side.</li><li>Chưa lọc ±3 phút quanh funding.</li><li>Mốc +200 ms bị nhiễu do latency VN.</li></ul></main></body></html>`)
	return b.String()
}

func cls(v float64) string {
	if v >= 0 {
		return "ok"
	}
	return "bad"
}

func SortedRuns(dirs []string) []string {
	out := append([]string(nil), dirs...)
	sort.Strings(out)
	return out
}
