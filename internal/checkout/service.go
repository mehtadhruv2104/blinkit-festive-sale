// Package checkout runs the saga: hold -> payment -> confirm, with compensation on failure and timeout.
package checkout

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

//go:embed schema.sql
var Schema string

type Order struct {
	ID            string    `json:"id"`
	UserID        string    `json:"-"`
	ReservationID string    `json:"reservation_id"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	started       bool
}

var (
	errKeyReused = errors.New("idempotency key was used for a different reservation")
	errHasOrder  = errors.New("reservation already has an order")
)

const columns = `id, user_id, reservation_id, status, created_at, payment_started`

func scan(row pgx.Row) (o Order, err error) {
	err = row.Scan(&o.ID, &o.UserID, &o.ReservationID, &o.Status, &o.CreatedAt, &o.started)
	return
}

type Service struct {
	DB             *pgxpool.Pool
	inv            *inventoryClient
	webhookSecret  string
	webhookURL     string
	mock           bool
	mockMin        time.Duration
	mockMax        time.Duration
	mockFailRate   float64
	paymentTimeout time.Duration
}

func New(db *pgxpool.Pool) *Service {
	u := p.Env("INVENTORY_URL", "http://localhost:8082")
	if _, err := url.Parse(u); err != nil {
		panic(err)
	}
	return &Service{
		DB: db, inv: newInventoryClient(u),
		webhookSecret:  p.Env("WEBHOOK_SECRET", "whsec_aiopen_r2_test"),
		webhookURL:     p.Env("WEBHOOK_URL", "http://localhost:8083/api/payments/webhook"),
		mock:           p.Env("MOCK_PAYMENTS", "true") == "true",
		mockMin:        p.EnvDuration("MOCK_DELAY_MIN", 5*time.Second),
		mockMax:        p.EnvDuration("MOCK_DELAY_MAX", 10*time.Second),
		mockFailRate:   p.EnvFloat("MOCK_FAILURE_RATE", 0.05),
		paymentTimeout: p.EnvDuration("PAYMENT_TIMEOUT", 2*time.Minute),
	}
}

// move changes status only from an allowed state and writes the event in the same statement.
func (s *Service) move(ctx context.Context, id, to string, from ...string) (bool, error) {
	tag, err := s.DB.Exec(ctx, `
WITH o AS (
  UPDATE checkout.orders SET status = $2, updated_at = now() WHERE id = $1 AND status = ANY($3) RETURNING *
)
INSERT INTO checkout.outbox (type, key, payload, request_id)
SELECT 'order.' || lower($2::text), id,
       jsonb_build_object('order_id', id, 'user_id', user_id, 'reservation_id', reservation_id, 'status', status), $4
FROM o`, id, to, from, p.RequestID(ctx))
	return tag.RowsAffected() == 1, err
}

func (s *Service) Get(ctx context.Context, id string) (Order, error) {
	return scan(s.DB.QueryRow(ctx, `SELECT `+columns+` FROM checkout.orders WHERE id = $1`, id))
}

// Checkout is idempotent on (user, key). created is false when an existing order is returned.
func (s *Service) Checkout(ctx context.Context, user, key, reservation string) (o Order, created bool, err error) {
	o, err = scan(s.DB.QueryRow(ctx, `
WITH o AS (
  INSERT INTO checkout.orders (id, user_id, reservation_id, idempotency_key, status)
  VALUES ($1, $2, $3, $4, 'PENDING_PAYMENT') ON CONFLICT DO NOTHING RETURNING *
), e AS (
  INSERT INTO checkout.outbox (type, key, payload, request_id)
  SELECT 'order.created', id,
         jsonb_build_object('order_id', id, 'user_id', user_id, 'reservation_id', reservation_id, 'status', status), $5
  FROM o
)
SELECT `+columns+` FROM o`, p.NewID("ord"), user, reservation, key, p.RequestID(ctx)))
	switch {
	case err == nil:
		created = true
	case errors.Is(err, pgx.ErrNoRows):
		o, err = scan(s.DB.QueryRow(ctx, `SELECT `+columns+` FROM checkout.orders
			WHERE user_id = $1 AND idempotency_key = $2`, user, key))
		if errors.Is(err, pgx.ErrNoRows) {
			return o, false, errHasOrder
		}
		if err != nil {
			return o, false, err
		}
		if o.ReservationID != reservation {
			return o, false, errKeyReused
		}
		if o.started || o.Status != "PENDING_PAYMENT" {
			return o, false, nil
		}
		// A previous attempt died before payment started: fall through and resume it.
	default:
		return o, false, err
	}
	return o, created, s.startPayment(ctx, o)
}

func (s *Service) startPayment(ctx context.Context, o Order) error {
	err := s.inv.call(ctx, o.ReservationID, "pay", map[string]string{"user_id": o.UserID})
	if errors.Is(err, errRejected) {
		if _, merr := s.move(ctx, o.ID, "CANCELLED", "PENDING_PAYMENT"); merr != nil {
			return merr
		}
		// Nothing to release: the hold is gone, or was never this user's.
		if _, merr := s.DB.Exec(ctx, `UPDATE checkout.orders SET released = true WHERE id = $1`, o.ID); merr != nil {
			return merr
		}
		return errRejected
	}
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE checkout.orders SET payment_started = true WHERE id = $1`, o.ID); err != nil {
		return err
	}
	if s.mock {
		if err := s.scheduleMock(ctx, tx, o.ID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Paid records a successful payment, including one that arrives after we had cancelled.
func (s *Service) Paid(ctx context.Context, id string) error {
	if _, err := s.move(ctx, id, "PAID", "PENDING_PAYMENT", "CANCELLED"); err != nil {
		return err
	}
	return s.settle(ctx, id)
}

func (s *Service) Failed(ctx context.Context, id string) error {
	if _, err := s.move(ctx, id, "CANCELLED", "PENDING_PAYMENT"); err != nil {
		return err
	}
	return s.settle(ctx, id)
}

// settle drives an order's inventory side to match its status. It is safe to repeat, and the
// reconciler repeats it until it succeeds.
func (s *Service) settle(ctx context.Context, id string) error {
	o, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	switch o.Status {
	case "PAID":
		err := s.inv.call(ctx, o.ReservationID, "confirm", nil)
		if errors.Is(err, errRejected) { // the stock is gone: give the money back
			_, err = s.move(ctx, id, "REFUNDED", "PAID")
			return err
		}
		if err != nil {
			return err
		}
		_, err = s.move(ctx, id, "CONFIRMED", "PAID")
		return err
	case "CANCELLED":
		err := s.inv.call(ctx, o.ReservationID, "release", nil)
		if err != nil && !errors.Is(err, errRejected) {
			return err
		}
		_, err = s.DB.Exec(ctx, `UPDATE checkout.orders SET released = true WHERE id = $1`, id)
		return err
	}
	return nil
}

// Reconcile finishes interrupted sagas and times out unpaid orders.
func (s *Service) Reconcile(ctx context.Context) {
	ids := func(sql string, args ...any) []string {
		rows, err := s.DB.Query(ctx, sql, args...)
		if err == nil {
			var out []string
			if out, err = pgx.CollectRows(rows, pgx.RowTo[string]); err == nil {
				return out
			}
		}
		slog.Error("reconcile query", "error", err.Error())
		return nil
	}
	for _, id := range ids(`SELECT id FROM checkout.orders WHERE status = 'PENDING_PAYMENT'
		AND created_at < now() - make_interval(secs => $1) LIMIT 200`, s.paymentTimeout.Seconds()) {
		p.Inc(`payment_timeouts_total`)
		if err := s.Failed(ctx, id); err != nil {
			slog.Error("timeout compensation", "order_id", id, "error", err.Error())
		}
	}
	for _, id := range ids(`SELECT id FROM checkout.orders
		WHERE (status = 'PAID' AND updated_at < now() - interval '2 seconds')
		   OR (status = 'CANCELLED' AND NOT released AND updated_at < now() - interval '2 seconds') LIMIT 200`) {
		if err := s.settle(ctx, id); err != nil {
			slog.Error("settle retry", "order_id", id, "error", err.Error())
		}
	}
}

func (s *Service) Run(ctx context.Context) {
	rec := time.NewTicker(2 * time.Second)
	mock := time.NewTicker(500 * time.Millisecond)
	defer rec.Stop()
	defer mock.Stop()
	if s.mock {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-mock.C:
					s.deliverMocks(ctx)
				}
			}
		}()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-rec.C:
			s.Reconcile(ctx)
		}
	}
}
