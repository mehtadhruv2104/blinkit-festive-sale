// Package catalog serves product listings from the Redis read model only, so it stays up when
// inventory or Postgres is slow.
package catalog

import (
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/events"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

type Product struct {
	ID        string `json:"product_id"`
	Available int    `json:"available"`
}

type entry struct {
	products []Product
	at       time.Time
}

type Catalog struct {
	RDB   *redis.Client
	TTL   time.Duration
	mu    sync.RWMutex
	cache map[string]entry
}

func (c *Catalog) Routes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/stores/{storeId}/products", c.products)
	return m
}

func (c *Catalog) products(w http.ResponseWriter, r *http.Request) {
	store := r.PathValue("storeId")
	c.mu.RLock()
	e, ok := c.cache[store]
	c.mu.RUnlock()
	stale := false
	if !ok || time.Since(e.at) > c.TTL {
		m, err := c.RDB.HGetAll(r.Context(), events.ReadModelKey(store)).Result()
		switch {
		case err != nil && ok:
			stale = true // serve the last good copy
		case err != nil:
			p.Error(w, 503, "catalog temporarily unavailable")
			return
		case len(m) == 0:
			p.Error(w, 404, "unknown store")
			return
		default:
			e = entry{products: make([]Product, 0, len(m)), at: time.Now()}
			for id, v := range m {
				n, _ := strconv.Atoi(v)
				e.products = append(e.products, Product{id, n})
			}
			sort.Slice(e.products, func(i, j int) bool { return e.products[i].ID < e.products[j].ID })
			c.mu.Lock()
			if c.cache == nil {
				c.cache = map[string]entry{}
			}
			c.cache[store] = e
			c.mu.Unlock()
		}
	}
	p.JSON(w, 200, map[string]any{"store_id": store, "products": e.products, "stale": stale})
}
