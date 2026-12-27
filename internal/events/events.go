// Package events relays the outboxes to a Redis Stream and runs idempotent consumers.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

const (
	Stream     = "events"
	DeadLetter = "events:dlq"
	maxTries   = 5
)

type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Key       string          `json:"key"`
	RequestID string          `json:"request_id"`
	At        time.Time       `json:"occurred_at"`
	Data      json.RawMessage `json:"data"`
}

// Relay publishes pending outbox rows in id order. A transaction-scoped advisory lock keeps a single
// publisher per outbox, which preserves per-key order. A crash re-publishes: delivery is at least once.
func Relay(ctx context.Context, db *pgxpool.Pool, rdb *redis.Client, schema string) (int, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var leader bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, "relay:"+schema).Scan(&leader); err != nil || !leader {
		return 0, err
	}
	table := pgx.Identifier{schema, "outbox"}.Sanitize()
	rows, err := tx.Query(ctx, `SELECT id, type, key, payload, request_id, created_at FROM `+table+
		` WHERE published_at IS NULL ORDER BY id LIMIT 500`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	pipe := rdb.Pipeline()
	for rows.Next() {
		var id int64
		var e Event
		if err := rows.Scan(&id, &e.Type, &e.Key, &e.Data, &e.RequestID, &e.At); err != nil {
			rows.Close()
			return 0, err
		}
		e.ID = schema + "-" + strconv.FormatInt(id, 10)
		b, err := json.Marshal(e)
		if err != nil {
			rows.Close()
			return 0, err
		}
		pipe.XAdd(ctx, &redis.XAddArgs{Stream: Stream, MaxLen: 1_000_000, Approx: true, Values: map[string]any{"event": b}})
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE `+table+` SET published_at = now() WHERE id = ANY($1)`, ids); err != nil {
		return 0, err
	}
	return len(ids), tx.Commit(ctx)
}

type Handler func(ctx context.Context, e Event) error

// Consume reads one group in order. Unacknowledged messages (failure or crash) are retried,
// and moved to the dead-letter stream after maxTries deliveries.
func Consume(ctx context.Context, rdb *redis.Client, group, consumer string, h Handler) {
	for ctx.Err() == nil {
		err := rdb.XGroupCreateMkStream(ctx, Stream, group, "0").Err()
		if err == nil || strings.HasPrefix(err.Error(), "BUSYGROUP") {
			break
		}
		time.Sleep(time.Second)
	}
	handle := func(m redis.XMessage) {
		var e Event
		raw, _ := m.Values["event"].(string)
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			slog.Error("unreadable event", "group", group, "error", err.Error())
		} else if err := h(ctx, e); err != nil {
			slog.Error("consume failed", "group", group, "event_id", e.ID, "request_id", e.RequestID, "error", err.Error())
			return // stays pending and is retried
		}
		rdb.XAck(ctx, Stream, group, m.ID)
		p.Inc(`events_consumed_total{group="` + group + `"}`)
	}
	lastClaim := time.Now()
	for ctx.Err() == nil {
		if time.Since(lastClaim) > 2*time.Second {
			lastClaim = time.Now()
			retry(ctx, rdb, group, consumer, handle)
		}
		res, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{Group: group, Consumer: consumer,
			Streams: []string{Stream, ">"}, Count: 500, Block: time.Second}).Result()
		if err != nil {
			if !errors.Is(err, redis.Nil) && ctx.Err() == nil {
				slog.Warn("stream read", "group", group, "error", err.Error())
				time.Sleep(time.Second)
				rdb.XGroupCreateMkStream(ctx, Stream, group, "0")
			}
			continue
		}
		for _, s := range res {
			for _, m := range s.Messages {
				handle(m)
			}
		}
	}
}

// retry reclaims messages left pending, including by a consumer that was killed mid-flow.
func retry(ctx context.Context, rdb *redis.Client, group, consumer string, handle func(redis.XMessage)) {
	pending, err := rdb.XPendingExt(ctx, &redis.XPendingExtArgs{Stream: Stream, Group: group,
		Idle: 3 * time.Second, Start: "-", End: "+", Count: 100}).Result()
	if err != nil {
		return
	}
	for _, pm := range pending {
		msgs, err := rdb.XClaim(ctx, &redis.XClaimArgs{Stream: Stream, Group: group, Consumer: consumer,
			MinIdle: 3 * time.Second, Messages: []string{pm.ID}}).Result()
		if err != nil || len(msgs) == 0 {
			continue
		}
		if pm.RetryCount >= maxTries {
			rdb.XAdd(ctx, &redis.XAddArgs{Stream: DeadLetter, Values: map[string]any{
				"event": msgs[0].Values["event"], "group": group}})
			rdb.XAck(ctx, Stream, group, pm.ID)
			p.Inc(`events_dead_lettered_total`)
			continue
		}
		handle(msgs[0])
	}
}
