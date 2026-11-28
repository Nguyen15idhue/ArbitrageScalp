#!/usr/bin/env python3
"""Tính thời gian chờ từ z hiện tại đến lần z>=3 kế tiếp (ENA, 30 ngày)."""
from __future__ import annotations

import statistics
import sys
import time

import numpy as np

sys.path.insert(0, "scripts")
import backfill_basis as bb  # noqa: E402

now = int(time.time() * 1000)
end = (now // 60000) * 60000
start = end - 30 * 86400000

mk = bb.mexc_klines("ENAUSDT", start, end)
bk = bb.bin_klines("ENAUSDT", start, end)
mc = {int(x[0]): float(x[4]) for x in mk if int(x[6]) < now}
bc = {int(x[0]): float(x[4]) for x in bk if int(x[6]) < now}
ts = sorted(set(mc) & set(bc))
basis = np.array([(bc[t] / mc[t] - 1) * 10000 for t in ts])
med, sd = float(np.median(basis)), float(np.std(basis, ddof=1))
z = (basis - med) / sd
print(f"bars={len(z)} median={med:.2f}bp sd={sd:.2f}bp z_now={z[-1]:.2f}")

# Thời gian từ mỗi phút z<=-0.4 đến lần z>=3 kế tiếp (censored nếu không có)
waits = []
for i in range(len(z)):
    if z[i] > -0.4:
        continue
    j = i + 1
    while j < len(z) and z[j] < 3:
        j += 1
    if j < len(z):
        waits.append(j - i)
print(f"mẫu z<=-0.4: {len(waits)}")
if waits:
    waits.sort()
    for q in (0.25, 0.5, 0.75, 0.9, 0.95):
        print(f"p{int(q*100):02d} = {waits[int(q*(len(waits)-1))]} phút")
    print(f"trong 1h: {sum(w<=60 for w in waits)/len(waits)*100:.1f}%")
    print(f"trong 8h: {sum(w<=480 for w in waits)/len(waits)*100:.1f}%")
    print(f"trong 24h: {sum(w<=1440 for w in waits)/len(waits)*100:.1f}%")
    print(f"trung vị giờ: {statistics.median(waits)/60:.1f}")

# Khoảng cách giữa các episode z>=3
starts = []
in_ep = False
for i, v in enumerate(z):
    if v >= 3 and not in_ep:
        starts.append(i)
        in_ep = True
    elif v < 2.5:
        in_ep = False
gaps = np.diff(starts)
if len(gaps):
    print(f"\nEpisodes={len(starts)} | gap median={np.median(gaps):.0f} phút | "
          f"p90={np.percentile(gaps,90):.0f} phút | max={gaps.max():.0f} phút")
