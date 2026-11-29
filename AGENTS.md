# AGENTS.md — Nguyên tắc làm việc & coding

> File này là **luật làm việc** cho mọi người/agent đóng góp vào repo này.
> Đọc file này trước khi viết code, chạy lệnh thật, hoặc sửa tài liệu.
> Khi có xung đột: **sự thật đã kiểm chứng (mục 2)** > tài liệu thiết kế > kế hoạch Pha B > file này > code hiện có.
> Nếu phát hiện sự thật mới trái với tài liệu, **cập nhật tài liệu kèm bằng chứng**, không âm thầm làm khác.

---

## 1. Bối cảnh dự án

- Chiến lược: **basis mean-reversion**, không phải arbitrage phi rủi ro.
- Cặp chân: **MEXC spot** (long) ↔ **Binance USDⓈ-M perpetual** (short), hedge 1:1 theo số token.
- Ngôn ngữ triển khai: **Go** (Go 1.24+).
- Giai đoạn hiện tại: **Pha B — probe maker $100** trên MEXC spot.
- Mục tiêu Pha B: đo `fill rate` và `markout` của lệnh maker, không phải kiếm lời.
- Kết quả Pha B quyết định có xây hệ thống live hay dừng.

Tài liệu:

| File | Vai trò |
|---|---|
| `docs/BASIS_ARBITRAGE_DESIGN_v1.md` | Thiết kế, tham số chiến lược, công thức, ngưỡng |
| `docs/PROBE_PHASE_B_100USD.md` | Kế hoạch thực thi Pha B, checklist, gate |
| `AGENTS.md` | Quy tắc coding, an toàn, quy trình |

---

## 2. Sự thật đã kiểm chứng (cập nhật 2026-11-28)

Chỉ tin các kết quả có bằng chứng. Các số dưới đây đã kiểm tra bằng key thật:

| Hạng mục | Kết quả | Nguồn |
|---|---|---|
| Phí maker MEXC spot | **0%** | `exchangeInfo.symbols[].makerCommission` + `/api/v3/tradeFee` |
| Phí taker MEXC spot | **0,05% hoặc 0,08% tuỳ symbol** (BTC/INJ/PORTAL 5 bp; AKE/BULLA/MANTRA/FOLKS/THE 8 bp) | `/api/v3/tradeFee` từng symbol, 2026-11-29 |
| Thông báo 0,06% / 0,08% | **Có áp**: 0,08% là mức taker của một nhóm symbol (AKE, BULLA, MANTRA, FOLKS, THE); 0,05% cho nhóm còn lại | đối chiếu `exchangeInfo` + `/api/v3/tradeFee`, 2026-11-29 |
| Quyền API key | `SPOT_ACCOUNT_READ`, `SPOT_DEAL_READ`, `SPOT_DEAL_WRITE`, `SPOT_TRANSFER_READ` — **không có `SPOT_WITHDRAW_*`** | `/api/v3/apiKeyInfo` |
| `canWithdraw` trong `/account` | Cờ **tài khoản**, **không phải** quyền key | `/api/v3/account` |
| IP whitelist | Đang trống → key hết hạn sau 90 ngày | `/api/v3/apiKeyInfo` |
| Số dư | 92,12 USDT (chấp nhận giữ nguyên) | `/api/v3/account` |
| Đặt/hủy lệnh thật | OK, `CANCELED`, số dư không đổi | test $5 ngày 2026-11-28 |
| WS bookTicker pb | ~10 msg/s, ack `code:0` | `wss://wbs-api.mexc.com/ws` |
| **Binance futures `@aggTrade`** | **Không gửi dữ liệu** — connection im lặng; `@trade` thì có | đo 2026-11-29, 5 s/stream |
| **Top-of-book L1 không phải thanh khoản** | BULLA: L1 $14/$25 nhưng $200 chỉ trượt 0,2 bp, $500 trượt 9–15 bp | depth 10 mức, 2026-11-29 |
| Binance perp bookTicker gap | median 1–13 ms, p95 0,1–1,4 s, max 4,1 s (10 coin, 60 s) | đo 2026-11-28 — feed chỉ gửi khi giá đổi |
| Basis 1m sigma (24h, 39 coin) | 0,8–31,4 bp; chỉ 9 coin từng chạm disloc 30 bp | replay gate 2 ngày, 2026-11-28 |
| PnL perp-only vs hedged | DYM: perp −16,6 bp nhưng basis hội tụ +68 bp | 2026-11-28 — không được dùng net_bp của probe làm PnL chiến lược |
| Lệch đồng hồ | +3…+13 ms | `/api/v3/time` |
| REST latency từ VN | ~120–150 ms | đo thực tế |
| MEXC REST từ IP VPS Tokyo | **403 toàn bộ endpoint** (Akamai) sau ~1h poll `bookTicker` 5 req/s | `curl /ping /time /klines /bookTicker` đều 403; máy local 200 |
| MEXC WS từ IP VPS | OK, 1 connection 10 stream pb, ~100 msg/s | `scripts/` probe 2026-11-28 |
| MEXC spot order WS | **Không có**, bắt buộc REST | tài liệu thiết kế |

**Quy tắc kiểm tra phí:** luôn đọc `exchangeInfo` cấp symbol và `/api/v3/tradeFee`; **không** suy ra quyền key từ `canWithdraw`; **không** dùng phí web/App.

**Quy tắc kiểm tra lỗi API:** MEXC có thể trả **HTTP 200** kèm `code != 0`. Luôn kiểm tra cả `status`, `code`, `msg`, không chỉ HTTP status.

---

## 3. Bất biến chiến lược — KHÔNG được vi phạm

1. **Chỉ hai sàn:** MEXC spot + Binance USDⓈ-M perp.
2. **Cấm MEXC futures API** (phí 0,06/0,08%) — không dùng làm chân perp.
3. **Spot leg:** `LIMIT_MAKER` (post-only). **Perp leg:** `LIMIT` + `timeInForce=GTX` (post-only).
4. **Không vào bằng taker.** Taker chỉ dùng để **đóng** vị thế hoặc xử lý sự cố.
5. **Không giữ tồn kho:** probe khớp → đóng market ngay; live chỉ giữ đúng cặp hedge.
6. **Không self-trade:** tối đa **1 lệnh mở / symbol**, không đặt buy và sell cùng lúc trên cùng coin.
7. **Không WARP/VPN** khi chạy thật.
8. **Không chạy Phase C/live** trước khi Pha B kết luận **GO**.
9. **Không đổi tham số giữa một mẻ đo.** Mọi thay đổi → run mới, `run_id` mới.
10. **Không tối ưu PnL trong Pha B.** Pha B là thí nghiệm đo, không phải giao dịch.

---

## 4. Bất biến an toàn vận hành

### 4.1 Mặc định phải an toàn

- `SAFETY_DRY_RUN=true` là mặc định. Chỉ đổi sau khi log dry-run khớp schema.
- `SAFETY_MAX_NOTIONAL_USDT=100`, `SAFETY_MAX_OPEN_ORDERS=1`.
- Kiểm tra file `SAFETY_KILL_FILE` (mặc định `./STOP`) **trước mỗi lệnh**. File tồn tại → dừng ngay.
- Không có flag/tùy chọn nào được phép bỏ qua các kiểm tra trên trong code production.

### 4.2 Trước khi gửi lệnh thật

Phải kiểm tra và log lại:

1. `apiKeyInfo` không có `SPOT_WITHDRAW_*`.
2. Số dư đủ cho notional + đệm.
3. `tickSize`, `stepSize`, `minNotional`, `maxQuoteAmount` của symbol.
4. Lệch đồng hồ < 50 ms (tối đa không quá `recvWindow`).
5. WS bookTicker còn sống, mid không stale > 2 s.
6. Không có lệnh mở khác trên cùng symbol.
7. `run_id` và file log đã mở được.

### 4.3 Dừng khẩn cấp

Dừng và **không mở probe mới** khi:

- Fill maker đầu tiên có `fee_paid > 0` → dừng, tính lại ngân sách.
- WS stale > 2 s hoặc mất kết nối không tự phục hồi.
- Lệch đồng hồ > 500 ms.
- HTTP 429 hoặc bị cảnh báo rate limit.
- Đóng vị thế thất bại sau 3 lần thử.
- Số dư/biến động vượt ngưỡng an toàn.
- File `STOP` xuất hiện.

Khi dừng: hủy mọi lệnh mở, đóng mọi vị thế còn lại bằng market, flush log, ghi lý do dừng.

### 4.4 Xử lý lỗi đặt/hủy lệnh

- **Không retry mù** `POST /api/v3/order`. Dùng `newClientOrderId` để idempotent; khi timeout phải **query order trước** rồi mới quyết định.
- Retry chỉ với lỗi mạng/idempotent (GET, query trạng thái).
- Hủy lệnh: nếu hủy thất bại, query trạng thái; nếu đã khớp → đóng market ngay.
- Mọi nhánh lỗi phải được log kèm `orderId`, `clientOrderId`, `code`, `msg`.

---

## 5. Nguyên tắc coding Go

### 5.1 Chung

- Go **1.24+**, ưu tiên **stdlib**; thêm dependency phải có lý do và được ghi lại.
- `gofmt` bắt buộc. `go vet` và `go test -race ./...` phải sạch trước khi merge.
- Không dùng `panic` trong thư viện. `main` được phép `log.Fatal` sau khi đã cleanup.
- Hàm nhận `context.Context` là tham số đầu tiên; không dùng `context.Background()` trong code thư viện.
- Lỗi phải được wrap bằng `%w`; lỗi expected của sàn map sang sentinel error để xử lý riêng.
- Không log secret, signature, hay toàn bộ API key. Key chỉ in 4 ký tự đầu khi cần debug.
- Code, tên biến, comment kỹ thuật: **tiếng Anh**. Tài liệu vận hành: **tiếng Việt**.

### 5.2 Số học tài chính

- **Tuyệt đối không dùng `float64` cho giá, khối lượng, notional, fee.**
- Dùng `decimal` (ví dụ `shopspring/decimal`) hoặc **int64 theo tick/step**; quy đổi ở biên.
- Mọi phép làm tròn phải chỉ rõ chế độ: giá mua làm tròn xuống, khối lượng làm tròn lên theo step.
- So sánh số thực: dùng tolerance tuyệt đối theo tick, không `==`.

### 5.3 Thời gian

- Nội bộ dùng **UTC**, đơn vị **millisecond**.
- Latency dùng clock monotonic; timestamp log dùng wall-clock UTC kèm epoch ms.
- Mỗi event chỉ lấy `time.Now()` **một lần**, tránh lệch giữa các trường.
- Đồng bộ NTP/chrony; kiểm tra offset trước khi chạy.

### 5.4 HTTP client

- Dùng chung `http.Client` với `Transport` keep-alive.
- `MaxIdleConnsPerHost >= 20`; đặt `Timeout` và `ResponseHeaderTimeout` rõ ràng.
- Warm-up ping trước khi chạy.
- Rate limit theo tài liệu: order + cancel chung **12 req/s**; mặc định ≤ 2 req/s cho probe.
- Không theo redirect cho endpoint API.

### 5.5 WebSocket

- MEXC spot chỉ dùng **protobuf**, channel `spot@public.aggre.bookTicker.v3.api.pb@100ms@SYMBOL`.
- Phải decode `PushDataV3ApiWrapper`; không parse JSON cho channel pb.
- Ack có thể trả `code:0` dù lỗi → **đọc cả `msg`**.
- Reconnect có backoff; resubscribe sau reconnect; phát hiện stale > 2 s.
- Mỗi connection ≤ 30 stream; ping theo yêu cầu sàn.
- Mid luôn lấy từ **bookTicker cùng venue**, không lấy giá sàn kia.
- **Không poll REST `bookTicker` theo từng coin.** Giá trong hot path phải đến từ WS (MEXC pb + Binance combined stream) và có kiểm tra stale ≤ 2 s. REST chỉ dùng cho klines, order và account. Poll REST 5 req/s đã làm MEXC chặn 403 toàn bộ endpoint của IP VPS.

### 5.6 Concurrency

- Một goroutine sở hữu một state (single-writer); chia sẻ qua channel, tránh mutex rộng.
- Không tạo goroutine vô hạn; mọi vòng lặp có `context` để dừng.
- Ring buffer cho mid phải thread-safe hoặc chỉ một writer.
- Chạy `-race` là điều kiện bắt buộc.

### 5.7 Logging

- Dùng `log/slog` (JSON) hoặc JSONL tự định nghĩa; key cố định, không đổi tên tùy tiện.
- Mọi dòng log có `run_id`, `probe_id` (nếu có), `ts_ms`, `level`, `event`.
- Không log secret; không log payload có signature.
- Log lỗi phải kèm context: symbol, side, orderId, HTTP status, code, msg.

### 5.8 Testing

- Unit test dạng table-driven; test tối thiểu:
  - quy đổi tick/step và làm tròn;
  - dấu `side` (+1 buy, −1 sell);
  - công thức markout/fill edge/adverse;
  - loại mẫu stale và funding;
  - guard `fee_paid > 0`;
  - parse lỗi MEXC `code != 0` khi HTTP 200.
- Unit test **không** gọi mạng, không đặt lệnh.
- Integration test đặt sau build tag `//go:build integration`, bắt buộc `--confirm` và giới hạn $5.
- Không dùng tiền thật trong CI.

---

## 6. Cấu trúc repo & đặt tên

Đề xuất (giữ đến khi có lý do đổi):

```text
cmd/probe/            # entrypoint chạy probe
internal/config/      # đọc & validate env
internal/mexc/        # REST + WS MEXC spot
internal/binance/     # REST + WS Binance perp (Phase C)
internal/marketdata/  # book, ring buffer, mid
internal/probe/       # state machine đặt → chờ → hủy/đóng
internal/analysis/    # markout, CI, báo cáo
internal/journal/     # ghi log JSONL, run metadata
scripts/              # công cụ kiểm tra thủ công (Python)
docs/                 # tài liệu thiết kế & kế hoạch
data/                 # log/dữ liệu chạy (không commit)
```

- Package: chữ thường, ngắn, không underscore.
- File: `snake_case.go`; test: `*_test.go`.
- Interface khai báo ở **nơi dùng**, không ở nơi implement.
- Không import vòng.
- `internal/` cho mọi thứ không public.
- Script Python trong `scripts/` chỉ là **công cụ chẩn đoán**, không phải production. Không dùng để giao dịch ngoài `order_roundtrip_test.py --confirm`.

---

## 7. Dữ liệu & log

### 7.1 Thư mục run

```text
data/<run_id>/
  meta.json        # config đã redact, symbol, mode, thời gian, git commit
  probes.jsonl     # 1 dòng / probe
  events.jsonl     # lỗi, reconnect, cancel fail, cảnh báo
  summary.json     # kết quả phân tích (do analysis sinh ra)
```

`run_id = YYYYMMDD-HHMMSS-<mode>-<symbol>-<n>`.

### 7.2 Nguyên tắc dữ liệu

- Log thô là **append-only**, không sửa tay.
- Không ghi đè run cũ; muốn chạy lại → run mới.
- Phân tích chỉ đọc log thô, ghi kết quả ra file riêng.
- `data/`, `logs/`, `.env` không commit.

### 7.3 Log schema probe (bắt buộc)

```text
run_id
probe_id
coin, venue, side          # side: BUY/SELL, kèm sign +1/−1 khi tính
mode                       # random | signal | size-ladder
t_signal, z                # nếu mode=signal
t_place, p_limit, size
book_at_place: bid, ask, mid, spread_bp, depth_top
t_cancel
t_fill, p_fill, qty_fill, is_partial
mid_t0, mid_200ms, mid_1s, mid_2s, mid_5s, mid_10s, mid_30s, mid_60s
t_close, p_close, close_cost_bp
fee_paid
```

- Trường bắt buộc cho **mọi** probe: `mid_t0`, `mid_t10s`, `size`, `side`.
- Trường bắt buộc khi **khớp**: `t_fill`, `p_fill`, `qty_fill`.
- `close_cost_bp` ghi riêng, **không** trộn vào markout.
- `fee_paid` là phí thực tế, không phải phí lý thuyết.

### 7.4 Công thức (bp, `s = +1` buy, `−1` sell)

```text
fill_edge_bp = s * (mid_t0 - p_fill) / mid_t0 * 10000
adverse_bp   = s * (mid_t10s - mid_t0) / mid_t0 * 10000
markout_bp   = s * (mid_t10s - p_fill) / p_fill * 10000

markout_avg  = Σ(markout_i * qty_i) / Σ(qty_i)
ci95         = 1.96 * stdev(markout) / sqrt(n)
toxicity     = mean(markout_filled) - mean(markout_unfilled)
```

- Trung bình **có trọng số size**, không trung bình cộng.
- Loại probe có mid stale > 2 s.
- Loại probe trong ±3 phút quanh funding.
- Không trộn dữ liệu giữa các run/tham số khác nhau.

---

## 8. Quy trình Pha B — gate bắt buộc

Không bỏ qua gate. Không chạy tiếp khi gate trước chưa đạt.

| Bước | Điều kiện đạt | Dừng sớm |
|---|---|---|
| B1 Chuẩn bị | key không rút tiền, phí maker 0%, coin đạt lọc, clock < 50 ms | — |
| B2 Probe core | 20 probe không lỗi; log đủ trường; đóng đúng qty | — |
| B3 Pilot 200 | ≥ 15 fills, log hợp lệ ≥ 95% | markout < −10 bp |
| B4 600 | ≥ 50 fills, CI ±5,5 bp, ≥ 2 khung giờ, ≥ 10 probe signal | markout < −3 bp |
| B5 Full 2.000 | ≥ 200 fills, CI ±2,8 bp, ≥ 3 khung giờ/2 ngày, đủ mode A/B/C | — |
| B6 Phân tích | đủ 8 mốc, filled vs unfilled, theo phía/size, CI, A vs B | — |
| B7 Quyết định | GO / NO-GO kèm số liệu | — |

### 8.1 Bảng quyết định

| Kết quả | Kết luận |
|---|---|
| `markout@10s ≥ +5 bp`, chênh filled−unfilled ≥ 0 | GO mạnh |
| `markout@10s` 0 → +5 bp | GO |
| `markout@10s` −3 → 0 bp | GO có điều kiện: giãn 1 tick, probe lại 500 |
| `markout@10s < −3 bp` | NO-GO |
| Chênh filled/unfilled < −5 bp | NO-GO |
| Fill rate > 40% + markout âm | NO-GO |

### 8.2 Trạng thái Pha B hiện tại

- B1: xong. Coin Phase B: **ENAUSDT** (funding 4h chỉ để chạy nhanh 3 chu kỳ/ngày; live không ràng buộc 4h).
- Phase B chạy **BUY-only** vì MEXC spot không cho SELL nếu không có tồn kho base (`30005 Oversold`). SELL-side để Phase C khi có inventory.
- B2: xong. Probe core Go + web monitor + cost tracking; đã test 50 probe trên VPS.
- B3: xong. 201 probe, 16 fills (7,96%), **markout@10s −5,12 bp** (CI ±3,00), toxicity −4,97 bp.
- B4: đang chạy 400 probe bổ sung (tổng 600) trên VPS Tokyo; dừng nếu markout < −3 bp.
- VPS test: `207.148.103.189`, web `:8080`, Debian 12/1GB, MEXC keep-alive ~21 ms, Binance ~4,6 ms.
- Số dư $92,12 ban đầu; chi phí B3 ~$0,21. IP whitelist: chưa đặt (không bắt buộc; key hết hạn sau 90 ngày).

---

## 9. Quy trình làm việc

1. Đọc `docs/` liên quan trước khi code.
2. Viết test cho logic mới trước hoặc song song.
3. Chạy `gofmt`, `go vet`, `go test -race ./...`.
4. Chạy dry-run; kiểm tra log khớp schema.
5. Chỉ sau đó mới chạy lệnh thật với giới hạn $5.
6. Ghi bằng chứng vào tài liệu nếu phát hiện sự thật mới.
7. Cập nhật `AGENTS.md` nếu có bất biến/quy tắc mới.

### Definition of Done cho một thay đổi code

- [ ] Biên dịch được, `gofmt` sạch, `go vet` sạch.
- [ ] Unit test liên quan pass; `go test -race ./...` pass.
- [ ] Không có secret trong code/log/test.
- [ ] Có dry-run hoặc test chứng minh hành vi.
- [ ] Log đúng schema, có `run_id`.
- [ ] Tài liệu/checklist được cập nhật nếu thay đổi hành vi.
- [ ] Không thay đổi tham số chiến lược ngoài phạm vi được yêu cầu.

---

## 10. Bảo mật

- `.env` không commit; chỉ commit `.env.example` với key rỗng.
- Không in secret/signature ra console, log, issue, chat.
- API key **không** được có quyền rút tiền; kiểm tra bằng `/api/v3/apiKeyInfo`.
- Nên đặt IP whitelist; nếu không, key chỉ sống 90 ngày.
- Key bị lộ: xóa ngay trên MEXC, tạo key mới, cập nhật `.env`, kiểm tra lệnh/chuyển tiền bất thường.
- Không dùng key của tài khoản chính cho thử nghiệm; ưu tiên sub-account hoặc key giới hạn.

---

## 11. Lệnh thường dùng

```powershell
# Kiểm tra kết nối, phí, quyền key
python scripts/check_mexc.py

# Kiểm tra WS bookTicker pb
python scripts/check_mexc_ws.py SEIUSDT 12

# Đặt/hủy thử $5 (mặc định dry-run, thêm --confirm mới đặt thật)
python scripts/order_roundtrip_test.py --confirm --symbol BTCUSDT --notional 5

# Go (khi đã có module)
gofmt -l .
go vet ./...
go test -race ./...
go build ./...
go run ./cmd/probe --dry-run
```

---

## 12. Những điều bị cấm

- Commit `.env`, API key, secret, file log chứa dữ liệu tài khoản.
- Dùng MEXC futures API làm chân hedge.
- Bỏ qua `SAFETY_DRY_RUN` hoặc các giới hạn notional/open orders.
- Retry `POST /order` mù khi timeout.
- Đặt buy và sell cùng lúc trên cùng symbol.
- Dùng `float64` cho giá/khối lượng/fee.
- Sửa log thô hoặc trộn dữ liệu giữa các run.
- Chạy Phase C/live trước khi có kết luận GO của Pha B.
- Tự ý đổi tham số chiến lược (z, size, filter, stop) khi chưa được yêu cầu.
- Đưa ra kết luận khi chưa đủ mẫu/CI theo gate.
