package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/journal"
)

type Provider interface {
	Snapshot() map[string]any
	RecentCopy(limit int) []journal.ProbeRecord
}

type Server struct {
	srv *http.Server
}

func Start(ctx context.Context, addr string, p Provider) (*Server, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pageHTML))
	})
	mux.HandleFunc("/api/summary", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, p.Snapshot())
	})
	mux.HandleFunc("/api/probes", func(w http.ResponseWriter, r *http.Request) {
		limit := 30
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}
		writeJSON(w, p.RecentCopy(limit))
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("web listen %s: %w", addr, err)
	}
	s := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = s.Serve(ln)
	}()
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.Shutdown(shCtx)
	}()
	return &Server{srv: s}, nil
}

func (s *Server) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

const pageHTML = `<!doctype html>
<html lang="vi">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ArbitrageScalp — Phase B Monitor</title>
<style>
:root{--bg:#0d1117;--panel:#161b22;--line:#30363d;--txt:#e6edf3;--dim:#8b949e;--ok:#3fb950;--warn:#d29922;--bad:#f85149;--accent:#58a6ff}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--txt);font:14px/1.45 "Segoe UI",system-ui,sans-serif}
header{padding:18px 22px;border-bottom:1px solid var(--line);display:flex;justify-content:space-between;align-items:center;gap:16px}
h1{font-size:18px;margin:0;font-weight:600}small{color:var(--dim)}
main{padding:18px 22px;max-width:1200px;margin:0 auto}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin-bottom:18px}
.card{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:12px}
.card .k{color:var(--dim);font-size:12px;margin-bottom:6px}.card .v{font-size:22px;font-weight:600;font-variant-numeric:tabular-nums}
.card .v.ok{color:var(--ok)}.card .v.warn{color:var(--warn)}.card .v.bad{color:var(--bad)}.sub{color:var(--dim);font-size:11px;margin-top:4px}
table{width:100%;border-collapse:collapse;background:var(--panel);border:1px solid var(--line);border-radius:10px;overflow:hidden}
th,td{padding:8px 10px;border-bottom:1px solid var(--line);text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
th:first-child,td:first-child{text-align:left}th{color:var(--dim);font-weight:500;font-size:12px}
tr:last-child td{border-bottom:0}.buy{color:var(--ok)}.sell{color:var(--bad)}
.bar{height:6px;background:var(--line);border-radius:4px;overflow:hidden;margin-top:8px}.bar>i{display:block;height:100%;background:var(--accent);width:0}
footer{color:var(--dim);font-size:12px;padding:12px 22px 30px;max-width:1200px;margin:0 auto}
.err{color:var(--bad);font-size:12px;min-height:18px}
</style>
</head>
<body>
<header><div><h1>ArbitrageScalp — Phase B Monitor</h1><small id="sub">đang tải…</small></div><div><small id="clock"></small></div></header>
<main>
<div class="grid">
  <div class="card"><div class="k">Probe đã đặt</div><div class="v" id="started">0</div><div class="bar"><i id="bar"></i></div></div>
  <div class="card"><div class="k">Probe hoàn tất</div><div class="v" id="done">0</div></div>
  <div class="card"><div class="k">Fills</div><div class="v ok" id="fills">0</div></div>
  <div class="card"><div class="k">Fill rate (fills / đã đặt)</div><div class="v" id="fillrate">0%</div><div class="sub" id="filldetail">0 / 0</div></div>
  <div class="card"><div class="k">Markout@10s TB (fills đã đủ 60s)</div><div class="v" id="markout">—</div><div class="sub" id="lastmo"></div></div>
  <div class="card"><div class="k">Lỗi</div><div class="v" id="errors">0</div></div>
  <div class="card"><div class="k">Chi phí luỹ kế</div><div class="v" id="cost">$0.0000</div><div class="k" id="costdetail" style="margin-top:6px"></div></div>
  <div class="card"><div class="k">Chi phí / probe</div><div class="v" id="costprobe">$0.0000</div></div>
</div>
<div class="err" id="lasterr"></div>
<table><thead><tr><th>Probe</th><th>Phía</th><th>Giá đặt</th><th>Fill</th><th>Mid@10s</th><th>Markout bp</th><th>Phí $</th><th>Trượt $</th><th>Cost $</th><th>Trạng thái</th></tr></thead><tbody id="rows"><tr><td colspan="10" style="text-align:center;color:#8b949e">chưa có dữ liệu</td></tr></tbody></table>
</main>
<footer>Fills = số probe maker khớp; mỗi fill tạo 2 trade (mua maker + bán market đóng). Bảng chỉ hiện probe đã đủ 60s, nên số fills có thể cao hơn số dòng FILL. Làm mới mỗi 2 giây.</footer>
<script>
const $=id=>document.getElementById(id);
const fmt=(x,n=2)=>(x===null||x===undefined||isNaN(x))?'—':Number(x).toFixed(n);
async function tick(){
  try{
    const s=await (await fetch('/api/summary',{cache:'no-store'})).json();
    $('sub').textContent=(s.symbol||'')+' · '+(s.mode||'')+' · '+(s.dry_run?'DRY-RUN':'THẬT')+' · z='+fmt(s.signal_z,2)+' · frac='+(s.price_random?'random':fmt(s.price_fraction,2))+' · '+(s.run_id||'');
    $('started').textContent=s.probes_started??0; $('done').textContent=s.probes_done??0;
    $('fills').textContent=s.fills??0; $('fillrate').textContent=fmt(s.fill_rate_pct,1)+'%';
    $('filldetail').textContent=(s.fills??0)+' / '+(s.probes_started??0)+' đã đặt · '+(s.fills_done??0)+' đã đủ 60s';
    const mo=Number(s.avg_markout_10s_bp_recent||0); $('markout').textContent=(s.recent_fills?fmt(mo,2):'—');
    $('lastmo').textContent=s.latest_markout_probe?('probe cuối: '+fmt(s.latest_markout_10s_bp,2)+' bp'):'';
    $('markout').className='v '+(mo>=0?'ok':'bad');
    $('errors').textContent=s.errors??0; $('errors').className='v '+(s.errors?'bad':'');
    $('lasterr').textContent=s.last_error?('Lỗi gần nhất: '+s.last_error):'';
    $('cost').textContent='$'+fmt(s.total_cost_usdt,4);
    $('costdetail').textContent='phí $'+fmt(s.total_fee_usdt,4)+' · trượt $'+fmt(s.total_slippage_usdt,4);
    $('costprobe').textContent='$'+fmt(s.cost_per_probe_usdt,4);
    const pct=s.probes_started?Math.min(100,s.probes_done/s.probes_started*100):0; $('bar').style.width=pct+'%';
    const rows=await (await fetch('/api/probes?limit=30',{cache:'no-store'})).json();
    if(rows&&rows.length){
      $('rows').innerHTML=rows.slice().reverse().map(p=>{
        const side=p.side==='BUY'?'<span class="buy">BUY</span>':'<span class="sell">SELL</span>';
        const mid=p.mid_t10s??null, fill=p.p_fill??null;
        let mo='—';
        if(p.t_fill&&mid&&fill){const sg=p.side==='BUY'?1:-1;mo=fmt(sg*(Number(mid)-Number(fill))/Number(fill)*10000,2)}
        const fee=Number(p.fee_paid||0), slip=Number(p.slippage_cost_usdt||0), cost=fee+slip;
        const st=p.t_fill?'FILL':(p.t_cancel?'CANCEL':(p.dry_run?'DRY':'—'));
        return '<tr><td>'+p.probe_id.split('-').pop()+'</td><td>'+side+'</td><td>'+fmt(p.p_limit,4)+'</td><td>'+fmt(fill,4)+'</td><td>'+fmt(mid,4)+'</td><td>'+mo+'</td><td>'+fmt(fee,4)+'</td><td>'+fmt(slip,4)+'</td><td>'+fmt(cost,4)+'</td><td>'+st+'</td></tr>';
      }).join('');
    }
  }catch(e){$('lasterr').textContent='Không đọc được /api: '+e}
  $('clock').textContent=new Date().toLocaleTimeString('vi-VN');
}
tick(); setInterval(tick,2000);
</script>
</body></html>`
