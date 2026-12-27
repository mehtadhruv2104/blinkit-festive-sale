// k6 flash sale: 20 hot products, mixed browsing, reserving and buying, then an oversell audit.
// BASE=http://host RATE=5000 DURATION=60s k6 run loadtest/sale.js
import http from 'k6/http';
import exec from 'k6/execution';
import { Counter } from 'k6/metrics';

const BASE = __ENV.BASE || 'http://localhost';
const RATE = Number(__ENV.RATE || 1000);
const DURATION = __ENV.DURATION || '60s';
const STOCK = Number(__ENV.STOCK || 500);
const USERS = Number(__ENV.USERS || 10000);
const PRODUCTS = Array.from({ length: 20 }, (_, i) => `p${i + 1}`);
const STORE = 'load';

const oversell = new Counter('oversell');
const reserved = new Counter('reserved');
const soldOut = new Counter('sold_out');
const shed = new Counter('shed');

// 409 (sold out) and 429 (shed) are correct answers, not errors.
http.setResponseCallback(http.expectedStatuses(200, 201, 409, 429));

export const options = {
  scenarios: {
    sale: {
      executor: 'constant-arrival-rate', rate: RATE, timeUnit: '1s', duration: DURATION,
      preAllocatedVUs: Math.min(RATE, 2000), maxVUs: Math.max(RATE, 4000),
    },
  },
  thresholds: {
    oversell: ['count==0'],
    http_req_failed: ['rate<0.01'],
    'http_req_duration{scenario:sale}': ['p(95)<1000'],
  },
  setupTimeout: '120s',
};

const json = { headers: { 'Content-Type': 'application/json' } };

export function setup() {
  let users = [];
  for (const product of PRODUCTS) {
    const res = http.post(`${BASE}/api/eval/setup`, JSON.stringify(
      { store_id: STORE, product_id: product, stock: STOCK, users: product === 'p1' ? USERS : 0 }), json);
    if (res.status !== 200) throw new Error(`setup failed: ${res.status} ${res.body}`);
    if (product === 'p1') users = res.json('users').map((u) => u.token);
  }
  return { users };
}

export default function (data) {
  const i = exec.scenario.iterationInTest;
  if (i % 10 < 4) {
    http.get(`${BASE}/api/stores/${STORE}/products`, { tags: { name: 'catalog' } });
    return;
  }
  const headers = { 'Content-Type': 'application/json', Authorization: `Bearer ${data.users[i % data.users.length]}` };
  const product = PRODUCTS[Math.floor(Math.random() * PRODUCTS.length)];
  const res = http.post(`${BASE}/api/cart/reserve`, JSON.stringify({ store_id: STORE, product_id: product, qty: 1 }),
    { headers, tags: { name: 'reserve' } });
  if (res.status === 409) soldOut.add(1);
  if (res.status === 429) shed.add(1);
  if (res.status !== 201) return;
  reserved.add(1);
  if (Math.random() < 0.7) {
    http.post(`${BASE}/api/checkout`, JSON.stringify({ reservation_id: res.json('reservation_id') }),
      { headers: { ...headers, 'Idempotency-Key': `k6-${i}` }, tags: { name: 'checkout' } });
  }
}

export function teardown() {
  for (const product of PRODUCTS) {
    const a = http.get(`${BASE}/api/eval/audit?store_id=${STORE}&product_id=${product}`).json();
    oversell.add(a.oversell);
    console.log(`${product}: initial=${a.initial} available=${a.available} held=${a.held} confirmed=${a.confirmed} oversell=${a.oversell}`);
  }
}
