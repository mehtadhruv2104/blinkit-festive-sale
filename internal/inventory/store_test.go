package inventory

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

// These run against a real Postgres: TEST_DATABASE_URL=... go test ./...
func testStore(t *testing.T) *Store {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	t.Setenv("DATABASE_URL", url)
	db, err := p.Postgres(context.Background(), Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return &Store{DB: db}
}

// Goes straight to Postgres, bypassing the Redis gate, to prove the database alone prevents oversell.
func TestNoOversellUnderConcurrency(t *testing.T) {
	s, ctx := testStore(t), context.Background()
	it := Item{"test-store", p.NewID("prod")}
	if err := s.Reset(ctx, it, 5); err != nil {
		t.Fatal(err)
	}
	var ok, soldOut atomic.Int32
	var wg sync.WaitGroup
	for range 500 {
		wg.Go(func() {
			r := Reservation{ID: p.NewID("res"), Store: it.Store, Product: it.Product, Qty: 1}
			switch err := s.Reserve(ctx, &r, "u", time.Minute, ""); {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrSoldOut):
				soldOut.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	a, err := s.Audit(ctx, it)
	if err != nil {
		t.Fatal(err)
	}
	if ok.Load() != 5 || soldOut.Load() != 495 || a.Available != 0 || a.Held != 5 || a.Oversell != 0 {
		t.Fatalf("ok=%d soldOut=%d audit=%+v", ok.Load(), soldOut.Load(), a)
	}
}

func TestExpiryReturnsStockOnceAndLatePaymentCannotOversell(t *testing.T) {
	s, ctx := testStore(t), context.Background()
	it := Item{"test-store", p.NewID("prod")}
	if err := s.Reset(ctx, it, 1); err != nil {
		t.Fatal(err)
	}
	a := Reservation{ID: p.NewID("res"), Store: it.Store, Product: it.Product, Qty: 1}
	if err := s.Reserve(ctx, &a, "a", -time.Second, ""); err != nil {
		t.Fatal(err)
	}
	for range 3 { // expiring repeatedly must return the unit only once
		if _, _, err := s.Expire(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	b := Reservation{ID: p.NewID("res"), Store: it.Store, Product: it.Product, Qty: 1}
	if err := s.Reserve(ctx, &b, "b", time.Minute, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(ctx, a.ID, ""); !errors.Is(err, ErrSoldOut) {
		t.Fatalf("late payment should be refused, got %v", err)
	}
	for range 2 {
		if err := s.Confirm(ctx, b.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	au, _ := s.Audit(ctx, it)
	if au.Available != 0 || au.Confirmed != 1 || au.Oversell != 0 {
		t.Fatalf("audit=%+v", au)
	}
}
