#!/bin/sh
# Kill the event consumer mid-flow, keep selling, restart it, and check the read model catches up.
set -e
cd "$(dirname "$0")/.."
BASE=${BASE:-http://localhost}
field() { python3 -I -c "import sys,json;print(json.load(sys.stdin)$1)"; }
TOKEN=$(curl -sf "$BASE/api/eval/setup" -d '{"store_id":"chaos","product_id":"p1","stock":50,"users":1}' | field "['users'][0]['token']")
sleep 3
echo "killing worker"; docker compose kill worker
for i in $(seq 1 10); do
  curl -sf "$BASE/api/cart/reserve" -H "Authorization: Bearer $TOKEN" -d '{"store_id":"chaos","product_id":"p1","qty":1}' >/dev/null
done
echo "catalog while worker is down (stale):"; curl -s "$BASE/api/stores/chaos/products"
echo "restarting worker"; docker compose start worker; sleep 8
echo "catalog after recovery:"; curl -s "$BASE/api/stores/chaos/products"
echo "database audit:"; curl -s "$BASE/api/eval/audit?store_id=chaos&product_id=p1"
