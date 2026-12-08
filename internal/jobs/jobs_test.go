package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

func TestMigrationSQLPresent(t *testing.T) {
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS build_jobs",
		"CREATE TABLE IF NOT EXISTS build_job_events",
		"CREATE TABLE IF NOT EXISTS artifact_cache_index",
		"idx_build_jobs_recovery",
	} {
		if !strings.Contains(initialMigrationSQL, want) {
			t.Fatalf("embedded migration missing %q", want)
		}
	}
}

func TestJobStateMachineLeaseFencingAndCrashRecovery(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	repo.nowFunc = func() time.Time { return now }

	broker := queue.NewMemoryBroker(16)
	defer broker.Close()
	reg := metrics.NewRegistry()
	sweeper := NewRecoverySweeper(repo, broker, reg, time.Second)
	sweeper.nowFunc = func() time.Time { return now }

	// 1. Create job with idempotency key
	jobIn := &Job{
		JobID:          NewJobID(),
		IdempotencyKey: "req-12345",
		BaseFQBN:       "esp32:esp32:esp32s3",
		FullFQBN:       "esp32:esp32:esp32s3",
		ArchPool:       boards.PoolESP32Xtensa,
		SourceFiles:    map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
		MaxAttempts:    2,
	}
	created, isNew, err := repo.CreateJob(ctx, jobIn)
	if err != nil || !isNew || created.Status != StatusQueued {
		t.Fatalf("CreateJob: job=%+v isNew=%v err=%v", created, isNew, err)
	}

	// Duplicate IdempotencyKey returns existing job
	dup, isNew2, err := repo.CreateJob(ctx, &Job{
		JobID:          NewJobID(),
		IdempotencyKey: "req-12345",
		BaseFQBN:       "esp32:esp32:esp32s3",
		FullFQBN:       "esp32:esp32:esp32s3",
		ArchPool:       boards.PoolESP32Xtensa,
		SourceFiles:    map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
	})
	if err != nil || isNew2 || dup.JobID != created.JobID {
		t.Fatalf("expected idempotent dedup, got dup=%+v isNew=%v err=%v", dup, isNew2, err)
	}

	// 2. Worker A claims job with 30s lease
	claimA, err := repo.ClaimJob(ctx, created.JobID, "worker-A", 30*time.Second)
	if err != nil || claimA.Job.Attempt != 1 || claimA.Job.Status != StatusRunning {
		t.Fatalf("ClaimJob A: %+v err=%v", claimA, err)
	}
	// Concurrent second claim while running must fail
	if _, err := repo.ClaimJob(ctx, created.JobID, "worker-B", 30*time.Second); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on double claim, got %v", err)
	}

	// 3. Heartbeat renewal extends lease
	now = now.Add(20 * time.Second)
	newExp, err := repo.RenewLease(ctx, created.JobID, "worker-A", claimA.LeaseToken, 30*time.Second)
	if err != nil || !newExp.Equal(now.Add(30*time.Second)) {
		t.Fatalf("RenewLease: exp=%v err=%v", newExp, err)
	}

	// 4. Simulate Worker A crash: advance clock past lease expiry and run sweeper!
	now = now.Add(35 * time.Second)
	actions, err := sweeper.SweepOnce(ctx)
	if err != nil || len(actions) != 1 || actions[0].Outcome != "requeued" || actions[0].JobID != created.JobID {
		t.Fatalf("SweepOnce #1: actions=%+v err=%v", actions, err)
	}

	// Verify sweeper re-enqueued the job into the esp32_xtensa pool!
	requeuedCh := make(chan queue.JobMessage, 1)
	subCtx, subCancel := context.WithCancel(ctx)
	go func() {
		_ = broker.SubscribePool(subCtx, boards.PoolESP32Xtensa, "test", func(_ context.Context, d queue.Delivery) error {
			requeuedCh <- d.Message()
			_ = d.Ack()
			subCancel()
			return nil
		})
	}()
	select {
	case msg := <-requeuedCh:
		if msg.JobID != created.JobID {
			t.Fatalf("requeued job mismatch: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sweeper requeued message")
	}

	// 5. Worker B claims attempt 2
	claimB, err := repo.ClaimJob(ctx, created.JobID, "worker-B", 30*time.Second)
	if err != nil || claimB.Job.Attempt != 2 || claimB.LeaseToken == claimA.LeaseToken {
		t.Fatalf("ClaimJob B: %+v err=%v", claimB, err)
	}

	// 6. Stale Worker A wakes up after network partition -> ALL mutations MUST fail with ErrLeaseMismatch!
	if _, err := repo.RenewLease(ctx, created.JobID, "worker-A", claimA.LeaseToken, 30*time.Second); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch for stale RenewLease, got %v", err)
	}
	if _, err := repo.CompleteJob(ctx, created.JobID, "worker-A", claimA.LeaseToken, CompletionResult{BuildHash: "abc"}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch for stale CompleteJob, got %v", err)
	}
	if _, err := repo.FailJob(ctx, created.JobID, "worker-A", claimA.LeaseToken, FailureResult{ErrorMessage: "stale"}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch for stale FailJob, got %v", err)
	}

	// 7. Worker B completes cleanly and populates immutable cache index
	bh := strings.Repeat("a", 64)
	ed := strings.Repeat("b", 64)
	fwSHA := strings.Repeat("c", 64)
	doneJob, err := repo.CompleteJob(ctx, created.JobID, "worker-B", claimB.LeaseToken, CompletionResult{
		BuildHash:         bh,
		EnvironmentDigest: ed,
		ArtifactKey:       "artifacts/v3/aa/" + bh + "/firmware.merged.bin",
		FirmwareName:      "firmware.merged.bin",
		FirmwareSize:      1087536,
		FirmwareSHA256:    fwSHA,
		CompileMS:         31000,
		UpdateCacheIndex:  true,
	})
	if err != nil || doneJob.Status != StatusSucceeded || doneJob.FirmwareSHA256 != fwSHA {
		t.Fatalf("CompleteJob B: job=%+v err=%v", doneJob, err)
	}

	// Terminal job cannot be cancelled
	if _, err := repo.CancelJob(ctx, created.JobID, "too late"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition cancelling succeeded job, got %v", err)
	}

	// Immutable cache index: identical Put succeeds, conflicting Put fails with ErrCacheConflict
	if err := repo.PutCacheEntry(ctx, &ArtifactCacheEntry{
		BuildHash:      bh,
		ArtifactKey:    "artifacts/v3/aa/" + bh + "/firmware.merged.bin",
		FirmwareSize:   1087536,
		FirmwareSHA256: fwSHA,
	}); err != nil {
		t.Fatalf("idempotent PutCacheEntry failed: %v", err)
	}
	if err := repo.PutCacheEntry(ctx, &ArtifactCacheEntry{
		BuildHash:      bh,
		ArtifactKey:    "artifacts/v3/aa/" + bh + "/firmware.merged.bin",
		FirmwareSize:   1087536,
		FirmwareSHA256: strings.Repeat("d", 64),
	}); !errors.Is(err, ErrCacheConflict) {
		t.Fatalf("expected ErrCacheConflict on different digest for same build_hash, got %v", err)
	}

	// 8. Exhausted max_attempts lease recovery transitions to StatusFailed
	job2, _, _ := repo.CreateJob(ctx, &Job{
		JobID:       NewJobID(),
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
		MaxAttempts: 1,
	})
	_, err = repo.ClaimJob(ctx, job2.JobID, "worker-avr-1", 10*time.Second)
	if err != nil {
		t.Fatalf("claim job2: %v", err)
	}
	now = now.Add(15 * time.Second)
	actions2, err := sweeper.SweepOnce(ctx)
	if err != nil || len(actions2) != 1 || actions2[0].Outcome != "exhausted_failed" {
		t.Fatalf("expected exhausted_failed, got %+v err=%v", actions2, err)
	}
	j2After, _ := repo.GetJob(ctx, job2.JobID)
	if j2After.Status != StatusFailed {
		t.Fatalf("expected job2 StatusFailed, got %s", j2After.Status)
	}

	// Verify Prometheus recovery counter recorded both outcomes
	prom := reg.Render()
	if !strings.Contains(prom, `acbe_lease_recoveries_total{arch_pool="esp32_xtensa",outcome="requeued"} 1`) ||
		!strings.Contains(prom, `acbe_lease_recoveries_total{arch_pool="avr",outcome="exhausted_failed"} 1`) {
		t.Fatalf("missing expected recovery metrics:\n%s", prom)
	}
}

type flakyBroker struct {
	inner     *queue.MemoryBroker
	failFirst int
	calls     int
}

func (f *flakyBroker) EnsureStreams(ctx context.Context) error { return f.inner.EnsureStreams(ctx) }
func (f *flakyBroker) Close() error                            { return f.inner.Close() }
func (f *flakyBroker) SubscribePool(ctx context.Context, pool boards.ArchPool, consumerName string, h func(context.Context, queue.Delivery) error) error {
	return f.inner.SubscribePool(ctx, pool, consumerName, h)
}
func (f *flakyBroker) PublishJob(ctx context.Context, msg queue.JobMessage) error {
	f.calls++
	if f.calls <= f.failFirst {
		return errors.New("simulated jetstream outage")
	}
	return f.inner.PublishJob(ctx, msg)
}

func TestOutboxReliableRelaySurvivesPartialPublishFailure(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	baseNow := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	curNow := baseNow
	repo.nowFunc = func() time.Time { return curNow }

	// 1. Two expired running jobs + 1 newly created job whose API process crashed before PublishJob
	j1, _, _ := repo.CreateJob(ctx, &Job{JobID: "job-rec-1", BaseFQBN: "esp32:esp32:esp32", FullFQBN: "esp32:esp32:esp32", ArchPool: boards.PoolESP32Xtensa, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "1"}})
	j2, _, _ := repo.CreateJob(ctx, &Job{JobID: "job-rec-2", BaseFQBN: "esp32:esp32:esp32", FullFQBN: "esp32:esp32:esp32", ArchPool: boards.PoolESP32Xtensa, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "2"}})
	j3, _, _ := repo.CreateJob(ctx, &Job{JobID: "job-api-stranded", BaseFQBN: "esp32:esp32:esp32", FullFQBN: "esp32:esp32:esp32", ArchPool: boards.PoolESP32Xtensa, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "3"}})

	// Claim j1 & j2 (deletes their initial outbox entries); leave j3 stranded in queued+outbox!
	if _, err := repo.ClaimJob(ctx, j1.JobID, "w1", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimJob(ctx, j2.JobID, "w1", 5*time.Second); err != nil {
		t.Fatal(err)
	}

	// Advance clock past lease expiry so both j1 and j2 expire.
	curNow = baseNow.Add(15 * time.Second)
	inner := queue.NewMemoryBroker(16)
	defer inner.Close()
	flaky := &flakyBroker{inner: inner, failFirst: 1}
	sweeper := NewRecoverySweeper(repo, flaky, metrics.NewRegistry(), time.Second)
	sweeper.nowFunc = func() time.Time { return curNow }

	// First sweep: recovers j1 & j2 into queued+outbox, then dispatches outbox (3 entries total: j3, j1, j2).
	// Entry #1 fails publish, yet entries #2 and #3 MUST still be dispatched in the same pass!
	actions, err := sweeper.SweepOnce(ctx)
	if err == nil {
		t.Fatal("expected first sweep to report transient publish error on entry #1")
	}
	if len(actions) != 2 {
		t.Fatalf("expected 2 recovered actions, got %d", len(actions))
	}

	// Verify 1 entry remains pending with backoff while 2 already reached the broker
	pendingImmediate, _ := repo.ListPendingOutbox(ctx, curNow, 10)
	if len(pendingImmediate) != 0 {
		t.Fatalf("failed entry should be backed off, got %d immediately pending", len(pendingImmediate))
	}

	// Advance clock past 1s backoff -> retry dispatches the 3rd job cleanly!
	curNow = curNow.Add(2 * time.Second)
	n, err := sweeper.DispatchOutboxOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected retry dispatch n=1 err=nil, got n=%d err=%v", n, err)
	}
	pendingAfter, _ := repo.ListPendingOutbox(ctx, curNow.Add(time.Minute), 10)
	if len(pendingAfter) != 0 {
		t.Fatalf("expected 0 pending outbox entries after retry, got %d", len(pendingAfter))
	}

	// Drain all 3 delivered messages from MemoryBroker and confirm all 3 unique jobs arrived!
	subCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	got := map[string]bool{}
	done := make(chan struct{})
	go func() {
		_ = inner.SubscribePool(subCtx, boards.PoolESP32Xtensa, "test-c", func(_ context.Context, d queue.Delivery) error {
			got[d.Message().JobID] = true
			_ = d.Ack()
			if len(got) == 3 {
				cancel()
			}
			return nil
		})
		close(done)
	}()
	<-done
	for _, wantID := range []string{j1.JobID, j2.JobID, j3.JobID} {
		if !got[wantID] {
			t.Fatalf("job %s was stranded and never delivered! got=%v", wantID, got)
		}
	}
}

func TestStaleQueuedReconciliationRecoversExhaustedDeliveries(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	baseNow := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	curNow := baseNow
	repo.nowFunc = func() time.Time { return curNow }

	// 1. Job is created and eagerly dispatched (outbox row deleted), then JetStream MaxDeliver drops it
	//    before any worker could ClaimJob -> job sits in status='queued' with ZERO outbox rows!
	j, _, err := repo.CreateJob(ctx, &Job{
		JobID:       "job-maxdeliver-stranded",
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		MaxAttempts: 3,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkOutboxDispatchedByJob(ctx, j.JobID, 0); err != nil {
		t.Fatal(err)
	}

	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	sweeper := NewRecoverySweeper(repo, broker, metrics.NewRegistry(), time.Second)
	sweeper.SetStaleQueuedAge(30 * time.Second)
	sweeper.nowFunc = func() time.Time { return curNow }

	// Before staleQueuedAge (10s elapsed): must NOT prematurely re-enqueue.
	curNow = baseNow.Add(10 * time.Second)
	if n, err := sweeper.ReconcileStaleQueuedOnce(ctx); err != nil || n != 0 {
		t.Fatalf("expected 0 reconciled before cutoff, got n=%d err=%v", n, err)
	}

	// Past staleQueuedAge (35s elapsed): SweepOnce reconciles job into outbox with fresh EnqueuedAt & dispatches!
	curNow = baseNow.Add(35 * time.Second)
	if _, err := sweeper.SweepOnce(ctx); err != nil {
		t.Fatalf("SweepOnce: %v", err)
	}
	subCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	gotCh := make(chan queue.JobMessage, 1)
	go func() {
		_ = broker.SubscribePool(subCtx, boards.PoolAVR, "reconcile-c", func(_ context.Context, d queue.Delivery) error {
			gotCh <- d.Message()
			_ = d.Ack()
			cancel()
			return nil
		})
	}()
	select {
	case msg := <-gotCh:
		if msg.JobID != j.JobID || !msg.EnqueuedAt.Equal(curNow) {
			t.Fatalf("unexpected reconciled msg: %+v (want job=%s enqueuedAt=%v)", msg, j.JobID, curNow)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reconciled stale queued job")
	}
}

type slowFailingBroker struct {
	delay time.Duration
	calls int
}

func (b *slowFailingBroker) EnsureStreams(_ context.Context) error { return nil }
func (b *slowFailingBroker) Close() error                          { return nil }
func (b *slowFailingBroker) SubscribePool(_ context.Context, _ boards.ArchPool, _ string, _ func(context.Context, queue.Delivery) error) error {
	return nil
}
func (b *slowFailingBroker) PublishJob(ctx context.Context, _ queue.JobMessage) error {
	b.calls++
	select {
	case <-time.After(b.delay):
		return errors.New("simulated broker timeout")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestOutboxRoundBudgetFailureTimeBackoffAndDecoupledLeaseLoop(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	baseNow := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	curNow := baseNow
	repo.nowFunc = func() time.Time { return curNow }

	// Create 10 pending outbox jobs
	for i := 0; i < 10; i++ {
		_, _, _ = repo.CreateJob(ctx, &Job{
			JobID:       "job-budget-" + string(rune('a'+i)),
			BaseFQBN:    "esp32:esp32:esp32",
			FullFQBN:    "esp32:esp32:esp32",
			ArchPool:    boards.PoolESP32Xtensa,
			MaxAttempts: 3,
			SourceFiles: map[string]string{"sketch.ino": "1"},
		})
	}

	// 1. Round budget stops batch early & computes backoff from failure time (after delay), not batch start!
	slow := &slowFailingBroker{delay: 80 * time.Millisecond}
	sweeper := NewRecoverySweeper(repo, slow, nil, 50*time.Millisecond)
	sweeper.outboxRoundBudget = 130 * time.Millisecond
	sweeper.nowFunc = func() time.Time { return curNow }

	// Advance fake clock during the simulated slow publish to prove backoff uses post-failure clock!
	calls := 0
	sweeper.nowFunc = func() time.Time {
		calls++
		if calls >= 2 {
			// Simulate 10 seconds passing while PublishJob was waiting/failing
			return baseNow.Add(10 * time.Second)
		}
		return baseNow
	}
	_, err := sweeper.DispatchOutboxOnce(ctx)
	if err == nil {
		t.Fatal("expected publish error from slowFailingBroker")
	}
	if slow.calls >= 10 {
		t.Fatalf("expected outbox round budget to cap attempts <10, got %d", slow.calls)
	}
	// Backoff of 1s from failure time (baseNow+10s) -> next_retry_at = baseNow+11s,
	// so checking at baseNow+10.5s MUST NOT immediately re-select the failed row!
	repo.mu.RLock()
	failedCount := 0
	for _, row := range repo.outbox {
		if row.entry.PublishTries > 0 {
			failedCount++
			if !row.nextRetryAt.After(baseNow.Add(10*time.Second + 500*time.Millisecond)) {
				t.Errorf("expected failure-time backoff > baseNow+10.5s, got %v", row.nextRetryAt)
			}
		}
	}
	repo.mu.RUnlock()
	if failedCount == 0 {
		t.Fatal("expected at least one failed outbox row with backoff recorded")
	}

	// 2. Decoupled loops in Run(ctx): even while Outbox broker blocks for 3s per call,
	//    the independent lease recovery loop MUST still recover an expired running job quickly!
	repo2 := NewMemoryRepository()
	jExp, _, _ := repo2.CreateJob(ctx, &Job{
		JobID: "job-exp-decoupled", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 2, SourceFiles: map[string]string{"sketch.ino": "1"},
	})
	if _, err := repo2.ClaimJob(ctx, jExp.JobID, "w-dead", 40*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// Also put one queued job in outbox so Outbox loop immediately enters a 3-second blocking PublishJob!
	_, _, _ = repo2.CreateJob(ctx, &Job{
		JobID: "job-blocker", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 2, SourceFiles: map[string]string{"sketch.ino": "2"},
	})

	blockingBroker := &slowFailingBroker{delay: 3 * time.Second}
	sw2 := NewRecoverySweeper(repo2, blockingBroker, nil, 40*time.Millisecond)
	sw2.outboxInterval = 40 * time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	runDone := make(chan struct{})
	go func() {
		sw2.Run(runCtx)
		close(runDone)
	}()

	recovered := false
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		gotJ, _ := repo2.GetJob(ctx, jExp.JobID)
		if gotJ.Status == StatusQueued {
			recovered = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-runDone
	if !recovered {
		t.Fatal("lease recovery loop was blocked by stalled Outbox broker!")
	}
}
