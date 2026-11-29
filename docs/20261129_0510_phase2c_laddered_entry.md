# PHASE 2C — THANG LEO MAKER→TAKER VÀ GATE THEO NET

> Ngày lập: 2026-11-29 05:10 UTC
> Trạng thái: **kế hoạch đã chốt, thực hiện tuần tự từng bước**
> Tiền đề: Phase 2B (444 coin, dual maker) chạy ổn định nhưng **11 attempt → 0 fill**.
> Quy tắc: mỗi bước có **điều kiện test**; không đạt thì **dừng và báo cáo**, không đi tiếp.

---

## 1. Số liệu xuất phát

| Hạng mục | Kết quả |
|---|---|
| 11 attempt (z 1,5–6 · disloc ≥ 30) | 9 `miss`, 2 `unwind`, **0 `fill`** |
| Tín hiệu quan sát | EVAA d58,6 · NIGHT d76,5 · GRAM d31,6 · PORTAL d69,1 · GUN d46,0 · FOLKS d39,8/55,2 · VTHO d60,6 · ROBO d44,1 |
| Ý nghĩa `miss` | không chân nào khớp trong 5 s + 3 s re-quote |
| Ý nghĩa `unwind` | một chân khớp, chân kia không, disloc đã mất |

Nguyên nhân đã xác định: lệnh maker đứng **cuối hàng đợi** tại mức giá tốt nhất, và
một cặp cần **cả hai** chân khớp (`p²`). Sửa `insideTick` (1 tick vào trong spread)
đã deploy nhưng chưa đủ mẫu để kết luận.

## 2. Thiết kế đích

**Nguyên tắc:** thử rẻ trước, leo thang khi hết thời gian; taker chỉ dùng khi
net sau chi phí còn đủ lớn.

```
Chân perp (chân tín hiệu, đặt trước):
  A 0–2 s    maker tại ask                 post-only
  B 2–4 s    huỷ, đặt lại ask − 1 tick      post-only
  C 4–6 s    huỷ, đặt lại ask − 0,4×spread  post-only
  D 6 s      nếu net_taker ≥ 12 bp → MARKET, ngược lại BỎ (không mất gì)

Chân spot (chỉ đặt sau khi perp khớp):
  E 0–1,5 s  LIMIT_MAKER tại bid + 1 tick   (0 bp)
  F 1,5 s    MARKET                         (5 bp + S/2)

Ngoại lệ: nếu ngay từ đầu D ≥ 45 bp và net_M3 ≥ 15 bp → vào M3 luôn (taker·taker),
bỏ thang leo, vì chờ 6 s là mất edge.
```

Chi phí kỳ vọng (spread spot 20 bp, perp 2 bp):

| | Hoà vốn | p(thành cặp) | EV tại D=45 |
|---|---:|---:|---:|
| M1 cố định (hiện tại) | 17 bp | 0,03 | ~0,8 bp |
| M2 cố định | 29 bp | 0,30 | ~4,8 bp |
| **Thang leo** | **~20 bp** | **~0,85** | **~21 bp** |
| M3 cố định | 33 bp | 0,98 | ~11,8 bp |

`p` là giả định — bước 1 và 3 tồn tại để **đo** chúng.

## 3. Các bước và điều kiện test

Mỗi bước: code → `gofmt`/`go vet`/`go test` → deploy → đo → cập nhật tài liệu →
commit/push → bước sau. **Không đạt điều kiện = dừng, báo cáo.**

### Bước 1 — Log chẩn đoán (không đổi hành vi)

Thêm vào `attempts`: `mode`, `px_touch`, `px_used`, `spot_px_touch`,
`spot_px_used`, `improved`, `fallback`, `leg_first`, `leg_gap_ms`, `taker_legs`,
và lý do cho mọi nhánh.

**Điều kiện đạt:** ≥ 12 attempt mới (hoặc 90 phút) và **100 %** dòng attempt có:
- `px_touch` và `px_used` khác rỗng cho cả hai chân
- `reason` khác rỗng với mọi `miss`/`unwind`
- phân loại được tỷ lệ: reject khi đặt giá, fallback về giá gốc, không khớp

**Nếu không phân loại được → dừng.**

### Bước 2 — Sửa bước giá (chỉ khi bước 1 cho thấy reject/fallback)

Nếu tỷ lệ `fallback` hoặc reject của chân spot > 10 %: suy tick MEXC từ **khoảng
cách hai mức sổ liền nhau** thay vì số chữ số thập phân.

**Điều kiện đạt:** tỷ lệ reject/fallback của chân spot < 10 % trên ≥ 12 attempt.

### Bước 3 — Thang leo chân perp

A→B→C→D như §2, có kiểm tra lại `disloc` ở mỗi bước; dừng ngay nếu disloc rơi
dưới ngưỡng. Spot: maker 1,5 s → taker.

**Điều kiện đạt:** trên ≥ 20 attempt
- tỷ lệ thành cặp **≥ 30 %**
- thời gian một chân (từ lúc chân đầu khớp đến lúc chân hai khớp) **trung vị ≤ 2 s**
- **0** vị thế mồ côi, **0** lần phải đóng khẩn cấp

**Nếu < 30 % → dừng, không bật bước 4.**

### Bước 4 — Gate theo net + chọn mode

`netEstimate(mode, D, S_spot, S_perp)` là hàm thuần, có unit test. Gate cũ
`disloc ≥ 30` thay bằng: chọn mode đầu tiên (3 → 2 → 1) có `net ≥ min_net[mode]`
(12 / 8 / 5 bp).

**Điều kiện đạt:** unit test pass; trên 20 attempt, mode được chọn khớp với net
tính lại từ log; **0** attempt có net < ngưỡng của mode đó.

### Bước 5 — Phân bổ lợi nhuận theo mode + guard

Lưu `mode` vào `positions`/`legs`, tính `basis_entry_realized` từ giá khớp thật;
waterfall tách theo mode; guard thêm `fee_bp > 15` và `net_bp < −5 sau 30 cặp`.

**Điều kiện đạt:** dashboard hiện waterfall theo mode; guard chạy khô không lỗi.

### Bước 6 — Đo 30 cặp và quyết định

**Điều kiện đạt:** ≥ 30 cặp đóng, đủ 4 cột `basis_capture`, `fee`, `spot_slip`,
`leg_risk`; sau đó áp bảng quyết định AGENTS §8.1.

## 4. Rủi ro

| Rủi ro | Chặn |
|---|---|
| Markout vẫn âm khi khớp nhiều hơn | bước 6 dừng nếu `markout@10s < −3 bp` |
| Bước C (ask − 0,4×spread) tự lấy mất 40 % edge | chỉ bật nếu bước 3 đo được p tăng rõ |
| Cửa sổ một chân 1,5 s quá ngắn | chấp nhận taker spot 5 bp; đo `spot_maker_share` |
| REST call tăng (4–6 lệnh/attempt) | giới hạn 2 attempt/phút toàn hệ |
| 8 slot × $10 = $80/sàn | giữ nguyên, không tăng size |

## 5. Việc không làm

- Không tăng size, không tăng slot, không thêm sàn.
- Không hạ `min_disloc` xuống dưới 30 bp khi chưa có số của bước 3.
- Không bật M3 cho mọi tín hiệu.
