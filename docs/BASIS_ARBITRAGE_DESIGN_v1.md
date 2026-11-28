# TÀI LIỆU THIẾT KẾ HỆ THỐNG — BASIS ARBITRAGE v1.0

| | |
|---|---|
| **Trạng thái** | Đã thực nghiệm · tham số đã chốt · chưa chạy live |
| **Phạm vi** | MEXC spot ↔ Binance USDⓈ-M perpetual |
| **Ngôn ngữ triển khai** | Go |
| **Ngày** | 2026-11-28 |
| **Mục đích** | Cơ sở tham chiếu để xây kế hoạch triển khai. Tài liệu này chốt *cái gì* và *tại sao*, không quy định *thứ tự thực hiện*. |

**Bản đồ tài liệu**

1. Luận điểm
2. Bằng chứng thực nghiệm
3. Định nghĩa toán học
4. Cấu hình đã chốt
5. Kiến trúc hệ thống
6. Mô hình chi phí
7. Mô hình vốn
8. Mô hình rủi ro
9. Telemetry & tiêu chí
10. Giới hạn & điều kiện tiên quyết
11. Sổ tay tham số
12. Kết luận
- Phụ lục A — Phương pháp đo chất lượng khớp maker
- Phụ lục B — Nguồn dữ liệu & môi trường đo

---

# 1. LUẬN ĐIỂM

## 1.1 Bản chất chiến lược

Đây **không phải** arbitrage phi rủi ro. Đây là **mean-reversion của basis**: đặt cược rằng khi `perp/spot` lệch khỏi mức bình thường của chính nó, nó sẽ quay về.

```
Vị thế: long spot + short perp (hedge 1:1 theo số token)
PnL    = (basis_vào − basis_ra) × notional − chi phí
```

Delta luôn ≈ 0. Giá chạy ±30% không ảnh hưởng PnL. Chỉ basis ảnh hưởng.

## 1.2 Tại sao edge tồn tại

| Nguyên nhân | Hệ quả |
|---|---|
| Perp không có ngày đáo hạn | Basis không bị ép về 0, chỉ dao động quanh median |
| Funding trả theo chu kỳ 4h | Long perp chịu chi phí → premium không biến mất |
| Altcoin nhỏ, tổ chức không vào được | Ngách còn lại cho retail |
| Basis spike do thanh khoản mỏng | Hồi quy trong vài phút |

## 1.3 Tại sao edge không bị arbitrage hết

Capacity quá nhỏ. Đo được: ORDI top-of-book chỉ **$5**; BULLA spot lệnh $2.000 đã trượt 0,95%. Tổ chức cần size $50k–5M, không thể khai thác.

**Chính giới hạn này vừa bảo vệ chiến lược, vừa chặn quy mô của nó.**

---

# 2. BẰNG CHỨNG THỰC NGHIỆM

## 2.1 Case gốc — lệnh BULLA thất bại

| Thông số | Giá trị |
|---|---|
| Spot | 200 BULLA @ 0,065479 |
| Perp | Short 200 BULLA @ 0,06600, 1x, cross |
| Basis vào | 0,796% |
| Median 24h lúc đó | **1,386%** |
| σ 24h | 0,47% |
| **z lúc vào** | **−1,25** |
| Kết quả | −0,8% sau phí |

**Chẩn đoán:** vào khi basis *thấp hơn* 90% thời gian, trong khi chiến lược yêu cầu z ≥ +3. Trả phí taker 0,442% cho một edge chỉ ~0,2%.

## 2.2 Backtest 18 coin × 14 ngày × nến 1m

| Cấu hình | Avg/lệnh | Coin lãi | 14 ngày |
|---|---|---|---|
| Taker | −0,233% | **0/18** | −20,9% |
| Maker nửa spread, 60s | −0,080% | 2/18 | −7,4% |
| Maker MEXC, 60s | −0,042% | 5/18 | −2,7% |
| **Maker Binance, 60s** | **+0,035%** | **11/18** | **+1,7%** |
| Maker Binance, 0s (cận trên) | +0,360% | 18/18 | +32,0% |

**Phân bố lợi nhuận/lỗ**

| | |
|---|---|
| avgWin | +0,145% |
| avgLoss | −0,105% |
| R:R | 1,38 : 1 |
| **Win rate hòa vốn** | **42%** |
| Win rate thực (trung vị) | 50% |
| Win rate coin tốt (ADA/ORDI/SEI) | 75–79% |

**Đặc tính coin (trung vị 18 coin):** σ basis 0,113%, half-life 1,05 phút.

## 2.3 Nghiên cứu phân rã — 3.400 tín hiệu z≥3

| Chỉ số | Giá trị |
|---|---|
| Δ basis phút 1 | **−25,5 bp** |
| Δ basis 60 phút | −40,6 bp |
| **Tỷ lệ mức hồi trong phút 1** | **63%** |
| **% tín hiệu giảm ngay phút 1** | **90%** |
| Thời gian về median | **3 phút** (p90 ~12') |

**Đây là cơ sở duy nhất cho yêu cầu "phản ứng ≤2 giây".** Bot 60s vào ở cuối phút đầu → mất 63% edge.

## 2.4 Xác minh phí API (tài liệu chính thức)

| | Maker | Taker |
|---|---|---|
| MEXC spot API | **0%** | 0,05% (BULLA 0,08%) |
| **MEXC futures API** | **0,06%** | **0,08%** |
| Binance futures | **0,02%** | 0,05% |

MEXC futures có bảng phí API riêng từ 1/6/2026, cao gấp 3 Binance. **Đây là lý do chọn Binance làm chân perp.**

## 2.5 Độ sâu & size tối ưu

| Coin | Top-of-book | Slip @$500 | **Size tối ưu** |
|---|---|---|---|
| ORDI | **$5** | 0,92% | **$250** |
| SEI | $68 | 0,06% | $5.000+ |
| ARB | $66 | 0,02% | $5.000+ |
| BTC | $1.212 | 0% | $5.000+ |

Đường cong lợi nhuận là **cái gò**, không phải đường thẳng. Vượt điểm tối ưu, lãi tuyệt đối **giảm**.

## 2.6 Độ trễ đo được

| | Local VN | VPS Hà Nội | **VPS Tokyo** |
|---|---|---|---|
| MEXC REST keep-alive | 79 ms | 126 ms | **20 ms** |
| Binance REST keep-alive | 91 ms | 87 ms | **3,7 ms** |
| MEXC spot WS (pb) | 118–149 ms | 61–63 ms | **28–46 ms** |
| Binance perp WS | 39 ms | 53 ms | **4 ms** |

Chi phí handshake (new vs keep-alive): Tokyo −50 ms, Hà Nội **−287 ms**.

## 2.7 So sánh với farm funding

| | Farm | Arbi |
|---|---|---|
| Median 30 ngày, 18 coin | **+2,2%/năm** | +1,7%/14 ngày |
| Coin có lãi | 11/18 | 11/18 |
| Phụ thuộc | regime funding | chất lượng khớp |
| Capacity | $100k+ | $15–30k |

Funding toàn thị trường: median **0,0000%**, p90 0,010%. BULLA ở percentile 99,9 — ngoại lệ.

---

# 3. ĐỊNH NGHĨA TOÁN HỌC

## 3.1 Basis — ba loại

```
b_mid(t) = mid_perp / mid_spot − 1        ← tính tín hiệu
b_enter  = bid_perp / ask_spot − 1        ← basis thực khi vào
b_exit   = ask_perp / bid_spot − 1        ← basis thực khi ra
```

`b_enter` luôn nhỏ hơn `b_mid` do spread. Đây là lý do lệnh "nhìn 0,79%" chỉ ăn được ~0,67%.

## 3.2 z-score

```
z = (b_mid(t) − median_24h) / σ_24h
```

Cửa sổ 1.440 phút, tính lại mỗi phút. Dùng **median** (không phải mean) vì phân phối có đuôi béo.

`z = 3` **không** có nghĩa là 3%:

| Coin | median | σ | basis tại z=3 |
|---|---|---|---|
| BTC | −0,045% | 0,018% | **+0,009%** |
| SEI | −0,064% | 0,226% | +0,614% |
| ORDI | +0,099% | 0,366% | +1,197% |
| BULLA | +0,447% | 0,916% | **+3,195%** |

## 3.3 Công thức PnL

```
Lãi gộp  = b_enter − b_exit
Lãi ròng = Lãi gộp − spread_đóng − 2·fee_spot − 2·fee_perp
         ≈ (3σ × retention) − 0,04%
```

## 3.4 Quan hệ edge – σ – tốc độ

```
Edge ≈ 3σ × r(độ trễ / half-life)

r(60s) ≈ 0,10–0,45   (đo được)
r(2s)  ≈ 0,90–0,97   (ngoại suy)
r(0)   = 1,00        (cận trên lý thuyết)
```

## 3.5 Ngưỡng hòa vốn

```
Win rate hòa vốn = avgLoss / (avgWin + avgLoss) = 105 / 250 = 42%
```

---

# 4. CẤU HÌNH ĐÃ CHỐT

## 4.1 Sàn & phí

| Thành phần | Lựa chọn | Phí |
|---|---|---|
| Spot leg | MEXC spot, `LIMIT_MAKER` | 0% |
| Perp leg | Binance futures, `GTX` (post-only) | 0,02% |
| **Khứ hồi** | | **0,04%** |
| Cấm | MEXC futures API (0,06/0,08%) | — |

## 4.2 Tín hiệu & lệnh

| Tham số | Giá trị | Cơ sở |
|---|---|---|
| z_entry | **≥ 3,0** | z=2 cho edge/lệnh chỉ ~1/3, không bù phí |
| z_exit | **≤ 0** | về median |
| z_stop | **≤ −2** | lỗ tối đa 5σ |
| max_hold | **240 phút** | chặn trường hợp không hội tụ |
| Cửa sổ | 1.440 phút | cân bằng ổn định / regime |
| Loại lệnh | post-only 2 chân | bắt buộc — taker lỗ 0/18 coin |
| Hedge | IOC ngay khi 1 chân khớp | — |
| Timeout hedge | **2 giây** → đóng market | — |

## 4.3 Bộ lọc coin

```
σ_basis(24h)   ≥ 0,10%
half-life      ≥ 1 phút (lý tưởng ≥ 2,5)
spot spread    ≤ 0,10%
perp spread    ≤ 0,05%
volume 24h     ≥ $3M
depth @0,2%    ≥ $30k
top-of-book    ≥ $20
loại trừ       ±3 phút quanh funding
```

## 4.4 Size

```
notional = min(
    vốn_bot / (1,5 × số_coin_chạy_song_song),
    15% × top-of-book,
    size có slip ≈ 30–50% edge gộp
)
```

## 4.5 Đòn bẩy

Perp **≤ 2x**, cross, margin ratio < 20%, giá thanh lý cách ≥ 30%.

---

# 5. KIẾN TRÚC HỆ THỐNG

## 5.1 Hai vòng lặp

```
VÒNG SCREENER (5 phút)
  465 coin → σ, half-life, spread, depth → watchlist 10–20 coin

VÒNG EXECUTION (event-driven)
  WS book update → tính b → z
  z ≥ 3 và flat → post-only 2 chân
  1 chân khớp → IOC chân kia (timeout 2s)
  quản lý thoát mỗi 200ms
```

## 5.2 Giao thức

| Chức năng | Giao thức | Endpoint |
|---|---|---|
| MEXC spot market data | **WS protobuf** | `wss://wbs-api.mexc.com/ws` |
| MEXC spot order | **REST** (bắt buộc) | `POST api.mexc.com/api/v3/order` |
| MEXC spot fills | WS user data | `ws?listenKey=` |
| Binance perp market data | WS JSON | `wss://fstream.binance.com` |
| Binance perp order | REST keep-alive | `POST fapi.binance.com/fapi/v1/order` |

**MEXC spot không có WebSocket order API.** Chân spot bắt buộc dùng REST.

## 5.3 Sự thật bắt buộc phải biết về MEXC spot WS

| | |
|---|---|
| Channel JSON cũ | ❌ trả `Blocked!` |
| **Channel protobuf** | ✅ `spot@public.aggre.bookTicker.v3.api.pb@100ms@SYMBOL` |
| Frame | **binary protobuf**, không JSON |
| Decode | `PushDataV3ApiWrapper` (github.com/mexcdevelop/websocket-proto) |
| Ack lỗi | vẫn `code: 0` → **phải đọc `msg`** |
| 1/12/2026 | channel `@10ms` → `@50ms`; `@100ms` không đổi |

## 5.4 Độ trễ

| Bước | Tokyo |
|---|---|
| MEXC WS | 28–46 ms |
| Binance WS | 4 ms |
| MEXC order REST keep-alive | 20 ms + xử lý |
| Binance order REST keep-alive | 4 ms + xử lý |
| **Tổng end-to-end** | **~75–110 ms** (4–5% ngân sách 2s) |

## 5.5 Yêu cầu hạ tầng

- VPS **Tokyo hoặc Singapore** (MEXC FAQ khuyến nghị đúng vậy)
- `MaxIdleConnsPerHost ≥ 20`, warm-up ping 25s
- chrony/NTP (MEXC `recvWindow` 5s, Binance 5s)
- **Không dùng WARP/VPN** — đo được làm chậm 30–40 ms và phá WS

---

# 6. MÔ HÌNH CHI PHÍ

```
C_tổng = spread_spot + spread_perp + 2·fee_spot + 2·fee_perp + slip(size)
```

| Thành phần | Maker | Taker |
|---|---|---|
| Fee spot | 0% | 0,05–0,08% × 2 |
| Fee perp | 0,02% × 2 | 0,05% × 2 |
| Spread | 0 (nhưng chịu adverse selection) | 0,02–0,45% |
| **Tổng** | **0,04%** | **0,20–0,60%** |

**Ngưỡng sống còn:** `C < 3σ × r`. Với σ trung vị 0,113% và r = 0,9 → ngưỡng 0,30%.

---

# 7. MÔ HÌNH VỐN

## 7.1 Kế toán NAV/unit

```
NAV/unit  = tổng tài sản / số unit
Nạp tiền  = mua unit mới tại NAV/unit hiện tại
Hiệu suất = thay đổi NAV/unit   ← KHÔNG phải số dư
```

Ví dụ chống che lỗ:

| Bước | Tài sản | Units | NAV/unit |
|---|---|---|---|
| Bắt đầu | $500 | 500 | 1,000 |
| Lỗ $25 | $475 | 500 | **0,950** |
| Nạp $200 | $675 | 710,5 | **0,950** |
| Lãi $34 | $709 | 710,5 | 0,998 |

Số dư tăng $200 nhưng hiệu suất vẫn −5%.

## 7.2 Phân bổ theo trạng thái

| NAV/unit | Vốn vào bot |
|---|---|
| > 1,10 | 50% |
| 1,00–1,10 | 40% |
| 0,95–1,00 | 30% |
| 0,90–0,95 | **20%** |
| < 0,90 | **0%** |

**Quy tắc:** nạp tiền **không** làm tăng size cho đến khi NAV/unit vượt đỉnh cũ. Nạp tiền chỉ tăng **số coin**, không tăng notional/coin.

## 7.3 Giới hạn

| Cấp | Ngưỡng | Hành động |
|---|---|---|
| Ngày | −2% NAV | dừng ngày |
| Tuần | −5% NAV | giảm size 50% |
| Tháng | −10% NAV | dừng, review |

---

# 8. MÔ HÌNH RỦI RO

## 8.1 Phân loại

| Rủi ro | Cơ chế | Giới hạn |
|---|---|---|
| **Adverse selection** | maker chỉ khớp khi giá chạy ngược | markout ≥ 0 |
| **Chân trần** | 1 chân khớp, chân kia trượt | đóng sau 2s, lỗ tối đa 2–5% notional |
| **Basis blowout** | basis nới ngoài dự kiến | stop −2σ |
| **Liquidation** | perp chạy ngược, margin cạn | 2x, liq ≥ 30% |
| **Regime đổi** | σ co lại, funding đảo | theo dõi 7 ngày, tắt khi σ dưới ngưỡng |
| **Cross-venue** | spot MEXC và perp Binance lệch | đã đo blowout −12,5% trong 30 ngày |

## 8.2 Lỗ tối đa

| Cấp | Giá trị |
|---|---|
| Mỗi lệnh (stop −2σ) | −0,6% (coin thường) → −1,9% (ORDI) |
| Sự cố chân trần | −2% → −5% notional |
| MaxDD 1 coin | 2,2% (median) → 7,3% (xấu nhất) |
| Tháng xấu | −10% → −15% NAV |
| Cháy tài khoản | ~0 nếu tuân thủ stop + 2x |

## 8.3 Tương quan

Trong stress, **tất cả coin spike cùng lúc**. Vốn dự phòng phải đủ cho trường hợp đồng thời, không phải trung bình.

---

# 9. TELEMETRY & TIÊU CHÍ

## 9.1 Chỉ số bắt buộc

| Chỉ số | Công thức | Ngưỡng |
|---|---|---|
| Edge/lệnh | ΣPnL / số lệnh | ≥ 0,08% |
| **Markout@10s** | side × (mid₁₀ − fill)/fill | **≥ 0** |
| Stop-out rate | lệnh chạm −2σ / tổng | < 15% |
| Fill rate maker | khớp / đặt | 5–15% |
| Drawdown | đỉnh NAV/unit − hiện tại | < 5% |
| R:R | avgWin / avgLoss | ≥ 1,2 |

## 9.2 Tiêu chí vô hiệu hóa luận điểm

| Phát hiện | Kết luận |
|---|---|
| markout@10s < −3 bp trên 100 lệnh | edge là nhiễu bid-ask → dừng |
| edge < 0,03% sau 150 lệnh | bot chậm hoặc khớp taker → dừng |
| stop-out > 20% | avgLoss tăng → hòa vốn > 50% → dừng |
| σ 7 ngày < 0,05% | regime nguội → tắt |

---

# 10. GIỚI HẠN & ĐIỀU KIỆN TIÊN QUYẾT

## 10.1 Capacity

| | |
|---|---|
| Vũ trụ khả dụng | **465 coin** (MEXC spot ∩ Binance perp) |
| Volume > $5M | 153 |
| Volume > $20M | 69 |
| Dự kiến đạt bộ lọc | 15–40 |
| **Capacity thực tế** | **$15–30k vốn** |
| Quá mức đó | % giảm vì phải dùng coin kém hơn |

## 10.2 Kỳ vọng lợi nhuận

| Kịch bản | %/tháng trên vốn |
|---|---|
| Cron 60s | 1,6% |
| **2s, khớp trung bình** | **5–8%** |
| 2s, khớp tốt | 9–13% |
| Taker | âm |

Phân phối tháng (bootstrap 60s): p5 −2,9%, p50 +3,1%, p95 +19,1%.

## 10.3 Điều kiện tiên quyết

| Điều kiện | Trạng thái |
|---|---|
| MEXC spot WS dùng channel pb | ✅ đã xác minh |
| MEXC spot KHÔNG có WS order API | ⚠️ ràng buộc cố định |
| VPS Tokyo/Singapore | ✅ khuyến nghị |
| Keep-alive pool | ⚠️ bắt buộc |
| Đồng hồ đồng bộ | ✅ chrony |

## 10.4 Điều chưa biết

| Câu hỏi | Ảnh hưởng |
|---|---|
| Edge thật ở 2s | Toàn bộ mô hình lợi nhuận |
| Tỷ lệ nhiễu bid-ask trong σ đo được | Có thể làm edge về 0 |
| Fill rate maker thực tế | Quyết định adverse selection |
| Độ bền của regime | Lợi nhuận dài hạn |

---

# 11. SỔ TAY THAM SỐ

```text
SÀN
  spot_exchange        = MEXC
  perp_exchange        = Binance USDⓈ-M
  spot_order_type      = LIMIT_MAKER (post-only)
  perp_order_type      = LIMIT + timeInForce=GTX
  fee_roundtrip        = 0,0004

TÍN HIỆU
  window_min           = 1440
  z_entry              = 3.0
  z_exit               = 0.0
  z_stop               = -2.0
  max_hold_min         = 240

SCREENER
  sigma_min            = 0.10%
  half_life_min        = 1 min
  spot_spread_max      = 0.10%
  perp_spread_max      = 0.05%
  volume_min           = 3e6 USD
  depth_min            = 30e3 USD
  top_book_min         = 20 USD

SIZE
  max_book_share       = 15%
  slip_target          = 30–50% edge
  leverage_max         = 2x
  margin_ratio_max     = 20%

RISK
  daily_stop           = -2% NAV
  weekly_stop          = -5% NAV
  monthly_stop         = -10% NAV
  bare_leg_timeout     = 2 s

HẠ TẦNG
  ws_mexc_spot         = wss://wbs-api.mexc.com/ws
  ws_mexc_channel      = spot@public.aggre.bookTicker.v3.api.pb@100ms@SYMBOL
  ws_binance_perp      = wss://fstream.binance.com/ws/SYMBOL@depth@100ms
  http_max_idle_host   = 20
  warmup_ping          = 25 s
  vps_region           = Tokyo / Singapore
```

---

# 12. KẾT LUẬN

Hệ thống có edge **đo được**, nhưng edge đó **phụ thuộc hoàn toàn vào chất lượng khớp maker** — thứ duy nhất chưa đo được. Mọi tham số khác đã chốt bằng thực nghiệm.

Giá trị của tài liệu này không nằm ở việc chứng minh chiến lược có lãi, mà ở chỗ nó **xác định chính xác điều gì sẽ chứng minh chiến lược vô dụng** (mục 9.2) trước khi bỏ tiền.

---

# PHỤ LỤC A — PHƯƠNG PHÁP ĐO CHẤT LƯỢNG KHỚP MAKER

## A.1 Bốn chỉ số

| Chỉ số | Đo cái gì | Công thức |
|---|---|---|
| **Fill rate** | có được khớp không | `số lệnh khớp / số lệnh đặt` |
| **Fill edge** | ăn được bao nhiêu spread | `s × (mid(t₀) − p_fill) / mid(t₀)` |
| **Adverse drift** | giá chạy ngược sau khi khớp | `s × (mid(t₀+h) − mid(t₀)) / mid(t₀)` |
| **Markout** | tổng hợp hai cái trên | `fill_edge + adverse_drift` |

Với `s = +1` nếu mua, `−1` nếu bán. Đơn vị: **bp**.

```
markout(h) = fill_edge + adverse(h)
```

- Mua ở bid → `fill_edge` = +½ spread.
- Giá đứng yên → `markout(h)` giữ +½ spread.
- Giá rơi đúng bằng spread → `markout(h) = 0`.
- Rơi hơn → âm.

**Adverse selection chính là `adverse(h)`.** Phải tách hai thành phần để chẩn đoán.

## A.2 Log mỗi lệnh

```text
order_id, coin, side, venue
t_signal_ms, b_mid_signal
t_send_ms, p_limit
t_fill_ms, p_fill, qty_fill
mid_t0, mid_t1s, mid_t5s, mid_t10s, mid_t30s, mid_t60s
t_exit_ms, p_exit, b_exit
fee_paid
other_leg_status   # filled / timeout / closed_market
```

`mid_tX` lấy từ **bookTicker WS của chính venue đó**, có buffer theo thời gian để tra cứu.

## A.3 Công thức

```python
fill_edge_bp = side * (mid_t0 - p_fill) / mid_t0 * 10000
adverse_bp   = side * (mid_t10s - mid_t0) / mid_t0 * 10000
markout_bp   = side * (mid_t10s - p_fill) / p_fill * 10000

# trung bình có trọng số theo size
markout_avg = sum(m * q for m, q in zip(markout_bp, qty)) / sum(qty)
ci95 = 1.96 * stdev(markout_bp) / sqrt(n)
```

**Không dùng trung bình cộng** — lệnh $500 và $50 không cùng trọng số.

## A.4 Ngưỡng

| Chỉ số | Tốt | Chấp nhận | Dừng |
|---|---|---|---|
| **markout@10s** | ≥ +5 bp | 0 → +5 bp | **< −3 bp** |
| **adverse@10s** | > −½ spread | > −1 spread | < −1,5 spread |
| **fill rate** | 5–15% | 15–30% | > 40% (độc) |
| **markout@60s − @10s** | ≥ 0 | > −5 bp | < −15 bp |

## A.5 Điểm hòa vốn

```
markout_chịu_được = edge_gộp − phí
```

Ví dụ σ = 0,15%:

| | |
|---|---|
| Edge gộp (≈3σ) | 45 bp |
| Phí khứ hồi | 4 bp |
| **Markout xấu tối đa** | **41 bp/khứ hồi ≈ 20 bp/fill** |

## A.6 Ba pha đo

| Pha | Cách làm | Đo được |
|---|---|---|
| **A. Shadow** | không đặt lệnh | tần suất tín hiệu, retention, spread/depth |
| **B. Probe** | post-only $30–50, hủy sau 1–2s | **fill rate + markout** |
| **C. Live nhỏ** | $100, hedge đầy đủ | edge thực vs lý thuyết |

Pha A **không** đo được fill quality. Chỉ pha B mới đo được.

## A.7 Cỡ mẫu

`n = (1,96 × sd / Δ)²`, với sd ≈ 20 bp:

| Muốn phát hiện | n |
|---|---|
| lệch 10 bp | 15 |
| lệch 5 bp | **61** |
| lệch 3 bp | **171** |
| lệch 2 bp | 384 |

→ **200 lệnh là mức tối thiểu.**

## A.8 Bốn nguồn sai lệch

| Nguồn | Xử lý |
|---|---|
| Đồng hồ lệch | NTP/chrony; một clock monotonic cho mọi timestamp |
| Mid sai | Lấy mid từ bookTicker **cùng venue**, không dùng giá sàn kia |
| Stale book | mid không đổi > 2s → đánh dấu stale, loại khỏi mẫu |
| Sự kiện | Loại ±3 phút quanh funding; loại lệnh trong nến 1m có range > 3σ |

## A.9 Kiểm chứng chéo bắt buộc

Chạy song song **cùng tín hiệu** với 2 chế độ: 50% maker, 50% taker.

Nếu maker không tốt hơn taker rõ rệt → maker không có giá trị, toàn bộ luận điểm sụp.

## A.10 Cách đọc kết quả

| Kết quả | Diễn giải | Hành động |
|---|---|---|
| markout@10s > +5 bp | Ăn spread thật | Tăng size |
| 0 → +5 bp | Trung tính, edge từ basis | Tiếp tục |
| −3 → 0 bp | Bị pick off nhẹ | Giãn 1 tick, thêm filter fair |
| **< −3 bp** | **Edge là nhiễu bid-ask** | **Dừng** |
| fill rate > 40% + markout âm | Hứng lệnh lớn | Giảm size hoặc dừng |

---

# PHỤ LỤC B — NGUỒN DỮ LIỆU & MÔI TRƯỜNG ĐO

## B.1 Dữ liệu backtest

| | |
|---|---|
| Universe | 18 coin có mặt ở MEXC spot + MEXC perp + Binance perp |
| Thời gian | 2026-11-13 → 2026-11-27 |
| Nến | 1 phút, 20.160 nến/coin, coverage 100% |
| Nguồn | MEXC spot klines, MEXC perp klines, Binance fapi klines |

## B.2 Môi trường đo độ trễ

| | Local (FPT) | VPS Hà Nội (GREENLIFE) | VPS Tokyo (Vultr) |
|---|---|---|---|
| MEXC REST keep-alive | 79 ms | 126 ms | **20 ms** |
| Binance REST keep-alive | 91 ms | 87 ms | **3,7 ms** |
| MEXC spot WS | 118–149 ms | 61–63 ms | **28–46 ms** |
| Binance perp WS | 39 ms | 53 ms | **4 ms** |
| Độ ổn định REST (sd) | 10–41 ms | 27–47 ms | **6–13 ms** |

## B.3 Giới hạn của bằng chứng

- Giá dùng là **close của nến**, không phải bid/ask → σ có thể bị phóng đại bởi bid-ask bounce.
- Mô hình maker giả định khớp hoàn hảo → kết quả là **cận trên**.
- 14 ngày, một regime → chưa đủ kết luận dài hạn.
- Delay 2s là **ngoại suy** từ 0s và 60s, chưa đo trực tiếp.
