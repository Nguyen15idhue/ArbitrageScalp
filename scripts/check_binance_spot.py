#!/usr/bin/env python3
"""Phân biệt lỗi -2015: spot key, futures permission, IP whitelist."""
from __future__ import annotations

import hashlib
import hmac
import json
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

for s in (sys.stdout, sys.stderr):
    try:
        s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

ENV = {}
for raw in (Path(__file__).resolve().parent.parent / ".env").read_text(encoding="utf-8").splitlines():
    line = raw.strip()
    if line and not line.startswith("#") and "=" in line:
        k, v = line.split("=", 1)
        ENV[k.strip()] = v.strip().strip('"').strip("'")

KEY = ENV["BINANCE_API_KEY"]
SECRET = ENV["BINANCE_API_SECRET"]
RECV = int(ENV.get("BINANCE_RECV_WINDOW", "5000"))


def call(base, path, params=None, signed=False):
    params = {k: str(v) for k, v in (params or {}).items()}
    if signed:
        params["timestamp"] = str(int(time.time() * 1000))
        params.setdefault("recvWindow", str(RECV))
    qs = urllib.parse.urlencode(params)
    url = base + path + (("?" + qs) if qs else "")
    headers = {"User-Agent": "ArbitrageScalp-key-check/0.1"}
    if signed:
        sig = hmac.new(SECRET.encode(), qs.encode(), hashlib.sha256).hexdigest()
        url += ("&" if qs else "?") + "signature=" + sig
        headers["X-MBX-APIKEY"] = KEY
    req = urllib.request.Request(url, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return r.status, json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read().decode())
        except Exception:
            return e.code, {}


def show(name, status, data):
    print(f"{name}: HTTP {status} {json.dumps(data, ensure_ascii=False)[:400]}")


spot = "https://api.binance.com"
fapi = ENV.get("BINANCE_FAPI_BASE_URL", "https://fapi.binance.com").rstrip("/")

s, d = call(spot, "/api/v3/account", signed=True)
show("SPOT /api/v3/account", s, d)
if s == 200:
    print("  canTrade=", d.get("canTrade"), "canWithdraw=", d.get("canWithdraw"), "canDeposit=", d.get("canDeposit"))
    usdt = next((b for b in d.get("balances", []) if b.get("asset") == "USDT"), None)
    print("  USDT=", usdt)

s, d = call(spot, "/sapi/v1/account/apiRestrictions", signed=True)
show("SPOT apiRestrictions", s, d)
if s == 200:
    for k in ("ipRestrict", "createTime", "enableReading", "enableSpotAndMarginTrading",
              "enableWithdrawals", "enableInternalTransfer", "enableFutures", "enableMargin",
              "enableVanillaOptions", "permitsUniversalTransfer"):
        if k in d:
            print(f"  {k} = {d[k]}")

s, d = call(fapi, "/fapi/v2/account", signed=True)
show("FUTURES /fapi/v2/account", s, d)

s, d = call(fapi, "/fapi/v1/commissionRate", {"symbol": "ENAUSDT"}, signed=True)
show("FUTURES commissionRate", s, d)
