package jobs

import (
	"context"
	"log"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

// RecoverySweeper periodically scans for expired worker leases (crashed/partitioned workers),
// transitions recoverable jobs back to queued (writing transactional outbox entries), and
// reliably drains pending outbox dispatches onto the queue broker with exponential backoff.
type RecoverySweeper struct {
	repo           Repository
	broker         queue.Broker
	reg            *metrics.Registry
	interval       time.Duration
	outboxInterval time.Duration
	batch          int
	nowFunc        func() time.Time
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
		repo:           repo,
		broker:         broker,
		reg:            reg,
		interval:       interval,
		outboxInterval: outboxInt,
		batch:          100,
		nowFunc:        func() time.Time { return time.Now().UTC() },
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
// A publish failure on one entry records its retry backoff and continues processing the rest of the batch.
func (s *RecoverySweeper) DispatchOutboxOnce(ctx context.Context) (int, error) {
	if s.broker == nil {
		return 0, nil
	}
	ob, ok := s.repo.(OutboxStore)
	if !ok {
		return 0, nil
	}
	now := s.nowFunc()
	entries, err := ob.ListPendingOutbox(ctx, now, s.batch)
	if err != nil {
		return 0, err
	}
	dispatched := 0
	var firstErr error
	for _, entry := range entries {
		pubCtx, pubCancel := context.WithTimeout(ctx, 5*time.Second)
		pubErr := s.broker.PublishJob(pubCtx, queue.JobMessage{
			JobID:      entry.JobID,
			ArchPool:   entry.ArchPool,
			Attempt:    entry.Attempt,
			EnqueuedAt: entry.EnqueuedAt,
		})
		pubCancel()
		if pubErr != nil {
			if firstErr == nil {
				firstErr = pubErr
			}
			_ = ob.MarkOutboxFailed(ctx, entry.OutboxID, now.Add(outboxBackoff(entry.PublishTries)), pubErr.Error())
			if s.reg != nil {
				s.reg.IncCounter("acbe_outbox_dispatches_total", map[string]string{
					"arch_pool": string(entry.ArchPool),
					"outcome":   "retry",
				}, 1)
			}
			continue
		}
		_ = ob.MarkOutboxDispatched(ctx, entry.OutboxID)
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

// SweepOnce executes one recovery pass and reliably dispatches all pending outbox messages.
func (s *RecoverySweeper) SweepOnce(ctx context.Context) ([]RecoveryAction, error) {
	now := s.nowFunc()
	actions, err := s.repo.RecoverExpiredLeases(ctx, now, s.batch)
	if err != nil {
		return nil, err
	}
	for _, act := range actions {
		if s.reg != nil {
			s.reg.IncCounter("acbe_lease_recoveries_total", map[string]string{
				"arch_pool": string(act.ArchPool),
				"outcome":   act.Outcome,
			}, 1)
		}
	}
	if _, hasOutbox := s.repo.(OutboxStore); hasOutbox {
		if _, dispErr := s.DispatchOutboxOnce(ctx); dispErr != nil {
			return actions, dispErr
		}
		return actions, nil
	}
	var firstErr error
	for _, act := range actions {
		if act.Outcome == "requeued" && s.broker != nil {
			if pubErr := s.broker.PublishJob(ctx, queue.JobMessage{
				JobID:      act.JobID,
				ArchPool:   act.ArchPool,
				Attempt:    act.Attempt,
				EnqueuedAt: now,
			}); pubErr != nil && firstErr == nil {
				firstErr = pubErr
			}
		}
	}
	return actions, firstErr
}

// Run blocks until ctx is cancelled, executing expired-lease recovery and outbox dispatch relays.
func (s *RecoverySweeper) Run(ctx context.Context) {
	// Immediately flush any stranded outbox entries left over from a prior crash/restart.
	if n, err := s.DispatchOutboxOnce(ctx); err != nil {
		log.Printf("outbox startup dispatch error: %v", err)
	} else if n > 0 {
		log.Printf("outbox startup relay dispatched %d pending job(s)", n)
	}

	leaseTicker := time.NewTicker(s.interval)
	defer leaseTicker.Stop()
	outboxTicker := time.NewTicker(s.outboxInterval)
	defer outboxTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-outboxTicker.C:
			if n, err := s.DispatchOutboxOnce(ctx); err != nil {
				log.Printf("outbox dispatch error: %v", err)
			} else if n > 0 {
				log.Printf("outbox relay dispatched %d pending job(s)", n)
			}
		case <-leaseTicker.C:
			if actions, err := s.SweepOnce(ctx); err != nil {
				log.Printf("recovery sweeper error: %v", err)
			} else if len(actions) > 0 {
				log.Printf("recovery sweeper processed %d expired lease(s)", len(actions))
			}
		}
	}
}
