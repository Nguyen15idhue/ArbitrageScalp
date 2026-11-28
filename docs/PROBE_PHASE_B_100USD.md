# KẾ HOẠCH TEST PHA B — PROBE $100

| | |
|---|---|
| **Mục đích** | Đo chất lượng khớp maker trước khi đầu tư xây hệ thống |
| **Vốn** | **$100** (tồn kho ~$70 + chi phí ~$12 + đệm) |
| **Chi phí dự kiến** | **~$12** |
| **Thời gian** | 4–6 ngày lịch (33 phút chạy thực tế) |
| **Sàn test** | MEXC spot (chân có rủi ro cao nhất) |
| **Trạng thái** | ⬜ Chưa bắt đầu |
| **Tài liệu liên quan** | `BASIS_ARBITRAGE_DESIGN_v1.md` — Phụ lục A |

---

## 0. TÓM TẮT

Đây là **thí nghiệm lấy mẫu**, không phải giao dịch kiếm lời.

Câu hỏi duy nhất cần trả lời:

> *Khi lệnh maker của tôi khớp, giá sau đó 10 giây tốt hơn hay xấu hơn giá tôi khớp?*

- Nếu **tốt hơn hoặc bằng** → maker khả thi → có cơ sở xây hệ thống.
- Nếu **xấu hơn** → maker chỉ khớp khi bị đẩy giá → toàn bộ kế hoạch sụp.

Không cần tín hiệu. Không cần hedge. Không cần hệ thống đầy đủ.

---

## 1. MỤC TIÊU

| # | Mục tiêu | Đo bằng |
|---|---|---|
| 1 | Đo markout của lệnh maker | bp, tại 8 mốc thời gian |
| 2 | Tách adverse selection khỏi điều kiện thị trường | so sánh khớp vs không khớp |
| 3 | Xác định fill rate thực tế | % |
| 4 | Kiểm tra size có làm markout tệ đi không | thang $30/$100/$300 |
| 5 | Kiểm tra độc tính tại thời điểm z≥3 | probe theo tín hiệu |

---

## 2. BẢN CHẤT THÍ NGHIỆM

### 2.1 Tại sao phải đặt lệnh thật

Adverse selection **vô hình** cho đến khi khớp:

- Nhìn sổ lệnh: chỉ thấy bid/ask, không biết giá có đi qua mình không.
- Đặt lệnh: khớp hay không khớp chính là dữ liệu.

**Nhóm "không khớp" là nhóm đối chứng.** Không có nó, không phân biệt được "thị trường xấu" với "tôi bị chọn lọc ngược".

### 2.2 Cơ chế

```
1. Đặt LIMIT_MAKER $30–50 tại best bid (hoặc best ask)
2. Chờ 1–2 giây
3. Không khớp → hủy
4. Khớp → đóng ngay bằng market
5. Ghi mid tại t0, +200ms, +1s, +2s, +5s, +10s, +30s, +60s
```

### 2.3 Cái gì đo được / không đo được

| Đo được | Không đo được |
|---|---|
| Fill rate | Edge basis (việc của backtest) |
| Fill edge (½ spread) | Chất lượng hedge chân kia |
| Adverse drift | Rủi ro giữ lệnh 3–15 phút |
| Markout tổng hợp | Ảnh hưởng của size lớn |

---

## 3. GIẢ THUYẾT & TIÊU CHÍ

### 3.1 Giả thuyết

```
H0: markout@10s = 0   (khớp không bị chọn lọc ngược)
H1: markout@10s < 0   (bị chọn lọc ngược)
```

### 3.2 Tiêu chí thành công

| # | Tiêu chí | Ngưỡng | Bắt buộc |
|---|---|---|---|
| 3.1 | Số fills | ≥ 200 | ✅ |
| 3.2 | Fill rate | 5–15% | ✅ |
| 3.3 | **markout@10s** | **≥ 0** | ✅ |
| 3.4 | **Chênh filled − unfilled** | **≥ 0** | ✅ |
| 3.5 | markout@60s − @10s | > −5 bp | ✅ |
| 3.6 | Không self-trade | 0 | ✅ |
| 3.7 | Cancel ratio | < 95% | ✅ |
| 3.8 | Mẫu rải qua ≥ 3 khung giờ | OK | ✅ |

---

## 4. NGÂN SÁCH $100

| Khoản | Số tiền | Ghi chú |
|---|---|---|
| Tồn kho cần thiết | $60–80 | 2 lệnh × $30–40 |
| Chi phí giao dịch | $8–12 | xem bảng dưới |
| Đệm biến động | $10–20 | |
| **Tổng cam kết** | **$100** | |
| **Còn lại sau test** | **~$88–92** | tiền không bị tiêu, chỉ mất phí |

### Chi tiết chi phí (200 fills × $40)

| Khoản | Tính toán | Chi phí |
|---|---|---|
| Phí maker MEXC | 0% | $0 |
| Phí đóng (taker 0,05%) | 200 × $40 × 0,05% | $4 |
| Spread khi đóng (~0,1%) | 200 × $40 × 0,1% | $8 |
| **Tổng** | | **~$12** |

> Lệnh **không khớp** không tốn phí (maker 0%, hủy miễn phí).

---

## 5. THAM SỐ

| Tham số | Giá trị | Lý do |
|---|---|---|
| Size | **$30–50** | đủ đo, rủi ro ~0 |
| Giá đặt | best bid / best ask | giống lệnh thật |
| Loại lệnh | `LIMIT_MAKER` | post-only |
| Timeout hủy | **1–2 giây** | cân bằng mẫu/tồn kho |
| Đóng khi khớp | Market ngay | không giữ vị thế |
| Số probe | 200 → 600 → 2.000 | chia 3 mức |
| Tần suất | 1 probe/giây | dưới rate limit |
| Số coin | 1–3 coin đạt bộ lọc | bắt đầu 1 coin |
| Khung giờ | ≥ 3 khung khác nhau | tránh thiên lệch |

---

## 6. THIẾT KẾ THÍ NGHIỆM

### 6.1 Ba chế độ

| Chế độ | Khi nào probe | Đo gì |
|---|---|---|
| **A. Ngẫu nhiên** | liên tục | độc tính nền |
| **B. Theo tín hiệu** | khi z ≥ 3 | **độc tính đúng điều kiện chiến lược** |
| **C. Thang size** | luân phiên $30/$100/$300 | size có làm tệ đi không |

**Chế độ B là quan trọng nhất** — dùng kết quả này để quyết định.

### 6.2 Nhóm đối chứng

Mọi probe — khớp hay không — đều ghi mid tại các mốc.

```
Nhóm A: khớp       → mid thay đổi bao nhiêu?
Nhóm B: không khớp → mid thay đổi bao nhiêu?
Chênh lệch = adverse selection thật
```

### 6.3 Phía đặt lệnh

Luân phiên buy/sell. Nếu chỉ một phía độc → có thể chỉ đặt phía còn lại trong chiến lược.

---

## 7. CÁC BƯỚC THỰC THI

### BƯỚC B1 — Chuẩn bị

**Giải thích:** có môi trường và quyền tối thiểu để chạy probe.

**Việc cần làm**

1. Tạo API key MEXC spot: `SPOT_DEAL_WRITE`, IP whitelist, **tắt rút tiền**.
2. Nạp **$100 USDT** vào MEXC spot.
3. Chọn 1 coin đạt bộ lọc (σ ≥ 0,10%, spread ≤ 0,10%, volume ≥ $3M).
4. Kiểm tra `minNotional` và `stepSize` của coin.

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B1.1 | Key đặt/hủy được lệnh | OK |
| B1.2 | Số dư | ≥ $100 |
| B1.3 | Coin có spread live | ≤ 0,10% |
| B1.4 | Min notional | < $30 |
| B1.5 | Đồng hồ lệch | < 50 ms |

**Checklist test**

- [x] `GET /api/v3/time` trả `serverTime` — offset +3…+13 ms
- [x] `GET /api/v3/tradeFee?symbol=...` trả `makerCommission = 0`
- [x] `GET /api/v3/apiKeyInfo` không chứa `SPOT_WITHDRAW_*` — key không có quyền rút tiền
- [ ] Đặt IP whitelist (khuyến nghị) — hiện trống, key hết hạn sau 90 ngày
- [x] Đặt `LIMIT_MAKER` $5 → hủy thành công (28/11/2026, `CANCELED`, số dư không đổi)
- [ ] Kiểm tra fee trong Trade History = 0 — chưa có fill; `exchangeInfo` + `tradeFee` đều báo maker 0%
- [x] Đọc được `bookTicker` từ WS pb — 10 msg/s, ack `code:0`
- [x] Lệch đồng hồ < 50 ms — đo qua `/api/v3/time`, chưa kiểm tra chrony trên máy này
- [x] Screener Go chọn coin — `TAOUSDT`, funding 4h, σ 0,104%, half-life 2,6 phút
- [x] Kiểm tra filter lệnh TAO — tick 0,01 / step 0,01 / minNotional $5; `/order/test` $5 OK

> `canWithdraw` trong `/api/v3/account` là cờ của **tài khoản**, không phải quyền của API key. Muốn kiểm tra quyền key, dùng `GET /api/v3/apiKeyInfo` và đọc `permissions`.
>
> Số dư thực tế $92,12 (28/11/2026) — giữ nguyên theo quyết định; vẫn đủ tồn kho $60–80 + phí ~$12.

**Kết quả B1 — chọn coin (28/11/2026)**

Lệnh screener:

```powershell
go run ./cmd/screener --size 40 --funding-hours 4 --min-depth 3000 --min-volume-mexc 3000000
```

| Chỉ số | TAOUSDT |
|---|---|
| Funding interval (Binance) | **4 giờ** |
| σ basis 24h | **0,104%** |
| Half-life | **2,6 phút** |
| Spot spread | 7,0 bp |
| Perp spread | 0,5 bp |
| Volume 24h MEXC / Binance | $4,28M / $67M |
| Depth @0,2% MEXC / Binance | **$3.130** / $587.045 |
| Top-of-book | $32 |
| Tick / step / minNotional | 0,01 / 0,01 / $5 |

> **Ngoại lệ Phase B có ghi nhận:** không có coin funding 4h nào đạt đồng thời depth MEXC ≥ $30k. TAO đạt toàn bộ tiêu chí còn lại; depth $3,1k vẫn đủ cho probe $40 (order chiếm ~1,3% depth). Ngưỡng $30k giữ nguyên cho live Phase C; Phase B dùng `PROBE_MIN_DEPTH_USDT=3000`.
>
> **Funding 4h chỉ là lựa chọn cho test nhanh Phase B** (để có 3 chu kỳ trong ngày). Live/sau này không ràng buộc funding 4h; chọn coin theo bộ lọc và phí thực tế.

**Kết quả đã đạt (từ phiên nghiên cứu)**

| Hạng mục | Trạng thái | Bằng chứng |
|---|---|---|
| Phí maker MEXC spot | ✅ | `GET /api/v3/tradeFee` bằng key thật: maker 0%, taker 0,05% |
| Endpoint WS | ✅ | `wss://wbs-api.mexc.com/ws` |
| Channel pb | ✅ | bookTicker pb nhận 199 msg/20s |
| Bộ lọc coin | ✅ | screener Go; TAOUSDT đạt σ/half-life/spread/volume, depth Phase B $3,1k |
| Tài khoản thật | ✅ | `/account` + `/order/test` OK, USDT 92,12 (28/11/2026) |
| Đặt/hủy lệnh thật | ✅ | `LIMIT_MAKER` $5 @ bid−10% → `CANCELED`, USDT không đổi |
| Fill thật (đo fee) | ⬜ | chưa chạy — sẽ xác nhận qua `fee_paid` ở fill đầu của pilot |
| Quyền key | ✅ | `apiKeyInfo`: `SPOT_ACCOUNT_READ`, `SPOT_DEAL_READ/WRITE`, `SPOT_TRANSFER_READ`; **không có** `SPOT_WITHDRAW_*` |
| IP whitelist | ⚠️ | `ipWhiteList` trống → key hết hạn sau 90 ngày (không bắt buộc cho probe) |
| Đồng hồ | ✅ | lệch server +10 ms (REST từ VN ~120–150 ms) |

**Lưu ý về phí API**

- `exchangeInfo` trả phí ở **cấp symbol** (`symbols[].makerCommission/takerCommission`), không phải cấp gốc. Endpoint chuyên dụng là `GET /api/v3/tradeFee?symbol=...` (có ký).
- Cả hai nguồn của tài khoản này đều trả **maker 0% / taker 0,05%** (BTC, ETH, SEI, ADA): `exchangeInfo.makerCommission = 0`, `tradeFee.makerCommission = 0`.
- Thông báo chung trên trang API Key ghi maker 0,06% / taker 0,08% là bảng phí API futures/trường hợp khác, không áp cho spot của tài khoản này.
- Nếu fill maker đầu tiên có `fee_paid > 0` → dừng probe, tính lại ngân sách trước khi chạy tiếp.

**Ghi chú**

- MEXC spot API **không** được giảm giá MX → taker thật 0,05% (BULLA 0,08%).
- Không dùng WARP/VPN.
- Bật `MaxIdleConnsPerHost ≥ 20` ngay từ đầu.

---

### BƯỚC B2 — Viết probe core

**Giải thích:** script tối thiểu đặt → chờ → hủy/đóng → log.

**Việc cần làm**

1. Kết nối WS pb, giữ mid realtime trong ring buffer.
2. Hàm `placeProbe(side, price, size)` → trả `orderId`.
3. Hàm `cancel(orderId)`.
4. Hàm `closeMarket(side, qty)` khi khớp.
5. Logger ghi đủ trường (mục 8).
6. Vòng lặp: 1 probe/2 giây (không chồng lấn), BUY-only ở Phase B.

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B2.1 | Đặt lệnh post-only không bị chuyển taker | 100% |
| B2.2 | Hủy trong 1–2s | ≥ 99% |
| B2.3 | Đóng market trong 500ms sau khớp | ≥ 99% |
| B2.4 | Log đủ 12 trường | 100% |
| B2.5 | Không rò rỉ kết nối sau 1h | OK |
| B2.6 | Rate limit | không 429 |

**Checklist test**

- [x] Chạy 20 probe trên coin test, không lỗi — 20 probe thật $30, 0 fill, 0 error, 20 cancel
- [x] Kiểm tra log: có `mid_t0…mid_t60s` — B3 dùng đủ 8 mốc
- [x] Kiểm tra `close_cost_bp` ghi riêng — có thêm `fee_paid`, `slippage_cost_usdt`
- [x] Kiểm tra không self-trade — tối đa 1 lệnh mở, `openOrders = []`
- [x] Kiểm tra cancel ratio — 20/20 = 100%
- [x] Kiểm tra đóng vị thế đúng số lượng — cleanup tự động khi interrupt; đã đóng tay 0,22 TAO
- [x] Web monitor — `:8080`, có fills, markout, chi phí luỹ kế/probe

**Kết quả đã đạt**

| Hạng mục | Trạng thái | Bằng chứng |
|---|---|---|
| Định nghĩa log schema | ✅ | 12 trường + cost |
| Công thức markout | ✅ | A.3 trong tài liệu thiết kế |
| Script probe Go | ✅ | `cmd/probe`, REST + WS pb + journal |
| Dry-run | ✅ | 3 probe, log đủ mid |
| 20 probe thật | ✅ | $30, 0 fill, 0 error, cancel 100% |
| Web monitor | ✅ | `:8080`, cost card + bảng |
| Unit test | ✅ | proto/book/http200/config/stats |
| `go test -race` | ⚠️ | máy Windows không có gcc/CGO; đã chạy `go test` thường |

**Ghi chú**

- Rate limit MEXC: order + cancel **chung 12 req/s** → 1 probe/s = 2 req/s, an toàn.
- Dùng `newClientOrderId` để idempotent.
- Đóng bằng market chấp nhận taker 0,05% — đây là chi phí chẩn đoán, không phải chi phí chiến lược.
- **Phase B chạy BUY-only** vì MEXC spot không cho SELL nếu không có tồn kho base (`30005 Oversold`). Điều này đo đúng chân long spot khi vào lệnh. SELL-side cần inventory, để Phase C.

---

### BƯỚC B3 — Pilot 200 probe

**Giải thích:** chạy mẻ nhỏ để phát hiện vấn đề sớm và xem xu hướng.

**Việc cần làm**

1. Chạy 200 probe ở chế độ ngẫu nhiên.
2. Tính markout sơ bộ.
3. Kiểm tra tính hợp lệ của log.

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B3.1 | Số probe | 200 |
| B3.2 | Fills | ≥ 15 |
| B3.3 | Log hợp lệ | ≥ 95% |
| B3.4 | Không lỗi vận hành | 0 |

**Checklist test**

- [x] 200 probe hoàn tất — 171 + 30 = 201 bản ghi hợp lệ
- [x] Không có lệnh nào bị kẹt — `openOrders = []` sau cleanup
- [x] Không có chân trần — cleanup tự đóng base còn lại
- [x] markout sơ bộ tính được — `reports/b3-ena`

**Kết quả đã đạt**

| Hạng mục | Trạng thái | Bằng chứng |
|---|---|---|
| Chạy pilot | ✅ | 201 probe, VPS Tokyo |
| Fills | ✅ | 16 (7,96%) |
| Log hợp lệ | ✅ | 201/201 |
| Lỗi vận hành | ⚠️ | lần đầu dừng ở 185 do close partial/`30004`; đã fix, chạy bù 30 |
| **markout@10s** | ❌ | **−5,12 bp** (CI ±3,00); @60s −6,55 bp |
| Toxicity | ❌ | −4,97 bp |
| Chi phí | ✅ | $0,2075 cho 201 probe |

> **Kết luận B3:** đủ số lượng và fill rate, nhưng markout âm rõ. Chưa chạm ngưỡng dừng sớm B3 (< −10 bp) nên chuyển B4 để xác nhận; nếu B4 vẫn < −3 bp thì dừng theo đúng kế hoạch.
>
> Đo trên VPS Tokyo: MEXC keep-alive ~21 ms, Binance ~4,6 ms. Từ VN, cùng cấu hình chỉ đạt ~4% fill; đây là khác biệt hạ tầng, không phải code.

**Ghi chú**

- Nếu markout đã **âm mạnh** (< −10 bp) → có thể dừng sớm, tiết kiệm $10.
- 200 probe chỉ đủ thấy xu hướng lớn, chưa đủ kết luận.

---

### BƯỚC B4 — 600 probe

**Giải thích:** đủ mẫu để phát hiện lệch 5 bp.

**Việc cần làm**

1. Chạy thêm để đạt 600 probe tổng.
2. Rải qua ≥ 2 khung giờ.
3. Chạy cả chế độ B (theo tín hiệu z≥3) nếu có tín hiệu.

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B4.1 | Tổng probe | 600 |
| B4.2 | Fills | ≥ 50 |
| B4.3 | CI 95% của markout | ±5,5 bp |
| B4.4 | ≥ 2 khung giờ | OK |

**Checklist test**

- [ ] Đủ 600 probe
- [ ] Có mẫu ở ≥ 2 khung giờ
- [ ] Có ít nhất 10 probe theo tín hiệu
- [ ] markout tính theo trọng số size

**Kết quả đã đạt**

| Hạng mục | Trạng thái |
|---|---|
| Chạy 600 | ⬜ |

**Ghi chú**

- Nếu markout < −3 bp ở mức này → dừng, không cần chạy 2.000.

---

### BƯỚC B5 — 2.000 probe (full)

**Giải thích:** đủ mẫu để kết luận với CI ±2,8 bp.

**Việc cần làm**

1. Chạy đủ 2.000 probe.
2. Rải qua ≥ 3 khung giờ, ≥ 2 ngày.
3. Chạy đủ 3 chế độ A/B/C.

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B5.1 | Tổng probe | 2.000 |
| B5.2 | **Fills** | **≥ 200** |
| B5.3 | CI 95% | ±2,8 bp |
| B5.4 | ≥ 3 khung giờ | OK |
| B5.5 | ≥ 100 probe theo tín hiệu | OK |

**Checklist test**

- [ ] Đủ 2.000 probe
- [ ] Đủ 200 fills
- [ ] Đủ 3 khung giờ
- [ ] Đủ 3 chế độ
- [ ] Không có sự cố self-trade
- [ ] Cancel ratio < 95%

**Kết quả đã đạt**

| Hạng mục | Trạng thái |
|---|---|
| Chạy full | ⬜ |

**Ghi chú**

- 2.000 probe ÷ 1/s = 33 phút chạy.
- Tổng thời gian phơi nhiễm thật: 200 fills × 1,5s ≈ **5 phút**.
- Rải qua 2–4 ngày để tránh thiên lệch khung giờ.

---

### BƯỚC B6 — Phân tích

**Giải thích:** biến log thành quyết định.

**Việc cần làm**

1. Tính markout tại 8 mốc.
2. So sánh filled vs unfilled.
3. Tách theo phía, theo giờ, theo size.
4. Tính CI 95%.
5. So sánh chế độ A (ngẫu nhiên) vs B (theo tín hiệu).

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B6.1 | Đường cong markout đủ 8 mốc | OK |
| B6.2 | Có so sánh filled/unfilled | OK |
| B6.3 | Có CI 95% | OK |
| B6.4 | Có tách theo phía | OK |
| B6.5 | Có so sánh A vs B | OK |

**Checklist test**

- [ ] Bảng markout theo mốc thời gian
- [ ] Bảng filled vs unfilled
- [ ] Bảng theo buy/sell
- [ ] Bảng theo size
- [ ] Kết luận có/không đạt tiêu chí 3.3–3.5

**Kết quả đã đạt**

| Hạng mục | Trạng thái | Bằng chứng |
|---|---|---|
| Công thức phân tích | ✅ | A.3 |
| Ngưỡng đọc kết quả | ✅ | A.4, A.10 |
| Báo cáo | ⬜ | chưa |

**Ghi chú**

- Dùng trung bình có trọng số size, không dùng trung bình cộng.
- Loại các probe có mid stale > 2s.
- Loại các probe trong ±3 phút quanh funding.

---

### BƯỚC B7 — Quyết định

**Giải thích:** dùng kết quả để quyết định có xây hệ thống hay không.

**Yêu cầu cần đạt**

| # | Tiêu chí | Ngưỡng |
|---|---|---|
| B7.1 | Kết luận rõ ràng | GO / NO-GO |
| B7.2 | Có số liệu chứng minh | OK |

## Bảng quyết định

| Kết quả | Kết luận | Hành động |
|---|---|---|
| markout@10s ≥ +5 bp, chênh ≥ 0 | **GO mạnh** | Xây hệ thống |
| markout@10s 0 → +5 bp | **GO** | Xây, theo dõi chặt |
| markout@10s −3 → 0 bp | **GO có điều kiện** | Giãn 1 tick, probe lại 500 |
| markout@10s < −3 bp | **NO-GO** | Dừng |
| Chênh filled/unfilled < −5 bp | **NO-GO** | Dừng — bị chọn lọc ngược |
| Fill rate > 40% + markout âm | **NO-GO** | Dừng |

**Kết quả đã đạt**

| Hạng mục | Trạng thái |
|---|---|
| Bảng quyết định | ✅ |
| Quyết định thực tế | ⬜ |

---

## 8. LOG SCHEMA

```text
probe_id
coin, venue, side
mode                 # random | signal | size-ladder
t_signal, z          # nếu mode=signal
t_place, p_limit, size
book_at_place: bid, ask, mid, spread_bp, depth_top
t_cancel             # nếu không khớp
t_fill, p_fill, qty_fill, is_partial
mid_t0, mid_200ms, mid_1s, mid_2s, mid_5s, mid_10s, mid_30s, mid_60s
t_close, p_close, close_cost_bp
fee_paid
```

Trường bắt buộc: `t_fill`, `p_fill`, `mid_t0`, `mid_t10s`, `size`, `side`.

---

## 9. CỠ MẪU & THỜI GIAN

### 9.1 Công thức

```
CI 95% = 1,96 × sd / √n        (sd ≈ 20 bp)
```

| Số fills | CI 95% | Kết luận được |
|---|---|---|
| 20 | ±8,8 bp | xu hướng lớn |
| 50 | ±5,5 bp | markout âm mạnh |
| **200** | **±2,8 bp** | **≥0 hay <−3bp** |
| 800 | ±1,4 bp | chính xác hơn, không đổi quyết định |

### 9.2 Thời gian

| Mức | Probe | Thời gian chạy | Chi phí |
|---|---|---|---|
| Pilot | 200 | 3 phút | $1,2 |
| Giữa | 600 | 10 phút | $3,6 |
| **Full** | **2.000** | **33 phút** | **$12** |

Rải qua 2–4 ngày lịch để có ≥ 3 khung giờ.

---

## 10. RỦI RO & KIỂM SOÁT

| Rủi ro | Dấu hiệu | Kiểm soát |
|---|---|---|
| Rate limit | 429 | ≤ 2 probe/s |
| Bị gắn cờ do hủy nhiều | cảnh báo từ sàn | cancel ratio < 95% |
| Self-trade | 2 lệnh khớp nhau | không đặt 2 phía cùng coin |
| Tồn kho tích lũy | vị thế tăng | đóng market ngay |
| Đóng vị thế làm nhiễu markout | markout lệch | ghi `close_cost_bp` riêng |
| Chọn thời điểm có lợi | mẫu lệch | probe liên tục, rải giờ |
| Mid stale | mid không đổi > 2s | loại khỏi mẫu |

---

## 11. KẾT QUẢ ĐÃ ĐẠT (từ phiên nghiên cứu)

| Hạng mục | Trạng thái | Bằng chứng |
|---|---|---|
| Bản chất & mục tiêu probe | ✅ | tài liệu thiết kế, Phụ lục A |
| Công thức markout | ✅ | A.3 |
| Ngưỡng đánh giá | ✅ | A.4, A.10 |
| Thiết kế nhóm đối chứng | ✅ | A.9 |
| Cỡ mẫu & CI | ✅ | A.7 |
| Chi phí & thời gian | ✅ | $12, 33 phút |
| Phí maker MEXC spot = 0% | ✅ | `GET /api/v3/tradeFee` (key thật, 28/11/2026) |
| Kết nối API + quyền đặt lệnh | ✅ | `/account` + `/order/test` OK |
| Đồng hồ | ✅ | lệch server +10 ms |
| WS pb hoạt động | ✅ | 199 msg/20s |
| **Script probe** | ⬜ | chưa viết |
| **Chạy probe** | ⬜ | chưa |
| **Kết luận** | ⬜ | chưa |

---

## PHỤ LỤC A — API & PSEUDOCODE

### A.1 Endpoint

| Chức năng | Endpoint |
|---|---|
| Đặt lệnh | `POST https://api.mexc.com/api/v3/order` |
| Hủy lệnh | `DELETE https://api.mexc.com/api/v3/order` |
| Trạng thái | `GET https://api.mexc.com/api/v3/order` |
| Sổ lệnh | `GET https://api.mexc.com/api/v3/depth` |
| WS market data | `wss://wbs-api.mexc.com/ws` |
| Channel | `spot@public.aggre.bookTicker.v3.api.pb@100ms@SYMBOL` |

### A.2 Pseudocode

```text
on bookUpdate:
    mid = (bid + ask) / 2
    push mid vào ring buffer với timestamp

loop mỗi 1 giây:
    side = alternate(buy, sell)
    price = (side == buy) ? best_bid : best_ask

    t_place = now()
    order = place(orderType=LIMIT_MAKER, side, price, size)
    log(book_at_place, t_place, price, size)

    wait 1..2s

    if not filled(order):
        cancel(order)
        log(t_cancel)
    else:
        t_fill = filledTime(order)
        p_fill = avgFillPrice(order)
        log(t_fill, p_fill)
        closeMarket(opposite(side), filledQty)
        log(t_close, p_close)

    # luôn ghi mid tại các mốc, kể cả khi không khớp
    schedule log(mid_t200ms, mid_t1s, mid_t2s, mid_t5s, mid_t10s, mid_t30s, mid_t60s)
```

### A.3 Giới hạn

| | |
|---|---|
| Rate limit order+cancel | 12 req/s |
| Stream / connection | 30 |
| PING | mỗi 20s |
| Ngắt nếu không có data | 60s |
| Ngắt nếu không subscription | 30s |

---

## PHỤ LỤC B — CÔNG THỨC

```python
# fill edge
fill_edge_bp = side * (mid_t0 - p_fill) / mid_t0 * 10000

# adverse drift
adverse_bp = side * (mid_t10s - mid_t0) / mid_t0 * 10000

# markout
markout_bp = side * (mid_t10s - p_fill) / p_fill * 10000

# trung bình có trọng số
markout_avg = sum(m * q for m, q in zip(markout_bp, qty)) / sum(qty)

# khoảng tin cậy
ci95 = 1.96 * stdev(markout_bp) / sqrt(n)

# chênh lệch filled vs unfilled
toxicity = mean(markout_filled) - mean(markout_unfilled)
```

---

## PHỤ LỤC C — ĐỌC KẾT QUẢ

| markout@10s | Diễn giải | Hành động |
|---|---|---|
| > +5 bp | Ăn spread thật | GO mạnh |
| 0 → +5 bp | Trung tính, edge từ basis | GO |
| −3 → 0 bp | Bị pick off nhẹ | Giãn 1 tick, probe lại |
| < −3 bp | Edge là nhiễu bid-ask | NO-GO |

| Hình dạng đường cong | Ý nghĩa |
|---|---|
| Ngang ở +½ spread | Không bị pick off |
| Giảm rồi phẳng | Bị đẩy giá tạm thời |
| Giảm liên tục | Flow độc — không làm maker |
| Tăng lại | Nhiễu, chấp nhận được |
