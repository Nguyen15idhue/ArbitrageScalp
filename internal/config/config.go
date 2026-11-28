package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// Config is the runtime configuration for probe/analyze commands.
type Config struct {
	Env string

	MEXCAPIKey        string
	MEXCSecret        string
	MEXCBaseURL       string
	MEXCWSURL         string
	MEXCRecvWindow    int
	BinanceWSURL      string
	BinanceAPIKey     string
	BinanceSecret     string
	BinanceBaseURL    string
	BinanceRecvWindow int

	Symbol       string
	FundingHours int
	MinDepthUSDT decimal.Decimal

	Mode       string
	SizeUSDT   decimal.Decimal
	SizeLadder []decimal.Decimal
	IntervalMS int
	TimeoutMS  int
	MaxCount   int
	SideMode   string

	CloseWithMarket  bool
	MidOffsetsMS     []int64
	SignalZEntry     float64
	StaleMS          int
	CloseSlippageBP  int
	PriceOffsetTicks int
	PriceFraction    float64
	PriceRandom      bool
	RecordSignal     bool

	DryRun          bool
	MaxNotionalUSDT decimal.Decimal
	MaxOpenOrders   int
	KillFile        string

	DataDir string
	LogDir  string
	WebAddr string
}

func defaults() *Config {
	return &Config{
		Env:               "dev",
		MEXCBaseURL:       "https://api.mexc.com",
		MEXCWSURL:         "wss://wbs-api.mexc.com/ws",
		MEXCRecvWindow:    5000,
		BinanceWSURL:      "wss://fstream.binance.com",
		BinanceBaseURL:    "https://fapi.binance.com",
		BinanceRecvWindow: 5000,
		FundingHours:      4,
		MinDepthUSDT:      decimal.NewFromInt(3000),
		Mode:              "random",
		SizeUSDT:          decimal.NewFromInt(40),
		SizeLadder:        []decimal.Decimal{decimal.NewFromInt(30), decimal.NewFromInt(60), decimal.NewFromInt(90)},
		IntervalMS:        2000,
		TimeoutMS:         1500,
		MaxCount:          200,
		SideMode:          "alternate",
		CloseWithMarket:   true,
		MidOffsetsMS:      []int64{200, 1000, 2000, 5000, 10000, 30000, 60000},
		SignalZEntry:      3.0,
		StaleMS:           2000,
		CloseSlippageBP:   30,
		PriceOffsetTicks:  0,
		PriceFraction:     0,
		RecordSignal:      true,
		DryRun:            true,
		MaxNotionalUSDT:   decimal.NewFromInt(100),
		MaxOpenOrders:     1,
		KillFile:          "./STOP",
		DataDir:           "./data",
		LogDir:            "./logs",
		WebAddr:           ":8080",
	}
}

// Load reads .env (simple KEY=VALUE) and applies process env overrides.
func Load(path string) (*Config, error) {
	c := defaults()

	fileEnv := map[string]string{}
	if b, err := os.ReadFile(path); err == nil {
		for _, raw := range strings.Split(string(b), "\n") {
			line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			fileEnv[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}

	get := func(key string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fileEnv[key]
	}
	getInt := func(key string, def int) (int, error) {
		v := get(key)
		if v == "" {
			return def, nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", key, err)
		}
		return n, nil
	}
	getBool := func(key string, def bool) (bool, error) {
		v := get(key)
		if v == "" {
			return def, nil
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("%s: %w", key, err)
		}
		return b, nil
	}
	getDec := func(key string, def decimal.Decimal) (decimal.Decimal, error) {
		v := get(key)
		if v == "" {
			return def, nil
		}
		d, err := decimal.NewFromString(v)
		if err != nil {
			return decimal.Zero, fmt.Errorf("%s: %w", key, err)
		}
		return d, nil
	}

	var err error
	if v := get("APP_ENV"); v != "" {
		c.Env = v
	}
	c.MEXCAPIKey = get("MEXC_API_KEY")
	c.MEXCSecret = get("MEXC_API_SECRET")
	c.BinanceAPIKey = get("BINANCE_API_KEY")
	c.BinanceSecret = get("BINANCE_API_SECRET")
	if v := get("BINANCE_FAPI_BASE_URL"); v != "" {
		c.BinanceBaseURL = strings.TrimRight(v, "/")
	}
	if v := get("MEXC_BASE_URL"); v != "" {
		c.MEXCBaseURL = strings.TrimRight(v, "/")
	}
	if v := get("MEXC_WS_URL"); v != "" {
		c.MEXCWSURL = v
	}
	if v := get("BINANCE_WS_URL"); v != "" {
		c.BinanceWSURL = strings.TrimRight(v, "/")
	}
	if c.MEXCRecvWindow, err = getInt("MEXC_RECV_WINDOW", c.MEXCRecvWindow); err != nil {
		return nil, err
	}
	if c.BinanceRecvWindow, err = getInt("BINANCE_RECV_WINDOW", c.BinanceRecvWindow); err != nil {
		return nil, err
	}
	c.Symbol = strings.ToUpper(get("PROBE_SYMBOL"))
	if c.FundingHours, err = getInt("PROBE_FUNDING_HOURS", c.FundingHours); err != nil {
		return nil, err
	}
	if c.MinDepthUSDT, err = getDec("PROBE_MIN_DEPTH_USDT", c.MinDepthUSDT); err != nil {
		return nil, err
	}
	if v := get("PROBE_MODE"); v != "" {
		c.Mode = strings.ToLower(v)
	}
	if c.SizeUSDT, err = getDec("PROBE_SIZE_USDT", c.SizeUSDT); err != nil {
		return nil, err
	}
	if v := get("PROBE_SIZE_LADDER"); v != "" {
		c.SizeLadder = nil
		for _, p := range strings.Split(v, ",") {
			d, e := decimal.NewFromString(strings.TrimSpace(p))
			if e != nil {
				return nil, fmt.Errorf("PROBE_SIZE_LADDER: %w", e)
			}
			c.SizeLadder = append(c.SizeLadder, d)
		}
	}
	if c.IntervalMS, err = getInt("PROBE_INTERVAL_MS", c.IntervalMS); err != nil {
		return nil, err
	}
	if c.TimeoutMS, err = getInt("PROBE_TIMEOUT_MS", c.TimeoutMS); err != nil {
		return nil, err
	}
	if c.MaxCount, err = getInt("PROBE_MAX_COUNT", c.MaxCount); err != nil {
		return nil, err
	}
	if v := get("PROBE_SIDE_MODE"); v != "" {
		c.SideMode = strings.ToLower(v)
	}
	if c.CloseWithMarket, err = getBool("PROBE_CLOSE_WITH_MARKET", c.CloseWithMarket); err != nil {
		return nil, err
	}
	if v := get("PROBE_MID_OFFSETS_MS"); v != "" {
		c.MidOffsetsMS = nil
		for _, p := range strings.Split(v, ",") {
			n, e := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
			if e != nil {
				return nil, fmt.Errorf("PROBE_MID_OFFSETS_MS: %w", e)
			}
			c.MidOffsetsMS = append(c.MidOffsetsMS, n)
		}
	}
	if v := get("PROBE_SIGNAL_Z_ENTRY"); v != "" {
		z, e := strconv.ParseFloat(v, 64)
		if e != nil {
			return nil, fmt.Errorf("PROBE_SIGNAL_Z_ENTRY: %w", e)
		}
		c.SignalZEntry = z
	}
	if c.StaleMS, err = getInt("PROBE_STALE_MID_MS", c.StaleMS); err != nil {
		return nil, err
	}
	if c.CloseSlippageBP, err = getInt("PROBE_CLOSE_SLIPPAGE_BP", c.CloseSlippageBP); err != nil {
		return nil, err
	}
	if c.PriceOffsetTicks, err = getInt("PROBE_PRICE_OFFSET_TICKS", c.PriceOffsetTicks); err != nil {
		return nil, err
	}
	if v := get("PROBE_PRICE_FRACTION"); v != "" {
		f, e := strconv.ParseFloat(v, 64)
		if e != nil {
			return nil, fmt.Errorf("PROBE_PRICE_FRACTION: %w", e)
		}
		c.PriceFraction = f
	}
	if c.PriceRandom, err = getBool("PROBE_PRICE_RANDOM", c.PriceRandom); err != nil {
		return nil, err
	}
	if c.RecordSignal, err = getBool("PROBE_RECORD_SIGNAL", c.RecordSignal); err != nil {
		return nil, err
	}
	if c.DryRun, err = getBool("SAFETY_DRY_RUN", c.DryRun); err != nil {
		return nil, err
	}
	if c.MaxNotionalUSDT, err = getDec("SAFETY_MAX_NOTIONAL_USDT", c.MaxNotionalUSDT); err != nil {
		return nil, err
	}
	if c.MaxOpenOrders, err = getInt("SAFETY_MAX_OPEN_ORDERS", c.MaxOpenOrders); err != nil {
		return nil, err
	}
	if v := get("SAFETY_KILL_FILE"); v != "" {
		c.KillFile = v
	}
	if v := get("DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := get("LOG_DIR"); v != "" {
		c.LogDir = v
	}
	if v := get("WEB_ADDR"); v != "" {
		c.WebAddr = v
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) Validate() error {
	if c.MEXCAPIKey == "" || c.MEXCSecret == "" {
		return fmt.Errorf("thiếu MEXC_API_KEY / MEXC_API_SECRET")
	}
	if c.Symbol == "" {
		return fmt.Errorf("thiếu PROBE_SYMBOL")
	}
	if c.SizeUSDT.LessThanOrEqual(decimal.Zero) {
		return fmt.Errorf("PROBE_SIZE_USDT phải > 0")
	}
	if c.SizeUSDT.GreaterThan(c.MaxNotionalUSDT) {
		return fmt.Errorf("PROBE_SIZE_USDT %s > SAFETY_MAX_NOTIONAL_USDT %s", c.SizeUSDT, c.MaxNotionalUSDT)
	}
	if c.IntervalMS <= c.TimeoutMS {
		return fmt.Errorf("PROBE_INTERVAL_MS (%d) phải > PROBE_TIMEOUT_MS (%d) để tránh chồng lấn",
			c.IntervalMS, c.TimeoutMS)
	}
	if c.MaxOpenOrders != 1 {
		return fmt.Errorf("SAFETY_MAX_OPEN_ORDERS phải = 1 cho Phase B")
	}
	if c.Mode != "random" && c.Mode != "signal" && c.Mode != "size-ladder" {
		return fmt.Errorf("PROBE_MODE không hợp lệ: %s", c.Mode)
	}
	if c.SideMode != "alternate" && c.SideMode != "buy" && c.SideMode != "sell" {
		return fmt.Errorf("PROBE_SIDE_MODE không hợp lệ: %s", c.SideMode)
	}
	if c.PriceOffsetTicks < 0 || c.PriceOffsetTicks > 5 {
		return fmt.Errorf("PROBE_PRICE_OFFSET_TICKS phải trong 0..5")
	}
	if c.PriceFraction < 0 || c.PriceFraction > 0.95 {
		return fmt.Errorf("PROBE_PRICE_FRACTION phải trong 0..0.95")
	}
	return nil
}

// Hash returns a stable short hash of the measurement-relevant config.
func (c *Config) Hash() string {
	ladder := make([]string, len(c.SizeLadder))
	for i, d := range c.SizeLadder {
		ladder[i] = d.String()
	}
	offsets := make([]string, len(c.MidOffsetsMS))
	for i, n := range c.MidOffsetsMS {
		offsets[i] = strconv.FormatInt(n, 10)
	}
	raw := strings.Join([]string{
		c.Symbol, c.Mode, c.SizeUSDT.String(), strings.Join(ladder, ","),
		strconv.Itoa(c.IntervalMS), strconv.Itoa(c.TimeoutMS),
		c.SideMode, strconv.FormatBool(c.CloseWithMarket),
		strings.Join(offsets, ","), strconv.FormatFloat(c.SignalZEntry, 'f', 4, 64),
		strconv.Itoa(c.StaleMS), strconv.Itoa(c.FundingHours), c.MinDepthUSDT.String(),
		strconv.Itoa(c.PriceOffsetTicks),
		strconv.FormatFloat(c.PriceFraction, 'f', 4, 64),
		strconv.FormatBool(c.PriceRandom),
	}, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:12]
}

// Redacted returns a map safe to write into meta.json.
func (c *Config) Redacted() map[string]any {
	return map[string]any{
		"env":                c.Env,
		"symbol":             c.Symbol,
		"mode":               c.Mode,
		"size_usdt":          c.SizeUSDT.String(),
		"size_ladder":        fmt.Sprint(c.SizeLadder),
		"interval_ms":        c.IntervalMS,
		"timeout_ms":         c.TimeoutMS,
		"max_count":          c.MaxCount,
		"side_mode":          c.SideMode,
		"close_with_market":  c.CloseWithMarket,
		"mid_offsets_ms":     c.MidOffsetsMS,
		"price_offset_ticks": c.PriceOffsetTicks,
		"price_fraction":     c.PriceFraction,
		"price_random":       c.PriceRandom,
		"record_signal":      c.RecordSignal,
		"signal_z_entry":     c.SignalZEntry,
		"stale_ms":           c.StaleMS,
		"funding_hours":      c.FundingHours,
		"min_depth_usdt":     c.MinDepthUSDT.String(),
		"dry_run":            c.DryRun,
		"max_notional":       c.MaxNotionalUSDT.String(),
		"max_open_orders":    c.MaxOpenOrders,
		"config_hash":        c.Hash(),
	}
}
