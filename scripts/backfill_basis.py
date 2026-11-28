#!/usr/bin/env python3
"""Step 1: backfill basis ENA 30 ngày, AR(1)/OU, funding, P(hồi | z)."""
from __future__ import annotations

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

UA = {"User-Agent": "ArbitrageScalp-basis/0.1"}
M = "https://api.mexc.com"
B = "https://fapi.binance.com"
SYM = "ENAUSDT"
DAYS = 30
OUT = Path("reports/step1-basis")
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


def main():
    now = int(time.time() * 1000)
    end = (now // 60000) * 60000
    start = end - DAYS * 86400000
    print(f"Tải {DAYS} ngày {SYM}: {pd.to_datetime(start, unit='ms', utc=True)} → {pd.to_datetime(end, unit='ms', utc=True)}")

    mk = mexc_klines(SYM, start, end)
    bk = bin_klines(SYM, start, end)
    print("MEXC bars:", len(mk), "| Binance bars:", len(bk))

    ms = pd.DataFrame({
        "t": [int(x[0]) for x in mk],
        "spot": [float(x[4]) for x in mk],
        "spot_close": [int(x[6]) for x in mk],
    })
    bs = pd.DataFrame({
        "t": [int(x[0]) for x in bk],
        "perp": [float(x[4]) for x in bk],
        "perp_close": [int(x[6]) for x in bk],
    })
    df = ms.merge(bs, on="t", how="inner")
    df = df[(df.spot > 0) & (df.perp > 0) & (df.spot_close < now) & (df.perp_close < now)]
    df = df.drop_duplicates("t").sort_values("t").reset_index(drop=True)
    df["basis_bp"] = (df.perp / df.spot - 1) * 10000
    df["ts"] = pd.to_datetime(df.t, unit="ms", utc=True)
    print("Bars chung:", len(df), "| từ", df.ts.iloc[0], "đến", df.ts.iloc[-1])

    x = df.basis_bp.to_numpy()
    med, sd = float(np.median(x)), float(np.std(x, ddof=1))
    phi = float(np.corrcoef(x[:-1], x[1:])[0, 1])
    hl = -math.log(2) / math.log(phi) if 0 < phi < 1 else float("inf")
    print(f"\nBasis: median={med:.3f} bp | sd={sd:.3f} bp | AR(1) phi={phi:.5f} | half-life={hl:.1f} phút")
    print(f"p5={np.percentile(x,5):.2f} p95={np.percentile(x,95):.2f} min={x.min():.2f} max={x.max():.2f}")

    z = (x - med) / sd
    horizons = [1, 5, 10, 30, 60, 240]
    bins = [(-99, 0), (0, 1), (1, 2), (2, 3), (3, 4), (4, 99)]
    labels = ["<0", "0..1", "1..2", "2..3", "3..4", ">=4"]

    rows = []
    print("\n## P(basis giảm | z) — mean/median Δbasis (bp)")
    print(f"{'z':>6} {'n':>6} " + " ".join(f"H{h:<4}" for h in horizons) + "  P(Δ<=-10bp)@60")
    for (lo, hi), label in zip(bins, labels):
        mask = (z >= lo) & (z < hi)
        n = int(mask.sum())
        if n == 0:
            continue
        vals = []
        p60 = float("nan")
        for h in horizons:
            d = x[h:] - x[:-h]
            zz = z[:-h]
            m = (zz >= lo) & (zz < hi)
            v = d[m]
            vals.append(float(np.mean(v)) if len(v) else float("nan"))
            if h == 60 and len(v):
                p60 = float(np.mean(v <= -10))
        print(f"{label:>6} {n:6d} " + " ".join(f"{v:7.2f}" for v in vals) + f"  {p60:6.2%}")
        rows.append({"z_bin": label, "n": n, **{f"h{h}": vals[i] for i, h in enumerate(horizons)}, "p_decline_10bp_60": p60})

    pd.DataFrame(rows).to_csv(OUT / "z_reversion.csv", index=False)

    # funding history
    fr = get(f"{B}/fapi/v1/fundingRate?symbol={SYM}&limit=1000")
    rates = []
    for e in fr:
        rates.append({"time": int(e["fundingTime"]), "rate": float(e["fundingRate"])})
    fdf = pd.DataFrame(rates)
    if len(fdf):
        fdf["bp"] = fdf.rate * 10000
        fdf["ts"] = pd.to_datetime(fdf.time, unit="ms", utc=True)
        fdf = fdf[fdf.time >= start].sort_values("time")
        print(f"\nFunding events {len(fdf)} | mean={fdf.bp.mean():.3f} bp | median={fdf.bp.median():.3f} bp | "
              f"sum/ngày={fdf.bp.sum()/max(DAYS,1):.3f} bp | max={fdf.bp.max():.2f} bp")
        fdf.to_csv(OUT / "funding.csv", index=False)

    # save basis summary
    summary = {
        "symbol": SYM, "days": DAYS, "bars": len(df),
        "median_bp": med, "sd_bp": sd, "phi": phi, "half_life_min": hl,
        "z_ge_3_count": int((z >= 3).sum()),
        "z_ge_3_pct": float((z >= 3).mean() * 100),
    }
    (OUT / "summary.json").write_text(json.dumps(summary, indent=2, ensure_ascii=False), encoding="utf-8")
    df[["ts", "spot", "perp", "basis_bp"]].to_csv(OUT / "basis.csv", index=False)
    print(f"\nĐã lưu {OUT}")


if __name__ == "__main__":
    main()
