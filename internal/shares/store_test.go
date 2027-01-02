package shares

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLivePostgresProjectShares(t *testing.T) {
	dsn := os.Getenv("ACBE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("share_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns = 6
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store, err := New(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	item := Snapshot{ID: "first", OwnerHash: []byte("browser"), NetworkHash: []byte("ip"), RevokeHash: []byte("manage"), Days: 5, Compressed: []byte("data")}
	for _, days := range []int{5, 10, 30} {
		s := item
		s.ID, s.Days = fmt.Sprint(days), days
		if _, err := store.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		var seconds int
		if err := pool.QueryRow(ctx, "SELECT extract(epoch from expires_at-created_at)::int FROM project_shares WHERE id=$1", s.ID).Scan(&seconds); err != nil || seconds != days*86400 {
			t.Fatalf("lifetime: %v %v", seconds, err)
		}
	}
	if ok, err := store.Revoke(ctx, "5", []byte("wrong")); ok || err != nil {
		t.Fatal("non-owner revoked a snapshot", err)
	}
	if data, err := store.Open(ctx, "5"); string(data) != "data" || err != nil {
		t.Fatal("snapshot missing", err)
	}
	if ok, err := store.Revoke(ctx, "5", item.RevokeHash); !ok || err != nil {
		t.Fatal("revoke failed", err)
	}
	if data, err := store.Open(ctx, "5"); data != nil || err != nil {
		t.Fatal("revoked snapshot is still readable", err)
	}
	// Even simultaneous requests with a fresh cookie cannot overrun the IP quota.
	race := func(newCookies bool, want int) {
		t.Helper()
		done := make(chan error, 14)
		for i := 0; i < cap(done); i++ {
			s := item
			s.ID = fmt.Sprintf("race-%t-%d", newCookies, i)
			if newCookies {
				s.OwnerHash = []byte(s.ID)
			}
			go func() { _, err := store.Create(ctx, s); done <- err }()
		}
		n := 0
		for i := 0; i < cap(done); i++ {
			if err := <-done; err == nil {
				n++
			} else if !errors.Is(err, ErrQuota) {
				t.Error(err)
			}
		}
		if n != want {
			t.Fatalf("accepted %d; expected %d", n, want)
		}
	}
	race(false, 2)
	race(true, 5)
	if _, err := pool.Exec(ctx, `UPDATE project_shares SET created_at=created_at-interval '31 days',
		expires_at=expires_at-interval '31 days' WHERE id IN ('30','5')`); err != nil {
		t.Fatal(err)
	}
	if data, err := store.Open(ctx, "30"); err != nil || data != nil {
		t.Fatal("expiry must apply before cleanup", err)
	}
	if err := store.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM project_shares").Scan(&n); err != nil || n != 8 {
		t.Fatalf("cleanup left %d: %v", n, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO project_shares
		SELECT 'old-'||n, 'a','b','c', now()-interval '48 hours', now()+interval '72 hours', 'x'
		FROM generate_series(1,4992) n`); err != nil {
		t.Fatal(err)
	}
	item.NetworkHash = []byte("another")
	if _, err := store.Create(ctx, item); !errors.Is(err, ErrFull) {
		t.Fatal("expected global capacity rejection", err)
	}
}
