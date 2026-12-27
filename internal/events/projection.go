package events

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Stock events carry absolute values, so applying one is naturally idempotent: an older or
// repeated version is ignored.
var project = redis.NewScript(`
local cur = tonumber(redis.call('HGET', KEYS[2], ARGV[1]) or '0')
if tonumber(ARGV[3]) <= cur then return 0 end
redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1`)

func ReadModelKey(store string) string   { return "rm:{" + store + "}" }
func readVersionKey(store string) string { return "rmv:{" + store + "}" }

func Project(rdb *redis.Client) Handler {
	return func(ctx context.Context, e Event) error {
		if !strings.HasPrefix(e.Type, "stock.") {
			return nil
		}
		var d struct {
			Store     string `json:"store_id"`
			Product   string `json:"product_id"`
			Available int    `json:"available"`
			Version   int64  `json:"version"`
		}
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		return project.Run(ctx, rdb, []string{ReadModelKey(d.Store), readVersionKey(d.Store)},
			d.Product, d.Available, d.Version).Err()
	}
}

// Rebuild drops the read model and replays it from the durable event log in Postgres.
func Rebuild(ctx context.Context, db *pgxpool.Pool, rdb *redis.Client) (int, error) {
	for _, pattern := range []string{"rm:*", "rmv:*"} {
		it := rdb.Scan(ctx, 0, pattern, 1000).Iterator()
		for it.Next(ctx) {
			rdb.Del(ctx, it.Val())
		}
		if err := it.Err(); err != nil {
			return 0, err
		}
	}
	rows, err := db.Query(ctx, `SELECT type, payload FROM inventory.outbox ORDER BY id`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	apply, n := Project(rdb), 0
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Type, &e.Data); err != nil {
			return n, err
		}
		if err := apply(ctx, e); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// ReplayDeadLetters puts dead-lettered events back on the stream. Consumers are idempotent.
func ReplayDeadLetters(ctx context.Context, rdb *redis.Client) (int, error) {
	msgs, err := rdb.XRange(ctx, DeadLetter, "-", "+").Result()
	if err != nil {
		return 0, err
	}
	for i, m := range msgs {
		if err := rdb.XAdd(ctx, &redis.XAddArgs{Stream: Stream, Values: map[string]any{"event": m.Values["event"]}}).Err(); err != nil {
			return i, err
		}
		rdb.XDel(ctx, DeadLetter, m.ID)
	}
	return len(msgs), nil
}
