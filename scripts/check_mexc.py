#!/usr/bin/env python3
"""
Kiểm chứng kết nối MEXC spot + phí API thực tế.

- Không in API key/secret.
- Không đặt lệnh thật: chỉ dùng /api/v3/order/test (nếu sàn hỗ trợ).
- Đọc phí từ /api/v3/account (makerCommission/takerCommission) va exchangeInfo.

Chạy:  python scripts/check_mexc.py
"""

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
from decimal import Decimal, ROUND_CEILING, ROUND_FLOOR
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ENV_FILE = ROOT / ".env"

# Console Windows (cp1258/cp437) khong encode duoc tieng Viet -> ep UTF-8.
for _stream in (sys.stdout, sys.stderr):
    try:
        _stream.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

TIMEOUT = 20


def load_env(path: Path) -> dict[str, str]:
    env: dict[str, str] = {}
    if not path.exists():
        return env
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        env[k.strip()] = v.strip().strip('"').strip("'")
    return env


ENV = load_env(ENV_FILE)
BASE = ENV.get("MEXC_BASE_URL", "https://api.mexc.com").rstrip("/")
KEY = ENV.get("MEXC_API_KEY", "")
SECRET = ENV.get("MEXC_API_SECRET", "")
RECV_WINDOW = ENV.get("MEXC_RECV_WINDOW", "5000")

CLOCK_OFFSET_MS = 0.0
FEE_INFO: dict[str, dict] = {}
APIKEY_INFO: dict | None = None


def http(method: str, path: str, params: dict | None = None,
         signed: bool = False, timeout: int = TIMEOUT) -> tuple[int, dict | list | str, float]:
    params = dict(params or {})
    if signed:
        params["timestamp"] = int(time.time() * 1000 + CLOCK_OFFSET_MS)
        params.setdefault("recvWindow", int(RECV_WINDOW))
    qs = urllib.parse.urlencode(params)
    url = f"{BASE}{path}" + (f"?{qs}" if qs else "")
    if signed:
        sig = hmac.new(SECRET.encode(), qs.encode(), hashlib.sha256).hexdigest()
        url += f"&signature={sig}" if qs else f"signature={sig}"

    headers = {"Accept": "application/json", "User-Agent": "ArbitrageScalp-probe-check/0.1"}
    if signed:
        headers["X-MEXC-APIKEY"] = KEY
    if method != "GET":
        headers["Content-Type"] = "application/json"

    req = urllib.request.Request(url, method=method, headers=headers)
    t0 = time.perf_counter()
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            body = resp.read().decode("utf-8", "replace")
            ms = (time.perf_counter() - t0) * 1000
            try:
                return resp.status, json.loads(body), ms
            except json.JSONDecodeError:
                return resp.status, body, ms
    except urllib.error.HTTPError as e:
        body = e.read().decode("utf-8", "replace")
        ms = (time.perf_counter() - t0) * 1000
        try:
            return e.code, json.loads(body), ms
        except json.JSONDecodeError:
            return e.code, body, ms


def line(title: str) -> None:
    print(f"\n=== {title} ===")


def fmt(x: float | None, nd: int = 1) -> str:
    return "n/a" if x is None else f"{x:.{nd}f}"


def check_env() -> bool:
    line("0. CẤU HÌNH")
    print(f".env                : {ENV_FILE}")
    print(f"MEXC_BASE_URL       : {BASE}")
    print(f"API key             : {'OK, ' + str(len(KEY)) + ' ky tu' if KEY else 'TRONG'}")
    print(f"API secret          : {'OK, ' + str(len(SECRET)) + ' ky tu' if SECRET else 'TRONG'}")
    print(f"recvWindow          : {RECV_WINDOW} ms")
    if not KEY or not SECRET:
        print("-> THIEU KEY. Dung lai.")
        return False
    return True


def check_time() -> float:
    line("1. ĐỒNG HỒ SERVER (/api/v3/time)")
    offsets, latencies = [], []
    for _ in range(5):
        local_before = time.time() * 1000
        status, data, ms = http("GET", "/api/v3/time")
        local_after = time.time() * 1000
        latencies.append(ms)
        if status == 200 and isinstance(data, dict) and "serverTime" in data:
            local_mid = (local_before + local_after) / 2
            offsets.append(data["serverTime"] - local_mid)
        time.sleep(0.15)

    if not offsets:
        print(f"-> KHONG lay duoc serverTime (status {status}, body {data})")
        return 0.0

    global CLOCK_OFFSET_MS
    CLOCK_OFFSET_MS = statistics.median(offsets)
    print(f"offset server-local : {CLOCK_OFFSET_MS:+.0f} ms (median 5 lan)")
    print(f"REST latency        : min {min(latencies):.0f} / med {statistics.median(latencies):.0f} / max {max(latencies):.0f} ms")
    if abs(CLOCK_OFFSET_MS) > 1000:
        print("-> CANH BAO: lech > 1s, can bat NTP/chrony.")
    else:
        print("-> OK: lech < 1s (recvWindow 5000ms).")
    return CLOCK_OFFSET_MS


def get_symbol_info(symbol: str) -> dict | None:
    status, data, ms = http("GET", "/api/v3/exchangeInfo", {"symbol": symbol})
    if status != 200 or not isinstance(data, dict):
        print(f"-> exchangeInfo loi: HTTP {status} {data}")
        return None
    symbols = data.get("symbols", [])
    if not symbols:
        print(f"-> Khong tim thay symbol {symbol}")
        return None
    return symbols[0]


def show_fee_from_exchange_info() -> None:
    line("2. PHÍ TRẢ VỀ TỪ exchangeInfo (cấp symbol)")
    status, data, ms = http("GET", "/api/v3/exchangeInfo", {"symbol": "BTCUSDT"})
    if status != 200 or not isinstance(data, dict):
        print(f"-> Loi HTTP {status}: {data}")
        return
    symbols = data.get("symbols") or []
    if not symbols:
        print("-> Khong co symbol nao trong response.")
        return
    sym = symbols[0]
    keys = ["makerCommission", "takerCommission", "buyerCommission", "sellerCommission"]
    found = {k: sym.get(k) for k in keys if k in sym}
    print(f"HTTP {status}, {ms:.0f} ms, symbol={sym.get('symbol')}")
    if found:
        for k, v in found.items():
            print(f"  {k:18s} = {v}")
        print("  (Phí API theo symbol — khớp với /api/v3/tradeFee.)")
    else:
        print("  Symbol KHONG tra ve truong phi nao.")


def show_account() -> dict | None:
    line("3. TÀI KHOẢN CÓ KÝ (/api/v3/account)")
    status, data, ms = http("GET", "/api/v3/account", signed=True)
    print(f"HTTP {status}, {ms:.0f} ms")
    if status != 200 or not isinstance(data, dict):
        print(f"-> LOI: {data}")
        print("   Goi y: kiem tra IP whitelist, quyen key, secret, dong ho.")
        return None

    for k in ["canTrade", "canWithdraw", "canDeposit", "accountType",
              "makerCommission", "takerCommission", "buyerCommission", "sellerCommission"]:
        if k in data:
            print(f"  {k:18s} = {data[k]}")

    balances = data.get("balances", []) or []
    nonzero = [b for b in balances if Decimal(str(b.get("free", 0))) + Decimal(str(b.get("locked", 0))) > 0]
    usdt = next((b for b in balances if b.get("asset") == "USDT"), None)
    if usdt:
        free = Decimal(str(usdt.get("free", 0)))
        locked = Decimal(str(usdt.get("locked", 0)))
        print(f"  USDT               = free {free} + locked {locked} = {free + locked}")
    print(f"  So asset co so du  = {len(nonzero)}")

    if data.get("makerCommission") is None:
        print("  -> /account KHONG tra makerCommission. Can do phi bang 1 fill nho de xac nhan.")
    return data


def best_bid_ask(symbol: str) -> tuple[Decimal, Decimal] | None:
    status, data, ms = http("GET", "/api/v3/ticker/bookTicker", {"symbol": symbol})
    if status != 200 or not isinstance(data, dict):
        print(f"-> bookTicker loi: HTTP {status} {data}")
        return None
    return Decimal(str(data["bidPrice"])), Decimal(str(data["askPrice"]))


def round_to_step(value: Decimal, step: Decimal, mode=ROUND_FLOOR) -> Decimal:
    return (value / step).to_integral_value(rounding=mode) * step


def test_order(symbol: str = "BTCUSDT") -> None:
    line("4. ORDER TEST — KHÔNG ĐẶT LỆNH THẬT (/api/v3/order/test)")
    info = get_symbol_info(symbol)
    if not info:
        return

    filters = {f.get("filterType"): f for f in info.get("filters", [])}
    tick = Decimal(str(filters.get("PRICE_FILTER", {}).get("tickSize", "0.01")))
    step = Decimal(str(filters.get("LOT_SIZE", {}).get("stepSize", "0.00001")))
    min_qty = Decimal(str(filters.get("LOT_SIZE", {}).get("minQty", "0")))
    min_notional = Decimal("5")
    for name in ("NOTIONAL", "MIN_NOTIONAL"):
        if name in filters:
            min_notional = Decimal(str(filters[name].get("minNotional", min_notional)))
            break

    print(f"symbol {symbol}: tickSize={tick}, stepSize={step}, minQty={min_qty}, minNotional={min_notional}")

    book = best_bid_ask(symbol)
    if not book:
        return
    bid, ask = book
    print(f"best bid/ask        : {bid} / {ask}")

    # Mua o 50% gia thi truong -> LIMIT_MAKER chac chan khong khop, chi test chu ky/quyen.
    price = round_to_step(bid * Decimal("0.5"), tick, ROUND_FLOOR)
    qty = round_to_step(min_notional / price, step, ROUND_CEILING)
    if qty < min_qty:
        qty = min_qty
    if qty * price < min_notional:
        qty = round_to_step(min_notional / price, step, ROUND_CEILING)

    params = {
        "symbol": symbol,
        "side": "BUY",
        "type": "LIMIT_MAKER",
        "quantity": format(qty.normalize(), "f"),
        "price": format(price.normalize(), "f"),
        "newClientOrderId": f"probecheck-{int(time.time())}",
    }
    print(f"test params         : {params} (notional ~{qty * price:.2f} USDT)")
    status, data, ms = http("POST", "/api/v3/order/test", params, signed=True)
    print(f"HTTP {status}, {ms:.0f} ms")
    if status == 200:
        print(f"-> OK: chu ky + quyen dat lenh + filter deu hop le. Response: {data}")
    else:
        print(f"-> LOI: {data}")
        if isinstance(data, dict):
            code = str(data.get("code", ""))
            if code in {"700003", "10002", "-1021"}:
                print("   Goi y: timestamp/recvWindow -> dong bo lai dong ho.")
            elif code in {"700002", "10072", "10073"}:
                print("   Goi y: chu ky sai hoac thieu quyen Spot Trade.")
            elif code in {"10072", "700006"}:
                print("   Goi y: IP chua nam trong whitelist.")


def show_api_key_info() -> dict | None:
    line("3b. QUYỀN CỦA API KEY (/api/v3/apiKeyInfo)")
    global APIKEY_INFO
    status, data, ms = http("GET", "/api/v3/apiKeyInfo", {"accessKey": KEY}, signed=True)
    print(f"HTTP {status}, {ms:.0f} ms")
    if status != 200 or not isinstance(data, dict):
        print(f"-> LOI: {data}")
        return None

    perms = sorted(p for p in str(data.get("permissions", "")).split(",") if p)
    withdraw = [p for p in perms if p.startswith("SPOT_WITHDRAW")]
    transfer = [p for p in perms if p.startswith("SPOT_TRANSFER")]

    print(f"  note              = {data.get('note')}")
    print(f"  status            = {data.get('status')}")
    print(f"  remainingValidity = {data.get('remainingValidity')} ngay (-999 = vinh vien)")
    print(f"  ipWhiteList       = {data.get('ipWhiteList')!r}")
    print(f"  permissions       = {', '.join(perms)}")

    if withdraw:
        print("  !! CANH BAO: key CO quyen RUT TIEN: " + ", ".join(withdraw))
    else:
        print("  OK: key KHONG co quyen rut tien (khong co SPOT_WITHDRAW_*).")
    if transfer:
        print("  Luu y: key co quyen chuyen tien noi bo: " + ", ".join(transfer))
    if not str(data.get("ipWhiteList", "")).strip():
        print("  Luu y: chua dat IP whitelist -> key chi co hieu luc 90 ngay.")
    APIKEY_INFO = data
    return data


def trade_fee_endpoints() -> None:
    line("5. PHÍ API THEO SYMBOL (/api/v3/tradeFee)")
    for sym in ["BTCUSDT", "ETHUSDT", "SEIUSDT", "ADAUSDT"]:
        status, data, ms = http("GET", "/api/v3/tradeFee", {"symbol": sym}, signed=True)
        print(f"{sym:8s} -> HTTP {status}  {data}")
        if status == 200 and isinstance(data, dict) and isinstance(data.get("data"), dict):
            FEE_INFO[sym] = data["data"]
    line("5b. CÁC ENDPOINT PHÍ KHÁC (nếu có)")
    for path in ["/api/v3/rebate/taxQuery", "/api/v3/commission"]:
        status, data, ms = http("GET", path, signed=True)
        text = str(data)[:220]
        print(f"GET {path:24s} -> HTTP {status}  {text}")


def main() -> int:
    if not check_env():
        return 2
    check_time()
    show_fee_from_exchange_info()
    acc = show_account()
    show_api_key_info()
    test_order("BTCUSDT")
    trade_fee_endpoints()

    line("TÓM TẮT")
    fee = FEE_INFO.get("BTCUSDT")
    if fee:
        mk = float(fee.get("makerCommission", 0))
        tk = float(fee.get("takerCommission", 0))
        print(f"Phí API (tradeFee/BTCUSDT): maker {mk * 100:.4f}% / taker {tk * 100:.4f}%")
        if mk > 0:
            print("-> CANH BAO: maker > 0 -> chi phi probe tang, phai tinh lai ngan sach.")
        else:
            print("-> Maker 0%: khop tai lieu thiet ke (khong phai 0,06% nhu thong bao chung).")
    elif acc:
        print("Khong doc duoc phi tu tradeFee -> can 1 fill nho de do phi thuc te.")

    if APIKEY_INFO:
        print()
        perms = str(APIKEY_INFO.get("permissions", "")).split(",")
        if any(p.startswith("SPOT_WITHDRAW") for p in perms):
            print("!! NGUY HIEM: key CO quyen RUT TIEN. Tat Withdraw tren MEXC ngay.")
        else:
            print("OK: key KHONG co quyen rut tien (da kiem tra /api/v3/apiKeyInfo).")
        if not str(APIKEY_INFO.get("ipWhiteList", "")).strip():
            print("Luu y: chua dat IP whitelist -> key het han sau "
                  f"{APIKEY_INFO.get('remainingValidity')} ngay.")
    elif acc:
        print()
        print("Luu y: canWithdraw trong /account la co tai khoan, KHONG phai quyen key.")
        print("Khong doc duoc /api/v3/apiKeyInfo de xac minh quyen key.")

    if acc:
        usdt = next((b for b in acc.get("balances", []) if b.get("asset") == "USDT"), None)
        if usdt:
            free = Decimal(str(usdt.get("free", 0)))
            if free < Decimal("100"):
                print(f"USDT {free} < $100 (B1.2) — da chap nhan giu nguyen; "
                      "du cho ton kho $60–80 + phi ~$12.")
            else:
                print(f"OK: so du USDT {free} >= $100.")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        sys.exit(130)
