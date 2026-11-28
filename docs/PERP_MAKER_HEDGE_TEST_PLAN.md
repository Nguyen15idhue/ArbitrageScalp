# KẾ HOẠCH TEST — PERP MAKER + SPOT TAKER HEDGE

**Bản chốt** — cập nhật 2026-11-28.

Mục tiêu: kiểm chứng cấu hình **Binance perp GTX maker trước + MEXC spot taker hedge**, chỉ vào khi **z ≥ 3**. Giữ 100% entry perp là maker; spot taker là chi phí hedge chấp nhận.

---

## 0. Quyết định chốt

- **Đảo chân maker:** maker ở **Binance perp**, taker ở **MEXC spot**.
- **Không** tiếp tục maker spot MEXC + taker perp: backtest âm.
- Chỉ vào khi **z ≥ 3**; thoát khi **z ≤ 0** hoặc max hold.
- **Không test 1 coin.** Universe 15–40 coin đạt lọc; ENA chỉ là baseline.
- **Tối đa 2 vị thế đồng thời** giai đoạn micro; mỗi coin cooldown 30–60 phút.
- Signal live dùng **WebSocket**; REST chỉ dùng cho lịch sử, universe, depth và đặt lệnh.
- Funding 4h chỉ là lựa chọn cho test nhanh; live dùng 4h/8h tùy coin, luôn tránh ±3 phút quanh funding.
- Mọi kết luận phải gom theo **episode**, không đếm 40 coin là 40 mẫu độc lập.

---

## 1. Nguyên tắc khóa maker

### 1.1 Perp entry
- Chỉ `LIMIT` + `timeInForce=GTX` (post-only).
- Cấm `MARKET`/`LIMIT` thường cho entry perp.
- Giá đặt = best ask hiện tại; không đặt cao hơn ask.
- Nếu reject `-5022`: hủy, **không retry bằng taker**; chỉ requote tại ask mới, tối đa 3 lần.
- Sau khi đặt: yêu cầu `status=NEW`, `executedQty=0`.
- Sau khi khớp: `/fapi/v1/userTrades` phải trả `maker=true`, commission = 0,0002.
- Nếu `maker=false` hoặc commission 0,0005 → kill switch, đóng vị thế, dừng test.

### 1.2 Spot hedge
- Chỉ mua spot **sau khi perp maker khớp**.
- Dùng IOC limit tại ask + slippage cap 10 bp, hoặc market nếu depth đủ.
- Ghi riêng phí taker 0,05% và slippage.
- Spot hedge fail → retry 2 lần; vẫn fail → đóng perp market, dừng cặp.

### 1.3 Exit
- Perp exit: GTX maker trước.
- Không khớp sau 2s → hủy, requote tối đa 3 lần.
- Sau 3 lần → taker fallback, ghi `exit_perp_mode=taker_fallback`.
- Spot exit: taker trong giai đoạn test.
- Không bao giờ để perp **entry** thành taker; fallback chỉ ở exit.

---

## 2. Universe & bộ lọc

Nguồn: giao nhau MEXC spot ∩ Binance USDⓈ-M perp. Thiết kế ghi nhận 465 coin; dự kiến 15–40 coin đạt lọc.

| Tiêu chí | Ngưỡng |
|---|---|
| Status | trading cả 2 sàn |
| Volume Binance perp 24h | ≥ $3–5M |
| Volume MEXC spot 24h | ≥ $0.5–1M |
| Spot spread | ≤ 10 bp |
| Perp spread | ≤ 5 bp |
| Top-of-book | ≥ 10–20× size lệnh |
| Depth @0.2% MEXC | ≥ 20–50× size lệnh |
| σ basis 24h | ≥ 0.10% |
| Half-life | ≥ 1 phút |
| Lịch sử | ≥ 24h dữ liệu |
| Loại trừ | stablecoin, token đòn bẩy, coin mới < 7 ngày, funding cực đoan |

Với size test $5–10, có thể hạ depth xuống $2–5k; nếu depth < 10× size thì bỏ.

**Không chọn coin theo kết quả đẹp.** Chốt filter trước; backtest tất cả coin đạt filter.

---

## 3. Kiến trúc dữ liệu: REST vs WebSocket

| Việc | Công cụ | Tần suất |
|---|---|---|
| Bootstrap 1.440 nến 1m | REST `/klines` | 1 lần lúc khởi động |
| Refresh lịch sử/median/σ | REST + local | 15–30 phút |
| Giá spot/perp realtime | **WebSocket bookTicker** | 100 ms |
| Tính basis/z live | Local từ WS | mỗi 100–500 ms |
| Cập nhật cửa sổ 1.440 phút | Local khi nến 1m đóng | mỗi 1 phút |
| Universe/depth/spread | REST | 5–15 phút |
| Đặt/hủy lệnh | REST | khi có sự kiện |

**Không** gọi REST mỗi phút cho từng coin. “Mỗi phút” là nhịp cập nhật cửa sổ thống kê, không phải nhịp lấy giá.

Giới hạn kết nối:
- MEXC spot WS: tối đa 30 stream/connection → 15–40 coin cần 2 connection.
- Binance perp WS: 1 combined connection cho nhiều coin.
- Reconnect + resubscribe tự động; phát hiện stale > 2s.

---

## 4. Signal scanner

```
b_mid(t) = perp_mid(t) / spot_mid(t) − 1
z(t)     = (b_mid(t) − median_1440) / σ_1440
```

- `median_1440`, `σ_1440` tính từ 1.440 nến 1m gần nhất.
- `b_mid(t)` lấy từ WS cùng thời điểm hai sàn (VPS Tokyo).
- Cửa sổ cập nhật khi nến 1m đóng; có thể recompute mỗi 1–5 phút.
- Chỉ vào khi `z ≥ 3` **và** spread/depth tại thời điểm đó vẫn đạt.
- Nếu σ quá nhỏ hoặc dữ liệu stale → bỏ qua.

### Chống tương quan
- Gom các tín hiệu z≥3 trong cùng 15–30 phút thành **một episode**.
- Thống kê cluster theo episode/giờ/ngày; bootstrap block.
- Không đếm 10 coin cùng spike là 10 mẫu độc lập.

---

## 5. Vốn, size, số vị thế

| Mức | Spot dùng | Margin perp 2x | Tổng rủi ro |
|---|---:|---:|---:|
| 1 cặp $10 | $10 | $5 | $15 |
| 2 cặp $10 | $20 | $10 | $30 |
| 3 cặp $10 | $30 | $15 | $45 |

- Giai đoạn micro: **tối đa 2 cặp đồng thời**, size $5–10.
- Mỗi coin cooldown 30–60 phút sau khi đóng.
- Leverage perp **2x cross**; margin ratio < 20%.
- Không chạy 10 coin cùng lúc dù tín hiệu nhiều.

---

## 6. Phase 0 — Hạ tầng + lock test

### 6.1 Hạ tầng
- Binance futures: `canTrade=true`, USDT ≥ $20, leverage 2x.
- MEXC spot: USDT ≥ $20, không lệnh mở.
- Fee: perp maker 0,02%, taker 0,05%; spot taker 0,05%.
- Clock lệch < 50 ms cả hai sàn.
- Web monitor mở.

### 6.2 Lock test (không giữ vị thế)
1. Đặt 10 GTX SELL tại best ask, size $5; kiểm tra `NEW`, `executedQty=0`; hủy.
2. Đặt 1 GTX SELL giá thấp hơn best bid; kỳ vọng reject `-5022`, không fill.
3. Đặt 1 GTX SELL tại ask, chờ tối đa 2s:
   - Nếu khớp: kiểm tra `maker=true`, fee 0,02%; đóng vị thế.
   - Nếu không: hủy; không taker.
4. Kiểm tra không lệnh treo, không vị thế.

**Gate 0:** 100% entry maker hoặc reject; 0 taker; 0 lệnh treo.

### 6.3 Kết quả Phase 0 (2026-11-28, VPS Tokyo)

| Kiểm tra | Kết quả |
|---|---|
| Clock Binance | −3 ms |
| USDT futures | 99,345 |
| Leverage ENA | 2x |
| Fee | maker 0,02% / taker 0,05% |
| GTX tại ask | 10/10 `NEW`, `executedQty=0`, hủy sạch |
| GTX crossing | reject `-5022`, không fill |
| GTX fill test | 50 ENA, `maker=true`, fee 0,00100669 USDT (0,02%) |
| Vị thế sau test | 0 |
| Lệnh treo | 0 |

**Gate 0: ĐẠT.** Không có entry taker; GTX hoạt động đúng post-only.

---

## 7. Phase 1 — Backtest đa coin

- Universe: 15–40 coin đạt lọc.
- 30 ngày, nến 1m MEXC spot + Binance perp.
- Tính basis, median, σ, z.
- Vào khi z ≥ 3; perp GTX SELL tại ask; giả định khớp nếu high 1m kế tiếp ≥ ask (cận trên).
- Spot taker mua tại ask + slippage 5 bp.
- Exit khi z ≤ 0 hoặc max hold 10/60 phút.
- Phí: perp maker 2 bp; spot taker 5 bp entry; spot taker 5 bp exit; perp exit maker 2 bp hoặc taker 5 bp fallback.
- Funding thực tế.
- Xuất:
  - net theo coin và theo episode;
  - net theo z 3–4 / ≥4;
  - win rate, drawdown, fill rate;
  - bao nhiêu coin dương.

**Gate 1:** trung vị net > +2 bp/lệnh sau phí; ≥ 50% coin dương; CI cluster không cắt 0; drawdown < 5%. Nếu âm → dừng, không live.

---

## 8. Phase 2 — Micro live 3–5 coin

Chỉ chạy nếu Gate 1 đạt.

- Coin: ENA, HYPE, PUMP, ADA, SEI, ORDI — chọn 3–5 coin thanh khoản nhất, không chọn theo kết quả đẹp.
- Size $5–10/cặp; tối đa 2 vị thế đồng thời.
- Mục tiêu 20–30 cặp.
- Quy trình mỗi cặp:
  1. Chờ z ≥ 3.
  2. Đặt perp GTX SELL tại ask.
  3. Chờ 1–2s; không khớp → hủy, không hedge.
  4. Khớp → audit maker/fee.
  5. Mua spot taker ngay; ghi slippage.
  6. Giữ đến z ≤ 0 hoặc max hold.
  7. Exit perp GTX trước; fallback taker sau 3 lần.
  8. Bán spot taker.
  9. Ghi PnL cặp, phí, funding, leg status.

**Gate 2:** 100% entry maker; GTX fill ≥ 20%; leg risk < 5%; slippage spot < 10 bp; net > +2 bp/lệnh sau phí; không lỗi vận hành.

---

## 9. Phase 3 — Mở rộng (nếu Gate 2 đạt)

- Thêm coin từ universe đã lọc.
- Tăng size dần; vẫn tối đa 2–3 vị thế.
- Theo dõi:
  - net theo coin/giờ;
  - cross-venue blowout;
  - funding;
  - drawdown stress.
- Chỉ tăng size khi CI 95% vẫn dương.

---

## 10. Chỉ số web/log

- z, basis_entry, basis_exit
- perp_order_status, perp_maker, perp_entry_fee
- spot_hedge_price, spot_slippage_bp, spot_taker_fee
- leg_status: hedged/naked/timeout
- exit_perp_mode: maker/taker_fallback
- pair_gross_bp, pair_net_bp, funding_paid, cumulative_net
- Alert đỏ nếu `perp_maker=false`.

---

## 11. Tiêu chí dừng

- Perp entry bị taker.
- Phí perp entry > 0,02%.
- Leg risk > 5%.
- GTX fill < 10–20%.
- Net < 0 sau 20 cặp.
- Drawdown > 5% vốn test.
- Basis không hội tụ ở z≥3.
- Lỗi vận hành nghiêm trọng.

---

## 12. Chống overfit / multiple testing

- Chốt universe/filter trước khi xem kết quả.
- Backtest **tất cả** coin đạt filter, không chỉ coin đẹp.
- Báo cáo trung vị theo coin và % coin dương.
- Gom episode; cluster bootstrap.
- Nếu chỉ 1–2 coin dương nhờ may mắn → không phải edge.
- Walk-forward/out-of-sample nếu có thể.

---

## 13. Thứ tự thực hiện

1. Phase 0 lock test.
2. Phase 1 backtest đa coin (15–40 coin).
3. Phase 2 micro live 3–5 coin, tối đa 2 vị thế.
4. Phase 3 mở rộng nếu pass.
5. GO/NO-GO.

---

## 14. Trạng thái hiện tại

- Phase 0: **chưa hoàn tất** (Binance signed client đang dựng; chưa đặt lệnh perp).
- Phase 1/2/3: chưa chạy.
- Chưa có vị thế perp; không có lệnh treo.
- Kết quả trước đó: spot maker MEXC âm; basis z≥3 hội tụ mạnh; GTX hedge 36% upper bound, leg risk 64% ở random z.
