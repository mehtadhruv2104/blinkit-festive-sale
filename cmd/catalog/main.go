package main

import (
	"log/slog"
	"time"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/catalog"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

func main() {
	p.InitLog("catalog")
	ctx, stop := p.Context()
	defer stop()
	c := &catalog.Catalog{RDB: p.Redis(), TTL: p.EnvDuration("CACHE_TTL", 500*time.Millisecond)}
	if err := p.Serve(ctx, p.Env("ADDR", ":8081"), p.Middleware("catalog", c.Routes())); err != nil {
		slog.Error("serve", "error", err.Error())
	}
}
