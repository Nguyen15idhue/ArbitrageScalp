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

PARAMS = ROOT / "data" / "signal_params.json"
STOP_FILE = ROOT / "STOP"
LOG = ROOT / "logs" / "guard.log"
API = "http://127.0.0.1:8080/api/summary"

# Entry gate must match what the runner was started with.
GATE = {
    "min-z": "2.0",
    "max-z": "6.0",
    "min-disloc-bp": "45",
}
MAX_ACTIVE = "3"
COOLDOWN = "60s"
SIZE = "10"
PER_SYMBOL = "5"
MINUTES = "480"

ACTIVE_LIMIT_S = 180
OPEN_ORDER_CHECKS = 3
FEED_DEAD_MS = 60_000
FEED_RESTART_LIMIT = 3
FILL_MARKOUT_LIMIT = -10.0
FILL_MARKOUT_MIN_N = 10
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


def dashboard():
    try:
        with urllib.request.urlopen(API, timeout=5) as r:
            return json.loads(r.read().decode())
    except Exception as e:  # noqa: BLE001
        return {"error": str(e)}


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
           "--max-spot-spread-bp", "25", "--max-perp-spread-bp", "15",
           "--min-disloc-to-spread", "2",
           "--target-bp", "18", "--stop-bp", "15", "--stop-sigma", "1.2", "--max-hold", "30m",
           "--hedge", "--min-residual-bp", "10", "--target-net-bp", "25",
           "--basis-stop-bp", "15", "--spot-exit-wait", "30s",
           "--max-zone-minutes", "30",
           "--params", "data/signal_params.json", "--listen", ":8080"]
    for k, v in GATE.items():
        cmd += ["--" + k, v]
    log(f"restart perpscan: {len(syms)} coin")
    subprocess.Popen(cmd, cwd=str(ROOT), stdout=logf, stderr=logf)
    time.sleep(5)


def close_all(reason: str) -> None:
    log(f"STOP/FLATTEN: {reason}")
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
    time.sleep(2)
    s, pos = binance("GET", "/fapi/v2/positionRisk", signed=True)
    left = []
    if s == 200 and isinstance(pos, list):
        left = [p for p in pos if abs(float(p.get("positionAmt", "0"))) > 0]
    log(f"positions còn lại: {len(left)}; guard dừng.")
    sys.exit(0)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--duration", type=int, default=0, help="giây; 0 = chạy mãi")
    ap.add_argument("--interval", type=int, default=20, help="chu kỳ kiểm tra (giây)")
    args = ap.parse_args()

    if STOP_FILE.exists():
        log("STOP tồn tại từ trước — guard không chạy. Xoá STOP để chạy lại.")
        sys.exit(0)

    hedge_base = 0
    syms = symbols_from_params()
    log(f"guard start | coin={len(syms)} | duration={args.duration or 'vô hạn'}s")
    if not syms:
        log("CẢNH BÁO: chưa đọc được params; sẽ thử lại")

    active_since: dict[str, float] = {}
    open_seen = 0
    seen_fills: set[tuple] = set()
    fill_rows: list[dict] = []
    dead_count = 0
    feed_bad = 0
    feed_restarts = 0
    last_log = 0.0
    last_params_warn = 0.0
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
        syms_live = d.get("symbols") or []
        for s in syms_live:
            sym = s.get("symbol")
            if s.get("last_error"):
                msg = str(s["last_error"])
                if any(x in msg.lower() for x in ("taker", "close", "-2015", "kill")):
                    close_all(f"{sym}: {msg}")
            if s.get("active"):
                active_since.setdefault(sym, time.time())
                if time.time() - active_since[sym] > ACTIVE_LIMIT_S:
                    close_all(f"{sym} active >{ACTIVE_LIMIT_S}s")
            else:
                active_since.pop(sym, None)

        for f in (d.get("fills") or []):
            key = (f.get("time"), f.get("symbol"))
            if key in seen_fills:
                continue
            seen_fills.add(key)
            fill_rows.append(f)
            if not f.get("maker", True):
                close_all(f"maker=false {f.get('symbol')}")
            try:
                fee = float(f.get("fee", "0"))
                notional = float(f.get("p_fill", "0")) * float(f.get("qty", "0"))
                # Expected round trip is maker entry 2 bp + taker exit 5 bp = 7 bp.
                # Anything above 12 bp means we paid taker on entry (10 bp) or worse.
                if notional > 0 and fee / notional * 10000 > 12:
                    close_all(f"phí bất thường {f.get('symbol')} {fee}")
            except Exception:  # noqa: BLE001
                pass
            log(f"fill {f.get('symbol')} z={f.get('z')} disloc={f.get('disloc_bp')} "
                f"mo10={f.get('markout10')} mo60={f.get('markout60')} "
                f"fee={f.get('fee')} maker={f.get('maker')}")

        if len(fill_rows) >= FILL_MARKOUT_MIN_N:
            mo60 = sum(float(x.get("markout60", 0)) for x in fill_rows) / len(fill_rows)
            if mo60 < FILL_MARKOUT_LIMIT:
                close_all(f"markout60 trung bình {mo60:.1f}bp < {FILL_MARKOUT_LIMIT}")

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
                    close_all(f"vị thế mồ côi {p.get('symbol')} amt={amt}")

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
