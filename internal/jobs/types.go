package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Status represents a build job's lifecycle state.
type Status string

const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

func (s Status) IsTerminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCancelled
}

var (
	ErrNotFound            = errors.New("jobs: job or cache entry not found")
	ErrInvalidTransition   = errors.New("jobs: invalid state transition")
	ErrLeaseMismatch       = errors.New("jobs: worker lease token mismatch or expired")
	ErrDuplicateJob        = errors.New("jobs: duplicate job id")
	ErrCacheConflict       = errors.New("jobs: immutable cache index conflict for build_hash")
	ErrIdempotencyConflict = errors.New("jobs: idempotency_key reused with different request payload")
	ErrOwnerActiveLimit    = errors.New("jobs: active build limit reached for owner")
	ErrQueueFull           = errors.New("jobs: global build queue capacity reached")
)

const DefaultMaxAttempts = 3

// Job is the authoritative distributed state record for one Arduino cloud build request.
type Job struct {
	JobID             string            `json:"job_id"`
	IdempotencyKey    string            `json:"idempotency_key,omitempty"`
	OwnerID           string            `json:"-"` // session or tenant identity; never leaked publicly
	RequestHash       string            `json:"-"` // canonical submission fingerprint for idempotency payload checks
	BaseFQBN          string            `json:"base_fqbn"`
	FullFQBN          string            `json:"full_fqbn"`
	ArchPool          boards.ArchPool   `json:"arch_pool"`
	CoreVersion       string            `json:"core_version,omitempty"`
	BoardOptions      map[string]string `json:"board_options,omitempty"`
	SourceFiles       map[string]string `json:"-"` // persisted in DB; omitted from public status JSON by default
	NoCache           bool              `json:"no_cache"`
	StandardLink      bool              `json:"standard_link,omitempty"`
	LinkMode          string            `json:"link_mode,omitempty"`
	Status            Status            `json:"status"`
	Attempt           int               `json:"attempt"`
	MaxAttempts       int               `json:"max_attempts"`
	WorkerID          string            `json:"worker_id,omitempty"`
	LeaseToken        string            `json:"-"` // fencing token internal to worker/control-plane
	LeaseExpiresAt    *time.Time        `json:"lease_expires_at,omitempty"`
	BuildHash         string            `json:"build_hash,omitempty"`
	EnvironmentDigest string            `json:"environment_digest,omitempty"`
	CacheHit          bool              `json:"cache_hit"`
	ArtifactKey       string            `json:"artifact_key,omitempty"`
	FirmwareName      string            `json:"firmware_name,omitempty"`
	FirmwareSize      int64             `json:"firmware_size,omitempty"`
	FirmwareSHA256    string            `json:"firmware_sha256,omitempty"`
	PartitionSHA256   string            `json:"partition_sha256,omitempty"`
	FlashBytes        int64             `json:"flash_bytes,omitempty"`
	FlashMaxBytes     int64             `json:"flash_max_bytes,omitempty"`
	RAMBytes          int64             `json:"ram_bytes,omitempty"`
	RAMMaxBytes       int64             `json:"ram_max_bytes,omitempty"`
	CompileMS         int64             `json:"compile_ms,omitempty"`
	LogTail           string            `json:"log_tail,omitempty"`
	LogTruncated      bool              `json:"log_truncated,omitempty"`
	ErrorMessage      string            `json:"error_message,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	StartedAt         *time.Time        `json:"started_at,omitempty"`
	FinishedAt        *time.Time        `json:"finished_at,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// JobEvent is an ordered, append-only event used for SSE streaming and Last-Event-ID replay.
type JobEvent struct {
	Seq       int64           `json:"seq"`
	JobID     string          `json:"job_id"`
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// ArtifactCacheEntry indexes an immutable A5 storage artifact keyed by BoM v3 BuildHash.
type ArtifactCacheEntry struct {
	LinkMode          string          `json:"link_mode,omitempty"`
	BuildHash         string          `json:"build_hash"`
	BaseFQBN          string          `json:"base_fqbn"`
	FullFQBN          string          `json:"full_fqbn"`
	ArchPool          boards.ArchPool `json:"arch_pool"`
	EnvironmentDigest string          `json:"environment_digest"`
	ArtifactKey       string          `json:"artifact_key"`
	FirmwareName      string          `json:"firmware_name"`
	FirmwareSize      int64           `json:"firmware_size"`
	FirmwareSHA256    string          `json:"firmware_sha256"`
	PartitionSHA256   string          `json:"partition_sha256,omitempty"`
	FlashBytes        int64           `json:"flash_bytes,omitempty"`
	FlashMaxBytes     int64           `json:"flash_max_bytes,omitempty"`
	RAMBytes          int64           `json:"ram_bytes,omitempty"`
	RAMMaxBytes       int64           `json:"ram_max_bytes,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
}

// LeaseClaim is returned when a worker atomically claims a queued job.
type LeaseClaim struct {
	Job            *Job
	LeaseToken     string
	LeaseExpiresAt time.Time
}

// CompletionResult carries immutable build outputs committed under a worker's lease fencing token.
type CompletionResult struct {
	CoreVersion       string // actual SDK from the worker's audited environment
	BuildHash         string
	EnvironmentDigest string
	CacheHit          bool
	ArtifactKey       string
	FirmwareName      string
	FirmwareSize      int64
	FirmwareSHA256    string
	PartitionSHA256   string
	FlashBytes        int64
	FlashMaxBytes     int64
	RAMBytes          int64
	RAMMaxBytes       int64
	CompileMS         int64
	LinkMode          string
	LogTail           string
	LogTruncated      bool
	UpdateCacheIndex  bool
	// HealedFromKey, when non-empty, causes CompleteJob to record an artifact_healed event
	// inside the same fenced transaction immediately before the terminal succeeded event.
	HealedFromKey string
}

// FailureResult carries build failure diagnostics committed under a worker's lease fencing token.
type FailureResult struct {
	ErrorMessage string
	LogTail      string
	LogTruncated bool
	CompileMS    int64
	Retryable    bool
}

// RecoveryAction describes one expired-lease job recovered by the crash-recovery sweeper.
type RecoveryAction struct {
	JobID    string
	ArchPool boards.ArchPool
	Attempt  int
	Outcome  string // "requeued" or "exhausted_failed"
}

// PoolQueueStats reports live queued and running job counts for one architecture pool.
type PoolQueueStats struct {
	Queued  int `json:"queued"`
	Running int `json:"running"`
}

// JobMetadataReader returns the same job, including its owner, without SourceFiles.
type JobMetadataReader interface {
	GetJobMetadata(ctx context.Context, jobID string) (*Job, error)
}

// EventHeaderReader provides ordered job IDs, sequences and types without log payloads.
type EventHeaderReader interface {
	ListEventHeaders(ctx context.Context, jobID string, afterSeq int64) ([]JobEvent, error)
}

// QueueObserver is an optional Repository capability used by the Control Plane API
// to expose live queue depth, per-job queue position, and backpressure protection.
type QueueObserver interface {
	QueueStats(ctx context.Context) (map[boards.ArchPool]PoolQueueStats, error)
	QueuePosition(ctx context.Context, jobID string) (int, error)
}

// OwnerStore is an optional Repository capability supporting per-owner scoped idempotency
// lookup and per-owner active (queued + running) concurrency quota checks.
type OwnerStore interface {
	LookupByIdempotencyKey(ctx context.Context, ownerID, idempotencyKey string) (*Job, error)
	CountActiveByOwner(ctx context.Context, ownerID string) (int, error)
}

// CreateLimits specifies hard admission ceilings enforced atomically during job creation.
type CreateLimits struct {
	MaxActivePerOwner int // maximum concurrent queued+running jobs for job.OwnerID (<=0 disables)
	MaxQueueDepth     int // maximum total queued jobs globally (<=0 disables)
}

// AdmissionStore atomically enforces idempotency, per-owner active limits, and global queue
// depth inside a single concurrency-protected database transaction / critical section.
type AdmissionStore interface {
	CreateJobWithLimits(ctx context.Context, job *Job, limits CreateLimits) (*Job, bool, error)
}

// OutboxEntry is a durable pending queue dispatch written atomically in the same
// transaction that sets a job's status to queued.
type OutboxEntry struct {
	BaseFQBN     string
	CoreVersion  string
	OutboxID     int64
	JobID        string
	ArchPool     boards.ArchPool
	Attempt      int
	EnqueuedAt   time.Time
	PublishTries int
}

// OutboxStore is an optional Repository capability enabling transactional outbox relay
// so neither API crashes nor JetStream blips can strand jobs in status=queued.
type OutboxStore interface {
	ListPendingOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxEntry, error)
	MarkOutboxDispatched(ctx context.Context, outboxID int64) error
	MarkOutboxDispatchedByJob(ctx context.Context, jobID string, attempt int) error
	MarkOutboxFailed(ctx context.Context, outboxID int64, nextRetryAt time.Time, errMsg string) error
	// ReconcileStaleQueuedJobs re-inserts fresh outbox rows for jobs stuck in status='queued'
	// past staleAge (or their per-job exponential backoff next_reconcile_at) without any
	// pending outbox entry (e.g., after JetStream MaxDeliver exhaustion).
	ReconcileStaleQueuedJobs(ctx context.Context, staleAge time.Duration, now time.Time, limit int) (int, error)
}

// StaleQueuedReconcileBackoff returns the per-job wait duration before the next stale-queued
// reconciliation attempt after reconcileCount (1-based) reconciliations.
// Backoff scales exponentially (2x, 4x, 8x, 16x of baseAge, capped at 30m) so sustained normal
// queue backlogs do not flood JetStream with periodic duplicate messages.
func StaleQueuedReconcileBackoff(baseAge time.Duration, reconcileCount int) time.Duration {
	if baseAge <= 0 {
		baseAge = 60 * time.Second
	}
	shift := reconcileCount
	if shift < 1 {
		shift = 1
	}
	if shift > 4 {
		shift = 4
	}
	d := baseAge * (1 << shift)
	const maxCap = 30 * time.Minute
	if baseAge < maxCap && d > maxCap {
		d = maxCap
	}
	return d
}

// ConditionalCacheInvalidator removes a cached build_hash entry ONLY when it still references
// the failed artifactKey, preventing stale downloads/workers from deleting a healed cache entry.
type ConditionalCacheInvalidator interface {
	InvalidateCacheEntryIfKey(ctx context.Context, buildHash, artifactKey string) (bool, error)
}

// InvalidateCacheIfKey removes a cache entry conditionally when repo supports it.
func InvalidateCacheIfKey(ctx context.Context, repo Repository, buildHash, artifactKey string) error {
	if repo == nil || buildHash == "" {
		return nil
	}
	if artifactKey != "" {
		if ci, ok := repo.(ConditionalCacheInvalidator); ok {
			_, err := ci.InvalidateCacheEntryIfKey(ctx, buildHash, artifactKey)
			return err
		}
	}
	return repo.InvalidateCacheEntry(ctx, buildHash)
}

// HealthChecker is an optional readiness probe capability implemented by durable repositories.
type HealthChecker interface {
	Ping(ctx context.Context) error
}

// LibraryRequest records a user-submitted request to add or fix compatibility for a third-party library.
type LibraryRequest struct {
	ID          int64     `json:"id"`
	OwnerID     string    `json:"owner_id,omitempty"`
	ClientIP    string    `json:"client_ip,omitempty"`
	LibraryName string    `json:"library_name"`
	BoardFQBN   string    `json:"board_fqbn,omitempty"`
	CoreVersion string    `json:"core_version,omitempty"`
	RepoURL     string    `json:"repo_url,omitempty"`
	Notes       string    `json:"notes,omitempty"`
	Contact     string    `json:"contact,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// LibraryRequestStore persists user library compatibility requests.
type LibraryRequestStore interface {
	CreateLibraryRequest(ctx context.Context, req *LibraryRequest) (*LibraryRequest, error)
	ListLibraryRequests(ctx context.Context, limit int) ([]*LibraryRequest, error)
}

// EventWatcher is an optional Repository capability enabling sub-millisecond push
// wakeups for SSE event streams (PostgreSQL LISTEN/NOTIFY in production).
type EventWatcher interface {
	WatchJobEvents(ctx context.Context, jobID string) (<-chan struct{}, func())
}

// Repository defines the durable state-machine persistence contract (PostgreSQL in prod, Memory in unit tests).
type Repository interface {
	CreateJob(ctx context.Context, job *Job) (*Job, bool, error) // returns (job, createdNew, err)
	GetJob(ctx context.Context, jobID string) (*Job, error)
	ClaimJob(ctx context.Context, jobID, workerID string, leaseDuration time.Duration) (*LeaseClaim, error)
	RenewLease(ctx context.Context, jobID, workerID, leaseToken string, leaseDuration time.Duration) (time.Time, error)
	AppendEvent(ctx context.Context, claim *LeaseClaim, eventType string, payload map[string]any) (*JobEvent, error)
	ListEvents(ctx context.Context, jobID string, afterSeq int64) ([]JobEvent, error)
	CompleteJob(ctx context.Context, jobID, workerID, leaseToken string, res CompletionResult) (*Job, error)
	FailJob(ctx context.Context, jobID, workerID, leaseToken string, res FailureResult) (*Job, error)
	CancelJob(ctx context.Context, jobID, reason string) (*Job, error)
	RecoverExpiredLeases(ctx context.Context, now time.Time, limit int) ([]RecoveryAction, error)
	LookupCache(ctx context.Context, buildHash string) (*ArtifactCacheEntry, error)
	PutCacheEntry(ctx context.Context, entry *ArtifactCacheEntry) error
	InvalidateCacheEntry(ctx context.Context, buildHash string) error
}

// NewJobID generates a safe, URL- and Runner-JobID-compliant random identifier.
func NewJobID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "job_" + hex.EncodeToString(b[:])
}

// NewLeaseToken generates a high-entropy fencing token for worker lease ownership.
func NewLeaseToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func marshalEventPayload(payload any) (json.RawMessage, error) {
	if payload == nil {
		return json.RawMessage(`{}`), nil
	}
	if raw, ok := payload.(json.RawMessage); ok {
		if len(raw) == 0 {
			return json.RawMessage(`{}`), nil
		}
		return raw, nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("jobs: marshal event payload: %w", err)
	}
	return json.RawMessage(b), nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func (j *Job) Clone() *Job {
	if j == nil {
		return nil
	}
	cp := *j
	cp.BoardOptions = cloneStringMap(j.BoardOptions)
	cp.SourceFiles = cloneStringMap(j.SourceFiles)
	cp.LeaseExpiresAt = cloneTimePtr(j.LeaseExpiresAt)
	cp.StartedAt = cloneTimePtr(j.StartedAt)
	cp.FinishedAt = cloneTimePtr(j.FinishedAt)
	return &cp
}

// Keep completion metadata consistent across both repositories and the SSE fast path.
func successEventPayload(j *Job) map[string]any {
	return map[string]any{
		"created_at":         j.CreatedAt,
		"started_at":         j.StartedAt,
		"finished_at":        j.FinishedAt,
		"status":             j.Status,
		"core_version":       j.CoreVersion,
		"build_hash":         j.BuildHash,
		"environment_digest": j.EnvironmentDigest,
		"cache_hit":          j.CacheHit,
		"firmware_name":      j.FirmwareName,
		"firmware_size":      j.FirmwareSize,
		"firmware_sha256":    j.FirmwareSHA256,
		"partition_sha256":   j.PartitionSHA256,
		"flash_bytes":        j.FlashBytes,
		"flash_max_bytes":    j.FlashMaxBytes,
		"ram_bytes":          j.RAMBytes,
		"ram_max_bytes":      j.RAMMaxBytes,
		"compile_ms":         j.CompileMS,
		"link_mode":          j.LinkMode,
	}
}
