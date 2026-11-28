#!/usr/bin/env python3
"""Phase -1: phân rã dislocation perp-led vs spot-led cho 6 coin, 30 ngày."""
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
UA = {"User-Agent": "ArbitrageScalp-dislocation/0.1"}
M = "https://api.mexc.com"
B = "https://fapi.binance.com"
OUT = Path("reports/phase-minus1-dislocation")
OUT.mkdir(parents=True, exist_ok=True)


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


def analyze_coin(sym, start, end, now):
    mk = mexc_klines(sym, start, end)
    bk = bin_klines(sym, start, end)
    ms = pd.DataFrame({"t": [int(x[0]) for x in mk], "spot": [float(x[4]) for x in mk],
                       "sc": [int(x[6]) for x in mk]})
    bs = pd.DataFrame({"t": [int(x[0]) for x in bk], "perp": [float(x[4]) for x in bk],
                       "pc": [int(x[6]) for x in bk]})
    df = ms.merge(bs, on="t", how="inner")
    df = df[(df.spot > 0) & (df.perp > 0) & (df.sc < now) & (df.pc < now)]
    df = df.drop_duplicates("t").sort_values("t").reset_index(drop=True)
    df["basis_bp"] = (df.perp / df.spot - 1) * 10000
    x = df.basis_bp.to_numpy()
    med, sd = float(np.median(x)), float(np.std(x, ddof=1))
    if sd <= 0:
        return sym, [], {"error": "sd=0"}
    z = (x - med) / sd
    episodes = []
    in_ep = False
    for i in range(10, len(df) - 1):
        if z[i] >= 3 and not in_ep:
            in_ep = True
            a = math.log(df.perp.iloc[i] / df.perp.iloc[i - 10])
            b = math.log(df.spot.iloc[i] / df.spot.iloc[i - 10])
            denom = abs(a) + abs(b)
            ratio = abs(a) / denom if denom > 0 else 0.5
            episodes.append({"coin": sym, "t": int(df.t.iloc[i]), "z": float(z[i]),
                             "dperp": a * 10000, "dspot": b * 10000,
                             "ratio_perp": ratio,
                             "type": "perp-led" if ratio > 0.6 else ("spot-led" if ratio < 0.4 else "mixed")})
        elif z[i] < 2.5:
            in_ep = False
    return sym, episodes, {"bars": len(df), "median_bp": med, "sd_bp": sd}


def main():
    now = int(time.time() * 1000)
    end = (now // 60000) * 60000
    start = end - DAYS * 86400000
    print(f"Phase -1: {DAYS} ngày, {len(COINS)} coin")
    all_eps, summaries = [], []
    with cf.ThreadPoolExecutor(max_workers=3) as ex:
        futs = {ex.submit(analyze_coin, c, start, end, now): c for c in COINS}
        for fu in cf.as_completed(futs):
            sym, eps, meta = fu.result()
            print(f"{sym}: episodes={len(eps)} bars={meta.get('bars')} sd={meta.get('sd_bp', 0):.2f}bp")
            all_eps.extend(eps)
            summaries.append({"coin": sym, **meta, "episodes": len(eps)})

    if not all_eps:
        print("Không có episode z>=3")
        return
    df = pd.DataFrame(all_eps)
    df.to_csv(OUT / "episodes.csv", index=False)

    print("\n## Tổng hợp dislocation")
    print(f"{'coin':<10} {'n':>4} {'perp-led%':>9} {'spot-led%':>9} {'median ratio':>13}")
    for sym in COINS:
        g = df[df.coin == sym]
        if len(g) == 0:
            continue
        print(f"{sym:<10} {len(g):4d} {(g.type=='perp-led').mean()*100:8.1f}% "
              f"{(g.type=='spot-led').mean()*100:8.1f}% {g.ratio_perp.median():13.2f}")

    print(f"\nTổng episodes: {len(df)} | perp-led: {(df.type=='perp-led').mean()*100:.1f}% | "
          f"spot-led: {(df.type=='spot-led').mean()*100:.1f}% | mixed: {(df.type=='mixed').mean()*100:.1f}%")
    med_ratio = float(df.ratio_perp.median())
    print(f"Median ratio perp: {med_ratio:.3f}")

    verdict = "PERP-LED" if med_ratio > 0.6 else ("SPOT-LED" if med_ratio < 0.4 else "MIXED")
    print(f"Kết luận sơ bộ: {verdict}")

    summary = {"days": DAYS, "coins": COINS, "episodes": len(df),
               "perp_led_pct": float((df.type == "perp-led").mean() * 100),
               "spot_led_pct": float((df.type == "spot-led").mean() * 100),
               "mixed_pct": float((df.type == "mixed").mean() * 100),
               "median_ratio_perp": med_ratio, "verdict": verdict, "per_coin": summaries}
    (OUT / "summary.json").write_text(json.dumps(summary, indent=2, ensure_ascii=False), encoding="utf-8")
    print(f"Đã lưu {OUT}")


if __name__ == "__main__":
    main()
