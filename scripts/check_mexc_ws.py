#!/usr/bin/env python3
"""
Kiểm tra MEXC spot WebSocket protobuf (channel bookTicker).

- Kết nối wss://wbs-api.mexc.com/ws
- Subscribe channel pb 100ms
- Đếm frame nhị phân nhận được trong N giây
- Không decode protobuf (chỉ cần xác nhận luồng dữ liệu sống)

Chạy:  python scripts/check_mexc_ws.py [SYMBOL] [SECONDS]
Ví dụ: python scripts/check_mexc_ws.py SEIUSDT 12
"""

from __future__ import annotations

import asyncio
import json
import sys
import time

import websockets

WS_URL = "wss://wbs-api.mexc.com/ws"
DEFAULT_SYMBOL = "SEIUSDT"


def log(msg: str) -> None:
    print(msg, flush=True)


async def run(symbol: str, seconds: int) -> int:
    channel = f"spot@public.aggre.bookTicker.v3.api.pb@100ms@{symbol}"
    sub = {"method": "SUBSCRIPTION", "params": [channel], "id": 1}

    log(f"connect : {WS_URL}")
    t_conn = time.perf_counter()
    try:
        async with websockets.connect(
            WS_URL,
            open_timeout=10,
            ping_interval=20,
            ping_timeout=20,
            max_size=4 * 1024 * 1024,
        ) as ws:
            log(f"connected: {(time.perf_counter() - t_conn) * 1000:.0f} ms")
            await ws.send(json.dumps(sub))
            log(f"subscribe: {channel}")

            binary = 0
            text = 0
            total_bytes = 0
            first_sizes: list[int] = []
            deadline = time.perf_counter() + seconds

            while time.perf_counter() < deadline:
                timeout = max(0.1, deadline - time.perf_counter())
                try:
                    msg = await asyncio.wait_for(ws.recv(), timeout=timeout)
                except asyncio.TimeoutError:
                    break

                if isinstance(msg, bytes):
                    binary += 1
                    total_bytes += len(msg)
                    if len(first_sizes) < 3:
                        first_sizes.append(len(msg))
                else:
                    text += 1
                    log(f"text frame: {msg[:300]}")

            elapsed = seconds
            log("")
            log(f"binary frames: {binary} trong {elapsed}s (~{binary / elapsed:.1f} msg/s)")
            log(f"text frames  : {text}")
            log(f"bytes        : {total_bytes} (frame dau: {first_sizes})")
            if binary == 0:
                log("-> THAT BAI: khong nhan duoc bookTicker pb.")
                return 1
            log("-> OK: WS pb song, du lieu dang chay.")
            return 0
    except Exception as e:  # noqa: BLE001
        log(f"-> LOI WS: {type(e).__name__}: {e}")
        return 2


def main() -> int:
    symbol = sys.argv[1].upper() if len(sys.argv) > 1 else DEFAULT_SYMBOL
    seconds = int(sys.argv[2]) if len(sys.argv) > 2 else 12
    return asyncio.run(run(symbol, seconds))


if __name__ == "__main__":
    sys.exit(main())
