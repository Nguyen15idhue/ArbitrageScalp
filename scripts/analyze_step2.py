#!/usr/bin/env python3
"""Step 2: GTX fill simulation (REST aggTrades) + pair markout."""
from __future__ import annotations

import json
import statistics
import sys
import time
import urllib.request
from pathlib import Path

for s in (sys.stdout, sys.stderr):
    try:
        s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass


def f(x):
    if x is None:
        return None
    try:
        return float(x)
    except (TypeError, ValueError):
        return None


def mean_ci(v):
    if not v:
        return 0.0, 0.0
    if len(v) < 2:
        return statistics.mean(v), 0.0
    return statistics.mean(v), 1.96 * statistics.stdev(v) / (len(v) ** 0.5)


def agg_trades(symbol, t0, t1):
    url = (f"https://fapi.binance.com/fapi/v1/aggTrades?symbol={symbol}"
           f"&startTime={t0}&endTime={t1}&limit=1000")
    req = urllib.request.Request(url, headers={"User-Agent": "ArbitrageScalp-step2/0.1"})
    for _ in range(3):
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                return json.load(r)
        except Exception:
            time.sleep(0.3)
    return []


def main():
    d = Path(sys.argv[1] if len(sys.argv) > 1 else "data")
    rows = []
    with (d / "probes.jsonl").open(encoding="utf-8") as fh:
        for line in fh:
            if line.strip():
                rows.append(json.loads(line))
    filled = [r for r in rows if r.get("t_fill")]
    print(f"Run: {d} | probes={len(rows)} | filled={len(filled)}")

    gtx200 = gtx1s = 0
    hedge_rows = []
    all_pair = []
    for r in filled:
        t0 = int(r.get("t_place", 0))
        ask = f(r.get("perp_ask_t0"))
        if not t0 or not ask:
            continue
        trades = agg_trades(r.get("coin", "ENAUSDT"), t0 - 100, t0 + 1200)
        q = [x for x in trades if (not x.get("m")) and float(x.get("p", 0)) >= ask]
        hit200 = any(int(x.get("T", 0)) <= t0 + 200 for x in q)
        hit1s = any(int(x.get("T", 0)) <= t0 + 1000 for x in q)
        gtx200 += int(hit200)
        gtx1s += int(hit1s)
        pair = None
        pf, sm10, pa, pm10 = f(r.get("p_fill")), f(r.get("mid_t10s")), ask, f(r.get("perp_mid_t10s"))
        if pf and sm10 and pa and pm10:
            pair = (sm10 - pf) / pf * 10000 + (pa - pm10) / pa * 10000
            all_pair.append(pair)
        hedge_rows.append((r, hit1s, len(trades), len(q), pair))
        time.sleep(0.06)

    print(f"GTX crossed: 200ms={gtx200}/{len(filled)} | 1s={gtx1s}/{len(filled)}")
    print(f"  hedge fill rate 1s (upper bound): {gtx1s/max(len(filled),1)*100:.1f}%")

    hedge_pairs = [p for _, hit, _, _, p in hedge_rows if hit and p is not None]
    m, ci = mean_ci(hedge_pairs)
    print(f"\nPair markout@10s (chỉ hedge khớp 1s): mean={m:.2f} bp ±{ci:.2f} (n={len(hedge_pairs)})")
    m, ci = mean_ci(all_pair)
    print(f"Pair markout@10s (counterfactual mọi fill): mean={m:.2f} bp ±{ci:.2f} (n={len(all_pair)})")

    print("\n## Chi tiết 10 fill đầu")
    print(f"{'probe':>6} {'trades':>6} {'>=ask':>6} {'hedge1s':>8} {'pair@10s':>9}")
    for r, hit, nt, nq, pair in hedge_rows[:10]:
        print(f"{r['probe_id'].split('-')[-1]:>6} {nt:6d} {nq:6d} {str(hit):>8} "
              f"{(f'{pair:9.2f}' if pair is not None else '        —')}")

    print("\n## Chi phí ước tính")
    print("  spot entry maker 0 + close taker ~5bp + slip")
    print("  perp GTX maker 2bp + close taker ~5bp")
    print("  tổng ~12bp + slip + funding ~0,25bp/lần")
    print("Lưu ý: GTX fill là 'crossed' từ aggTrades, chưa mô phỏng queue.")


if __name__ == "__main__":
    main()
