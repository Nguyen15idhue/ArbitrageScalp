#!/usr/bin/env python3
"""Phase 1b: backtest đảo chân, lọc dislocation perp-led (0.6/0.7/0.8) + baseline."""
from __future__ import annotations

import concurrent.futures as cf
import json
import math
import sys
import time
import urllib.request
from pathlib import Path

import numpy as np
import pandas as pd

for s in (sys.stdout, sys.stderr):
    try:
        s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

COINS = ["ENAUSDT", "HYPEUSDT", "PUMPUSDT", "ADAUSDT", "SEIUSDT", "ORDIUSDT"]
DAYS = 30
UA = {"User-Agent": "ArbitrageScalp-backtest/0.1"}
M = "https://api.mexc.com"
B = "https://fapi.binance.com"
OUT = Path("reports/phase1-backtest")
OUT.mkdir(parents=True, exist_ok=True)

FEE_PERP = 2.0          # bp entry + 2 bp exit
FEE_SPOT = 5.0          # bp entry + 5 bp exit
SPOT_HALF_SPREAD = 3.0  # bp
PERP_HALF_SPREAD = 0.85 # bp
MAX_HOLD = 60
COOLDOWN = 15


def get(url):
    req = urllib.request.Request(url, headers=UA)
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.load(r)


def mexc_klines(sym, start, end):
    out, cur = [], start
    while cur < end:
        ce = min(cur + 500 * 60000 - 1, end)
        d = get(f"{M}/api/v3/klines?symbol={sym}&interval=1m&startTime={cur}&endTime={ce}&limit=500")
        if not d:
            break
        out.extend(d)
        cur = ce + 1
    return out


def bin_klines(sym, start, end):
    out, cur = [], start
    while cur < end:
        ce = min(cur + 1500 * 60000 - 1, end)
        d = get(f"{B}/fapi/v1/klines?symbol={sym}&interval=1m&startTime={cur}&endTime={ce}&limit=1500")
        if not d:
            break
        out.extend(d)
        cur = ce + 1
    return out


def load(sym, start, end, now):
    mk = mexc_klines(sym, start, end)
    bk = bin_klines(sym, start, end)
    ms = pd.DataFrame({"t": [int(x[0]) for x in mk], "spot": [float(x[4]) for x in mk],
                       "sh": [float(x[2]) for x in mk], "sl": [float(x[3]) for x in mk],
                       "sc": [int(x[6]) for x in mk]})
    bs = pd.DataFrame({"t": [int(x[0]) for x in bk], "perp": [float(x[4]) for x in bk],
                       "ph": [float(x[2]) for x in bk], "pl": [float(x[3]) for x in bk],
                       "pc": [int(x[6]) for x in bk]})
    df = ms.merge(bs, on="t", how="inner")
    df = df[(df.spot > 0) & (df.perp > 0) & (df.sc < now) & (df.pc < now)]
    df = df.drop_duplicates("t").sort_values("t").reset_index(drop=True)
    df["basis_bp"] = (df.perp / df.spot - 1) * 10000
    return df


def simulate(df, ratio_thr):
    x = df.basis_bp.to_numpy()
    med, sd = float(np.median(x)), float(np.std(x, ddof=1))
    if sd <= 0:
        return []
    z = (x - med) / sd
    n = len(df)
    trades = []
    i = 10
    while i < n - 2:
        if z[i] < 3:
            i += 1
            continue
        a = math.log(df.perp.iloc[i] / df.perp.iloc[i - 10])
        b = math.log(df.spot.iloc[i] / df.spot.iloc[i - 10])
        den = abs(a) + abs(b)
        ratio = abs(a) / den if den > 0 else 0.5
        if ratio_thr is not None and ratio <= ratio_thr:
            i += 1
            continue
        # GTX fill: high 1m kế tiếp >= ask (upper bound)
        perp_ask = df.perp.iloc[i] * (1 + PERP_HALF_SPREAD / 10000)
        if df.ph.iloc[i + 1] < perp_ask:
            i += 1
            continue
        spot_entry = df.spot.iloc[i] * (1 + SPOT_HALF_SPREAD / 10000)
        perp_entry = perp_ask
        # hold đến z<=0 hoặc max
        j = i + 1
        end = min(n - 1, i + MAX_HOLD)
        while j <= end:
            if z[j] <= 0:
                break
            j += 1
        if j > end:
            j = end
        spot_exit = df.spot.iloc[j] * (1 - SPOT_HALF_SPREAD / 10000)
        perp_exit = df.perp.iloc[j] * (1 - PERP_HALF_SPREAD / 10000)
        gross = ((spot_exit / spot_entry - 1) + (perp_entry / perp_exit - 1)) * 10000
        hold = j - i
        funding = 0.245 * hold / 240.0
        net = gross - FEE_PERP * 2 - FEE_SPOT * 2 - funding
        trades.append({"entry_i": i, "exit_i": j, "hold_min": hold, "ratio": ratio,
                       "z": float(z[i]), "gross_bp": gross, "funding_bp": funding, "net_bp": net})
        i = j + COOLDOWN
    return trades


def summary(name, trades):
    if not trades:
        return {"name": name, "n": 0}
    v = np.array([t["net_bp"] for t in trades])
    eq = np.cumsum(v)
    dd = float(np.max(np.maximum.accumulate(eq) - eq)) if len(eq) else 0.0
    return {"name": name, "n": len(v), "mean_bp": float(np.mean(v)), "median_bp": float(np.median(v)),
            "win_pct": float((v > 0).mean() * 100), "sum_bp": float(np.sum(v)),
            "avg_hold": float(np.mean([t["hold_min"] for t in trades])), "max_dd_bp": dd}


def main():
    now = int(time.time() * 1000)
    end = (now // 60000) * 60000
    start = end - DAYS * 86400000
    print(f"Phase 1b: {DAYS} ngày, {len(COINS)} coin")
    all_rows, per_coin = [], []
    thresholds = [None, 0.6, 0.7, 0.8]
    with cf.ThreadPoolExecutor(max_workers=3) as ex:
        futs = {ex.submit(load, c, start, end, now): c for c in COINS}
        for fu in cf.as_completed(futs):
            sym = futs[fu]
            df = fu.result()
            for thr in thresholds:
                tr = simulate(df, thr)
                label = "baseline" if thr is None else f"ratio>{thr}"
                s = summary(f"{sym}|{label}", tr)
                s["coin"] = sym
                s["filter"] = label
                per_coin.append(s)
                for t in tr:
                    all_rows.append({"coin": sym, "filter": label, **t})
            print(f"{sym}: bars={len(df)} done")

    all_df = pd.DataFrame(all_rows)
    all_df.to_csv(OUT / "trades.csv", index=False)
    pc = pd.DataFrame(per_coin)
    pc.to_csv(OUT / "per_coin.csv", index=False)

    print("\n## Theo filter (gộp coin)")
    for label in ["baseline", "ratio>0.6", "ratio>0.7", "ratio>0.8"]:
        g = all_df[all_df["filter"] == label]
        if len(g) == 0:
            print(f"{label:10s}: 0 trades")
            continue
        v = g.net_bp.to_numpy()
        coins_pos = sum(1 for c in COINS if len(g[g.coin == c]) > 0 and g[g.coin == c].net_bp.mean() > 0)
        print(f"{label:10s}: n={len(v):4d} mean={v.mean():7.2f}bp median={np.median(v):7.2f}bp "
              f"win={np.mean(v>0)*100:5.1f}% coin_pos={coins_pos}/{len(COINS)}")

    print("\n## Chi tiết theo coin (ratio>0.6)")
    g = all_df[all_df["filter"] == "ratio>0.6"]
    print(f"{'coin':<10} {'n':>4} {'mean':>8} {'median':>8} {'win%':>6} {'sum':>8} {'dd':>8} {'hold':>5}")
    for c in COINS:
        x = g[g.coin == c]
        if len(x) == 0:
            print(f"{c:<10} 0")
            continue
        v = x.net_bp.to_numpy()
        eq = np.cumsum(v)
        dd = float(np.max(np.maximum.accumulate(eq) - eq)) if len(eq) else 0
        print(f"{c:<10} {len(v):4d} {v.mean():8.2f} {np.median(v):8.2f} {np.mean(v>0)*100:6.1f} "
              f"{v.sum():8.1f} {dd:8.1f} {x.hold_min.mean():5.0f}")

    summary_obj = {"days": DAYS, "coins": COINS,
                   "note": "fill = high 1m next >= ask (upper bound); fees 14bp; spot spread 6bp; funding included",
                   "filters": {}}
    for label in ["baseline", "ratio>0.6", "ratio>0.7", "ratio>0.8"]:
        g = all_df[all_df["filter"] == label]
        if len(g):
            v = g.net_bp.to_numpy()
            summary_obj["filters"][label] = {"n": int(len(v)), "mean_bp": float(v.mean()),
                                             "median_bp": float(np.median(v)),
                                             "win_pct": float((v > 0).mean() * 100)}
    (OUT / "summary.json").write_text(json.dumps(summary_obj, indent=2, ensure_ascii=False), encoding="utf-8")
    print(f"\nĐã lưu {OUT}")


if __name__ == "__main__":
    main()
