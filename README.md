# Blinkit Festive Sale

Zero-oversell inventory for a festival flash sale. Go, Postgres, Redis (cache and Streams), Docker Compose.

## Run

Needs Docker with Compose.

```sh
./deploy/init-env.sh             # random secrets in .env
docker compose up -d --build
curl localhost/api/stores/1/products
```

The demo page is at `/`, Grafana at `:3000`. First start seeds 500 stores x 20 products.
`EVAL_ENABLED` defaults to `true` for the automated tests. It lets anyone reset stock, so set it to
`false` in `.env` outside evaluation.

## Live deployment

https://blinkit-festive-sale-production.up.railway.app, with a live dashboard at `/dashboard`.

## Deploy on Railway

[`.railway/railway.ts`](.railway/railway.ts) declares Postgres, Redis and the app (Railway Infrastructure as Code).

1. Create an empty Railway project and a project token for it.
2. Add the token as the GitHub Actions secret `RAILWAY_TOKEN`.
3. Run the **railway config** workflow: `plan`, then `apply`.
4. In the `app` service, generate a domain on port 8080.

The image starts all five services as separate processes (`deploy/start.sh`). Grafana and Prometheus
are only in the Compose setup; here `/dashboard` shows rate, errors and p95 per service. The incident report is at
`GET /api/ops/explain?time=20:03` with the `X-Internal-Token` header.

## Services

| Service | Role |
|---|---|
| gateway | Public entry point: routing, rate limits, backpressure, waiting room |
| catalog | Product reads from the Redis read model (CQRS) |
| inventory | Source of truth for stock; reserve, confirm, release, expiry |
| checkout | Saga, idempotency, payment webhooks, mock payment provider |
| worker | Outbox relay, read model projector, notifications, dead letters |

See [architecture](docs/architecture.md), [API](docs/openapi.yaml) and [events](docs/events.md).

## Test

```sh
TEST_DATABASE_URL=postgres://... go test ./...
BASE=http://<host> RATE=5000 DURATION=60s k6 run loadtest/sale.js
./loadtest/chaos.sh              # kill the consumer mid-flow and watch it recover
```

## AI ops (MCP)

The MCP server answers questions such as "why did checkout errors spike at 20:03?" from logs and metrics.

```sh
docker compose run --rm ops opsmcp ask 20:03                 # plain report
claude mcp add flashsale-ops -- docker compose run --rm -T ops   # use it from Claude Code
```

Tools: `explain_errors`, `trace_request`, `query_metrics`. Every request carries `X-Request-ID`.

## Load test results

k6 against the live deployment (Railway trial: all five services in one container, up to 1 GB RAM and shared
vCPU), run from a GitHub Actions runner on 27 Dec 2026. `rate=500` iterations/s for 60 s, 20 hot products with
500 units each, 40% catalog reads, the rest reserves with about 70% of holds checked out.

| Metric | Result |
|---|---|
| HTTP requests | 36,500 (k6 average 562/s over the whole run) |
| Failed requests | 0.00% |
| Oversell (database audit of all 20 products) | **0** |
| Iterations completed | 29,245 (755 dropped; about 450/s averaged over the run) |
| Latency | median 146 ms, p90 679 ms, **p95 1.05 s**, max 3.86 s |

The p95 just missed the script's 1 s target. Latency includes the internet round trip (minimum 91 ms).
This deployment has not been shown to sustain 5,000 requests/s; see the scaling path in
[architecture](docs/architecture.md).

Reproduce from the Actions tab (**load test** workflow) or with `k6 run loadtest/sale.js`.
A local run on one 2-CPU box with a custom Go generator reached about 4,000 to 5,300 iterations/s with
oversell 0; it is not comparable to the deployment figures.

Built with AI assistance.
