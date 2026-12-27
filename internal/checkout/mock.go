package checkout

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// The mock provider is persisted so a restart does not lose pending payments. Its webhooks are
// delayed, signed, sometimes report failure, are retried until accepted, and are sometimes repeated.
func (s *Service) scheduleMock(ctx context.Context, tx pgx.Tx, order string) error {
	delay := s.mockMin
	if s.mockMax > s.mockMin {
		delay += rand.N(s.mockMax - s.mockMin)
	}
	outcome := "succeeded"
	if rand.Float64() < s.mockFailRate {
		outcome = "failed"
	}
	_, err := tx.Exec(ctx, `INSERT INTO checkout.mock_payments (order_id, outcome, due_at)
		VALUES ($1, $2, now() + make_interval(secs => $3)) ON CONFLICT DO NOTHING`, order, outcome, delay.Seconds())
	return err
}

func (s *Service) deliverMocks(ctx context.Context) {
	rows, err := s.DB.Query(ctx, `
UPDATE checkout.mock_payments SET due_at = now() + interval '5 seconds', attempts = attempts + 1
WHERE order_id IN (SELECT order_id FROM checkout.mock_payments
                   WHERE NOT done AND due_at <= now() AND attempts < 5 LIMIT 500 FOR UPDATE SKIP LOCKED)
RETURNING order_id, outcome`)
	if err != nil {
		return
	}
	type due struct{ Order, Outcome string }
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return
	}
	// Deliver in parallel so the provider keeps up with a sale spike.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 20)
	for _, d := range list {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			s.deliver(ctx, d.Order, d.Outcome)
		})
	}
	wg.Wait()
}

var mockClient = &http.Client{Timeout: 3 * time.Second}

func (s *Service) deliver(ctx context.Context, order, outcome string) {
	done := func() { s.DB.Exec(ctx, `UPDATE checkout.mock_payments SET done = true WHERE order_id = $1`, order) }
	// Skip orders an external webhook already settled.
	if o, err := s.Get(ctx, order); err != nil || o.Status != "PENDING_PAYMENT" {
		done()
		return
	}
	body, _ := json.Marshal(map[string]string{
		"event_id": "evt_" + order, "type": "payment." + outcome, "order_id": order, "status": outcome,
	})
	sends := 1
	if rand.Float64() < 0.1 {
		sends = 2
	}
	for range sends {
		req, err := http.NewRequestWithContext(ctx, "POST", s.webhookURL, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("X-Signature", Sign(s.webhookSecret, body, time.Now()))
		res, err := mockClient.Do(req)
		if err != nil {
			slog.Warn("mock webhook delivery", "order_id", order, "error", err.Error())
			return
		}
		res.Body.Close()
		if res.StatusCode == 200 {
			done()
		}
	}
}
