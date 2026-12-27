// Package gateway is the only public entry point: routing, rate limiting, backpressure and the waiting room.
package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

//go:embed demo.html
var demo []byte

type Gateway struct {
	RDB      *redis.Client
	flash    atomic.Pointer[map[string]int64]
	inflight chan struct{}
	userRPS  int
	ipRPS    int
}

func proxy(target string) http.Handler {
	u, err := url.Parse(target)
	if err != nil {
		panic(err)
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns, t.MaxIdleConnsPerHost, t.ResponseHeaderTimeout = 1000, 500, 10*time.Second
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Header.Del("X-Internal-Token")
		},
		Transport:      t,
		ModifyResponse: func(res *http.Response) error { res.Header.Del("X-Request-ID"); return nil },
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("upstream unavailable", "request_id", p.RequestID(r.Context()),
				"upstream", u.Host, "path", r.URL.Path, "error", err.Error())
			p.Error(w, 502, "service unavailable")
		},
	}
}

func (g *Gateway) Handler(ctx context.Context) http.Handler {
	g.inflight = make(chan struct{}, p.EnvInt("MAX_INFLIGHT", 4000))
	g.userRPS = p.EnvInt("USER_RPS", 20)
	g.ipRPS = p.EnvInt("IP_RPS", 10000)
	g.refreshFlash(ctx)
	go g.admitLoop(ctx)

	catalog := proxy(p.Env("CATALOG_URL", "http://localhost:8081"))
	inventory := proxy(p.Env("INVENTORY_URL", "http://localhost:8082"))
	checkout := proxy(p.Env("CHECKOUT_URL", "http://localhost:8083"))

	m := http.NewServeMux()
	m.Handle("GET /api/stores/{storeId}/products", g.limited(catalog))
	m.Handle("GET /api/stores/{storeId}/restock-suggestions", g.limited(inventory))
	m.Handle("POST /api/cart/reserve", g.limited(g.waitingRoom(inventory)))
	m.Handle("POST /api/checkout", g.limited(checkout))
	m.Handle("GET /api/orders/{id}", g.limited(checkout))
	m.Handle("POST /api/payments/webhook", checkout) // authenticated by signature, never rate limited
	m.Handle("POST /api/eval/setup", inventory)
	m.Handle("GET /api/eval/audit", inventory)
	m.HandleFunc("POST /api/queue/join", g.joinQueue)
	m.HandleFunc("POST /api/admin/flash", g.setFlash)
	m.HandleFunc("GET /api/ops/explain", g.explain)
	m.HandleFunc("GET /api/ops/metrics", g.allMetrics)
	m.HandleFunc("GET /dashboard", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(dashboard)
	})
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(demo)
	})
	return m
}

func (g *Gateway) isAdmin(r *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Internal-Token")), []byte(p.InternalToken())) == 1
}

// limited applies the per-caller rate limit and sheds load when too much is already in flight.
func (g *Gateway) limited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case g.inflight <- struct{}{}:
			defer func() { <-g.inflight }()
		default:
			p.Inc(`shed_total{reason="backpressure"}`)
			p.Error(w, 429, "server busy, retry shortly")
			return
		}
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		key, rate := "ip:"+ip, g.ipRPS
		if user, ok := p.User(r); ok {
			key, rate = "u:"+user, g.userRPS
		}
		if !g.allow(r.Context(), key, rate, rate*2) {
			p.Inc(`shed_total{reason="rate_limit"}`)
			p.Error(w, 429, "rate limit exceeded")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// waitingRoom holds back buyers of flash items until admitted. Other items pass straight through,
// and a client that simply retries on 429 gets in when its turn comes.
func (g *Gateway) waitingRoom(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m := g.flash.Load(); m == nil || len(*m) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			p.Error(w, 400, "bad body")
			return
		}
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		var in itemRequest
		if json.Unmarshal(body, &in) == nil {
			if opensAt, flash := g.flashOpensAt(in.key()); flash {
				user, ok := p.User(r)
				if !ok {
					p.Error(w, 401, "missing or invalid token")
					return
				}
				admitted, pos, err := g.join(r.Context(), in.key(), user, opensAt)
				if err != nil {
					p.Error(w, 429, "queue unavailable, retry shortly")
					return
				}
				if !admitted {
					wait := max(1, int(time.Until(time.UnixMilli(opensAt)).Seconds()))
					w.Header().Set("Retry-After", strconv.Itoa(min(wait, 30)))
					w.Header().Set("X-Queue-Position", strconv.FormatInt(pos, 10))
					p.Error(w, 429, strings.TrimSpace("in the waiting room, retry shortly"))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
