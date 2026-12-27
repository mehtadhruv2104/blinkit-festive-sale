package main

import (
	"log/slog"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/gateway"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

func main() {
	p.InitLog("gateway")
	ctx, stop := p.Context()
	defer stop()
	g := &gateway.Gateway{RDB: p.Redis()}
	if err := p.Serve(ctx, p.Env("ADDR", ":8080"), p.Middleware("gateway", g.Handler(ctx))); err != nil {
		slog.Error("serve", "error", err.Error())
	}
}
