package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Start with a valid lease, then hold a lock (without updating the tuple)
// until after expiry. A predicate evaluated before locking would allow a write.
func TestLivePostgresLeaseExpiresWhileWaitingForLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, livePGDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	id := NewJobID()
	const board = "arduino:avr:uno"
	_, _, err = repo.CreateJob(ctx, &Job{JobID: id, OwnerID: "lock-test", BaseFQBN: board, FullFQBN: board, ArchPool: boards.PoolAVR, SourceFiles: map[string]string{"sketch.ino": "void loop(){}"}})
	if err != nil {
		t.Fatal(err)
	}
	defer repo.pool.Exec(context.Background(), "DELETE FROM build_jobs WHERE job_id=$1", id)
	const w = "lock-worker"
	claim, err := repo.ClaimJob(ctx, id, w, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var live bool
	if err := tx.QueryRow(ctx, "SELECT lease_expires_at > clock_timestamp() FROM build_jobs WHERE job_id=$1 FOR UPDATE", id).Scan(&live); err != nil || !live {
		t.Fatal("need live lease", err)
	}
	tok := claim.LeaseToken
	writes := map[string]func() error{
		"renew":    func() error { _, e := repo.RenewLease(ctx, id, w, tok, time.Minute); return e },
		"complete": func() error { _, e := repo.CompleteJob(ctx, id, w, tok, CompletionResult{}); return e },
		"fail":     func() error { _, e := repo.FailJob(ctx, id, w, tok, FailureResult{Retryable: true}); return e },
		"log":      func() error { _, e := repo.AppendEvent(ctx, claim, "log", nil); return e },
	}
	type result struct {
		name string
		err  error
	}
	results := make(chan result, len(writes))
	for name, write := range writes {
		go func() { results <- result{name, write()} }()
	}
	if _, err := tx.Exec(ctx, "SELECT pg_sleep(1.15)"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range writes {
		r := <-results
		if !errors.Is(r.err, ErrLeaseMismatch) {
			t.Errorf("%s crossed expiry: %v", r.name, r.err)
		}
	}
	j, err := repo.GetJob(ctx, id)
	if err != nil || j.Status != StatusRunning || j.Attempt != 1 {
		t.Fatal("job changed", err)
	}
	events, err := repo.ListEvents(ctx, id, 0)
	if err != nil || len(events) != 2 {
		t.Fatal("unexpected events", err)
	}
}
