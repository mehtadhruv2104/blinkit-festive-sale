# Architecture

```mermaid
flowchart LR
  C[Client] --> G[Gateway<br/>rate limit, waiting room]
  G --> CA[Catalog]
  G --> I[Inventory]
  G --> CO[Checkout saga]
  CA --> R[(Redis<br/>read model, gate, stream)]
  I --> R
  I --> P[(Postgres)]
  CO --> P
  CO -->|pay, confirm, release| I
  M[Mock payment] -->|signed webhook| G
  P -->|outbox relay| W[Worker]
  W --> R
  W --> N[Notifications]
```

## Why it cannot oversell

Postgres makes every sale decision. One statement decrements stock only `WHERE available >= qty`,
inserts the reservation and writes the event. A `CHECK (available >= 0)` backs it up.
The Redis gate only turns buyers away early; if it is wrong or lost, nothing is oversold.

## Failure handling

| Failure | Outcome |
|---|---|
| Buyer never pays | Order times out, hold is released |
| Payment fails | Order CANCELLED, stock released |
| Payment succeeds after the hold lapsed | Stock re-taken if available, else REFUNDED |
| Duplicate webhook or checkout | Conditional state changes and idempotency keys make it a no-op |
| Checkout or inventory dies mid-saga | Reconciler finishes it; transitions are idempotent |
| Worker dies | Events stay in the outbox or pending list and are processed on restart |
| Redis down | Reservations go straight to Postgres behind a per-item concurrency cap |
| Inventory slow | Catalog still serves from the read model |

## Scaling path

- Gateway, catalog, inventory and checkout are stateless: add replicas behind a load balancer.
- A single hot row is the limit per store and product. Split its stock into several bucket rows.
- Beyond one Postgres, shard stock and reservations by `store_id`; a sale never spans stores.
- Move the stream to Kafka or Redpanda and partition by `store:product`; consumers need multiple partitions.
- Today's single points of failure are the one Postgres and one Redis in the Compose setup.

## Known limits

- One item per reservation and order. Multi-item carts are not implemented.
- Payment is a mock provider; refunds are recorded as a status only.
- Per-item concurrency caps are per inventory replica.
