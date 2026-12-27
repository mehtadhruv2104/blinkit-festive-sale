CREATE SCHEMA IF NOT EXISTS inventory;

CREATE TABLE IF NOT EXISTS inventory.stock (
  store_id   text NOT NULL,
  product_id text NOT NULL,
  initial    int  NOT NULL CHECK (initial >= 0),
  available  int  NOT NULL CHECK (available >= 0),
  version    bigint NOT NULL DEFAULT 1,
  PRIMARY KEY (store_id, product_id)
);

CREATE TABLE IF NOT EXISTS inventory.reservations (
  id         text PRIMARY KEY,
  user_id    text NOT NULL,
  store_id   text NOT NULL,
  product_id text NOT NULL,
  qty        int  NOT NULL CHECK (qty > 0),
  status     text NOT NULL CHECK (status IN ('HELD','PAYING','CONFIRMED','RELEASED','EXPIRED')),
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS reservations_expiry ON inventory.reservations (expires_at) WHERE status IN ('HELD','PAYING');
CREATE INDEX IF NOT EXISTS reservations_item ON inventory.reservations (store_id, product_id);

-- Written in the same transaction as the stock change, so there are no dual writes.
CREATE TABLE IF NOT EXISTS inventory.outbox (
  id           bigserial PRIMARY KEY,
  type         text NOT NULL,
  key          text NOT NULL,
  payload      jsonb NOT NULL,
  request_id   text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz
);
CREATE INDEX IF NOT EXISTS inventory_outbox_pending ON inventory.outbox (id) WHERE published_at IS NULL;
