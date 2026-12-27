package inventory

import (
	"math"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

type Suggestion struct {
	Product      string  `json:"product_id"`
	Available    int     `json:"available"`
	Sold         int     `json:"sold_in_window"`
	PerMinute    float64 `json:"units_per_minute"`
	SuggestedQty int     `json:"suggested_restock"`
}

// restock suggests enough units to cover the next hour at the recent confirmed sales velocity.
func (s *Service) restock(w http.ResponseWriter, r *http.Request) {
	window, err := strconv.Atoi(r.URL.Query().Get("window_minutes"))
	if err != nil || window < 1 || window > 1440 {
		window = 15
	}
	rows, err := s.Store.DB.Query(r.Context(), `
SELECT t.product_id, t.available, coalesce(sum(r.qty), 0)::int
FROM inventory.stock t
LEFT JOIN inventory.reservations r ON r.store_id = t.store_id AND r.product_id = t.product_id
     AND r.status = 'CONFIRMED' AND r.created_at > now() - make_interval(mins => $2)
WHERE t.store_id = $1 GROUP BY t.product_id, t.available ORDER BY 3 DESC, 1`, r.PathValue("storeId"), window)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Suggestion, error) {
		var g Suggestion
		err := row.Scan(&g.Product, &g.Available, &g.Sold)
		g.PerMinute = float64(g.Sold) / float64(window)
		g.SuggestedQty = max(0, int(math.Ceil(g.PerMinute*60))-g.Available)
		return g, err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.JSON(w, 200, map[string]any{"store_id": r.PathValue("storeId"), "window_minutes": window, "suggestions": list})
}
