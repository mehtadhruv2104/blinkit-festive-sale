package gateway

import (
	"context"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

// Waiting room for flash items. Buyers who join before the sale opens are shuffled; later ones are
// first come, first served. A fixed number are admitted each tick.
const flashKey = "flash:items" // hash: "store:product" -> opening time (unix ms)

func (g *Gateway) refreshFlash(ctx context.Context) {
	m, err := g.RDB.HGetAll(ctx, flashKey).Result()
	if err != nil {
		return
	}
	out := make(map[string]int64, len(m))
	for k, v := range m {
		out[k], _ = strconv.ParseInt(v, 10, 64)
	}
	g.flash.Store(&out)
}

func (g *Gateway) flashOpensAt(item string) (int64, bool) {
	m := g.flash.Load()
	if m == nil {
		return 0, false
	}
	at, ok := (*m)[item]
	return at, ok
}

// join returns whether the user is admitted, and otherwise their 1-based place in line.
func (g *Gateway) join(ctx context.Context, item, user string, opensAt int64) (bool, int64, error) {
	admitted, err := g.RDB.Exists(ctx, "admit:"+item+":"+user).Result()
	if err != nil || admitted == 1 {
		return admitted == 1, 0, err
	}
	score := rand.Float64()
	if now := time.Now().UnixMilli(); now >= opensAt {
		score = float64(now)
	}
	if err := g.RDB.ZAddNX(ctx, "queue:"+item, redis.Z{Score: score, Member: user}).Err(); err != nil {
		return false, 0, err
	}
	rank, err := g.RDB.ZRank(ctx, "queue:"+item, user).Result()
	return false, rank + 1, err
}

var admit = redis.NewScript(`
if not redis.call('SET', KEYS[2], '1', 'PX', ARGV[3], 'NX') then return 0 end
local users = redis.call('ZPOPMIN', KEYS[1], ARGV[1])
for i = 1, #users, 2 do redis.call('SET', ARGV[4] .. users[i], '1', 'EX', ARGV[2]) end
return #users / 2`)

// admitLoop lets each flash item's queue through at ADMIT_PER_SEC, however many replicas run.
func (g *Gateway) admitLoop(ctx context.Context) {
	const tick = 200 * time.Millisecond
	perTick := max(1, p.EnvInt("ADMIT_PER_SEC", 500)/5)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.refreshFlash(ctx)
			m := g.flash.Load()
			if m == nil {
				continue
			}
			for item, opensAt := range *m {
				if time.Now().UnixMilli() >= opensAt {
					admit.Run(ctx, g.RDB, []string{"queue:" + item, "admit-lock:" + item},
						perTick, 60, tick.Milliseconds()-20, "admit:"+item+":")
				}
			}
		}
	}
}

type itemRequest struct {
	Store   p.ID `json:"store_id"`
	Product p.ID `json:"product_id"`
}

func (i itemRequest) key() string { return string(i.Store) + ":" + string(i.Product) }

func (g *Gateway) joinQueue(w http.ResponseWriter, r *http.Request) {
	user, ok := p.User(r)
	if !ok {
		p.Error(w, 401, "missing or invalid token")
		return
	}
	var in itemRequest
	if p.Decode(r, &in) != nil || in.Store == "" || in.Product == "" {
		p.Error(w, 400, "store_id and product_id are required")
		return
	}
	opensAt, flash := g.flashOpensAt(in.key())
	if !flash {
		p.JSON(w, 200, map[string]any{"admitted": true})
		return
	}
	admitted, pos, err := g.join(r.Context(), in.key(), user, opensAt)
	if err != nil {
		p.Error(w, 503, "queue unavailable")
		return
	}
	p.JSON(w, 200, map[string]any{"admitted": admitted, "position": pos, "opens_at": time.UnixMilli(opensAt).UTC()})
}

// setFlash turns the waiting room on or off for one item.
func (g *Gateway) setFlash(w http.ResponseWriter, r *http.Request) {
	if !g.isAdmin(r) {
		p.Error(w, 403, "forbidden")
		return
	}
	var in struct {
		itemRequest
		Enabled bool `json:"enabled"`
		OpenIn  int  `json:"open_in_seconds"`
	}
	if p.Decode(r, &in) != nil || in.Store == "" || in.Product == "" || strings.Contains(string(in.Store), ":") {
		p.Error(w, 400, "store_id and product_id are required")
		return
	}
	var err error
	if in.Enabled {
		err = g.RDB.HSet(r.Context(), flashKey, in.key(), time.Now().Add(time.Duration(in.OpenIn)*time.Second).UnixMilli()).Err()
	} else {
		err = g.RDB.HDel(r.Context(), flashKey, in.key()).Err()
		g.RDB.Del(r.Context(), "queue:"+in.key())
	}
	if err != nil {
		p.Error(w, 503, "unavailable")
		return
	}
	g.refreshFlash(r.Context())
	p.JSON(w, 200, map[string]any{"item": in.key(), "enabled": in.Enabled})
}
