package main

// page is the single dashboard served on the single listening port.
const page = `<!doctype html><html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Phase 0.5 — Perp Maker Dashboard</title>
<style>:root{--bg:#0d1117;--p:#161b22;--l:#30363d;--t:#e6edf3;--d:#8b949e;--ok:#3fb950;--bad:#f85149;--w:#d29922;--b:#58a6ff}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--t);font:14px/1.45 "Segoe UI",system-ui,sans-serif}
header{padding:16px 22px;border-bottom:1px solid var(--l);display:flex;justify-content:space-between;align-items:center;gap:12px}
h1{font-size:18px;margin:0}h2{font-size:14px;margin:22px 0 8px;color:#c9d1d9}small{color:var(--d)}
main{padding:18px 22px;max-width:1400px;margin:auto}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px}
.card{background:var(--p);border:1px solid var(--l);border-radius:9px;padding:10px}.k{color:var(--d);font-size:12px}.v{font-size:20px;font-weight:600;font-variant-numeric:tabular-nums}
.feed{display:flex;flex-wrap:wrap;gap:14px;align-items:center;background:var(--p);border:1px solid var(--l);border-radius:9px;padding:10px 12px;margin-top:14px;font-size:13px}
.pill{border:1px solid var(--l);border-radius:999px;padding:2px 9px;font-size:12px}
table{width:100%;border-collapse:collapse;background:var(--p);border:1px solid var(--l);border-radius:9px;overflow:hidden}
th,td{padding:7px 9px;border-bottom:1px solid var(--l);text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}th:first-child,td:first-child{text-align:left}
th{color:var(--d);font-size:12px;font-weight:500}tr:last-child td{border-bottom:0}.ok{color:var(--ok)}.bad{color:var(--bad)}.w{color:var(--w)}.b{color:var(--b)}.d{color:var(--d)}
.err{color:var(--bad);font-size:12px;margin-top:10px;word-break:break-word}footer{color:var(--d);font-size:12px;padding:12px 22px 30px;max-width:1400px;margin:auto}
</style></head><body><header><div><h1>Phase 0.5 — Perp Maker Dashboard</h1><small id="sub">đang tải…</small></div><small id="clock"></small></header>
<main>
<div class="grid" id="cards"></div>
<div class="feed" id="feed">đang kiểm tra feed…</div>
<div class="feed" style="margin-top:8px"><span id="gate" class="d">Gate: …</span></div>
<h2>Tín hiệu theo coin</h2>
<table><thead><tr><th>Coin</th><th>z</th><th>Age</th><th>Spot mid</th><th>Perp mid</th><th>Basis (bp)</th><th>Disloc (bp)</th><th>In zone</th><th>Attempts</th><th>Fills</th><th>Markout@10s</th><th>Markout@60s</th><th>TTF</th><th>Trạng thái</th></tr></thead><tbody id="syms"><tr><td colspan="14" class="d" style="text-align:center">đang tải</td></tr></tbody></table>
<h2>Fills gần đây</h2>
<table><thead><tr><th>Thời gian</th><th>Coin</th><th>z</th><th>Disloc</th><th>Giá khớp</th><th>Lat</th><th>TTF</th><th>Hold</th><th>Net bp</th><th>Net $</th><th>Hedged bp</th><th>MFE</th><th>MAE</th><th>MO@10s</th><th>MO@60s</th><th>Fee</th><th>Exit</th><th>Maker</th></tr></thead><tbody id="fills"><tr><td colspan="18" class="d" style="text-align:center">chưa có fill</td></tr></tbody></table>
<h2>Vị thế đang mở</h2>
<table><thead><tr><th>Coin</th><th>Giá vào</th><th>Disloc lúc vào</th><th>Disloc hiện tại</th><th>Đã giữ</th><th>Order ID</th></tr></thead><tbody id="pos"><tr><td colspan="6" class="d" style="text-align:center">không có vị thế</td></tr></tbody></table>
<h2>Thác nước PnL (20 cặp gần nhất)</h2>
<table><thead><tr><th>Thành phần</th><th>bp</th><th>Giải thích</th></tr></thead><tbody id="wf"><tr><td colspan="3" class="d" style="text-align:center">chưa có cặp hedged</td></tr></tbody></table>
<div class="err" id="err"></div>
<div class="d" id="quiet"></div>
</main><footer>1 process · 1 port · <b>Phase 0.5 chỉ đặt lệnh trên Binance USDⓈ-M perp; MEXC không có lệnh nào (hedge spot chỉ ở Phase 2)</b> · giá qua WebSocket, không poll REST · vào khi 2≤z≤6 và disloc≥30bp · size $5 · tối đa 6 vị thế · thoát khi disloc còn 30% hoặc lỗ 25bp hoặc 60s. Làm mới 2s.</footer>
<script>
const $=id=>document.getElementById(id);
const fmt=(x,n=2)=>(x===null||x===undefined||isNaN(x))?'—':Number(x).toFixed(n);
const ttf=ms=>ms?(ms/1000).toFixed(1)+'s':'—';
const age=ms=>(ms===null||ms===undefined||ms<0)?'—':(ms<1000?ms+'ms':(ms/1000).toFixed(1)+'s');
const mcell=(mid,a,sp)=>(mid?fmt(mid,6):'—')+'<div class="d" style="font-size:10px">'+age(a)+(sp===undefined?'':' · '+fmt(sp,1)+'bp')+'</div>';
function card(k,v,cls){return '<div class="card"><div class="k">'+k+'</div><div class="v '+(cls||'')+'">'+v+'</div></div>'}
async function tick(){try{
const d=await(await fetch('/api/summary',{cache:'no-store'})).json();const o=d.overview,f=d.feed||{};
$('sub').textContent=o.symbols+' coin · uptime '+Math.floor(o.uptime_s/60)+'m · lũy kế '+o.lifetime_fills+' fill · TB '+fmt(o.lifetime_avg_net_bp)+' bp · '+fmt(o.lifetime_net_usdt,3)+' USDT';
$('cards').innerHTML=[
 card('z trong khoảng',o.z_in_zone,o.z_in_zone>0?'ok':''),
 card('Attempts',o.attempts),
 card('Fills',o.fills),
 card('Fill rate',fmt(o.fill_rate,1)+'%'),
 card('Active',o.active,o.active>0?'w':''),
 card('Markout TB@10s',fmt(o.avg_markout10),o.avg_markout10>=0?'ok':'bad'),
 card('Markout TB@60s',fmt(o.avg_markout60),o.avg_markout60>=0?'ok':'bad'),
 card('Net TB',fmt(o.avg_net_bp)+' bp',o.avg_net_bp>=0?'ok':'bad')
].join('');
const g=o.gate||{};
$('gate').textContent='Gate: '+fmt(g.min_z,1)+' ≤ z ≤ '+fmt(g.max_z,1)+' · disloc ≥ '+fmt(g.min_disloc_bp,0)+'bp · cooldown '+Math.round((g.cooldown_s||0)/60)+'m · tối đa '+g.max_active+' vị thế';
const sAge=f.spot_last_age_ms,pAge=f.perp_last_age_ms;
const bad1=x=>x<0||x>5000;
const mh=d.mexc_rest||{};
const mOk=mh.ok===true;
$('feed').innerHTML='<span class="pill '+((!bad1(sAge))?'ok':'bad')+'">MEXC spot WS: '+(bad1(sAge)?'mất dữ liệu':'ok')+' · age '+age(sAge)+'</span>'+
 '<span class="pill '+((!bad1(pAge))?'ok':'bad')+'">Binance perp WS: '+(bad1(pAge)?'mất dữ liệu':'ok')+' · age '+age(pAge)+'</span>'+
 '<span class="pill '+(mOk?'ok':'bad')+'">MEXC REST: '+(mOk?'ok '+fmt(mh.latency_ms,0)+'ms':(mh.http?('http '+mh.http):'lỗi'))+'</span>'+
 '<span class="d">updates spot='+(f.spot_updates||0)+' perp='+(f.perp_updates||0)+'</span>';
$('syms').innerHTML=(d.symbols||[]).map(s=>{
 const inZ=s.z>=g.min_z&&s.z<=g.max_z;
 const zc=inZ?'ok':(s.z>0?'w':'');
 const status=s.active?'<span class="b">ACTIVE</span>':(inZ?(s.disloc_bp>=g.min_disloc_bp?'<span class="ok">ZONE</span>':'<span class="w">Z·LOWbp</span>'):'<span class="d">WAIT</span>');
 return '<tr><td>'+s.symbol+'</td><td class="'+zc+'">'+fmt(s.z)+'</td><td class="d">'+age(Date.now()-s.z_ms)+'</td><td>'+mcell(s.spot_mid,s.spot_age_ms,s.spot_spread_bp)+'</td><td>'+mcell(s.perp_mid,s.perp_age_ms,s.perp_spread_bp)+'</td><td>'+fmt(s.basis_bp)+'</td><td class="'+(s.disloc_bp>=0?'ok':'bad')+'">'+fmt(s.disloc_bp)+'</td><td class="d">'+(s.in_zone||0)+'</td><td>'+s.attempts+'</td><td>'+s.fills+'</td><td class="'+(s.markout10>=0?'ok':'bad')+'">'+fmt(s.markout10)+'</td><td class="'+(s.markout60>=0?'ok':'bad')+'">'+fmt(s.markout60)+'</td><td>'+ttf(s.ttf_ms)+'</td><td>'+status+'</td></tr>'
}).join('')||'<tr><td colspan="14" class="d">—</td></tr>';
$('fills').innerHTML=(d.fills||[]).map(f=>'<tr><td>'+new Date(f.time).toLocaleTimeString('vi-VN')+'</td><td>'+f.symbol+'</td><td>'+fmt(f.z)+'</td><td>'+fmt(f.disloc_bp)+'</td><td>'+f.p_fill+'</td><td class="d">'+(f.latency_ms||0)+'ms</td><td>'+ttf(f.ttf_ms)+'</td><td>'+ttf(f.hold_ms)+'</td><td class="'+(f.net_bp>=0?'ok':'bad')+'">'+fmt(f.net_bp)+'</td><td class="'+(f.net_bp>=0?'ok':'bad')+'">'+fmt(f.net_usdt,4)+'</td><td class="'+(f.hedged_gross_bp>=0?'ok':'bad')+'">'+fmt(f.hedged_gross_bp)+'</td><td class="ok">'+fmt(f.mfe_bp)+'</td><td class="bad">'+fmt(f.mae_bp)+'</td><td class="'+(f.markout10>=0?'ok':'bad')+'">'+fmt(f.markout10)+'</td><td class="'+(f.markout60>=0?'ok':'bad')+'">'+fmt(f.markout60)+'</td><td class="d">'+fmt(f.fee,4)+'</td><td class="d">'+(f.exit_reason||'—')+'</td><td>'+(f.maker?'✓':'✗')+'</td></tr>').join('')||'<tr><td colspan="18" class="d" style="text-align:center">chưa có fill</td></tr>';
$('pos').innerHTML=(d.positions||[]).map(p=>'<tr><td>'+p.symbol+'</td><td>'+p.entry_px+'</td><td>'+fmt(p.entry_disloc_bp)+'</td><td class="'+((p.now_disloc_bp)<=(p.entry_disloc_bp*0.3)?'ok':'w')+'">'+fmt(p.now_disloc_bp)+'</td><td>'+ttf(Date.now()-p.entry_ms)+'</td><td class="d">'+p.order_id+'</td></tr>').join('')||'<tr><td colspan="6" class="d" style="text-align:center">không có vị thế</td></tr>';
const w=d.overview.waterfall||{};
if(w.n>0){
 $('wf').innerHTML=[
  ['Basis hội tụ (gộp)',w.basis_capture_bp,'ok','disloc vào − disloc ra'],
  ['Phí 4 chân',-w.fee_bp,'bad','maker perp + taker spot + phí ra'],
  ['Trượt giá spot',-w.spot_slip_bp,'bad','mua ask, bán bid'],
  ['Leg risk',-w.leg_risk_bp,'bad','lệch do vào 2 chân lệch thời điểm'],
  ['<b>Net</b>',w.net_bp,w.net_bp>=0?'ok':'bad',fmt(w.net_usdt,4)+' USDT trên '+w.n+' cặp']
 ].map(([k,v,cls,note])=>'<tr><td>'+k+'</td><td class="'+cls+'">'+fmt(v)+'</td><td class="d">'+note+'</td></tr>').join('');
}else{$('wf').innerHTML='<tr><td colspan="3" class="d" style="text-align:center">chưa có cặp hedged</td></tr>';}
const errs=[],quiet=[];
(d.symbols||[]).forEach(s=>{ if(!s.last_error) return; const m=String(s.last_error); const line=s.symbol+': '+(m.startsWith(s.symbol+': ')?m.slice(s.symbol.length+2):m); (m.indexOf('stale')>=0?quiet:errs).push(line); });
$('err').textContent=errs.join(' | ');
$('quiet').textContent=quiet.length?('Coin im lặng (không vào lệnh): '+quiet.join(' | ')):'';
}catch(e){$('err').textContent='Lỗi dashboard: '+e}
$('clock').textContent=new Date().toLocaleTimeString('vi-VN')}
tick();setInterval(tick,2000);
</script></body></html>`
