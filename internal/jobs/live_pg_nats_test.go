package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

func livePGDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ACBE_LIVE_PG_DSN"))
	if dsn == "" {
		t.Skip("ACBE_LIVE_PG_DSN not set; skipping live PostgreSQL integration test")
	}
	return dsn
}

func liveNATSURL(t *testing.T) string {
	t.Helper()
	u := strings.TrimSpace(os.Getenv("ACBE_LIVE_NATS_URL"))
	if u == "" {
		t.Skip("ACBE_LIVE_NATS_URL not set; skipping live NATS JetStream integration test")
	}
	return u
}

// TestLivePostgresJetStreamMaxDeliverRecovery verifies against a real PostgreSQL database and
// real NATS JetStream server that when a worker exhausts JetStream MaxDeliver before ClaimJob
// succeeds (e.g. during a transient DB outage), the stale-queued reconciliation sweeper detects
// the unclaimed queued job in PostgreSQL, enqueues a fresh outbox dispatch with a new Nats-Msg-Id,
// and delivers it to the worker so the job claims and completes cleanly.
func TestLivePostgresJetStreamMaxDeliverRecovery(t *testing.T) {
	dsn := livePGDSN(t)
	natsURL := liveNATSURL(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	repo, err := NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	suffix := NewLeaseToken()[:10]
	streamName := "ACBE_JOBS_TEST_" + strings.ToUpper(suffix)
	subjPrefix := "acbe.test." + suffix

	broker, err := queue.NewNATSBroker(queue.NATSConfig{
		URL:           natsURL,
		StreamName:    streamName,
		SubjectPrefix: subjPrefix,
		AckWait:       2 * time.Second,
		MaxDeliver:    2,
	})
	if err != nil {
		t.Fatalf("NewNATSBroker: %v", err)
	}
	defer broker.Close()

	if err := broker.EnsureStreams(ctx); err != nil {
		t.Fatalf("EnsureStreams: %v", err)
	}
	defer func() {
		if nc, err := nats.Connect(natsURL); err == nil {
			defer nc.Close()
			if js, err := jetstream.New(nc); err == nil {
				_ = js.DeleteStream(context.Background(), streamName)
			}
		}
	}()

	jobID := NewJobID()
	defer func() {
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE job_id = $1`, jobID)
	}()

	_, created, err := repo.CreateJob(ctx, &Job{
		JobID:       jobID,
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
		MaxAttempts: 3,
	})
	if err != nil || !created {
		t.Fatalf("CreateJob: created=%v err=%v", created, err)
	}

	reg := metrics.NewRegistry()
	sweeper := NewRecoverySweeper(repo, broker, reg, time.Second)
	sweeper.SetStaleQueuedAge(600 * time.Millisecond)

	// Step 1: Dispatch initial outbox entry -> JetStream ACKs publish and outbox row is deleted.
	dispatched, err := sweeper.DispatchOutboxOnce(ctx)
	if err != nil || dispatched != 1 {
		t.Fatalf("initial DispatchOutboxOnce: dispatched=%d err=%v", dispatched, err)
	}
	var outboxCnt int
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM job_dispatch_outbox WHERE job_id = $1`, jobID).Scan(&outboxCnt); err != nil || outboxCnt != 0 {
		t.Fatalf("expected 0 outbox rows after JetStream publish ACK, got count=%d err=%v", outboxCnt, err)
	}

	// Step 2: Run real JetStream pull consumer (MaxDeliver=2). Simulate transient PostgreSQL failure
	// on the first 2 deliveries so ClaimJob is never reached and JetStream exhausts MaxDeliver=2.
	var deliveries atomic.Int32
	exhaustedCh := make(chan struct{})
	completedCh := make(chan struct{})
	var dbOutage atomic.Bool
	dbOutage.Store(true)

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	subDone := make(chan error, 1)
	go func() {
		subDone <- broker.SubscribePool(subCtx, boards.PoolAVR, "test_worker_"+suffix, func(hctx context.Context, del queue.Delivery) error {
			if del.Message().JobID != jobID {
				_ = del.Ack()
				return nil
			}
			n := deliveries.Add(1)
			if dbOutage.Load() {
				_ = del.Nak(100 * time.Millisecond)
				if n == 2 {
					select {
					case <-exhaustedCh:
					default:
						close(exhaustedCh)
					}
				}
				return nil
			}
			claim, claimErr := repo.ClaimJob(hctx, jobID, "live-test-worker", 30*time.Second)
			if claimErr != nil {
				return claimErr
			}
			if _, compErr := repo.CompleteJob(hctx, jobID, "live-test-worker", claim.LeaseToken, CompletionResult{
				BuildHash:         strings.Repeat("a", 64),
				EnvironmentDigest: strings.Repeat("b", 64),
				ArtifactKey:       "artifacts/v3/aa/" + strings.Repeat("a", 64) + "/firmware.hex",
				FirmwareName:      "firmware.hex",
				FirmwareSize:      42,
				FirmwareSHA256:    strings.Repeat("c", 64),
				CompileMS:         123,
			}); compErr != nil {
				return compErr
			}
			_ = del.Ack()
			select {
			case <-completedCh:
			default:
				close(completedCh)
			}
			return nil
		})
	}()

	select {
	case <-exhaustedCh:
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for MaxDeliver=2 exhaustion; deliveries=%d", deliveries.Load())
	}

	// Confirm JetStream genuinely stopped redelivering (MaxDeliver=2 exhausted) while DB is still queued.
	time.Sleep(1200 * time.Millisecond)
	if got := deliveries.Load(); got != 2 {
		t.Fatalf("expected exactly 2 deliveries after MaxDeliver=2 exhaustion, got %d", got)
	}
	stuckJob, err := repo.GetJob(ctx, jobID)
	if err != nil || stuckJob.Status != StatusQueued || stuckJob.Attempt != 0 {
		t.Fatalf("expected job stuck in queued/attempt=0 before reconciliation, got %+v err=%v", stuckJob, err)
	}

	// Step 3: Transient DB outage resolves; RecoverySweeper reconciles the stale queued job and
	// publishes a fresh Nats-Msg-Id onto real JetStream -> worker claims & completes!
	dbOutage.Store(false)
	if _, err := sweeper.SweepOnce(ctx); err != nil {
		t.Fatalf("reconciliation SweepOnce: %v", err)
	}

	select {
	case <-completedCh:
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for reconciled job completion; deliveries=%d", deliveries.Load())
	}

	subCancel()
	<-subDone

	finalJob, err := repo.GetJob(ctx, jobID)
	if err != nil {
		t.Fatalf("GetJob final: %v", err)
	}
	if finalJob.Status != StatusSucceeded || finalJob.Attempt != 1 || finalJob.WorkerID != "live-test-worker" {
		t.Fatalf("unexpected final job state after MaxDeliver recovery: %+v", finalJob)
	}
	if got := deliveries.Load(); got != 3 {
		t.Fatalf("expected 3 total deliveries (2 exhausted + 1 reconciled), got %d", got)
	}
}

// TestLivePostgresConcurrentIdempotentCreateJob verifies atomic ON CONFLICT (idempotency_key) DO NOTHING
// under 24 concurrent PostgreSQL callers submitting the same Idempotency-Key simultaneously.
func TestLivePostgresConcurrentIdempotentCreateJob(t *testing.T) {
	dsn := livePGDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	repo, err := NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	idemKey := "live-idem-" + NewLeaseToken()[:12]
	const N = 24
	type result struct {
		jobID   string
		created bool
		err     error
	}
	results := make([]result, N)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			j, created, err := repo.CreateJob(ctx, &Job{
				JobID:          NewJobID(),
				IdempotencyKey: idemKey,
				BaseFQBN:       "arduino:avr:uno",
				FullFQBN:       "arduino:avr:uno",
				ArchPool:       boards.PoolAVR,
				SourceFiles:    map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
				MaxAttempts:    3,
			})
			if err != nil {
				results[idx] = result{err: err}
				return
			}
			results[idx] = result{jobID: j.JobID, created: created}
		}(i)
	}
	close(start)
	wg.Wait()

	var winnerID string
	createdCount := 0
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("goroutine %d failed: %v", i, r.err)
		}
		if winnerID == "" {
			winnerID = r.jobID
		} else if r.jobID != winnerID {
			t.Fatalf("divergent job_id: got %s want %s", r.jobID, winnerID)
		}
		if r.created {
			createdCount++
		}
	}
	defer func() {
		if winnerID != "" {
			_, _ = repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE job_id = $1`, winnerID)
		}
	}()
	if createdCount != 1 {
		t.Fatalf("expected exactly 1 creator out of %d concurrent callers, got %d", N, createdCount)
	}
}

// TestLivePostgresConditionalCacheInvalidation verifies InvalidateCacheEntryIfKey in PostgreSQL
// only deletes artifact_cache_index when BOTH build_hash and artifact_key match.
func TestLivePostgresConditionalCacheInvalidation(t *testing.T) {
	dsn := livePGDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repo, err := NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	sum := sha256.Sum256([]byte("live-cache-test-" + NewLeaseToken()))
	bh := hex.EncodeToString(sum[:])
	defer func() {
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM artifact_cache_index WHERE build_hash = $1`, bh)
	}()

	staleKey := fmt.Sprintf("artifacts/v3/%s/%s/firmware.hex", bh[:2], bh)
	healedKey := fmt.Sprintf("artifacts/v3/%s/%s/firmware-healed.hex", bh[:2], bh)
	if err := repo.PutCacheEntry(ctx, &ArtifactCacheEntry{
		BuildHash:         bh,
		BaseFQBN:          "arduino:avr:uno",
		FullFQBN:          "arduino:avr:uno",
		ArchPool:          boards.PoolAVR,
		EnvironmentDigest: strings.Repeat("d", 64),
		ArtifactKey:       healedKey,
		FirmwareName:      "firmware.hex",
		FirmwareSize:      100,
		FirmwareSHA256:    strings.Repeat("e", 64),
	}); err != nil {
		t.Fatalf("PutCacheEntry: %v", err)
	}

	deleted, err := repo.InvalidateCacheEntryIfKey(ctx, bh, staleKey)
	if err != nil || deleted {
		t.Fatalf("stale key invalidation must be a no-op, got deleted=%v err=%v", deleted, err)
	}
	got, err := repo.LookupCache(ctx, bh)
	if err != nil || got.ArtifactKey != healedKey {
		t.Fatalf("healed entry should remain intact, got %+v err=%v", got, err)
	}

	deleted, err = repo.InvalidateCacheEntryIfKey(ctx, bh, healedKey)
	if err != nil || !deleted {
		t.Fatalf("matching key invalidation should delete row, got deleted=%v err=%v", deleted, err)
	}
	if _, err := repo.LookupCache(ctx, bh); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after matching invalidation, got %v", err)
	}
}
