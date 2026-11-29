# PHASE 2B — TOÀN BỘ UNIVERSE + HAI CHÂN MAKER

> Ngày lập: 2026-11-29 03:01 UTC
> Trạng thái: **kế hoạch đã chốt, chưa triển khai**
> Phạm vi: `cmd/perp_scan`, `cmd/universe`, `cmd/fitparams`, `internal/store`,
> `internal/live`, `scripts/guard_phase05.py`
> Tiền đề: Phase 2 (bản 40 coin, gate 45bp) chạy 7h55m với **0 attempt** — xem §1.

---

## 1. Chẩn đoán hiện trạng

### 1.1 Số đo tại thời điểm lập kế hoạch

```
uptime            7h55m (28.497 s)
attempts          0
fills             0
feed spot/perp    2 ms / 2 ms          (WS sống)
mexc_rest         ok · http 200 · 22 ms
disloc max         6,2 bp  (ADAUSDT)
disloc median     −1,8 bp
coin có disloc>20  0 / 40
coin có disloc>45  0 / 40
```

### 1.2 Nguyên nhân

Không phải lỗi runner. Hai nguyên nhân cộng lại:

1. **Gate 45 bp không thể chạm trên universe hiện tại.** 40 coin đang chạy đều là
   major: BTC σ 0,8 bp, XRP 1,8, BNB 1,8, SOL 2,7. Với σ = 1 bp thì 45 bp là 45σ.
2. **Bộ lọc universe đã loại đúng những coin có dislocation.** `cmd/universe`
   lọc `spot spread ≤ 20 bp` + `top ≥ $200`. Trên MEXC, coin có sổ dày thì basis
   hẹp; coin basis rộng thì spread rộng. Hai điều kiện này loại chéo nhau.

Bằng chứng: BULLAUSDT (spot $1,98M, perp $100M, 1,95M lệnh/24h, spread 11,4 bp,
top $18,7) bị loại **chỉ vì top $18,7 < $200** — trong khi lệnh $10 chỉ cần top $15.

### 1.3 Số coin theo từng mức lọc (đo 2026-11-28)

| Mức lọc | Số coin |
|---|---:|
| Giao nhau MEXC spot ∩ Binance perp | 464 |
| + spot ≥ $50k/24h, perp ≥ $200k/24h | 445 |
| + top-of-book ≥ $5 | 335 |
| + spot spread ≤ 60 bp | 244 |
| + spot spread ≤ 25 bp | 162 |

Cơ hội 45 bp (120 coin lỏng nhất, 24h nến 1m): **183 phút-coin/ngày, 33 coin**.
Cơ hội 30 bp: **604 phút-coin/ngày, 72 coin**.

---

## 2. Quyết định đã chốt

| # | Hạng mục | Quyết định |
|---|---|---|
| 1 | Gate dislocation | **30 bp** |
| 2 | Số vị thế đồng thời | **8** (giới hạn bởi số dư, xem §7.1) |
| 3 | Cách vào lệnh | **Đồng thời hai chân maker**, có fallback và **giới hạn số lần rơi sang taker** |
| 4 | Universe | **464 coin ngay**, không deploy theo nấc |
| 5 | Exit | Giữ policy A: `disloc ≤ 10`, `net ≥ 25 bp`, `basis stop 15 bp`, hold 30m |
| 6 | Size | $10 giữ nguyên (Phase 2 là đo, không tối ưu PnL) |

---

## 3. Thay đổi 1 — Universe: toàn bộ coin giao dịch được

### 3.1 Điều kiện vào danh sách

Chỉ giữ điều kiện **"đặt lệnh được"**, bỏ mọi điều kiện **"đẹp"**:

| Điều kiện | Ngưỡng | Lý do |
|---|---|---|
| MEXC spot, quote USDT, `status=1`, `isSpotTradingAllowed` | bắt buộc | đặt được lệnh |
| Binance USDⓈ-M, `PERPETUAL`, `TRADING` | bắt buộc | đặt được lệnh |
| Base không thuộc stablecoin | loại | basis là peg noise |
| Spot 24h volume | ≥ $50.000 | dưới mức này spread 50–100 bp |
| Perp 24h volume | ≥ $200.000 | cùng lý do |
| Spot spread | **không lọc** | biến động theo giờ; kiểm tra lúc vào |
| Top-of-book | **không lọc** | biến động 0,3×–5× trong vài giờ; kiểm tra lúc vào |
| Số coin | **0 = tất cả** | |

Kỳ vọng: **~445 coin** (464 giao nhau trừ stablecoin + volume chết).

### 3.2 Sửa `cmd/universe/main.go`

- Default đổi thành: `-min-mexc-vol 50000 -min-perp-vol 200000 -max-spot-spread-bp 0
  -max-perp-spread-bp 0 -min-top-usdt 0 -min-perp-trades 500 -limit 0`.
- Thêm helper: giá trị `0` = tắt lọc (không so sánh).
- Giữ nguyên phần ghi `Rows` (metrics) — dùng cho dashboard và để audit.
- Kiểm tra `minPerpTrades` vẫn phải > 0 (500) để loại coin chết hoàn toàn.

### 3.3 Sửa `cmd/fitparams/main.go`

- `-limit 0` = không cắt theo số cơ hội.
- Default `-min-opps-per-day 0`, `-min-sigma-bp 0`: đây là bộ lọc **cơ hội**,
  không phải **khả năng giao dịch**; runner tự quyết định lúc vào lệnh.
- Thêm `-seed-minutes 720`: 464 coin × 1440 mẫu ≈ 6 MB params; hạ còn ~3 MB.
  `signal.Window` vẫn giữ 1440 phút và tự bù dần khi chạy.
- `-min-disloc-bp` truyền vào phải **khớp gate runner (30)** để `opps_per_day` đúng nghĩa.
- Chạy **ở máy local**, không chạy trên VPS (MEXC đã 403 IP VPS một lần).
  `-sleep 400ms` → 445 coin × 2 venue ≈ 6 phút.

### 3.4 Hệ quả tài nguyên

| Hạng mục | 40 coin | 464 coin |
|---|---:|---:|
| MEXC WS connection (15 stream/conn) | 3 | **31** |
| Binance WS connection (50 symbol/conn, 2 stream/symbol) | 1 | **10** (928 stream) |
| Msg/s ước tính (spot + perp) | ~1.200 | **~14.000** |
| Goroutine worker | 40 | 464 |

---

## 4. Thay đổi 2 — Vào lệnh bằng hai chân maker

### 4.1 Cấu trúc chi phí

| Chân | Hiện tại | Hai chân maker |
|---|---:|---:|
| Vào perp (GTX) | 2 bp | 2 bp |
| Vào spot | **5 bp (taker)** | **0 bp (maker)** |
| Ra perp (GTX) | 2 bp | 2 bp |
| Ra spot (maker / fallback taker) | 0 / 5 bp | 0 / 5 bp |
| **Tổng phí** | **9 bp** | **4 bp** (xấu nhất 9 bp) |

Hoà vốn giảm từ ~22 bp xuống ~8–10 bp (phí + leg risk). Đây là lý do gate hạ
được từ 45 → 30 bp mà vẫn còn đệm.

### 4.2 Luồng chuẩn

```
snapshot 2 sổ (WS, không REST)
  │
  ├─ kiểm tra: top_spot ≥ 1,5×size, top_perp ≥ 1,5×size
  │            spot_spread ≤ 40bp, perp_spread ≤ 15bp
  │            disloc ≥ 30bp, 2 ≤ z ≤ 6, trades/min ≥ 60
  │
  ├─► perp  LIMIT + GTX  SELL @ ask      (maker, 2 bp)
  └─► spot  LIMIT_MAKER  BUY  @ bid      (maker, 0 bp)
       đặt cách nhau ≤ 2 ms
  │
  ├─ cả hai khớp ─────────────► giữ cặp, sang vòng exit (policy A)
  ├─ một chân khớp ──────────► vào state machine §4.3
  └─ không chân nào khớp ────► cancel cả hai, ghi attempt "miss"
```

### 4.3 State machine khi chỉ một chân khớp

Mục tiêu: **không được để chân đã khớp thành vị thế một chân**, nhưng cũng
**không được biến mọi lần lệch thành một cú taker ngay lập tức**.

```
t0      : chân A khớp (A = perp hoặc spot)
t0+0    : cancel chân B (REST, ~4 ms)
t0+0..5s: RE-QUOTE chân B bằng maker, giá cải thiện 1 tick về phía khớp
          (perp: ask − 1 tick; spot: bid + 1 tick)
t0+5s   : nếu chân B vẫn chưa khớp → quyết định:
            disloc hiện tại ≥ gate  → TAKER hoàn tất chân B (1 lần duy nhất)
            disloc < gate           → TAKER đóng chân A (unwind, 1 lần duy nhất)
t0+8s   : nếu lệnh taker lỗi/timeout → retry 1 lần, sau đó đóng market bất chấp giá
```

Quy tắc cứng:

- **Tối đa 1 chân taker cho mỗi cặp.** Không bao giờ cả hai chân đều taker.
- **Tối đa 1 lần re-quote maker** cho chân còn thiếu (không chase quá 1 tick).
- **Thời gian một chân tối đa 8 s.** Quá 8 s → đóng market, ghi `leg_timeout`.
- Nếu `disloc` đã rơi dưới gate trong lúc chờ → unwind chân đã khớp, **không**
  cố hoàn tất cặp (edge đã mất, thà chịu 5 bp còn hơn giữ cặp âm).
- Nếu MEXC không truy cập được (`mexc_rest` fail) → chỉ chạy chân perp và
  huỷ ngay, không để trạng thái nửa vời.

### 4.4 Cơ chế hạn chế rơi sang taker

Đây là yêu cầu riêng của lần chạy này, thực hiện bằng 4 lớp:

| Lớp | Cơ chế | Ngưỡng |
|---|---|---|
| 1 | Chân spot đặt **trước** chân perp 2 ms (spot là chân khó khớp hơn) | — |
| 2 | Re-quote maker 1 tick thay vì taker ngay | 5 s |
| 3 | Taker chỉ dùng khi `disloc ≥ gate` (edge còn) | 30 bp |
| 4 | Theo dõi `taker_leg_share`; vượt ngưỡng thì dừng run | > 50 % sau 20 cặp |

`taker_leg_share = số chân taker / (2 × số cặp)`. Mục tiêu < 25 %.

### 4.5 Code

`cmd/perp_scan/hedge.go`

- `placeMakerPair(ctx, btc, mc, ...) (perpOrd, spotOrd, err)` — đặt 2 lệnh đồng thời.
- `buySpotMaker(ctx, mc, sym, qty, lot, bid) (*mexc.Order, error)` —
  `LIMIT_MAKER BUY` tại bid; nếu bị từ chối "would take" → lùi 1 tick, thử lại 1 lần.
- `waitPair(ctx, btc, mc, perpOrd, spotOrd, deadline) (perpFill, spotFill, gapMS)` —
  poll `GetOrder` mỗi 300 ms; trả về chân nào đã khớp.
- `requoteMissing(ctx, ...)` — huỷ + đặt lại maker 1 tick.
- `completeLeg(ctx, ...)` / `unwindLeg(ctx, ...)` — taker có giới hạn như §4.3.
- Giữ nhánh cũ sau flag `--spot-taker` để A/B khi cần.

`internal/mexc/rest.go`

- Đảm bảo `PlaceOrder` truyền `price` cho `LIMIT_MAKER` **BUY**.
- Map lỗi post-only-would-take sang sentinel `ErrMakerWouldTake` để hedge.go xử lý
  riêng (hiện chỉ dùng LIMIT_MAKER cho SELL nên nhánh này chưa có).
- Ghi rõ `code`, `msg`, `orderId`, `clientOrderId` khi lỗi (bất biến AGENTS §4.4).

`internal/store/store.go`

- Thêm cột: `leg_gap_ms`, `one_side_fill` (bool), `taker_legs` (int 0..2).
- `Waterfall()` thêm `spot_maker_share` và `taker_leg_share`.

### 4.6 Log bắt buộc thêm vào `probes.jsonl` / bảng `legs`

```
entry_mode            dual-maker | perp-only | spot-taker (fallback cũ)
perp_maker            bool
spot_maker            bool
t_fill_first          ms (chân khớp trước)
leg_gap_ms            |t_fill_spot − t_fill_perp|
leg_move_bp           giá chân thứ hai dịch chuyển trong lúc chờ
requote_n             số lần re-quote (0..1)
taker_leg_used        0 | 1
unwind_reason         "" | disloc_gone | timeout | mexc_down | requote_fail
```

---

## 5. Thay đổi 3 — Tham số mới

| Tham số | Cũ | Mới | Lý do |
|---|---:|---:|---|
| `--min-disloc-bp` | 45 | **30** | 30 − 10 (phí+slip) ≈ +12 bp còn lại |
| `--min-z` / `--max-z` | 2 / 6 | 2 / 6 | giữ |
| `--min-disloc-to-spread` | 2,0 | **1,5** | không còn trả spread spot, chỉ cần vượt nhiễu mid |
| `--max-spot-spread-bp` | 25 | **40** | spread chỉ còn ảnh hưởng lúc thoát |
| `--max-perp-spread-bp` | 15 | 15 | giữ |
| `--min-trades-per-min` | 60 | 60 | discriminator mạnh nhất (<60 → −21,6 bp) |
| `--max-zone-minutes` | 30 | **90** | gate 30 bp làm episode dài hơn |
| `--max-active` | 3 | **8** | xem §7.1 |
| `--cooldown` | 5m | **60s** | khớp với guard; tránh spam cùng coin |
| `--entry-wait` | — | **5s** (mới) | thời gian giữ maker trước khi re-quote |
| `--requote-wait` | — | **3s** (mới) | thời gian maker sau re-quote |
| `--leg-timeout` | — | **8s** (mới) | trần tuyệt đối cho một chân |
| `--min-top-mult` | — | **1,5** (mới) | `top_usdt ≥ 1,5 × size`, đọc từ WS, miễn phí |
| `--spot-exit-wait` | 30s | 30s | giữ |
| Exit policy A | — | giữ | `disloc≤10`, `net≥25`, `basis stop 15`, hold 30m |

---

## 6. Thay đổi 4 — Frontend phân trang

### 6.1 API

- `/api/summary`: **bỏ** mảng `symbols` (464 × 400 B ≈ 185 KB mỗi 2 s).
  Thêm `symbols_total`, `symbols_ok` (có đủ 2 feed), `feed.msg_per_s`.
- Thêm `/api/symbols?page=1&per=50&sort=disloc&dir=desc&filter=all`
  → `{total, page, per, pages, rows}`.
  `filter`: `all | zone | active | error | tradeable`.
- `/api/fills?page=1&per=25` nếu số fill vượt 200.

### 6.2 UI (`cmd/perp_scan/page.go`)

- Thanh điều khiển trên bảng coin:
  - ô tìm theo symbol
  - chip lọc: Tất cả / Trong zone / Đang giữ / Lỗi / Đủ điều kiện vào
  - chọn cỡ trang: 25 / 50 / 100 / 200
  - nút `‹ 1 2 3 … n ›`
- Giữ `page/sort/filter` trong URL hash → F5 không mất chỗ.
- Sort mọi cột; mặc định `disloc` giảm dần.
- Cột thêm cho universe rộng: `trades/min`, `top spot $`, `top perp $`,
  `spread spot/perp`, `SNR = disloc/spread`, `attempts`, `fills`.
- Tự refresh 2 s nhưng **không nhảy trang, không reset ô tìm**.
- Card mới: `Taker leg share`, `Spot maker share`, `leg_gap` trung vị.

---

## 7. Thay đổi 5 — Hạ tầng cho 464 coin (bắt buộc)

Bỏ phần này thì deploy sẽ hỏng ngay, không phải "chạy chậm".

| # | Vấn đề | Hiện tại | Ở 464 coin | Sửa |
|---|---|---|---|---|
| 1 | `loadSpotMeta` gọi `exchangeInfo` **mỗi symbol** | 40 request | **464 request burst → MEXC 403** | lấy 1 lần `ExchangeInfo(ctx,"")` trong `main`, truyền `map[string]spotMeta` vào worker |
| 2 | `SetLeverage` mỗi worker lúc start | 40 | 464 lệnh đồng loạt → Binance 429 | gọi lazy ở lần attempt đầu, giãn 200 ms |
| 3 | `live.Hub` khoá `mu.RLock()` mỗi update | ~1.200 msg/s | ~14.000 msg/s | shard 16 khoá theo hash symbol, hoặc `atomic.Pointer[Quote]` |
| 4 | `waitFeed` tolerance 5 % | 2 coin | 23 coin | giữ, nhưng log rõ danh sách coin chết |
| 5 | `snapshot()` sort 464 phần tử mỗi request | 40 | 464 | chỉ sort trang hiện tại ở handler `/api/symbols` |
| 6 | 31 WS connection MEXC | 3 | 31 | giữ `maxStreamsPerConn = 15`, backoff hiện có |
| 7 | CPU 1 vCPU | ? | ước 70–100 % | thêm `feed.msg_per_s`; nếu > 70 % kéo dài 10 phút → nâng VPS 2 vCPU |

Kiểm tra danh sách coin có feed: coin nào sau 90 s không có quote spot hoặc perp
thì bị đánh dấu `feed_dead` trong dashboard và **không** được worker đánh giá
(không tính là lỗi, không chặn coin khác).

---

## 8. An toàn

### 8.1 Số dư và số slot

```
Số dư (xác nhận lại trước deploy): ~90 USDT spot / ~99 USDT perp
size $10, hedge 1:1 → mỗi cặp cần $10 spot + $10 margin perp
max-active thực tế = min(90/10, 99/10) = 8        ← đã chốt = 8
```

Nếu muốn 10 slot: nạp thêm ≥ $15 lên spot (hoặc hạ size còn $8). Không đổi
trong lần chạy này.

### 8.2 Bất biến giữ nguyên

- 1 lệnh mở / symbol / sàn; không buy và sell cùng lúc trên cùng coin.
- Spot leg luôn `LIMIT_MAKER` (post-only) hoặc market khi unwind.
- Perp leg luôn `LIMIT + GTX`, market chỉ khi unwind/đóng.
- Kiểm tra `STOP` file trước mỗi lệnh.
- Không dùng MEXC futures.
- Không chạy khi `mexc_rest` fail.

### 8.3 Guard (`scripts/guard_phase05.py`)

Luật dừng mới:

| Luật | Ngưỡng | Hành động |
|---|---|---|
| `hedge_fails` | ≥ 3 | dừng (giữ nguyên) |
| `taker_leg_share` | > 50 % sau 20 cặp | **dừng** — chân maker không khớp được |
| `spot_maker_share` | < 30 % sau 20 cặp | cảnh báo to, không dừng |
| `leg_timeout` | > 3 lần | dừng |
| `net_bp` trung bình | < −25 bp | dừng (giữ nguyên) |
| `markout@10s` | < −10 bp sau 10 fill | dừng (giữ nguyên) |
| active kéo dài | > 180 s | dừng (giữ nguyên) |
| vị thế mồ côi | quét **cả Binance và MEXC** | đóng market + STOP |

Tham số guard phải khớp runner: `GATE.min-disloc-bp = 30`, `MAX_ACTIVE = 8`,
`SIZE = 10`, `COOLDOWN = 60s`, và thêm `--entry-wait 5s --requote-wait 3s --leg-timeout 8s`.

### 8.4 Deploy

- Chỉ deploy khi `active = 0` (không có vị thế mở).
- Tạo `STOP` trước khi thay binary; xoá sau khi build xong.
- `git pull` → `go build` → `systemctl restart guard`.
- 5 phút đầu theo dõi: `symbols_total ≈ 445`, `symbols_ok ≥ 90 %`, `msg_per_s`,
  CPU, `mexc_rest ok`.

---

## 9. Thứ tự thực hiện

| # | Việc | File | Ước lượng |
|---|---|---|---|
| 1 | Universe mới + fitparams all-coin, chạy local | `cmd/universe`, `cmd/fitparams` | 2 h + 10 phút chạy |
| 2 | Bulk `exchangeInfo`, lazy `SetLeverage`, shard hub lock, `msg_per_s` | `cmd/perp_scan/main.go`, `internal/live/hub.go` | 2 h |
| 3 | Entry hai chân maker + state machine §4.3 | `cmd/perp_scan/hedge.go`, `internal/mexc/rest.go` | 4 h |
| 4 | Cột log mới + Waterfall maker share | `internal/store/store.go` | 1,5 h |
| 5 | `/api/symbols` + FE phân trang | `cmd/perp_scan/main.go`, `page.go` | 2,5 h |
| 6 | Guard: luật mới, quét 2 sàn, tham số | `scripts/guard_phase05.py` | 1 h |
| 7 | `gofmt`, `go vet`, `go test -race ./...`, unit test cho state machine | — | 1,5 h |
| 8 | Deploy 464 coin + giám sát 30 phút | VPS | 1,5 h |

Tổng: ~16 h, chia 2–3 phiên.

### 9.1 Definition of Done (theo AGENTS §9)

- [ ] `gofmt` sạch, `go vet` sạch, `go test -race ./...` pass.
- [ ] Unit test: state machine §4.3 (cả 3 nhánh), `buySpotMaker` xử lý `ErrMakerWouldTake`,
      `floorStep`/`ceilStep` giữ nguyên hành vi, phân trang `/api/symbols`.
- [ ] Không secret trong code/log/test.
- [ ] Log đúng schema §4.6, có `run_id`, `probe_id`.
- [ ] Dashboard trả 464 coin, phân trang đúng, F5 giữ trang.
- [ ] `mexc_rest` không bị 403 sau 30 phút chạy (kiểm tra đây là dấu hiệu §7 mục 1).
- [ ] Tài liệu cập nhật: file này + `PERP_MAKER_HEDGE_TEST_PLAN.md` mục 9.3.

---

## 10. Cách đánh giá sau khi chạy

### 10.1 Số liệu kỳ vọng

Từ dữ liệu 24 h đã đo (120 coin lỏng nhất), ngoại suy cho 445 coin:

| Gate | Coin có cơ hội | Phút-coin/ngày (120) | Ngoại suy 445 |
|---|---:|---:|---:|
| 45 bp | 33 | 183 | ~400–600 |
| 30 bp | 72 | 604 | ~1.800–2.500 |

Ở 30 bp: trung bình **1,2–1,7 coin nằm trong zone tại mỗi thời điểm** → 8 slot
là dư. Attempt ≈ 1–2/phút.

Nếu hai chân cùng khớp 15–30 %: **15–40 cặp/ngày** ở size $10.

### 10.2 Ba số phải đọc sau 30 cặp

| Chỉ số | Ngưỡng tốt | Nếu xấu thì sao |
|---|---|---|
| `spot_maker_share` | ≥ 60 % | < 50 % → lợi thế phí của hai chân maker không có thật, quay lại spot taker |
| `leg_gap_ms` trung vị | ≤ 500 ms | > 2 s → chọn coin sai (sổ mỏng), siết `min-trades-per-min` lên 120 |
| `leg_risk_bp` | ≤ 8 bp | > 12 bp → adverse selection ở entry, phải nâng gate lại |
| `basis_capture_bp` | ≥ 20 bp | < 15 bp → hội tụ đến muộn, tăng `max-hold` hoặc hạ gate |

### 10.3 Bảng quyết định (AGENTS §8.1, áp dụng cho hedged net)

| Kết quả | Kết luận |
|---|---|
| `net_bp ≥ +5` sau 30 cặp, `taker_leg_share ≤ 25 %` | **GO** — giữ cấu hình, chạy tới 200 cặp |
| `net_bp` 0 → +5 | GO có điều kiện — nâng gate lên 35 bp, chạy lại 100 cặp |
| `net_bp` −3 → 0 | xem lại `leg_risk` và `spot_maker_share` trước khi kết luận |
| `net_bp < −3` sau 30 cặp | **NO-GO** — dừng, ghi lại |
| `taker_leg_share > 50 %` | **NO-GO cho kiến trúc dual-maker** — quay lại perp-maker + spot-taker |

---

## 11. Rủi ro và cách chặn

| Rủi ro | Khả năng | Tác động | Chặn |
|---|---|---|---|
| MEXC 403 do 464 request `exchangeInfo` | cao nếu bỏ §7.1 | không hedge được | bulk 1 lần |
| CPU 1 vCPU không tải nổi 14k msg/s | trung bình | feed trễ > 2 s, gate sai | theo dõi `msg_per_s` + CPU; nâng 2 vCPU |
| Chân spot maker không khớp → taker nhiều | trung bình | mất lợi thế phí | 4 lớp §4.4 + guard dừng ở 50 % |
| "Chỉ spot khớp" tạo long spot ngoài ý muốn | thấp | rủi ro hướng | `leg-timeout 8s` + unwind taker |
| Gate 30 bp làm net âm | trung bình | mất tiền | dừng theo bảng §10.3 sau 30 cặp |
| 464 coin làm dashboard nặng | chắc chắn nếu không phân trang | không xem được | §6 |
| Params 6 MB load chậm | thấp | chậm khởi động 1–2 s | `-seed-minutes 720` |

---

## 12. Việc không làm trong lần này

- Không đổi exit policy A/B (đang chờ kết quả).
- Không tăng size, không thêm slot ngoài 8.
- Không thêm sàn thứ ba.
- Không tối ưu PnL, không lọc coin theo kết quả.
- Không chạy Phase C.

---

## 13. Nhật ký triển khai

### 2026-11-29 — B1 đến B7

**B1. Universe mới:** `cmd/universe` chỉ còn điều kiện giao dịch được (0 = tắt lọc).
Chạy thật: **444 coin** ghi vào `data/universe.json`. `cmd/fitparams` thêm
`-seed-minutes 720`, `-limit 0`, `-min-opps-per-day 0`, `-min-sigma-bp 0`.
`validate_params.py` hạ `MIN_SAMPLES` xuống 600 cho khớp seed 720.
`scripts/refit.sh` cập nhật cờ mới (gate 30, limit 0).

**Đo lại top-of-book bằng depth thật (BULLAUSDT, MEXC spot):**

| | Giá trị |
|---|---:|
| Spread | 29,6 bp |
| L1 bid / ask | $14 / $25 |
| Cộng 10 mức | $1.278 / $1.309 |
| Trượt khi mua $200 | 0,2 bp |
| Trượt khi mua $500 | 14,9 bp (ăn qua gap 18–30 bp) |

⇒ L1 **không phải** thước đo thanh khoản, và `top ≥ 1,5×size` sẽ loại oan đúng
những coin tốt. Thay bằng kiểm tra **trượt giá thực** trên 20 mức sổ spot
(`--max-entry-slip-bp 5`); L1 chỉ còn là pre-filter rẻ.

**B2. Hạ tầng 464 coin:**
- `loadSpotMetas`: một request `exchangeInfo` cho tất cả coin (trước đây mỗi coin
  một request → 464 request burst → nguy cơ 403).
- `SetLeverage` gọi lazy ở lần attempt đầu, không gọi lúc worker start.
- `live.Hub` shard 16 khoá theo hash symbol + counter atomic; `Health` thêm
  `uptime_s` và `sync_per_s` để theo dõi tải.

**B3. Entry hai chân maker:** `enterPair` đặt spot `LIMIT_MAKER BUY` @ bid trước,
perp `LIMIT+GTX SELL` @ ask sau (2 ms). Giữ 5 s → re-quote maker 1 lần 3 s →
tối đa **1 chân taker/cặp**, chỉ khi `disloc` còn ≥ gate; nếu không thì unwind.
Quyết định nằm trong hàm thuần `decideFallback` để test được.

**B4. Store:** thêm `leg_gap_ms`, `taker_legs`, `spot_entry_maker`; Waterfall thêm
`spot_maker_share`, `taker_leg_share`, `leg_gap_ms`. Sửa luôn lỗi cũ: `fee_bp`
trước đây là trung bình **USDT** chứ không phải bp.

**B5. API/FE:** `/api/summary` bỏ mảng 450 coin; thêm `/api/symbols` phân trang
server-side (page/per/sort/dir/filter/q). Dashboard có ô tìm, chip lọc, chọn cỡ
trang, phân trang cả bảng coin và bảng fills, giữ trạng thái trong URL hash.

**B6. Guard:** tham số 30bp/8 slot/60s; thêm luật dừng `taker_leg_share > 50%`,
cảnh báo `spot_maker_share < 30%`, ngưỡng phí 16 bp; baseline số dư spot lúc
khởi động và phát hiện **spot mồ côi** trên MEXC (2 lần liên tiếp → dừng và bán);
`close_all` giờ dọn cả chân spot.

**B7. Test:** `cmd/perp_scan/hedge_test.go` — `walkSlip` trên đúng book BULLA
($10–200 ≤ 1 bp, $500 ≥ 5 bp), sổ rỗng/vượt sổ trả worst-case, bảng
`decideFallback` 7 nhánh, `topUSDT`. `go test ./...` pass; `-race` chạy trên VPS
(máy Windows không có gcc).

### 2026-11-29 — B8 deploy

Kết quả sau deploy (VPS Tokyo, Debian 12, 1 vCPU):

| Hạng mục | Số đo |
|---|---|
| Coin nạp | 444, có đủ 2 feed: 438–444 |
| Tin nhắn WS | ~8.500–10.000 msg/s |
| CPU perpscan | 29–35 % (1 vCPU) |
| RAM | 27–39 MB (máy còn 640 MB trống) |
| MEXC REST | ok · 200 · 18–22 ms |
| Feed age | spot 1–2 ms, perp 1–2 ms |

**Sự cố 1 — `@aggTrade` rỗng.** Ngay sau deploy, `trades/min = 0` cho **toàn bộ**
444 coin, nên gate `trades ≥ 60` chặn mọi lệnh. Đo trực tiếp:

```
wss://fstream.binance.com/stream?streams=btcusdt@aggTrade   -> không nhận được gì (5 s)
wss://fstream.binance.com/stream?streams=btcusdt@trade      -> nhận ngay
wss://fstream.binance.com/stream?streams=btcusdt@bookTicker/btcusdt@aggTrade
                                                            -> chỉ thấy bookTicker
```

⇒ Binance USDⓈ-M **không gửi** stream `@aggTrade` (dù tài liệu có ghi). Đổi sang
`@trade`: 440/444 coin có trades, `sync_per_s` ~9.000.

**Sự cố 2 — nhãn trạng thái gây hiểu sai.** Bảng cũ chỉ có 4 nhãn
(`WAIT / Z·LOWbp / READY / ACTIVE`) và gộp mọi lý do vào `Z·LOWbp`, nên
XVSUSDT (z 2,49 · disloc 84,5 bp) hiện "Z·LOWbp" trong khi lý do thật là
**trades = 0**. Nay nhãn là **điều kiện chặn đầu tiên** theo đúng thứ tự runner:

```
ACTIVE → NO FEED → Z ngoài → TRADES n → LOW BP → SPREAD → SNR → READY
```

**Sự cố 3 — mã hoá tiếng Việt.** Một dòng chú thích thêm bằng script PowerShell
bị lưu sai bảng mã (`Tr?ng th?i…`). Đã sửa; quét lại toàn repo (`.go`, `.py`,
`.sh`, `.md`) không còn chuỗi lỗi.

**Quan sát cần theo dõi:** tại 03:40 UTC, `z` lớn nhất trong 444 coin chỉ 1,93 →
**0 coin** trong khoảng `2 ≤ z ≤ 6`. Replay 24h dự phóng 7.858 phút-coin/ngày
(tương đương ~5,4 coin đồng thời), nhưng phân bố co cụm: phần lớn cơ hội đến
từ vài đợt dislocation, giữa các đợt thì im. Cần ≥ 1 giờ quan sát để xác nhận.

### 2026-11-29 04:00 — Sự cố 4: VPS treo sau ~6 phút chạy 444 coin

**Triệu chứng:** dashboard timeout ngay cả khi gọi từ chính VPS
(`local_http=000`), sau đó `sshd` cũng không gửi nổi banner SSH. Process
`perpscan` **vẫn sống**, RAM còn 69 MB trống, **không** OOM, TCP vẫn mở.

**Nguyên nhân:** livelock do tranh chấp khoá toàn cục trong hot path.

| Chỗ | Tần suất |
|---|---|
| `stats.quote()` lấy `stats.mu` **write-lock** mỗi lần đánh giá mỗi coin | ~10.000 lần/s (444 coin × ~22/s) |
| `stats.quote()` gọi `hub.TradesPerMin()` → thêm `rateMu` toàn cục | ~10.000 lần/s |
| Handler `/api/symbols` giữ **read-lock** và lặp 444 coin | mỗi lần dashboard poll (2 s) |

Go `RWMutex` ưu tiên writer, nên reader bị xếp sau hàng đợi writer → handler
không lấy được khoá, CPU quay trong futex; trên 1 vCPU việc này bóp nghẹt cả
`sshd`.

**Cách sửa (đã deploy):**

1. `symState{mu, v}` — mỗi coin một khoá riêng; worker của coin đó là writer duy
   nhất nên hot path chỉ chạm khoá của chính nó.
2. `TradesPerMin` ra khỏi hot path: worker tự đo **1 lần/giây** rồi ghi vào
   `symStat`; dashboard đọc giá trị đã cache.
3. `snapshot()` và `symbolPage()` copy từng coin rồi xử lý **ngoài** khoá; trang
   coin không còn gọi hub.
4. Thêm `--eval-interval-ms 100` (trước đây chặn ở 5 ms → ~10k lần đánh giá/s).
5. systemd: `CPUQuota=85%`, `MemoryHigh=600M`, `MemoryMax=750M` — để dù có
   livelock thì `sshd` và guard vẫn còn 15 % CPU để can thiệp.

**Sau khi sửa:**

| Chỉ số | Trước | Sau |
|---|---|---|
| CPU perpscan | 100 % (treo) | **39 %** |
| RSS | — | 40 MB (limit 750 MB) |
| Dashboard | timeout | **1,4–4,3 ms** |
| Feed | — | 444/444 coin |
| Attempts | 0 | **2 trong 10 phút đầu** (ở z = 2,0) |

**Sự cố 5 — refit 04:00 đánh nhau với guard.** `refit.sh` cũ gọi
`pkill -x perpscan` trong khi guard cũng đang giám sát và tự bật lại → hai
process giành nhau. Đã sửa: refit dừng guard → dừng runner → thay params →
bật guard; timer bật lại sau khi kiểm tra.

### 2026-11-29 04:15 — Nới gate: chỉ hạ z, giữ nguyên phần kinh tế

Chi phí một vòng (đo được, hai chân maker):

```
vào perp 2 bp + vào spot 0 bp + ra perp 2 bp + ra spot 0 bp = 4 bp
trượt giá / leg risk                                        ≈ 5 bp
thoát khi disloc còn 10 bp                                 = 10 bp
──────────────────────────────────────────────────────────────────
hoà vốn tính từ disloc lúc vào                              ≈ 19 bp
```

| Gate disloc | Net kỳ vọng | Kết luận |
|---:|---:|---|
| 30 bp | **+11 bp** | giữ |
| 25 bp | +6 bp | biên mỏng |
| 20 bp | +1 bp | **loại** — không đủ bù nhiễu |

Replay trên 720 mẫu 1m của cả 444 coin (12 giờ, **không** có spread/trades nên
là cận trên):

| Cấu hình | Coin có cơ hội | Phút-coin/ngày | Episode/ngày |
|---|---:|---:|---:|
| z 2,0 · d30 (cũ) | 325 | 25 | 11 |
| **z 1,5 · d30 (mới)** | 334 | **52** | **18** |
| z 1,5 · d25 | 357 | 59 | 21 |
| z 1,5 · d20 | 396 | 68 | 25 |
| z 1,0 · d20 | 399 | 127 | 33 |

**Quyết định:** hạ `min-z` 2,0 → **1,5** và `cooldown` 60 → **30 s** (gấp đôi số
lần đặt trong cùng một episode, kinh tế mỗi lệnh không đổi). **Giữ nguyên**
`min-disloc 30`, `max-spot-spread 40`, `min-disloc-to-spread 1,5` vì đó là sàn
lợi nhuận/rủi ro; hạ tiếp chỉ làm net về 0 mà không thêm mẫu đáng kể.

Cấu hình đang chạy: `444 coin · size $10 · 8 slot · z 1,5–6 · disloc ≥ 30 bp ·
spread spot ≤ 40 bp · SNR 1,5 · trades ≥ 60/phút · cooldown 30 s`.

### 2026-11-29 04:13–04:23 — Giám sát 10 phút sau khi sửa + nới

| Phút | CPU | RSS | Dashboard | coin ok | z trong zone | Attempts |
|---:|---:|---:|---:|---:|---:|---:|
| 04:13 | 31,9 % | 39,9 MB | 1,6 ms | 442/444 | 8 | 0 |
| 04:16 | 36,2 % | 40,1 MB | 1,6 ms | 444/444 | 8 | 0 |
| 04:18 | 37,3 % | 40,3 MB | 2,5 ms | 444/444 | 12 | 1 |
| 04:20 | 37,6 % | 42,0 MB | 2,3 ms | 444/444 | 16 | 3 |
| 04:23 | 37,5 % | 42,6 MB | 2,5 ms | 444/444 | 7 | **4** |

Đọc bảng:

- **Không còn treo**: độ trễ dashboard giữ 1,3–3,5 ms suốt 10 phút, CPU phẳng
  ~37 %, RAM 43 MB (limit 750 MB) — trước đây 6 phút là treo cả máy.
- **`z_in_zone` 6–16** thay vì 0–2: đúng như kỳ vọng khi hạ z xuống 1,5.
- **4 attempt trong 10 phút** (0,4/phút) — máy đã thật sự đặt lệnh maker.
- **0 fill**: bình thường với hai chân post-only, cả hai vế phải bị khớp. Chỉ số
  cần đọc sau 20–30 attempt là `spot_maker_share`, `taker_leg_share`,
  `leg_gap_ms`, `basis_capture` — guard đã có luật dừng nếu
  `taker_leg_share > 50 %`.

### 2026-11-29 04:45 — Sự cố 6: 11 attempt, 0 fill

**Dữ liệu từ bảng `attempts`:**

| Kết quả | Số lượng | Nghĩa |
|---|---:|---|
| `miss` | 9 | không chân nào khớp trong 5 s + 3 s re-quote |
| `unwind` | 2 | một chân khớp, chân kia không, disloc đã mất → đóng lại |
| `fill` | 0 | cả hai chân khớp |

Tín hiệu là thật (EVAA d58,6 · NIGHT d76,5 · GRAM d31,6 · PORTAL d69,1 ·
GUN d46,0 · FOLKS d39,8/55,2 · VTHO d60,6 · ROBO d44,1) nhưng lệnh không khớp.

**Nguyên nhân: đứng cuối hàng đợi tại mức giá tốt nhất.** Lệnh được đặt đúng
`ask` (bán perp) và `bid` (mua spot) — tại mức đó đã có $20–400 của người khác,
lệnh $10 nằm sau cùng. Muốn khớp phải có người quét **hết** mức giá đó, hiếm
trong 5 giây. Hai ca `unwind` xác nhận: chân chỉ khớp khi giá chạy xuyên qua
mức, tức khi thị trường quét sạch hàng đợi. Xác suất cả hai chân cùng khớp là
`p²` (mỗi chân 20 % ⇒ 4 %), nên 11 attempt ⇒ 0 fill là đương nhiên.

**Cách sửa:** `insideTick()` — đặt lệnh **1 tick vào trong spread**, vẫn
post-only:

```
bán perp : ask − 1 tick   (phải > bid)
mua spot : bid + 1 tick   (phải < ask)
```

Vì là mức tốt nhất mới, mọi lệnh khớp tại mức đó khớp với ta trước. Giá phải
trả ~1 tick/chân (0,5–1 bp) thay vì 5 bp taker. Nếu sàn từ chối mức giá đã cải
thiện (bước giá lệch), tự đặt lại ở mức gốc — không mất attempt. Tick của spot
suy ra từ số chữ số thập phân của quote MEXC (`quoteTick`).

Đồng thời ghi lý do vào `attempts.reason` cho cả ba nhánh (`miss` kèm thời gian
chờ, `unwind` kèm disloc lúc quyết định) để lần sau đọc được nguyên nhân thay vì
đoán.





