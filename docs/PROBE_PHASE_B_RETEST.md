# PROBE PHASE B — RETEST 4 BƯỚC

Mục đích: tìm một cấu hình maker có **fill rate 5–15%** và **markout ≥ 0**. Kết quả xấu thì cải thiện phương án; chỉ dừng khi hết cách.

## Môi trường

- VPS Tokyo `207.148.103.189`, Debian 12, 1 vCPU / 1GB.
- Web: `http://207.148.103.189:8080`
- MEXC keep-alive ~21 ms, Binance futures keep-alive ~4,6 ms.
- Coin: ENAUSDT; size $40; timeout 2s; interval 2,5s; BUY-only (spot không short).
- Tránh ±3 phút quanh funding 4h.

## Bước 1 — Price ladder ENA (đã dừng)

| Fraction | Fill rate | Fills | Markout@10s | Ghi chú |
|---:|---:|---:|---:|---|
| 0,00 | 0% | 0 | — | best bid, không khớp |
| 0,25 | 1% | 1 | — | gần như không khớp |
| 0,50 | dừng giữa mức | — | — | không dùng |
| 0,75 | chưa chạy | — | — | — |
| 0,95 | 7,96%* | 16* | −5,12 bp* | *B3 cũ, 201 probe |

> Ladder tuần tự bị dừng vì thiếu power và confound thời gian. Dữ liệu 0.00/0.25 chỉ dùng tham chiếu.

## Step 0 — Mổ log B3 (201 probe)

| Chỉ số | Filled | Unfilled |
|---|---:|---:|
| n | 16 | 185 |
| Spread lúc đặt (median) | **6,95 bp** | **4,97 bp** |
| Depth top (median) | $22,4 | $22,4 |
| Counterfactual markout@10s | **−5,12 bp** | **−0,15 bp** |
| Toxicity | **−4,97 bp** | |

- Spread >5 bp: markout −5,96 bp (n=13); spread ≤5 bp: −1,49 bp (n=3).
- Bootstrap 95% markout@10s: **[−8,13; −2,33]**, trimmed mean −4,82.
- Đường cong 5s → 10s → 60s: −2,67 → −5,12 → −6,55 bp; **không hồi**.
- Kết luận: fill xảy ra chủ yếu khi spread rộng; đây là adverse selection thật, không phải sweep tạm thời.

## Step 1 — Basis ENA 30 ngày

| Chỉ số | Giá trị |
|---|---|
| Số nến 1m ghép | 43.200 |
| Median basis | −4,384 bp |
| σ basis | 12,492 bp |
| AR(1) φ | 0,79437 |
| Half-life | **3,0 phút** |
| Thời gian z ≥ 3 | 309 phút (~0,72%; ~10 phút/ngày) |
| Funding trung bình | 0,245 bp/lần; ~1,47 bp/ngày |

**Δbasis sau khi z ≥ 3 (bp):**

| z | n | 1 phút | 5 phút | 10 phút | 60 phút | P(giảm ≥10bp @60') |
|---|---:|---:|---:|---:|---:|---:|
| 2..3 | 647 | −4,84 | −7,70 | −9,36 | −20,91 | 72,6% |
| 3..4 | 163 | **−8,09** | **−14,56** | **−18,49** | **−29,97** | **86,5%** |
| ≥4 | 146 | −22,65 | −31,04 | −32,59 | −49,97 | 93,8% |

> **Đây là tia sáng:** basis hội tụ rất mạnh ở z≥3. Spot markout −5 bp không nhất thiết giết chiến lược nếu hedge perp được điền cùng lúc; PnL cặp phụ thuộc basis, không phải mid spot.

## Step 2 — Perp read-only + GTX simulation (200 probe, fraction 0.95)

| Chỉ số | Kết quả |
|---|---:|
| Spot probes / fills | 200 / **25 (12,5%)** |
| Spot markout@10s | **−3,10 bp** (CI ±2,81) |
| Spot markout@60s | −1,86 bp |
| GTX hedge crossed 200ms | 4/25 (**16%**) |
| GTX hedge crossed 1s | 9/25 (**36%**, upper bound) |
| Leg risk (không hedge trong 1s) | **16/25 (64%)** |
| Pair markout@10s (hedge khớp) | **−2,39 bp** ±3,59 (n=9) |
| Pair markout@10s (counterfactual mọi fill) | **−1,70 bp** ±2,78 (n=25) |
| Chi phí spot | $0,9812 / 200 probe (~12,4 bp notional) |
| Phân bố z | 56 z<0; 100 z0–1; 34 z1–2; 8 z2–3; **2 z3–4**; 0 z≥4 |

**Kết luận Step 2:**
- GTX hedge khớp 36% trong 1s (upper bound); **64% trượt** → cần taker fallback.
- Pair markout tốt hơn spot-only (−2,4 vs −3,1 bp) nhưng vẫn âm trước phí ~12 bp.
- Chỉ 2 probe z≥3 trong 200 → chưa thể kết luận signal mode; cần session dài hơn.
- Không đặt lệnh perp nào; toàn bộ hedge mô phỏng từ `aggTrades` REST.

## Step 3 — Signal mode z ≥ 3

Gate z≥3 rất hiếm (~10 phút/ngày). Cần chạy đủ dài hoặc chỉ probe khi z≥3. So sánh markout/pair markout theo z; nếu signal dương trong khi random âm → còn cơ hội.

## Bước 4 — Binance perp maker / paired hedge

Đo maker GTX trên Binance futures hoặc paired markout spot fill + hedge perp. Backtest thiết kế cho Binance maker +0,035%/lệnh.

## Nguyên tắc cải thiện

- Kết quả xấu → thử price rule khác, coin khác, signal mode, venue khác.
- Chỉ dừng khi tất cả đều âm rõ và không còn biến số hợp lý.
- Mọi mẻ có run_id riêng, cùng config_hash khi so sánh.
