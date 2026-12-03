package jobs

import (
	"context"
	"log"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

// RecoverySweeper periodically scans for expired worker leases (crashed/partitioned workers),
// transitions recoverable jobs back to queued (or exhausted jobs to failed), and re-enqueues them.
type RecoverySweeper struct {
	repo     Repository
	broker   queue.Broker
	reg      *metrics.Registry
	interval time.Duration
	batch    int
	nowFunc  func() time.Time
}

func NewRecoverySweeper(repo Repository, broker queue.Broker, reg *metrics.Registry, interval time.Duration) *RecoverySweeper {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &RecoverySweeper{
		repo:     repo,
		broker:   broker,
		reg:      reg,
		interval: interval,
		batch:    100,
		nowFunc:  func() time.Time { return time.Now().UTC() },
	}
}

// SweepOnce executes one recovery pass and re-publishes all requeued jobs onto the broker.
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
		if act.Outcome == "requeued" && s.broker != nil {
			if pubErr := s.broker.PublishJob(ctx, queue.JobMessage{
				JobID:      act.JobID,
				ArchPool:   act.ArchPool,
				Attempt:    act.Attempt,
				EnqueuedAt: now,
			}); pubErr != nil {
				return actions, pubErr
			}
		}
	}
	return actions, nil
}

// Run blocks until ctx is cancelled, executing SweepOnce on every interval tick.
func (s *RecoverySweeper) Run(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if actions, err := s.SweepOnce(ctx); err != nil {
				log.Printf("recovery sweeper error: %v", err)
			} else if len(actions) > 0 {
				log.Printf("recovery sweeper processed %d expired lease(s)", len(actions))
			}
		}
	}
}
