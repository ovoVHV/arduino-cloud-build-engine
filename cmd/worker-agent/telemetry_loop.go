package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/ops"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/worker"
)

func readMemInfo() (memPct float64, freeMiB int) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	var totalKB, availKB int64
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			_, _ = fmt.Sscanf(line, "MemTotal: %d", &totalKB)
		} else if strings.HasPrefix(line, "MemAvailable:") {
			_, _ = fmt.Sscanf(line, "MemAvailable: %d", &availKB)
		}
	}
	if totalKB <= 0 {
		return 0, 0
	}
	usedKB := totalKB - availKB
	if usedKB < 0 {
		usedKB = 0
	}
	return float64(usedKB) * 100.0 / float64(totalKB), int(availKB / 1024)
}

func readProcCPUTotals() (idle, total uint64, ok bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	first, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(first)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		if i == 4 || i == 5 {
			idle += v
		}
	}
	return idle, total, total > 0
}

// startAnalyticsLoops runs:
//  1. Startup idempotent historical backfill of pre-upgrade build_jobs into permanent analytics_build_facts.
//  2. Periodic 60s durable worker/host sample persistence (survives Worker restarts).
//  3. Periodic 5-minute Beijing-time daily rollup refresh for today & yesterday.
func startAnalyticsLoops(
	ctx context.Context,
	store *analytics.Store,
	pgRepo *jobs.PostgresRepository,
	nb *queue.NATSBroker,
	monitor *ops.Monitor,
	gate *worker.PriorityCompileGate,
	workerID string,
	maxSlots int,
	tmpBase string,
) {
	if store == nil {
		return
	}
	if workerID == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "worker"
		}
		workerID = host
	}

	// 1. Startup idempotent historical backfill (tags pre-upgrade rows as historical_uncertain)
	go func() {
		bfCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		meta := store.GetMeta(bfCtx)
		var startedAt time.Time
		if raw := meta["analytics_started_at"]; raw != "" {
			if t, err := time.Parse(time.RFC3339, raw); err == nil {
				startedAt = t
			}
		}
		sum, err := store.BackfillFromBuildJobs(bfCtx, startedAt)
		if err != nil {
			log.Printf("[analytics] startup backfill warning: %v", err)
		} else {
			log.Printf("[analytics] backfill complete: scanned=%d inserted=%d skipped=%d rollup_days=%d range=%s..%s",
				sum.ScannedJobs, sum.InsertedFacts, sum.SkippedExisting, sum.RollupDaysRefreshed, sum.EarliestDay, sum.LatestDay)
		}
	}()

	// 2. Durable 60s worker telemetry sampler (fixes Worker restart history loss!)
	go func() {
		prevIdle, prevTotal, hasPrev := readProcCPUTotals()
		sample := func() {
			sCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			cpuPct := 0.0
			curIdle, curTotal, ok := readProcCPUTotals()
			if ok && hasPrev && curTotal > prevTotal {
				dt := float64(curTotal - prevTotal)
				di := float64(curIdle - prevIdle)
				cpuPct = (1.0 - di/dt) * 100.0
				if cpuPct < 0 {
					cpuPct = 0
				}
				if cpuPct > 100 {
					cpuPct = 100
				}
			}
			prevIdle, prevTotal, hasPrev = curIdle, curTotal, ok

			memPct, freeMiB := readMemInfo()
			diskPct, _ := readFSUsage("/")
			shmPath := "/dev/shm"
			if tmpBase != "" && strings.HasPrefix(tmpBase, "/dev/shm") {
				shmPath = "/dev/shm"
			}
			_, shmMB := readFSUsage(shmPath)

			pgOK := pgRepo != nil && pgRepo.Ping(sCtx) == nil
			natsOK := nb != nil && nb.Ping(sCtx) == nil

			var queueDepth, runningJobs int
			if pgRepo != nil {
				if stats, err := pgRepo.QueueStats(sCtx); err == nil {
					for _, ps := range stats {
						queueDepth += ps.Queued
						runningJobs += ps.Running
					}
				}
			}

			capSnap, cacheTotal, cacheFreed := monitor.LiveTelemetrySnapshot()
			slotLimit := capSnap.Limit
			if slotLimit <= 0 {
				slotLimit = maxSlots
			}

			store.EnqueueWorkerSample(analytics.WorkerSample{
				SampledAt:           time.Now().UTC(),
				WorkerID:            workerID,
				CPUPct:              cpuPct,
				MemPct:              memPct,
				FreeMiB:             freeMiB,
				DiskUsedPct:         diskPct,
				ShmUsedMB:           shmMB,
				SlotLimit:           slotLimit,
				SlotMax:             maxSlots,
				QueueDepth:          queueDepth,
				RunningJobs:         runningJobs,
				PGOK:                pgOK,
				NATSOK:              natsOK,
				CacheTotalBytes:     cacheTotal,
				CacheReclaimedBytes: cacheFreed,
				PressureReason:      capSnap.Reason,
			})
		}

		// Capture an immediate boot sample after 3s, then every 60s
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
			sample()
		}
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sample()
			}
		}
	}()

	// 3. Periodic 5-minute Beijing-time daily rollup refresher (handles late-arriving events idempotently)
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				rCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				now := time.Now()
				_ = store.RefreshDailyRollup(rCtx, analytics.BJDayString(now))
				_ = store.RefreshDailyRollup(rCtx, analytics.BJDayString(now.AddDate(0, 0, -1)))
				cancel()
			}
		}
	}()
}
