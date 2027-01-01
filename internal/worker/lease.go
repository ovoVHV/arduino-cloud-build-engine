package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

// Database time is authoritative. Use a monotonic local budget only to stop
// wasting a slot if the database is unavailable, never to authorize writes.
func (a *Agent) watchLease(ctx context.Context, cancel context.CancelFunc, claim *jobs.LeaseClaim, del queue.Delivery) (*atomic.Bool, func()) {
	var lost atomic.Bool
	done := make(chan struct{})
	until := time.Now().Add(a.cfg.LeaseDuration)
	go func() {
		defer close(done)
		tick := time.NewTicker(a.cfg.HeartbeatInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			started := time.Now()
			if started.Before(until) {
				renewCtx, stop := context.WithTimeout(ctx, min(until.Sub(started), a.cfg.HeartbeatInterval))
				_, err := a.cfg.Repo.RenewLease(renewCtx, claim.Job.JobID, a.cfg.WorkerID, claim.LeaseToken, a.cfg.LeaseDuration)
				stop()
				if ctx.Err() != nil {
					return
				}
				if err == nil {
					until = started.Add(a.cfg.LeaseDuration)
					_ = del.InProgress()
					continue
				}
				if !errors.Is(err, jobs.ErrLeaseMismatch) && time.Now().Before(until) {
					continue
				}
			}
			lost.Store(true)
			cancel()
			return
		}
	}()
	return &lost, func() { cancel(); <-done }
}

// An uncertain commit is not a successful delivery. Redelivery rechecks DB
// status; a still-running attempt is fenced and recovered by the lease sweeper.
func (a *Agent) settleWriteError(job *jobs.Job, del queue.Delivery, err error) {
	if errors.Is(err, jobs.ErrLeaseMismatch) || errors.Is(err, jobs.ErrNotFound) {
		_ = del.Ack()
		return
	}
	a.cfg.Metrics.IncCounter("acbe_job_write_retries_total", map[string]string{"arch_pool": string(job.ArchPool)}, 1)
	_ = del.Nak(2 * time.Second)
}
