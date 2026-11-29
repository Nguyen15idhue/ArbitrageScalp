#!/usr/bin/env python3
"""Theo dõi cặp đã đóng: ghi log phân tích và tự dừng khi lỗ liên tục.

Chạy như một service: systemd-run --unit=arb-watch --working-directory=/root/arbitragescale \
    /usr/bin/python3 scripts/watch_fills.py

Quy tắc:
  - 5 cặp âm liên tiếp                      -> halt (ngừng vào lệnh mới)
  - net trung bình 10 cặp < -20 bp          -> halt
  - trượt thoát spot > 40 bp                -> cảnh báo
  - chỉ ghi log khi có cặp mới
"""
from __future__ import annotations

import json
import sqlite3
import time
from pathlib import Path

ROOT = Path("/root/arbitragescale")
DB = ROOT / "data" / "phase05.db"
LOG = ROOT / "logs" / "analysis.log"
STATE = ROOT / "data" / "watch_state.json"
INTERVAL = 60
LOSS_STREAK_HALT = 5
NET_HALT_BP = -20.0
SLIP_WARN_BP = 40.0


def log(msg: str) -> None:
    line = f"{time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())} {msg}"
    print(line, flush=True)
    LOG.parent.mkdir(parents=True, exist_ok=True)
    with LOG.open("a", encoding="utf-8") as f:
        f.write(line + "\n")


def alert(level: str, msg: str, halt: bool = False) -> None:
    try:
        con = sqlite3.connect(DB, timeout=5)
        con.execute("PRAGMA busy_timeout=5000")
        con.execute("INSERT INTO alerts(ts_ms, level, msg, halt) VALUES(?,?,?,?)",
                    (int(time.time() * 1000), level, msg, 1 if halt else 0))
        con.commit()
        con.close()
    except Exception as exc:  # noqa: BLE001
        log(f"khong ghi duoc alert: {exc}")
    log(f"ALERT[{level}] {msg}")


def load_state() -> dict:
    try:
        return json.loads(STATE.read_text(encoding="utf-8"))
    except Exception:  # noqa: BLE001
        return {"last_close_ms": 0}


def save_state(st: dict) -> None:
    try:
        STATE.write_text(json.dumps(st), encoding="utf-8")
    except Exception as exc:  # noqa: BLE001
        log(f"khong ghi duoc state: {exc}")


def closed_since(ts: int) -> list[dict]:
    con = sqlite3.connect(DB, timeout=5)
    con.row_factory = sqlite3.Row
    rows = list(con.execute("""
        select coin, t_open_ms, t_close_ms, hold_ms, disloc_bp, hedged_gross_bp, net_bp, net_usdt,
               mfe_bp, mae_bp, exit_reason, notional_usdt, hedge_diff_usdt,
               fee_entry_usdt, fee_exit_usdt, fee_spot_entry, fee_spot_exit,
               spot_slip_entry_bp, spot_slip_exit_bp, basis_entry_bp, basis_exit_bp
        from positions where status='closed' and t_close_ms > ? order by t_close_ms""", (ts,)))
    con.close()
    return [dict(r) for r in rows]


def main() -> None:
    st = load_state()
    log(f"watch start | last_close_ms={st['last_close_ms']}")
    streak = 0
    while True:
        try:
            rows = closed_since(int(st["last_close_ms"]))
            for r in rows:
                n = float(r["notional_usdt"] or 0) or 1e-9
                fees = sum(float(r[k] or 0) for k in
                           ("fee_entry_usdt", "fee_exit_usdt", "fee_spot_entry", "fee_spot_exit"))
                net = float(r["net_bp"] or 0)
                log("pair %-11s hold=%5.1fs disloc=%5.1f gross=%6.1f fee=%5.1fbp "
                    "slip=%5.1f/%5.1f net=%7.1fbp (%+.4f) mfe=%5.1f mae=%5.1f %s" % (
                        r["coin"], (r["hold_ms"] or 0) / 1000.0, r["disloc_bp"] or 0,
                        r["hedged_gross_bp"] or 0, fees / n * 10000,
                        r["spot_slip_entry_bp"] or 0, r["spot_slip_exit_bp"] or 0,
                        net, float(r["net_usdt"] or 0), r["mfe_bp"] or 0, r["mae_bp"] or 0,
                        r["exit_reason"]))
                streak = streak + 1 if net < 0 else 0
                if (r["spot_slip_exit_bp"] or 0) > SLIP_WARN_BP:
                    alert("warn", f"trượt thoát spot {(r['spot_slip_exit_bp']):.0f}bp ở {r['coin']}")
                if streak >= LOSS_STREAK_HALT:
                    alert("halt", f"{streak} cặp âm liên tiếp — ngừng vào lệnh mới", halt=True)
                    streak = 0
                st["last_close_ms"] = r["t_close_ms"]
                save_state(st)

            recent = closed_since(0)[-10:]
            if len(recent) >= 10:
                avg = sum(float(x["net_bp"] or 0) for x in recent) / len(recent)
                if avg < NET_HALT_BP:
                    alert("halt", f"net trung bình {avg:.1f}bp trên 10 cặp < {NET_HALT_BP} — ngừng vào lệnh", halt=True)
        except Exception as exc:  # noqa: BLE001
            log(f"vong lap loi: {exc}")
        time.sleep(INTERVAL)


if __name__ == "__main__":
    main()
