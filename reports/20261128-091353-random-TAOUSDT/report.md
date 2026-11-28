# BÁO CÁO PHASE B

- Runs: F:\3.Laptrinh\1. Project\4. Crypto\7.ArbitrageScalp\ArbitrageScalp\data\20261128-091353-random-TAOUSDT
- Probe: 20 | Filled: 0 | Cancelled: 20 | Dry-run: 0
- Fill rate: 0.00%
- Fill edge: 0.00 bp | Adverse@10s: 0.00 bp
- Markout@10s: 0.00 bp | Toxicity filled-unfilled: 0.00 bp

## Markout theo mốc

| Mốc | Mean (bp) | CI95 (bp) | n |
|---|---:|---:|---:|
| 200 ms | 0.00 | 0.00 | 0 |
| 1000 ms | 0.00 | 0.00 | 0 |
| 2000 ms | 0.00 | 0.00 | 0 |
| 5000 ms | 0.00 | 0.00 | 0 |
| 10000 ms | 0.00 | 0.00 | 0 |
| 30000 ms | 0.00 | 0.00 | 0 |
| 60000 ms | 0.00 | 0.00 | 0 |

## Filled vs Unfilled (counterfactual)

| Nhóm | n | Mean (bp) |
|---|---:|---:|
| filled | 0 | 0.00 |
| unfilled (counterfactual) | 0 | 0.00 |

## Theo phía / size

| Nhóm | n | Mean (bp) | CI95 (bp) |
|---|---:|---:|---:|

## Hạn chế

- Phase B chạy BUY-only; chưa đo SELL-side.
- Không lọc ±3 phút quanh funding trong phiên bản này; cần bổ sung nếu chạy qua mốc funding.
- Mốc +200 ms bị nhiễu do latency VN ~120–150 ms; không dùng để kết luận.
