package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	sigpkg "github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
)

// fitparams fits the basis z-score parameters (median, sigma) for a list of
// symbols and writes them to a params file. Run it where REST is allowed
// (local machine); the trading/probe hosts then only need websockets.
func main() {
	symbolsFlag := flag.String("symbols", "ENAUSDT,HYPEUSDT,SEIUSDT,ORDIUSDT,PUMPUSDT,ADAUSDT,SUIUSDT,APTUSDT,ARBUSDT,OPUSDT", "danh sách coin, phân tách bằng dấu phẩy")
	days := flag.Int("days", 30, "số ngày nến 1m dùng để fit")
	out := flag.String("out", "data/signal_params.json", "file params đầu ra")
	pause := flag.Duration("sleep", 400*time.Millisecond, "nghỉ giữa các request để tránh rate limit")
	flag.Parse()

	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	mc := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	bc := binance.NewClient(cfg.BinanceBaseURL)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var symbols []string
	for _, s := range strings.Split(*symbolsFlag, ",") {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" {
			symbols = append(symbols, s)
		}
	}
	if len(symbols) == 0 {
		fail("không có symbol nào")
	}

	pf := &sigpkg.ParamsFile{
		Version:     sigpkg.ParamsVersion,
		GeneratedMS: time.Now().UnixMilli(),
		Source:      fmt.Sprintf("mexc+binance 1m, %d ngày", *days),
		Symbols:     map[string]sigpkg.Params{},
	}
	fmt.Printf("Fit %d coin, %d ngày nến 1m\n", len(symbols), *days)
	var failed []string
	for i, sym := range symbols {
		if i > 0 {
			time.Sleep(*pause)
		}
		p, err := sigpkg.Fit(ctx, mc, bc, sym, *days)
		if err != nil {
			fmt.Printf("  %-10s LỖI: %v\n", sym, err)
			failed = append(failed, sym)
			continue
		}
		pf.Symbols[sym] = p
		fmt.Printf("  %-10s median=%+.4f%% sigma=%.4f%% z3=%.3f%% bars=%d\n",
			sym, p.Median*100, p.Sigma*100, (p.Median+3*p.Sigma)*100, p.Bars)
	}
	if len(pf.Symbols) == 0 {
		fail("không fit được coin nào")
	}
	if err := pf.Save(*out); err != nil {
		fail("ghi params: " + err.Error())
	}
	fmt.Printf("Đã ghi %s (%d/%d coin)", *out, len(pf.Symbols), len(symbols))
	if len(failed) > 0 {
		fmt.Printf("; lỗi: %s", strings.Join(failed, ","))
	}
	fmt.Println()
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}
