#!/usr/bin/env python3
"""Backfill các fill bị mất trong SQLite từ journal JSONL (append-only).

Journal là nguồn gốc không thể sửa. Script chỉ thêm những vòng chưa có trong
bảng positions, khớp theo (coin, t_fill ± 3 giây), nên chạy lại nhiều lần
không tạo bản trùng.

Chỉ xử lý probe của mode=perp-scan (có t_fill).
"""
import glob
import json
import os
import sqlite3
import sys

sys.stdout.reconfigure(encoding="utf-8", errors="replace")

DB = "/root/arbitragescale/data/phase05.db"
DATA = "/root/arbitragescale/data"

conn = sqlite3.connect(DB, timeout=15)
cur = conn.cursor()


def exists(coin: str, t_fill: int) -> bool:
    row = cur.execute(
        "select 1 from positions where coin=? and abs(t_open_ms-?) < 3000 limit 1",
        (coin, t_fill)).fetchone()
    return row is not None


added = 0
skipped = 0
for path in sorted(glob.glob(os.path.join(DATA, "*", "probes.jsonl"))):
    run_id = os.path.basename(os.path.dirname(path))
    for i, line in enumerate(open(path, encoding="utf-8")):
        line = line.strip()
        if not line:
            continue
        try:
            p = json.loads(line)
        except json.JSONDecodeError:
            continue

        coin = p.get("coin")
        t_fill = int(p.get("t_fill") or 0)
        if not coin or t_fill <= 0 or (p.get("mode") != "perp-scan"):
            continue
        if exists(coin, t_fill):
            skipped += 1
            continue

        p_fill = float(p.get("p_fill") or 0)
        qty = float(p.get("qty_fill") or 0)
        notional = p_fill * qty
        net_bp = float(p.get("net_bp") or 0)
        net_usdt = notional * net_bp / 10000
        mid10 = p.get("mid_t10s") or p.get("perp_mid_t10s")
        mid60 = p.get("mid_t60s") or p.get("perp_mid_t60s")
        mo10 = (p_fill - float(mid10)) / p_fill * 10000 if (mid10 and p_fill) else 0
        mo60 = (p_fill - float(mid60)) / p_fill * 10000 if (mid60 and p_fill) else 0

        cur.execute(
            """INSERT INTO positions(
                 probe_id, run_id, coin, t_open_ms, p_open, qty, notional_usdt,
                 z, disloc_bp, order_id, status, t_close_ms, p_close, close_order_id,
                 fee_entry_usdt, fee_exit_usdt, net_bp, net_usdt, hedged_gross_bp,
                 mfe_bp, mae_bp, t_mfe_ms, t_mae_ms, stop_bp_used,
                 markout_10_bp, markout_60_bp, ttf_ms, hold_ms, latency_ms,
                 exit_reason, maker)
               VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
            (f"journal-{run_id}-{i}", run_id, coin, t_fill,
             str(p.get("p_fill") or ""), str(p.get("qty_fill") or ""), str(notional),
             float(p.get("z") or 0), float(p.get("disloc_t0_bp") or 0),
             None, "closed", int(p.get("t_close") or 0), str(p.get("p_close") or ""), None,
             str(p.get("fee_paid") or 0), str(p.get("exit_fee_paid") or 0),
             net_bp, str(net_usdt), float(p.get("hedged_gross_bp") or 0),
             float(p.get("mfe_bp") or 0), float(p.get("mae_bp") or 0),
             int(p.get("t_mfe_ms") or 0), int(p.get("t_mae_ms") or 0),
             float(p.get("stop_bp_used") or 0),
             mo10, mo60,
             int(p.get("t_fill") or 0) - int(p.get("t_place") or 0),
             int(p.get("hold_ms") or 0), int(p.get("signal_to_order_ms") or 0),
             p.get("exit_reason") or "unknown", 1))
        added += 1
        print(f"  + {coin} {run_id} net={net_bp:.2f}bp exit={p.get('exit_reason')}")

conn.commit()
total = cur.execute("select count(*) from positions").fetchone()[0]
print(f"\nThêm {added} dòng, bỏ qua {skipped} (đã có). Tổng positions: {total}")
