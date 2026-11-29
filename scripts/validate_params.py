#!/usr/bin/env python3
"""Kiểm tra file params mới trước khi thay thế file đang chạy.

Chỉ chấp nhận file khi mọi coin có đủ mẫu và sigma hợp lệ; nếu không, giữ file
cũ (an toàn hơn là chạy với phân phối rác).
"""
import json
import math
import sys

MIN_COINS = 5
# fitparams lưu 720 mẫu (seed-minutes) để params gọn; cửa sổ live vẫn 1440 phút.
MIN_SAMPLES = 600


def main(path: str) -> int:
    try:
        with open(path, encoding="utf-8") as f:
            d = json.load(f)
    except Exception as exc:  # noqa: BLE001
        print(f"KHÔNG ĐỌC ĐƯỢC {path}: {exc}")
        return 1

    if d.get("version") != 2:
        print(f"version={d.get('version')} != 2")
        return 1

    syms = d.get("symbols") or {}
    if len(syms) < MIN_COINS:
        print(f"chỉ {len(syms)} coin < {MIN_COINS}")
        return 1

    bad = []
    for sym, p in syms.items():
        sigma = float(p.get("sigma") or 0)
        samples = len(p.get("basis_bp") or [])
        median = float(p.get("median") or 0)
        if sigma <= 0 or math.isnan(sigma) or math.isinf(sigma):
            bad.append(f"{sym}: sigma={sigma}")
        if samples < MIN_SAMPLES:
            bad.append(f"{sym}: {samples} mẫu < {MIN_SAMPLES}")
        if math.isnan(median) or math.isinf(median):
            bad.append(f"{sym}: median={median}")

    if bad:
        print("KHÔNG HỢP LỆ: " + "; ".join(bad[:10]))
        return 1

    print(f"HỢP LỆ: {len(syms)} coin, mỗi coin >= {MIN_SAMPLES} mẫu")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1] if len(sys.argv) > 1 else ""))
