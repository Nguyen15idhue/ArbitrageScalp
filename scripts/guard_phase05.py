#!/usr/bin/env python3
"""Guard Phase 0.5: tự theo dõi, đóng vị thế/dừng/restart khi bất thường. Chạy 3600s."""
from __future__ import annotations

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

KEY = ENV["BINANCE_API_KEY"]
SECRET = ENV["BINANCE_API_SECRET"]
BASE = ENV.get("BINANCE_FAPI_BASE_URL", "https://fapi.binance.com").rstrip("/")
RECV = int(ENV.get("BINANCE_RECV_WINDOW", "5000"))
SYMBOLS = "ENAUSDT,HYPEUSDT,SEIUSDT,ORDIUSDT,PUMPUSDT,ADAUSDT,SUIUSDT,APTUSDT,ARBUSDT,OPUSDT"
DURATION = 3600
LOG = ROOT / "logs" / "guard.log"
API = "http://127.0.0.1:8080/api/summary"


def log(msg):
    line = f"{time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())} {msg}"
    print(line, flush=True)
    with LOG.open("a", encoding="utf-8") as f:
        f.write(line + "\n")


def binance(method, path, params=None, signed=False):
    params = {k: str(v) for k, v in (params or {}).items()}
    if signed:
        params["timestamp"] = str(int(time.time() * 1000))
        params.setdefault("recvWindow", str(RECV))
    qs = urllib.parse.urlencode(params)
    url = BASE + path + (("?" + qs) if qs else "")
    headers = {"User-Agent": "Phase05Guard/0.1"}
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
    except Exception as e:
        return {"error": str(e)}


def alive():
    return subprocess.run(["pgrep", "-x", "perpscan"], capture_output=True).returncode == 0


def restart():
    log("restart perpscan")
    logf = open(ROOT / "logs" / "perpscan.out", "a", encoding="utf-8")
    cmd = ["setsid", "-f", "./perpscan", "--symbols", SYMBOLS, "--size", "5",
           "--per-symbol", "5", "--minutes", "480", "--max-active", "3",
           "--params", "data/signal_params.json", "--listen", ":8080"]
    env = dict(os.environ)
    env["WEB_ADDR"] = ":8080"
    subprocess.Popen(cmd, cwd=str(ROOT), env=env, stdout=logf, stderr=logf)
    time.sleep(4)


def close_all(reason):
    log(f"STOP/FLATTEN: {reason}")
    subprocess.run(["pkill", "-INT", "-x", "perpscan"], capture_output=True)
    time.sleep(5)
    subprocess.run(["pkill", "-TERM", "-x", "perpscan"], capture_output=True)
    time.sleep(1)

    s, orders = binance("GET", "/fapi/v1/openOrders", signed=True)
    if s == 200 and isinstance(orders, list):
        for o in orders:
            binance("DELETE", "/fapi/v1/order", {"symbol": o["symbol"], "orderId": o["orderId"]}, signed=True)
        log(f"cancel open orders: {len(orders)}")

    s, pos = binance("GET", "/fapi/v2/positionRisk", signed=True)
    if s == 200 and isinstance(pos, list):
        for p in pos:
            try:
                amt = float(p.get("positionAmt", "0"))
            except Exception:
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
    log(f"positions còn lại: {len(left)}")
    log("guard dừng.")
    sys.exit(0)


def main():
    log(f"guard start {DURATION}s")
    active_since = {}
    open_seen = 0
    seen_fills = set()
    fill_rows = []
    dead_count = 0
    feed_bad = 0
    feed_restarts = 0
    end = time.time() + DURATION
    last_log = 0

    while time.time() < end:
        d = dashboard()
        if "error" in d:
            dead_count += 1
            if dead_count >= 3:
                if alive():
                    log("dashboard down nhưng process sống; chờ")
                else:
                    restart()
                dead_count = 0
            time.sleep(20)
            continue
        dead_count = 0
        if not alive():
            restart()

        feed = d.get("feed") or {}
        s_age = feed.get("spot_last_age_ms")
        p_age = feed.get("perp_last_age_ms")
        feed_dead = s_age is None or p_age is None or s_age > 60000 or p_age > 60000
        if feed_dead:
            feed_bad += 1
            if feed_bad >= 3:
                feed_restarts += 1
                log(f"feed chết: spot_age={s_age} perp_age={p_age} -> restart lần {feed_restarts}")
                if feed_restarts > 3:
                    close_all("feed WebSocket không phục hồi sau 3 lần restart")
                subprocess.run(["pkill", "-INT", "-x", "perpscan"], capture_output=True)
                time.sleep(2)
                restart()
                feed_bad = 0
        else:
            feed_bad = 0

        ov = d.get("overview", {})
        syms = d.get("symbols") or []
        for s in syms:
            sym = s.get("symbol")
            if s.get("last_error"):
                msg = str(s["last_error"])
                if any(x in msg.lower() for x in ("taker", "close", "-2015", "kill")):
                    close_all(f"{sym}: {msg}")
            if s.get("active"):
                active_since.setdefault(sym, time.time())
                if time.time() - active_since[sym] > 180:
                    close_all(f"{sym} active >180s")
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
                if notional > 0 and fee / notional * 10000 > 4:
                    close_all(f"fee bất thường {f.get('symbol')} {fee}")
            except Exception:
                pass
            log(f"fill {f.get('symbol')} z={f.get('z')} mo10={f.get('markout10')} mo60={f.get('markout60')} fee={f.get('fee')} maker={f.get('maker')}")

        if len(fill_rows) >= 10:
            mo60 = sum(float(x.get("markout60", 0)) for x in fill_rows) / len(fill_rows)
            if mo60 < -10:
                close_all(f"markout60 trung bình {mo60:.1f}bp < -10")

        s, orders = binance("GET", "/fapi/v1/openOrders", signed=True)
        n = len(orders) if s == 200 and isinstance(orders, list) else 0
        if n > 0:
            open_seen += 1
            if open_seen >= 3:
                for o in orders:
                    binance("DELETE", "/fapi/v1/order", {"symbol": o["symbol"], "orderId": o["orderId"]}, signed=True)
                log(f"cancel open orders treo: {n}")
                open_seen = 0
        else:
            open_seen = 0

        s, pos = binance("GET", "/fapi/v2/positionRisk", signed=True)
        if s == 200 and isinstance(pos, list):
            for p in pos:
                try:
                    amt = abs(float(p.get("positionAmt", "0")))
                except Exception:
                    continue
                if amt > 0 and p.get("symbol") not in active_since:
                    close_all(f"vị thế mồ côi {p.get('symbol')} amt={amt}")

        if time.time() - last_log >= 120:
            log(f"ok z_ge3={ov.get('z_ge3')} attempts={ov.get('attempts')} fills={ov.get('fills')} "
                f"active={ov.get('active')} spot_age={s_age} perp_age={p_age}")
            last_log = time.time()
        time.sleep(20)
    log("guard hết 1 giờ; perpscan vẫn chạy nếu không có sự cố.")


if __name__ == "__main__":
    main()
