package inventory

import (
	"context"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// The gate is a disposable copy of "available". If it is wrong, a buyer may be turned away or
// reach Postgres needlessly, but nothing can be oversold.
var take = redis.NewScript(`
local v = redis.call('GET', KEYS[1])
if not v then return -2 end
if tonumber(v) < tonumber(ARGV[1]) then return -1 end
return redis.call('DECRBY', KEYS[1], ARGV[1])`)

var put = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then return redis.call('INCRBY', KEYS[1], ARGV[1]) end
return 0`)

type Gate struct {
	RDB   *redis.Client
	Store *Store
}

func gateKey(it Item) string { return "gate:{" + it.Store + ":" + it.Product + "}" }

// Take returns ErrSoldOut without touching Postgres. It fails open if Redis is down.
func (g *Gate) Take(ctx context.Context, it Item, qty int) error {
	for range 2 {
		n, err := take.Run(ctx, g.RDB, []string{gateKey(it)}, qty).Int()
		if err != nil {
			return nil
		}
		switch n {
		case -1:
			return ErrSoldOut
		case -2:
			avail, err := g.Store.Available(ctx, it)
			if err != nil {
				return err
			}
			g.RDB.SetNX(ctx, gateKey(it), avail, 0)
		default:
			return nil
		}
	}
	return nil
}

func (g *Gate) Put(ctx context.Context, it Item, qty int) {
	if qty > 0 {
		put.Run(ctx, g.RDB, []string{gateKey(it)}, qty)
	}
}

func (g *Gate) Set(ctx context.Context, it Item, n int) { g.RDB.Set(ctx, gateKey(it), n, 0) }

// Reconcile repairs drift left by crashes by copying Postgres over the gate.
func (g *Gate) Reconcile(ctx context.Context) error {
	rows, err := g.Store.DB.Query(ctx, `SELECT store_id, product_id, available FROM inventory.stock`)
	if err != nil {
		return err
	}
	defer rows.Close()
	p := g.RDB.Pipeline()
	for rows.Next() {
		var it Item
		var n int
		if err := rows.Scan(&it.Store, &it.Product, &n); err != nil {
			return err
		}
		p.Set(ctx, gateKey(it), n, 0)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = p.Exec(ctx)
	return err
}

// limiter bounds how many requests may queue on one hot row; the rest are shed with 429.
type limiter struct {
	m    sync.Map
	size int
	wait time.Duration
}

func (l *limiter) acquire(ctx context.Context, it Item) (func(), bool) {
	v, _ := l.m.LoadOrStore(it, make(chan struct{}, l.size))
	c := v.(chan struct{})
	select {
	case c <- struct{}{}:
		return func() { <-c }, true
	default:
	}
	t := time.NewTimer(l.wait)
	defer t.Stop()
	select {
	case c <- struct{}{}:
		return func() { <-c }, true
	case <-t.C:
	case <-ctx.Done():
	}
	return nil, false
}
