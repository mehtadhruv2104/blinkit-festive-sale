package main

import (
	"log/slog"
	"os"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/checkout"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

func main() {
	p.InitLog("checkout")
	ctx, stop := p.Context()
	defer stop()
	db, err := p.Postgres(ctx, checkout.Schema)
	if err != nil {
		slog.Error("postgres", "error", err.Error())
		os.Exit(1)
	}
	svc := checkout.New(db)
	go svc.Run(ctx)
	if err := p.Serve(ctx, p.Env("ADDR", ":8083"), p.Middleware("checkout", svc.Routes())); err != nil {
		slog.Error("serve", "error", err.Error())
	}
}
