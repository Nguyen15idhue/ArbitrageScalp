package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	sigpkg "github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
)

// fitparams fits the basis distribution for a symbol list, replays the entry
// gate over recent history, and keeps the symbols that actually produce
// opportunities.
//
// Why not rank by volume or by sigma alone: the gate is
//
//	2 <= z <= 6  AND  disloc >= 30 bp
//
// and disloc = z * sigma, so sigma is only a proxy. What matters is how many
// minutes in the recent past satisfied the whole gate. That is what decides
// how long the probe has to run before it sees fills.
//
// Run it on a machine MEXC does not block (the VPS IP is blocked for REST);
// the probe host only reads the resulting file.
func main() {
	symbolsFlag := flag.String("symbols", "", "danh sách coin, phân tách bằng dấu phẩy")
	symbolsFile := flag.String("symbols-file", "", "file JSON từ cmd/universe (dùng trường symbols)")
	minutes := flag.Int("minutes", 4320, "số phút nến 1m tải về (3 ngày)")
	evalMinutes := flag.Int("eval-minutes", 2880, "số phút gần nhất dùng để đếm cơ hội (2 ngày)")
	minOpps := flag.Float64("min-opps-per-day", 0, "số phút thoả gate mỗi ngày tối thiểu (0 = không lọc)")
	minSigmaBP := flag.Float64("min-sigma-bp", 0, "sigma tối thiểu (bp), 0 = không lọc")
	limit := flag.Int("limit", 0, "số coin tối đa giữ lại, 0 = tất cả")
	seedMinutes := flag.Int("seed-minutes", 720, "số mẫu basis_bp lưu vào params (window live vẫn 1440 phút)")
	out := flag.String("out", "data/signal_params.json", "file params đầu ra")
	pause := flag.Duration("sleep", 250*time.Millisecond, "nghỉ giữa các coin để tránh rate limit")
	minZ := flag.Float64("min-z", 2.0, "z tối thiểu của gate (phải khớp runner)")
	maxZ := flag.Float64("max-z", 6.0, "z tối đa của gate (phải khớp runner)")
	minDisloc := flag.Float64("min-disloc-bp", 30.0, "disloc tối thiểu của gate (phải khớp runner)")
	flag.Parse()

	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	mc := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	bc := binance.NewClient(cfg.BinanceBaseURL)
	sigpkg.RequestPause = *pause / 2

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	symbols, err := loadSymbols(*symbolsFlag, *symbolsFile)
	if err != nil {
		fail(err.Error())
	}
	if len(symbols) == 0 {
		fail("không có symbol nào")
	}

	gate := sigpkg.Gate{MinZ: *minZ, MaxZ: *maxZ, MinDislocBP: *minDisloc}
	fmt.Printf("Fit %d coin | %d phút dữ liệu | đánh giá %d phút | gate %.1f≤z≤%.1f, disloc≥%.0fbp\n",
		len(symbols), *minutes, *evalMinutes, gate.MinZ, gate.MaxZ, gate.MinDislocBP)

	results := make([]sigpkg.Params, 0, len(symbols))
	rejected := map[string]string{}
	started := time.Now()
	for i, sym := range symbols {
		if i > 0 {
			time.Sleep(*pause)
		}
		series, err := sigpkg.FitSeries(ctx, mc, bc, sym, *minutes)
		if err != nil {
			fmt.Printf("  %-12s LỖI: %v\n", sym, err)
			rejected[sym] = err.Error()
			continue
		}
		p := sigpkg.Summarize(sym, series, sigpkg.DefaultWindowMinutes, gate, *evalMinutes)
		if *seedMinutes > 0 && len(p.BasisBP) > *seedMinutes {
			p.BasisBP = p.BasisBP[len(p.BasisBP)-*seedMinutes:]
			p.Bars = len(p.BasisBP)
		}
		results = append(results, p)
		if i%10 == 0 || i == len(symbols)-1 {
			fmt.Printf("  … %d/%d coin (%s)\n", i+1, len(symbols), time.Since(started).Round(time.Second))
		}
	}

	var passing []sigpkg.Params
	for _, p := range results {
		sigmaBP := p.Sigma * 10000
		switch {
		case sigmaBP < *minSigmaBP:
			rejected[p.Symbol] = fmt.Sprintf("sigma %.1fbp < %.0fbp", sigmaBP, *minSigmaBP)
		case p.OppsPerDay < *minOpps:
			rejected[p.Symbol] = fmt.Sprintf("%.1f phút/ngày < %.1f (max disloc %.1fbp, max z %.1f)",
				p.OppsPerDay, *minOpps, p.MaxDislocBP, p.MaxZ)
		default:
			passing = append(passing, p)
		}
	}
	sort.Slice(passing, func(i, j int) bool {
		if passing[i].OppsPerDay == passing[j].OppsPerDay {
			return passing[i].Symbol < passing[j].Symbol
		}
		return passing[i].OppsPerDay > passing[j].OppsPerDay
	})
	if *limit > 0 && len(passing) > *limit {
		for _, p := range passing[*limit:] {
			rejected[p.Symbol] = fmt.Sprintf("ngoài top %d theo số cơ hội/ngày", *limit)
		}
		passing = passing[:*limit]
	}
	if len(passing) == 0 {
		fail(fmt.Sprintf("không coin nào đạt %.1f phút/ngày; hạ -min-opps-per-day hoặc giảm -min-disloc-bp", *minOpps))
	}

	pf := &sigpkg.ParamsFile{
		Version:     sigpkg.ParamsVersion,
		GeneratedMS: time.Now().UnixMilli(),
		Source: fmt.Sprintf("mexc+binance 1m, %d phút, cửa sổ rolling %d, gate replay %d phút",
			*minutes, sigpkg.DefaultWindowMinutes, *evalMinutes),
		MinSigmaBP: *minSigmaBP,
		WindowMin:  sigpkg.DefaultWindowMinutes,
		Symbols:    map[string]sigpkg.Params{},
		Rejected:   rejected,
	}
	for _, p := range passing {
		pf.Symbols[p.Symbol] = p
	}
	if err := pf.Save(*out); err != nil {
		fail("ghi params: " + err.Error())
	}

	fmt.Printf("\n%-12s %8s %8s %10s %10s %13s %9s\n",
		"SYMBOL", "SIGMAbp", "MEDbp", "DISLOC@z2", "DISLOC@z3", "PHÚT/NGÀY", "MAXdisloc")
	for _, p := range passing {
		fmt.Printf("%-12s %8.1f %8.1f %10.1f %10.1f %13.1f %9.1f\n",
			p.Symbol, p.Sigma*10000, p.Median*10000, 2*p.Sigma*10000, 3*p.Sigma*10000,
			p.OppsPerDay, p.MaxDislocBP)
	}
	total := 0.0
	for _, p := range passing {
		total += p.OppsPerDay
	}
	fmt.Printf("\nChọn %d/%d coin | tổng %.0f phút-coin thoả gate/ngày (%.1f giờ-coin/ngày) → %s\n",
		len(passing), len(symbols), total, total/60, *out)
	if len(rejected) > 0 {
		fmt.Printf("Bị loại: %d coin (xem trường rejected trong file)\n", len(rejected))
	}
}

func loadSymbols(list, file string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range strings.Split(list, ",") {
		add(s)
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("đọc %s: %w", file, err)
		}
		var u struct {
			Symbols []string `json:"symbols"`
		}
		if err := json.Unmarshal(b, &u); err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		for _, s := range u.Symbols {
			add(s)
		}
	}
	return out, nil
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}
