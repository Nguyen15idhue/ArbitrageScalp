#!/usr/bin/env bash
set -u
cd /root/arbitragescale
mkdir -p logs

pause_funding() {
  now=$(date -u +%s)
  rem=$(( now % 14400 ))
  if [ "$rem" -lt 180 ] || [ "$rem" -gt 14220 ]; then
    echo "near funding, sleep 360s $(date -u +%FT%TZ)"
    sleep 360
  fi
}

for f in 0.00 0.25 0.50 0.75 0.95; do
  pause_funding
  echo "START fraction=$f $(date -u +%FT%TZ)"
  ./probe --config .env --symbol ENAUSDT --count 100 --size 40 --side buy \
    --timeout 2000 --interval 2500 --fraction "$f" --dry-run=false --web :8080 \
    > "logs/ladder-$f.out" 2>&1
  rc=$?
  echo "END fraction=$f rc=$rc $(date -u +%FT%TZ)"
  tail -3 "logs/ladder-$f.out"
  sleep 5
done

echo "LADDER_DONE $(date -u +%FT%TZ)"
