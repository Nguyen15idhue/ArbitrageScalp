package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	osSignal "os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/store"
	"github.com/shopspring/decimal"
)

type symStat struct {
	Symbol       string  `json:"symbol"`
	Z            float64 `json:"z"`
	ZMS          int64   `json:"z_ms"`
	SpotMid      float64 `json:"spot_mid"`
	PerpMid      float64 `json:"perp_mid"`
	SpotAgeMS    int64   `json:"spot_age_ms"`
	PerpAgeMS    int64   `json:"perp_age_ms"`
	SpotSprdBp   float64 `json:"spot_spread_bp"`
	PerpSprdBp   float64 `json:"perp_spread_bp"`
	BasisBP      float64 `json:"basis_bp"`
	DislocBP     float64 `json:"disloc_bp"`
	Attempts     int     `json:"attempts"`
	InZone       int     `json:"in_zone"`
	ZoneMS       int64   `json:"zone_ms"`
	Fills        int     `json:"fills"`
	Markout10    float64 `json:"markout10"`
	Markout60    float64 `json:"markout60"`
	Trades       int     `json:"trades"`
	Skip         string  `json:"skip"`
	TTFms        int64   `json:"ttf_ms"`
	LastError    string  `json:"last_error"`
	Active       bool    `json:"active"`
	LastFillMS   int64   `json:"last_fill_ms"`
	EntryPx      string  `json:"entry_px"`
	EntryMS      int64   `json:"entry_ms"`
	EntryDisloc  float64 `json:"entry_disloc_bp"`
	EntryOrderID int64   `json:"entry_order_id"`
}

type fillRow struct {
	Time          int64   `json:"time"`
	Symbol        string  `json:"symbol"`
	Z             float64 `json:"z"`
	PFill         string  `json:"p_fill"`
	DislocBP      float64 `json:"disloc_bp"`
	Qty           string  `json:"qty"`
	TTFms         int64   `json:"ttf_ms"`
	Markout10     float64 `json:"markout10"`
	Markout60     float64 `json:"markout60"`
	Fee           string  `json:"fee"`
	Maker         bool    `json:"maker"`
	LatencyMS     int64   `json:"latency_ms"`
	HoldMS        int64   `json:"hold_ms"`
	ExitReason    string  `json:"exit_reason"`
	NetBP         float64 `json:"net_bp"`
	NetUSDT       string  `json:"net_usdt"`
	HedgedGrossBP float64 `json:"hedged_gross_bp"`
	MFEBP         float64 `json:"mfe_bp"`
	MAEBP         float64 `json:"mae_bp"`
	TMFEms        int64   `json:"t_mfe_ms"`
	TMAEms        int64   `json:"t_mae_ms"`
	OrderID       int64   `json:"order_id"`
	CloseOrdID    int64   `json:"close_order_id"`
	Hedged        bool    `json:"hedged"`
	SpotEntryPx   string  `json:"spot_entry_px"`
	Notional      string  `json:"notional_usdt"`
	HedgeDiff     string  `json:"hedge_diff_usdt"`
	SpotExitPx    string  `json:"spot_exit_px"`
}

type stats struct {
	mu    sync.RWMutex
	start time.Time
	syms  map[string]*symState
	fills []fillRow
	hub   *live.Hub
	gate  gateCfg
	db    *store.Store
	runID string
	lifetime
	mexcRest restHealth

	// alert is the banner shown on the dashboard. The guard writes it to
	// data/ALERT.json; the runner raises its own when an unwind fails. Halt
	// stops NEW entries without killing the process, so the dashboard stays up
	// and the situation can be inspected.
	alert  alertState
	halted bool

	// exch is what the venues actually hold, polled every few seconds. The
	// dashboard shows this next to the internal view: if they disagree, the
	// internal view is wrong.
	exch BinancePositions
	spot map[string]decimal.Decimal

	// pending tracks spot longs that could not be sold on the first try.
	pending []pendingUnwind
}

// BinancePositions is the latest positionRisk snapshot.
type BinancePositions struct {
	Positions []exchPos `json:"positions"`
	TSMS      int64     `json:"ts_ms"`
	Err       string    `json:"err,omitempty"`
}

type exchPos struct {
	Symbol string `json:"symbol"`
	Amt    string `json:"amt"`
	Entry  string `json:"entry"`
	UPnL   string `json:"upnl"`
}

// alertState is the machine-readable banner shared with the guard.
type alertState struct {
	Level string `json:"level"`
	Msg   string `json:"msg"`
	TSMS  int64  `json:"ts_ms"`
	Halt  bool   `json:"halt"`
}

// pendingUnwind is a spot long that must still be sold.
type pendingUnwind struct {
	Sym    string
	Qty    decimal.Decimal
	Mid    decimal.Decimal
	Since  int64
	Tries  int
	Warned bool
}

// lifetime holds totals across runs, seeded from SQLite at startup.
type lifetime struct {
	HedgeFails int     `json:"hedge_fails"`
	Fills      int     `json:"lifetime_fills"`
	AvgNet     float64 `json:"lifetime_avg_net_bp"`
	SumUSDT    float64 `json:"lifetime_net_usdt"`
}

// restHealth is the result of the hourly MEXC REST probe. Prices never use
// REST; this only detects that the edge has not blocked the IP again, which
// would break refits and (later) the spot hedge.
type restHealth struct {
	OK        bool   `json:"ok"`
	HTTP      int    `json:"http"`
	LatencyMS int64  `json:"latency_ms"`
	TSMS      int64  `json:"ts_ms"`
	Err       string `json:"err,omitempty"`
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
	// Execution controls.
	MaxSpotSpreadBP   float64
	MaxPerpSpreadBP   float64
	TargetBP          float64
	StopBP            float64
	StopSigma         float64
	MaxHold           time.Duration
	MaxZoneMinutes    float64
	Hedge             bool
	MinResidualBP     float64
	TargetNetBP       float64
	BasisStopBP       float64
	SpotExitWait      time.Duration
	MinTradesPerMin   int
	MinDislocToSpread float64
	// Dual-maker entry.
	MinTopMult     float64
	MaxEntrySlipBP float64
	EntryWait      time.Duration
	RequoteWait    time.Duration
	LegTimeout     time.Duration
	// EvalIntervalMS bounds how often one coin is evaluated. 0 keeps the old
	// behaviour of evaluating on every book update.
	EvalIntervalMS int
	// Net floors per execution mode (bp). Taker is only used when the expected
	// net survives the spread it has to cross, which is what keeps a spike
	// trade profitable instead of just fast.
	MinNetTaker   float64
	MinNetDefault float64
	// MaxExitSlipBP stops the pair from leaving while the spot book is thin.
	MaxExitSlipBP float64
}

// symState guards one coin's dashboard fields. The worker that owns the coin is
// the only writer, so this replaces the single global lock that every evaluation
// of every coin used to take: at 444 coins that was ~10k lock ops/s, and the
// resulting convoy starved the HTTP handler and, on a 1 vCPU box, the whole
// machine (dashboard and sshd both stopped answering).
type symState struct {
	mu sync.Mutex
	v  symStat
}

// Operational state lives in SQLite. The process keeps only a cached halt flag
// so the hot path (every coin, every 50 ms) never touches the database.
func (s *stats) raiseAlert(level, msg string) {
	if s.db != nil {
		_ = s.db.AddAlert(level, msg, level == "halt")
	}
	s.mu.Lock()
	s.halted = level == "halt"
	s.mu.Unlock()
}

func (s *stats) isHalted() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.halted
}

// addPendingUnwind persists a spot long that still has to be sold, so a restart
// does not forget it.
func (s *stats) addPendingUnwind(p pendingUnwind) {
	if s.db == nil {
		return
	}
	_ = s.db.SavePendingUnwind(store.PendingUnwind{
		Sym: p.Sym, Qty: p.Qty.String(), Mid: p.Mid.String(), Since: time.Now().UnixMilli(),
	})
}

func newStats(symbols []string, hub *live.Hub, gate gateCfg) *stats {
	s := &stats{start: time.Now(), syms: map[string]*symState{}, hub: hub, gate: gate}
	for _, x := range symbols {
		s.syms[x] = &symState{v: symStat{Symbol: x}}
	}
	return s
}

func (s *stats) quote(sym string, z float64, spot, perp live.Quote, dislocBP float64) {
	st := s.syms[sym]
	if st == nil {
		return
	}
	spotMid, _ := spot.Mid().Float64()
	perpMid, _ := perp.Mid().Float64()
	spotSprd := spot.SpreadBP()
	perpSprd := perp.SpreadBP()
	basis := signal.BasisBP(spot, perp)
	nowMS := time.Now().UnixMilli()
	st.mu.Lock()
	st.v.Z = z
	st.v.ZMS = nowMS
	st.v.SpotMid = spotMid
	st.v.PerpMid = perpMid
	st.v.SpotSprdBp = spotSprd
	st.v.PerpSprdBp = perpSprd
	st.v.BasisBP = basis
	st.v.DislocBP = dislocBP
	st.v.LastError = ""
	st.v.Skip = ""
	st.mu.Unlock()
}

// skip records the late gate reason (top-of-book, depth, cooldown) that the
// dashboard's five-field READY label cannot see. Empty means "runner will try".
func (s *stats) skip(sym, why string) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.Skip = why
		st.mu.Unlock()
	}
}

// trades caches one a second, written by the coin's own worker.
func (s *stats) trades(sym string, n int) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.Trades = n
		st.mu.Unlock()
	}
}

func (s *stats) attempt(sym string) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.Attempts++
		st.mu.Unlock()
	}
}

func (s *stats) zone(sym string, startMS int64) {
	if st := s.syms[sym]; st != nil {
		var ms int64
		if startMS > 0 {
			ms = time.Now().UnixMilli() - startMS
		}
		st.mu.Lock()
		st.v.ZoneMS = ms
		st.mu.Unlock()
	}
}

func (s *stats) inZone(sym string) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.InZone++
		st.mu.Unlock()
	}
}

func (s *stats) activeOn(sym string, entry decimal.Decimal, tOpenMS int64, dislocBP float64, orderID int64) {
	if st := s.syms[sym]; st != nil {
		px := entry.String()
		st.mu.Lock()
		st.v.Active = true
		st.v.EntryPx = px
		st.v.EntryMS = tOpenMS
		st.v.EntryDisloc = dislocBP
		st.v.EntryOrderID = orderID
		st.mu.Unlock()
	}
}

func (s *stats) activeOff(sym string) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.Active = false
		st.v.EntryPx = ""
		st.v.EntryMS = 0
		st.v.EntryOrderID = 0
		st.mu.Unlock()
	}
}

func (s *stats) error(sym, msg string) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.LastError = msg
		st.mu.Unlock()
	}
}

func (s *stats) fill(sym string, r fillRow) {
	if st := s.syms[sym]; st != nil {
		st.mu.Lock()
		st.v.Fills++
		st.v.Markout10 = r.Markout10
		st.v.Markout60 = r.Markout60
		st.v.TTFms = r.TTFms
		st.v.LastFillMS = r.Time
		st.v.Active = false
		st.mu.Unlock()
	}
	s.mu.Lock()
	s.fills = append(s.fills, r)
	if len(s.fills) > 200 {
		s.fills = append([]fillRow(nil), s.fills[len(s.fills)-200:]...)
	}
	s.mu.Unlock()
}

func (s *stats) snapshot() map[string]any {
	nowMS := time.Now().UnixMilli()
	syms := make([]symStat, 0, len(s.syms))
	var attempts, fills, active, inZone, okCount int
	for _, st := range s.syms {
		st.mu.Lock()
		v := st.v
		st.mu.Unlock()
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
		if v.SpotAgeMS >= 0 && v.PerpAgeMS >= 0 {
			okCount++
		}
		syms = append(syms, v)
		attempts += v.Attempts
		fills += v.Fills
		if v.Active {
			active++
		}
		if v.Z >= s.gate.MinZ && v.Z <= s.gate.MaxZ {
			inZone++
		}
	}
	s.mu.RLock()
	fl := append([]fillRow(nil), s.fills...)
	life := s.lifetime
	rest := s.mexcRest
	halted := s.halted
	s.mu.RUnlock()

	// Alert, venue positions and spot balances are read from SQLite: the
	// dashboard must never show a RAM flag that the venues do not confirm.
	alert := map[string]any{}
	exch := map[string]any{"positions": []any{}, "ts_ms": int64(0)}
	navOut := map[string]any{}
	spotHold := map[string]string{}
	if s.db != nil {
		if a, ok, err := s.db.LatestAlert(30 * time.Minute); err == nil && ok {
			alert = map[string]any{"level": a.Level, "msg": a.Msg, "ts_ms": a.TSMS, "halt": a.Halt}
		}
		if ts, ps, bs, err := s.db.VenueSnapshot(); err == nil {
			list := make([]map[string]string, 0, len(ps))
			for _, p := range ps {
				list = append(list, map[string]string{
					"symbol": p.Symbol, "amt": p.Amt, "entry": p.Entry, "upnl": p.UPnL,
				})
			}
			exch = map[string]any{"positions": list, "ts_ms": ts}
			for _, b := range bs {
				spotHold[b.Asset] = b.Free
			}
		}
		if first, last, ok, err := s.db.NAVEnds(); err == nil && ok {
			f, _ := decimal.NewFromString(first.Total)
			l, _ := decimal.NewFromString(last.Total)
			navOut = map[string]any{
				"start_usdt": f.String(), "now_usdt": l.String(),
				"delta_usdt": l.Sub(f).String(), "since_ms": first.TSMS, "ts_ms": last.TSMS,
			}
		}
	}

	var sum10, sum60, sumNet float64
	for _, f := range fl {
		sum10 += f.Markout10
		sum60 += f.Markout60
		sumNet += f.NetBP
	}
	sort.Slice(fl, func(i, j int) bool { return fl[i].Time > fl[j].Time })
	fillRate := 0.0
	if attempts > 0 {
		fillRate = float64(fills) / float64(attempts) * 100
	}
	avg10, avg60, avgNet := 0.0, 0.0, 0.0
	if len(fl) > 0 {
		avg10, avg60 = sum10/float64(len(fl)), sum60/float64(len(fl))
		avgNet = sumNet / float64(len(fl))
	}
	return map[string]any{
		"overview": map[string]any{
			"symbols": len(s.syms), "symbols_total": len(s.syms), "symbols_ok": okCount,
			"z_in_zone": inZone, "attempts": attempts, "fills": fills,
			"fill_rate": fillRate, "active": active, "avg_markout10": avg10, "avg_markout60": avg60, "avg_net_bp": avgNet,
			"uptime_s":       int(time.Since(s.start).Seconds()),
			"lifetime_fills": life.Fills, "lifetime_avg_net_bp": life.AvgNet, "lifetime_net_usdt": life.SumUSDT,
			"hedge_fails": life.HedgeFails, "waterfall": s.waterfall(),
			"gate": map[string]any{
				"min_z": s.gate.MinZ, "max_z": s.gate.MaxZ, "min_disloc_bp": s.gate.MinDislocBP,
				"cooldown_s": int(s.gate.Cooldown.Seconds()), "max_active": s.gate.MaxActive,
				"min_trades_per_min":   s.gate.MinTradesPerMin,
				"min_disloc_to_spread": s.gate.MinDislocToSpread,
			},
		},
		"alert":           alert,
		"halted":          halted,
		"exchange":        exch,
		"nav":             navOut,
		"spot_hold":       spotHold,
		"feed":            s.hub.Health(time.Now().UnixMilli()),
		"mexc_rest":       rest,
		"positions":       openPositions(syms),
		"attempts_recent": s.recentAttempts(20),
		"fills":           fl,
	}
}

func inBand(z float64, g gateCfg) bool { return z >= g.MinZ && z <= g.MaxZ }

func tradeable(r symStat, g gateCfg) bool {
	return inBand(r.Z, g) && r.DislocBP >= g.MinDislocBP && r.Trades >= g.MinTradesPerMin
}

// symbolPage returns one page of the coin table. The dashboard polls this
// instead of the full 450-row array: at that size the summary payload alone was
// ~200 KB every 2 s, and rendering it froze the page.
func (s *stats) symbolPage(page, per int, sortKey, dir, filter, q string) map[string]any {
	if per <= 0 || per > 500 {
		per = 50
	}
	if page < 1 {
		page = 1
	}
	gate := s.gate
	nowMS := time.Now().UnixMilli()
	rows := make([]symStat, 0, len(s.syms))
	for _, st := range s.syms {
		st.mu.Lock()
		c := st.v
		st.mu.Unlock()
		if qq, ok := s.hub.Spot(c.Symbol); ok {
			c.SpotAgeMS = qq.AgeMS(nowMS)
		} else {
			c.SpotAgeMS = -1
		}
		if qq, ok := s.hub.Perp(c.Symbol); ok {
			c.PerpAgeMS = qq.AgeMS(nowMS)
		} else {
			c.PerpAgeMS = -1
		}
		rows = append(rows, c)
	}

	counts := map[string]int{"all": len(rows)}
	for _, r := range rows {
		if inBand(r.Z, gate) {
			counts["zone"]++
		}
		if r.Active {
			counts["active"]++
		}
		if r.LastError != "" {
			counts["error"]++
		}
		if tradeable(r, gate) {
			counts["tradeable"]++
		}
	}

	q = strings.ToUpper(strings.TrimSpace(q))
	out := rows[:0]
	for _, r := range rows {
		if q != "" && !strings.Contains(r.Symbol, q) {
			continue
		}
		switch filter {
		case "zone":
			if !inBand(r.Z, gate) {
				continue
			}
		case "active":
			if !r.Active {
				continue
			}
		case "error":
			if r.LastError == "" {
				continue
			}
		case "tradeable":
			if !tradeable(r, gate) {
				continue
			}
		}
		out = append(out, r)
	}
	rows = out

	key := func(r symStat) float64 {
		switch sortKey {
		case "symbol":
			return 0
		case "z":
			return r.Z
		case "basis":
			return r.BasisBP
		case "spotspr":
			return r.SpotSprdBp
		case "perpspr":
			return r.PerpSprdBp
		case "trades":
			return float64(r.Trades)
		case "attempts":
			return float64(r.Attempts)
		case "fills":
			return float64(r.Fills)
		case "zone":
			return float64(r.ZoneMS)
		}
		return r.DislocBP
	}
	asc := dir == "asc"
	sort.SliceStable(rows, func(i, j int) bool {
		if sortKey == "symbol" {
			if asc {
				return rows[i].Symbol < rows[j].Symbol
			}
			return rows[i].Symbol > rows[j].Symbol
		}
		a, b := key(rows[i]), key(rows[j])
		if a == b {
			return rows[i].Symbol < rows[j].Symbol
		}
		if asc {
			return a < b
		}
		return a > b
	})

	total := len(rows)
	pages := (total + per - 1) / per
	if pages < 1 {
		pages = 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * per
	end := start + per
	if end > total {
		end = total
	}
	slice := []symStat{}
	if start < total {
		slice = rows[start:end]
	}
	return map[string]any{
		"total": total, "page": page, "per": per, "pages": pages,
		"counts": counts, "rows": slice,
	}
}

type posRow struct {
	Symbol    string  `json:"symbol"`
	EntryPx   string  `json:"entry_px"`
	EntryMS   int64   `json:"entry_ms"`
	DislocBP  float64 `json:"entry_disloc_bp"`
	NowDisloc float64 `json:"now_disloc_bp"`
	OrderID   int64   `json:"order_id"`
}

func openPositions(syms []symStat) []posRow {
	var out []posRow
	for _, s := range syms {
		if s.Active && s.EntryMS > 0 {
			out = append(out, posRow{
				Symbol: s.Symbol, EntryPx: s.EntryPx, EntryMS: s.EntryMS,
				DislocBP: s.EntryDisloc, NowDisloc: s.DislocBP, OrderID: s.EntryOrderID,
			})
		}
	}
	return out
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
	minDisloc := flag.Float64("min-disloc-bp", 45.0, "dislocation tối thiểu (bp) để bù phí (~18bp) và có đệm")
	cooldown := flag.Duration("cooldown", 5*time.Minute, "thời gian chờ tối thiểu giữa 2 fill cùng coin")
	maxSpotAge := flag.Int64("max-spot-age-ms", 2000, "tuổi tối đa của quote spot MEXC trước khi bỏ qua")
	maxPerpAge := flag.Int64("max-perp-age-ms", 5000, "tuổi tối đa của quote perp Binance trước khi bỏ qua")
	quietMS := flag.Int64("quiet-report-ms", 10000, "chỉ báo lỗi stale khi vượt ngưỡng này (im lặng với coin yên ắng)")
	maxSpotSpread := flag.Float64("max-spot-spread-bp", 25, "spread spot tối đa lúc vào lệnh (bp)")
	maxPerpSpread := flag.Float64("max-perp-spread-bp", 15, "spread perp tối đa lúc vào lệnh (bp)")
	targetBP := flag.Float64("target-bp", 18, "chốt lời khi giá perp giảm bao nhiêu bp so với giá bán")
	stopBP := flag.Float64("stop-bp", 15, "cắt lỗ tối thiểu (bp); thực tế dùng max(stop-bp, stop-sigma × sigma)")
	stopSigma := flag.Float64("stop-sigma", 1.2, "cắt lỗ theo sigma của basis")
	maxHold := flag.Duration("max-hold", 60*time.Second, "giữ tối đa")
	healthEvery := flag.Duration("health-interval", time.Hour, "chu kỳ kiểm tra MEXC REST (0 = tắt)")
	maxZone := flag.Float64("max-zone-minutes", 30, "nếu coin nằm trong gate liên tục quá lâu thì coi là regime break, không vào nữa")
	minDislocToSpread := flag.Float64("min-disloc-to-spread", 2.0, "disloc phải >= bao nhiêu lần spot spread (0 = tắt)")
	hedge := flag.Bool("hedge", false, "bật Phase 2: hedge spot MEXC cho mỗi lệnh perp")
	minResidual := flag.Float64("min-residual-bp", 10, "thoát khi disloc còn <= mức này (bp)")
	targetNet := flag.Float64("target-net-bp", 25, "thoát khi lãi ròng >= mức này (bp)")
	basisStop := flag.Float64("basis-stop-bp", 15, "cắt lỗ khi disloc xấu đi quá mức này (bp)")
	spotExitWait := flag.Duration("spot-exit-wait", 30*time.Second, "chờ khớp limit maker khi bán spot trước khi chuyển market")
	minTradesPerMin := flag.Int("min-trades-per-min", 60, "số lệnh khớp perp mỗi phút tối thiểu (0 = tắt)")
	minTopMult := flag.Float64("min-top-mult", 1.5, "top-of-book tối thiểu theo bội số size (0 = tắt)")
	maxEntrySlip := flag.Float64("max-entry-slip-bp", 5, "trượt giá tối đa khi đi qua 20 mức sổ spot cho đúng size (0 = tắt)")
	entryWait := flag.Duration("entry-wait", 5*time.Second, "giữ maker 2 chân trước khi re-quote")
	requoteWait := flag.Duration("requote-wait", 3*time.Second, "giữ maker sau re-quote trước khi taker")
	legTimeout := flag.Duration("leg-timeout", 8*time.Second, "trần tuyệt đối cho một chân")
	evalMS := flag.Int("eval-interval-ms", 50, "khoảng cách tối thiểu giữa 2 lần đánh giá mỗi coin (ms)")
	minNetTaker := flag.Float64("min-net-taker", 25, "net tối thiểu (bp) để vào bằng taker 2 chân")
	minNetDefault := flag.Float64("min-net-default", 8, "net tối thiểu (bp) cho chế độ mặc định perp-maker/spot-taker")
	maxExitSlip := flag.Float64("max-exit-slip-bp", 15, "trượt tối đa (bp) khi thoát spot; sổ mỏng hơn thì chờ")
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

	mcRest := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	// One bulk request for every spot filter. Per-symbol exchangeInfo calls at
	// 450 coins are a startup burst that MEXC's edge reads as scraping.
	spotMetas, err := loadSpotMetas(ctx, mcRest)
	if err != nil {
		fail("mexc exchangeInfo: " + err.Error())
	}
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

	dbPath := filepath.Join(cfg.DataDir, "phase05.db")
	db, dbErr := store.Open(dbPath)
	if dbErr != nil {
		fmt.Println("CẢNH BÁO: không mở được SQLite, chỉ chạy trong RAM:", dbErr)
	} else {
		defer db.Close()
	}

	gate := gateCfg{
		MinZ: *minZ, MaxZ: *maxZ, MinDislocBP: *minDisloc,
		Cooldown: *cooldown, PerSymbol: *perSym, MaxActive: *maxActive,
		Size: sz, KillFile: cfg.KillFile, QuietMS: *quietMS,
		MaxSpotSpreadBP: *maxSpotSpread, MaxPerpSpreadBP: *maxPerpSpread,
		TargetBP: *targetBP, StopBP: *stopBP, StopSigma: *stopSigma, MaxHold: *maxHold,
		MaxZoneMinutes:    *maxZone,
		MinDislocToSpread: *minDislocToSpread,
		Hedge:             *hedge,
		MinResidualBP:     *minResidual,
		TargetNetBP:       *targetNet,
		BasisStopBP:       *basisStop,
		SpotExitWait:      *spotExitWait,
		MinTradesPerMin:   *minTradesPerMin,
		MinTopMult:        *minTopMult,
		MaxEntrySlipBP:    *maxEntrySlip,
		EntryWait:         *entryWait,
		RequoteWait:       *requoteWait,
		LegTimeout:        *legTimeout,
		EvalIntervalMS:    *evalMS,
		MinNetTaker:       *minNetTaker,
		MinNetDefault:     *minNetDefault,
		MaxExitSlipBP:     *maxExitSlip,
	}
	st := newStats(symbols, hub, gate)
	st.runID = run.ID
	if db != nil {
		st.db = db
		st.seedFromStore(200)
		if err := db.StartRun(run.ID, time.Now().UnixMilli(), cfg.Mode, pf.GeneratedMS, len(symbols)); err != nil {
			fmt.Println("store run:", err)
		}
	}
	sem := make(chan struct{}, *maxActive)
	go healthLoop(ctx, mcRest, st, *healthEvery)
	go alertLoop(ctx, st)
	go positionsLoop(ctx, btc, mcRest, st)
	go st.reconcile(ctx, btc)
	go unwindLoop(ctx, mcRest, st)

	go serveDashboard(ctx, *listen, st)

	fmt.Printf("Perp scan | coins=%d | size=%s | maxActive=%d | perSymbol=%d | clock=%+dms | params=%dh\n",
		len(symbols), sz, *maxActive, *perSym, off, ageH)
	fmt.Printf("Gate | %.1f <= z <= %.1f | disloc >= %.0fbp | cooldown %s\n", *minZ, *maxZ, *minDisloc, *cooldown)

	waitFeed(ctx, symbols, hub, 90*time.Second)

	for _, sym := range symbols {
		p := pf.Symbols[sym]
		ticks := hub.Subscribe(sym)
		go worker(ctx, btc, mcRest, hub, run, st, sem, info[sym], signal.NewLive(p, hub, *maxSpotAge, *maxPerpAge), sym, gate, ticks, spotMetas)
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
	mux.HandleFunc("/api/symbols", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		atoi := func(key string, def int) int {
			if v, err := strconv.Atoi(q.Get(key)); err == nil {
				return v
			}
			return def
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st.symbolPage(
			atoi("page", 1), atoi("per", 50), q.Get("sort"), q.Get("dir"), q.Get("filter"), q.Get("q")))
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

func worker(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, hub *live.Hub, run *journal.Run, st *stats, sem chan struct{},
	si *binance.SymbolInfo, sig *signal.Live, sym string, g gateCfg, ticks <-chan struct{}, spotMetas map[string]spotMeta) {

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
	// Phase 2 needs the MEXC lot step before it can hedge. The map comes from
	// one bulk exchangeInfo call in main, never a per-symbol request.
	var sm spotMeta
	if g.Hedge {
		meta, ok := spotMetas[sym]
		if !ok {
			st.error(sym, "không có filter MEXC cho coin này")
			return
		}
		sm = meta
	}

	// Leverage is set on the first entry attempt, not at startup: 450 workers
	// calling SetLeverage together is a Binance rate-limit burst.
	levSet := false
	setLev := func() bool {
		if levSet {
			return true
		}
		if err := btc.SetLeverage(ctx, sym, 1); err != nil {
			st.error(sym, "setLeverage: "+err.Error())
			return false
		}
		levSet = true
		return true
	}

	fills := 0
	var lastAttemptMS, lastEvalMS, zoneStart, lastInMS, staleSinceMS, tradesMS int64
	var tradesPerMin int
	for ctx.Err() == nil && fills < g.PerSymbol {
		if fileExists(g.KillFile) {
			st.error(sym, "file STOP tồn tại — dừng")
			return
		}
		// Wake on every book update so a 100-200ms spike is seen while it is
		// still there. The 500ms timer is only a heartbeat for stale detection.
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		case <-time.After(500 * time.Millisecond):
		}
		now := time.Now()
		// Cap the evaluation rate per coin. At 444 coins the old 5 ms cap allowed
		// ~10k evaluations/s, which on one vCPU left nothing for the HTTP server.
		// 100 ms still catches a dislocation long before it decays.
		if g.EvalIntervalMS > 0 && now.UnixMilli()-lastEvalMS < int64(g.EvalIntervalMS) {
			continue
		}
		lastEvalMS = now.UnixMilli()

		z, disloc, spot, perp, err := sig.Evaluate(now.UnixMilli())
		if err != nil {
			// A thin perp book can legitimately go quiet for a few seconds; that
			// is not an error worth showing. Only a long silence is.
			var stale *signal.StaleError
			if errors.As(err, &stale) {
				if staleSinceMS == 0 {
					staleSinceMS = now.UnixMilli()
				}
				if now.UnixMilli()-staleSinceMS > 10*60*1000 {
					st.error(sym, "giá perp stale quá 10 phút — bỏ coin này")
					return
				}
				if stale.AgeMS < g.QuietMS {
					continue
				}
			}
			st.error(sym, err.Error())
			continue
		}
		staleSinceMS = 0
		st.quote(sym, z, spot, perp, disloc)
		inBand := z >= g.MinZ && z <= g.MaxZ
		if inBand {
			if zoneStart == 0 {
				zoneStart = now.UnixMilli()
			}
			lastInMS = now.UnixMilli()
		} else if zoneStart != 0 && now.UnixMilli()-lastInMS > 60_000 {
			// Left the band for a full minute: the next entry starts a new episode.
			zoneStart = 0
		}
		st.zone(sym, zoneStart)
		if !inBand {
			continue
		}
		// A dislocation that has been sitting in the band for tens of minutes is
		// not a spike, it is a new level the rolling median has not absorbed yet.
		if g.MaxZoneMinutes > 0 && zoneStart > 0 &&
			float64(now.UnixMilli()-zoneStart) > g.MaxZoneMinutes*60000 {
			st.error(sym, "disloc kéo dài — nghi regime break, tạm dừng coin này")
			continue
		}
		if st.isHalted() {
			continue
		}
		st.inZone(sym)
		// Trades per minute is refreshed once a second by this coin's own worker
		// and cached for the dashboard, instead of hitting the shared rate map on
		// every evaluation (that was ~10k lock ops/s at 444 coins).
		if nowMS := now.UnixMilli(); nowMS-tradesMS >= 1000 {
			tradesPerMin = hub.TradesPerMin(sym, nowMS)
			tradesMS = nowMS
			st.trades(sym, tradesPerMin)
		}
		if g.MinTradesPerMin > 0 && tradesPerMin < g.MinTradesPerMin {
			continue
		}
		if disloc < g.MinDislocBP {
			continue
		}
		if now.UnixMilli()-lastAttemptMS < g.Cooldown.Milliseconds() {
			st.skip(sym, "cooldown "+time.Duration(g.Cooldown.Milliseconds()-(now.UnixMilli()-lastAttemptMS)).Round(time.Second).String())
			continue
		}
		// Signal-to-noise: a wide spot book makes the mid — and therefore the
		// basis — wobble by roughly half the spread, so demand that the
		// dislocation be several times bigger than that noise.
		spotSpread := spot.SpreadBP()
		if spotSpread > g.MaxSpotSpreadBP || perp.SpreadBP() > g.MaxPerpSpreadBP {
			continue
		}
		if g.MinDislocToSpread > 0 && disloc < g.MinDislocToSpread*spotSpread {
			continue
		}
		// Net floor per mode: a spike that only pays 4 bp after the spread is
		// not worth taking just because it is fast.
		mode, estNet, modeOK := pickMode(g, disloc, spotSpread, perp.SpreadBP(), spotTakerBP(sm))
		if !modeOK {
			st.skip(sym, fmt.Sprintf("net %.1fbp dưới sàn (taker %.0f / mặc định %.0f)",
				estNet, g.MinNetTaker, g.MinNetDefault))
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		if !setLev() {
			<-sem
			continue
		}
		lastAttemptMS = time.Now().UnixMilli()
		var ok bool
		if g.Hedge {
			ok = runHedgedPair(ctx, btc, mc, run, st, si, sm, sig, sym, g, mode, step, tick, minNotional, z, disloc, ticks)
		} else {
			ok = tryProbe(ctx, btc, run, st, si, sig, sym, g, step, tick, minNotional, z, disloc, ticks)
		}
		if !ok {
			<-sem
			continue
		}
		fills++
		<-sem
	}
}

func tryProbe(ctx context.Context, btc *binance.TradeClient, run *journal.Run, st *stats,
	si *binance.SymbolInfo, sig *signal.Live, sym string, g gateCfg,
	step, tick, minNotional decimal.Decimal, z, disloc float64, ticks <-chan struct{}) bool {

	nowMS := time.Now().UnixMilli()
	spot, perp, err := sig.Snapshot(nowMS)
	if err != nil {
		st.error(sym, err.Error())
		return false
	}
	// Binance perp bookTicker is edge-triggered: on a thin symbol the last
	// message can be seconds old. Refresh the book with one REST call (about
	// 4 ms) and re-validate the gate on the real current price before sending
	// the order, so we never sell into a book that already moved.
	if perp.AgeMS(nowMS) > 100 {
		bk, bkErr := btc.BookTicker(ctx, sym)
		if bkErr != nil {
			st.error(sym, "refresh book: "+bkErr.Error())
			return false
		}
		perp = live.Quote{
			Venue: "binance", Symbol: sym, RecvMS: time.Now().UnixMilli(),
			Bid: bk.BidPrice, Ask: bk.AskPrice, BidQty: bk.BidQty, AskQty: bk.AskQty,
		}
		z, disloc = sig.Score(spot, perp)
		if z < g.MinZ || z > g.MaxZ || disloc < g.MinDislocBP {
			return false
		}
		if perp.SpreadBP() > g.MaxPerpSpreadBP {
			return false
		}
	}
	price := floorToTick(perp.Ask, tick)
	if price.IsZero() {
		st.error(sym, "ask không hợp lệ")
		return false
	}
	qty := ceilStep(g.Size.Div(price), step)
	if qty.Mul(price).LessThan(minNotional) {
		qty = ceilStep(minNotional.Div(price), step)
	}

	st.attempt(sym)
	o, err := btc.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
		Quantity: format(qty, si.QuantityPrecision), Price: format(price, priceDec(si)),
		NewClientOrderID: fmt.Sprintf("%s-%d", sym, time.Now().UnixMilli()),
	})
	tPlace := time.Now().UnixMilli()
	latencyMS := tPlace - perp.RecvMS
	if err != nil {
		st.error(sym, err.Error())
		st.logAttempt(store.Attempt{RunID: run.ID, Coin: sym, TMS: tPlace, Z: z,
			DislocBP: disloc, LatencyMS: latencyMS, Result: "reject", Reason: err.Error()})
		return false
	}
	st.activeOn(sym, price, tPlace, disloc, o.OrderID)
	defer st.activeOff(sym)

	fill := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
	if fill == nil || fill.Executed().IsZero() {
		_, _ = btc.CancelOrder(ctx, sym, o.OrderID)
		st.logAttempt(store.Attempt{RunID: run.ID, Coin: sym, TMS: tPlace, Z: z,
			DislocBP: disloc, LatencyMS: latencyMS, Result: "miss", OrderID: o.OrderID})
		return false
	}
	tFill := time.Now().UnixMilli()

	pf, _ := decimal.NewFromString(fill.AvgPrice)
	if pf.IsZero() {
		pf = price
	}
	notional := pf.Mul(fill.Executed())
	maker, entryFee := settleFees(ctx, btc, sym, o.OrderID, 2, notional)
	st.logAttempt(store.Attempt{RunID: run.ID, Coin: sym, TMS: tPlace, Z: z,
		DislocBP: disloc, LatencyMS: latencyMS, Result: "filled", OrderID: o.OrderID})
	if !maker {
		_, _ = closeMarket(ctx, btc, sym, fill.Executed(), si.QuantityPrecision)
		st.error(sym, "ENTRY TAKER — dừng coin này")
		return false
	}

	// probe_id must be unique per position: orderID is unique per order, while
	// a fill counter is not (two coins can enter in the same millisecond).
	probeID := fmt.Sprintf("%s-%d", run.ID, o.OrderID)
	pos := store.Position{
		ProbeID: probeID, RunID: run.ID, Coin: sym, TOpenMS: tFill,
		POpen: pf.String(), Qty: fill.ExecutedQty, Notional: notional.String(),
		Z: z, DislocBP: disloc, OrderID: o.OrderID, FeeEntry: entryFee.String(),
		LatencyMS: latencyMS, Maker: maker,
	}
	st.openPosition(pos)

	// Hold: exit on the perp price, not on the basis. We only hold the perp
	// leg, so what pays is the perp falling after we sell; a basis that
	// converges because spot moved up pays nothing here (see
	// docs/20261129_0019_exit_policy_A_B.md).
	//
	// Target 18 bp. Stop scales with the coin: a fixed 15 bp is 0,4σ on DYM but
	// 1,5σ on ELSA, so a flat number would be stopped by plain noise.
	_, sigmaBP := sig.Stats()
	stopBP := math.Max(g.StopBP, g.StopSigma*sigmaBP)
	targetBP := g.TargetBP
	deadline := tFill + g.MaxHold.Milliseconds()
	reason := "timeout"

	entryPxF, _ := pf.Float64()
	mfe, mae := 0.0, 0.0
	var tMFE, tMAE int64

	mid10, mid60 := decimal.Zero, decimal.Zero
	var basis10, basis60 *float64

hold:
	for {
		now := time.Now().UnixMilli()
		if mid10.IsZero() && now >= tFill+10_000 {
			if sp, pp, err := sig.Snapshot(now); err == nil {
				mid10 = pp.Mid()
				v := signal.BasisBP(sp, pp)
				basis10 = &v
			}
		}
		if now >= deadline {
			break hold
		}
		select {
		case <-ctx.Done():
			reason = "ctx"
			break hold
		case <-ticks:
		case <-time.After(200 * time.Millisecond):
		}

		_, _, _, pp, err := sig.Evaluate(now)
		if err != nil || entryPxF <= 0 {
			continue
		}
		midF, _ := pp.Mid().Float64()
		if midF <= 0 {
			continue
		}
		// Favorable for a SELL = price falls.
		fav := (entryPxF - midF) / entryPxF * 10000
		if fav > mfe {
			mfe, tMFE = fav, now
		}
		if -fav > mae {
			mae, tMAE = -fav, now
		}
		if fav >= targetBP {
			reason = "target"
			break hold
		}
		if -fav >= stopBP {
			reason = "stop"
			break hold
		}
	}
	tClose := time.Now().UnixMilli()

	closeOrder, closeErr := closeMarket(ctx, btc, sym, fill.Executed(), si.QuantityPrecision)
	if closeErr != nil {
		st.error(sym, "close: "+closeErr.Error())
	}
	// Use the actual average fill price of the closing order. The bid snapshot
	// taken before sending it overstates gross by roughly half the spread.
	closePrice := decimal.Zero
	closeOrderID := int64(0)
	if closeOrder != nil {
		closeOrderID = closeOrder.OrderID
		closePrice, _ = decimal.NewFromString(closeOrder.AvgPrice)
		if closePrice.IsZero() {
			closePrice, _ = decimal.NewFromString(closeOrder.Price)
		}
	}
	if closePrice.IsZero() {
		if _, cp, cerr := sig.Snapshot(time.Now().UnixMilli()); cerr == nil {
			closePrice = cp.Bid
		}
	}

	// Settle the exit fee the same way as the entry: Binance indexes trades with
	// a short lag, so querying once right after the fill returns nothing.
	exitFee := decimal.Zero
	if closeOrderID != 0 {
		closeNotional := closePrice.Mul(fill.Executed())
		_, exitFee = settleFees(ctx, btc, sym, closeOrderID, 5, closeNotional)
	}

	// Keep the fixed-horizon marks for the study even though we are already
	// flat: markout does not need an open position.
	if mid10.IsZero() {
		if waitUntil(ctx, tFill+10_000) {
			if sp, pp, err := sig.Snapshot(time.Now().UnixMilli()); err == nil {
				mid10 = pp.Mid()
				v := signal.BasisBP(sp, pp)
				basis10 = &v
			}
		}
	}
	if mid60.IsZero() {
		if waitUntil(ctx, tFill+60_000) {
			if sp, pp, err := sig.Snapshot(time.Now().UnixMilli()); err == nil {
				mid60 = pp.Mid()
				v := signal.BasisBP(sp, pp)
				basis60 = &v
			}
		}
	}

	pf, _ = decimal.NewFromString(fill.AvgPrice)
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

	pcF, _ := closePrice.Float64()
	grossBP := 0.0
	if pfF > 0 && pcF > 0 {
		grossBP = (pfF - pcF) / pfF * 10000
	}
	feeTotal := entryFee.Add(exitFee)
	notionalF, _ := notional.Float64()
	feeBP := 0.0
	if notionalF > 0 {
		ff, _ := feeTotal.Float64()
		feeBP = ff / notionalF * 10000
	}
	netBP := grossBP - feeBP
	netUSDT := notional.Mul(decimal.NewFromFloat(netBP)).Div(decimal.NewFromInt(10000))

	// What the paired strategy would have earned: basis convergence, in bp.
	// Selling perp rich and buying spot cheap pays (basis_t0 - basis_exit),
	// which is what the spot hedge locks in. The perp-only PnL above is a
	// different number because it still carries market beta.
	var basisClose float64
	if sp, pp, cerr := sig.Snapshot(tClose); cerr == nil {
		basisClose = signal.BasisBP(sp, pp)
	}
	hedgedGrossBP := signal.BasisBP(spot, perp) - basisClose

	t0mid := perp.Mid()
	b0 := signal.BasisBP(spot, perp)
	rec := journal.ProbeRecord{
		ProbeID: probeID, Coin: sym, Venue: "Binance",
		Side: "SELL", Mode: "perp-scan", TSignal: tPlace, Z: z,
		TPlace: tPlace, PLimit: price, Size: g.Size,
		TFill: tFill, PFill: pf, QtyFill: fill.Executed(), MidT0: &t0mid,
		PerpBidT0: perp.Bid, PerpAskT0: perp.Ask, PerpMidT0: t0mid, BasisT0BP: b0, DislocT0BP: disloc,
		MidT10s: &mid10, MidT60s: &mid60,
		PerpMidT10s: &mid10, BasisT10sBP: basis10,
		PerpMidT60s: &mid60, BasisT60sBP: basis60,
		TClose: tClose, PClose: closePrice, FeePaid: entryFee, ExitFeePaid: exitFee,
		SignalToOrderMS: latencyMS, HoldMS: tClose - tFill, ExitReason: reason, NetBP: netBP,
		HedgedGrossBP: hedgedGrossBP,
		MFEBP:         mfe, MAEBP: mae, TMFEms: tMFE, TMAEms: tMAE,
		StopBPUsed:  stopBP,
		BookAtPlace: journal.BookSnapshot{Bid: spot.Bid, Ask: perp.Ask, Mid: t0mid},
	}
	_ = run.AppendProbe(rec)

	pos.TCloseMS = tClose
	pos.PClose = closePrice.String()
	pos.CloseOrder = closeOrderID
	pos.FeeEntry = entryFee.String()
	pos.FeeExit = exitFee.String()
	pos.NetBP = netBP
	pos.HedgedGrossBP = hedgedGrossBP
	pos.MFEBP = mfe
	pos.MAEBP = mae
	pos.TMFEms = tMFE
	pos.TMAEms = tMAE
	pos.StopBPUsed = stopBP
	pos.NetUSDT = netUSDT.String()
	pos.Markout10 = mo10
	pos.Markout60 = mo60
	pos.TTFms = tFill - tPlace
	pos.HoldMS = tClose - tFill
	pos.ExitReason = reason
	st.closePosition(pos)

	st.fill(sym, fillRow{Time: tFill, Symbol: sym, Z: z, DislocBP: disloc, PFill: pf.String(),
		Qty: fill.ExecutedQty, TTFms: tFill - tPlace, Markout10: mo10, Markout60: mo60,
		Fee: feeTotal.String(), Maker: maker, LatencyMS: latencyMS,
		HoldMS: tClose - tFill, ExitReason: reason, NetBP: netBP, NetUSDT: netUSDT.String(), HedgedGrossBP: hedgedGrossBP,
		MFEBP: mfe, MAEBP: mae, TMFEms: tMFE, TMAEms: tMAE,
		OrderID: o.OrderID, CloseOrdID: closeOrderID})
	return true
}

// waitUntil sleeps until targetMS and reports whether it got there before ctx
// was cancelled.
func waitUntil(ctx context.Context, targetMS int64) bool {
	d := time.Until(time.UnixMilli(targetMS))
	if d <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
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

// waterfall returns the PnL attribution over the last hedged pairs.
// slipFloor returns the slippage to assume for a coin: the live depth walk at
// signal time and the coin's own recent realised slippage, whichever is worse.
// Without this the gate keeps assuming a 5 bp book that never fills that well.
func (s *stats) slipFloor(sym string, live float64) float64 {
	if s.db == nil {
		return live
	}
	if avg, n, err := s.db.SlipHistory(sym, 10); err == nil && n >= 3 && avg > live {
		return avg
	}
	return live
}

// recentAttempts is the raw entry log, failures included.
func (s *stats) recentAttempts(n int) []store.Attempt {
	if s.db == nil {
		return nil
	}
	out, err := s.db.RecentAttempts(n)
	if err != nil {
		return nil
	}
	return out
}

func (s *stats) waterfall() store.Waterfall {
	if s.db == nil {
		return store.Waterfall{}
	}
	w, err := s.db.Waterfall(20)
	if err != nil {
		return store.Waterfall{}
	}
	return w
}

// setHealth records the latest MEXC REST probe result.
func (s *stats) setHealth(h restHealth) {
	s.mu.Lock()
	s.mexcRest = h
	s.mu.Unlock()
}

// healthLoop probes MEXC REST once per interval. One request per hour cannot
// trigger the edge block, and it tells us early if the IP is blocked again.
func healthLoop(ctx context.Context, mc *mexc.Client, st *stats, every time.Duration) {
	check := func() {
		t0 := time.Now()
		_, err := mc.ServerTime(ctx)
		h := restHealth{HTTP: 200, LatencyMS: time.Since(t0).Milliseconds(), TSMS: time.Now().UnixMilli()}
		if err != nil {
			h.OK = false
			h.Err = err.Error()
			var apiErr *mexc.APIError
			if errors.As(err, &apiErr) {
				h.HTTP = apiErr.HTTPStatus
			}
			fmt.Printf("%s MEXC REST lỗi: %s\n", time.Now().UTC().Format("15:04:05"), h.Err)
		} else {
			h.OK = true
		}
		st.setHealth(h)
	}
	check()
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}

// alertLoop surfaces the guard's banner file on the dashboard. The guard never
// kills the process for a recoverable problem; it writes here and the runner
// shows it, so the web keeps working while a human looks.
// reconcile runs once at startup: the venue is the truth, so any DB row it
// does not confirm is closed as reconciled instead of lingering as a ghost.
func (s *stats) reconcile(ctx context.Context, btc *binance.TradeClient) {
	if s.db == nil {
		return
	}
	rows, err := s.db.OpenPositions()
	if err != nil || len(rows) == 0 {
		return
	}
	held := map[string]bool{}
	if ps, perr := btc.PositionRisk(ctx, ""); perr == nil {
		for _, p := range ps {
			if v, _ := decimal.NewFromString(p.PositionAmt); !v.IsZero() {
				held[p.Symbol] = true
			}
		}
	} else {
		return
	}
	for _, p := range rows {
		if held[p.Coin] {
			s.activeOn(p.Coin, decimal.Zero, p.TOpenMS, p.DislocBP, p.OrderID)
			continue
		}
		_ = s.db.CloseMissing(p.ProbeID, "reconciled_flat")
		s.activeOff(p.Coin)
		s.raiseAlert("info", "đối soát: "+p.Coin+" không còn trên sàn — đã đóng trong DB")
	}
}

// positionsLoop polls the venues for what they really hold and writes the
// snapshot to SQLite. The dashboard reads that table, never a RAM flag: a RAM
// flag once said "open" for minutes while both venues were flat.
func positionsLoop(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, st *stats) {
	lastSpot := int64(0)
	missing := map[string]int{}
	dbMissing := map[string]int{}
	var balances []store.SpotBalance
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		nowMS := time.Now().UnixMilli()
		var positions []store.VenuePosition
		held := map[string]bool{}
		if ps, err := btc.PositionRisk(ctx, ""); err == nil {
			for _, p := range ps {
				v, _ := decimal.NewFromString(p.PositionAmt)
				if v.IsZero() {
					continue
				}
				held[p.Symbol] = true
				positions = append(positions, store.VenuePosition{
					Venue: "binance", Symbol: p.Symbol, Amt: p.PositionAmt,
					Entry: p.EntryPrice, UPnL: p.UnrealizedPnL,
				})
			}
		} else {
			// Do not reconcile on a failed query.
			held = nil
		}

		if time.Since(time.UnixMilli(lastSpot)) > 20*time.Second {
			lastSpot = nowMS
			if acc, err := mc.Account(ctx); err == nil {
				balances = balances[:0]
				for _, b := range acc.Balances {
					v, _ := decimal.NewFromString(b.Free)
					if v.IsPositive() && b.Asset != "USDT" {
						balances = append(balances, store.SpotBalance{Asset: b.Asset, Free: b.Free})
					}
				}
			}
		}

		// NAV: every balance change on either venue lands here, whatever the
		// order state, so the honest PnL is visible without trusting the books.
		if st.db != nil {
			mexcUSDT := decimal.Zero
			mexcCoin := decimal.Zero
			if acc, err := mc.Account(ctx); err == nil {
				for _, b := range acc.Balances {
					free, _ := decimal.NewFromString(b.Free)
					if !free.IsPositive() {
						continue
					}
					if b.Asset == "USDT" {
						mexcUSDT = mexcUSDT.Add(free)
						continue
					}
					if q, ok := st.hub.Spot(b.Asset + "USDT"); ok {
						mexcCoin = mexcCoin.Add(free.Mul(q.Mid()))
					}
				}
			}
			bnWallet := decimal.Zero
			bnUpnl := decimal.Zero
			if acc, err := btc.Account(ctx); err == nil {
				bnWallet, _ = acc.USDT()
			}
			for _, p := range positions {
				if v, e := decimal.NewFromString(p.UPnL); e == nil {
					bnUpnl = bnUpnl.Add(v)
				}
			}
			total := mexcUSDT.Add(mexcCoin).Add(bnWallet).Add(bnUpnl)
			_ = st.db.SaveNAV(store.NAV{
				TSMS: nowMS, MEXCUSDT: mexcUSDT.String(), MEXCCoin: mexcCoin.String(),
				BNWallet: bnWallet.String(), BNUpnl: bnUpnl.String(), Total: total.String(),
			})
		}

		if st.db != nil {
			_ = st.db.SaveVenueSnapshot(nowMS, positions, balances)
		}

		// Reconcile: any DB row the venue does not hold for 3 polls is closed.
		// This catches both ghosts left by close_failed and positions the guard
		// flattened while the runner was down.
		if held != nil && st.db != nil {
			if rows, err := st.db.OpenPositions(); err == nil {
				for _, p := range rows {
					if held[p.Coin] || nowMS-p.TOpenMS < 60_000 {
						continue
					}
					dbMissing[p.ProbeID]++
					if dbMissing[p.ProbeID] >= 3 {
						_ = st.db.CloseMissing(p.ProbeID, "reconciled_flat")
						delete(dbMissing, p.ProbeID)
						st.activeOff(p.Coin)
					}
				}
			}
		}
		// Reconcile: a coin the runner thinks it holds but the venue has not
		// seen for 3 polls was closed elsewhere. Only after a minute of life, so
		// a fresh entry is never cut.
		if held != nil {
			for sym, st2 := range st.syms {
				st2.mu.Lock()
				active, entryMS := st2.v.Active, st2.v.EntryMS
				st2.mu.Unlock()
				if !active || nowMS-entryMS < 60_000 {
					missing[sym] = 0
					continue
				}
				if held[sym] {
					missing[sym] = 0
					continue
				}
				missing[sym]++
				if missing[sym] >= 3 {
					st.activeOff(sym)
					st.raiseAlert("warn", "vị thế "+sym+" không còn trên sàn — đã đồng bộ lại")
					missing[sym] = 0
				}
			}
		}
	}
}

// alertLoop mirrors the newest banner row into the cached halt flag.
func alertLoop(ctx context.Context, st *stats) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if st.db == nil {
			continue
		}
		a, ok, err := st.db.LatestAlert(30 * time.Minute)
		if err != nil {
			continue
		}
		st.mu.Lock()
		st.halted = ok && a.Halt
		st.mu.Unlock()
	}
}

// unwindLoop retries every spot long that could not be sold at entry time. The
// queue lives in SQLite, so a restart keeps retrying.
func unwindLoop(ctx context.Context, mc *mexc.Client, st *stats) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if st.db == nil {
			continue
		}
		list, err := st.db.ListPendingUnwinds()
		if err != nil {
			continue
		}
		for _, p := range list {
			qty, e1 := decimal.NewFromString(p.Qty)
			mid, e2 := decimal.NewFromString(p.Mid)
			if e1 != nil || e2 != nil {
				_ = st.db.DeletePendingUnwind(p.Sym)
				continue
			}
			f, _, _, _, serr := sellSpotMarket(ctx, mc, p.Sym, qty, mid)
			if serr == nil && f.GreaterThanOrEqual(qty.Mul(decimal.NewFromFloat(0.98))) {
				_ = st.db.DeletePendingUnwind(p.Sym)
				st.raiseAlert("info", "đã bán xong spot "+p.Sym)
				continue
			}
			p.Tries++
			if !p.Warned && time.Now().UnixMilli()-p.Since > 60_000 {
				p.Warned = true
				st.raiseAlert("warn", "chưa bán được spot "+p.Sym+" — vẫn thử lại mỗi 5s")
			}
			_ = st.db.SavePendingUnwind(store.PendingUnwind{
				Sym: p.Sym, Qty: p.Qty, Mid: p.Mid, Since: p.Since, Tries: p.Tries, Warned: p.Warned,
			})
			sleep(ctx, 200*time.Millisecond)
		}
	}
}

func (s *stats) logAttempt(a store.Attempt) {
	if s.db == nil {
		return
	}
	if err := s.db.AddAttempt(a); err != nil {
		fmt.Println("store attempt:", err)
	}
}

func (s *stats) openPosition(p store.Position) {
	if s.db == nil {
		return
	}
	if err := s.db.OpenPosition(p); err != nil {
		fmt.Println("store open position:", err)
	}
}

// closePositionFailed records that an exit was attempted but the perp is still
// open, so the dashboard and the guard keep seeing the position.
func (s *stats) closePositionFailed(p store.Position) {
	if s.db == nil {
		return
	}
	if err := s.db.NoteCloseFailed(p.ProbeID, p.ExitReason); err != nil {
		fmt.Println("store close failed:", err)
	}
}

func (s *stats) closePosition(p store.Position) {
	if s.db == nil {
		return
	}
	if err := s.db.ClosePosition(p); err != nil {
		fmt.Println("store close position:", err)
	}
	n, avg, sum, err := s.db.Totals()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.Fills, s.AvgNet, s.SumUSDT = n, avg, sum
	s.mu.Unlock()
}

// seedFromStore loads recent closed round trips so a restart does not wipe the
// dashboard (and so the guard keeps its markout history).
func (s *stats) seedFromStore(limit int) {
	if s.db == nil {
		return
	}
	rows, err := s.db.RecentClosed(limit)
	if err != nil {
		fmt.Println("store seed:", err)
		return
	}
	for i := len(rows) - 1; i >= 0; i-- {
		p := rows[i]
		feeEntry, _ := decimal.NewFromString(p.FeeEntry)
		feeExit, _ := decimal.NewFromString(p.FeeExit)
		s.fills = append(s.fills, fillRow{
			Time: p.TCloseMS, Symbol: p.Coin, Z: p.Z, DislocBP: p.DislocBP,
			PFill: p.POpen, Qty: p.Qty, TTFms: p.TTFms,
			Markout10: p.Markout10, Markout60: p.Markout60,
			Fee: feeEntry.Add(feeExit).String(), Maker: p.Maker,
			LatencyMS: p.LatencyMS, HoldMS: p.HoldMS, ExitReason: p.ExitReason,
			NetBP: p.NetBP, NetUSDT: p.NetUSDT, OrderID: p.OrderID, CloseOrdID: p.CloseOrder,
			Notional: p.Notional, HedgeDiff: p.HedgeDiffUSDT,
		})
	}
	if n, avg, sum, err := s.db.Totals(); err == nil {
		s.Fills, s.AvgNet, s.SumUSDT = n, avg, sum
	}
}

func waitFill(ctx context.Context, c *binance.TradeClient, sym string, id int64, d time.Duration) *binance.TradeOrder {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		sleep(ctx, 50*time.Millisecond)
		o, err := c.GetOrder(ctx, sym, id)
		if err == nil && (o.Executed().GreaterThan(decimal.Zero) || strings.EqualFold(o.Status, "FILLED")) {
			return o
		}
	}
	return nil
}

// settleFees reads the commission actually charged for one order. Binance
// indexes trades with a short lag, so a single query right after the fill often
// returns nothing; retry briefly, then fall back to the theoretical rate so the
// PnL is never silently reported without fees.
func settleFees(ctx context.Context, c *binance.TradeClient, sym string, orderID int64,
	fallbackBP float64, notional decimal.Decimal) (maker bool, fee decimal.Decimal) {
	maker = true
	for i := 0; i < 5; i++ {
		trades, err := c.UserTrades(ctx, sym, orderID, 30)
		if err == nil && len(trades) > 0 {
			for _, t := range trades {
				if !t.Maker {
					maker = false
				}
				fee = fee.Add(t.Commission)
			}
			if fee.IsPositive() {
				return maker, fee
			}
		}
		sleep(ctx, 150*time.Millisecond)
	}
	return maker, notional.Mul(decimal.NewFromFloat(fallbackBP)).Div(decimal.NewFromInt(10000))
}

func closeMarket(ctx context.Context, c *binance.TradeClient, sym string, qty decimal.Decimal, qtyPrec int) (*binance.TradeOrder, error) {
	o, err := c.PlaceOrder(ctx, binance.OrderRequest{
		Symbol: sym, Side: "BUY", Type: "MARKET", Quantity: format(qty, qtyPrec), ReduceOnly: true,
		NewClientOrderID: fmt.Sprintf("close-%s-%d", sym, time.Now().UnixMilli()),
	})
	if err != nil {
		return nil, err
	}
	filled := waitFill(ctx, c, sym, o.OrderID, 3*time.Second)
	if filled == nil {
		return o, fmt.Errorf("lệnh đóng không khớp trong 3s (orderId=%d)", o.OrderID)
	}
	return filled, nil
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
