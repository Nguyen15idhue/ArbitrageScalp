package main

// page is the single dashboard served on the single listening port.
//
// The coin table is paginated server-side (/api/symbols): with ~450 coins the
// full array was ~200 KB per refresh and the browser could not keep up.
const page = `<!doctype html><html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Phase 2B — Dual Maker</title>
<style>:root{--bg:#0d1117;--p:#161b22;--l:#30363d;--t:#e6edf3;--d:#8b949e;--ok:#3fb950;--bad:#f85149;--w:#d29922;--b:#58a6ff}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--t);font:14px/1.45 "Segoe UI",system-ui,sans-serif}
header{padding:16px 22px;border-bottom:1px solid var(--l);display:flex;justify-content:space-between;align-items:center;gap:12px}
h1{font-size:18px;margin:0}h2{font-size:14px;margin:22px 0 8px;color:#c9d1d9}small{color:var(--d)}
main{padding:18px 22px;max-width:1500px;margin:auto}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(140px,1fr));gap:10px}
.card{background:var(--p);border:1px solid var(--l);border-radius:9px;padding:10px}.k{color:var(--d);font-size:12px}.v{font-size:19px;font-weight:600;font-variant-numeric:tabular-nums}
.feed{display:flex;flex-wrap:wrap;gap:14px;align-items:center;background:var(--p);border:1px solid var(--l);border-radius:9px;padding:10px 12px;margin-top:14px;font-size:13px}
.pill{border:1px solid var(--l);border-radius:999px;padding:2px 9px;font-size:12px}
.wrap{overflow-x:auto;border:1px solid var(--l);border-radius:9px}
table{width:100%;border-collapse:collapse;background:var(--p)}
th,td{padding:6px 9px;border-bottom:1px solid var(--l);text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}th:first-child,td:first-child{text-align:left}
th{color:var(--d);font-size:12px;font-weight:500;cursor:pointer;user-select:none}th.no{cursor:default}
th:hover{color:var(--t)}tr:last-child td{border-bottom:0}
.ok{color:var(--ok)}.bad{color:var(--bad)}.w{color:var(--w)}.b{color:var(--b)}.d{color:var(--d)}
.bar{display:flex;flex-wrap:wrap;gap:8px;align-items:center;margin:8px 0}
.chip{border:1px solid var(--l);border-radius:999px;padding:3px 10px;font-size:12px;cursor:pointer;background:transparent;color:var(--d)}
.chip.on{border-color:var(--b);color:var(--b)}
input,select{background:var(--p);border:1px solid var(--l);color:var(--t);border-radius:7px;padding:4px 8px;font-size:13px}
.pg{display:flex;gap:6px;align-items:center;margin:8px 0;font-size:13px;color:var(--d)}
.pg button{background:var(--p);border:1px solid var(--l);color:var(--t);border-radius:6px;padding:3px 9px;cursor:pointer}
.pg button:disabled{opacity:.35;cursor:default}
.err{color:var(--bad);font-size:12px;margin-top:10px;word-break:break-word}
.alert{margin:10px 0 0;padding:9px 12px;border-radius:9px;border:1px solid var(--l);font-size:13px;display:none}
.alert.warn{border-color:var(--w);color:var(--w)}.alert.halt{border-color:var(--bad);color:var(--bad);font-weight:600}
.alert.info{border-color:var(--ok);color:var(--ok)}footer{color:var(--d);font-size:12px;padding:12px 22px 30px;max-width:1500px;margin:auto}
</style></head><body><header><div><h1>Phase 2B — Perp + Spot Dual Maker</h1><small id="sub">đang tải…</small></div><small id="clock"></small></header>
<main>
<div class="grid" id="cards"></div>
<div class="alert" id="alert"></div>
<div class="feed" id="feed">đang kiểm tra feed…</div>
<div class="feed" style="margin-top:8px"><span id="gate" class="d">Gate: …</span></div>

<h2>Tín hiệu theo coin <small id="cnt"></small></h2>
<div class="bar">
  <input id="q" placeholder="tìm coin…" size="10">
  <button class="chip on" data-f="all" id="f-all">Tất cả</button>
  <button class="chip" data-f="tradeable" id="f-tradeable">Đủ điều kiện</button>
  <button class="chip" data-f="zone" id="f-zone">Trong zone</button>
  <button class="chip" data-f="active" id="f-active">Đang giữ</button>
  <button class="chip" data-f="error" id="f-error">Lỗi</button>
  <select id="per"><option value="25">25</option><option value="50" selected>50</option><option value="100">100</option><option value="200">200</option></select>
</div>
<div class="pg" id="pg1"></div>
<div class="d" style="font-size:12px;margin:-2px 0 6px">Trạng thái = điều kiện <b>chặn đầu tiên</b> theo đúng thứ tự runner kiểm tra: Z ngoài → TRADES (lệnh khớp perp mỗi phút) → LOW BP (disloc) → SPREAD → SNR (disloc &lt; 1,5×spread) → READY.</div>
<div class="wrap"><table><thead id="syms-h"></thead><tbody id="syms"><tr><td colspan="15" class="d" style="text-align:center">đang tải</td></tr></tbody></table></div>
<div class="pg" id="pg2"></div>

<h2>Fills gần đây</h2>
<div class="wrap"><table><thead><tr><th class="no">Thời gian</th><th class="no">Coin</th><th class="no">z</th><th class="no">Disloc</th><th class="no">Giá khớp</th><th class="no">Lat</th><th class="no">TTF</th><th class="no">Hold</th><th class="no">Net bp</th><th class="no">Net $</th><th class="no">Hedged bp</th><th class="no">MO@10s</th><th class="no">MO@60s</th><th class="no">Fee</th><th class="no">Exit</th></tr></thead><tbody id="fills"><tr><td colspan="15" class="d" style="text-align:center">chưa có fill</td></tr></tbody></table></div>
<div class="pg" id="pgf"></div>

<h2>Vị thế đang mở</h2>
<div class="wrap"><table><thead><tr><th class="no">Coin</th><th class="no">Giá vào</th><th class="no">Disloc lúc vào</th><th class="no">Disloc hiện tại</th><th class="no">Đã giữ</th><th class="no">Order ID</th></tr></thead><tbody id="pos"><tr><td colspan="6" class="d" style="text-align:center">không có vị thế</td></tr></tbody></table></div>

<h2>Sàn đang giữ (đọc trực tiếp từ API)</h2>
<div class="d" style="font-size:12px;margin:-2px 0 6px">Nguồn: Binance <code>positionRisk</code> mỗi 5 s, MEXC <code>/account</code> mỗi 60 s. Đây là số liệu đúng — nếu lệch với bảng "Vị thế đang mở" bên trên thì bảng trên sai.</div>
<div class="alert" id="mismatch"></div>
<div class="wrap"><table><thead><tr><th class="no">Sàn</th><th class="no">Coin</th><th class="no">Khối lượng</th><th class="no">Giá vào</th><th class="no">uPnL</th></tr></thead><tbody id="exch"><tr><td colspan="5" class="d" style="text-align:center">đang tải</td></tr></tbody></table></div>

<h2>Attempts gần đây (kể cả lần không khớp)</h2>
<div class="d" style="font-size:12px;margin:-2px 0 6px">Đây là lý do hệ không vào được lệnh: <code>miss</code> = không chân nào khớp, <code>unwind</code> = một chân khớp rồi phải đóng, <code>reject</code> = sàn từ chối.</div>
<div class="wrap"><table><thead><tr><th class="no">Giờ</th><th class="no">Coin</th><th class="no">Disloc</th><th class="no">Mode</th><th class="no">Kết quả</th><th class="no">Chân</th><th class="no">Lý do</th></tr></thead><tbody id="atts"><tr><td colspan="7" class="d" style="text-align:center">đang tải</td></tr></tbody></table></div>

<h2>Thác nước PnL (20 cặp gần nhất)</h2>
<div class="wrap"><table><thead><tr><th class="no">Thành phần</th><th class="no">bp</th><th class="no">Giải thích</th></tr></thead><tbody id="wf"><tr><td colspan="3" class="d" style="text-align:center">chưa có cặp hedged</td></tr></tbody></table></div>
<div class="err" id="err"></div>
<div class="d" id="quiet"></div>
</main><footer>1 process · 1 port · hai chân maker (perp GTX + spot LIMIT_MAKER) · giá qua WebSocket, không poll REST · gate disloc ≥ 30bp và 2 ≤ z ≤ 6 · size $10 · tối đa 8 vị thế · làm mới 2s.</footer>
<script>
const $=id=>document.getElementById(id);
const fmt=(x,n=2)=>(x===null||x===undefined||isNaN(x))?'—':Number(x).toFixed(n);
const ttf=ms=>ms?(ms/1000).toFixed(1)+'s':'—';
const age=ms=>(ms===null||ms===undefined||ms<0)?'—':(ms<1000?ms+'ms':(ms/1000).toFixed(1)+'s');
const mcell=(mid,a,sp)=>(mid?fmt(mid,6):'—')+'<div class="d" style="font-size:10px">'+age(a)+(sp===undefined?'':' · '+fmt(sp,1)+'bp')+'</div>';
function card(k,v,cls){return '<div class="card"><div class="k">'+k+'</div><div class="v '+(cls||'')+'">'+v+'</div></div>'}

const S={page:1,per:50,sort:'disloc',dir:'desc',filter:'all',q:'',fp:1};
const COLS=[['symbol','Coin'],['z','z'],['spot','Giá / age'],['perp','Perp / age'],['spotspr','Spr s'],['perpspr','Spr p'],['trades','Trade/m'],['basis','Basis'],['disloc','Disloc'],['zone','In zone'],['attempts','Att'],['fills','Fills'],['mo10','MO@10s'],['st','Trạng thái']];
function loadState(){try{const h=decodeURIComponent(location.hash.slice(1));if(!h)return;new URLSearchParams(h).forEach((v,k)=>{if(k in S)S[k]=(k==='per'||k==='page'||k==='fp')?+v:v})}catch(e){}}
function saveState(){const p=new URLSearchParams();for(const k in S)p.set(k,S[k]);history.replaceState(null,'','#'+p.toString())}
loadState();

function statusOf(s,g){
 if(s.active)return['ACTIVE','b'];
 if((s.spot_age_ms===undefined||s.spot_age_ms<0)||(s.perp_age_ms===undefined||s.perp_age_ms<0))return['NO FEED','d'];
 if(!(s.z>=g.min_z&&s.z<=g.max_z))return['Z ngoài','d'];
 if((s.trades||0)<g.min_trades_per_min)return['TRADES '+(s.trades||0),'w'];
 if(s.disloc_bp<g.min_disloc_bp)return['LOW BP','w'];
 if(s.spot_spread_bp>g.max_spot_spread_bp||s.perp_spread_bp>g.max_perp_spread_bp)return['SPREAD','w'];
 if(s.disloc_bp<g.min_disloc_to_spread*s.spot_spread_bp)return['SNR','w'];
 if(s.skip)return['READY?'+s.skip,'w'];
 return['READY','ok'];
}
function head(){return '<tr>'+COLS.map(c=>{const o=c[0]==='symbol'||['z','spotspr','perpspr','trades','basis','disloc','zone','attempts','fills','mo10'].includes(c[0]);return '<th data-k="'+c[0]+'" class="'+(o?'':'no')+'">'+c[1]+(S.sort===c[0]?(S.dir==='asc'?' ▲':' ▼'):'')+'</th>'}).join('')+'</tr>'}
function nav(id,d){const w=[];const add=(p,label,dis,on)=>w.push('<button data-p="'+p+'" '+(dis?'disabled':'')+' class="'+(on?'b':'')+'">'+label+'</button>');
 add(1,'«',d.page<=1);add(d.page-1,'‹',d.page<=1);w.push('<span>trang '+d.page+' / '+d.pages+' · '+d.total+' coin</span>');add(d.page+1,'›',d.page>=d.pages);add(d.pages,'»',d.page>=d.pages);
 $(id).innerHTML=w.join('')}
function chips(c){['all','tradeable','zone','active','error'].forEach(f=>{const el=$('f-'+f);if(!el)return;el.classList.toggle('on',S.filter===f);const n=c&&c[f];el.textContent=({all:'Tất cả',tradeable:'Đủ điều kiện',zone:'Trong zone',active:'Đang giữ',error:'Lỗi'})[f]+(n!==undefined?' ('+n+')':'')})}

async function renderSyms(g){
  const p=new URLSearchParams({page:S.page,per:S.per,sort:S.sort,dir:S.dir,filter:S.filter,q:S.q});
  let d;try{d=await(await fetch('/api/symbols?'+p,{cache:'no-store'})).json()}catch(e){return}
  S.page=d.page;chips(d.counts);nav('pg1',d);nav('pg2',d);
  $('cnt').textContent='· '+d.total+' coin khớp bộ lọc';
  $('syms-h').innerHTML=head();
  $('syms').innerHTML=(d.rows||[]).map(s=>{
    const inZ=s.z>=g.min_z&&s.z<=g.max_z;
    const fit=inZ&&s.disloc_bp>=g.min_disloc_bp&&s.trades>=g.min_trades_per_min;
    const zc=inZ?'ok':(s.z>0?'w':'');
    const status=s.active?'<span class="b">ACTIVE</span>':(fit?'<span class="ok">READY</span>':(inZ?'<span class="w">Z·LOWbp</span>':'<span class="d">WAIT</span>'));
    const tc=s.trades>=g.min_trades_per_min?'':'d';
    return '<tr><td>'+s.symbol+'</td><td class="'+zc+'">'+fmt(s.z)+'</td><td>'+mcell(s.spot_mid,s.spot_age_ms,s.spot_spread_bp)+'</td><td>'+mcell(s.perp_mid,s.perp_age_ms,s.perp_spread_bp)+'</td><td class="d">'+fmt(s.spot_spread_bp,1)+'</td><td class="d">'+fmt(s.perp_spread_bp,1)+'</td><td class="'+tc+'">'+(s.trades||0)+'</td><td>'+fmt(s.basis_bp)+'</td><td class="'+(s.disloc_bp>=0?'ok':'bad')+'">'+fmt(s.disloc_bp)+'</td><td class="d">'+(s.in_zone||0)+'</td><td>'+s.attempts+'</td><td>'+s.fills+'</td><td class="'+(s.markout10>=0?'ok':'bad')+'">'+fmt(s.markout10)+'</td><td>'+status+'</td></tr>'
  }).join('')||'<tr><td colspan="14" class="d" style="text-align:center">—</td></tr>';

  const errs=[],quiet=[];
  if(d.counts&&d.counts.error>0){
    try{const e=await(await fetch('/api/symbols?filter=error&per=12',{cache:'no-store'})).json();
      (e.rows||[]).forEach(s=>{const m=String(s.last_error||'');(m.indexOf('stale')>=0?quiet:errs).push(s.symbol+': '+(m.startsWith(s.symbol+': ')?m.slice(s.symbol.length+2):m))})}catch(e2){}
  }
  $('err').textContent=errs.join(' | ');
  $('quiet').textContent=quiet.length?('Coin im lặng: '+quiet.join(' | ')):'';
}

function renderFills(list){
  const per=20;const pages=Math.max(1,Math.ceil(list.length/per));if(S.fp>pages)S.fp=pages;if(S.fp<1)S.fp=1;
  const rows=list.slice((S.fp-1)*per,S.fp*per);
  $('fills').innerHTML=rows.map(f=>'<tr><td>'+new Date(f.time).toLocaleTimeString('vi-VN')+'</td><td>'+f.symbol+'</td><td>'+fmt(f.z)+'</td><td>'+fmt(f.disloc_bp)+'</td><td>'+f.p_fill+'</td><td class="d">'+(f.latency_ms||0)+'ms</td><td>'+ttf(f.ttf_ms)+'</td><td>'+ttf(f.hold_ms)+'</td><td class="'+(f.net_bp>=0?'ok':'bad')+'">'+fmt(f.net_bp)+'</td><td class="'+(f.net_bp>=0?'ok':'bad')+'">'+fmt(f.net_usdt,4)+'</td><td class="'+(f.hedged_gross_bp>=0?'ok':'bad')+'">'+fmt(f.hedged_gross_bp)+'</td><td class="'+(f.markout10>=0?'ok':'bad')+'">'+fmt(f.markout10)+'</td><td class="'+(f.markout60>=0?'ok':'bad')+'">'+fmt(f.markout60)+'</td><td class="d">'+fmt(f.fee,4)+'</td><td class="d">'+(f.exit_reason||'—')+'</td></tr>').join('')||'<tr><td colspan="15" class="d" style="text-align:center">chưa có fill</td></tr>';
  const w=[];const add=(p,l,dis)=>w.push('<button data-fp="'+p+'" '+(dis?'disabled':'')+'>'+l+'</button>');
  add(S.fp-1,'‹',S.fp<=1);w.push('<span>'+S.fp+' / '+pages+' · '+list.length+' fill</span>');add(S.fp+1,'›',S.fp>=pages);
  $('pgf').innerHTML=w.join('');
}

let LAST={fills:[],gate:{}};
async function tick(){
 try{
  const d=await(await fetch('/api/summary',{cache:'no-store'})).json();const o=d.overview,f=d.feed||{},g=o.gate||{};
  LAST.fills=d.fills||[];LAST.gate=g;
  $('sub').textContent=(o.symbols_ok||0)+'/'+(o.symbols_total||0)+' coin có đủ 2 feed · uptime '+Math.floor(o.uptime_s/60)+'m · lũy kế '+o.lifetime_fills+' cặp · TB '+fmt(o.lifetime_avg_net_bp)+' bp · '+fmt(o.lifetime_net_usdt,3)+' USDT';
  const w=o.waterfall||{};
  $('cards').innerHTML=[
   card('Coin đủ điều kiện',o.z_in_zone,o.z_in_zone>0?'ok':''),
   card('Attempts',o.attempts),
   card('Cặp đã đóng',o.fills),
   card('Fill rate',fmt(o.fill_rate,1)+'%'),
   card('Active',o.active+'/'+g.max_active,o.active>0?'w':''),
   card('Net TB',fmt(o.avg_net_bp)+' bp',o.avg_net_bp>=0?'ok':'bad'),
   card('Spot maker',fmt(w.spot_maker_share,0)+'%',w.spot_maker_share>=60?'ok':'w'),
   card('Taker leg',fmt(w.taker_leg_share,0)+'%',w.taker_leg_share<=25?'ok':'bad'),
   card('Leg gap',fmt(w.leg_gap_ms,0)+' ms',w.leg_gap_ms<=500?'ok':'w')
  ].join('');
  const a=d.alert||{};
  const fresh=a.msg&&a.ts_ms&&(Date.now()-a.ts_ms)<30*60*1000;
  if(fresh){const el=$('alert');el.style.display='block';el.className='alert '+(a.level||'warn');
    el.textContent=(a.level==='halt'?'?? NG?NG V?O L?NH M?I ? ':'')+a.msg+' ? '+new Date(a.ts_ms).toLocaleTimeString('vi-VN')}
  else{$('alert').style.display='none'}
  $('gate').textContent='Gate: '+fmt(g.min_z,1)+' ≤ z ≤ '+fmt(g.max_z,1)+' · disloc ≥ '+fmt(g.min_disloc_bp,0)+'bp · spread tối thiểu '+fmt(g.min_disloc_to_spread,1)+'× · cooldown '+Math.round((g.cooldown_s||0))+'s · tối đa '+g.max_active+' vị thế';
  const sAge=f.spot_last_age_ms,pAge=f.perp_last_age_ms;
  const bad=x=>x<0||x>5000;
  const mh=d.mexc_rest||{};const mOk=mh.ok===true;
  $('feed').innerHTML='<span class="pill '+((!bad(sAge))?'ok':'bad')+'">MEXC spot WS: '+(bad(sAge)?'mất dữ liệu':'ok')+' · age '+age(sAge)+'</span>'+
   '<span class="pill '+((!bad(pAge))?'ok':'bad')+'">Binance perp WS: '+(bad(pAge)?'mất dữ liệu':'ok')+' · age '+age(pAge)+'</span>'+
   '<span class="pill '+(mOk?'ok':'bad')+'">MEXC REST: '+(mOk?'ok '+fmt(mh.latency_ms,0)+'ms':(mh.http?('http '+mh.http):'lỗi'))+'</span>'+
   '<span class="d">'+fmt(f.sync_per_s,0)+' msg/s · updates spot='+(f.spot_updates||0)+' perp='+(f.perp_updates||0)+'</span>';
  $('pos').innerHTML=(d.positions||[]).map(p=>'<tr><td>'+p.symbol+'</td><td>'+p.entry_px+'</td><td>'+fmt(p.entry_disloc_bp)+'</td><td class="'+((p.now_disloc_bp)<=(p.entry_disloc_bp*0.3)?'ok':'w')+'">'+fmt(p.now_disloc_bp)+'</td><td>'+ttf(Date.now()-p.entry_ms)+'</td><td class="d">'+p.order_id+'</td></tr>').join('')||'<tr><td colspan="6" class="d" style="text-align:center">không có vị thế</td></tr>';
  if(w.n>0){
   $('wf').innerHTML=[
    ['Basis hội tụ (gộp)',w.basis_capture_bp,'ok','disloc vào − disloc ra'],
    ['Phí 4 chân',-w.fee_bp,'bad','maker perp + maker spot'],
    ['Trượt giá spot',-w.spot_slip_bp,'bad','mua bid, bán ask'],
    ['Leg risk',-w.leg_risk_bp,'bad','lệch do vào 2 chân lệch thời điểm'],
    ['<b>Net</b>',w.net_bp,w.net_bp>=0?'ok':'bad',fmt(w.net_usdt,4)+' USDT trên '+w.n+' cặp']
   ].map(r=>'<tr><td>'+r[0]+'</td><td class="'+r[2]+'">'+fmt(r[1])+'</td><td class="d">'+r[3]+'</td></tr>').join('');
  }else{$('wf').innerHTML='<tr><td colspan="3" class="d" style="text-align:center">chưa có cặp hedged</td></tr>';}
  const ex=d.exchange||{};
  const rowsE=(ex.positions||[]).map(p=>['binance perp',p.symbol,p.amt,p.entry,p.upnl]);
  const sp=d.spot_hold||{};
  Object.keys(sp).forEach(a=>rowsE.push(['mexc spot',a,a,'','']));
  $('exch').innerHTML=rowsE.length?rowsE.map(r=>'<tr><td class="d">'+r[0]+'</td><td>'+r[1]+'</td><td>'+r[2]+'</td><td class="d">'+(r[3]||'—')+'</td><td class="'+(parseFloat(r[4])>=0?'ok':'bad')+'">'+(r[4]?fmt(r[4],4):'—')+'</td></tr>').join(''):'<tr><td colspan="5" class="d" style="text-align:center">sàn đang phẳng</td></tr>';
  const intSet=new Set((d.positions||[]).map(p=>p.symbol));
  const exSet=new Set((ex.positions||[]).map(p=>p.symbol));
  const onlyInt=[...intSet].filter(x=>!exSet.has(x));
  const onlyEx=[...exSet].filter(x=>!intSet.has(x));
  if(onlyInt.length||onlyEx.length){
    $('mismatch').style.display='block';$('mismatch').className='alert warn';
    $('mismatch').textContent='LỆCH: web nghĩ đang mở ['+onlyInt.join(', ')+'] nhưng sàn không có; sàn có ['+onlyEx.join(', ')+'] mà web không biết.';
  }else{$('mismatch').style.display='none'}
  const at=d.attempts_recent||[];
  $('atts').innerHTML=at.map(a=>{
    const cls=a.result==='filled'?'ok':(a.result==='reject'?'bad':'w');
    return '<tr><td class="d">'+new Date(a.t_ms).toLocaleTimeString('vi-VN')+'</td><td>'+a.coin+'</td><td>'+fmt(a.disloc_bp,1)+'</td><td class="d">'+(a.mode||'—')+'</td><td class="'+cls+'">'+a.result+'</td><td class="d">'+(a.leg_first||'—')+(a.taker_legs?' · taker'+a.taker_legs:'')+'</td><td class="d" style="text-align:left">'+(a.reason||'—')+'</td></tr>'
  }).join('')||'<tr><td colspan="7" class="d" style="text-align:center">chưa có attempt</td></tr>';
  renderFills(LAST.fills);
  renderSyms(g);
 }catch(e){$('err').textContent='Lỗi dashboard: '+e}
 $('clock').textContent=new Date().toLocaleTimeString('vi-VN');
}

document.addEventListener('click',e=>{
 const t=e.target;if(!t)return;
 const k=t.dataset?t.dataset.k:null;if(k){if(S.sort===k){S.dir=S.dir==='desc'?'asc':'desc'}else{S.sort=k;S.dir='desc'}S.page=1;saveState();renderSyms(LAST.gate);return}
 if(t.id&&t.id.startsWith('f-')){S.filter=t.id.slice(2);S.page=1;saveState();renderSyms(LAST.gate);return}
 if(t.dataset&&t.dataset.p){S.page=+t.dataset.p;saveState();renderSyms(LAST.gate);return}
 if(t.dataset&&t.dataset.fp){S.fp=+t.dataset.fp;renderFills(LAST.fills);return}
});
document.addEventListener('input',e=>{
 const t=e.target;if(!t)return;
 if(t.id==='q'){S.q=t.value;S.page=1;saveState();renderSyms(LAST.gate)}
 if(t.id==='per'){S.per=+t.value;S.page=1;saveState();renderSyms(LAST.gate)}
});
tick();setInterval(tick,2000);
</script></body></html>`
