package main

import (
	"context"
	"encoding/json"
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
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
	sigpkg "github.com/Nguyen15idhue/ArbitrageScalp/internal/signal"
	"github.com/shopspring/decimal"
)

type symStat struct {
	Symbol     string  `json:"symbol"`
	Z          float64 `json:"z"`
	ZMS        int64   `json:"z_ms"`
	Attempts   int     `json:"attempts"`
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
}

func newStats(symbols []string) *stats {
	s := &stats{start: time.Now(), syms: map[string]*symStat{}}
	for _, x := range symbols {
		s.syms[x] = &symStat{Symbol: x}
	}
	return s
}

func (s *stats) setZ(sym string, z float64) {
	s.mu.Lock()
	if v, ok := s.syms[sym]; ok {
		v.Z = z
		v.ZMS = time.Now().UnixMilli()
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
	var attempts, fills, active, zge int
	var sum10, sum60 float64
	for _, v := range s.syms {
		syms = append(syms, *v)
		attempts += v.Attempts
		fills += v.Fills
		if v.Active {
			active++
		}
		if v.Z >= 3 {
			zge++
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
			"symbols": len(s.syms), "z_ge3": zge, "attempts": attempts, "fills": fills,
			"fill_rate": fillRate, "active": active, "avg_markout10": avg10, "avg_markout60": avg60,
			"uptime_s": int(time.Since(s.start).Seconds()),
		},
		"symbols": syms,
		"fills":   fl,
	}
}

func main() {
	symbolsFlag := flag.String("symbols", "ENAUSDT,HYPEUSDT,SEIUSDT,ORDIUSDT,PUMPUSDT,ADAUSDT,SUIUSDT,APTUSDT,ARBUSDT,OPUSDT", "danh sách coin")
	sizeFlag := flag.String("size", "5", "notional mỗi lệnh")
	perSym := flag.Int("per-symbol", 5, "số fill tối đa mỗi coin")
	minutes := flag.Int("minutes", 480, "thời gian chạy")
	listen := flag.String("listen", ":8080", "web duy nhất")
	maxActive := flag.Int("max-active", 3, "số vị thế đồng thời tối đa")
	flag.Parse()

	var symbols []string
	for _, s := range strings.Split(*symbolsFlag, ",") {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" {
			symbols = append(symbols, s)
		}
	}
	cfg, err := config.Load(".env")
	if err != nil {
		fail("config: " + err.Error())
	}
	cfg.Mode = "perp-scan"
	sz, _ := decimal.NewFromString(*sizeFlag)
	if sz.LessThan(decimal.NewFromInt(5)) {
		fail("size >= 5")
	}
	btc := binance.NewTradeClient(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceSecret, cfg.BinanceRecvWindow)
	off, err := btc.SyncClock(context.Background())
	if err != nil {
		fail("binance clock: " + err.Error())
	}
	mc := mexc.NewClient(cfg.MEXCBaseURL, cfg.MEXCAPIKey, cfg.MEXCSecret, cfg.MEXCRecvWindow)
	bc := binance.NewClient("https://fapi.binance.com")

	ctx, stop := osSignal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *minutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*minutes)*time.Minute)
		defer cancel()
	}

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
	st := newStats(symbols)
	sem := make(chan struct{}, *maxActive)

	go func() {
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
		})
		mux.HandleFunc("/api/summary", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(st.snapshot())
		})
		srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		fmt.Println("Dashboard:", "http://localhost"+*listen)
		_ = srv.ListenAndServe()
	}()

	fmt.Printf("Perp scan | coins=%d | size=%s | maxActive=%d | perSymbol=%d | clock=%+dms\n",
		len(symbols), sz, *maxActive, *perSym, off)
	for _, sym := range symbols {
		go worker(ctx, btc, mc, bc, run, st, sem, info[sym], sym, sz, *perSym)
	}
	<-ctx.Done()
	fmt.Println("Kết thúc.")
}

func worker(ctx context.Context, btc *binance.TradeClient, mc *mexc.Client, bc *binance.Client,
	run *journal.Run, st *stats, sem chan struct{}, si *binance.SymbolInfo, sym string,
	size decimal.Decimal, maxFills int) {

	if si == nil {
		st.error(sym, "không có exchangeInfo")
		return
	}
	step := decimal.NewFromInt(1)
	minNotional := decimal.NewFromInt(5)
	for _, f := range si.Filters {
		switch f.FilterType {
		case "LOT_SIZE":
			step, _ = decimal.NewFromString(f.StepSize)
		case "MIN_NOTIONAL":
			minNotional, _ = decimal.NewFromString(f.Notional)
		}
	}
	_ = btc.SetLeverage(ctx, sym, 1)
	sig, err := sigpkg.New(ctx, mc, bc, sym)
	if err != nil {
		st.error(sym, "signal: "+err.Error())
		return
	}
	fills := 0
	var lastFillMS int64
	for ctx.Err() == nil && fills < maxFills {
		z, err := sig.Z(ctx)
		if err != nil {
			st.error(sym, err.Error())
			time.Sleep(2 * time.Second)
			continue
		}
		st.setZ(sym, z)
		if z < 3 || time.Now().UnixMilli()-lastFillMS < 15*60*1000 {
			time.Sleep(2 * time.Second)
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		st.attempt(sym)
		st.active(sym, true)
		book, err := btc.BookTicker(ctx, sym)
		if err != nil {
			st.error(sym, err.Error())
			st.active(sym, false)
			<-sem
			time.Sleep(time.Second)
			continue
		}
		price := book.AskPrice
		qty := ceilStep(size.Div(price), step)
		if qty.Mul(price).LessThan(minNotional) {
			qty = ceilStep(minNotional.Div(price), step)
		}
		o, err := btc.PlaceOrder(ctx, binance.OrderRequest{
			Symbol: sym, Side: "SELL", Type: "LIMIT", TimeInForce: "GTX",
			Quantity: format(qty, si.QuantityPrecision), Price: format(price, priceDec(si)),
			NewClientOrderID: fmt.Sprintf("%s-%d", sym, time.Now().UnixMilli()),
		})
		if err != nil {
			st.error(sym, err.Error())
			st.active(sym, false)
			<-sem
			time.Sleep(2 * time.Second)
			continue
		}
		tPlace := time.Now().UnixMilli()
		fill := waitFill(ctx, btc, sym, o.OrderID, 2*time.Second)
		if fill == nil || fill.Executed().IsZero() {
			_, _ = btc.CancelOrder(ctx, sym, o.OrderID)
			st.active(sym, false)
			<-sem
			time.Sleep(2 * time.Second)
			continue
		}
		tFill := time.Now().UnixMilli()
		maker := true
		fee := decimal.Zero
		trades, uerr := btc.UserTrades(ctx, sym, o.OrderID, 20)
		if uerr == nil {
			for _, t := range trades {
				if !t.Maker {
					maker = false
				}
				fee = fee.Add(t.Commission)
			}
		}
		if !maker {
			_ = closeMarket(ctx, btc, sym, fill.Executed(), si.QuantityPrecision)
			st.error(sym, "ENTRY TAKER — kill")
			st.active(sym, false)
			<-sem
			return
		}
		mid10, mid60 := decimal.Zero, decimal.Zero
		time.Sleep(10 * time.Second)
		if b, e := btc.BookTicker(ctx, sym); e == nil {
			mid10 = b.BidPrice.Add(b.AskPrice).Div(decimal.NewFromInt(2))
		}
		time.Sleep(50 * time.Second)
		if b, e := btc.BookTicker(ctx, sym); e == nil {
			mid60 = b.BidPrice.Add(b.AskPrice).Div(decimal.NewFromInt(2))
		}
		tClose := time.Now().UnixMilli()
		closePrice := decimal.Zero
		if b, e := btc.BookTicker(ctx, sym); e == nil {
			closePrice = b.BidPrice
		}
		if err := closeMarket(ctx, btc, sym, fill.Executed(), si.QuantityPrecision); err != nil {
			st.error(sym, "close: "+err.Error())
		}
		pf, _ := decimal.NewFromString(fill.AvgPrice)
		if pf.IsZero() {
			pf = price
		}
		m10, _ := mid10.Float64()
		m60, _ := mid60.Float64()
		pfF, _ := pf.Float64()
		mo10, mo60 := 0.0, 0.0
		if pfF > 0 && m10 > 0 {
			mo10 = (pfF - m10) / pfF * 10000
		}
		if pfF > 0 && m60 > 0 {
			mo60 = (pfF - m60) / pfF * 10000
		}
		rec := journal.ProbeRecord{
			ProbeID: fmt.Sprintf("%s-%06d", run.ID, fills), Coin: sym, Venue: "Binance",
			Side: "SELL", Mode: "perp-scan", TPlace: tPlace, PLimit: price, Size: size,
			TFill: tFill, PFill: pf, QtyFill: fill.Executed(), MidT0: &price,
			MidT10s: &mid10, MidT60s: &mid60, TClose: tClose, PClose: closePrice, FeePaid: fee,
			BookAtPlace: journal.BookSnapshot{Bid: book.BidPrice, Ask: book.AskPrice,
				Mid: book.BidPrice.Add(book.AskPrice).Div(decimal.NewFromInt(2))},
		}
		_ = run.AppendProbe(rec)
		st.fill(sym, fillRow{Time: tFill, Symbol: sym, Z: z, PFill: pf.String(),
			Qty: fill.ExecutedQty, TTFms: tFill - tPlace, Markout10: mo10, Markout60: mo60,
			Fee: fee.String(), Maker: maker})
		fills++
		lastFillMS = tFill
		st.active(sym, false)
		<-sem
		time.Sleep(2 * time.Second)
	}
}

func waitFill(ctx context.Context, c *binance.TradeClient, sym string, id int64, d time.Duration) *binance.TradeOrder {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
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

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "DỪNG: "+msg)
	os.Exit(1)
}

const page = `<!doctype html><html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Phase 0.5 — Perp Maker Dashboard</title>
<style>:root{--bg:#0d1117;--p:#161b22;--l:#30363d;--t:#e6edf3;--d:#8b949e;--ok:#3fb950;--bad:#f85149;--w:#d29922;--b:#58a6ff}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--t);font:14px/1.45 "Segoe UI",system-ui,sans-serif}
header{padding:16px 22px;border-bottom:1px solid var(--l);display:flex;justify-content:space-between;align-items:center}
h1{font-size:18px;margin:0}h2{font-size:14px;margin:22px 0 8px;color:#c9d1d9}small{color:var(--d)}
main{padding:18px 22px;max-width:1300px;margin:auto}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px}
.card{background:var(--p);border:1px solid var(--l);border-radius:9px;padding:10px}.k{color:var(--d);font-size:12px}.v{font-size:20px;font-weight:600;font-variant-numeric:tabular-nums}
table{width:100%;border-collapse:collapse;background:var(--p);border:1px solid var(--l);border-radius:9px;overflow:hidden}
th,td{padding:7px 9px;border-bottom:1px solid var(--l);text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}th:first-child,td:first-child{text-align:left}
th{color:var(--d);font-size:12px;font-weight:500}tr:last-child td{border-bottom:0}.ok{color:var(--ok)}.bad{color:var(--bad)}.w{color:var(--w)}.b{color:var(--b)}
.err{color:var(--bad);font-size:12px;margin-top:10px}footer{color:var(--d);font-size:12px;padding:12px 22px 30px;max-width:1300px;margin:auto}
</style></head><body><header><div><h1>Phase 0.5 — Perp Maker Dashboard</h1><small id="sub">đang tải…</small></div><small id="clock"></small></header>
<main>
<div class="grid" id="cards"></div>
<h2>Tín hiệu theo coin</h2>
<table><thead><tr><th>Coin</th><th>z</th><th>Age</th><th>Attempts</th><th>Fills</th><th>Markout@10s</th><th>Markout@60s</th><th>TTF</th><th>Trạng thái</th></tr></thead><tbody id="syms"><tr><td colspan="9" style="text-align:center;color:#8b949e">đang tải</td></tr></tbody></table>
<h2>Fills gần đây</h2>
<table><thead><tr><th>Thời gian</th><th>Coin</th><th>z</th><th>Giá khớp</th><th>Qty</th><th>TTF</th><th>Markout@10s</th><th>Markout@60s</th><th>Fee</th><th>Maker</th></tr></thead><tbody id="fills"><tr><td colspan="10" style="text-align:center;color:#8b949e">chưa có fill</td></tr></tbody></table>
<div class="err" id="err"></div>
</main><footer>1 process · 1 port · Phase 0.5 perp-only · chỉ vào z≥3 · size $5 · tối đa 3 vị thế · đóng sau 60s. Làm mới 2s.</footer>
<script>
const $=id=>document.getElementById(id);const fmt=(x,n=2)=>(x===null||x===undefined||isNaN(x))?'—':Number(x).toFixed(n);
const ttf=ms=>ms?(ms/1000).toFixed(1)+'s':'—';
async function tick(){try{const d=await(await fetch('/api/summary',{cache:'no-store'})).json();const o=d.overview;
$('sub').textContent=o.symbols+' coin · uptime '+Math.floor(o.uptime_s/60)+'m';
$('cards').innerHTML=[['z≥3',o.z_ge3],['Attempts',o.attempts],['Fills',o.fills],['Fill rate',fmt(o.fill_rate,1)+'%'],['Active',o.active],['Markout TB@10s',fmt(o.avg_markout10)],['Markout TB@60s',fmt(o.avg_markout60)]].map(([k,v])=>'<div class="card"><div class="k">'+k+'</div><div class="v">'+v+'</div></div>').join('');
$('syms').innerHTML=(d.symbols||[]).map(s=>{const zc=s.z>=3?'ok':(s.z>0?'w':'');const status=s.active?'ACTIVE':(s.z>=3?'ZONE':'WAIT');return '<tr><td>'+s.symbol+'</td><td class="'+zc+'">'+fmt(s.z)+'</td><td>'+ttf(Date.now()-s.z_ms)+'</td><td>'+s.attempts+'</td><td>'+s.fills+'</td><td>'+fmt(s.markout10)+'</td><td>'+fmt(s.markout60)+'</td><td>'+ttf(s.ttf_ms)+'</td><td>'+status+'</td></tr>'}).join('')||'<tr><td colspan="9">—</td></tr>';
$('fills').innerHTML=(d.fills||[]).map(f=>'<tr><td>'+new Date(f.time).toLocaleTimeString('vi-VN')+'</td><td>'+f.symbol+'</td><td>'+fmt(f.z)+'</td><td>'+f.p_fill+'</td><td>'+f.qty+'</td><td>'+ttf(f.ttf_ms)+'</td><td class="'+(f.markout10>=0?'ok':'bad')+'">'+fmt(f.markout10)+'</td><td class="'+(f.markout60>=0?'ok':'bad')+'">'+fmt(f.markout60)+'</td><td>'+f.fee+'</td><td>'+(f.maker?'✓':'✗')+'</td></tr>').join('')||'<tr><td colspan="10" style="text-align:center;color:#8b949e">chưa có fill</td></tr>';
$('err').textContent=(d.symbols||[]).filter(s=>s.last_error).map(s=>s.symbol+': '+s.last_error).join(' | ');
}catch(e){$('err').textContent='Lỗi dashboard: '+e}
$('clock').textContent=new Date().toLocaleTimeString('vi-VN')}
tick();setInterval(tick,2000);
</script></body></html>`
