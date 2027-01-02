package jobs

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// MemoryRepository is a concurrency-safe in-memory implementation of Repository
// matching exact PostgreSQL state-machine, lease-fencing, event-seq, and recovery semantics.
const maxRetainedMemoryTerminalJobs = 128

type memOutboxRow struct {
	entry       OutboxEntry
	nextRetryAt time.Time
	lastError   string
}

type memReconcileState struct {
	count  int
	nextAt time.Time
}

type MemoryRepository struct {
	mu            sync.RWMutex
	jobs          map[string]*Job
	idempIndex    map[string]string // idempotency_key -> job_id
	events        map[string][]JobEvent
	nextSeq       int64
	lastCreatedAt time.Time
	cache         map[string]*ArtifactCacheEntry
	outbox        map[int64]*memOutboxRow
	reconcile     map[string]memReconcileState
	nextOutboxID  int64
	watchers      map[string]map[chan struct{}]struct{}
	surveys       map[string]SurveyAnswer
	libRequests   []*LibraryRequest
	nextLibReqID  int64
	nowFunc       func() time.Time
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		jobs:       make(map[string]*Job),
		idempIndex: make(map[string]string),
		events:     make(map[string][]JobEvent),
		cache:      make(map[string]*ArtifactCacheEntry),
		outbox:     make(map[int64]*memOutboxRow),
		reconcile:  make(map[string]memReconcileState),
		watchers:   make(map[string]map[chan struct{}]struct{}),
		nowFunc:    func() time.Time { return time.Now().UTC() },
	}
}

func (m *MemoryRepository) WatchJobEvents(_ context.Context, jobID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	if m.watchers == nil {
		m.watchers = make(map[string]map[chan struct{}]struct{})
	}
	set := m.watchers[jobID]
	if set == nil {
		set = make(map[chan struct{}]struct{})
		m.watchers[jobID] = set
	}
	set[ch] = struct{}{}
	m.mu.Unlock()
	unsub := func() {
		m.mu.Lock()
		if set := m.watchers[jobID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(m.watchers, jobID)
			}
		}
		m.mu.Unlock()
	}
	return ch, unsub
}

func (m *MemoryRepository) Ping(ctx context.Context) error {
	return ctx.Err()
}

func (m *MemoryRepository) enqueueOutboxLocked(jobID string, pool boards.ArchPool, attempt int, enqueuedAt, nextRetryAt time.Time) {
	m.nextOutboxID++
	id := m.nextOutboxID
	m.outbox[id] = &memOutboxRow{
		entry: OutboxEntry{
			OutboxID:   id,
			JobID:      jobID,
			ArchPool:   pool,
			Attempt:    attempt,
			EnqueuedAt: enqueuedAt,
		},
		nextRetryAt: nextRetryAt,
	}
}

func (m *MemoryRepository) deleteOutboxByJobLocked(jobID string) {
	for id, row := range m.outbox {
		if row.entry.JobID == jobID {
			delete(m.outbox, id)
		}
	}
}

func (m *MemoryRepository) pruneTerminalJobsLocked() {
	terminalCount := 0
	for _, j := range m.jobs {
		if j.Status.IsTerminal() {
			terminalCount++
		}
	}
	for terminalCount > maxRetainedMemoryTerminalJobs {
		oldestID := ""
		var oldestAt time.Time
		for id, j := range m.jobs {
			if !j.Status.IsTerminal() || len(m.watchers[id]) != 0 {
				continue
			}
			finishedAt := j.UpdatedAt
			if j.FinishedAt != nil {
				finishedAt = *j.FinishedAt
			}
			if oldestID == "" || finishedAt.Before(oldestAt) || (finishedAt.Equal(oldestAt) && id < oldestID) {
				oldestID, oldestAt = id, finishedAt
			}
		}
		if oldestID == "" {
			return
		}
		j := m.jobs[oldestID]
		delete(m.jobs, oldestID)
		delete(m.events, oldestID)
		delete(m.reconcile, oldestID)
		m.deleteOutboxByJobLocked(oldestID)
		if j.IdempotencyKey != "" {
			key := scopedIdempKey(j.OwnerID, j.IdempotencyKey)
			if m.idempIndex[key] == oldestID {
				delete(m.idempIndex, key)
			}
		}
		terminalCount--
	}
}

func (m *MemoryRepository) now() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (m *MemoryRepository) appendEventLocked(jobID, eventType string, payload any, ts time.Time) (*JobEvent, error) {
	raw, err := marshalEventPayload(payload)
	if err != nil {
		return nil, err
	}
	m.nextSeq++
	ev := JobEvent{
		Seq:       m.nextSeq,
		JobID:     jobID,
		EventType: eventType,
		Payload:   raw,
		CreatedAt: ts,
	}
	m.events[jobID] = append(m.events[jobID], ev)
	for ch := range m.watchers[jobID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return &ev, nil
}

func scopedIdempKey(ownerID, key string) string {
	return ownerID + "\x00" + key
}

func (m *MemoryRepository) CreateJob(ctx context.Context, in *Job) (*Job, bool, error) {
	return m.CreateJobWithLimits(ctx, in, CreateLimits{})
}

func (m *MemoryRepository) CreateJobWithLimits(ctx context.Context, in *Job, limits CreateLimits) (*Job, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if in == nil || strings.TrimSpace(in.JobID) == "" {
		return nil, false, fmt.Errorf("jobs: JobID is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if in.IdempotencyKey != "" {
		sk := scopedIdempKey(in.OwnerID, in.IdempotencyKey)
		if existingID, ok := m.idempIndex[sk]; ok {
			existing := m.jobs[existingID]
			if existing.RequestHash != "" && in.RequestHash != "" && existing.RequestHash != in.RequestHash {
				return nil, false, ErrIdempotencyConflict
			}
			return existing.Clone(), false, nil
		}
	}
	if _, exists := m.jobs[in.JobID]; exists {
		return nil, false, ErrDuplicateJob
	}

	if limits.MaxActivePerOwner > 0 {
		active := 0
		for _, j := range m.jobs {
			if j.OwnerID == in.OwnerID && (j.Status == StatusQueued || j.Status == StatusRunning) {
				active++
			}
		}
		if active >= limits.MaxActivePerOwner {
			return nil, false, ErrOwnerActiveLimit
		}
	}
	if limits.MaxQueueDepth > 0 {
		queued := 0
		for _, j := range m.jobs {
			if j.Status == StatusQueued {
				queued++
			}
		}
		if queued >= limits.MaxQueueDepth {
			return nil, false, ErrQueueFull
		}
	}

	ts := m.now()
	if !ts.After(m.lastCreatedAt) {
		ts = m.lastCreatedAt.Add(time.Nanosecond)
	}
	m.lastCreatedAt = ts
	cp := in.Clone()
	cp.Status = StatusQueued
	if cp.MaxAttempts <= 0 {
		cp.MaxAttempts = DefaultMaxAttempts
	}
	cp.Attempt = 0
	cp.CreatedAt = ts
	cp.UpdatedAt = ts

	m.jobs[cp.JobID] = cp
	if cp.IdempotencyKey != "" {
		m.idempIndex[scopedIdempKey(cp.OwnerID, cp.IdempotencyKey)] = cp.JobID
	}
	_, _ = m.appendEventLocked(cp.JobID, "queued", map[string]any{
		"status":    cp.Status,
		"arch_pool": cp.ArchPool,
		"fqbn":      cp.FullFQBN,
	}, ts)
	m.enqueueOutboxLocked(cp.JobID, cp.ArchPool, 0, ts, ts)
	return cp.Clone(), true, nil
}

func (m *MemoryRepository) LookupByIdempotencyKey(ctx context.Context, ownerID, idempotencyKey string) (*Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if idempotencyKey == "" {
		return nil, ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.idempIndex[scopedIdempKey(ownerID, idempotencyKey)]
	if !ok {
		return nil, ErrNotFound
	}
	return m.jobs[id].Clone(), nil
}

func (m *MemoryRepository) CountActiveByOwner(ctx context.Context, ownerID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, j := range m.jobs {
		if j.OwnerID == ownerID && (j.Status == StatusQueued || j.Status == StatusRunning) {
			n++
		}
	}
	return n, nil
}

func (m *MemoryRepository) GetJob(ctx context.Context, jobID string) (*Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return nil, ErrNotFound
	}
	return j.Clone(), nil
}

func (m *MemoryRepository) ClaimJob(ctx context.Context, jobID, workerID string, leaseDuration time.Duration) (*LeaseClaim, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workerID) == "" || leaseDuration <= 0 {
		return nil, fmt.Errorf("jobs: workerID and positive leaseDuration are required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	j, ok := m.jobs[jobID]
	if !ok {
		return nil, ErrNotFound
	}
	if j.Status != StatusQueued {
		return nil, fmt.Errorf("%w: cannot claim job %s in status %s", ErrInvalidTransition, jobID, j.Status)
	}

	ts := m.now()
	exp := ts.Add(leaseDuration)
	tok := NewLeaseToken()

	j.Status = StatusRunning
	j.Attempt++
	j.WorkerID = workerID
	j.LeaseToken = tok
	j.LeaseExpiresAt = &exp
	if j.StartedAt == nil {
		started := ts
		j.StartedAt = &started
	}
	j.UpdatedAt = ts
	m.deleteOutboxByJobLocked(jobID)
	delete(m.reconcile, jobID)

	_, _ = m.appendEventLocked(jobID, "started", map[string]any{
		"status":           j.Status,
		"worker_id":        workerID,
		"attempt":          j.Attempt,
		"lease_expires_at": exp,
	}, ts)

	return &LeaseClaim{
		Job:            j.Clone(),
		LeaseToken:     tok,
		LeaseExpiresAt: exp,
	}, nil
}

func (m *MemoryRepository) RenewLease(ctx context.Context, jobID, workerID, leaseToken string, leaseDuration time.Duration) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	if leaseDuration <= 0 {
		return time.Time{}, fmt.Errorf("jobs: leaseDuration must be positive")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	j, ok := m.jobs[jobID]
	if !ok {
		return time.Time{}, ErrNotFound
	}
	if !j.liveLease(workerID, leaseToken, m.now()) {
		return time.Time{}, ErrLeaseMismatch
	}
	ts := m.now()
	exp := ts.Add(leaseDuration)
	j.LeaseExpiresAt = &exp
	j.UpdatedAt = ts
	return exp, nil
}

func (j *Job) liveLease(workerID, token string, now time.Time) bool {
	return j.Status == StatusRunning && j.WorkerID == workerID && j.LeaseToken == token &&
		j.LeaseExpiresAt != nil && j.LeaseExpiresAt.After(now)
}

func (c *LeaseClaim) eventPayload(payload map[string]any) map[string]any {
	out := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		out[k] = v
	}
	out["attempt"] = c.Job.Attempt
	return out
}

func (m *MemoryRepository) AppendEvent(ctx context.Context, claim *LeaseClaim, eventType string, payload map[string]any) (*JobEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if claim == nil || claim.Job == nil {
		return nil, ErrLeaseMismatch
	}
	j := m.jobs[claim.Job.JobID]
	now := m.now()
	if j == nil || !j.liveLease(claim.Job.WorkerID, claim.LeaseToken, now) || claim.Job.Attempt != j.Attempt {
		return nil, ErrLeaseMismatch
	}
	return m.appendEventLocked(j.JobID, eventType, claim.eventPayload(payload), now)
}

func (m *MemoryRepository) ListEvents(ctx context.Context, jobID string, afterSeq int64) ([]JobEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.jobs[jobID]; !ok {
		return nil, ErrNotFound
	}
	evs := m.events[jobID]
	var out []JobEvent
	for _, e := range evs {
		if e.Seq > afterSeq {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *MemoryRepository) CompleteJob(ctx context.Context, jobID, workerID, leaseToken string, res CompletionResult) (*Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	j, ok := m.jobs[jobID]
	if !ok {
		return nil, ErrNotFound
	}
	if !j.liveLease(workerID, leaseToken, m.now()) {
		return nil, ErrLeaseMismatch
	}

	if res.CoreVersion != "" && j.CoreVersion != "" && res.CoreVersion != j.CoreVersion {
		return nil, ErrLeaseMismatch
	}
	ts := m.now()
	if res.UpdateCacheIndex && res.BuildHash != "" && res.ArtifactKey != "" && res.FirmwareSHA256 != "" && res.FirmwareSize > 0 {
		if existing, exists := m.cache[res.BuildHash]; exists {
			if existing.FirmwareSHA256 != res.FirmwareSHA256 || existing.FirmwareSize != res.FirmwareSize {
				return nil, fmt.Errorf("%w: build_hash=%s", ErrCacheConflict, res.BuildHash)
			}
			if existing.ArtifactKey != res.ArtifactKey {
				existing.ArtifactKey = res.ArtifactKey
				existing.LinkMode = res.LinkMode
			}
		} else {
			m.cache[res.BuildHash] = &ArtifactCacheEntry{
				LinkMode:          res.LinkMode,
				BuildHash:         res.BuildHash,
				BaseFQBN:          j.BaseFQBN,
				FullFQBN:          j.FullFQBN,
				ArchPool:          j.ArchPool,
				EnvironmentDigest: res.EnvironmentDigest,
				ArtifactKey:       res.ArtifactKey,
				FirmwareName:      res.FirmwareName,
				FirmwareSize:      res.FirmwareSize,
				FirmwareSHA256:    res.FirmwareSHA256,
				PartitionSHA256:   res.PartitionSHA256,
				FlashBytes:        res.FlashBytes,
				FlashMaxBytes:     res.FlashMaxBytes,
				RAMBytes:          res.RAMBytes,
				RAMMaxBytes:       res.RAMMaxBytes,
				CreatedAt:         ts,
			}
		}
	}

	j.Status = StatusSucceeded
	if res.CoreVersion != "" {
		j.CoreVersion = res.CoreVersion
	}
	j.LeaseExpiresAt = nil
	j.LeaseToken = ""
	j.BuildHash = res.BuildHash
	j.EnvironmentDigest = res.EnvironmentDigest
	j.CacheHit = res.CacheHit
	j.ArtifactKey = res.ArtifactKey
	j.FirmwareName = res.FirmwareName
	j.FirmwareSize = res.FirmwareSize
	j.FirmwareSHA256 = res.FirmwareSHA256
	j.PartitionSHA256 = res.PartitionSHA256
	j.FlashBytes = res.FlashBytes
	j.FlashMaxBytes = res.FlashMaxBytes
	j.RAMBytes = res.RAMBytes
	j.RAMMaxBytes = res.RAMMaxBytes
	j.CompileMS = res.CompileMS
	j.LinkMode = res.LinkMode
	j.LogTail = res.LogTail
	j.LogTruncated = res.LogTruncated
	j.ErrorMessage = ""
	fin := ts
	j.FinishedAt = &fin
	j.UpdatedAt = ts

	if res.HealedFromKey != "" {
		_, _ = m.appendEventLocked(jobID, "artifact_healed", map[string]any{
			"old_key": res.HealedFromKey,
			"new_key": j.ArtifactKey,
			"sha256":  j.FirmwareSHA256,
		}, ts)
	}

	_, _ = m.appendEventLocked(jobID, "succeeded", successEventPayload(j), ts)
	m.pruneTerminalJobsLocked()
	return j.Clone(), nil
}

func (m *MemoryRepository) FailJob(ctx context.Context, jobID, workerID, leaseToken string, res FailureResult) (*Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	j, ok := m.jobs[jobID]
	if !ok {
		return nil, ErrNotFound
	}
	if !j.liveLease(workerID, leaseToken, m.now()) {
		return nil, ErrLeaseMismatch
	}

	ts := m.now()
	j.LeaseExpiresAt = nil
	j.LeaseToken = ""
	j.CompileMS = res.CompileMS
	j.LogTail = res.LogTail
	j.LogTruncated = res.LogTruncated
	j.ErrorMessage = res.ErrorMessage
	j.UpdatedAt = ts

	if res.Retryable && j.Attempt < j.MaxAttempts {
		j.Status = StatusQueued
		j.WorkerID = ""
		_, _ = m.appendEventLocked(jobID, "requeued", map[string]any{
			"status":  j.Status,
			"attempt": j.Attempt,
			"reason":  res.ErrorMessage,
		}, ts)
		m.enqueueOutboxLocked(j.JobID, j.ArchPool, j.Attempt, ts, ts.Add(5*time.Second))
		delete(m.reconcile, j.JobID)
		return j.Clone(), nil
	}

	j.Status = StatusFailed
	fin := ts
	j.FinishedAt = &fin
	_, _ = m.appendEventLocked(jobID, "failed", map[string]any{
		"status":        j.Status,
		"attempt":       j.Attempt,
		"error_message": j.ErrorMessage,
	}, ts)
	m.pruneTerminalJobsLocked()
	return j.Clone(), nil
}

func (m *MemoryRepository) CancelJob(ctx context.Context, jobID, reason string) (*Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	j, ok := m.jobs[jobID]
	if !ok {
		return nil, ErrNotFound
	}
	if j.Status.IsTerminal() {
		return nil, fmt.Errorf("%w: job %s is already terminal (%s)", ErrInvalidTransition, jobID, j.Status)
	}
	ts := m.now()
	j.Status = StatusCancelled
	j.LeaseToken = ""
	j.LeaseExpiresAt = nil
	j.ErrorMessage = reason
	fin := ts
	j.FinishedAt = &fin
	j.UpdatedAt = ts
	m.deleteOutboxByJobLocked(jobID)
	delete(m.reconcile, jobID)

	_, _ = m.appendEventLocked(jobID, "cancelled", map[string]any{
		"status": j.Status,
		"reason": reason,
	}, ts)
	m.pruneTerminalJobsLocked()
	return j.Clone(), nil
}

func (m *MemoryRepository) RecoverExpiredLeases(ctx context.Context, now time.Time, limit int) ([]RecoveryAction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var actions []RecoveryAction
	for _, j := range m.jobs {
		if len(actions) >= limit {
			break
		}
		if j.Status != StatusRunning || j.LeaseExpiresAt == nil || j.LeaseExpiresAt.After(now) {
			continue
		}
		j.LeaseToken = ""
		j.LeaseExpiresAt = nil
		j.WorkerID = ""
		j.UpdatedAt = now

		if j.Attempt < j.MaxAttempts {
			j.Status = StatusQueued
			j.ErrorMessage = "worker lease expired; automatically requeued"
			_, _ = m.appendEventLocked(j.JobID, "requeued", map[string]any{
				"status":  j.Status,
				"attempt": j.Attempt,
				"reason":  "lease_expired",
			}, now)
			m.enqueueOutboxLocked(j.JobID, j.ArchPool, j.Attempt, now, now)
			delete(m.reconcile, j.JobID)
			actions = append(actions, RecoveryAction{
				JobID:    j.JobID,
				ArchPool: j.ArchPool,
				Attempt:  j.Attempt,
				Outcome:  "requeued",
			})
		} else {
			j.Status = StatusFailed
			j.ErrorMessage = "worker lease expired after max attempts"
			fin := now
			j.FinishedAt = &fin
			_, _ = m.appendEventLocked(j.JobID, "failed", map[string]any{
				"status":        j.Status,
				"attempt":       j.Attempt,
				"error_message": j.ErrorMessage,
			}, now)
			actions = append(actions, RecoveryAction{
				JobID:    j.JobID,
				ArchPool: j.ArchPool,
				Attempt:  j.Attempt,
				Outcome:  "exhausted_failed",
			})
		}
	}
	m.pruneTerminalJobsLocked()
	return actions, nil
}

func (m *MemoryRepository) LookupCache(ctx context.Context, buildHash string) (*ArtifactCacheEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.cache[buildHash]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *e
	return &cp, nil
}

func (m *MemoryRepository) PutCacheEntry(ctx context.Context, entry *ArtifactCacheEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if entry == nil || entry.BuildHash == "" {
		return fmt.Errorf("jobs: invalid cache entry")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, exists := m.cache[entry.BuildHash]; exists {
		if existing.FirmwareSHA256 == entry.FirmwareSHA256 && existing.FirmwareSize == entry.FirmwareSize && existing.ArtifactKey == entry.ArtifactKey {
			return nil
		}
		return fmt.Errorf("%w: build_hash=%s", ErrCacheConflict, entry.BuildHash)
	}
	cp := *entry
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = m.now()
	}
	m.cache[entry.BuildHash] = &cp
	return nil
}

func (m *MemoryRepository) InvalidateCacheEntry(ctx context.Context, buildHash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.cache, buildHash)
	return nil
}

func (m *MemoryRepository) InvalidateCacheEntryIfKey(ctx context.Context, buildHash, artifactKey string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.cache[buildHash]; ok && existing.ArtifactKey == artifactKey {
		delete(m.cache, buildHash)
		return true, nil
	}
	return false, nil
}

func (m *MemoryRepository) QueueStats(ctx context.Context) (map[boards.ArchPool]PoolQueueStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[boards.ArchPool]PoolQueueStats)
	for _, j := range m.jobs {
		if j.Status != StatusQueued && j.Status != StatusRunning {
			continue
		}
		st := out[j.ArchPool]
		if j.Status == StatusQueued {
			st.Queued++
		} else {
			st.Running++
		}
		out[j.ArchPool] = st
	}
	return out, nil
}

func (m *MemoryRepository) QueuePosition(ctx context.Context, jobID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	target, ok := m.jobs[jobID]
	if !ok {
		return 0, ErrNotFound
	}
	if target.Status != StatusQueued {
		return 0, nil
	}
	pos := 1
	for _, j := range m.jobs {
		if j.Status == StatusQueued && j.ArchPool == target.ArchPool &&
			(j.CreatedAt.Before(target.CreatedAt) || (j.CreatedAt.Equal(target.CreatedAt) && j.JobID < target.JobID)) {
			pos++
		}
	}
	return pos, nil
}

func (m *MemoryRepository) ListPendingOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []*memOutboxRow
	for id, row := range m.outbox {
		j, ok := m.jobs[row.entry.JobID]
		if !ok || j.Status != StatusQueued {
			delete(m.outbox, id)
			continue
		}
		if !row.nextRetryAt.After(now) {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].nextRetryAt.Equal(rows[j].nextRetryAt) {
			return rows[i].nextRetryAt.Before(rows[j].nextRetryAt)
		}
		return rows[i].entry.OutboxID < rows[j].entry.OutboxID
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]OutboxEntry, 0, len(rows))
	for _, r := range rows {
		entry := r.entry
		entry.CoreVersion = m.jobs[entry.JobID].CoreVersion
		entry.BaseFQBN = m.jobs[entry.JobID].BaseFQBN
		out = append(out, entry)
	}
	return out, nil
}

func (m *MemoryRepository) MarkOutboxDispatched(ctx context.Context, outboxID int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.outbox, outboxID)
	return nil
}

func (m *MemoryRepository) MarkOutboxDispatchedByJob(ctx context.Context, jobID string, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, row := range m.outbox {
		if row.entry.JobID == jobID && row.entry.Attempt == attempt {
			delete(m.outbox, id)
		}
	}
	return nil
}

func (m *MemoryRepository) MarkOutboxFailed(ctx context.Context, outboxID int64, nextRetryAt time.Time, errMsg string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if row, ok := m.outbox[outboxID]; ok {
		row.entry.PublishTries++
		row.nextRetryAt = nextRetryAt
		row.lastError = errMsg
	}
	return nil
}

func (m *MemoryRepository) ReconcileStaleQueuedJobs(ctx context.Context, staleAge time.Duration, now time.Time, limit int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if staleAge <= 0 {
		return 0, nil
	}
	if limit <= 0 {
		limit = 100
	}
	cutoff := now.Add(-staleAge)
	m.mu.Lock()
	defer m.mu.Unlock()

	hasPending := make(map[string]bool, len(m.outbox))
	for _, row := range m.outbox {
		hasPending[row.entry.JobID] = true
	}
	type cand struct {
		job       *Job
		eligibleT time.Time
		count     int
	}
	var cands []cand
	for _, j := range m.jobs {
		if j.Status != StatusQueued || hasPending[j.JobID] {
			continue
		}
		st, hasRec := m.reconcile[j.JobID]
		if !hasRec || st.nextAt.IsZero() {
			if !j.UpdatedAt.After(cutoff) {
				cands = append(cands, cand{job: j, eligibleT: j.UpdatedAt, count: 0})
			}
		} else if !st.nextAt.After(now) {
			cands = append(cands, cand{job: j, eligibleT: st.nextAt, count: st.count})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].eligibleT.Equal(cands[j].eligibleT) {
			return cands[i].eligibleT.Before(cands[j].eligibleT)
		}
		return cands[i].job.JobID < cands[j].job.JobID
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}
	for _, c := range cands {
		nextCount := c.count + 1
		c.job.UpdatedAt = now
		m.reconcile[c.job.JobID] = memReconcileState{
			count:  nextCount,
			nextAt: now.Add(StaleQueuedReconcileBackoff(staleAge, nextCount)),
		}
		m.enqueueOutboxLocked(c.job.JobID, c.job.ArchPool, c.job.Attempt, now, now)
	}
	return len(cands), nil
}

const maxRetainedMemoryLibRequests = 500

func (m *MemoryRepository) CreateLibraryRequest(_ context.Context, req *LibraryRequest) (*LibraryRequest, error) {
	if req == nil || strings.TrimSpace(req.LibraryName) == "" {
		return nil, fmt.Errorf("jobs: library_name is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextLibReqID++
	cp := *req
	cp.ID = m.nextLibReqID
	if cp.Status == "" {
		cp.Status = "pending"
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = m.nowFunc()
	}
	m.libRequests = append(m.libRequests, &cp)
	if len(m.libRequests) > maxRetainedMemoryLibRequests {
		m.libRequests = m.libRequests[len(m.libRequests)-maxRetainedMemoryLibRequests:]
	}
	out := cp
	return &out, nil
}

func (m *MemoryRepository) ListLibraryRequests(_ context.Context, limit int) ([]*LibraryRequest, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := len(m.libRequests)
	if n == 0 {
		return []*LibraryRequest{}, nil
	}
	if limit > n {
		limit = n
	}
	out := make([]*LibraryRequest, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		cp := *m.libRequests[i]
		out = append(out, &cp)
	}
	return out, nil
}
