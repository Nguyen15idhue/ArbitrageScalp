package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/marketdata"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/probe"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/web"
	"github.com/shopspring/decimal"
)

func main() {
	var (
		cfgPath     = flag.String("config", ".env", "đường dẫn file .env")
		count       = flag.Int("count", 0, "số probe (0 = dùng PROBE_MAX_COUNT)")
		mode        = flag.String("mode", "", "random | signal | size-ladder")
		symbol      = flag.String("symbol", "", "ghi đè PROBE_SYMBOL")
		side        = flag.String("side", "", "buy | sell | alternate")
		size        = flag.String("size", "", "notional mỗi probe (USDT)")
		interval    = flag.Int("interval", 0, "ms giữa 2 probe")
		timeout     = flag.Int("timeout", 0, "ms chờ khớp trước khi hủy")
		dry         = flag.String("dry-run", "", "true/false; bỏ trống = dùng .env")
		fraction    = flag.String("fraction", "", "vị trí trong spread 0..0.95 (ghi đè .env)")
		offsetTicks = flag.Int("offset", -1, "số tick offset (ghi đè .env)")
		webAddr     = flag.String("web", "", "địa chỉ web monitor, ví dụ :8080; 'off' để tắt")
		minutes     = flag.Int("minutes", 0, "giới hạn thời gian chạy (0 = không giới hạn)")
	)
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fail("config: " + err.Error())
	}
	if *count > 0 {
		cfg.MaxCount = *count
	}
	if *mode != "" {
		cfg.Mode = *mode
	}
	if *symbol != "" {
		cfg.Symbol = *symbol
	}
	if *side != "" {
		cfg.SideMode = *side
	}
	if *size != "" {
		d, e := decimal.NewFromString(*size)
		if e != nil {
			fail("size: " + e.Error())
		}
		cfg.SizeUSDT = d
	}
	if *interval > 0 {
		cfg.IntervalMS = *interval
	}
	if *timeout > 0 {
		cfg.TimeoutMS = *timeout
	}
	if *dry != "" {
		b, e := strconv.ParseBool(*dry)
		if e != nil {
			fail("dry-run: " + e.Error())
		}
		cfg.DryRun = b
	}
	if *fraction != "" {
		if strings.EqualFold(*fraction, "random") {
			cfg.PriceRandom = true
		} else {
			f, e := strconv.ParseFloat(*fraction, 64)
			if e != nil {
				fail("fraction: " + e.Error())
			}
			cfg.PriceFraction = f
			cfg.PriceRandom = false
		}
	}
	if *offsetTicks >= 0 {
		cfg.PriceOffsetTicks = *offsetTicks
	}
	if *webAddr == "off" {
		cfg.WebAddr = ""
	} else if *webAddr != "" {
		cfg.WebAddr = *webAddr
	}
	if err := cfg.Validate(); err != nil {
		fail("config: " + err.Error())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *minutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*minutes)*time.Minute)
		defer cancel()
	}

	mc := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	bc := binance.NewClient("https://fapi.binance.com")
	offset, err := mc.SyncClock(ctx)
	if err != nil {
		fail("sync clock: " + err.Error())
	}

	fmt.Printf("ArbitrageScalp — Phase B probe\n")
	fmt.Printf("  symbol   : %s\n", cfg.Symbol)
	fmt.Printf("  mode     : %s\n", cfg.Mode)
	fmt.Printf("  size     : %s USDT\n", cfg.SizeUSDT)
	fmt.Printf("  interval : %d ms / timeout %d ms\n", cfg.IntervalMS, cfg.TimeoutMS)
	fmt.Printf("  offset   : %d tick\n", cfg.PriceOffsetTicks)
	fmt.Printf("  count    : %d\n", cfg.MaxCount)
	fmt.Printf("  dry-run  : %v\n", cfg.DryRun)
	fmt.Printf("  clock    : %+d ms\n", offset)
	fmt.Printf("  web      : %s\n", cfg.WebAddr)

	run, err := journal.NewRun(cfg.DataDir, cfg)
	if err != nil {
		fail("journal: " + err.Error())
	}
	defer run.Close()

	book := marketdata.New(20000)
	engine := probe.New(cfg, mc, bc, book, run)

	if cfg.WebAddr != "" {
		started := false
		for i := 0; i < 10; i++ {
			addr := nextAddr(cfg.WebAddr, i)
			srv, err := web.Start(ctx, addr, engine.Stats())
			if err != nil {
				continue
			}
			defer srv.Close()
			fmt.Printf("  monitor  : http://localhost%s\n", addr)
			started = true
			break
		}
		if !started {
			fmt.Fprintln(os.Stderr, "CẢNH BÁO: không mở được web monitor (cổng bận?)")
		}
	}

	if err := engine.Run(ctx); err != nil {
		_ = run.AppendEvent("error", "engine_failed", err.Error(), nil)
		fmt.Fprintf(os.Stderr, "\nDỪNG: %v\n", err)
		printStats(engine)
		os.Exit(1)
	}
	printStats(engine)
	fmt.Println("\nHoàn tất probe. Log:", run.Dir)
}

func printStats(e *probe.Engine) {
	s := e.Stats().Snapshot()
	fmt.Printf("\nTổng kết: probes=%v done=%v fills=%v cancels=%v errors=%v fill_rate=%.1f%%\n",
		s["probes_started"], s["probes_done"], s["fills"], s["cancels"], s["errors"], s["fill_rate_pct"])
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "LỖI: "+msg)
	os.Exit(2)
}

func nextAddr(addr string, offset int) string {
	if offset == 0 {
		return addr
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return addr
	}
	return net.JoinHostPort(host, strconv.Itoa(port+offset))
}
