package gateway

import (
	"io"
	"net/http"
	"time"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/ops"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

// explain exposes the incident report over HTTP (admin only), for hosts without a shell.
func (g *Gateway) explain(w http.ResponseWriter, r *http.Request) {
	if !g.isAdmin(r) {
		p.Error(w, 403, "forbidden")
		return
	}
	zone, err := time.LoadLocation(p.Env("OPS_TZ", "Asia/Kolkata"))
	if err != nil {
		zone = time.UTC
	}
	o := &ops.Ops{LogDir: p.Env("LOG_DIR", "logs"), PromURL: p.Env("PROM_URL", ""), Zone: zone}
	at, err := o.ParseTime(r.URL.Query().Get("time"), time.Now())
	if err != nil {
		p.Error(w, 400, err.Error())
		return
	}
	report, err := o.Explain(at, 2*time.Minute)
	if err != nil {
		p.Error(w, 503, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, report)
}
