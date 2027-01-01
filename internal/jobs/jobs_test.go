package jobs

import (
	"context"
	"errors"
	"fmt"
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
	if _, err := repo.RenewLease(ctx, created.JobID, "worker-A", claimA.LeaseToken, time.Minute); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("renewed expired lease", err)
	}
	if _, err := repo.AppendEvent(ctx, claimA, "log", nil); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("expired log", err)
	}
	if _, err := repo.CompleteJob(ctx, created.JobID, "worker-A", claimA.LeaseToken, CompletionResult{}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatal("expired completion", err)
	}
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

func TestStaleQueuedReconciliationBackoffUnderSustainedBacklog(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	baseNow := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	curNow := baseNow
	repo.nowFunc = func() time.Time { return curNow }

	broker := queue.NewMemoryBroker(32)
	defer broker.Close()

	// Create 1 job and dispatch its original message onto the broker (original message stays in queue
	// throughout the sustained backlog — no consumer is pulling yet).
	j, _, err := repo.CreateJob(ctx, &Job{
		JobID:       "job-sustained-backlog",
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		MaxAttempts: 3,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sweeper := NewRecoverySweeper(repo, broker, metrics.NewRegistry(), time.Second)
	sweeper.SetStaleQueuedAge(60 * time.Second)
	sweeper.nowFunc = func() time.Time { return curNow }

	if n, err := sweeper.DispatchOutboxOnce(ctx); err != nil || n != 1 {
		t.Fatalf("initial dispatch: n=%d err=%v", n, err)
	}

	// Simulate 10 full minutes (600s) of sustained queue backlog, sweeping every 30s (20 ticks).
	// With exponential per-job backoff (1x=60s, +2x=180s, +4x=420s, +8x=900s), the job MUST only
	// reconcile at t=60s, t=180s, and t=420s (3 times total instead of 10 periodic floods).
	var reconciledAt []time.Duration
	for elapsed := 30 * time.Second; elapsed <= 600*time.Second; elapsed += 30 * time.Second {
		curNow = baseNow.Add(elapsed)
		n, err := sweeper.ReconcileStaleQueuedOnce(ctx)
		if err != nil {
			t.Fatalf("ReconcileStaleQueuedOnce at %v: %v", elapsed, err)
		}
		if n > 0 {
			reconciledAt = append(reconciledAt, elapsed)
			if disp, err := sweeper.DispatchOutboxOnce(ctx); err != nil || disp != n {
				t.Fatalf("DispatchOutboxOnce at %v: disp=%d err=%v", elapsed, disp, err)
			}
		}
	}

	wantSchedule := []time.Duration{60 * time.Second, 180 * time.Second, 420 * time.Second}
	if len(reconciledAt) != len(wantSchedule) {
		t.Fatalf("unexpected reconciliation schedule under 10m backlog: got=%v want=%v", reconciledAt, wantSchedule)
	}
	for i := range wantSchedule {
		if reconciledAt[i] != wantSchedule[i] {
			t.Fatalf("reconcile[%d]: got %v want %v (full=%v)", i, reconciledAt[i], wantSchedule[i], reconciledAt)
		}
	}

	// Now a worker drains the queue (1 original message + 3 reconciled duplicates = 4 messages).
	// Exactly 1 ClaimJob succeeds; the 3 duplicate messages hit ErrInvalidTransition and ACK cleanly.
	subCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	delivered := 0
	claimed := 0
	dupDropped := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = broker.SubscribePool(subCtx, boards.PoolAVR, "backlog-worker", func(hctx context.Context, d queue.Delivery) error {
			delivered++
			claim, cerr := repo.ClaimJob(hctx, d.Message().JobID, "worker-1", 30*time.Second)
			if cerr == nil {
				claimed++
				if _, ferr := repo.CompleteJob(hctx, j.JobID, "worker-1", claim.LeaseToken, CompletionResult{
					BuildHash:         strings.Repeat("a", 64),
					EnvironmentDigest: strings.Repeat("b", 64),
					ArtifactKey:       "artifacts/v3/aa/" + strings.Repeat("a", 64) + "/firmware.hex",
					FirmwareName:      "firmware.hex",
					FirmwareSize:      10,
					FirmwareSHA256:    strings.Repeat("c", 64),
				}); ferr != nil {
					t.Errorf("CompleteJob: %v", ferr)
				}
			} else if errors.Is(cerr, ErrInvalidTransition) {
				dupDropped++
			} else {
				t.Errorf("unexpected ClaimJob err: %v", cerr)
			}
			_ = d.Ack()
			if delivered == 4 {
				cancel()
			}
			return nil
		})
	}()
	<-done

	if delivered != 4 || claimed != 1 || dupDropped != 3 {
		t.Fatalf("expected delivered=4 claimed=1 dupDropped=3, got delivered=%d claimed=%d dupDropped=%d",
			delivered, claimed, dupDropped)
	}

	// Also verify backoff resets when a job is retryably requeued.
	j2, _, _ := repo.CreateJob(ctx, &Job{
		JobID: "job-backoff-reset", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "2"},
	})
	_ = repo.MarkOutboxDispatchedByJob(ctx, j2.JobID, 0)
	curNow = curNow.Add(60 * time.Second)
	if n, err := sweeper.ReconcileStaleQueuedOnce(ctx); err != nil || n != 1 {
		t.Fatalf("expected 1st reconcile for j2, n=%d err=%v", n, err)
	}
	claim2, err := repo.ClaimJob(ctx, j2.JobID, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FailJob(ctx, j2.JobID, "w1", claim2.LeaseToken, FailureResult{
		ErrorMessage: "transient", Retryable: true,
	}); err != nil {
		t.Fatal(err)
	}
	_ = repo.MarkOutboxDispatchedByJob(ctx, j2.JobID, 1)
	// After reset, j2 MUST be eligible again at 1x staleQueuedAge (60s), NOT stuck at 2x (120s)!
	curNow = curNow.Add(60 * time.Second)
	if n, err := sweeper.ReconcileStaleQueuedOnce(ctx); err != nil || n != 1 {
		t.Fatalf("expected reconcile backoff reset after requeue (eligible at 1x=60s), got n=%d err=%v", n, err)
	}
}

type slowDBOutboxRepo struct {
	*MemoryRepository
	listDelay           time.Duration
	markDispatchedDelay time.Duration
	markFailedDelay     time.Duration
}

func sleepOrCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *slowDBOutboxRepo) ListPendingOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxEntry, error) {
	if err := sleepOrCtx(ctx, r.listDelay); err != nil {
		return nil, err
	}
	return r.MemoryRepository.ListPendingOutbox(ctx, now, limit)
}

func (r *slowDBOutboxRepo) MarkOutboxDispatched(ctx context.Context, outboxID int64) error {
	if err := sleepOrCtx(ctx, r.markDispatchedDelay); err != nil {
		return err
	}
	return r.MemoryRepository.MarkOutboxDispatched(ctx, outboxID)
}

func (r *slowDBOutboxRepo) MarkOutboxFailed(ctx context.Context, outboxID int64, nextRetryAt time.Time, errMsg string) error {
	if err := sleepOrCtx(ctx, r.markFailedDelay); err != nil {
		return err
	}
	return r.MemoryRepository.MarkOutboxFailed(ctx, outboxID, nextRetryAt, errMsg)
}

func TestOutboxRoundBudgetCoversSlowDBQueryAndWriteback(t *testing.T) {
	ctx := context.Background()
	const budget = 120 * time.Millisecond
	const maxAllowed = 450 * time.Millisecond

	seedJobs := func(m *MemoryRepository) {
		for i := 0; i < 5; i++ {
			_, _, _ = m.CreateJob(ctx, &Job{
				JobID:       "job-slowdb-" + string(rune('a'+i)),
				BaseFQBN:    "arduino:avr:uno",
				FullFQBN:    "arduino:avr:uno",
				ArchPool:    boards.PoolAVR,
				MaxAttempts: 3,
				SourceFiles: map[string]string{"sketch.ino": "1"},
			})
		}
	}

	t.Run("slow_list_query", func(t *testing.T) {
		base := NewMemoryRepository()
		seedJobs(base)
		repo := &slowDBOutboxRepo{MemoryRepository: base, listDelay: 2 * time.Second}
		broker := queue.NewMemoryBroker(16)
		defer broker.Close()

		sw := NewRecoverySweeper(repo, broker, nil, time.Second)
		sw.outboxRoundBudget = budget

		start := time.Now()
		n, err := sw.DispatchOutboxOnce(ctx)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on slow ListPendingOutbox, got n=%d err=%v", n, err)
		}
		if elapsed > maxAllowed {
			t.Fatalf("slow ListPendingOutbox exceeded round budget: elapsed=%v budget=%v", elapsed, budget)
		}
	})

	t.Run("slow_mark_dispatched_writeback", func(t *testing.T) {
		base := NewMemoryRepository()
		seedJobs(base)
		repo := &slowDBOutboxRepo{MemoryRepository: base, markDispatchedDelay: 2 * time.Second}
		broker := queue.NewMemoryBroker(16)
		defer broker.Close()

		sw := NewRecoverySweeper(repo, broker, nil, time.Second)
		sw.outboxRoundBudget = budget

		start := time.Now()
		n, err := sw.DispatchOutboxOnce(ctx)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on slow MarkOutboxDispatched, got n=%d err=%v", n, err)
		}
		if n != 0 {
			t.Fatalf("expected dispatched=0 when writeback timed out, got %d", n)
		}
		if elapsed > maxAllowed {
			t.Fatalf("slow MarkOutboxDispatched exceeded round budget: elapsed=%v budget=%v", elapsed, budget)
		}
	})

	t.Run("slow_mark_failed_writeback", func(t *testing.T) {
		base := NewMemoryRepository()
		seedJobs(base)
		repo := &slowDBOutboxRepo{MemoryRepository: base, markFailedDelay: 2 * time.Second}
		broker := &flakyBroker{inner: queue.NewMemoryBroker(16), failFirst: 10}
		defer broker.Close()

		sw := NewRecoverySweeper(repo, broker, nil, time.Second)
		sw.outboxRoundBudget = budget

		start := time.Now()
		_, err := sw.DispatchOutboxOnce(ctx)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected error when publish and writeback fail")
		}
		if broker.calls != 1 {
			t.Fatalf("expected round to stop immediately after slow writeback hit deadline (1 call), got %d calls", broker.calls)
		}
		if elapsed > maxAllowed {
			t.Fatalf("slow MarkOutboxFailed exceeded round budget: elapsed=%v budget=%v", elapsed, budget)
		}
	})
}

func TestCompleteJobArtifactHealedEventAtomicWithTransaction(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()

	hasHealedEvent := func(jobID string) bool {
		evs, err := repo.ListEvents(ctx, jobID, 0)
		if err != nil {
			t.Fatalf("ListEvents(%s): %v", jobID, err)
		}
		for _, e := range evs {
			if e.EventType == "artifact_healed" {
				return true
			}
		}
		return false
	}

	bh := strings.Repeat("a", 64)
	envD := strings.Repeat("b", 64)
	shaGood := strings.Repeat("c", 64)
	shaOther := strings.Repeat("d", 64)

	// 1. Cancelled job -> CompleteJob fails with ErrLeaseMismatch and MUST leave ZERO artifact_healed event.
	j1, _, _ := repo.CreateJob(ctx, &Job{
		JobID: "job-heal-cancelled", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "1"},
	})
	cl1, err := repo.ClaimJob(ctx, j1.JobID, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CancelJob(ctx, j1.JobID, "user cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CompleteJob(ctx, j1.JobID, "w1", cl1.LeaseToken, CompletionResult{
		BuildHash: bh, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bh + "/firmware-healed.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/aa/" + bh + "/firmware.hex",
	}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch on cancelled job, got %v", err)
	}
	if hasHealedEvent(j1.JobID) {
		t.Fatal("cancelled job MUST NOT have artifact_healed event")
	}

	// 2. Wrong/stolen lease token -> ErrLeaseMismatch and ZERO artifact_healed event.
	j2, _, _ := repo.CreateJob(ctx, &Job{
		JobID: "job-heal-stolen-lease", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "2"},
	})
	if _, err := repo.ClaimJob(ctx, j2.JobID, "w1", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CompleteJob(ctx, j2.JobID, "w1", "stale-lease-token", CompletionResult{
		BuildHash: bh, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bh + "/firmware-healed.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/aa/" + bh + "/firmware.hex",
	}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch on stale lease, got %v", err)
	}
	if hasHealedEvent(j2.JobID) {
		t.Fatal("fenced lease failure MUST NOT leave artifact_healed event")
	}

	// 3. Cache conflict rollback -> ErrCacheConflict and ZERO artifact_healed event.
	if err := repo.PutCacheEntry(ctx, &ArtifactCacheEntry{
		BuildHash: bh, BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno", ArchPool: boards.PoolAVR,
		EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bh + "/firmware.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaOther,
	}); err != nil {
		t.Fatal(err)
	}
	j3, _, _ := repo.CreateJob(ctx, &Job{
		JobID: "job-heal-cache-conflict", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "3"},
	})
	cl3, err := repo.ClaimJob(ctx, j3.JobID, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CompleteJob(ctx, j3.JobID, "w1", cl3.LeaseToken, CompletionResult{
		BuildHash: bh, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/aa/" + bh + "/firmware-healed.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/aa/" + bh + "/firmware.hex",
	}); !errors.Is(err, ErrCacheConflict) {
		t.Fatalf("expected ErrCacheConflict, got %v", err)
	}
	if hasHealedEvent(j3.JobID) {
		t.Fatal("rolled-back ErrCacheConflict MUST NOT leave artifact_healed event")
	}

	// 4. Valid commit -> artifact_healed written immediately before succeeded inside same commit.
	bh4 := strings.Repeat("e", 64)
	j4, _, _ := repo.CreateJob(ctx, &Job{
		JobID: "job-heal-ok", BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno",
		ArchPool: boards.PoolAVR, MaxAttempts: 3, SourceFiles: map[string]string{"sketch.ino": "4"},
	})
	cl4, err := repo.ClaimJob(ctx, j4.JobID, "w1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CompleteJob(ctx, j4.JobID, "w1", cl4.LeaseToken, CompletionResult{
		BuildHash: bh4, EnvironmentDigest: envD, ArtifactKey: "artifacts/v3/ee/" + bh4 + "/firmware-healed.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 100, FirmwareSHA256: shaGood,
		UpdateCacheIndex: true, HealedFromKey: "artifacts/v3/ee/" + bh4 + "/firmware.hex",
	}); err != nil {
		t.Fatalf("expected valid CompleteJob, got %v", err)
	}
	evs4, _ := repo.ListEvents(ctx, j4.JobID, 0)
	if len(evs4) < 2 || evs4[len(evs4)-2].EventType != "artifact_healed" || evs4[len(evs4)-1].EventType != "succeeded" {
		t.Fatalf("expected [..., artifact_healed, succeeded], got %+v", evs4)
	}
}

func TestMemoryRepositoryBoundsRetainedTerminalJobs(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	firstID := ""
	for i := 0; i < maxRetainedMemoryTerminalJobs+1; i++ {
		id := fmt.Sprintf("memory-%03d", i)
		key := fmt.Sprintf("key-%03d", i)
		if i == 0 {
			firstID = id
		}
		job, _, err := repo.CreateJob(ctx, &Job{
			JobID:          id,
			OwnerID:        "memory-test",
			IdempotencyKey: key,
			BaseFQBN:       "arduino:avr:uno",
			FullFQBN:       "arduino:avr:uno",
			ArchPool:       boards.PoolAVR,
		})
		if err != nil {
			t.Fatalf("create job %d: %v", i, err)
		}
		claim, err := repo.ClaimJob(ctx, job.JobID, "worker", time.Minute)
		if err != nil {
			t.Fatalf("claim job %d: %v", i, err)
		}
		if _, err := repo.CompleteJob(ctx, job.JobID, "worker", claim.LeaseToken, CompletionResult{}); err != nil {
			t.Fatalf("complete job %d: %v", i, err)
		}
	}
	if got := len(repo.jobs); got != maxRetainedMemoryTerminalJobs {
		t.Fatalf("retained jobs=%d, want %d", got, maxRetainedMemoryTerminalJobs)
	}
	if got := len(repo.events); got != maxRetainedMemoryTerminalJobs {
		t.Fatalf("retained event histories=%d, want %d", got, maxRetainedMemoryTerminalJobs)
	}
	if got := len(repo.idempIndex); got != maxRetainedMemoryTerminalJobs {
		t.Fatalf("retained idempotency keys=%d, want %d", got, maxRetainedMemoryTerminalJobs)
	}
	if _, err := repo.GetJob(ctx, firstID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest terminal job should be evicted, got err=%v", err)
	}
	if _, err := repo.LookupByIdempotencyKey(ctx, "memory-test", "key-000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("evicted idempotency index should be removed, got err=%v", err)
	}
}
