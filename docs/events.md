# Event schemas

Events are written to an outbox table in the same transaction as the change, then relayed to the
Redis Stream `events`. Delivery is at least once; every consumer is idempotent.

Envelope:

```json
{"id":"inventory-42","type":"stock.reserved","key":"12:p1","request_id":"req_...","occurred_at":"RFC3339","data":{}}
```

`id` is `<outbox>-<sequence>`. `key` is the ordering key: `store:product` for stock, order ID for orders.
A single relay publishes each outbox in sequence order, and a row lock serialises changes to one product.

| Type | Data | Consumer |
|---|---|---|
| `stock.reserved`, `stock.released`, `stock.expired`, `stock.confirmed` | `store_id, product_id, available, version, reservation_id, qty` | projector |
| `stock.reset` | `store_id, product_id, available, version` | projector |
| `order.created` | `order_id, user_id, reservation_id, status` | none yet |
| `order.paid` | same | none yet |
| `order.confirmed`, `order.cancelled`, `order.refunded` | same | notifier |

- **projector** applies a stock event only if `version` is newer than what it holds.
- **notifier** inserts into an inbox keyed by event ID, so each event notifies once.
- A message that fails 5 deliveries moves to `events:dlq`. Replay it with `worker replay-dlq`.
- `worker rebuild` drops the read model and replays it from the inventory outbox.
