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

Not yet measured on a deployment.

A local smoke run (all services, Postgres, Redis and the load generator on one 2-CPU box; a custom Go
generator with 2,000 concurrent workers for 20 s, 40% catalog reads and 60% reserves) sustained
4,000 to 5,300 iterations/s over two runs, with p95 under 1 s and oversell 0. Most reserves were fast "sold out" answers.
This is not the k6 result and should not be read as deployment capacity.

Built with AI assistance.
