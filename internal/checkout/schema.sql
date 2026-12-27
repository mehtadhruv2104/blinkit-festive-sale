CREATE SCHEMA IF NOT EXISTS checkout;

CREATE TABLE IF NOT EXISTS checkout.orders (
  id              text PRIMARY KEY,
  user_id         text NOT NULL,
  reservation_id  text NOT NULL UNIQUE,   -- one order, so one charge, per hold
  idempotency_key text NOT NULL,
  status          text NOT NULL CHECK (status IN ('PENDING_PAYMENT','PAID','CONFIRMED','CANCELLED','REFUNDED')),
  payment_started boolean NOT NULL DEFAULT false,
  released        boolean NOT NULL DEFAULT false,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS orders_open ON checkout.orders (status, updated_at)
  WHERE status IN ('PENDING_PAYMENT','PAID') OR (status = 'CANCELLED' AND NOT released);

CREATE TABLE IF NOT EXISTS checkout.webhook_events (
  event_id    text PRIMARY KEY,
  order_id    text NOT NULL,
  received_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS checkout.mock_payments (
  order_id text PRIMARY KEY,
  outcome  text NOT NULL,
  due_at   timestamptz NOT NULL,
  attempts int NOT NULL DEFAULT 0,
  done     boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS checkout.outbox (
  id           bigserial PRIMARY KEY,
  type         text NOT NULL,
  key          text NOT NULL,
  payload      jsonb NOT NULL,
  request_id   text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz
);
CREATE INDEX IF NOT EXISTS checkout_outbox_pending ON checkout.outbox (id) WHERE published_at IS NULL;
