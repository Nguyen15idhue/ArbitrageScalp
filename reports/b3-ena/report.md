# BÁO CÁO PHASE B

- Runs: data\20261128-101517-random-ENAUSDT, data\20261128-103518-random-ENAUSDT
- Probe: 201 | Filled: 16 | Cancelled: 185 | Dry-run: 0
- Fill rate: 7.96%
- Fill edge: -3.54 bp | Adverse@10s: -1.58 bp
- Markout@10s: -5.12 bp | Toxicity filled-unfilled: -4.97 bp

- Chi phí: $0.2075 (phí $0.0113 + trượt $0.1961) | $0.0010/probe | $0.0130/fill | 6.45 bp notional

## Markout theo mốc

| Mốc | Mean (bp) | CI95 (bp) | n |
|---|---:|---:|---:|
| 200 ms | -0.59 | 1.48 | 16 |
| 1000 ms | -2.73 | 2.10 | 16 |
| 2000 ms | -4.19 | 2.10 | 16 |
| 5000 ms | -2.67 | 2.63 | 16 |
| 10000 ms | -5.12 | 3.00 | 16 |
| 30000 ms | -5.43 | 3.19 | 16 |
| 60000 ms | -6.55 | 3.57 | 16 |

## Filled vs Unfilled (counterfactual)

| Nhóm | n | Mean (bp) |
|---|---:|---:|
| filled | 16 | -5.12 |
| unfilled (counterfactual) | 185 | -0.14 |

## Theo phía / size

| Nhóm | n | Mean (bp) | CI95 (bp) |
|---|---:|---:|---:|
| BUY | 16 | -5.12 | 3.00 |
| 35-70 | 16 | -5.12 | 3.00 |

## Hạn chế

- Phase B chạy BUY-only; chưa đo SELL-side.
- Không lọc ±3 phút quanh funding trong phiên bản này; cần bổ sung nếu chạy qua mốc funding.
- Mốc +200 ms bị nhiễu do latency VN ~120–150 ms; không dùng để kết luận.
