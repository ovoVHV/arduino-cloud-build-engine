package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "acbe_test_") {
		t.Fatal("job integration requires a dedicated acbe_test_* database")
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

func TestLivePostgresCompletedCore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, livePGDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	for _, requested := range []string{"", "4.0.0"} {
		id := NewJobID()
		const board = "esp32:esp32:esp32s3"
		_, _, err := repo.CreateJob(ctx, &Job{JobID: id, CoreVersion: requested, BaseFQBN: board, FullFQBN: board,
			ArchPool: boards.PoolESP32Xtensa, SourceFiles: map[string]string{"sketch.ino": "void loop(){}"}})
		if err != nil {
			t.Fatal(err)
		}
		defer repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE job_id=$1`, id)
		claim, err := repo.ClaimJob(ctx, id, "core", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if requested != "" {
			if _, err := repo.CompleteJob(ctx, id, "core", claim.LeaseToken, CompletionResult{CoreVersion: "3.3.13"}); !errors.Is(err, ErrLeaseMismatch) {
				t.Fatalf("unexpected core mismatch result: %v", err)
			}
		}
		done, err := repo.CompleteJob(ctx, id, "core", claim.LeaseToken, CompletionResult{CoreVersion: "4.0.0"})
		if err != nil || done.CoreVersion != "4.0.0" {
			t.Fatalf("actual core not persisted: %+v %v", done, err)
		}
		var core string
		err = repo.pool.QueryRow(ctx, `SELECT payload->>'core_version' FROM build_job_events WHERE job_id=$1 AND event_type='succeeded'`, id).Scan(&core)
		if err != nil || core != done.CoreVersion {
			t.Fatalf("incorrect SSE core: %q %v", core, err)
		}
	}
}

func TestLivePostgresJobMetadata(t *testing.T) {
	dsn := livePGDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	id := NewJobID()
	const board = "arduino:avr:uno"
	input := &Job{
		JobID: id, OwnerID: "metadata-test", BaseFQBN: board, FullFQBN: board, ArchPool: boards.PoolAVR,
		IdempotencyKey: id,
		SourceFiles:    map[string]string{"sketch.ino": strings.Repeat("// source\n", 10000)},
	}
	created, fresh, err := repo.CreateJob(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE job_id = $1`, id)
	input.SourceFiles["sketch.ino"] = "changed after create"
	full, err := repo.GetJob(ctx, id)
	if err != nil || !fresh || len(full.SourceFiles) == 0 || !reflect.DeepEqual(created, full) {
		t.Fatalf("created job must match the stored source snapshot: %v", err)
	}
	retry, fresh, err := repo.CreateJob(ctx, input)
	if err != nil || fresh || !reflect.DeepEqual(retry, full) {
		t.Fatalf("retry must return the original source: %v", err)
	}
	claim, err := repo.ClaimJob(ctx, id, "metadata", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	full = claim.Job
	if _, err := repo.AppendEvent(ctx, claim, "log", map[string]any{"line": strings.Repeat("x", 16384)}); err != nil {
		t.Fatal(err)
	}
	events, err := repo.ListEvents(ctx, id, 0)
	if err != nil || len(events) != 3 || len(events[2].Payload) < 16384 {
		t.Fatalf("expected full queued and log events: %v", err)
	}
	headers, err := repo.ListEventHeaders(ctx, id, events[1].Seq)
	want := JobEvent{Seq: events[2].Seq, JobID: id, EventType: "log"}
	if err != nil || !reflect.DeepEqual(headers, []JobEvent{want}) {
		t.Fatalf("expected only the log event header after cursor: %v", err)
	}
	full.SourceFiles = nil
	meta, err := repo.GetJobMetadata(ctx, id)
	if err != nil || !reflect.DeepEqual(meta, full) {
		t.Fatalf("metadata must omit only source files: %v", err)
	}
	if _, err := repo.pool.Exec(ctx, "UPDATE build_jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE job_id=$1", id); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RenewLease(ctx, id, "metadata", claim.LeaseToken, time.Minute); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("expired renewal", err)
	}
	if _, err := repo.CompleteJob(ctx, id, "metadata", claim.LeaseToken, CompletionResult{}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("expired completion", err)
	}
	if _, err := repo.FailJob(ctx, id, "metadata", claim.LeaseToken, FailureResult{}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("expired failure", err)
	}
	if _, err := repo.AppendEvent(ctx, claim, "log", nil); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("expired event", err)
	}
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
	read, release, err := broker.BindRoute(subCtx, queue.Route{Pool: boards.PoolAVR, Board: "arduino:avr:uno"})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	go func() {
		subDone <- read(subCtx, func(hctx context.Context, del queue.Delivery) error {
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

func TestLivePostgresConcurrentAdmissionLimits(t *testing.T) {
	dsn := livePGDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	repo, err := NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	const (
		concurrency = 24
		capacity    = 3
	)
	ownerPrefix := "live-admission-" + NewLeaseToken()[:12]
	defer func() {
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE owner_id LIKE $1`, ownerPrefix+"%")
	}()

	t.Run("per_owner_cap", func(t *testing.T) {
		ownerID := ownerPrefix + "-shared"
		start := make(chan struct{})
		errs := make([]error, concurrency)
		created := make([]bool, concurrency)
		var wg sync.WaitGroup
		for i := range concurrency {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, created[i], errs[i] = repo.CreateJobWithLimits(ctx, &Job{
					JobID:       NewJobID(),
					OwnerID:     ownerID,
					BaseFQBN:    "arduino:avr:uno",
					FullFQBN:    "arduino:avr:uno",
					ArchPool:    boards.PoolAVR,
					SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
					MaxAttempts: 3,
				}, CreateLimits{MaxActivePerOwner: capacity})
			}(i)
		}
		close(start)
		wg.Wait()

		accepted, limited := 0, 0
		for i, err := range errs {
			switch {
			case err == nil && created[i]:
				accepted++
			case errors.Is(err, ErrOwnerActiveLimit):
				limited++
			default:
				t.Errorf("caller %d: created=%v err=%v", i, created[i], err)
			}
		}
		if accepted != capacity || limited != concurrency-capacity {
			t.Fatalf("PostgreSQL owner cap: accepted=%d limited=%d, want %d/%d",
				accepted, limited, capacity, concurrency-capacity)
		}
		if active, err := repo.CountActiveByOwner(ctx, ownerID); err != nil || active != capacity {
			t.Fatalf("active owner rows=%d err=%v, want %d", active, err, capacity)
		}
	})

	t.Run("global_queue_cap", func(t *testing.T) {
		var queuedBefore int
		if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM build_jobs WHERE status = 'queued'`).Scan(&queuedBefore); err != nil {
			t.Fatal(err)
		}
		queueCap := queuedBefore + capacity
		start := make(chan struct{})
		errs := make([]error, concurrency)
		created := make([]bool, concurrency)
		var wg sync.WaitGroup
		for i := range concurrency {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, created[i], errs[i] = repo.CreateJobWithLimits(ctx, &Job{
					JobID:       NewJobID(),
					OwnerID:     fmt.Sprintf("%s-queue-%02d", ownerPrefix, i),
					BaseFQBN:    "arduino:avr:uno",
					FullFQBN:    "arduino:avr:uno",
					ArchPool:    boards.PoolAVR,
					SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
					MaxAttempts: 3,
				}, CreateLimits{MaxQueueDepth: queueCap})
			}(i)
		}
		close(start)
		wg.Wait()

		accepted, limited := 0, 0
		for i, err := range errs {
			switch {
			case err == nil && created[i]:
				accepted++
			case errors.Is(err, ErrQueueFull):
				limited++
			default:
				t.Errorf("caller %d: created=%v err=%v", i, created[i], err)
			}
		}
		if accepted != capacity || limited != concurrency-capacity {
			t.Fatalf("PostgreSQL queue cap: accepted=%d limited=%d, want %d/%d",
				accepted, limited, capacity, concurrency-capacity)
		}
		var queuedAfter int
		if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM build_jobs WHERE status = 'queued'`).Scan(&queuedAfter); err != nil {
			t.Fatal(err)
		}
		if queuedAfter != queueCap {
			t.Fatalf("queued rows=%d, want queue cap %d", queuedAfter, queueCap)
		}
	})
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

// TestLivePostgresJetStreamSustainedBacklogReconciliation verifies against real PostgreSQL and
// real NATS JetStream that when the original message is STILL waiting in JetStream during a
// sustained backlog, per-job exponential reconciliation backoff throttles duplicate re-enqueues,
// and when a worker finally drains the queue, the job executes exactly once while duplicates ACK cleanly.
func TestLivePostgresJetStreamSustainedBacklogReconciliation(t *testing.T) {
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
	streamName := "ACBE_BACKLOG_TEST_" + strings.ToUpper(suffix)
	subjPrefix := "acbe.backlog." + suffix

	broker, err := queue.NewNATSBroker(queue.NATSConfig{
		URL:           natsURL,
		StreamName:    streamName,
		SubjectPrefix: subjPrefix,
		AckWait:       5 * time.Second,
		MaxDeliver:    5,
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

	sweeper := NewRecoverySweeper(repo, broker, metrics.NewRegistry(), time.Second)
	sweeper.SetStaleQueuedAge(300 * time.Millisecond)

	// Step 1: Dispatch original message onto JetStream; do NOT consume yet (sustained backlog).
	if n, err := sweeper.DispatchOutboxOnce(ctx); err != nil || n != 1 {
		t.Fatalf("initial dispatch: n=%d err=%v", n, err)
	}

	// Step 2: After 1x staleAge (350ms), 1st reconciliation fires -> reconcile_count=1, next backoff=2x (600ms).
	time.Sleep(350 * time.Millisecond)
	if n, err := sweeper.ReconcileStaleQueuedOnce(ctx); err != nil || n != 1 {
		t.Fatalf("expected 1st reconciliation after 1x staleAge, got n=%d err=%v", n, err)
	}
	if n, err := sweeper.DispatchOutboxOnce(ctx); err != nil || n != 1 {
		t.Fatalf("dispatch 1st reconcile: n=%d err=%v", n, err)
	}

	// Step 3: After another 350ms (> 1x staleAge, < 2x backoff=600ms), reconciliation MUST be throttled (0)!
	time.Sleep(350 * time.Millisecond)
	if n, err := sweeper.ReconcileStaleQueuedOnce(ctx); err != nil || n != 0 {
		t.Fatalf("expected 0 reconciled during 2x exponential backoff window, got n=%d err=%v", n, err)
	}
	var recCnt int
	var nextAt *time.Time
	if err := repo.pool.QueryRow(ctx, `SELECT reconcile_count, next_reconcile_at FROM build_jobs WHERE job_id = $1`, jobID).Scan(&recCnt, &nextAt); err != nil {
		t.Fatalf("query reconcile state: %v", err)
	}
	if recCnt != 1 || nextAt == nil {
		t.Fatalf("expected reconcile_count=1 and non-nil next_reconcile_at, got count=%d next=%v", recCnt, nextAt)
	}

	// Step 4: After the remaining 300ms (total 650ms > 2x=600ms), 2nd reconciliation fires -> count=2, total 3 msgs in JetStream.
	time.Sleep(300 * time.Millisecond)
	if n, err := sweeper.ReconcileStaleQueuedOnce(ctx); err != nil || n != 1 {
		t.Fatalf("expected 2nd reconciliation after 2x backoff elapsed, got n=%d err=%v", n, err)
	}
	if n, err := sweeper.DispatchOutboxOnce(ctx); err != nil || n != 1 {
		t.Fatalf("dispatch 2nd reconcile: n=%d err=%v", n, err)
	}

	// Step 5: Worker wakes up and drains all 3 JetStream messages (1 original + 2 reconciled duplicates).
	// Exactly 1 ClaimJob succeeds, reconcile_count resets to 0, and duplicates ACK cleanly via ErrInvalidTransition.
	var delivered, claimed, dupDropped atomic.Int32
	doneCh := make(chan struct{})
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	subDone := make(chan error, 1)
	read, release, err := broker.BindRoute(subCtx, queue.Route{Pool: boards.PoolAVR, Board: "arduino:avr:uno"})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	go func() {
		subDone <- read(subCtx, func(hctx context.Context, del queue.Delivery) error {
			if del.Message().JobID != jobID {
				_ = del.Ack()
				return nil
			}
			d := delivered.Add(1)
			claim, cerr := repo.ClaimJob(hctx, jobID, "live-backlog-worker", 30*time.Second)
			if cerr == nil {
				claimed.Add(1)
				if _, compErr := repo.CompleteJob(hctx, jobID, "live-backlog-worker", claim.LeaseToken, CompletionResult{
					BuildHash:         strings.Repeat("a", 64),
					EnvironmentDigest: strings.Repeat("b", 64),
					ArtifactKey:       "artifacts/v3/aa/" + strings.Repeat("a", 64) + "/firmware.hex",
					FirmwareName:      "firmware.hex",
					FirmwareSize:      42,
					FirmwareSHA256:    strings.Repeat("c", 64),
					CompileMS:         55,
				}); compErr != nil {
					return compErr
				}
			} else if errors.Is(cerr, ErrInvalidTransition) {
				dupDropped.Add(1)
			} else {
				return cerr
			}
			_ = del.Ack()
			if d == 3 {
				select {
				case <-doneCh:
				default:
					close(doneCh)
				}
			}
			return nil
		})
	}()

	select {
	case <-doneCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out draining backlog messages: delivered=%d claimed=%d dup=%d",
			delivered.Load(), claimed.Load(), dupDropped.Load())
	}
	subCancel()
	<-subDone

	if delivered.Load() != 3 || claimed.Load() != 1 || dupDropped.Load() != 2 {
		t.Fatalf("expected delivered=3 claimed=1 dupDropped=2, got delivered=%d claimed=%d dup=%d",
			delivered.Load(), claimed.Load(), dupDropped.Load())
	}
	finalJob, err := repo.GetJob(ctx, jobID)
	if err != nil || finalJob.Status != StatusSucceeded || finalJob.Attempt != 1 {
		t.Fatalf("unexpected final job state: %+v err=%v", finalJob, err)
	}
	if err := repo.pool.QueryRow(ctx, `SELECT reconcile_count, next_reconcile_at FROM build_jobs WHERE job_id = $1`, jobID).Scan(&recCnt, &nextAt); err != nil {
		t.Fatalf("query final reconcile state: %v", err)
	}
	if recCnt != 0 || nextAt != nil {
		t.Fatalf("expected reconcile state reset after claim, got count=%d next=%v", recCnt, nextAt)
	}
}

// TestLivePostgresCompleteJobTransactionalArtifactHealedEvent verifies in real PostgreSQL that
// artifact_healed is rolled back cleanly when CompleteJob fails (cancel, lease mismatch, or
// ErrCacheConflict) and committed atomically immediately before succeeded when CompleteJob commits.
func TestLivePostgresCompleteJobTransactionalArtifactHealedEvent(t *testing.T) {
	dsn := livePGDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	repo, err := NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	sumA := sha256.Sum256([]byte("live-heal-tx-conflict-" + NewLeaseToken()))
	bhConflict := hex.EncodeToString(sumA[:])
	sumB := sha256.Sum256([]byte("live-heal-tx-ok-" + NewLeaseToken()))
	bhOK := hex.EncodeToString(sumB[:])
	envD := strings.Repeat("b", 64)
	shaGood := strings.Repeat("c", 64)
	shaOther := strings.Repeat("d", 64)

	var createdJobs []string
	defer func() {
		for _, jid := range createdJobs {
			_, _ = repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE job_id = $1`, jid)
		}
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM artifact_cache_index WHERE build_hash IN ($1, $2)`, bhConflict, bhOK)
	}()

	countHealed := func(jobID string) int {
		var n int
		if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM build_job_events WHERE job_id = $1 AND event_type = 'artifact_healed'`, jobID).Scan(&n); err != nil {
			t.Fatalf("count healed events: %v", err)
		}
		return n
	}

	// 1. Cancelled job -> ErrLeaseMismatch & 0 artifact_healed rows
	j1 := NewJobID()
	createdJobs = append(createdJobs, j1)
	if _, _, err := repo.CreateJob(ctx, &Job{JobID: j1, BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno", ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "1"}}); err != nil {
		t.Fatal(err)
	}
	cl1, err := repo.ClaimJob(ctx, j1, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CancelJob(ctx, j1, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CompleteJob(ctx, j1, "w1", cl1.LeaseToken, CompletionResult{
		BuildHash: bhOK, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bhOK + "/firmware-healed.hex",
		PartitionSHA256: strings.Repeat("b", 64),
		FirmwareName:    "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/aa/" + bhOK + "/firmware.hex",
	}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch on cancelled job, got %v", err)
	}
	if countHealed(j1) != 0 {
		t.Fatal("cancelled PG job left artifact_healed row")
	}

	// 2. Cache conflict rollback -> ErrCacheConflict & 0 artifact_healed rows
	if err := repo.PutCacheEntry(ctx, &ArtifactCacheEntry{
		BuildHash: bhConflict, BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno", ArchPool: boards.PoolAVR,
		EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bhConflict + "/firmware.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaOther,
	}); err != nil {
		t.Fatal(err)
	}
	j2 := NewJobID()
	createdJobs = append(createdJobs, j2)
	if _, _, err := repo.CreateJob(ctx, &Job{JobID: j2, BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno", ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "2"}}); err != nil {
		t.Fatal(err)
	}
	cl2, err := repo.ClaimJob(ctx, j2, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CompleteJob(ctx, j2, "w1", cl2.LeaseToken, CompletionResult{
		BuildHash: bhConflict, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bhConflict + "/firmware-healed.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/aa/" + bhConflict + "/firmware.hex",
	}); !errors.Is(err, ErrCacheConflict) {
		t.Fatalf("expected ErrCacheConflict, got %v", err)
	}
	if countHealed(j2) != 0 {
		t.Fatal("rolled-back PG ErrCacheConflict left artifact_healed row")
	}

	// 3. Requeue and reclaim under the same worker ID. The old token must not publish events.
	j3 := NewJobID()
	createdJobs = append(createdJobs, j3)
	if _, _, err := repo.CreateJob(ctx, &Job{JobID: j3, BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno", ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "3"}}); err != nil {
		t.Fatal(err)
	}
	oldClaim, err := repo.ClaimJob(ctx, j3, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FailJob(ctx, j3, "w1", oldClaim.LeaseToken, FailureResult{
		Retryable: true, ErrorMessage: "retry after interrupted attempt",
	}); err != nil {
		t.Fatal(err)
	}
	newClaim, err := repo.ClaimJob(ctx, j3, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendEvent(ctx, oldClaim, "log", nil); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("previous attempt wrote event", err)
	}
	res := CompletionResult{
		BuildHash: bhOK, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bhOK + "/firmware-healed.hex",
		LinkMode:     "standard",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/aa/" + bhOK + "/firmware.hex",
	}
	if _, err := repo.CompleteJob(ctx, j3, "w1", oldClaim.LeaseToken, res); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch from previous attempt, got %v", err)
	}
	if countHealed(j3) != 0 {
		t.Fatal("previous PG lease left artifact_healed row")
	}
	if _, err := repo.LookupCache(ctx, bhOK); !errors.Is(err, ErrNotFound) {
		t.Fatalf("previous PG lease must not publish a cache entry, got %v", err)
	}

	// 4. Only the current attempt commits artifact_healed immediately before succeeded.
	if _, err := repo.CompleteJob(ctx, j3, "w1", newClaim.LeaseToken, res); err != nil {
		t.Fatalf("valid CompleteJob failed: %v", err)
	}
	if j, err := repo.GetJobMetadata(ctx, j3); err != nil || j.PartitionSHA256 != res.PartitionSHA256 {
		t.Fatal("missing job partition digest", err)
	}
	if entry, err := repo.LookupCache(ctx, bhOK); err != nil || entry.PartitionSHA256 != res.PartitionSHA256 || entry.LinkMode != res.LinkMode || entry.LinkMode == "" {
		t.Fatalf("missing cached link mode: entry=%+v err=%v", entry, err)
	}
	evs, err := repo.ListEvents(ctx, j3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) < 2 || evs[len(evs)-2].EventType != "artifact_healed" || evs[len(evs)-1].EventType != "succeeded" {
		t.Fatalf("expected [..., artifact_healed, succeeded] in PG, got %+v", evs)
	}
}

func TestLivePostgresPopularOptions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, livePGDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	prefix := "learn-" + NewLeaseToken()[:12]
	defer func() {
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM build_jobs WHERE owner_id LIKE $1`, prefix+"%")
	}()
	const board = "esp32:esp32:esp32c3"
	for i := 0; i < 5; i++ {
		owner := prefix + "-first"
		if i > 2 {
			owner = prefix + "-other"
		}
		j, _, e := repo.CreateJob(ctx, &Job{JobID: NewJobID(), OwnerID: owner, BaseFQBN: board, FullFQBN: board + ":CPUFreq=80", CoreVersion: prefix, ArchPool: boards.PoolESP32RISCV, BoardOptions: map[string]string{"CPUFreq": "80"}, SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"}, StandardLink: i == 3})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = repo.pool.Exec(ctx, `UPDATE build_jobs SET status='succeeded',finished_at=now() WHERE job_id=$1`, j.JobID); e != nil {
			t.Fatal(e)
		}
		rows, e := repo.PopularOptions(ctx, prefix)
		if e != nil {
			t.Fatal(e)
		}
		if i < 4 && len(rows) != 0 {
			t.Fatal("learned from a single owner or forced standard link")
		}
		if i == 4 && (len(rows) != 1 || rows[0].Board != board || rows[0].Options["CPUFreq"] != "80") {
			t.Fatal(rows)
		}
	}
}
