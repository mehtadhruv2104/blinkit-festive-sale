package events

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

const Schema = `
CREATE SCHEMA IF NOT EXISTS notify;
CREATE TABLE IF NOT EXISTS notify.notifications (
  event_id   text PRIMARY KEY,  -- inbox: an event notifies at most once
  order_id   text NOT NULL,
  user_id    text NOT NULL,
  type       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);`

// Notify records (and logs, in place of a real push) one message per final order event.
func Notify(db *pgxpool.Pool) Handler {
	return func(ctx context.Context, e Event) error {
		switch e.Type {
		case "order.confirmed", "order.cancelled", "order.refunded":
		default:
			return nil
		}
		var d struct {
			Order string `json:"order_id"`
			User  string `json:"user_id"`
		}
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		tag, err := db.Exec(ctx, `INSERT INTO notify.notifications (event_id, order_id, user_id, type)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, e.ID, d.Order, d.User, e.Type)
		if err == nil && tag.RowsAffected() == 1 {
			slog.Info("notification sent", "type", e.Type, "order_id", d.Order, "request_id", e.RequestID)
		}
		return err
	}
}
