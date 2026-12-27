// Package inventory owns stock. Postgres decides every sale; Redis only turns excess traffic away early.
package inventory

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var Schema string

var (
	ErrSoldOut  = errors.New("sold out")
	ErrNotFound = errors.New("not found")
	ErrExpired  = errors.New("reservation is no longer held")
)

type Item struct{ Store, Product string }

type Reservation struct {
	ID        string    `json:"reservation_id"`
	Store     string    `json:"store_id"`
	Product   string    `json:"product_id"`
	Qty       int       `json:"qty"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Store struct{ DB *pgxpool.Pool }

// Reserve is one statement: conditional decrement, reservation and event commit together.
// The row lock lasts only as long as this statement, and "available >= qty" is rechecked after any wait.
func (s *Store) Reserve(ctx context.Context, r *Reservation, user string, ttl time.Duration, requestID string) error {
	err := s.DB.QueryRow(ctx, `
WITH s AS (
  UPDATE inventory.stock SET available = available - $5, version = version + 1
  WHERE store_id = $3 AND product_id = $4 AND available >= $5
  RETURNING available, version
), r AS (
  INSERT INTO inventory.reservations (id, user_id, store_id, product_id, qty, status, expires_at)
  SELECT $1, $2, $3, $4, $5, 'HELD', now() + make_interval(secs => $6) FROM s
  RETURNING expires_at
), o AS (
  INSERT INTO inventory.outbox (type, key, payload, request_id)
  SELECT 'stock.reserved', $3::text || ':' || $4::text,
         jsonb_build_object('store_id', $3::text, 'product_id', $4::text, 'available', s.available,
                            'version', s.version, 'reservation_id', $1::text, 'qty', $5::int), $7
  FROM s
)
SELECT expires_at FROM r`,
		r.ID, user, r.Store, r.Product, r.Qty, ttl.Seconds(), requestID).Scan(&r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSoldOut
	}
	return err
}

// giveBack moves a live hold to a final state and returns its units, atomically and at most once.
func (s *Store) giveBack(ctx context.Context, id, status string, onlyExpired bool, requestID string) (Item, int, error) {
	var it Item
	var qty int
	err := s.DB.QueryRow(ctx, `
WITH r AS (
  UPDATE inventory.reservations SET status = $2
  WHERE id = $1 AND status IN ('HELD','PAYING') AND (NOT $3 OR expires_at <= now())
  RETURNING store_id, product_id, qty
), s AS (
  UPDATE inventory.stock t SET available = t.available + r.qty, version = t.version + 1
  FROM r WHERE t.store_id = r.store_id AND t.product_id = r.product_id
  RETURNING t.store_id, t.product_id, t.available, t.version, r.qty
), o AS (
  INSERT INTO inventory.outbox (type, key, payload, request_id)
  SELECT 'stock.' || lower($2::text), store_id || ':' || product_id,
         jsonb_build_object('store_id', store_id, 'product_id', product_id, 'available', available,
                            'version', version, 'reservation_id', $1::text, 'qty', qty), $4
  FROM s
)
SELECT store_id, product_id, qty FROM s`, id, status, onlyExpired, requestID).Scan(&it.Store, &it.Product, &qty)
	if errors.Is(err, pgx.ErrNoRows) {
		return it, 0, nil // already final: nothing to return
	}
	return it, qty, err
}

// Release is safe to call any number of times.
func (s *Store) Release(ctx context.Context, id, requestID string) (Item, int, error) {
	return s.giveBack(ctx, id, "RELEASED", false, requestID)
}

// Expired lists holds past their deadline.
func (s *Store) Expired(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT id FROM inventory.reservations
		WHERE status IN ('HELD','PAYING') AND expires_at <= now() ORDER BY expires_at LIMIT 500`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Store) Expire(ctx context.Context, id string) (Item, int, error) {
	return s.giveBack(ctx, id, "EXPIRED", true, "")
}

// StartPayment locks in the hold for the payment window. Only the owner of a live hold succeeds.
func (s *Store) StartPayment(ctx context.Context, id, user string, ttl time.Duration) (Reservation, error) {
	r := Reservation{ID: id}
	err := s.DB.QueryRow(ctx, `UPDATE inventory.reservations
		SET status = 'PAYING', expires_at = CASE WHEN status = 'HELD' THEN now() + make_interval(secs => $3) ELSE expires_at END
		WHERE id = $1 AND user_id = $2 AND status IN ('HELD','PAYING') AND expires_at > now()
		RETURNING store_id, product_id, qty, expires_at`, id, user, ttl.Seconds()).
		Scan(&r.Store, &r.Product, &r.Qty, &r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrExpired
	}
	return r, err
}

// Confirm turns a hold into a sale. If the hold already lapsed (late payment), it tries to take
// the stock again and returns ErrSoldOut when there is none, so the caller can refund.
func (s *Store) Confirm(ctx context.Context, id, requestID string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status, store, product string
	var qty int
	err = tx.QueryRow(ctx, `SELECT status, store_id, product_id, qty FROM inventory.reservations WHERE id = $1 FOR UPDATE`, id).
		Scan(&status, &store, &product, &qty)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status == "CONFIRMED" {
		return nil
	}
	retake := 0
	if status == "RELEASED" || status == "EXPIRED" {
		retake = qty
	}
	var available int
	var version int64
	err = tx.QueryRow(ctx, `UPDATE inventory.stock SET available = available - $3, version = version + 1
		WHERE store_id = $1 AND product_id = $2 AND available >= $3 RETURNING available, version`,
		store, product, retake).Scan(&available, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSoldOut
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory.reservations SET status = 'CONFIRMED' WHERE id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO inventory.outbox (type, key, payload, request_id)
		VALUES ('stock.confirmed', $1::text || ':' || $2::text,
		        jsonb_build_object('store_id', $1::text, 'product_id', $2::text, 'available', $3::int,
		                           'version', $4::bigint, 'reservation_id', $5::text, 'qty', $6::int), $7)`,
		store, product, available, version, id, qty, requestID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Reset seeds one item for the evaluation hook. The version keeps increasing so read models accept it.
func (s *Store) Reset(ctx context.Context, it Item, stock int) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
WITH s AS (
  INSERT INTO inventory.stock AS t (store_id, product_id, initial, available)
  VALUES ($1, $2, $3, $3)
  ON CONFLICT (store_id, product_id) DO UPDATE SET initial = $3, available = $3, version = t.version + 1
  RETURNING available, version
)
INSERT INTO inventory.outbox (type, key, payload)
SELECT 'stock.reset', $1::text || ':' || $2::text,
       jsonb_build_object('store_id', $1::text, 'product_id', $2::text, 'available', available, 'version', version) FROM s`,
		it.Store, it.Product, stock); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM inventory.reservations WHERE store_id = $1 AND product_id = $2`, it.Store, it.Product); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Seed creates the catalogue on first start: every store and product, plus events for the read model.
func (s *Store) Seed(ctx context.Context, stores, products, units int) error {
	_, err := s.DB.Exec(ctx, `
WITH s AS (
  INSERT INTO inventory.stock (store_id, product_id, initial, available)
  SELECT a::text, 'p' || b::text, $3, $3 FROM generate_series(1, $1::int) a, generate_series(1, $2::int) b
  WHERE NOT EXISTS (SELECT 1 FROM inventory.stock)
  ON CONFLICT DO NOTHING
  RETURNING store_id, product_id, available, version
)
INSERT INTO inventory.outbox (type, key, payload)
SELECT 'stock.reset', store_id || ':' || product_id,
       jsonb_build_object('store_id', store_id, 'product_id', product_id, 'available', available, 'version', version) FROM s`,
		stores, products, units)
	return err
}

func (s *Store) Available(ctx context.Context, it Item) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT available FROM inventory.stock WHERE store_id = $1 AND product_id = $2`,
		it.Store, it.Product).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return n, err
}

type Audit struct {
	Initial   int `json:"initial"`
	Available int `json:"available"`
	Held      int `json:"held"`
	Confirmed int `json:"confirmed"`
	Oversell  int `json:"oversell"`
}

// Audit reads one consistent snapshot: initial must equal available + held + confirmed.
func (s *Store) Audit(ctx context.Context, it Item) (Audit, error) {
	var a Audit
	err := s.DB.QueryRow(ctx, `
SELECT t.initial, t.available,
  coalesce(sum(r.qty) FILTER (WHERE r.status IN ('HELD','PAYING')), 0),
  coalesce(sum(r.qty) FILTER (WHERE r.status = 'CONFIRMED'), 0)
FROM inventory.stock t LEFT JOIN inventory.reservations r USING (store_id, product_id)
WHERE t.store_id = $1 AND t.product_id = $2 GROUP BY t.initial, t.available`, it.Store, it.Product).
		Scan(&a.Initial, &a.Available, &a.Held, &a.Confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	a.Oversell = max(0, a.Held+a.Confirmed-a.Initial)
	return a, err
}
