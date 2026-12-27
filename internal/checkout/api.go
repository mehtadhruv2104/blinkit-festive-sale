package checkout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

func (s *Service) Routes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("POST /api/checkout", s.checkout)
	m.HandleFunc("GET /api/orders/{id}", s.order)
	m.HandleFunc("POST /api/payments/webhook", s.webhook)
	return m
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("checkout failure", "request_id", p.RequestID(r.Context()), "error", err.Error())
	p.Error(w, 503, "temporarily unavailable, retry with the same Idempotency-Key")
}

func (s *Service) checkout(w http.ResponseWriter, r *http.Request) {
	user, ok := p.User(r)
	if !ok {
		p.Error(w, 401, "missing or invalid token")
		return
	}
	key := r.Header.Get("Idempotency-Key")
	var in struct {
		Reservation string `json:"reservation_id"`
	}
	if key == "" || len(key) > 200 || p.Decode(r, &in) != nil || !strings.HasPrefix(in.Reservation, "res_") ||
		strings.ContainsAny(in.Reservation, "/?#.%") {
		p.Error(w, 400, "Idempotency-Key header and a valid reservation_id are required")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
	defer cancel()
	o, created, err := s.Checkout(ctx, user, key, in.Reservation)
	switch {
	case errors.Is(err, errKeyReused):
		p.Error(w, 422, err.Error())
	case errors.Is(err, errHasOrder):
		p.Error(w, 409, err.Error())
	case errors.Is(err, errRejected):
		p.Error(w, 409, "reservation expired or not yours")
	case err != nil:
		p.Inc(`checkouts_total{result="error"}`)
		s.fail(w, r, err)
	case created:
		p.Inc(`checkouts_total{result="created"}`)
		p.JSON(w, 201, o)
	default:
		p.Inc(`checkouts_total{result="replayed"}`)
		p.JSON(w, 200, o)
	}
}

func (s *Service) order(w http.ResponseWriter, r *http.Request) {
	user, ok := p.User(r)
	if !ok {
		p.Error(w, 401, "missing or invalid token")
		return
	}
	o, err := s.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && o.UserID != user) {
		p.Error(w, 404, "not found")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.JSON(w, 200, o)
}

// event accepts the common shapes of a payment webhook.
type event struct {
	ID      string `json:"id"`
	EventID string `json:"event_id"`
	Type    string `json:"type"`
	Event   string `json:"event"`
	Status  string `json:"status"`
	Order   string `json:"order_id"`
	OrderC  string `json:"orderId"`
	Data    struct {
		Order  string `json:"order_id"`
		Status string `json:"status"`
	} `json:"data"`
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// outcome reports whether the payment succeeded; known is false for anything unrecognised.
func (e event) outcome() (paid, known bool) {
	v := strings.ToLower(first(e.Status, e.Data.Status, e.Type, e.Event))
	if i := strings.LastIndexAny(v, "._"); i >= 0 {
		v = v[i+1:]
	}
	switch v {
	case "succeeded", "success", "successful", "paid", "captured", "completed":
		return true, true
	case "failed", "failure", "declined", "cancelled", "canceled":
		return false, true
	}
	return false, false
}

func (s *Service) webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || !Verify(s.webhookSecret, r.Header.Get("X-Signature"), body, time.Now()) {
		p.Inc(`webhooks_total{result="bad_signature"}`)
		p.Error(w, 401, "invalid signature")
		return
	}
	var e event
	if json.Unmarshal(body, &e) != nil {
		p.Error(w, 400, "bad body")
		return
	}
	order := first(e.Order, e.OrderC, e.Data.Order)
	paid, known := e.outcome()
	if order == "" || !known {
		p.Error(w, 400, "order_id and a payment status are required")
		return
	}
	eventID := first(e.EventID, e.ID)
	if eventID == "" || eventID == order {
		sum := sha256.Sum256(body)
		eventID = hex.EncodeToString(sum[:])
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
	defer cancel()

	var seen bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM checkout.webhook_events WHERE event_id = $1)`,
		eventID).Scan(&seen); err != nil {
		s.fail(w, r, err)
		return
	}
	if seen {
		p.Inc(`webhooks_total{result="duplicate"}`)
		p.JSON(w, 200, map[string]string{"result": "duplicate"})
		return
	}
	if _, err := s.Get(ctx, order); errors.Is(err, pgx.ErrNoRows) {
		p.Error(w, 404, "unknown order")
		return
	}
	if paid {
		err = s.Paid(ctx, order)
	} else {
		err = s.Failed(ctx, order)
	}
	// Recorded only after it applied, so a failed attempt is processed again on redelivery.
	// The transitions themselves are conditional, so concurrent duplicates are harmless.
	if err == nil {
		_, err = s.DB.Exec(ctx, `INSERT INTO checkout.webhook_events (event_id, order_id) VALUES ($1, $2)
			ON CONFLICT DO NOTHING`, eventID, order)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Inc(`webhooks_total{result="applied"}`)
	p.JSON(w, 200, map[string]string{"result": "applied"})
}
