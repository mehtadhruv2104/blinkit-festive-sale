// Package platform holds the plumbing shared by every service.
package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func Env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func EnvInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func EnvFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

func EnvDuration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func NewID(prefix string) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(b)
}

// Context is cancelled on SIGINT or SIGTERM.
func Context() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// InitLog writes JSON logs to stdout and, when LOG_DIR is set, to a file that the ops server reads.
func InitLog(service string) {
	var w io.Writer = os.Stdout
	if dir := os.Getenv("LOG_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			f, err := os.OpenFile(filepath.Join(dir, service+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				w = io.MultiWriter(os.Stdout, f)
			}
		}
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(w, nil)).With("service", service))
}

// Postgres connects and applies the service's schema. The advisory lock stops two replicas migrating at once.
func Postgres(ctx context.Context, schema string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(Env("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/blinkit?sslmode=disable"))
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = int32(EnvInt("DB_MAX_CONNS", 40))
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		if err = migrate(ctx, pool, schema); err == nil {
			return pool, nil
		}
		if i == 30 {
			return nil, err
		}
		slog.Warn("waiting for postgres", "error", err.Error())
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func migrate(ctx context.Context, pool *pgxpool.Pool, schema string) error {
	if schema == "" {
		return pool.Ping(ctx)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(4242)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, schema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Redis uses REDIS_URL (with password) when set, as managed hosts provide, else REDIS_ADDR.
func Redis() *redis.Client {
	opts := &redis.Options{Addr: Env("REDIS_ADDR", "localhost:6379")}
	if u := os.Getenv("REDIS_URL"); u != "" {
		parsed, err := redis.ParseURL(u)
		if err != nil {
			slog.Error("invalid REDIS_URL") // the URL holds a password, so it is not logged
			os.Exit(1)
		}
		opts = parsed
	}
	opts.PoolSize = EnvInt("REDIS_POOL", 100)
	return redis.NewClient(opts)
}
