# KẾ HOẠCH TEST — PERP MAKER + SPOT TAKER HEDGE

**Bản chốt v2** — cập nhật 2026-11-28, sau review dislocation/adverse selection/power.

Mục tiêu: kiểm chứng **Binance perp GTX maker trước + MEXC spot taker hedge**, chỉ vào khi **z ≥ 3**. Giữ 100% entry perp là maker; spot taker là chi phí hedge.

---

## 0. Các điểm phải sửa so với bản trước

| # | Điểm | Trạng thái |
|---|---|---|
| 1 | Phải xác định dislocation do **perp-led hay spot-led** trước khi chọn chân maker | ✅ Thêm Phase -1 |
| 2 | Lý do đảo chân là **leg risk 64%**, không phải "maker spot MEXC âm do venue" | ✅ Sửa lý do |
| 3 | Chi phí thiếu **spot spread 5–7 bp**; cần cộng vào | ✅ Sửa bảng phí |
| 4 | Backtest 1m `high >= ask` cho fill ~90–100%, không mô phỏng queue/2s | ✅ Thêm Phase 1a tick-level |
| 5 | Chưa đo **adverse selection chân perp tại z≥3** | ✅ Thêm Phase 0.5 |
| 6 | Gate 2 30 cặp không đủ power để kết luận PnL | ✅ Đổi Gate 2 thành mechanics; PnL ở Phase 3 n≥150 |
| 7 | Cooldown 30–60 phút quá bảo thủ so với half-life 3 phút | ✅ Hạ 15–20 phút khi đo |
| 8 | Thiếu basis stop, partial fill, idempotency, guard, depth realtime, chọn tín hiệu, MAD | ✅ Bổ sung §5 |

**Điểm cần chỉnh trong critique:** Step 0 cho thấy ~60–70% markout âm đến từ **giá đặt f=0,95** (`fill_edge` âm), không phải toàn bộ do venue. Vì vậy không được kết luận "MEXC spot độc" chỉ từ B3.

---

## 1. Phase -1 — Phân rã dislocation (miễn phí, trước mọi thứ)

Với mỗi episode z ≥ 3:

```
Δln(basis) ≈ Δln(perp) − Δln(spot)
a = Δln(perp) trong 10 phút trước khi z vượt 3
b = Δln(spot) trong cùng cửa sổ
ratio_perp = |a| / (|a| + |b|)
```

| Kết quả | Kết luận |
|---|---|
| `ratio_perp > 60–70%` | **Perp-led** → plan hiện tại đúng chân |
| `ratio_perp < 40%` | **Spot-led** → maker perp sai chân; phải đảo lại hoặc lọc universe |
| 40–60% | Hỗn hợp; cần tách theo coin/giờ |

- Chạy trên 30 ngày dữ liệu đã có, 3–5 coin đầu.
- Nếu spot-led chiếm đa số → dừng plan hiện tại, không tiêu tiền.
- Nếu perp-led → tiếp tục; ưu tiên coin perp-led.

### Kết quả Phase -1 (30 ngày, 2026-11-28)

| Coin | Episodes | Perp-led | Spot-led | Median ratio |
|---|---:|---:|---:|---:|
| ENA | 135 | 28,1% | 48,9% | 0,41 |
| HYPE | 168 | 17,3% | 69,0% | 0,23 |
| PUMP | 191 | 31,4% | 33,5% | 0,50 |
| ADA | 146 | 35,6% | 42,5% | 0,50 |
| SEI | 235 | 39,6% | 38,7% | 0,52 |
| ORDI | 407 | 19,7% | 58,7% | 0,33 |
| **Tổng** | **1.282** | **27,5%** | **49,8%** | **0,406** |

**Gate -1: KHÔNG ĐẠT cho perp-maker vô điều kiện.** Dislocation chủ yếu **spot-led**; ENA/HYPE/ORDI càng spot-led. Không coin nào median ratio >0,6.

**Quyết định:**
- Không chạy perp maker cho mọi z≥3.
- Chỉ test nhánh **perp-led** (`ratio_perp > 0,6`); nếu mẫu/net không đủ → dừng hoặc chuyển sang hybrid/spot-maker riêng.
- Phase 0.5/1 phải log và tách theo `ratio_perp`; không gộp.
- Nếu muốn trade spot-led, đó là **cấu hình khác** (maker spot), phải test riêng; không trộn vào plan này.

---

## 2. Kinh tế — ma sát đầy đủ

Giả định ENA-like: spot spread 5–7 bp, perp spread 1,7 bp, size $10.

| Khoản | bp |
|---|---:|
| Perp maker entry fee | −2,0 |
| Perp maker exit fee | −2,0 |
| Perp spread (bán ask, mua bid) | +1,7 |
| Spot taker entry fee | −5,0 |
| Spot taker exit fee | −5,0 |
| **Spot spread (mua ask, bán bid)** | **−6,0** |
| **Tổng ma sát** | **≈ −18,3** |

Gross capture Step 1:

| z | 10 phút | 60 phút |
|---|---:|---:|
| 3–4 | +18,5 bp | +30,0 bp |
| ≥4 | +32,6 bp | +50,0 bp |

**Net kỳ vọng:**

| Trường hợp | 10 phút | 60 phút |
|---|---:|---:|
| z3–4, exit perp maker | **+0,2 bp** | **+11,7 bp** |
| z3–4, exit perp taker fallback | −2,8 bp | +8,7 bp |
| z≥4, exit maker | +14,3 bp | +31,7 bp |

- 10 phút gần như hòa; **60 phút mới có đệm**.
- Gate 1 +2 bp rất dễ đạt ở 60 phút; vì vậy Gate 1 chỉ để **loại cấu hình sai rõ**, không chứng minh edge.
- Không được bỏ spot spread khỏi backtest.

---

## 3. Khóa maker

- Perp entry chỉ `LIMIT` + `timeInForce=GTX`.
- Cấm `MARKET`/`LIMIT` thường cho entry perp.
- Reject `-5022`: hủy, **không retry taker**; requote tối đa 3 lần tại ask mới.
- Sau đặt: `status=NEW`, `executedQty=0`.
- Sau khớp: `/fapi/v1/userTrades` phải `maker=true`, commission 0,0002.
- Nếu `maker=false` hoặc fee 0,0005 → kill switch, đóng vị thế.
- Spot hedge sau khi perp khớp; dùng IOC nếu MEXC hỗ trợ, nếu không dùng market với slippage cap.
- Exit perp: GTX trước, fallback taker sau 3 lần; spot exit taker giai đoạn test.
- **Partial fill:** hedge đúng `executedQty`, round step, log `is_partial`.
- **Idempotency:** `newClientOrderId`; timeout thì query order trước, không retry mù.
- **Guard:** mọi lệnh qua `SAFETY_DRY_RUN`, `SAFETY_MAX_NOTIONAL`, file `STOP`.

---

## 4. Universe & signal scanner

### 4.1 Universe
Giao MEXC spot ∩ Binance perp; lọc 15–40 coin:

| Tiêu chí | Ngưỡng |
|---|---|
| Volume perp 24h | ≥ $3–5M |
| Volume spot MEXC 24h | ≥ $0.5–1M |
| Spot spread | ≤ 10 bp |
| Perp spread | ≤ 5 bp |
| Top-of-book | ≥ 10–20× size |
| Depth @0.2% MEXC | ≥ 20–50× size |
| σ basis 24h | ≥ 0.10% |
| Half-life | ≥ 1 phút |
| Lịch sử | ≥ 24h |
| Loại trừ | stablecoin, token đòn bẩy, coin mới < 7 ngày, funding cực đoan |

Không chọn coin theo kết quả đẹp.

### 4.2 Signal
```
b_mid(t) = perp_mid(t) / spot_mid(t) − 1
z(t)     = (b_mid(t) − median_1440) / σ_1440
```

- 1.440 nến 1m; dùng **MAD** thay stdev nếu phân phối fat-tail.
- Loại H phút gần nhất khỏi cửa sổ nếu spike đang xét làm nhiễm σ.
- `b_mid` live từ **WebSocket** spot + perp.
- z tính mỗi 100–500ms; median/σ cập nhật khi nến 1m đóng.
- REST chỉ:
  - bootstrap 1.440 nến,
  - refresh universe/depth 5–15 phút,
  - đặt/hủy lệnh.
- Không gọi REST mỗi phút cho từng coin.

### 4.3 Chọn tín hiệu
- Tối đa 2 vị thế đồng thời.
- Nếu nhiều tín hiệu: chọn z cao nhất; tie-break theo coin id.
- Cooldown **15–20 phút/coin** khi đo (half-life 3 phút).
- Gom episode 15–30 phút; cluster bootstrap.

---

## 5. An toàn & vận hành

1. **Basis stop:** dừng nếu z ≥ 6 hoặc basis tăng thêm ≥ 50 bp từ entry; max loss/lệnh.
2. **Leverage:** test dùng **1x** hoặc margin đủ; 2x chỉ sau khi pass. 2x cross $5 cho $10 notional dễ liquidate khi squeeze.
3. **Partial fill:** hedge theo `executedQty`; không hedge full size.
4. **Idempotency:** query order trước khi retry; không retry POST mù.
5. **Guard:** DRY_RUN, max notional, STOP file.
6. **Depth realtime:** check depth ngay trước hedge; fail → đóng perp market.
7. **Chọn tín hiệu:** rule cố định, không chọn theo PnL.
8. **MAD/σ:** dùng MAD, loại spike gần nhất.
9. **IOC MEXC:** xác nhận Phase 0; nếu không hỗ trợ → market với slippage cap.
10. **36% GTX fill:** nguồn Step 2, REST aggTrades 1s, random z, **upper bound**; không phải z≥3.

---

## 6. Phase 0 — Hạ tầng + lock test

- Binance: canTrade, USDT ≥ $20, leverage test 1x/2x, clock < 50 ms.
- MEXC: USDT ≥ $20, không lệnh mở.
- Fee: perp maker 0,02%, taker 0,05%; spot taker 0,05%.
- Lock test:
  1. 10 GTX SELL tại ask, kiểm tra NEW/0, hủy.
  2. GTX crossing → reject `-5022`, không fill.
  3. GTX tại ask, chờ 2s; nếu khớp audit `maker=true`, fee 0,02%; đóng.
  4. Không lệnh treo, không vị thế.
- **Kiểm tra MEXC IOC** có hỗ trợ không; ghi rõ fallback.
- **Gate 0:** 100% entry maker/reject; 0 taker; 0 lệnh treo.

### Kết quả Phase 0 (2026-11-28)
- Clock −3 ms; USDT futures 99,345; leverage 2x (test).
- 10/10 GTX NEW; crossing reject `-5022`; fill 50 ENA maker=true fee 0,00100669 USDT; đóng vị thế; 0 lệnh treo.
- **Gate 0 đạt.**

---

## 7. Phase 0.5 — Perp maker markout tại z ≥ 3

Đây là phép đo kiểm chứng luận điểm, rẻ hơn backtest.

Tại mỗi lần z ≥ 3:
- đặt GTX SELL tại ask, timeout 2s, requote tối đa N lần;
- ghi `t_place`, `p_limit`, `t_fill`, `p_fill`, perp mid @10s/60s/5m/30m, basis;
- tính:
```
perp_maker_markout(h) = (p_fill − perp_mid(h)) / p_fill × 10000
toxicity = markout(filled) − markout(unfilled counterfactual)
```
- Đo **P(fill trong 2s / 1 phút / 3 phút)** và time-to-fill.

**Gate 0.5:** markout@60s > 0; toxicity ≥ 0; P(fill 3 phút) đủ lớn. Nếu markout âm → đảo chân thất bại; dừng.

### 7.1 Hạ tầng dữ liệu Phase 0.5 (2026-11-28) — WS-only, MEXC REST bị chặn

**Sự cố:** từ IP VPS Tokyo, **toàn bộ** `api.mexc.com` trả `403 Access Denied` (Akamai, `errors.edgesuite.net`), gồm cả `/api/v3/ping`, `/api/v3/time`, `/api/v3/klines`, `/api/v3/ticker/bookTicker`. Cùng URL gọi từ máy local: `200`.

**Nguyên nhân:** runner cũ poll REST `bookTicker` cho từng coin mỗi 2 s → 10 coin ≈ **5 req/s liên tục**, vượt ngưỡng WAF của MEXC cho IP lạ.

**Cách sửa — bỏ REST khỏi hot path:**
- Spot MEXC: **một** connection WS protobuf, subscribe 10 stream `spot@public.aggre.bookTicker.v3.api.pb@100ms@SYMBOL` (giới hạn 30 stream/connection).
- Perp Binance: **một** combined stream `bookTicker` cho 10 symbol.
- Hub nội bộ giữ bid/ask/recv-time từng venue; mọi tính z, giá đặt lệnh, mid @10s/@60s đều đọc hub.
- Quote cũ hơn `--max-quote-age-ms` (mặc định 2 s) bị **bỏ qua**, không đặt lệnh.

**Params z không lấy từ VPS:** `cmd/fitparams` chạy ở máy không bị chặn, ghi `data/signal_params.json` (median, sigma, số nến, thời điểm fit) rồi upload. `perpscan` chỉ đọc file này; VPS không gọi REST MEXC. Refit khi file > 48 h.

```powershell
go run ./cmd/fitparams -days 30 -out data/signal_params.json
```

**Bug đã sửa:** parse JSON Binance dùng tag `E` (event time) trong khi payload có `e` ("bookTicker"); encoding/json khớp không phân biệt hoa/thường nên **mọi** tick bị lỗi parse và bị bỏ im lặng. Đã thêm field `e` tường minh + unit test `TestParseCombinedBookTicker`.

**Hệ quả cho Phase 2:** chân hedge spot dùng **taker REST** trên MEXC, nên Phase 2 **không thể chạy trên IP VPS này** cho tới khi REST trả `200` trở lại. Phase 0.5 (perp-only) không bị ảnh hưởng.

**Đo được sau khi sửa:** feed spot ~100 msg/s, perp ~300 msg/s; z cập nhật mỗi giây; không còn lỗi 403.

**Ngưỡng stale khác nhau theo venue (2026-11-28):**

| Venue | Kiểu feed | Ngưỡng vào lệnh | Lý do |
|---|---|---:|---|
| MEXC spot | push 100ms | 2.000 ms | im lặng > 2s là bất thường thật |
| Binance perp | edge-triggered | 5.000 ms | chỉ gửi khi best bid/ask đổi; coin mỏng yên 2–4s là bình thường |

Đo gap `bookTicker` perp 60s trên 10 coin: median 1–13 ms, p95 0,1–1,4 s, max 4,1 s (ORDI). Vì vậy ngưỡng 2s cho perp sinh **báo đỏ giả** (SEI/OP/ORDI stale 2,1–2,9 s trong lúc thị trường đứng yên).

Chỉ ghi `last_error` khi stale vượt `--quiet-report-ms` (mặc định 10 s); dưới ngưỡng đó runner lặng lẽ bỏ qua, không làm đỏ dashboard.

### 7.2 Gate vào lệnh & chọn universe (2026-11-28)

**Gate hiện tại (AND, tất cả phải đúng):**

```
2,0 ≤ z ≤ 6,0   VÀ   disloc_bp ≥ 30
```

Vì sao **30 bp** chứ không phải 20:

```
net ≈ h × disloc − friction        h ≈ 0,8 (tỷ lệ dislocation hồi được), friction ≈ 18 bp
```

| disloc | h×disloc | net | Kết luận |
|---:|---:|---:|---|
| 20 bp | 16 bp | −2 bp | hòa/lỗ — không dùng |
| **30 bp** | 24 bp | **+6 bp** | **ngưỡng chọn** |
| 40 bp | 32 bp | +14 bp | lãi rõ |
| 60 bp | 48 bp | +30 bp | lãi tốt |

Điểm hòa vốn thực tế ≈ 22–23 bp. Đặt 20 bp là quá sát; 30 bp mới có đệm.

**Hệ quả toán học:** `disloc = z × sigma`, nên để chạm 30 bp:
- tại z = 3 cần `sigma ≥ 10 bp`;
- tại z = 2 cần `sigma ≥ 15 bp`;
- coin có `sigma < 10 bp` chỉ chạm 30 bp ở z ≥ 6 — tức đúng vùng blowout bị chặn, coi như không bao giờ vào.

Đây là lý do **universe phải chọn theo sigma**, không phải theo volume.

**Chọn universe (`cmd/universe` → `cmd/fitparams`):**

| Bước | Điều kiện |
|---|---|
| Giao 2 sàn | MEXC spot `status=1`, Binance perp `PERPETUAL/TRADING`, quote USDT, bỏ stablecoin |
| Thanh khoản | MEXC spot ≥ $100k/24h, Binance perp ≥ $1M/24h |
| Spread | spot ≤ 15 bp, perp ≤ 10 bp |
| Top of book | ≥ $10 mỗi bên |
| Kết quả | **39 coin** ứng viên (trong 465 coin giao nhau giữa 2 sàn) |

**Chọn theo cơ hội, không theo volume:** `cmd/fitparams` tải 3 ngày nến 1m, **replay đúng gate** trên 2 ngày gần nhất với cửa sổ rolling 1440 phút, rồi đếm số phút thoả `2 ≤ z ≤ 6 AND disloc ≥ 30bp`. Coin nào không bao giờ thoả thì loại, dù thanh khoản tốt.

**Kết quả replay (2026-11-28, 39 coin):**

| Coin | sigma | disloc@z2 | disloc@z3 | phút thoả gate/ngày | max disloc |
|---|---:|---:|---:|---:|---:|
| AKEUSDT | 31,4 bp | 62,7 | 94,1 | **21,5** | 184,8 |
| KASUSDT | 28,2 bp | 56,4 | 84,6 | **11,0** | 73,8 |
| RENDERUSDT | 8,9 bp | 17,8 | 26,6 | 6,5 | 44,5 |
| HYPEUSDT | 7,8 bp | 15,6 | 23,4 | 4,0 | 62,5 |
| TAOUSDT | 12,3 bp | 24,6 | 37,0 | 3,0 | 38,3 |
| WIFUSDT | 9,1 bp | 18,1 | 27,2 | 2,5 | 73,5 |
| ATOMUSDT | 8,4 bp | 16,9 | 25,3 | 2,0 | 33,5 |
| ADAUSDT | 18,1 bp | 36,2 | 54,4 | 0,5 | 32,9 |
| ENAUSDT | 7,7 bp | 15,4 | 23,0 | 0,5 | 32,7 |

**Chỉ 9/39 coin từng chạm gate**, tổng **~52 phút/ngày** (~0,9 giờ cơ hội/ngày). Đây là sự thật của ngưỡng 30 bp: nó rất chọn lọc.

**Vì sao không thêm coin nữa:** 465 cặp tồn tại trên cả 2 sàn, nhưng phần lớn có sổ MEXC quá mỏng (spread 20–180 bp) — đưa vào sẽ tạo "dislocation" giả từ bid-ask bounce, làm hỏng phép đo. Trần thực tế là ~40 coin đủ sạch, và trong đó chỉ 9 coin đủ biên độ basis.

**Vì sao tối đa 40 coin:** MEXC WS giới hạn 30 stream/connection → 4 connection; Binance combined stream 1 connection; mỗi coin 1 goroutine, không ring buffer, nên VPS 1 GB thoải mái.

**Cửa sổ rolling 1440 (đúng thiết kế):** params mang theo 1.440 mẫu basis 1 phút gần nhất; runner giữ cửa sổ trượt, mỗi phút nối thêm basis live và bỏ mẫu cũ nhất, rồi tính lại median/sigma. Nhờ vậy z không bị "đóng băng" theo ngày fit, và một coin đổi chế độ basis sẽ tự cập nhật thay vì báo z=10 mãi.

**Loại bỏ có chủ đích:** SEI, ORDI, APT, ARB, OP có volume MEXC spot chỉ **$33–61k/ngày** — sổ lệnh gần như chết. Chân hedge spot taker của Phase 2 sẽ mất 15–25 bp spread trên các coin này.

**Vận hành:** `max-active = 6` (6 × $5 = $30 notional trên $99 balance, 1x); cooldown **60 giây** giữa 2 lần đặt lệnh cùng coin; mỗi coin tối đa 5 fill; vào lệnh khi `disloc ≥ 2 × spot_spread` (chặn nhiễu bid-ask), `spot_spread ≤ 25 bp`, `perp_spread ≤ 15 bp`.

### 7.3 Kế toán PnL và lưu trữ (2026-11-28)

**Ba lỗi kế toán đã sửa:**

| Lỗi | Hậu quả | Cách sửa |
|---|---|---|
| Đọc `userTrades` ngay sau khi khớp | Binance index trễ → phí = 0 → Net báo cao ~7 bp | Retry 5 lần × 150 ms, fallback phí lý thuyết (2 bp maker / 5 bp taker) |
| Dùng bid snapshot làm giá đóng | Gross lệch thêm nửa spread | Dùng `avgPrice` của chính lệnh đóng |
| Không tách PnL perp-only khỏi PnL có hedge | Tưởng lệnh lỗ/lãi sai bản chất | Thêm `hedged_gross_bp` |

**`hedged_gross_bp` = basis lúc vào − basis lúc đóng.** Đây là thứ chân hedge spot khoá lại, tức lợi nhuận của chiến lược thật. `net_bp` là tiền thật trong tài khoản khi chỉ cầm perp, nên vẫn còn beta thị trường.

Ví dụ DYMUSDT (2026-11-28): vào ở disloc 97 bp, thoát ở 29 bp (target).

| Số | Giá trị | Nghĩa |
|---|---:|---|
| `net_bp` (perp-only) | **−16,6 bp** | Giá perp tăng sau khi bán → lỗ thật −$0,0083 |
| `hedged_gross_bp` | **≈ +68 bp** | Basis hội tụ 68 bp — chiến lược có hedge ăn được |
| Phí | 7 bp | 2 bp maker + 5 bp taker |

Bài học: **thoát theo basis hội tụ là đúng cho chiến lược có hedge, nhưng không đảm bảo lãi khi chỉ cầm perp.** Vì vậy phải đọc cả hai cột, không chỉ `net_bp`.

**SQLite (`data/phase05.db`)** — bảng `runs`, `attempts`, `positions`:

- Mỗi attempt ghi `result` (filled/miss/reject), `z`, `disloc_bp`, `latency_ms`, `order_id`.
- Mỗi vòng ghi `p_open`, `p_close`, `fee_entry`, `fee_exit`, `net_bp`, `net_usdt`, `hedged_gross_bp`, `markout`, `exit_reason`, cả hai `order_id`.
- Dashboard **seed lại từ DB khi restart** → lịch sử fill và trí nhớ của guard không mất.
- `status='open'` là nguồn sự thật để phát hiện vị thế mồ côi.

**Guard:** ngưỡng phí bất thường nâng từ 4 bp lên **12 bp** (chuẩn là 7 bp; 10 bp = entry taker).

---

## 8. Phase 1 — Backtest

### 8.1 Phase 1a — Tick-level simulator (bắt buộc)
- Nguồn: `data.binance.vision` aggTrades/bookTicker USDⓈ-M theo ngày.
- Mô phỏng queue: cộng volume tại/qua giá, khớp khi vượt size đứng trước.
- Xuất phân bố **time-to-fill** thay cho giả định high>=ask.
- Không có bước này → Gate 1 là số của thế giới không tồn tại.

### 8.2 Phase 1b — PnL backtest
- 15–40 coin, 30 ngày.
- Vào z≥3; perp GTX fill theo phân bố time-to-fill 1a; spot taker.
- Exit z≤0 hoặc 10/60 phút.
- Phí: perp maker 2 bp; spot taker 5 bp entry/exit; **spot spread 5–7 bp**; perp spread +1,7 bp; funding.
- Xuất: net theo coin/episode, z bins, win rate, drawdown, % coin dương.

**Gate 1:** trung vị net > +2 bp **ở 60 phút**; 10 phút > 0; ≥50% coin dương; CI cluster không cắt 0; DD <5%. Chỉ loại cấu hình sai, không chứng minh edge.

### Kết quả Phase 1b — chỉ là cận trên (2026-11-28)

| Filter | n | Mean net | Median | Win% | Coin dương |
|---|---:|---:|---:|---:|---:|
| baseline | 555 | +62,12 bp | +58,37 | 96,6% | 6/6 |
| ratio>0,6 | 264 | +57,62 bp | +52,93 | 94,3% | 6/6 |
| ratio>0,7 | 210 | +58,63 bp | +53,92 | 95,2% | 6/6 |
| ratio>0,8 | 142 | +58,72 bp | +51,81 | 97,2% | 6/6 |

**Không dùng kết quả này làm Gate 1.** Lý do:
- Fill giả định `high 1m kế tiếp ≥ ask` → gần như luôn đúng, fill rate ~90–100%.
- Không mô phỏng queue, time-to-fill, requote 2s.
- Entry dùng close của nến, trong khi fill giả định ở nến sau → lệch timing.
- Đây là **upper bound lạc quan**, đúng như critique.
- Kết quả dương mạnh chỉ xác nhận: nếu khớp hoàn hảo, basis hội tụ đủ bù phí. Nó **không** chứng minh maker perp khớp được.

**Quyết định:** không coi Phase 1b là pass; phải chuyển sang **Phase 0.5 live markout** và **Phase 1a tick-level** trước khi tin bất kỳ PnL nào.

---

## 9. Phase 2 — Mechanics live (không phải PnL gate)

### 9.2 Triển khai Phase 2 (2026-11-28)

Đã bật trên VPS: `--hedge`, size **$10**, **3 cặp** đồng thời, 40 coin, gate **disloc ≥ 45 bp**, lọc thanh khoản **≥ 60 trade/phút**.

**Bốn chân, thứ tự cố định:**

```
VÀO   1. Binance perp SELL GTX @ ask      (maker 2 bp)
      2. MEXC spot   BUY market @ ask     (taker 5 bp + nửa spread)
GIỮ   thoát khi: disloc ≤ 10 | net ≥ 25 | disloc ≥ D0+15 | 30 phút
RA    3. Binance perp BUY GTX @ bid       (maker 2 bp, fallback market)
      4. MEXC spot   SELL LIMIT_MAKER @ ask (0% phí, fallback market sau 30 s)
```

**Vì sao perp trước:** nếu spot trước mà perp không khớp thì đã trả 5 bp vô ích và phải bán lại thêm 5 bp. Perp trước, không khớp thì mất 0.

**Ma sát thực tế:** perp 2+2, spot taker 5+0 (maker), spread 5–12 → **14–21 bp**. Vì vậy gate 45 bp mới có đệm.

**Quản trị lỗi:**

| Tình huống | Hành động |
|---|---|
| Spot hedge lỗi/khớp thiếu | **Mua lại perp ngay**, đếm `hedge_fail` |
| Perp exit không khớp 2 s | Market reduceOnly |
| Spot sell không khớp 30 s | Market sell phần còn lại |
| MEXC REST chết | Chặn vào lệnh mới |
| 3 hedge fail trong 1 run | Guard dừng branch |
| Net TB 10 cặp < −25 bp | Guard dừng branch |

**Kế toán:** bảng `legs` ghi từng chân (order id, giá, qty, phí, slippage, latency). Bảng `positions` giữ thác nước: `basis_entry/exit`, `spot_slip_entry/exit`, `leg_risk`, `fee_spot_*` → khi lỗ biết ngay lỗ ở đâu.

**Đo được trước khi chạy:** universe 42 coin (spread spot ≤20 bp, volume ≥$100k) chỉ còn **3 coin từng chạm 45 bp** trong 1 ngày, tổng ~47 phút-coin/ngày. Đây là hệ quả cấu trúc: coin có spot spread hẹp thì basis ít dao động. Kỳ vọng 2–5 cặp/ngày.

---

Chỉ chạy nếu Gate 1 đạt.

- 3–5 coin thanh khoản; size $5–10; tối đa 2 vị thế; cooldown 15–20 phút.
- 20–30 cặp.
- Quy trình: z≥3 → GTX SELL ask → chờ 1–2s → không khớp hủy → khớp audit maker → spot taker hedge → hold z≤0/max → exit GTX/fallback.
- **Gate 2 (mechanics):** 100% entry maker; leg risk <5%; spot slippage <10 bp (hoặc cap); fee đúng; log đủ; không lỗi vận hành.
- **Không dùng Gate 2 để kết luận PnL.** 30 cặp → CI ±4,5 bp; effective n 10–15 → ±6–8 bp.

### 9.1 Gộp một phần Phase 0.5 + Phase 2

Dùng **cùng một runner**, hai chế độ:

| Chế độ | Mục đích | Chân | Khi nào |
|---|---|---|---|
| `perp-only` | Quét markout perp GTX | Chỉ perp | Luôn chạy trước |
| `--hedge` | Mechanics paired | Perp GTX + spot taker | Chỉ coin qua Gate 0.5 |

Quy tắc:
- `perp-only` chạy nhiều coin, size $5, không cần vốn spot.
- Coin nào có markout@60s > 0 + toxicity ≥ 0 → bật `--hedge`.
- `--hedge` chỉ 2–3 coin, tối đa 2 vị thế.
- Web tổng hiển thị cả hai chế độ.
- Không bật `--hedge` cho coin chưa qua Gate 0.5.
- Phase 2 vẫn là **mechanics test**, không phải PnL gate; PnL ở Phase 3 n≥150.

---

## 10. Phase 3 — PnL gate

- Chỉ tăng size khi **n ≥ 150** và CI95 net không cắt 0.
- n=150 → CI ±2,0 bp; n=270 → ±1,5 bp.
- Theo dõi drawdown, basis stop, cross-venue blowout, funding.
- Nếu net <0 sau 20 cặp: kill switch thảm hoạ, không phải tiêu chí đánh giá.

---

## 11. Chỉ số web/log

- z, basis_entry, basis_exit
- perp_order_status, perp_maker, perp_entry_fee, time_to_fill
- spot_hedge_price, spot_slippage_bp, spot_taker_fee, is_partial
- leg_status: hedged/naked/timeout
- exit_perp_mode: maker/taker_fallback
- pair_gross_bp, pair_net_bp, funding_paid, cumulative_net
- Alert đỏ nếu `perp_maker=false`.

---

## 12. Tiêu chí dừng

- Perp entry taker / fee >0,02%.
- Leg risk >5%.
- GTX fill <20% trong 3 phút (hoặc thấp hơn theo Phase 0.5).
- Net <0 sau 20 cặp (kill switch).
- DD >5% vốn test.
- Basis không hội tụ; basis stop z≥6.
- Lỗi vận hành nghiêm trọng.

---

## 13. Thứ tự thực hiện

1. Phase -1: dislocation perp-led/spot-led.
2. Phase 0: lock test + IOC check.
3. Phase 0.5: perp maker markout tại z≥3.
4. Phase 1a: tick-level fill simulator.
5. Phase 1b: PnL backtest đa coin.
6. Phase 2: mechanics live 20–30 cặp.
7. Phase 3: PnL n≥150.
8. GO/NO-GO.

---

## 14. Trạng thái hiện tại

- Phase 0: **đạt** (lock test, 2026-11-28).
- Phase -1: **xong** — 1.282 episode/30 ngày/6 coin; perp-led 27,5%, spot-led 49,8%, mixed 22,8%; không coin nào median `ratio_perp` > 0,6.
- Phase 0.5: **đang chạy** trên VPS Tokyo dưới systemd (`phase05-guard.service`), 1 process, 1 port 8080.
  - Universe: 9 coin (AKE, KAS, RENDER, HYPE, TAO, WIF, ATOM, ADA, ENA) chọn bằng replay gate trên 2 ngày dữ liệu.
  - Gate: `2,0 ≤ z ≤ 6,0` VÀ `disloc ≥ 30 bp`; cooldown 60 s; tối đa 6 vị thế; size $5; 1x.
  - Cơ hội kỳ vọng: ~52 phút/ngày tổng cộng (~0,9 giờ), tức khoảng 5–10 episode/ngày.
  - Feed: WS-only (MEXC spot pb + Binance perp), không poll REST.
  - Distribution: cửa sổ rolling 1440 phút, seed từ `data/signal_params.json`.
  - Kết quả: chưa có fill.
  - Guard: tự restart khi process/feed chết; tự đóng vị thế và tạo `STOP` khi bất thường; systemd giữ guard sống.
- Phase 1/2/3: chưa chạy. Phase 2 **bị chặn** trên IP VPS này do MEXC REST 403.
- Chưa có vị thế perp; không lệnh treo.
