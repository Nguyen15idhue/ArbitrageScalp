package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	osSignal "os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
	"github.com/shopspring/decimal"
)

type symStat struct {
	Symbol     string  `json:"symbol"`
	Z          float64 `json:"z"`
	ZMS        int64   `json:"z_ms"`
	SpotMid    float64 `json:"spot_mid"`
	PerpMid    float64 `json:"perp_mid"`
	SpotAgeMS  int64   `json:"spot_age_ms"`
	PerpAgeMS  int64   `json:"perp_age_ms"`
	BasisBP    float64 `json:"basis_bp"`
	DislocBP   float64 `json:"disloc_bp"`
	Attempts   int     `json:"attempts"`
	InZone     int     `json:"in_zone"`
	Fills      int     `json:"fills"`
	Markout10  float64 `json:"markout10"`
	Markout60  float64 `json:"markout60"`
	TTFms      int64   `json:"ttf_ms"`
	LastError  string  `json:"last_error"`
	Active     bool    `json:"active"`
	LastFillMS int64   `json:"last_fill_ms"`
}

type fillRow struct {
	Time      int64   `json:"time"`
	Symbol    string  `json:"symbol"`
	Z         float64 `json:"z"`
	PFill     string  `json:"p_fill"`
	DislocBP  float64 `json:"disloc_bp"`
	Qty       string  `json:"qty"`
	TTFms     int64   `json:"ttf_ms"`
	Markout10 float64 `json:"markout10"`
	Markout60 float64 `json:"markout60"`
	Fee       string  `json:"fee"`
	Maker     bool    `json:"maker"`
}

type stats struct {
	mu    sync.RWMutex
	start time.Time
	syms  map[string]*symStat
	fills []fillRow
	hub   *live.Hub
	gate  gateCfg
}

// gateCfg is the entry condition. It is passed around instead of a long
// argument list so the dashboard and the workers cannot drift apart.
type gateCfg struct {
	MinZ        float64
	MaxZ        float64
	MinDislocBP float64
	Cooldown    time.Duration
	PerSymbol   int
	MaxActive   int
	Size        decimal.Decimal
	KillFile    string
	QuietMS     int64
}

func newStats(symbols []string, hub *live.Hub, gate gateCfg) *stats {
	s := &stats{start: time.Now(), syms: map[string]*symStat{}, hub: hub, gate: gate}
	for _, x := range symbols {
		s.syms[x] = &symStat{Symbol: x}
	}
	return s
}

func (s *stats) quote(sym string, z float64, spot, perp live.Quote, dislocBP float64) {
	s.mu.Lock()
	if v, ok := s.syms[sym]; ok {
		v.Z = z
		v.ZMS = time.Now().UnixMilli()
		v.SpotMid, _ = spot.Mid().Float64()
		v.PerpMid, _ = perp.Mid().Float64()
		v.BasisBP = signal.BasisBP(spot, perp)
		v.DislocBP = dislocBP
		v.LastError = ""
	}
	s.mu.Unlock()
}

func (s *stats) attempt(sym string) {
	s.mu.Lock()
	if v := s.syms[sym]; v != nil {
		v.Attempts++
	}
	s.mu.Unlock()
}

func (s *stats) inZone(sym string) {
	s.mu.Lock()
	if v := s.syms[sym]; v != nil {
		v.InZone++
	}
	s.mu.Unlock()
}

func (s *stats) active(sym string, on bool) {
	s.mu.Lock()
	if v := s.syms[sym]; v != nil {
		v.Active = on
	}
	s.mu.Unlock()
}

func (s *stats) error(sym, msg string) {
	s.mu.Lock()
	if v := s.syms[sym]; v != nil {
		v.LastError = msg
	}
	s.mu.Unlock()
}

func (s *stats) fill(sym string, r fillRow) {
	s.mu.Lock()
	if v := s.syms[sym]; v != nil {
		v.Fills++
		v.Markout10 = r.Markout10
		v.Markout60 = r.Markout60
		v.TTFms = r.TTFms
		v.LastFillMS = r.Time
		v.Active = false
	}
	s.fills = append(s.fills, r)
	if len(s.fills) > 200 {
		s.fills = append([]fillRow(nil), s.fills[len(s.fills)-200:]...)
	}
	s.mu.Unlock()
}

func (s *stats) snapshot() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	syms := make([]symStat, 0, len(s.syms))
	nowMS := time.Now().UnixMilli()
	var attempts, fills, active, inZone int
	var sum10, sum60 float64
	for _, v := range s.syms {
		if q, ok := s.hub.Spot(v.Symbol); ok {
			v.SpotAgeMS = q.AgeMS(nowMS)
		} else {
			v.SpotAgeMS = -1
		}
		if q, ok := s.hub.Perp(v.Symbol); ok {
			v.PerpAgeMS = q.AgeMS(nowMS)
		} else {
			v.PerpAgeMS = -1
		}
		syms = append(syms, *v)
		attempts += v.Attempts
		fills += v.Fills
		if v.Active {
			active++
		}
		if v.Z >= s.gate.MinZ && v.Z <= s.gate.MaxZ {
			inZone++
		}
	}
	for _, f := range s.fills {
		sum10 += f.Markout10
		sum60 += f.Markout60
	}
	sort.Slice(syms, func(i, j int) bool {
		if syms[i].Z == syms[j].Z {
			return syms[i].Symbol < syms[j].Symbol
		}
		return syms[i].Z > syms[j].Z
	})
	fl := append([]fillRow(nil), s.fills...)
	sort.Slice(fl, func(i, j int) bool { return fl[i].Time > fl[j].Time })
	fillRate := 0.0
	if attempts > 0 {
		fillRate = float64(fills) / float64(attempts) * 100
	}
	avg10, avg60 := 0.0, 0.0
	if len(s.fills) > 0 {
		avg10, avg60 = sum10/float64(len(s.fills)), sum60/float64(len(s.fills))
	}
	return map[string]any{
		"overview": map[string]any{
			"symbols": len(s.syms), "z_in_zone": inZone, "attempts": attempts, "fills": fills,
			"fill_rate": fillRate, "active": active, "avg_markout10": avg10, "avg_markout60": avg60,
			"uptime_s": int(time.Since(s.start).Seconds()),
			"gate": map[string]any{
				"min_z": s.gate.MinZ, "max_z": s.gate.MaxZ, "min_disloc_bp": s.gate.MinDislocBP,
				"cooldown_s": int(s.gate.Cooldown.Seconds()), "max_active": s.gate.MaxActive,
			},
		},
		"feed":    s.hub.Health(time.Now().UnixMilli()),
		"symbols": syms,
		"fills":   fl,
	}
}

func main() {
	symbolsFlag := flag.String("symbols", "", "danh sách coin; để trống thì lấy toàn bộ coin trong file params")
	sizeFlag := flag.String("size", "5", "notional mỗi lệnh")
	perSym := flag.Int("per-symbol", 5, "số fill tối đa mỗi coin")
	minutes := flag.Int("minutes", 480, "thời gian chạy")
	listen := flag.String("listen", ":8080", "web duy nhất")
	maxActive := flag.Int("max-active", 6, "số vị thế đồng thời tối đa")
	paramsPath := flag.String("params", "data/signal_params.json", "file median/sigma (sinh bởi cmd/fitparams)")
	minZ := flag.Float64("min-z", 2.0, "z tối thiểu để vào lệnh")
	maxZ := flag.Float64("max-z", 6.0, "z tối đa (chặn basis blowout)")
	minDisloc := flag.Float64("min-disloc-bp", 30.0, "dislocation tối thiểu (bp) để bù phí (~18bp) và có đệm")
	cooldown := flag.Duration("cooldown", 5*time.Minute, "thời gian chờ tối thiểu giữa 2 fill cùng coin")
	maxSpotAge := flag.Int64("max-spot-age-ms", 2000, "tuổi tối đa của quote spot MEXC trước khi bỏ qua")
	maxPerpAge := flag.Int64("max-perp-age-ms", 5000, "tuổi tối đa của quote perp Binance trước khi bỏ qua")
	quietMS := flag.Int64("quiet-report-ms", 10000, "chỉ báo lỗi stale khi vượt ngưỡng này (im lặng với coin yên ắng)")
	flag.Parse()

	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	cfg.Mode = "perp-scan"
	if fileExists(cfg.KillFile) {
		fmt.Printf("STOP tồn tại (%s) — không chạy. Xoá file để chạy lại.\n", cfg.KillFile)
		return
	}
	sz, _ := decimal.NewFromString(*sizeFlag)
	if sz.LessThan(decimal.NewFromInt(5)) {
		fail("size >= 5")
	}
	if *maxZ <= *minZ {
		fail("max-z phải lớn hơn min-z")
	}

	pf, err := signal.LoadParams(*paramsPath)
	if err != nil {
		fail("params: " + err.Error() + " — chạy `go run ./cmd/fitparams` trên máy được phép gọi REST rồi upload file")
	}
	ageH := pf.AgeMS(time.Now().UnixMilli()) / 3600000
	if ageH > 48 {
		fmt.Printf("CẢNH BÁO: params đã %d giờ tuổi, nên fit lại.\n", ageH)
	}

	symbols := parseSymbols(*symbolsFlag)
	if len(symbols) == 0 {
		symbols = sortedSymbols(pf.Symbols)
	}
	if len(symbols) == 0 {
		fail("không có coin nào để chạy")
	}
	var selected []string
	for _, s := range symbols {
		if _, ok := pf.Symbols[s]; !ok {
			fmt.Printf("BỎ QUA %s: không có trong params\n", s)
			continue
		}
		selected = append(selected, s)
	}
	symbols = selected
	if len(symbols) == 0 {
		fail("không coin nào khớp params")
	}

	btc := binance.NewTradeClient(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceSecret, cfg.BinanceRecvWindow)
	off, err := btc.SyncClock(context.Background())
	if err != nil {
		fail("binance clock: " + err.Error())
	}

	ctx, stop := osSignal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *minutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*minutes)*time.Minute)
		defer cancel()
	}

	hub := live.NewHub()

	// One MEXC spot connection and one Binance perp connection serve all coins.
	// No REST price polling: that is what got the VPS IP blocked by MEXC's edge.
	go func() {
		_ = mexcRunMulti(ctx, cfg, symbols, hub)
	}()
	go func() {
		_ = binanceRunPerpMulti(ctx, cfg, symbols, hub)
	}()

	ei, err := btc.ExchangeInfo(ctx, "")
	if err != nil {
		fail("exchangeInfo: " + err.Error())
	}
	info := map[string]*binance.SymbolInfo{}
	for i := range ei.Symbols {
		info[ei.Symbols[i].Symbol] = &ei.Symbols[i]
	}
	run, err := journal.NewRun(cfg.DataDir, cfg)
	if err != nil {
		fail("journal: " + err.Error())
	}
	defer run.Close()

	gate := gateCfg{
		MinZ: *minZ, MaxZ: *maxZ, MinDislocBP: *minDisloc,
		Cooldown: *cooldown, PerSymbol: *perSym, MaxActive: *maxActive,
		Size: sz, KillFile: cfg.KillFile, QuietMS: *quietMS,
	}
	st := newStats(symbols, hub, gate)
	sem := make(chan struct{}, *maxActive)

	go serveDashboard(ctx, *listen, st)

	fmt.Printf("Perp scan | coins=%d | size=%s | maxActive=%d | perSymbol=%d | clock=%+dms | params=%dh\n",
		len(symbols), sz, *maxActive, *perSym, off, ageH)
	fmt.Printf("Gate | %.1f <= z <= %.1f | disloc >= %.0fbp | cooldown %s\n", *minZ, *maxZ, *minDisloc, *cooldown)

	waitFeed(ctx, symbols, hub, 90*time.Second)

	for _, sym := range symbols {
		p := pf.Symbols[sym]
		go worker(ctx, btc, run, st, sem, info[sym], signal.NewLive(p, hub, *maxSpotAge, *maxPerpAge), sym, gate)
	}
	<-ctx.Done()
	fmt.Println("Kết thúc.")
}

func parseSymbols(list string) []string {
	var out []string
	for _, s := range strings.Split(list, ",") {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func sortedSymbols(m map[string]signal.Params) []string {
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func serveDashboard(ctx context.Context, listen string, st *stats) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	mux.HandleFunc("/api/summary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st.snapshot())
	})
	srv := &http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	fmt.Println("Dashboard:", "http://localhost"+listen)
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Println("DỪNG web:", err)
	}
}

// waitFeed waits until almost every symbol has both quotes, so no order is
// placed on a half-initialised book. A few dead symbols must not hold the whole
// probe hostage, so a small shortfall is tolerated.
func waitFeed(ctx context.Context, symbols []string, hub *live.Hub, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	tolerance := len(symbols) / 20 // 5%
	if tolerance < 1 {
		tolerance = 1
	}
	missing := len(symbols)
	for time.Now().Before(deadline) {
		missing = 0
		for _, s := range symbols {
			if _, ok := hub.Spot(s); !ok {
				missing++
				continue
			}
			if _, ok := hub.Perp(s); !ok {
				missing++
			}
		}
		if missing <= tolerance {
			fmt.Printf("Feed WS sẵn sàng: %d/%d coin có đủ 2 chân.\n", len(symbols)-missing, len(symbols))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	var dead []string
	for _, s := range symbols {
		if _, ok := hub.Spot(s); !ok {
			dead = append(dead, s)
			continue
		}
		if _, ok := hub.Perp(s); !ok {
			dead = append(dead, s)
		}
	}
	if len(dead) > 8 {
		dead = append(dead[:8], "…")
	}
	fmt.Printf("CẢNH BÁO: %d/%d coin thiếu quote sau %s (%v); vẫn chạy, coin đó tự bị bỏ qua.\n",
		missing, len(symbols), timeout, dead)
}

func worker(ctx context.Context, btc *binance.TradeClient, run *journal.Run, st *stats, sem chan struct{},
	si *binance.SymbolInfo, sig *signal.Live, sym string, g gateCfg) {

	if si == nil {
		st.error(sym, "không có exchangeInfo")
		return
	}
	step, tick, minNotional := decimal.NewFromInt(1), decimal.Zero, decimal.NewFromInt(5)
	for _, f := range si.Filters {
		switch f.FilterType {
		case "LOT_SIZE":
			step, _ = decimal.NewFromString(f.StepSize)
		case "PRICE_FILTER":
			tick, _ = decimal.NewFromString(f.TickSize)
		case "MIN_NOTIONAL":
			minNotional, _ = decimal.NewFromString(f.Notional)
		}
	}
	if tick.IsZero() {
		tick = decimal.New(1, -int32(priceDec(si)))
	}
	_ = btc.SetLeverage(ctx, sym, 1)

	fills := 0
	var lastAttemptMS int64
	for ctx.Err() == nil && fills < g.PerSymbol {
		if fileExists(g.KillFile) {
			st.error(sym, "file STOP tồn tại — dừng")
			return
		}
		now := time.Now()
		z, disloc, spot, perp, err := sig.Evaluate(now.UnixMilli())
		if err != nil {
			// A thin perp book can legitimately go quiet for a few seconds; that
			// is not an error worth showing. Only a long silence is.
			var stale *signal.StaleError
			if errors.As(err, &stale) && stale.AgeMS < g.QuietMS {
				sleep(ctx, time.Second)
				continue
			}
			st.error(sym, err.Error())
			sleep(ctx, time.Second)
			continue
		}
		st.quote(sym, z, spot, perp, disloc)
		if z < g.MinZ || z > g.MaxZ {
			sleep(ctx, time.Second)
			continue
		}
		st.inZone(sym)
		if disloc < g.MinDislocBP || now.UnixMilli()-lastAttemptMS < g.Cooldown.Milliseconds() {
			sleep(ctx, time.Second)
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		lastAttemptMS = time.Now().UnixMilli()
		if !tryProbe(ctx, btc, run, st, si, sig, sym, g.Size, step, tick, minNotional, z, disloc) {
			<-sem
			sleep(ctx, 2*time.Second)
			continue
		}
		fills++
		<-sem
		sleep(ctx, time.Second)
	}
}

func tryProbe(ctx context.Context, btc *binance.TradeClient, run *journal.Run, st *stats,
	si *binance.SymbolInfo, sig *signal.Live, sym string, size, step, tick, minNotional decimal.Decimal,
	z, disloc float64) bool {

	nowMS := time.Now().UnixMilli()
	spot, perp, err := sig.Snapshot(nowMS)
	if err != nil {
		st.error(sym, err.Error())
		return false
	}
	price := floorToTick(perp.Ask, tick)
	if price.IsZero() {
		st.error(sym, "ask không hợp lệ")
		return false
	}
	qty := ceilStep(size.Div(price), step)
	if qty.Mul(price).LessThan(minNotional) {
		qty = ceilStep(minNotional.Div(price), step)
	}

	st.attempt(sym)
	st.active(sym, true)
	defer st.active(sym, false)

	o, err := btc.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
		Quantity: format(qty, si.QuantityPrecision), Price: format(price, priceDec(si)),
		NewClientOrderID: fmt.Sprintf("%s-%d", sym, time.Now().UnixMilli()),
	})
	if err != nil {
		st.error(sym, err.Error())
		return false
	}
	tPlace := time.Now().UnixMilli()
	fill := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
	if fill == nil || fill.Executed().IsZero() {
		_, _ = btc.CancelOrder(ctx, sym, o.OrderID)
		return false
	}
	tFill := time.Now().UnixMilli()

	maker := true
	fee := decimal.Zero
	if trades, uerr := btc.UserTrades(ctx, sym, o.OrderID, 20); uerr == nil {
		for _, t := range trades {
			if !t.Maker {
				maker = false
			}
			fee = fee.Add(t.Commission)
		}
	}
	if !maker {
		_ = closeMarket(ctx, btc, sym, fill.Executed(), si.QuantityPrecision)
		st.error(sym, "ENTRY TAKER — dừng coin này")
		return false
	}

	mid10, mid60 := decimal.Zero, decimal.Zero
	var basis10, basis60 *float64
	sleep(ctx, 10*time.Second)
	if sp, pp, err := sig.Snapshot(time.Now().UnixMilli()); err == nil {
		mid10 = pp.Mid()
		v := signal.BasisBP(sp, pp)
		basis10 = &v
	}
	sleep(ctx, 50*time.Second)
	if sp, pp, err := sig.Snapshot(time.Now().UnixMilli()); err == nil {
		mid60 = pp.Mid()
		v := signal.BasisBP(sp, pp)
		basis60 = &v
	}
	tClose := time.Now().UnixMilli()
	closePrice := decimal.Zero
	if _, cp, cerr := sig.Snapshot(tClose); cerr == nil {
		closePrice = cp.Bid
	}
	closeErr := closeMarket(ctx, btc, sym, fill.Executed(), si.QuantityPrecision)
	if closeErr != nil {
		st.error(sym, "close: "+closeErr.Error())
	}

	pf, _ := decimal.NewFromString(fill.AvgPrice)
	if pf.IsZero() {
		pf = price
	}
	pfF, _ := pf.Float64()
	m10, _ := mid10.Float64()
	m60, _ := mid60.Float64()
	mo10, mo60 := 0.0, 0.0
	if pfF > 0 {
		if m10 > 0 {
			mo10 = (pfF - m10) / pfF * 10000
		}
		if m60 > 0 {
			mo60 = (pfF - m60) / pfF * 10000
		}
	}
	t0mid := perp.Mid()
	b0 := signal.BasisBP(spot, perp)
	rec := journal.ProbeRecord{
		ProbeID: fmt.Sprintf("%s-%06d", run.ID, st.fillsCount()), Coin: sym, Venue: "Binance",
		Side: "SELL", Mode: "perp-scan", TSignal: tPlace, Z: z,
		TPlace: tPlace, PLimit: price, Size: size,
		TFill: tFill, PFill: pf, QtyFill: fill.Executed(), MidT0: &t0mid,
		PerpBidT0: perp.Bid, PerpAskT0: perp.Ask, PerpMidT0: t0mid, BasisT0BP: b0, DislocT0BP: disloc,
		MidT10s: &mid10, MidT60s: &mid60,
		PerpMidT10s: &mid10, BasisT10sBP: basis10,
		PerpMidT60s: &mid60, BasisT60sBP: basis60,
		TClose: tClose, PClose: closePrice, FeePaid: fee,
		BookAtPlace: journal.BookSnapshot{Bid: spot.Bid, Ask: perp.Ask, Mid: t0mid},
	}
	_ = run.AppendProbe(rec)
	st.fill(sym, fillRow{Time: tFill, Symbol: sym, Z: z, DislocBP: disloc, PFill: pf.String(),
		Qty: fill.ExecutedQty, TTFms: tFill - tPlace, Markout10: mo10, Markout60: mo60,
		Fee: fee.String(), Maker: maker})
	return true
}

// basisBP returns the spot/perp basis in basis points.
func basisBP(spot, perp live.Quote) float64 {
	sm := spot.Mid()
	if sm.IsZero() {
		return 0
	}
	return perp.Mid().Div(sm).Sub(decimal.NewFromInt(1)).Mul(decimal.NewFromInt(10000)).InexactFloat64()
}

func (s *stats) fillsCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.fills)
}

func waitFill(ctx context.Context, c *binance.TradeClient, sym string, id int64, d time.Duration) *binance.TradeOrder {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		sleep(ctx, 100*time.Millisecond)
		o, err := c.GetOrder(ctx, sym, id)
		if err == nil && (o.Executed().GreaterThan(decimal.Zero) || strings.EqualFold(o.Status, "FILLED")) {
			return o
		}
	}
	return nil
}

func closeMarket(ctx context.Context, c *binance.TradeClient, sym string, qty decimal.Decimal, qtyPrec int) error {
	o, err := c.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "BUY", Type: "MARKET", Quantity: format(qty, qtyPrec), ReduceOnly: true,
		NewClientOrderID: fmt.Sprintf("close-%s-%d", sym, time.Now().UnixMilli()),
	})
	if err != nil {
		return err
	}
	_ = waitFill(ctx, c, sym, o.OrderID, 3*time.Second)
	return nil
}

func ceilStep(v, step decimal.Decimal) decimal.Decimal {
	if step.IsZero() {
		return v
	}
	return v.Div(step).Ceil().Mul(step)
}

func floorToTick(v, tick decimal.Decimal) decimal.Decimal {
	if tick.IsZero() {
		return v
	}
	return v.Div(tick).Floor().Mul(tick)
}

func priceDec(si *binance.SymbolInfo) int {
	for _, f := range si.Filters {
		if f.FilterType == "PRICE_FILTER" {
			d, _ := decimal.NewFromString(f.TickSize)
			s := d.String()
			if i := strings.IndexByte(s, '.'); i >= 0 {
				return len(s) - i - 1
			}
		}
	}
	return si.PricePrecision
}

func format(d decimal.Decimal, p int) string { return d.StringFixed(int32(p)) }

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}
