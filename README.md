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

Built with AI assistance.
