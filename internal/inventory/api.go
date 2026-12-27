package inventory

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

type Service struct {
	Store           *Store
	Gate            *Gate
	HoldTTL, PayTTL time.Duration
	EvalEnabled     bool
	lim             limiter
}

func New(s *Store, g *Gate) *Service {
	return &Service{
		Store: s, Gate: g,
		HoldTTL:     p.EnvDuration("HOLD_TTL", 2*time.Minute),
		PayTTL:      p.EnvDuration("PAY_TTL", 3*time.Minute),
		EvalEnabled: p.Env("EVAL_ENABLED", "") == "true",
		lim:         limiter{size: p.EnvInt("ITEM_CONCURRENCY", 32), wait: p.EnvDuration("ITEM_WAIT", time.Second)},
	}
}

func (s *Service) Routes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("POST /api/cart/reserve", s.reserve)
	m.HandleFunc("POST /api/eval/setup", s.setup)
	m.HandleFunc("GET /api/eval/audit", s.audit)
	m.HandleFunc("GET /api/stores/{storeId}/restock-suggestions", s.restock)
	m.HandleFunc("POST /internal/reservations/{id}/pay", s.internal(s.pay))
	m.HandleFunc("POST /internal/reservations/{id}/confirm", s.internal(s.confirm))
	m.HandleFunc("POST /internal/reservations/{id}/release", s.internal(s.release))
	return m
}

func (s *Service) reserve(w http.ResponseWriter, r *http.Request) {
	user, ok := p.User(r)
	if !ok {
		p.Error(w, 401, "missing or invalid token")
		return
	}
	var in struct {
		Store   p.ID `json:"store_id"`
		Product p.ID `json:"product_id"`
		Qty     int  `json:"qty"`
	}
	if p.Decode(r, &in) != nil || in.Store == "" || in.Product == "" || in.Qty <= 0 || in.Qty > 1000 {
		p.Error(w, 400, "store_id, product_id and a positive qty are required")
		return
	}
	it := Item{string(in.Store), string(in.Product)}
	ctx := r.Context()

	if err := s.Gate.Take(ctx, it, in.Qty); err != nil {
		s.fail(w, r, err)
		return
	}
	done, ok := s.lim.acquire(ctx, it)
	if !ok {
		s.Gate.Put(ctx, it, in.Qty)
		p.Inc(`reservations_total{result="shed"}`)
		p.Error(w, 429, "busy, retry shortly")
		return
	}
	defer done()

	res := Reservation{ID: p.NewID("res"), Store: it.Store, Product: it.Product, Qty: in.Qty}
	// A client disconnect must not leave us unsure whether the hold committed.
	dbctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.Store.Reserve(dbctx, &res, user, s.HoldTTL, p.RequestID(ctx)); err != nil {
		if !errors.Is(err, ErrSoldOut) {
			s.Gate.Put(dbctx, it, in.Qty)
		}
		s.fail(w, r, err)
		return
	}
	p.Inc(`reservations_total{result="ok"}`)
	p.JSON(w, 201, res)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrSoldOut):
		p.Inc(`reservations_total{result="sold_out"}`)
		p.Error(w, 409, "sold out")
	case errors.Is(err, ErrNotFound):
		p.Error(w, 404, "not found")
	case errors.Is(err, ErrExpired):
		p.Error(w, 409, err.Error())
	default:
		slog.Error("inventory failure", "request_id", p.RequestID(r.Context()), "error", err.Error())
		p.Error(w, 500, "internal error")
	}
}

func (s *Service) setup(w http.ResponseWriter, r *http.Request) {
	if !s.EvalEnabled {
		p.Error(w, 404, "not found")
		return
	}
	var in struct {
		Store   p.ID `json:"store_id"`
		Product p.ID `json:"product_id"`
		Stock   int  `json:"stock"`
		Users   int  `json:"users"`
	}
	if p.Decode(r, &in) != nil || in.Store == "" || in.Product == "" || in.Stock < 0 || in.Users < 0 || in.Users > 20000 {
		p.Error(w, 400, "store_id, product_id, stock and users are required")
		return
	}
	it := Item{string(in.Store), string(in.Product)}
	if err := s.Store.Reset(r.Context(), it, in.Stock); err != nil {
		s.fail(w, r, err)
		return
	}
	s.Gate.Set(r.Context(), it, in.Stock)
	type user struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	users := make([]user, in.Users)
	for i := range users {
		id := p.NewID("u")
		users[i] = user{id, p.Token(id)}
	}
	p.JSON(w, 200, map[string]any{"users": users})
}

func (s *Service) audit(w http.ResponseWriter, r *http.Request) {
	if !s.EvalEnabled {
		p.Error(w, 404, "not found")
		return
	}
	q := r.URL.Query()
	a, err := s.Store.Audit(r.Context(), Item{q.Get("store_id"), q.Get("product_id")})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.JSON(w, 200, a)
}

func (s *Service) internal(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Token") != p.InternalToken() {
			p.Error(w, 403, "forbidden")
			return
		}
		h(w, r)
	}
}

func (s *Service) pay(w http.ResponseWriter, r *http.Request) {
	var in struct {
		User string `json:"user_id"`
	}
	if p.Decode(r, &in) != nil {
		p.Error(w, 400, "bad body")
		return
	}
	res, err := s.Store.StartPayment(r.Context(), r.PathValue("id"), in.User, s.PayTTL)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.JSON(w, 200, res)
}

func (s *Service) confirm(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.Confirm(r.Context(), r.PathValue("id"), p.RequestID(r.Context())); err != nil {
		s.fail(w, r, err)
		return
	}
	p.JSON(w, 200, map[string]string{"status": "CONFIRMED"})
}

func (s *Service) release(w http.ResponseWriter, r *http.Request) {
	it, qty, err := s.Store.Release(r.Context(), r.PathValue("id"), p.RequestID(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Gate.Put(r.Context(), it, qty)
	p.JSON(w, 200, map[string]string{"status": "RELEASED"})
}

// Run expires lapsed holds every second and reconciles the gate every five.
func (s *Service) Run(ctx context.Context) {
	sweep := time.NewTicker(time.Second)
	recon := time.NewTicker(p.EnvDuration("RECONCILE_EVERY", 5*time.Second))
	defer sweep.Stop()
	defer recon.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			ids, err := s.Store.Expired(ctx)
			if err != nil {
				slog.Error("expiry sweep", "error", err.Error())
				continue
			}
			for _, id := range ids {
				it, qty, err := s.Store.Expire(ctx, id)
				if err != nil {
					slog.Error("expire", "reservation_id", id, "error", err.Error())
					continue
				}
				s.Gate.Put(ctx, it, qty)
			}
		case <-recon.C:
			if err := s.Gate.Reconcile(ctx); err != nil {
				slog.Warn("gate reconcile", "error", err.Error())
			}
		}
	}
}
