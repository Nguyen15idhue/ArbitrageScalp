#!/usr/bin/env python3
"""Kiểm tra kết nối Binance USDⓈ-M futures: public + signed, không đặt lệnh."""
from __future__ import annotations

import hashlib
import hmac
import json
import statistics
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from decimal import Decimal
from pathlib import Path

for s in (sys.stdout, sys.stderr):
    try:
        s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

ROOT = Path(__file__).resolve().parent.parent
ENV = {}
for raw in (ROOT / ".env").read_text(encoding="utf-8").splitlines():
    line = raw.strip()
    if not line or line.startswith("#") or "=" not in line:
        continue
    k, v = line.split("=", 1)
    ENV[k.strip()] = v.strip().strip('"').strip("'")

BASE = ENV.get("BINANCE_FAPI_BASE_URL", "https://fapi.binance.com").rstrip("/")
KEY = ENV.get("BINANCE_API_KEY", "")
SECRET = ENV.get("BINANCE_API_SECRET", "")
RECV = int(ENV.get("BINANCE_RECV_WINDOW", "5000"))
SYMBOL = ENV.get("PROBE_SYMBOL", "ENAUSDT") or "ENAUSDT"
OFFSET = 0


def req(method: str, path: str, params: dict | None = None, signed: bool = False):
    params = {k: str(v) for k, v in (params or {}).items()}
    if signed:
        params["timestamp"] = str(int(time.time() * 1000 + OFFSET))
        params.setdefault("recvWindow", str(RECV))
    qs = urllib.parse.urlencode(params)
    url = BASE + path + (("?" + qs) if qs else "")
    headers = {"User-Agent": "ArbitrageScalp-binance-check/0.1", "Accept": "application/json"}
    if signed:
        sig = hmac.new(SECRET.encode(), qs.encode(), hashlib.sha256).hexdigest()
        url += ("&" if qs else "?") + "signature=" + sig
        headers["X-MBX-APIKEY"] = KEY
    request = urllib.request.Request(url, method=method, headers=headers)
    t0 = time.perf_counter()
    try:
        with urllib.request.urlopen(request, timeout=20) as r:
            body = r.read().decode("utf-8", "replace")
            return r.status, json.loads(body), (time.perf_counter() - t0) * 1000
    except urllib.error.HTTPError as e:
        body = e.read().decode("utf-8", "replace")
        try:
            data = json.loads(body)
        except json.JSONDecodeError:
            data = body
        return e.code, data, (time.perf_counter() - t0) * 1000


def line(t):
    print("\n=== " + t + " ===")


def show_error(prefix, status, data):
    print(f"{prefix}: HTTP {status} {data}")
    if isinstance(data, dict):
        code = data.get("code")
        if code == -2015:
            print("  Gợi ý: sai key/secret, futures API chưa bật, hoặc IP chưa whitelist.")
        elif code == -1021:
            print("  Gợi ý: lệch đồng hồ; cần NTP.")
        elif code == -2014:
            print("  Gợi ý: format key/signature sai.")


def main():
    global OFFSET
    if not KEY or not SECRET:
        print("Thiếu BINANCE_API_KEY / BINANCE_API_SECRET trong .env")
        return 2

    line("0. CẤU HÌNH")
    print(f"BASE   : {BASE}")
    print(f"KEY    : OK ({len(KEY)} ký tự)")
    print(f"SECRET : OK ({len(SECRET)} ký tự)")
    print(f"SYMBOL : {SYMBOL}")

    line("1. PUBLIC /time")
    offsets, lat = [], []
    for _ in range(4):
        before = time.time() * 1000
        status, data, ms = req("GET", "/fapi/v1/time")
        after = time.time() * 1000
        lat.append(ms)
        if status == 200:
            offsets.append(data["serverTime"] - (before + after) / 2)
        time.sleep(0.1)
    if not offsets:
        show_error("time", status, data)
        return 2
    OFFSET = statistics.median(offsets)
    print(f"offset server-local: {OFFSET:+.0f} ms")
    print(f"REST latency       : min {min(lat):.0f} / med {statistics.median(lat):.0f} / max {max(lat):.0f} ms")
    if abs(OFFSET) > 1000:
        print("!! Lệch > 1s, bật NTP/chrony.")

    line("2. PUBLIC exchangeInfo")
    status, data, ms = req("GET", "/fapi/v1/exchangeInfo", {"symbol": SYMBOL})
    if status != 200:
        show_error("exchangeInfo", status, data)
        return 2
    sym = next((x for x in data.get("symbols", []) if x.get("symbol") == SYMBOL), None)
    if not sym:
        print(f"Không thấy {SYMBOL}")
        return 2
    print(f"{SYMBOL}: status={sym.get('status')} contract={sym.get('contractType')} "
          f"pricePrecision={sym.get('pricePrecision')} qtyPrecision={sym.get('quantityPrecision')}")
    for f in sym.get("filters", []):
        print("  ", f.get("filterType"), {k: v for k, v in f.items() if k != "filterType"})

    line("3. SIGNED account")
    status, acc, ms = req("GET", "/fapi/v2/account", signed=True)
    if status != 200:
        show_error("account", status, acc)
        return 3
    for k in ("feeTier", "canTrade", "canDeposit", "canWithdraw", "multiAssetsMargin", "totalWalletBalance", "availableBalance"):
        print(f"  {k:18s} = {acc.get(k)}")
    for a in acc.get("assets", []):
        if a.get("asset") == "USDT":
            print(f"  USDT wallet={a.get('walletBalance')} available={a.get('availableBalance')} margin={a.get('marginBalance')}")
    nz = [p for p in acc.get("positions", []) if Decimal(str(p.get("positionAmt", "0"))) != 0]
    print(f"  positions mở      = {len(nz)}")
    for p in nz:
        print(f"    {p.get('symbol')} amt={p.get('positionAmt')} entry={p.get('entryPrice')} lev={p.get('leverage')}")

    line(f"4. SIGNED commissionRate {SYMBOL}")
    status, fee, ms = req("GET", "/fapi/v1/commissionRate", {"symbol": SYMBOL}, signed=True)
    if status == 200:
        mk = Decimal(str(fee.get("makerCommissionRate", "0"))) * 100
        tk = Decimal(str(fee.get("takerCommissionRate", "0"))) * 100
        print(f"  maker={mk}%  taker={tk}%")
    else:
        show_error("commissionRate", status, fee)

    line(f"5. SIGNED positionRisk {SYMBOL}")
    status, pr, ms = req("GET", "/fapi/v2/positionRisk", {"symbol": SYMBOL}, signed=True)
    if status == 200 and isinstance(pr, list) and pr:
        p = pr[0]
        for k in ("symbol", "positionAmt", "entryPrice", "markPrice", "unRealizedProfit", "leverage", "marginType", "positionSide"):
            print(f"  {k:18s} = {p.get(k)}")
    else:
        show_error("positionRisk", status, pr)

    line("6. SIGNED leverageBracket")
    status, lb, ms = req("GET", "/fapi/v1/leverageBracket", {"symbol": SYMBOL}, signed=True)
    if status == 200 and isinstance(lb, list) and lb:
        br = lb[0].get("brackets", [{}])[0]
        print(f"  max leverage bracket 1 = {br.get('initialLeverage')}x  notionalCap={br.get('notionalCap')}")
    else:
        show_error("leverageBracket", status, lb)

    print("\nTÓM TẮT: nếu account trả 200 và canTrade=true thì key futures + IP OK.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
