#!/usr/bin/env python3
"""Step 0: mổ log B3 sâu hơn — bootstrap CI, trimmed mean, filled/unfilled, spread/depth."""
from __future__ import annotations

import json
import math
import random
import statistics
import sys
from pathlib import Path

for s in (sys.stdout, sys.stderr):
    try:
        s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

RUNS = [
    Path("data/20261128-101517-random-ENAUSDT"),
    Path("data/20261128-103518-random-ENAUSDT"),
]
OFFS = {
    200: "mid_t200ms", 1000: "mid_t1s", 2000: "mid_t2s", 5000: "mid_t5s",
    10000: "mid_t10s", 30000: "mid_t30s", 60000: "mid_t60s",
}


def f(x):
    if x is None:
        return None
    if isinstance(x, (int, float)):
        return float(x)
    try:
        return float(x)
    except (TypeError, ValueError):
        return None


def sign(side):
    return -1.0 if str(side).upper() == "SELL" else 1.0


def mid(p, off):
    if off == 0:
        return f(p.get("mid_t0"))
    return f(p.get(OFFS[off]))


def load():
    out = []
    for d in RUNS:
        with (d / "probes.jsonl").open(encoding="utf-8") as fh:
            for line in fh:
                if line.strip():
                    out.append(json.loads(line))
    return out


def mean_ci(v):
    if len(v) < 2:
        return (statistics.mean(v) if v else 0.0, 0.0)
    sd = statistics.stdev(v)
    return statistics.mean(v), 1.96 * sd / math.sqrt(len(v))


def bootstrap_ci(v, n=10000):
    if len(v) < 2:
        return (statistics.mean(v) if v else 0.0, 0.0, 0.0)
    means = []
    for _ in range(n):
        sample = [random.choice(v) for _ in v]
        means.append(statistics.mean(sample))
    means.sort()
    return means[len(means) // 2], means[int(0.025 * n)], means[int(0.975 * n)]


def trimmed(v, frac=0.1):
    if len(v) < 5:
        return statistics.mean(v) if v else 0.0
    k = max(1, int(len(v) * frac))
    s = sorted(v)[k:len(v) - k] or sorted(v)
    return statistics.mean(s)


def main():
    rows = load()
    filled = [p for p in rows if p.get("t_fill")]
    unfilled = [p for p in rows if not p.get("t_fill")]

    print(f"Tổng probe: {len(rows)} | filled: {len(filled)} | unfilled: {len(unfilled)}")

    print("\n## Markout theo mốc (filled)")
    print(f"{'mốc':>7} {'n':>4} {'mean':>9} {'t-CI':>7} {'boot95':>18} {'trim10':>9}")
    for off in [200, 1000, 2000, 5000, 10000, 30000, 60000]:
        vals = []
        for p in filled:
            m, f0 = mid(p, off), f(p.get("p_fill"))
            if m and f0 and f0 > 0:
                vals.append(sign(p.get("side")) * (m - f0) / f0 * 10000)
        m, ci = mean_ci(vals)
        _, lo, hi = bootstrap_ci(vals)
        print(f"{off:7d} {len(vals):4d} {m:9.3f} {ci:7.3f} [{lo:7.2f},{hi:8.2f}] {trimmed(vals):9.3f}")

    print("\n## Filled vs unfilled @10s (counterfactual tại p_limit)")
    for name, group in [("filled", filled), ("unfilled", unfilled)]:
        vals = []
        spreads = []
        depths = []
        for p in group:
            m10 = mid(p, 10000)
            pl = f(p.get("p_limit"))
            if m10 and pl and pl > 0:
                vals.append(sign(p.get("side")) * (m10 - pl) / pl * 10000)
            sp = f((p.get("book_at_place") or {}).get("spread_bp"))
            dp = f((p.get("book_at_place") or {}).get("depth_top_usdt"))
            if sp is not None:
                spreads.append(sp)
            if dp is not None:
                depths.append(dp)
        mv, ci = mean_ci(vals)
        print(f"{name:9s} n={len(group):3d} markout10={mv:8.3f} ±{ci:5.2f} "
              f"spread={statistics.median(spreads):5.2f}bp depth_top=${statistics.median(depths):7.1f}")

    print("\n## Filled: spread/depth vs markout@10s")
    for label, cond in [
        ("spread<=5bp", lambda sp: sp <= 5),
        ("spread>5bp", lambda sp: sp > 5),
        ("depth<=30", lambda dp: dp <= 30),
        ("depth>30", lambda dp: dp > 30),
    ]:
        vals = []
        for p in filled:
            m10 = mid(p, 10000)
            pf = f(p.get("p_fill"))
            b = p.get("book_at_place") or {}
            sp, dp = f(b.get("spread_bp")), f(b.get("depth_top_usdt"))
            if m10 and pf and pf > 0 and sp is not None and dp is not None and cond(sp if "spread" in label else dp):
                vals.append(sign(p.get("side")) * (m10 - pf) / pf * 10000)
        if vals:
            m, ci = mean_ci(vals)
            print(f"{label:12s} n={len(vals):3d} mean={m:8.3f} ±{ci:5.2f}")

    print("\n## Markout chuẩn hoá theo biến động 10s")
    norm = []
    moves = []
    for p in filled:
        m0, m10, pf = mid(p, 0), mid(p, 10000), f(p.get("p_fill"))
        if m0 and m10 and pf and pf > 0:
            move = abs(m10 - m0) / m0 * 10000
            mo = sign(p.get("side")) * (m10 - pf) / pf * 10000
            moves.append(move)
            norm.append(mo / max(move, 1.0))
    if norm:
        print(f"median move10={statistics.median(moves):.2f}bp | normalized markout median={statistics.median(norm):.3f} | mean={statistics.mean(norm):.3f}")

    print("\n## 5s -> 10s -> 60s (hình dạng)")
    for off in [5000, 10000, 60000]:
        vals = []
        for p in filled:
            m, pf = mid(p, off), f(p.get("p_fill"))
            if m and pf and pf > 0:
                vals.append(sign(p.get("side")) * (m - pf) / pf * 10000)
        m, ci = mean_ci(vals)
        print(f"{off:6d} ms: {m:8.3f} ±{ci:5.2f} (n={len(vals)})")

    print("\nKết luận gợi ý: nếu đường cong giảm rồi không hồi, adverse selection thật; nếu hồi sau 5-10s, có thể chỉ là sweep tạm thời.")


if __name__ == "__main__":
    main()
