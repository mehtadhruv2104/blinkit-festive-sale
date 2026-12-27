package gateway

import (
	_ "embed"
	"io"
	"net/http"
	"time"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

//go:embed dashboard.html
var dashboard []byte

// allMetrics gathers every service's counters, for hosts that do not run Prometheus.
func (g *Gateway) allMetrics(w http.ResponseWriter, r *http.Request) {
	targets := []string{
		"http://localhost" + p.Env("ADDR", ":8080"),
		p.Env("CATALOG_URL", "http://localhost:8081"),
		p.Env("INVENTORY_URL", "http://localhost:8082"),
		p.Env("CHECKOUT_URL", "http://localhost:8083"),
		p.Env("WORKER_URL", "http://localhost:8084"),
	}
	client := &http.Client{Timeout: 2 * time.Second}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	for _, t := range targets {
		req, err := http.NewRequestWithContext(r.Context(), "GET", t+"/metrics", nil)
		if err != nil {
			continue
		}
		res, err := client.Do(req)
		if err != nil {
			continue // a service that is down simply shows no rows
		}
		io.Copy(w, io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
	}
}
