# BÁO CÁO PHASE B

- Runs: data/20261128-120321-random-ENAUSDT
- Probe: 200 | Filled: 25 | Cancelled: 175 | Dry-run: 0
- Fill rate: 12.50%
- Fill edge: -5.02 bp | Adverse@10s: 1.91 bp
- Markout@10s: -3.10 bp | Toxicity filled-unfilled: -3.16 bp

- Chi phí: $0.9812 (phí $0.3561 + trượt $0.6251) | $0.0049/probe | $0.0392/fill | 12.38 bp notional

## Markout theo mốc

| Mốc | Mean (bp) | CI95 (bp) | n |
|---|---:|---:|---:|
| 200 ms | -0.94 | 1.32 | 25 |
| 1000 ms | -4.66 | 2.02 | 25 |
| 2000 ms | -5.01 | 2.32 | 25 |
| 5000 ms | -4.15 | 2.96 | 25 |
| 10000 ms | -3.10 | 2.81 | 25 |
| 30000 ms | -1.82 | 2.90 | 25 |
| 60000 ms | -1.86 | 3.27 | 25 |

## Filled vs Unfilled (counterfactual)

| Nhóm | n | Mean (bp) |
|---|---:|---:|
| filled | 25 | -3.10 |
| unfilled (counterfactual) | 175 | 0.06 |

## Theo phía / size

| Nhóm | n | Mean (bp) | CI95 (bp) |
|---|---:|---:|---:|
| BUY | 25 | -3.10 | 2.81 |
| 35-70 | 25 | -3.10 | 2.81 |

## Hạn chế

- Phase B chạy BUY-only; chưa đo SELL-side.
- Không lọc ±3 phút quanh funding trong phiên bản này; cần bổ sung nếu chạy qua mốc funding.
- Mốc +200 ms bị nhiễu do latency VN ~120–150 ms; không dùng để kết luận.
