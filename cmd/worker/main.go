// The worker relays outboxes and runs consumers. "worker rebuild" and "worker replay-dlq" are tools.
package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/events"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

func main() {
	p.InitLog("worker")
	ctx, stop := p.Context()
	defer stop()
	db, err := p.Postgres(ctx, events.Schema)
	if err != nil {
		slog.Error("postgres", "error", err.Error())
		os.Exit(1)
	}
	rdb := p.Redis()

	if len(os.Args) > 1 {
		var n int
		switch os.Args[1] {
		case "rebuild":
			n, err = events.Rebuild(ctx, db, rdb)
		case "replay-dlq":
			n, err = events.ReplayDeadLetters(ctx, rdb)
		default:
			err = fmt.Errorf("unknown command %q", os.Args[1])
		}
		if err != nil {
			slog.Error("tool failed", "error", err.Error())
			os.Exit(1)
		}
		fmt.Printf("%s: %d events\n", os.Args[1], n)
		return
	}

	for _, schema := range []string{"inventory", "checkout"} {
		go func() {
			for ctx.Err() == nil {
				n, err := events.Relay(ctx, db, rdb, schema)
				if err != nil && ctx.Err() == nil {
					slog.Warn("relay", "outbox", schema, "error", err.Error())
				}
				if n == 0 {
					time.Sleep(100 * time.Millisecond)
				}
			}
		}()
	}
	go events.Consume(ctx, rdb, "projector", "c1", events.Project(rdb))
	go events.Consume(ctx, rdb, "notifier", "c1", events.Notify(db))
	if err := p.Serve(ctx, p.Env("ADDR", ":8084"), p.Middleware("worker", http.NotFoundHandler())); err != nil {
		slog.Error("serve", "error", err.Error())
	}
}
