package main

import (
	"log/slog"
	"os"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/inventory"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

func main() {
	p.InitLog("inventory")
	ctx, stop := p.Context()
	defer stop()
	db, err := p.Postgres(ctx, inventory.Schema)
	if err != nil {
		slog.Error("postgres", "error", err.Error())
		os.Exit(1)
	}
	store := &inventory.Store{DB: db}
	if err := store.Seed(ctx, p.EnvInt("SEED_STORES", 500), p.EnvInt("SEED_PRODUCTS", 20), p.EnvInt("SEED_UNITS", 5)); err != nil {
		slog.Error("seed", "error", err.Error())
		os.Exit(1)
	}
	svc := inventory.New(store, &inventory.Gate{RDB: p.Redis(), Store: store})
	go svc.Run(ctx)
	if err := p.Serve(ctx, p.Env("ADDR", ":8082"), p.Middleware("inventory", svc.Routes())); err != nil {
		slog.Error("serve", "error", err.Error())
	}
}
