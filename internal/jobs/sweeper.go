package jobs

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

// RecoverySweeper periodically scans for expired worker leases (crashed/partitioned workers),
// reconciles long-unclaimed queued jobs (e.g. JetStream MaxDeliver exhaustion during transient DB outages),
// and runs an independent Outbox Relay loop with bounded round duration and failure-time backoff.
type RecoverySweeper struct {
	repo                Repository
	broker              queue.Broker
	reg                 *metrics.Registry
	interval            time.Duration
	outboxInterval      time.Duration
	outboxRoundBudget   time.Duration
	recoveryRoundBudget time.Duration
	staleQueuedAge      time.Duration
	batch               int
	nowFunc             func() time.Time
}

func NewRecoverySweeper(repo Repository, broker queue.Broker, reg *metrics.Registry, interval time.Duration) *RecoverySweeper {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	outboxInt := time.Second
	if interval < outboxInt {
		outboxInt = interval
	}
	return &RecoverySweeper{
		repo:                repo,
		broker:              broker,
		reg:                 reg,
		interval:            interval,
		outboxInterval:      outboxInt,
		outboxRoundBudget:   10 * time.Second,
		recoveryRoundBudget: 10 * time.Second,
		staleQueuedAge:      60 * time.Second,
		batch:               100,
		nowFunc:             func() time.Time { return time.Now().UTC() },
	}
}

// SetStaleQueuedAge overrides the age threshold after which an unclaimed queued job
// without a pending outbox row is reconciled back into the outbox (default 60s).
func (s *RecoverySweeper) SetStaleQueuedAge(d time.Duration) {
	if d > 0 {
		s.staleQueuedAge = d
	}
}

func outboxBackoff(tries int) time.Duration {
	if tries < 0 {
		tries = 0
	}
	if tries > 5 {
		tries = 5
	}
	d := time.Second << uint(tries)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// DispatchOutboxOnce drains pending transactional outbox entries onto the queue broker.
// A single roundCtx deadline bounded by outboxRoundBudget constrains the entire round —
// including ListPendingOutbox, PublishJob, and MarkOutboxDispatched/MarkOutboxFailed —
// so neither a slow database nor a down broker can stall the relay past budget.
func (s *RecoverySweeper) DispatchOutboxOnce(ctx context.Context) (int, error) {
	if s.broker == nil {
		return 0, nil
	}
	ob, ok := s.repo.(OutboxStore)
	if !ok {
		return 0, nil
	}
	budget := s.outboxRoundBudget
	if budget <= 0 {
		budget = 10 * time.Second
	}
	roundCtx, roundCancel := context.WithTimeout(ctx, budget)
	defer roundCancel()
	roundDeadline, _ := roundCtx.Deadline()

	roundStart := s.nowFunc()
	entries, err := ob.ListPendingOutbox(roundCtx, roundStart, s.batch)
	if err != nil {
		return 0, err
	}

	writeReserve := budget / 5
	if writeReserve > 2*time.Second {
		writeReserve = 2 * time.Second
	}
	dispatched := 0
	var firstErr error
	for _, entry := range entries {
		if roundCtx.Err() != nil {
			if firstErr == nil && dispatched == 0 {
				firstErr = roundCtx.Err()
			}
			break
		}
		rem := time.Until(roundDeadline)
		if rem <= 0 {
			if firstErr == nil && dispatched == 0 {
				firstErr = context.DeadlineExceeded
			}
			break
		}
		if (dispatched > 0 || firstErr != nil) && rem <= writeReserve {
			break
		}
		pubTimeout := 5 * time.Second
		pubCap := rem
		if rem > writeReserve {
			pubCap = rem - writeReserve
		}
		if pubCap < pubTimeout {
			pubTimeout = pubCap
		}
		pubCtx, pubCancel := context.WithTimeout(roundCtx, pubTimeout)
		pubErr := s.broker.PublishJob(pubCtx, queue.JobMessage{
			JobID:       entry.JobID,
			ArchPool:    entry.ArchPool,
			CoreVersion: entry.CoreVersion,
			BaseFQBN:    entry.BaseFQBN,
			Attempt:     entry.Attempt,
			EnqueuedAt:  entry.EnqueuedAt,
		})
		pubCancel()
		if pubErr != nil {
			if firstErr == nil {
				firstErr = pubErr
			}
			failNow := s.nowFunc()
			if wbErr := ob.MarkOutboxFailed(roundCtx, entry.OutboxID, failNow.Add(outboxBackoff(entry.PublishTries)), pubErr.Error()); wbErr != nil {
				if roundCtx.Err() != nil {
					break
				}
			}
			if s.reg != nil {
				s.reg.IncCounter("acbe_outbox_dispatches_total", map[string]string{
					"arch_pool": string(entry.ArchPool),
					"outcome":   "retry",
				}, 1)
			}
			continue
		}
		if wbErr := ob.MarkOutboxDispatched(roundCtx, entry.OutboxID); wbErr != nil {
			if firstErr == nil {
				firstErr = wbErr
			}
			if roundCtx.Err() != nil {
				break
			}
			continue
		}
		dispatched++
		if s.reg != nil {
			s.reg.IncCounter("acbe_outbox_dispatches_total", map[string]string{
				"arch_pool": string(entry.ArchPool),
				"outcome":   "ok",
			}, 1)
		}
	}
	return dispatched, firstErr
}

// ReconcileStaleQueuedOnce finds queued jobs that have gone unclaimed past staleQueuedAge
// (or their per-job exponential backoff window) with no pending outbox row and re-enqueues them.
func (s *RecoverySweeper) ReconcileStaleQueuedOnce(ctx context.Context) (int, error) {
	ob, ok := s.repo.(OutboxStore)
	if !ok || s.staleQueuedAge <= 0 {
		return 0, nil
	}
	now := s.nowFunc()
	n, err := ob.ReconcileStaleQueuedJobs(ctx, s.staleQueuedAge, now, s.batch)
	if err != nil {
		return 0, err
	}
	if n > 0 && s.reg != nil {
		s.reg.IncCounter("acbe_stale_queued_reconciled_total", nil, float64(n))
	}
	return n, nil
}

// recoverLeasesAndReconcile runs DB-only lease recovery and stale-queued reconciliation
// under a bounded per-round deadline without ever blocking on queue broker network I/O.
func (s *RecoverySweeper) recoverLeasesAndReconcile(ctx context.Context) ([]RecoveryAction, int, error) {
	recBudget := s.recoveryRoundBudget
	if recBudget <= 0 {
		recBudget = 10 * time.Second
	}
	recCtx, recCancel := context.WithTimeout(ctx, recBudget)
	defer recCancel()

	now := s.nowFunc()
	actions, err := s.repo.RecoverExpiredLeases(recCtx, now, s.batch)
	if err != nil {
		return nil, 0, err
	}
	for _, act := range actions {
		if s.reg != nil {
			s.reg.IncCounter("acbe_lease_recoveries_total", map[string]string{
				"arch_pool": string(act.ArchPool),
				"outcome":   act.Outcome,
			}, 1)
		}
	}
	reconciled, recErr := s.ReconcileStaleQueuedOnce(recCtx)
	return actions, reconciled, recErr
}

// SweepOnce executes one recovery + stale-queued reconciliation pass and dispatches pending outbox messages.
func (s *RecoverySweeper) SweepOnce(ctx context.Context) ([]RecoveryAction, error) {
	actions, _, err := s.recoverLeasesAndReconcile(ctx)
	if err != nil {
		return actions, err
	}
	if _, hasOutbox := s.repo.(OutboxStore); hasOutbox {
		if _, dispErr := s.DispatchOutboxOnce(ctx); dispErr != nil {
			return actions, dispErr
		}
		return actions, nil
	}
	now := s.nowFunc()
	var firstErr error
	for _, act := range actions {
		if act.Outcome == "requeued" && s.broker != nil {
			job, err := s.repo.GetJob(ctx, act.JobID)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if pubErr := s.broker.PublishJob(ctx, queue.JobMessage{
				JobID:       act.JobID,
				ArchPool:    act.ArchPool,
				CoreVersion: job.CoreVersion,
				BaseFQBN:    job.BaseFQBN,
				Attempt:     act.Attempt,
				EnqueuedAt:  now,
			}); pubErr != nil && firstErr == nil {
				firstErr = pubErr
			}
		}
	}
	return actions, firstErr
}

// Run blocks until ctx is cancelled, running lease recovery + stale-queued reconciliation and
// the Outbox Relay on two independent loops so broker timeouts can never stall lease recovery.
func (s *RecoverySweeper) Run(ctx context.Context) {
	var wg sync.WaitGroup

	// Loop 1: Outbox Relay (isolated from lease recovery)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if n, err := s.DispatchOutboxOnce(ctx); err != nil {
			log.Printf("outbox startup dispatch error: %v", err)
		} else if n > 0 {
			log.Printf("outbox startup relay dispatched %d pending job(s)", n)
		}
		ticker := time.NewTicker(s.outboxInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n, err := s.DispatchOutboxOnce(ctx); err != nil {
					log.Printf("outbox dispatch error: %v", err)
				} else if n > 0 {
					log.Printf("outbox relay dispatched %d pending job(s)", n)
				}
			}
		}
	}()

	// Loop 2: Expired-lease recovery + stale-queued job reconciliation (DB-only, never blocked by broker)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, hasOutbox := s.repo.(OutboxStore); hasOutbox {
					actions, reconciled, err := s.recoverLeasesAndReconcile(ctx)
					if err != nil {
						log.Printf("recovery sweeper error: %v", err)
					} else {
						if len(actions) > 0 {
							log.Printf("recovery sweeper processed %d expired lease(s)", len(actions))
						}
						if reconciled > 0 {
							log.Printf("recovery sweeper reconciled %d stale queued job(s) into outbox", reconciled)
						}
					}
				} else {
					actions, err := s.SweepOnce(ctx)
					if err != nil {
						log.Printf("recovery sweeper error: %v", err)
					} else if len(actions) > 0 {
						log.Printf("recovery sweeper processed %d expired lease(s)", len(actions))
					}
				}
			}
		}
	}()

	wg.Wait()
}
