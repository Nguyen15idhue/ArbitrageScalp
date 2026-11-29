#!/usr/bin/env bash
# Refit params hằng ngày trên VPS.
#
# Nguyên tắc:
#   - 1 request kiểm tra MEXC trước khi fit; bị chặn thì hoãn, không fit.
#   - Fit ở 2,5 req/s (sleep 800ms -> RequestPause 400ms giữa các request).
#   - File mới chỉ được thay thế khi validate_params.py chấp nhận.
#   - Không đụng tới vị thế đang mở: chỉ restart perpscan khi active = 0.
set -uo pipefail

cd /root/arbitragescale || exit 1
LOG=logs/refit.log
PARAMS=data/signal_params.json
NEXT=data/signal_params.next.json

log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*" >>"$LOG"; }

# 1) Kiểm tra MEXC bằng đúng 1 request. Bị 403 thì hoãn cả ngày.
code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 \
  -A 'ArbitrageScalp/0.1' https://api.mexc.com/api/v3/time || echo 000)
if [ "$code" != "200" ]; then
  log "mexc http=$code -> hoãn refit"
  exit 0
fi

# 2) Fit vào file tạm.
log "bắt đầu fit"
if ! ./fitparams \
    -symbols-file data/universe.json \
    -minutes 2880 -eval-minutes 1440 \
    -min-opps-per-day 0 -min-sigma-bp 0 -limit 0 \
    -seed-minutes 720 -min-disloc-bp 30 -min-z 1.5 -max-z 6 \
    -sleep 800ms -out "$NEXT" >>"$LOG" 2>&1; then
  log "fit lỗi -> giữ params cũ"
  rm -f "$NEXT"
  exit 1
fi

# 3) Validate. Sai thì giữ file cũ.
if ! python3 scripts/validate_params.py "$NEXT" >>"$LOG" 2>&1; then
  log "params mới không hợp lệ -> giữ params cũ"
  rm -f "$NEXT"
  exit 1
fi

# 4) Lưu bản cũ để đối chiếu, rồi thay.
mkdir -p data/params
cp "$PARAMS" "data/params/$(date -u +%Y%m%d-%H%M).json" 2>/dev/null || true
mv "$NEXT" "$PARAMS"
log "đã thay params ($(python3 -c 'import json;print(len(json.load(open("data/signal_params.json"))["symbols"]))') coin)"

# 5) Restart runner chỉ khi không có vị thế mở.
active=$(curl -s --max-time 5 http://127.0.0.1:8080/api/summary \
  | python3 -c 'import json,sys;print(json.load(sys.stdin)["overview"]["active"])' 2>/dev/null || echo 1)
if [ "$active" = "0" ]; then
  # Dừng guard trước rồi mới dừng runner, nếu không guard sẽ tự bật lại runner
  # trong lúc file params đang được thay.
  systemctl stop phase05-guard
  pkill -INT -x perpscan
  sleep 2
  systemctl start phase05-guard
  log "restart perpscan qua guard để dùng params mới"
else
  log "đang có $active vị thế -> không restart, guard sẽ dùng params mới ở lần restart sau"
fi
