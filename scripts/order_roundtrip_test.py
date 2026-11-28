#!/usr/bin/env python3
"""
Đặt LIMIT_MAKER thật (mặc định $5) cách xa giá thị trường, kiểm tra trạng thái,
rồi hủy ngay. Nếu lỡ khớp -> đóng market ngay để không giữ vị thế.

Mặc định là DRY-RUN (chỉ /order/test). Phải thêm --confirm mới đặt lệnh thật.

Chạy:
  python scripts/order_roundtrip_test.py
  python scripts/order_roundtrip_test.py --confirm
  python scripts/order_roundtrip_test.py --confirm --symbol BTCUSDT --notional 5
"""

from __future__ import annotations

import argparse
import hashlib
import hmac
import json
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from decimal import Decimal, ROUND_CEILING, ROUND_DOWN
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ENV_FILE = ROOT / ".env"

for _stream in (sys.stdout, sys.stderr):
    try:
        _stream.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass


def load_env(path: Path) -> dict[str, str]:
    env: dict[str, str] = {}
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
RECV_WINDOW = int(ENV.get("MEXC_RECV_WINDOW", "5000"))
MAX_NOTIONAL = Decimal(ENV.get("SAFETY_MAX_NOTIONAL_USDT", "100"))

OFFSET_MS = 0.0


def log(msg: str = "") -> None:
    print(msg, flush=True)


def http(method: str, path: str, params: dict | None = None,
         signed: bool = False) -> tuple[int, dict | list | str]:
    params = dict(params or {})
    if signed:
        params["timestamp"] = int(time.time() * 1000 + OFFSET_MS)
        params.setdefault("recvWindow", RECV_WINDOW)
    qs = urllib.parse.urlencode(params)
    url = f"{BASE}{path}" + (f"?{qs}" if qs else "")
    if signed:
        sig = hmac.new(SECRET.encode(), qs.encode(), hashlib.sha256).hexdigest()
        url += f"&signature={sig}" if qs else f"signature={sig}"

    headers = {"Accept": "application/json", "User-Agent": "ArbitrageScalp-order-check/0.1"}
    if signed:
        headers["X-MEXC-APIKEY"] = KEY
    if method != "GET":
        headers["Content-Type"] = "application/json"

    req = urllib.request.Request(url, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            body = resp.read().decode("utf-8", "replace")
            try:
                return resp.status, json.loads(body)
            except json.JSONDecodeError:
                return resp.status, body
    except urllib.error.HTTPError as e:
        body = e.read().decode("utf-8", "replace")
        try:
            return e.code, json.loads(body)
        except json.JSONDecodeError:
            return e.code, body


def api_ok(status: int, data: dict | list | str) -> bool:
    if status != 200:
        return False
    if isinstance(data, dict):
        code = data.get("code")
        if code not in (None, 0, 200):
            return False
    return True


def fmt_dec(value: Decimal, places: int) -> str:
    return f"{value:.{places}f}"


def decimals_of(step: Decimal) -> int:
    exp = step.as_tuple().exponent
    return max(0, -int(exp))


def sync_clock() -> None:
    global OFFSET_MS
    offsets = []
    for _ in range(4):
        before = time.time() * 1000
        status, data = http("GET", "/api/v3/time")
        after = time.time() * 1000
        if status == 200 and isinstance(data, dict):
            offsets.append(data["serverTime"] - (before + after) / 2)
        time.sleep(0.1)
    if offsets:
        offsets.sort()
        OFFSET_MS = offsets[len(offsets) // 2]


def usdt_free() -> Decimal:
    status, data = http("GET", "/api/v3/account", signed=True)
    if not api_ok(status, data) or not isinstance(data, dict):
        return Decimal("-1")
    for b in data.get("balances", []):
        if b.get("asset") == "USDT":
            return Decimal(str(b.get("free", 0)))
    return Decimal("0")


def symbol_info(symbol: str) -> dict:
    status, data = http("GET", "/api/v3/exchangeInfo", {"symbol": symbol})
    if status != 200 or not isinstance(data, dict) or not data.get("symbols"):
        raise RuntimeError(f"exchangeInfo loi: HTTP {status} {data}")
    return data["symbols"][0]


def best_bid(symbol: str) -> Decimal:
    status, data = http("GET", "/api/v3/ticker/bookTicker", {"symbol": symbol})
    if status != 200 or not isinstance(data, dict):
        raise RuntimeError(f"bookTicker loi: HTTP {status} {data}")
    return Decimal(str(data["bidPrice"]))


def get_order(symbol: str, order_id: str) -> dict | None:
    status, data = http("GET", "/api/v3/order", {"symbol": symbol, "orderId": order_id}, signed=True)
    if api_ok(status, data) and isinstance(data, dict):
        return data
    return None


def cancel_order(symbol: str, order_id: str) -> tuple[bool, dict | list | str]:
    status, data = http("DELETE", "/api/v3/order", {"symbol": symbol, "orderId": order_id}, signed=True)
    return api_ok(status, data), data


def place_market_close(symbol: str, qty: Decimal, qty_places: int) -> bool:
    log(f"!! DONG MARKET: SELL {fmt_dec(qty, qty_places)} {symbol}")
    params = {
        "symbol": symbol,
        "side": "SELL",
        "type": "MARKET",
        "quantity": fmt_dec(qty, qty_places),
        "newClientOrderId": f"probeclose-{int(time.time() * 1000)}",
    }
    status, data = http("POST", "/api/v3/order", params, signed=True)
    log(f"   close response: HTTP {status} {data}")
    if api_ok(status, data):
        log("   -> Da gui lenh dong market.")
        return True
    log("   -> THAT BAI. KIEM TRA VI THE BANG TAY NGAY.")
    return False


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--symbol", default="BTCUSDT")
    ap.add_argument("--notional", default="5", help="USDT, toi thieu $5 cho BTC")
    ap.add_argument("--confirm", action="store_true", help="dat lenh THAT (khong co = dry-run)")
    args = ap.parse_args()

    if not KEY or not SECRET:
        log("Thieu MEXC_API_KEY / MEXC_API_SECRET trong .env")
        return 2

    target = Decimal(args.notional)
    symbol = args.symbol.upper()

    log(f"symbol   : {symbol}")
    log(f"notional : ~{target} USDT")
    log(f"mode     : {'THAT (--confirm)' if args.confirm else 'DRY-RUN (/order/test)'}")
    if target > MAX_NOTIONAL:
        log(f"ABORT: notional {target} > SAFETY_MAX_NOTIONAL_USDT {MAX_NOTIONAL}")
        return 2

    sync_clock()
    log(f"clock    : offset {OFFSET_MS:+.0f} ms")

    info = symbol_info(symbol)
    quote_prec = int(info.get("quotePrecision", 2))
    base_step = Decimal(str(info.get("baseSizePrecision", "0.000001")))
    qty_places = decimals_of(base_step)
    price_places = quote_prec
    log(f"precision: price {price_places} dp, qty {qty_places} dp (step {base_step})")

    bid = best_bid(symbol)
    log(f"best bid : {bid}")

    # Chọn mức giá xa nhất mà sàn chấp nhận (test trước, không đặt thật).
    chosen = None
    for mult in ("0.90", "0.95", "0.99"):
        price = (bid * Decimal(mult)).quantize(Decimal(1).scaleb(-price_places), rounding=ROUND_DOWN)
        qty = ((target / price) / base_step).to_integral_value(rounding=ROUND_CEILING) * base_step
        notional = (qty * price).quantize(Decimal("0.0001"))
        params = {
            "symbol": symbol,
            "side": "BUY",
            "type": "LIMIT_MAKER",
            "quantity": fmt_dec(qty, qty_places),
            "price": fmt_dec(price, price_places),
            "newClientOrderId": f"probetest-{int(time.time() * 1000)}",
        }
        status, data = http("POST", "/api/v3/order/test", params, signed=True)
        ok = api_ok(status, data)
        log(f"test {mult:5s} -> price {params['price']:>10s}, qty {params['quantity']:>10s}, "
            f"notional {notional} : {'OK' if ok else 'REJECT ' + str(data)}")
        if ok and chosen is None:
            chosen = (price, qty, notional, params)
        if ok:
            break

    if not chosen:
        log("ABORT: khong co muc gia nao duoc chap nhan.")
        return 3

    price, qty, notional, params = chosen
    log("")
    log(f"KE HOACH: BUY LIMIT_MAKER {qty} {symbol} @ {price} (~{notional} USDT)")

    if not args.confirm:
        log("DRY-RUN: chua dat lenh. Them --confirm de chay that.")
        return 0

    balance_before = usdt_free()
    log(f"USDT truoc: {balance_before}")

    # Dùng clientOrderId mới cho lệnh thật.
    params = dict(params)
    params["newClientOrderId"] = f"probe5-{int(time.time() * 1000)}"

    log("")
    log("DAT LENH THAT...")
    status, data = http("POST", "/api/v3/order", params, signed=True)
    log(f"HTTP {status} {data}")
    if not api_ok(status, data) or not isinstance(data, dict):
        log("-> Dat lenh that bai.")
        return 4

    order_id = str(data.get("orderId") or "")
    if not order_id:
        log("-> Khong co orderId trong response. Kiem tra lenh dang mo bang tay.")
        return 4
    log(f"orderId: {order_id}")

    # Đọc trạng thái ngay.
    od = get_order(symbol, order_id) or {}
    log(f"status sau dat: {od.get('status')} / executedQty={od.get('executedQty')}")

    executed = Decimal(str(od.get("executedQty", "0") or "0"))
    if executed == 0 and str(od.get("status", "")).upper() in {"FILLED", "PARTIALLY_FILLED"}:
        executed = Decimal(str(od.get("origQty", qty)))

    if executed > 0:
        log(f"!! LENH DA KHOP {executed} — dong market ngay.")
        place_market_close(symbol, executed, qty_places)
        return 5

    log("")
    log("HUY LENH...")
    ok, cancel_data = cancel_order(symbol, order_id)
    log(f"cancel: {'OK' if ok else 'LOI'} {cancel_data}")

    # Xác nhận trạng thái cuối.
    final_status = None
    for _ in range(10):
        od = get_order(symbol, order_id) or {}
        final_status = str(od.get("status", "")).upper()
        executed = Decimal(str(od.get("executedQty", "0") or "0"))
        if final_status == "CANCELED":
            break
        if executed > 0:
            log(f"!! Lenh khop truoc khi huy duoc: {executed} — dong market.")
            place_market_close(symbol, executed, qty_places)
            return 5
        time.sleep(0.2)

    log(f"status cuoi: {final_status}")

    if final_status != "CANCELED":
        ok2, data2 = cancel_order(symbol, order_id)
        log(f"cancel lan 2: {'OK' if ok2 else 'LOI'} {data2}")
        time.sleep(0.3)
        od = get_order(symbol, order_id) or {}
        final_status = str(od.get("status", "")).upper()
        log(f"status sau cancel lan 2: {final_status}")

    balance_after = usdt_free()
    log("")
    log(f"USDT sau  : {balance_after} (chenh {balance_after - balance_before})")

    if final_status == "CANCELED":
        log("-> OK: dat + huy thanh cong, khong giu vi the, chi phi 0.")
        return 0

    log("-> CANH BAO: trang thai khong phai CANCELED. Kiem tra lenh dang mo tren MEXC.")
    return 6


if __name__ == "__main__":
    sys.exit(main())
