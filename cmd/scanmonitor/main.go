package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type target struct {
	Port   int
	Symbol string
}

type row struct {
	Port      int     `json:"port"`
	Symbol    string  `json:"symbol"`
	Z         float64 `json:"signal_z"`
	Attempts  int     `json:"probes_started"`
	Fills     int     `json:"fills"`
	Errors    int     `json:"errors"`
	LastError string  `json:"last_error"`
	Markout10 float64 `json:"latest_markout_10s_bp"`
	RunID     string  `json:"run_id"`
	Up        bool    `json:"up"`
}

var (
	targets []target
	mu      sync.Mutex
	cache   []row
	cacheAt time.Time
)

func main() {
	listen := flag.String("listen", ":8080", "địa chỉ web tổng")
	spec := flag.String("targets", "", "danh sách port:symbol, cách nhau bằng phẩy")
	flag.Parse()
	for _, s := range strings.Split(*spec, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, sym, ok := strings.Cut(s, ":")
		if !ok {
			continue
		}
		port, err := strconv.Atoi(p)
		if err != nil {
			continue
		}
		targets = append(targets, target{Port: port, Symbol: strings.ToUpper(sym)})
	}
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "thiếu --targets")
		os.Exit(2)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", htmlHandler)
	mux.HandleFunc("/api/summary", apiHandler)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = srv.ListenAndServe()
	}()
	fmt.Printf("Monitor tổng: http://localhost%s (%d coin)\n", *listen, len(targets))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	sh, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sh)
}

func fetchAll() []row {
	mu.Lock()
	defer mu.Unlock()
	if time.Since(cacheAt) < 1500*time.Millisecond && len(cache) > 0 {
		return cache
	}
	out := make([]row, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(i int, t target) {
			defer wg.Done()
			r := row{Port: t.Port, Symbol: t.Symbol}
			client := http.Client{Timeout: 2 * time.Second}
			resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/summary", t.Port))
			if err == nil {
				defer resp.Body.Close()
				var s struct {
					RunID     string  `json:"run_id"`
					Z         float64 `json:"signal_z"`
					Attempts  int     `json:"probes_started"`
					Fills     int     `json:"fills"`
					Errors    int     `json:"errors"`
					LastError string  `json:"last_error"`
					Markout   float64 `json:"latest_markout_10s_bp"`
				}
				if json.NewDecoder(resp.Body).Decode(&s) == nil {
					r.Up = true
					r.RunID = s.RunID
					r.Z = s.Z
					r.Attempts = s.Attempts
					r.Fills = s.Fills
					r.Errors = s.Errors
					r.LastError = s.LastError
					r.Markout10 = s.Markout
				}
			}
			out[i] = r
		}(i, t)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	cache, cacheAt = out, time.Now()
	return out
}

func apiHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(fetchAll())
}

func htmlHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

const page = `<!doctype html><html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Phase 0.5 — Perp Maker Markout</title>
<style>:root{--bg:#0d1117;--p:#161b22;--l:#30363d;--t:#e6edf3;--d:#8b949e;--ok:#3fb950;--bad:#f85149;--w:#d29922}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--t);font:14px/1.45 "Segoe UI",system-ui,sans-serif}
header{padding:16px 22px;border-bottom:1px solid var(--l);display:flex;justify-content:space-between;align-items:center}
h1{font-size:18px;margin:0}small{color:var(--d)}main{padding:18px 22px;max-width:1100px;margin:auto}
table{width:100%;border-collapse:collapse;background:var(--p);border:1px solid var(--l);border-radius:10px;overflow:hidden}
th,td{padding:8px 10px;border-bottom:1px solid var(--l);text-align:right;font-variant-numeric:tabular-nums}th:first-child,td:first-child{text-align:left}
th{color:var(--d);font-size:12px;font-weight:500}tr:last-child td{border-bottom:0}.ok{color:var(--ok)}.bad{color:var(--bad)}.w{color:var(--w)}
.err{color:var(--bad);font-size:12px;margin-top:10px}footer{color:var(--d);font-size:12px;padding:12px 22px 30px;max-width:1100px;margin:auto}
</style></head><body><header><div><h1>Phase 0.5 — Perp Maker Markout</h1><small id="sum">đang tải…</small></div><small id="clock"></small></header>
<main><table><thead><tr><th>Coin</th><th>Port</th><th>z</th><th>GTX attempts</th><th>Fills</th><th>Markout@10s</th><th>Lỗi</th><th>Trạng thái</th></tr></thead><tbody id="rows"><tr><td colspan="8" style="text-align:center;color:#8b949e">đang tải</td></tr></tbody></table><div class="err" id="lasterr"></div></main>
<footer>Mỗi coin một runner Phase 0.5; chỉ vào khi z≥3; size $5; đóng perp sau 60s. Dữ liệu làm mới 2s.</footer>
<script>
const $=id=>document.getElementById(id); const fmt=(x,n=2)=>(x===null||x===undefined||isNaN(x))?'—':Number(x).toFixed(n);
async function tick(){try{const a=await(await fetch('/api/summary',{cache:'no-store'})).json();
let up=0,fills=0; $('rows').innerHTML=a.map(r=>{if(r.up)up++;fills+=r.fills||0;
const zc=r.z>=3?'ok':(r.z>0?'w':'');
const mo=r.markout10?fmt(r.markout10):'—';
return '<tr><td>'+r.symbol+'</td><td>'+r.port+'</td><td class="'+zc+'">'+fmt(r.z)+'</td><td>'+(r.attempts||0)+'</td><td>'+r.fills+'</td><td>'+mo+'</td><td>'+(r.errors||0)+'</td><td>'+(r.up?'up':'DOWN')+'</td></tr>'}).join('');
$('sum').textContent=up+'/'+a.length+' runner sống · '+fills+' fills';
$('lasterr').textContent=a.filter(r=>r.last_error).map(r=>r.symbol+': '+r.last_error).join(' | ');
}catch(e){$('lasterr').textContent='Lỗi đọc monitor: '+e}
$('clock').textContent=new Date().toLocaleTimeString('vi-VN')}
tick();setInterval(tick,2000);
</script></body></html>`
