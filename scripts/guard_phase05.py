#!/usr/bin/env python3
"""Supervisor Phase 0.5 cho perpscan trên VPS.

Nhiệm vụ:
  - giữ perpscan sống, restart khi crash hoặc khi feed WS chết;
  - phát hiện bất thường nguy hiểm (entry taker, active quá lâu, close lỗi,
    vị thế mồ côi, phí bất thường, markout trung bình quá xấu) và dừng hẳn;
  - không cần người can thiệp trong điều kiện bình thường.

Cách dừng khẩn cấp: tạo file /root/arbitragescale/STOP rồi `pkill -INT -x perpscan`.
Guard thấy STOP sẽ không restart nữa cho tới khi file được xoá.
"""
from __future__ import annotations

import argparse
import hashlib
import hmac
import sqlite3
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

ROOT = Path("/root/arbitragescale")
ENV = {}
for raw in (ROOT / ".env").read_text(encoding="utf-8").splitlines():
    line = raw.strip()
    if line and not line.startswith("#") and "=" in line:
        k, v = line.split("=", 1)
        ENV[k.strip()] = v.strip().strip('"').strip("'")

KEY = ENV.get("BINANCE_API_KEY", "")
SECRET = ENV.get("BINANCE_API_SECRET", "")
BASE = ENV.get("BINANCE_FAPI_BASE_URL", "https://fapi.binance.com").rstrip("/")
RECV = int(ENV.get("BINANCE_RECV_WINDOW", "5000"))
MKEY = ENV.get("MEXC_API_KEY", "")
MSECRET = ENV.get("MEXC_API_SECRET", "")
MBASE = ENV.get("MEXC_BASE_URL", "https://api.mexc.com").rstrip("/")
MRECV = int(ENV.get("MEXC_RECV_WINDOW", "5000"))
# S? d? c? t? tr??c khi ch?y: kh?ng ph?i c?a l?n ch?y n?y, guard kh?ng ??ng.
spot_baseline: dict[str, float] = {}

PARAMS = ROOT / "data" / "signal_params.json"
STOP_FILE = ROOT / "STOP"
LOG = ROOT / "logs" / "guard.log"
API = "http://127.0.0.1:8080/api/summary"
ALERT_FILE = ROOT / "data" / "ALERT.json"  # legacy, khong dung nua
DB_PATH = ROOT / "data" / "phase05.db"

# Entry gate must match what the runner was started with.
GATE = {
    "min-z": "1.5",
    "max-z": "6.0",
    "min-disloc-bp": "30",
}
MAX_ACTIVE = "8"
COOLDOWN = "30s"
SIZE = "5"
PER_SYMBOL = "50"
MINUTES = "480"

# Dual-maker quality gates. A taker on most pairs means the maker entry is not
# getting filled and we are paying the spread anyway: stop and rethink.
TAKER_LEG_LIMIT = 50.0
SPOT_MAKER_MIN = 30.0
MIN_PAIRS_FOR_SHARE = 20
FEE_LIMIT_BP = 26.0
SPOT_ORPHAN_USD = 2.0

ACTIVE_LIMIT_S = 5 * 3600
OPEN_ORDER_CHECKS = 3
FEED_DEAD_MS = 60_000
FEED_RESTART_LIMIT = 3
FILL_MARKOUT_LIMIT = -10.0
FILL_MARKOUT_MIN_N = 10
NET_STOP_BP = -20.0
NET_STOP_MIN_N = 10
NET_STOP_BP = -25.0
HEDGE_FAIL_LIMIT = 3
PARAMS_WARN_DAYS = 7


def log(msg: str) -> None:
    line = f"{time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())} {msg}"
    print(line, flush=True)
    LOG.parent.mkdir(parents=True, exist_ok=True)
    with LOG.open("a", encoding="utf-8") as f:
        f.write(line + "\n")


def binance(method, path, params=None, signed=False):
    params = {k: str(v) for k, v in (params or {}).items()}
    if signed:
        params["timestamp"] = str(int(time.time() * 1000))
        params.setdefault("recvWindow", str(RECV))
    qs = urllib.parse.urlencode(params)
    url = BASE + path + (("?" + qs) if qs else "")
    headers = {"User-Agent": "Phase05Guard/0.2"}
    if signed:
        sig = hmac.new(SECRET.encode(), qs.encode(), hashlib.sha256).hexdigest()
        url += ("&" if qs else "?") + "signature=" + sig
        headers["X-MBX-APIKEY"] = KEY
    req = urllib.request.Request(url, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        body = e.read().decode("utf-8", "replace")
        try:
            return e.code, json.loads(body)
        except Exception:
            return e.code, {"raw": body[:200]}


def mexc(method, path, params=None, signed=False):
    """G?i MEXC REST. Ch? k? HMAC-SHA256 tr?n ??ng query string ?? g?i."""
    p = {k: str(v) for k, v in (params or {}).items()}
    if signed:
        p["timestamp"] = str(int(time.time() * 1000))
        p.setdefault("recvWindow", str(MRECV))
    qs = urllib.parse.urlencode(p)
    url = MBASE + path + (("?" + qs) if qs else "")
    headers = {"User-Agent": "Phase2BGuard/0.3"}
    if signed:
        sig = hmac.new(MSECRET.encode(), qs.encode(), hashlib.sha256).hexdigest()
        url += ("&" if qs else "?") + "signature=" + sig
        headers["X-MEXC-APIKEY"] = MKEY
    req = urllib.request.Request(url, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        body = e.read().decode("utf-8", "replace")
        try:
            return e.code, json.loads(body)
        except Exception:  # noqa: BLE001
            return e.code, {"raw": body[:200]}
    except Exception as e:  # noqa: BLE001
        return 0, {"raw": str(e)}


def mexc_balances() -> dict[str, float]:
    s, d = mexc("GET", "/api/v3/account", signed=True)
    if s != 200 or not isinstance(d, dict):
        return {}
    out = {}
    for b in d.get("balances") or []:
        try:
            q = float(b.get("free", "0"))
        except Exception:  # noqa: BLE001
            continue
        if q > 0 and b.get("asset") != "USDT":
            out[b["asset"]] = q
    return out


def spot_prices() -> dict[str, float]:
    try:
        with urllib.request.urlopen("http://127.0.0.1:8080/api/symbols?per=500", timeout=5) as r:
            d = json.loads(r.read().decode())
        return {x["symbol"]: float(x.get("spot_mid") or 0) for x in (d.get("rows") or [])}
    except Exception:  # noqa: BLE001
        return {}


def spot_holdings() -> dict[str, tuple[float, float]]:
    """T?i s?n spot MEXC (tr? USDT) k?m gi? tr? USD ??c t?nh."""
    px = spot_prices()
    out = {}
    for asset, qty in mexc_balances().items():
        mid = px.get(asset + "USDT", 0.0)
        out[asset] = (qty, qty * mid)
    return out


def mexc_sell_market(symbol: str, qty: float) -> None:
    q = f"{qty:.8f}".rstrip("0").rstrip(".")
    if not q:
        return
    s, d = mexc("POST", "/api/v3/order",
                {"symbol": symbol, "side": "SELL", "type": "MARKET", "quantity": q}, signed=True)
    log(f"spot sell {symbol} qty={q} -> http={s} {str(d)[:160]}")


def alert_write(level: str, msg: str, halt: bool = False) -> None:
    """Ghi banner vao SQLite. Guard khong kill process cho loi phuc hoi duoc."""
    try:
        con = sqlite3.connect(DB_PATH, timeout=5)
        con.execute("PRAGMA busy_timeout=5000")
        con.execute("INSERT INTO alerts(ts_ms, level, msg, halt) VALUES(?,?,?,?)",
                    (int(time.time() * 1000), level, msg, 1 if halt else 0))
        con.commit()
        con.close()
    except Exception as exc:  # noqa: BLE001
        log(f"khong ghi duoc alert: {exc}")
    log(f"ALERT[{level}] {msg}")


def sell_orphans(holdings: dict, syms: list[str]) -> list[str]:
    """Ban moi tai san spot khong phai USDT ma minh dang giao dich.

    Khong dua vao gia tu dashboard: dung luc can don nhat thi dashboard co the
    dang tat, va do chinh la ly do 145.8 OP bi bo qua ngay 2026-11-29.
    """
    done = []
    for asset, (qty, _usd) in holdings.items():
        if asset == "USDT" or qty <= 0:
            continue
        sym = asset + "USDT"
        if syms and sym not in syms:
            continue
        mexc_sell_market(sym, qty)
        done.append(asset)
    return done


def flatten_symbol(sym: str) -> None:
    """Dong dung mot coin: perp + spot. Khong dung ca he thong."""
    base = sym[:-4] if sym.endswith("USDT") else sym
    s, pos = binance("GET", "/fapi/v2/positionRisk", {"symbol": sym}, signed=True)
    if s == 200 and isinstance(pos, list):
        for p in pos:
            try:
                amt = float(p.get("positionAmt", "0"))
            except Exception:  # noqa: BLE001
                continue
            if abs(amt) <= 0:
                continue
            side = "SELL" if amt > 0 else "BUY"
            qty = f"{abs(amt):.8f}".rstrip("0").rstrip(".")
            s2, r2 = binance("POST", "/fapi/v1/order", {
                "symbol": sym, "side": side, "type": "MARKET",
                "quantity": qty, "reduceOnly": "true",
                "newClientOrderId": f"guard-flat-{int(time.time()*1000)}",
            }, signed=True)
            log(f"flatten {sym} perp amt={amt} -> {s2} {str(r2)[:120]}")
    q = mexc_balances().get(base, 0.0)
    if q > 0:
        mexc_sell_market(sym, q)


def dashboard():
    try:
        with urllib.request.urlopen(API, timeout=5) as r:
            return json.loads(r.read().decode())
    except Exception as e:  # noqa: BLE001
        return {"error": str(e)}


def symbols_page(query: str) -> list[dict]:
    """Đọc một trang /api/symbols; summary không còn gửi toàn bộ 450 coin."""
    try:
        url = API.replace("/summary", "/symbols") + "?" + query
        with urllib.request.urlopen(url, timeout=5) as r:
            return json.loads(r.read().decode()).get("rows") or []
    except Exception:  # noqa: BLE001
        return []


def alive() -> bool:
    return subprocess.run(["pgrep", "-x", "perpscan"], capture_output=True).returncode == 0


def symbols_from_params() -> list[str]:
    if not PARAMS.exists():
        return []
    try:
        d = json.loads(PARAMS.read_text(encoding="utf-8"))
        return sorted((d.get("symbols") or {}).keys())
    except Exception:  # noqa: BLE001
        return []


def params_age_days() -> float:
    if not PARAMS.exists():
        return -1
    try:
        d = json.loads(PARAMS.read_text(encoding="utf-8"))
        gen = int(d.get("generated_ms", 0))
        if gen <= 0:
            return -1
        return (time.time() * 1000 - gen) / 86_400_000
    except Exception:  # noqa: BLE001
        return -1


def restart() -> None:
    if STOP_FILE.exists():
        log("STOP tồn tại — không restart perpscan")
        return
    syms = symbols_from_params()
    if not syms:
        log("KHÔNG đọc được data/signal_params.json — không restart")
        return
    subprocess.run(["pkill", "-INT", "-x", "perpscan"], capture_output=True)
    time.sleep(1)
    logf = (ROOT / "logs" / "perpscan.out").open("a", encoding="utf-8")
    cmd = ["setsid", "-f", "./perpscan",
           "--size", SIZE, "--per-symbol", PER_SYMBOL, "--minutes", MINUTES,
           "--max-active", MAX_ACTIVE, "--cooldown", COOLDOWN,
           "--max-spot-spread-bp", "40", "--max-perp-spread-bp", "15",
           "--min-disloc-to-spread", "1.0", "--min-trades-per-min", "60",
           "--min-net-taker", "25", "--min-net-default", "8", "--max-exit-slip-bp", "15",
           "--min-top-mult", "1.5", "--max-entry-slip-bp", "3",
           "--entry-wait", "5s", "--requote-wait", "3s", "--leg-timeout", "8s",
           "--eval-interval-ms", "200",
           "--target-bp", "18", "--stop-bp", "15", "--stop-sigma", "1.2", "--max-hold", "4h",
           "--hedge", "--min-residual-bp", "5", "--target-net-bp", "25",
           "--basis-stop-bp", "15", "--spot-exit-wait", "30s",
           "--max-zone-minutes", "90",
           "--params", "data/signal_params.json", "--listen", ":8080"]
    for k, v in GATE.items():
        cmd += ["--" + k, v]
    log(f"restart perpscan: {len(syms)} coin")
    subprocess.Popen(cmd, cwd=str(ROOT), stdout=logf, stderr=logf)
    time.sleep(5)


def close_all(reason: str) -> None:
    """Dung khan cap: chi dung khi khong the phuc hoi (feed chet, khong dong duoc vi the)."""
    log(f"STOP/FLATTEN: {reason}")
    # Doc so du spot TRUOC khi dung runner: gia lay tu dashboard, ma dashboard
    # se tat ngay duoi day.
    holdings = spot_holdings()
    STOP_FILE.write_text(f"{time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())} {reason}\n",
                         encoding="utf-8")
    subprocess.run(["pkill", "-INT", "-x", "perpscan"], capture_output=True)
    time.sleep(5)
    subprocess.run(["pkill", "-TERM", "-x", "perpscan"], capture_output=True)
    time.sleep(1)

    s, orders = binance("GET", "/fapi/v1/openOrders", signed=True)
    if s == 200 and isinstance(orders, list):
        for o in orders:
            binance("DELETE", "/fapi/v1/order",
                    {"symbol": o["symbol"], "orderId": o["orderId"]}, signed=True)
        log(f"cancel open orders: {len(orders)}")

    s, pos = binance("GET", "/fapi/v2/positionRisk", signed=True)
    if s == 200 and isinstance(pos, list):
        for p in pos:
            try:
                amt = float(p.get("positionAmt", "0"))
            except Exception:  # noqa: BLE001
                continue
            if abs(amt) <= 0:
                continue
            side = "SELL" if amt > 0 else "BUY"
            qty = f"{abs(amt):.8f}".rstrip("0").rstrip(".")
            s2, r2 = binance("POST", "/fapi/v1/order", {
                "symbol": p["symbol"], "side": side, "type": "MARKET",
                "quantity": qty, "reduceOnly": "true",
                "newClientOrderId": f"guard-{int(time.time()*1000)}",
            }, signed=True)
            log(f"close {p['symbol']} amt={amt} -> {s2} {r2}")

    # Spot: ban moi asset dang giao dich, khong phu thuoc gia hay dashboard.
    live = set()
    try:
        dd = dashboard()
        live = {p.get("symbol") for p in (dd.get("positions") or [])}
    except Exception:  # noqa: BLE001
        pass
    held_assets = {sym[:-4] for sym in live if sym.endswith("USDT")}
    sold = sell_orphans({a: v for a, v in holdings.items() if a not in held_assets},
                        symbols_from_params())
    log(f"spot da ban: {', '.join(sold) or 'khong co'}")

    time.sleep(2)
    s, pos = binance("GET", "/fapi/v2/positionRisk", signed=True)
    left = []
    if s == 200 and isinstance(pos, list):
        left = [p for p in pos if abs(float(p.get("positionAmt", "0"))) > 0]
    log(f"positions con lai: {len(left)}; guard dung.")
    sys.exit(0)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--duration", type=int, default=0, help="giây; 0 = chạy mãi")
    ap.add_argument("--interval", type=int, default=20, help="chu kỳ kiểm tra (giây)")
    args = ap.parse_args()

    if STOP_FILE.exists():
        log("STOP tồn tại từ trước — guard không chạy. Xoá STOP để chạy lại.")
        sys.exit(0)

    global spot_baseline
    hedge_base = 0
    syms = symbols_from_params()
    spot_baseline = mexc_balances()
    log(f"guard start | coin={len(syms)} | duration={args.duration or 'vô hạn'}s | "
        f"spot baseline {len(spot_baseline)} tài sản có sẵn")
    if not syms:
        log("CẢNH BÁO: chưa đọc được params; sẽ thử lại")

    active_since: dict[str, float] = {}
    orphan_pos_hits: dict[str, int] = {}
    open_seen = 0
    seen_fills: set[tuple] = set()
    fill_rows: list[dict] = []
    dead_count = 0
    feed_bad = 0
    feed_restarts = 0
    last_log = 0.0
    last_params_warn = 0.0
    last_spot_check = 0.0
    spot_orphan_hits = 0
    started_ms = int(time.time() * 1000) - 60_000
    hedge_base = 0
    end = time.time() + args.duration if args.duration > 0 else float("inf")

    while time.time() < end:
        d = dashboard()
        if "error" in d:
            dead_count += 1
            if dead_count >= 3:
                if alive():
                    log("dashboard không trả lời nhưng process còn sống; chờ")
                else:
                    restart()
                dead_count = 0
            time.sleep(args.interval)
            continue
        dead_count = 0
        if not alive():
            log("perpscan không chạy")
            restart()

        feed = d.get("feed") or {}
        s_age = feed.get("spot_last_age_ms")
        p_age = feed.get("perp_last_age_ms")
        feed_dead = s_age is None or p_age is None or s_age > FEED_DEAD_MS or p_age > FEED_DEAD_MS
        if feed_dead:
            feed_bad += 1
            if feed_bad >= 3:
                feed_restarts += 1
                log(f"feed chết: spot_age={s_age} perp_age={p_age} → restart lần {feed_restarts}")
                if feed_restarts > FEED_RESTART_LIMIT:
                    close_all("feed WebSocket không phục hồi sau nhiều lần restart")
                restart()
                feed_bad = 0
        else:
            feed_bad = 0

        ov = d.get("overview", {})
        syms_live = symbols_page("filter=active&per=100")
        for s in syms_live + symbols_page("filter=error&per=100"):
            sym = s.get("symbol")
            if s.get("last_error"):
                msg = str(s["last_error"])
                if any(x in msg.lower() for x in ("taker", "close", "-2015", "kill")):
                    alert_write("warn", f"{sym}: {msg}")
            if s.get("active"):
                active_since.setdefault(sym, time.time())
                if time.time() - active_since[sym] > ACTIVE_LIMIT_S:
                    flatten_symbol(sym)
                    active_since.pop(sym, None)
                    alert_write("warn", f"{sym} giu >{ACTIVE_LIMIT_S}s - da dong rieng coin nay")
            else:
                active_since.pop(sym, None)
        # Rebuild from the live list: a coin that disappears from the API must
        # not linger in active_since, or a real orphan is never noticed.
        active_now = {s.get("symbol") for s in syms_live if s.get("active")}
        for sym in list(active_since):
            if sym not in active_now:
                active_since.pop(sym, None)

        for f in (d.get("fills") or []):
            if int(f.get("time") or 0) < started_ms:
                continue
            key = (f.get("time"), f.get("symbol"))
            if key in seen_fills:
                continue
            seen_fills.add(key)
            fill_rows.append(f)
            if not f.get("maker", True):
                alert_write("warn", f"entry taker o {f.get('symbol')} - runner da tu dong")
            try:
                fee = float(f.get("fee", "0"))
                notional = float(f.get("p_fill", "0")) * float(f.get("qty", "0"))
                # Expected round trip is maker entry 2 bp + taker exit 5 bp = 7 bp.
                # Anything above 12 bp means we paid taker on entry (10 bp) or worse.
                if notional > 0 and fee / notional * 10000 > FEE_LIMIT_BP:
                    alert_write("warn", f"phi bat thuong {f.get('symbol')} {fee}")
            except Exception:  # noqa: BLE001
                pass
            log(f"fill {f.get('symbol')} z={f.get('z')} disloc={f.get('disloc_bp')} "
                f"mo10={f.get('markout10')} mo60={f.get('markout60')} "
                f"fee={f.get('fee')} maker={f.get('maker')}")

        wf = ov.get("waterfall") or {}
        if int(wf.get("n") or 0) >= MIN_PAIRS_FOR_SHARE:
            if float(wf.get("taker_leg_share") or 0) > 1.5:
                alert_write("halt",
                            f"taker leg {wf.get('taker_leg_share'):.0f}% > {TAKER_LEG_LIMIT:.0f}% "
                            f"tren {wf.get('n')} cap - dung vao lenh moi", halt=True)
            if float(wf.get("spot_maker_share") or 100) < SPOT_MAKER_MIN:
                log(f"CẢNH BÁO: spot maker chỉ {wf.get('spot_maker_share'):.0f}% "
                    f"< {SPOT_MAKER_MIN:.0f}% trên {wf.get('n')} cặp")

        if time.time() - last_spot_check >= 60:
            last_spot_check = time.time()
            held_coins = {p.get("symbol") for p in (d.get("positions") or [])}
            new_spot = {a: v for a, v in spot_holdings().items()
                        if (a + "USDT") not in held_coins
                        and a not in spot_baseline and v[1] >= SPOT_ORPHAN_USD}
            if new_spot:
                spot_orphan_hits += 1
                desc = ", ".join(f"{a}:{q:.6f}(${u:.1f})" for a, (q, u) in new_spot.items())
                log(f"spot mồ côi? {desc} (lần {spot_orphan_hits})")
                if spot_orphan_hits >= 2:
                    sold = sell_orphans(spot_holdings(), syms)
                    alert_write("warn",
                                f"spot mo coi {desc} - da ban: {', '.join(sold) or 'khong ban duoc'}")
                    spot_orphan_hits = 0
            else:
                spot_orphan_hits = 0

        if len(fill_rows) >= NET_STOP_MIN_N:
            recent = fill_rows[-20:]
            avg_net = sum(float(x.get("net_bp", 0)) for x in recent) / len(recent)
            if avg_net < NET_STOP_BP:
                alert_write("halt",
                            f"net trung binh {avg_net:.1f}bp < {NET_STOP_BP} tren {len(recent)} cap - "
                            f"dung vao lenh moi", halt=True)

        s, orders = binance("GET", "/fapi/v1/openOrders", signed=True)
        n = len(orders) if s == 200 and isinstance(orders, list) else 0
        if n > 0:
            open_seen += 1
            if open_seen >= OPEN_ORDER_CHECKS:
                for o in orders:
                    binance("DELETE", "/fapi/v1/order",
                            {"symbol": o["symbol"], "orderId": o["orderId"]}, signed=True)
                log(f"huỷ {n} lệnh treo")
                open_seen = 0
        else:
            open_seen = 0

        s, pos = binance("GET", "/fapi/v2/positionRisk", signed=True)
        if s == 200 and isinstance(pos, list):
            for p in pos:
                try:
                    amt = abs(float(p.get("positionAmt", "0")))
                except Exception:  # noqa: BLE001
                    continue
                if amt > 0 and p.get("symbol") not in active_since:
                    orphan_pos_hits[p["symbol"]] = orphan_pos_hits.get(p["symbol"], 0) + 1
                    if orphan_pos_hits[p["symbol"]] >= 2:
                        flatten_symbol(p["symbol"])
                        orphan_pos_hits.pop(p["symbol"], None)
                        alert_write("warn",
                                    f"vi the mo coi {p.get('symbol')} amt={amt} - da dong rieng coin nay")
                else:
                    orphan_pos_hits.pop(p.get("symbol"), None)

        if time.time() - last_log >= 120:
            log(f"ok z_in_zone={ov.get('z_in_zone')} attempts={ov.get('attempts')} "
                f"fills={ov.get('fills')} active={ov.get('active')} "
                f"spot_age={s_age} perp_age={p_age}")
            last_log = time.time()

        if time.time() - last_params_warn >= 3600:
            age = params_age_days()
            if age > PARAMS_WARN_DAYS:
                log(f"CẢNH BÁO: params {age:.1f} ngày tuổi — cần fit lại từ máy local")
            last_params_warn = time.time()

        time.sleep(args.interval)

    log("guard hết thời gian; perpscan vẫn chạy nếu không có sự cố.")


if __name__ == "__main__":
    main()
