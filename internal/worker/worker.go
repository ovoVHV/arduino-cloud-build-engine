package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/planner"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/ops"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

// CompileRunner abstracts compiler.Runner for clean dependency injection in tests.
type CompileRunner interface {
	Compile(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error)
}

// RuntimeTarget pairs one audited toolchain BaseDir, CompileRunner, and per-board
// EnvironmentManifests for a specific platform core version (e.g. "3.3.13" or "4.0.0").
type RuntimeTarget struct {
	CoreVersion string
	BaseDir     string
	Compiler    CompileRunner
	Envs        map[string]*bom.EnvironmentManifest
}

// Config configures a decoupled, single-architecture-pool Worker Agent.
type Config struct {
	Monitor           *ops.Monitor
	Analytics         *analytics.Store // optional durable product analytics store (non-blocking)
	DrainTimeout      time.Duration
	WorkerID          string
	ArchPool          boards.ArchPool
	Slots             int
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
	LogLineLimit      int // max SSE log line events persisted per job

	Repo     jobs.Repository
	Broker   queue.Broker
	Storage  storage.Store
	BoMStore *bom.Store // optional local BoM mirror
	Compiler CompileRunner
	Metrics  *metrics.Registry

	// CompileSem is an optional shared host-level semaphore capping simultaneous compiler
	// sandboxes across multiple architecture pools running on the same server (preventing
	// OOM/CPU thrashing while allowing cache hits to complete immediately without blocking).
	CompileSem chan struct{}

	// CompileGate is an optional priority-aware host compile concurrency gate (takes precedence
	// over CompileSem when set, preventing short AVR builds from waiting behind long ESP32 links).
	CompileGate CompileGate

	// BaseDir is the optional audited toolchain root directory. When non-empty, NewAgent
	// captures an on-disk EnvironmentSnapshot for each board in Envs and ProcessDelivery
	// verifies zero toolchain drift before accepting cache hits or starting a build.
	BaseDir string

	// Envs maps BaseFQBN -> startup-audited EnvironmentManifest for all boards in ArchPool.
	// Use CollectPoolEnvironments to populate fail-closed at startup.
	Envs map[string]*bom.EnvironmentManifest

	// RuntimeTargets optionally configures hot-switchable core versions (keyed by CoreVersion,
	// e.g. "3.3.13" and "4.0.0") served concurrently by this pool agent. When non-empty,
	// DefaultCoreVersion selects the target for jobs with empty CoreVersion.
	RuntimeTargets     map[string]RuntimeTarget
	DefaultCoreVersion string
}

// CollectPoolEnvironments performs fail-closed BoM v3 auditing for every frozen board
// belonging to archPool and returns the verified map keyed by BaseFQBN.
func CollectPoolEnvironments(opts bom.CollectorOptions, archPool boards.ArchPool) (map[string]*bom.EnvironmentManifest, error) {
	envs := make(map[string]*bom.EnvironmentManifest)
	for _, fqbn := range boards.SupportedFQBNs() {
		spec, ok := boards.Lookup(fqbn)
		if !ok || spec.ArchPool != archPool || (boards.IsAVR32U4(fqbn) && !opts.EnableAVR32U4) ||
			(boards.IsModelBoard(fqbn) && !opts.EnableModels) {
			continue
		}
		env, err := bom.CollectEnvironment(opts, spec)
		if err != nil {
			return nil, fmt.Errorf("worker: fail-closed BoM audit for %s: %w", fqbn, err)
		}
		envs[fqbn] = env
	}
	if len(envs) == 0 {
		return nil, fmt.Errorf("worker: no supported boards belong to arch_pool %q", archPool)
	}
	return envs, nil
}

type verifiedBoMRef struct {
	rawSHA  string
	rawSize int64
}

type resolvedRuntime struct {
	coreVersion string
	compiler    CompileRunner
	envs        map[string]*bom.EnvironmentManifest
	snapshots   map[string]*bom.EnvironmentSnapshot
}

// Agent consumes jobs strictly for one ArchPool, renews leases via heartbeats, executes
// isolated compilations, verifies cache integrity via A5 streaming SHA-256, and uploads
// immutable firmware artifacts and BoM v3 manifests.
type Agent struct {
	cfg Config

	envSnapshots       map[string]*bom.EnvironmentSnapshot
	runtimes           map[string]*resolvedRuntime
	defaultCoreVersion string

	builds sync.Map // BuildHash -> chan struct{}, closed after publication or failure

	verifiedBoMMu     sync.Mutex
	verifiedBuildBoMs map[string]verifiedBoMRef
}

func (a *Agent) lookupVerifiedBuildBoM(buildHash string) (verifiedBoMRef, bool) {
	a.verifiedBoMMu.Lock()
	defer a.verifiedBoMMu.Unlock()
	if a.verifiedBuildBoMs == nil {
		return verifiedBoMRef{}, false
	}
	ref, ok := a.verifiedBuildBoMs[buildHash]
	return ref, ok
}

func (a *Agent) rememberVerifiedBuildBoM(buildHash, rawSHA string, rawSize int64) {
	a.verifiedBoMMu.Lock()
	defer a.verifiedBoMMu.Unlock()
	if a.verifiedBuildBoMs == nil {
		a.verifiedBuildBoMs = make(map[string]verifiedBoMRef, 64)
	}
	if len(a.verifiedBuildBoMs) >= 4096 {
		a.verifiedBuildBoMs = make(map[string]verifiedBoMRef, 64)
	}
	a.verifiedBuildBoMs[buildHash] = verifiedBoMRef{rawSHA: rawSHA, rawSize: rawSize}
}

func NewAgent(cfg Config) (*Agent, error) {
	if strings.TrimSpace(cfg.WorkerID) == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "worker"
		}
		cfg.WorkerID = fmt.Sprintf("%s-%s-%d", host, cfg.ArchPool, os.Getpid())
	}
	if cfg.ArchPool != boards.PoolAVR && cfg.ArchPool != boards.PoolExtended && cfg.ArchPool != boards.PoolSTM32 && !cfg.ArchPool.IsESP32() {
		return nil, fmt.Errorf("worker: invalid arch_pool %q", cfg.ArchPool)
	}
	if cfg.Slots <= 0 {
		cfg.Slots = 1
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = 45 * time.Second
	}
	if cfg.LeaseDuration < time.Microsecond {
		return nil, errors.New("worker: lease duration must be at least one microsecond")
	}
	if cfg.HeartbeatInterval <= 0 || cfg.HeartbeatInterval >= cfg.LeaseDuration {
		cfg.HeartbeatInterval = cfg.LeaseDuration / 3
	}
	if cfg.LogLineLimit <= 0 {
		cfg.LogLineLimit = 200
	}
	if cfg.Repo == nil || cfg.Broker == nil || cfg.Storage == nil {
		return nil, errors.New("worker: Repo, Broker, and Storage are required")
	}

	validateEnvs := func(baseDir, expectCoreVer string, envs map[string]*bom.EnvironmentManifest) (map[string]*bom.EnvironmentSnapshot, error) {
		if len(envs) == 0 {
			return nil, errors.New("worker: startup BoM v3 Envs map cannot be empty (fail-closed)")
		}
		var snaps map[string]*bom.EnvironmentSnapshot
		if strings.TrimSpace(baseDir) != "" {
			snaps = make(map[string]*bom.EnvironmentSnapshot, len(envs))
		}
		for fqbn, env := range envs {
			if env == nil || env.EnvironmentDigest == "" || env.ArchPool != cfg.ArchPool || env.BaseFQBN != fqbn {
				return nil, fmt.Errorf("worker: invalid EnvironmentManifest for %s in pool %s", fqbn, cfg.ArchPool)
			}
			if expectCoreVer != "" && env.CoreVersion != "" && env.CoreVersion != expectCoreVer {
				return nil, fmt.Errorf("worker: EnvironmentManifest core_version=%q does not match target %q for %s", env.CoreVersion, expectCoreVer, fqbn)
			}
			if err := bom.VerifyEnvironmentManifestDigest(env); err != nil {
				return nil, fmt.Errorf("worker: environment manifest for %s failed digest verification: %w", fqbn, err)
			}
			if snaps != nil {
				snap, err := bom.CaptureEnvironmentSnapshot(baseDir, env)
				if err != nil {
					return nil, fmt.Errorf("worker: capture toolchain snapshot for %s: %w", fqbn, err)
				}
				snaps[fqbn] = snap
			}
		}
		return snaps, nil
	}

	var (
		envSnapshots       map[string]*bom.EnvironmentSnapshot
		runtimes           map[string]*resolvedRuntime
		defaultCoreVersion string
	)
	if len(cfg.RuntimeTargets) > 0 {
		runtimes = make(map[string]*resolvedRuntime, len(cfg.RuntimeTargets))
		for key, rt := range cfg.RuntimeTargets {
			ver := strings.TrimSpace(rt.CoreVersion)
			if ver == "" {
				ver = strings.TrimSpace(key)
			}
			if ver == "" {
				return nil, errors.New("worker: RuntimeTarget CoreVersion cannot be empty")
			}
			if rt.Compiler == nil {
				return nil, fmt.Errorf("worker: RuntimeTarget %q missing Compiler", ver)
			}
			snaps, err := validateEnvs(rt.BaseDir, ver, rt.Envs)
			if err != nil {
				return nil, fmt.Errorf("worker: runtime %s: %w", ver, err)
			}
			runtimes[ver] = &resolvedRuntime{
				coreVersion: ver,
				compiler:    rt.Compiler,
				envs:        rt.Envs,
				snapshots:   snaps,
			}
		}
		defaultCoreVersion = strings.TrimSpace(cfg.DefaultCoreVersion)
		if defaultCoreVersion != "" {
			if _, ok := runtimes[defaultCoreVersion]; !ok {
				return nil, fmt.Errorf("worker: DefaultCoreVersion %q not present in RuntimeTargets", defaultCoreVersion)
			}
		} else if len(runtimes) == 1 {
			for k := range runtimes {
				defaultCoreVersion = k
			}
		} else {
			return nil, errors.New("worker: DefaultCoreVersion is required when multiple RuntimeTargets are configured")
		}
	} else {
		if cfg.Compiler == nil {
			return nil, errors.New("worker: Compiler is required")
		}
		var err error
		envSnapshots, err = validateEnvs(cfg.BaseDir, "", cfg.Envs)
		if err != nil {
			return nil, err
		}
	}
	if cfg.Metrics == nil {
		cfg.Metrics = metrics.NewRegistry()
	}
	return &Agent{
		cfg:                cfg,
		envSnapshots:       envSnapshots,
		runtimes:           runtimes,
		defaultCoreVersion: defaultCoreVersion,
	}, nil
}

// PublishEnvironments persists all startup EnvironmentManifests immutably to A5 Object Storage
// (and optional local BoM store) so GET /v1/bom/{environment_digest} is immediately auditable.
func (a *Agent) PublishEnvironments(ctx context.Context) error {
	unlock, err := a.beginPublication(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if len(a.runtimes) > 0 {
		for _, rt := range a.runtimes {
			for _, env := range rt.envs {
				if err := a.persistEnvironmentBoM(ctx, env); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, env := range a.cfg.Envs {
		if err := a.persistEnvironmentBoM(ctx, env); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) beginPublication(ctx context.Context) (func(), error) {
	if local, ok := a.cfg.Storage.(interface {
		BeginPublication(context.Context) (func(), error)
	}); ok {
		return local.BeginPublication(ctx)
	}
	return func() {}, nil
}

func (a *Agent) persistEnvironmentBoM(ctx context.Context, env *bom.EnvironmentManifest) error {
	manifest, err := bom.PrepareEnvironment(env)
	if err != nil {
		return err
	}
	if a.cfg.BoMStore != nil {
		if err := a.cfg.BoMStore.SavePrepared(manifest); err != nil {
			return fmt.Errorf("save local env BoM %s: %w", env.EnvironmentDigest, err)
		}
	}
	objKey, err := storage.BoMObjectKey(env.EnvironmentDigest)
	if err != nil {
		return err
	}
	if _, err := a.cfg.Storage.Put(ctx, objKey, manifest.Reader(), storage.PutOptions{
		ContentType:    "application/json",
		ExpectedSHA256: manifest.SHA256(),
		ExpectedSize:   manifest.Size(),
		UserMeta:       map[string]string{"bom_type": "environment", "fqbn": env.BaseFQBN},
	}); err != nil {
		return fmt.Errorf("upload env BoM %s to object store: %w", env.EnvironmentDigest, err)
	}
	return nil
}

func (a *Agent) persistBuildBoM(ctx context.Context, bm *bom.BuildManifest) error {
	objKey, err := storage.BoMObjectKey(bm.BuildHash)
	if err != nil {
		return err
	}

	// A remembered digest avoids JSON work, not verification of either persisted copy.
	if ref, ok := a.lookupVerifiedBuildBoM(bm.BuildHash); ok {
		// Stream the two independent copies concurrently; neither digest alone is sufficient.
		var mirrorOK chan bool
		if a.cfg.BoMStore != nil {
			mirrorOK = make(chan bool, 1)
			go func() {
				mirrorOK <- a.cfg.BoMStore.VerifyFileSHA(bm.BuildHash, ref.rawSHA, ref.rawSize)
			}()
		}
		_, err := storage.DownloadAndVerify(ctx, a.cfg.Storage, objKey, io.Discard, storage.GetOptions{
			ExpectedSHA256: ref.rawSHA,
			ExpectedSize:   ref.rawSize,
		})
		if (mirrorOK == nil || <-mirrorOK) && err == nil {
			return nil
		}
	}

	manifest, err := bom.PrepareBuild(bm)
	if err != nil {
		return err
	}

	// Persist to local BoM store and object storage concurrently so both fsyncs overlap cleanly,
	// sharing the single marshaled raw slice without marshaling twice.
	var localErr, objErr error
	var wg sync.WaitGroup
	if a.cfg.BoMStore != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.cfg.BoMStore.SavePrepared(manifest); err != nil {
				localErr = fmt.Errorf("save local build BoM %s: %w", bm.BuildHash, err)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := a.cfg.Storage.Put(ctx, objKey, manifest.Reader(), storage.PutOptions{
			ContentType:    "application/json",
			ExpectedSHA256: manifest.SHA256(),
			ExpectedSize:   manifest.Size(),
			UserMeta:       map[string]string{"bom_type": "build", "fqbn": bm.BaseFQBN},
		}); err != nil {
			objErr = fmt.Errorf("upload build BoM %s to object store: %w", bm.BuildHash, err)
		}
	}()
	wg.Wait()
	if localErr != nil {
		return localErr
	}
	if objErr != nil {
		return objErr
	}
	a.rememberVerifiedBuildBoM(bm.BuildHash, manifest.SHA256(), manifest.Size())
	return nil
}

// Run starts Slots concurrent consumer loops for ArchPool and blocks until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error { return a.RunReady(ctx, nil) }
func (a *Agent) RunReady(ctx context.Context, ready func()) error {
	if err := a.PublishEnvironments(ctx); err != nil {
		return err
	}
	// Cancel intake first. In-flight jobs keep renewing leases during a bounded drain.
	intake, stop := context.WithCancel(ctx)
	defer stop()
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	if a.cfg.DrainTimeout > 0 {
		go func() {
			select {
			case <-work.Done():
				return
			case <-intake.Done():
			}
			timer := time.NewTimer(a.cfg.DrainTimeout)
			defer timer.Stop()
			select {
			case <-work.Done():
			case <-timer.C:
				cancel()
			}
		}()
	}
	reader, release, err := a.bindReader(intake)
	if err != nil {
		return err
	}
	defer release()
	if ready != nil {
		ready()
	}
	var wg sync.WaitGroup
	// One synchronous consume loop per slot, never per route. Do not
	// pull again until the preceding delivery is completely settled.
	errCh := make(chan error, a.cfg.Slots)
	for slot := 0; slot < a.cfg.Slots; slot++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := reader(intake, func(c context.Context, del queue.Delivery) error {
				if intake.Err() != nil {
					return del.Nak(0)
				}
				if a.cfg.DrainTimeout > 0 {
					c = work
				}
				if timed, ok := del.(interface{ ReceivedAt() time.Time }); ok {
					a.cfg.Metrics.ObserveHistogram("acbe_delivery_slot_wait_seconds",
						map[string]string{"arch_pool": string(a.cfg.ArchPool)}, time.Since(timed.ReceivedAt()).Seconds())
				}
				return a.ProcessDelivery(c, slot, del)
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
				stop()
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) supportsJob(j *jobs.Job) bool {
	want := strings.TrimSpace(j.CoreVersion)
	if len(a.runtimes) > 0 {
		if want == "" {
			want = a.defaultCoreVersion
		}
		rt, ok := a.runtimes[want]
		return ok && rt.envs[j.BaseFQBN] != nil
	}
	env := a.cfg.Envs[j.BaseFQBN]
	return env != nil && (want == "" || env.CoreVersion == "" || env.CoreVersion == want)
}

// ProcessDelivery executes a single leased build delivery end-to-end with lease fencing,
// heartbeat renewal, verified cache lookup/invalidation, isolated compile, and immutable upload.
func (a *Agent) ProcessDelivery(ctx context.Context, slotID int, del queue.Delivery) error {
	msg := del.Message()
	if msg.ArchPool != a.cfg.ArchPool {
		log.Printf("worker %s: pool mismatch for job %s (got %s, want %s)", a.cfg.WorkerID, msg.JobID, msg.ArchPool, a.cfg.ArchPool)
		_ = del.Nak(time.Second)
		return nil
	}

	// A shared architecture pool can contain multiple SDK versions. Decline
	// incompatible work before taking a lease or consuming a build attempt.
	read := a.cfg.Repo.GetJob
	if metadata, ok := a.cfg.Repo.(jobs.JobMetadataReader); ok {
		read = metadata.GetJobMetadata
	}
	pending, err := read(ctx, msg.JobID)
	if errors.Is(err, jobs.ErrNotFound) {
		return del.Ack()
	}
	if err != nil {
		return err
	}
	if pending.Status != jobs.StatusQueued {
		return del.Ack()
	}
	if pending.ArchPool != msg.ArchPool || !a.supportsJob(pending) {
		if a.cfg.Metrics != nil {
			a.cfg.Metrics.IncCounter("acbe_route_mismatches_total", map[string]string{"arch_pool": string(msg.ArchPool)}, 1)
		}
		return del.Nak(time.Second)
	}
	claim, err := a.cfg.Repo.ClaimJob(ctx, msg.JobID, a.cfg.WorkerID, a.cfg.LeaseDuration)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) || errors.Is(err, jobs.ErrInvalidTransition) {
			// Job was already claimed, cancelled, or completed; drop duplicate queue message cleanly.
			_ = del.Ack()
			return nil
		}
		return err
	}

	job := claim.Job
	queueWait := time.Since(job.CreatedAt).Seconds()
	if queueWait < 0 {
		queueWait = 0
	}
	claimedAt := time.Now()
	trace := ops.Trace{ID: job.JobID, Board: job.BaseFQBN, Core: job.CoreVersion, Queue: int64(queueWait * 1000), Options: ops.Options(job.BoardOptions), Status: "未完成"}
	var publishAt time.Time
	defer func() {
		if !publishAt.IsZero() {
			trace.Publish = time.Since(publishAt).Milliseconds()
		}
		a.cfg.Monitor.Record(trace)
	}()
	a.cfg.Metrics.ObserveHistogram("acbe_job_queue_wait_seconds", map[string]string{
		"arch_pool": string(job.ArchPool),
		"board":     job.BaseFQBN,
	}, queueWait)
	a.cfg.Metrics.AddGauge("acbe_jobs_inflight", map[string]string{
		"arch_pool": string(job.ArchPool),
		"state":     "running",
	}, 1)
	defer a.cfg.Metrics.AddGauge("acbe_jobs_inflight", map[string]string{
		"arch_pool": string(job.ArchPool),
		"state":     "running",
	}, -1)

	// Start background heartbeat & fencing watchdog: if lease is lost (e.g. cancelled or stolen),
	// immediately cancel jobCtx to terminate any in-flight compiler subprocess.
	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()

	leaseLost, stopHeartbeat := a.watchLease(jobCtx, cancelJob, claim, del)

	var (
		env            *bom.EnvironmentManifest
		snap           *bom.EnvironmentSnapshot
		targetCompiler CompileRunner
	)
	if len(a.runtimes) > 0 {
		wantVer := strings.TrimSpace(job.CoreVersion)
		if wantVer == "" {
			wantVer = a.defaultCoreVersion
		}
		rt, ok := a.runtimes[wantVer]
		if !ok {
			stopHeartbeat()
			a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: fmt.Sprintf("worker %s does not have core_version %q configured for pool %s", a.cfg.WorkerID, wantVer, a.cfg.ArchPool),
				Retryable:    false,
			}, trace)
			return nil
		}
		var hasEnv bool
		env, hasEnv = rt.envs[job.BaseFQBN]
		if !hasEnv {
			stopHeartbeat()
			a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: fmt.Sprintf("worker %s missing BoM environment for %s (core %s)", a.cfg.WorkerID, job.BaseFQBN, wantVer),
				Retryable:    false,
			}, trace)
			return nil
		}
		snap = rt.snapshots[job.BaseFQBN]
		targetCompiler = rt.compiler
	} else {
		var hasEnv bool
		env, hasEnv = a.cfg.Envs[job.BaseFQBN]
		if !hasEnv {
			stopHeartbeat()
			a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: fmt.Sprintf("worker %s missing BoM environment for %s", a.cfg.WorkerID, job.BaseFQBN),
				Retryable:    false,
			}, trace)
			return nil
		}
		if wantVer := strings.TrimSpace(job.CoreVersion); wantVer != "" && env.CoreVersion != "" && wantVer != env.CoreVersion {
			stopHeartbeat()
			a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: fmt.Sprintf("worker %s only has core_version %q installed, cannot build requested %q", a.cfg.WorkerID, env.CoreVersion, wantVer),
				Retryable:    false,
			}, trace)
			return nil
		}
		snap = a.envSnapshots[job.BaseFQBN]
		targetCompiler = a.cfg.Compiler
	}

	// AVR jobs intentionally have no version selector, including in the IDE.
	builtCore := job.CoreVersion
	if job.ArchPool.IsESP32() {
		builtCore = env.CoreVersion
		trace.Core = builtCore
	}

	if snap != nil {
		if err := bom.VerifyEnvironmentDrift(snap, env); err != nil {
			stopHeartbeat()
			errStr := "worker toolchain environment drift detected (restart worker to re-audit BoM): " + err.Error()
			a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: errStr,
				Retryable:    false,
			}, trace)
			if a.cfg.Analytics != nil {
				go func() {
					ec, ecCancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer ecCancel()
					_ = a.cfg.Analytics.RecordSystemEvent(ec, "error", "worker", "env_drift", errStr, map[string]any{"board": job.BaseFQBN, "worker": a.cfg.WorkerID})
				}()
			}
			return nil
		}
	} else if err := bom.VerifyEnvironmentManifestDigest(env); err != nil {
		stopHeartbeat()
		a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "worker environment manifest verification failed: " + err.Error(),
			Retryable:    false,
		}, trace)
		return nil
	}

	normIn, err := boards.ValidateAndNormalize(job.BaseFQBN, job.BoardOptions, "", job.SourceFiles)
	if err != nil {
		stopHeartbeat()
		a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "invalid job source/options: " + err.Error(),
			Retryable:    false,
		}, trace)
		return nil
	}

	policy, ok := targetCompiler.(interface{ AllowsSplitLink(string) bool })
	allowSplit := ok && !job.StandardLink && policy.AllowsSplitLink(job.BaseFQBN)
	bm, err := bom.ComputeBuildManifestWithPolicy(env, normIn, allowSplit)
	if err != nil {
		stopHeartbeat()
		a.failAndSettleWithTrace(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "BoM v3 manifest computation failed: " + err.Error(),
			Retryable:    false,
		}, trace)
		return nil
	}

	// Hold through both cache-hit and newly compiled terminal transactions.
	unlock, err := a.beginPublication(jobCtx)
	if err != nil {
		stopHeartbeat()
		a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "lock local publication: " + err.Error(), Retryable: true,
		})
		return nil
	}
	defer unlock()

	// Overlap immutable BoM persistence with cache verification / compilation.
	// Both copies must be verified before committing CompleteJob.
	bomErrCh := make(chan error, 1)
	go func() {
		bomErrCh <- a.persistBuildBoM(jobCtx, bm)
	}()
	var bomOnce sync.Once
	var bomPersistErr error
	waitBoM := func() error {
		bomOnce.Do(func() {
			bomPersistErr = <-bomErrCh
		})
		return bomPersistErr
	}
	defer func() {
		// Ensure background BoM goroutine always exits cleanly on early return/failure/cancel.
		cancelJob()
		_ = waitBoM()
	}()

	// Step 4: Verified cache lookup (bypassed when NoCache or explicit StandardLink override is requested).
	var corruptArtifactKey string
	if job.NoCache || job.StandardLink {
		reason := "bypass_no_cache"
		if job.StandardLink && !job.NoCache {
			reason = "bypass_standard_link"
		}
		a.cfg.Metrics.IncCounter("acbe_cache_lookups_total", map[string]string{
			"arch_pool": string(job.ArchPool),
			"result":    reason,
		}, 1)
	} else {
		// Register before lookup so a concurrent publication cannot be missed. Hot
		// hits never wait; the channel shares no job data, logs or firmware bytes.
		done := make(chan struct{})
		pending, joined := a.builds.LoadOrStore(bm.BuildHash, done)
		if !joined {
			defer func() {
				a.builds.Delete(bm.BuildHash)
				close(done)
			}()
		}
		cacheEntry, cacheErr := a.cfg.Repo.LookupCache(jobCtx, bm.BuildHash)
		waited := joined && errors.Is(cacheErr, jobs.ErrNotFound)
		if waited {
			// Lease renewal continues while waiting outside the compile gate. A
			// failed publisher or a timeout falls back to the normal build path.
			start := time.Now()
			timer := time.NewTimer(time.Duration(normIn.Spec.DefaultTimeoutSec) * time.Second)
			select {
			case <-pending.(chan struct{}):
			case <-timer.C:
			case <-jobCtx.Done():
			}
			timer.Stop()
			a.cfg.Metrics.ObserveHistogram("acbe_build_join_wait_seconds", map[string]string{
				"arch_pool": string(job.ArchPool),
			}, time.Since(start).Seconds())
			if jobCtx.Err() != nil {
				stopHeartbeat()
				if leaseLost.Load() {
					_ = del.Ack()
				} else {
					a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
						ErrorMessage: "worker shutting down while waiting for cache publication", Retryable: true,
					})
				}
				return nil
			}
			cacheEntry, cacheErr = a.cfg.Repo.LookupCache(jobCtx, bm.BuildHash)
		}
		if cacheErr == nil && cacheEntry != nil {
			// NEVER trust cache index blindly: stream-verify stored artifact SHA-256 & exact size in A5!
			var cached bytes.Buffer
			var dst io.Writer = io.Discard
			validator, validate := targetCompiler.(interface {
				ValidateFirmware(*boards.NormalizedInput, string, []byte) (string, error)
			})
			if validate && job.ArchPool.IsESP32() {
				dst = &cached
			}
			res := storage.FetchVerifiedCacheArtifact(jobCtx, a.cfg.Storage, cacheEntry.ArtifactKey, dst, cacheEntry.FirmwareSHA256, cacheEntry.FirmwareSize)
			if res.Hit && validate && job.ArchPool.IsESP32() {
				digest, err := validator.ValidateFirmware(normIn, env.CoreVersion, cached.Bytes())
				if err != nil || digest == "" || digest != cacheEntry.PartitionSHA256 {
					res = storage.CacheLookupResult{Invalidated: true, Reason: "layout_mismatch"}
				}
			}
			if res.Hit {
				trace.Class = "cached"
				trace.Prepare = time.Since(claimedAt).Milliseconds()
				publishAt = time.Now()
				if err := waitBoM(); err != nil {
					stopHeartbeat()
					if leaseLost.Load() {
						_ = del.Ack()
						return nil
					}
					a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
						ErrorMessage: "persist BoM manifest failed: " + err.Error(),
						Retryable:    true,
					})
					return nil
				}
				a.cfg.Metrics.IncCounter("acbe_cache_lookups_total", map[string]string{
					"arch_pool": string(job.ArchPool),
					"result":    "hit",
				}, 1)
				stopHeartbeat()
				if leaseLost.Load() {
					_ = del.Ack()
					return nil
				}
				_, compErr := a.commitPublished(job.JobID, claim.LeaseToken, jobs.CompletionResult{
					CoreVersion:       builtCore,
					BuildHash:         bm.BuildHash,
					EnvironmentDigest: env.EnvironmentDigest,
					CacheHit:          true,
					LinkMode:          cacheEntry.LinkMode,
					ArtifactKey:       cacheEntry.ArtifactKey,
					FirmwareName:      cacheEntry.FirmwareName,
					FirmwareSize:      cacheEntry.FirmwareSize,
					FirmwareSHA256:    cacheEntry.FirmwareSHA256,
					PartitionSHA256:   cacheEntry.PartitionSHA256,
					FlashBytes:        cacheEntry.FlashBytes,
					FlashMaxBytes:     cacheEntry.FlashMaxBytes,
					RAMBytes:          cacheEntry.RAMBytes,
					RAMMaxBytes:       cacheEntry.RAMMaxBytes,
					CompileMS:         0,
					UpdateCacheIndex:  false,
				})
				if compErr != nil {
					a.settleWriteError(job, del, compErr)
					return nil
				}
				trace.Reason = "artifact"
				if waited {
					trace.Reason = "artifact_joined"
				}
				trace.Status = "cache"
				a.recordTerminalSuccessMetrics(job, 0)
				lm := cacheEntry.LinkMode
				if lm == "" {
					lm = "cache"
				}
				trace.Publish = time.Since(publishAt).Milliseconds()
				a.emitBuildFact(job, trace, "succeeded", true, lm, 0, int(cacheEntry.FirmwareSize), int(cacheEntry.FlashBytes), int(cacheEntry.RAMBytes), "", "")
				_ = del.Ack()
				return nil
			}
			if res.Invalidated {
				corruptArtifactKey = cacheEntry.ArtifactKey
				a.cfg.Metrics.IncCounter("acbe_cache_lookups_total", map[string]string{
					"arch_pool": string(job.ArchPool),
					"result":    "invalidated_" + res.Reason,
				}, 1)
				_ = jobs.InvalidateCacheIfKey(jobCtx, a.cfg.Repo, bm.BuildHash, cacheEntry.ArtifactKey)
				_, _ = a.cfg.Repo.AppendEvent(jobCtx, claim, "cache_invalidated", map[string]any{
					"build_hash": bm.BuildHash,
					"reason":     res.Reason,
				})
				if a.cfg.Analytics != nil {
					reasonCopy := res.Reason
					go func() {
						ec, ecCancel := context.WithTimeout(context.Background(), 2*time.Second)
						defer ecCancel()
						_ = a.cfg.Analytics.RecordSystemEvent(ec, "warn", "worker", "cache_invalidated",
							fmt.Sprintf("缓存对象校验失败已自动作废并触发重建: %s (%s)", job.BaseFQBN, reasonCopy),
							map[string]any{"board": job.BaseFQBN, "reason": reasonCopy})
					}()
				}
			} else {
				a.cfg.Metrics.IncCounter("acbe_cache_lookups_total", map[string]string{
					"arch_pool": string(job.ArchPool),
					"result":    "miss",
				}, 1)
			}
		} else {
			a.cfg.Metrics.IncCounter("acbe_cache_lookups_total", map[string]string{
				"arch_pool": string(job.ArchPool),
				"result":    "miss",
			}, 1)
		}
	}

	// Step 5: Acquire optional host-wide compile slot gate (cache hits above bypassed this),
	// then execute isolated compilation inside sandboxed Runner with live log forwarding.
	cost := planner.Predict(normIn, job.CoreVersion, allowSplit)
	trace.Class = cost.Class
	gateStart := time.Now()
	trace.Prepare = gateStart.Sub(claimedAt).Milliseconds()
	gate, _ := a.cfg.CompileGate.(*PriorityCompileGate)
	var releaseSlot func()
	if a.cfg.CompileGate != nil {
		var rel func()
		var gateErr error
		if gate != nil {
			rel, gateErr = gate.acquireBuild(jobCtx, a.cfg.ArchPool, job.OwnerID, cost)
		} else {
			rel, gateErr = a.cfg.CompileGate.Acquire(jobCtx, a.cfg.ArchPool)
		}
		if gateErr != nil {
			stopHeartbeat()
			if leaseLost.Load() {
				_ = del.Ack()
				return nil
			}
			a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: "worker shutting down while waiting for compile slot",
				Retryable:    true,
			})
			return nil
		}
		releaseSlot = rel
		defer releaseSlot()
	} else if a.cfg.CompileSem != nil {
		select {
		case a.cfg.CompileSem <- struct{}{}:
			released := false
			releaseSlot = func() {
				if !released {
					released = true
					<-a.cfg.CompileSem
				}
			}
			defer releaseSlot()
		case <-jobCtx.Done():
			stopHeartbeat()
			if leaseLost.Load() {
				_ = del.Ack()
				return nil
			}
			a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
				ErrorMessage: "worker shutting down while waiting for compile slot",
				Retryable:    true,
			})
			return nil
		}
	}

	gateWait := time.Since(gateStart)
	trace.Gate = gateWait.Milliseconds()
	a.cfg.Metrics.ObserveHistogram("acbe_compile_gate_wait_seconds", map[string]string{"class": cost.Class}, gateWait.Seconds())
	_, _ = a.cfg.Repo.AppendEvent(jobCtx, claim, "compiling", map[string]any{
		"worker_id": a.cfg.WorkerID,
		"slot":      slotID,
	})

	var logEventsSent atomic.Int32
	runnerJobID := fmt.Sprintf("%s-a%d-s%d", job.JobID, job.Attempt, slotID)
	compileStart := time.Now()
	out, compileErr := targetCompiler.Compile(jobCtx, compiler.CompileInput{
		OwnerID: job.OwnerID, JobID: runnerJobID,
		CoreVersion:  env.CoreVersion,
		Input:        normIn,
		StandardLink: job.StandardLink,
		OnLogLine: func(line string) {
			if int(logEventsSent.Add(1)) <= a.cfg.LogLineLimit {
				_, _ = a.cfg.Repo.AppendEvent(jobCtx, claim, "log", map[string]any{"line": line})
			}
		},
	})
	publishAt = time.Now()
	trace.Compile = publishAt.Sub(compileStart).Milliseconds()
	if out != nil {
		trace.Stages = out.Stages
	}
	if compileErr == nil && out != nil {
		if gate != nil {
			gate.observe(cost, publishAt.Sub(compileStart))
		}
		trace.Reason = linkReason(out, allowSplit)
		trace.Libraries = out.Libraries
		trace.PCH = pchClass(out.PCH)
		a.cfg.Metrics.IncCounter("acbe_compile_paths_total", map[string]string{"board": job.BaseFQBN, "reason": trace.Reason, "pch": trace.PCH}, 1)
	}
	if releaseSlot != nil {
		// Release compile slot immediately after compiler finishes (before object-storage upload!)
		releaseSlot()
	}

	if leaseLost.Load() {
		stopHeartbeat()
		_ = del.Ack()
		return nil
	}

	if compileErr != nil {
		trace.Status = failureClass(compileErr.Error())
		if out != nil && out.Logs != "" {
			trace.Status = failureClass(out.Logs)
		}
		stopHeartbeat()
		retryable := errors.Is(ctx.Err(), context.Canceled) // worker shutting down -> requeue
		failRes := jobs.FailureResult{
			ErrorMessage: compileErr.Error(),
			Retryable:    retryable,
		}
		if out != nil {
			failRes.LogTail = out.Logs
			failRes.LogTruncated = out.LogTruncated
			failRes.CompileMS = out.CompileTime.Milliseconds()
		}
		a.failAndSettleWithTrace(job, claim.LeaseToken, del, failRes, trace)
		return nil
	}

	// Step 6: Upload verified immutable firmware artifact to A5 Object Storage.
	// If the canonical key holds corrupted/conflicting bytes (either detected during cache lookup
	// or surfaced as ErrConflict on Put), publish to a new content-addressed immutable recovery key
	// without ever mutating/overwriting existing objects, then advance the cache index pointer.
	var fwKey string
	if job.StandardLink {
		fwKey, err = storage.FirmwareRecoveryObjectKey(bm.BuildHash, out.SHA256, out.FirmwareExt, "std")
	} else {
		fwKey, err = storage.FirmwareObjectKey(bm.BuildHash, out.FirmwareExt)
	}
	if err != nil {
		stopHeartbeat()
		a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "compute firmware object key failed: " + err.Error(),
			CompileMS:    out.CompileTime.Milliseconds(),
			Retryable:    false,
		})
		return nil
	}
	healedArtifact := corruptArtifactKey != ""
	healedOldKey := corruptArtifactKey
	preserveIndex := false
	if corruptArtifactKey != "" && corruptArtifactKey == fwKey {
		if recKey, recErr := storage.FirmwareRecoveryObjectKey(bm.BuildHash, out.SHA256, out.FirmwareExt, ""); recErr == nil {
			healedOldKey = fwKey
			fwKey = recKey
			healedArtifact = true
		}
	}

	putOpts := storage.PutOptions{
		ContentType:    "application/octet-stream",
		ExpectedSHA256: out.SHA256,
		ExpectedSize:   out.FirmwareSize,
		UserMeta: map[string]string{
			"fqbn":       normIn.Spec.BaseFQBN,
			"build_hash": bm.BuildHash,
		},
	}
	_, putErr := a.cfg.Storage.Put(jobCtx, fwKey, bytes.NewReader(out.FirmwareBytes), putOpts)
	if errors.Is(putErr, storage.ErrConflict) {
		// Existing object at fwKey has differing/corrupted content. Publish to a fresh immutable recovery key.
		suffix := ""
		recKey, recErr := storage.FirmwareRecoveryObjectKey(bm.BuildHash, out.SHA256, out.FirmwareExt, suffix)
		if recErr == nil && recKey == fwKey {
			suffix = jobs.NewLeaseToken()[:8]
			recKey, recErr = storage.FirmwareRecoveryObjectKey(bm.BuildHash, out.SHA256, out.FirmwareExt, suffix)
		}
		if recErr == nil {
			_, putErr = a.cfg.Storage.Put(jobCtx, recKey, bytes.NewReader(out.FirmwareBytes), putOpts)
			if errors.Is(putErr, storage.ErrConflict) && suffix == "" {
				// Even the deterministic recovery key was corrupted on disk -> fall back to a unique suffix.
				if uniqKey, uErr := storage.FirmwareRecoveryObjectKey(bm.BuildHash, out.SHA256, out.FirmwareExt, jobs.NewLeaseToken()[:8]); uErr == nil {
					recKey = uniqKey
					_, putErr = a.cfg.Storage.Put(jobCtx, recKey, bytes.NewReader(out.FirmwareBytes), putOpts)
				}
			}
			if putErr == nil {
				oldKey := fwKey
				fwKey = recKey
				// A compiler can emit different bytes for the same inputs, e.g.
				// standard fallback vs a newly warmed Split-Link base. Never
				// replace a healthy winner solely because Put conflicted.
				if job.StandardLink {
					preserveIndex = true
				} else if healedOldKey == "" {
					existing, lookupErr := a.cfg.Repo.LookupCache(jobCtx, bm.BuildHash)
					switch {
					case errors.Is(lookupErr, jobs.ErrNotFound):
						// No indexed artifact to repair. Normal jobs may fill the cache.
					case lookupErr != nil || existing == nil:
						preserveIndex = true
					default:
						check := storage.FetchVerifiedCacheArtifact(jobCtx, a.cfg.Storage, existing.ArtifactKey, io.Discard, existing.FirmwareSHA256, existing.FirmwareSize)
						switch {
						case check.Invalidated || check.Reason == "not_found":
							healedOldKey = existing.ArtifactKey
							_ = jobs.InvalidateCacheIfKey(jobCtx, a.cfg.Repo, bm.BuildHash, healedOldKey)
						case check.Hit && existing.ArtifactKey == recKey && existing.FirmwareSHA256 == out.SHA256:
							// The original remains corrupt. Reuse the verified repair.
							healedOldKey = oldKey
						default:
							preserveIndex = true
						}
					}
				}
				healedArtifact = healedOldKey != ""
			}
		}
	}
	if putErr != nil {
		stopHeartbeat()
		if leaseLost.Load() {
			_ = del.Ack()
			return nil
		}
		a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "upload firmware to object store failed: " + putErr.Error(),
			CompileMS:    out.CompileTime.Milliseconds(),
			LogTail:      out.Logs,
			LogTruncated: out.LogTruncated,
			Retryable:    !errors.Is(putErr, storage.ErrConflict),
		})
		return nil
	}

	// Step 7: Ensure BoM v3 persistence finished cleanly, then commit fenced terminal success
	// (atomically including any artifact_healed event) and record Prometheus metrics only after commit.
	if err := waitBoM(); err != nil {
		stopHeartbeat()
		if leaseLost.Load() {
			_ = del.Ack()
			return nil
		}
		a.failAndSettle(job, claim.LeaseToken, del, jobs.FailureResult{
			ErrorMessage: "persist BoM manifest failed: " + err.Error(),
			CompileMS:    out.CompileTime.Milliseconds(),
			LogTail:      out.Logs,
			LogTruncated: out.LogTruncated,
			Retryable:    true,
		})
		return nil
	}
	stopHeartbeat()
	if leaseLost.Load() {
		_ = del.Ack()
		return nil
	}

	linkMode := "standard"
	if out.SplitLink {
		linkMode = "split-link"
	}
	result := jobs.CompletionResult{
		CoreVersion:       builtCore,
		BuildHash:         bm.BuildHash,
		EnvironmentDigest: env.EnvironmentDigest,
		CacheHit:          false,
		ArtifactKey:       fwKey,
		FirmwareName:      out.FirmwareName,
		FirmwareSize:      out.FirmwareSize,
		FirmwareSHA256:    out.SHA256,
		PartitionSHA256:   out.PartitionSHA256,
		FlashBytes:        out.Usage.FlashBytes,
		FlashMaxBytes:     out.Usage.FlashMaxBytes,
		RAMBytes:          out.Usage.RAMBytes,
		RAMMaxBytes:       out.Usage.RAMMaxBytes,
		CompileMS:         out.CompileTime.Milliseconds(),
		LinkMode:          linkMode,
		LogTail:           out.Logs,
		LogTruncated:      out.LogTruncated,
		UpdateCacheIndex:  !preserveIndex && ((!job.NoCache && !job.StandardLink) || healedArtifact),
		HealedFromKey:     healedOldKey,
	}
	bypass, compErr := a.commitPublished(job.JobID, claim.LeaseToken, result)
	if bypass {
		healedArtifact = false
		preserveIndex = true
	}
	if compErr != nil {
		a.settleWriteError(job, del, compErr)
		return nil
	}

	if preserveIndex {
		a.cfg.Metrics.IncCounter("acbe_artifact_index_preserved_total", map[string]string{"arch_pool": string(job.ArchPool)}, 1)
	}
	if healedArtifact {
		a.cfg.Metrics.IncCounter("acbe_artifact_recoveries_total", map[string]string{
			"arch_pool": string(job.ArchPool),
		}, 1)
	}
	trace.Status = "ok"
	a.recordTerminalSuccessMetrics(job, out.CompileTime.Seconds())
	trace.Publish = time.Since(publishAt).Milliseconds()
	a.emitBuildFact(job, trace, "succeeded", false, linkMode, int(out.CompileTime.Milliseconds()), int(out.FirmwareSize), int(out.Usage.FlashBytes), int(out.Usage.RAMBytes), "", out.Logs)
	_ = del.Ack()
	return nil
}

// commitPublished runs only after the immutable object and BoM are durable.
// A concurrent cache winner rolls the first transaction back. Complete only this
// job in a new fenced transaction, without claiming a repair or moving the index.
func (a *Agent) commitPublished(id, token string, res jobs.CompletionResult) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := a.cfg.Repo.CompleteJob(ctx, id, a.cfg.WorkerID, token, res)
	if !res.UpdateCacheIndex || !errors.Is(err, jobs.ErrCacheConflict) {
		return false, err
	}
	res.UpdateCacheIndex = false
	res.HealedFromKey = ""
	_, err = a.cfg.Repo.CompleteJob(ctx, id, a.cfg.WorkerID, token, res)
	return true, err
}

func (a *Agent) failAndSettle(job *jobs.Job, leaseToken string, del queue.Delivery, res jobs.FailureResult) {
	a.failAndSettleWithTrace(job, leaseToken, del, res, ops.Trace{})
}

func (a *Agent) failAndSettleWithTrace(job *jobs.Job, leaseToken string, del queue.Delivery, res jobs.FailureResult, trace ops.Trace) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	updated, err := a.cfg.Repo.FailJob(ctx, job.JobID, a.cfg.WorkerID, leaseToken, res)
	if err != nil {
		a.settleWriteError(job, del, err)
		return
	}
	if updated.Status == jobs.StatusQueued {
		_ = del.Nak(2 * time.Second)
		return
	}
	a.cfg.Metrics.IncCounter("acbe_jobs_total", map[string]string{
		"arch_pool": string(job.ArchPool),
		"board":     job.BaseFQBN,
		"status":    string(jobs.StatusFailed),
	}, 1)
	a.emitBuildFact(job, trace, "failed", false, "standard", int(res.CompileMS), 0, 0, 0, res.ErrorMessage, res.LogTail)
	_ = del.Ack()
}

// emitBuildFact non-blockingly enqueues a permanent de-identified BuildFact into PostgreSQL analytics.
// Never retains user source code or full logs, and never blocks or fails compilation.
func (a *Agent) emitBuildFact(job *jobs.Job, trace ops.Trace, status string, cacheHit bool, linkMode string, compileMS, fwSize, flashB, ramB int, errMsg, logTail string) {
	if a.cfg.Analytics == nil || job == nil {
		return
	}
	now := time.Now().UTC()
	e2eMS := int(now.Sub(job.CreatedAt).Milliseconds())
	if e2eMS < 0 {
		e2eMS = 0
	}
	libs := trace.Libraries
	if len(libs) == 0 {
		libs = analytics.ExtractLibrariesFromSourcesOrLogs(job.SourceFiles, logTail)
	}
	var failCat, missHdr, errFP string
	if status == "failed" {
		diag := analytics.ClassifyBuildFailure(job.BaseFQBN, job.CoreVersion, errMsg, logTail, job.RequestHash)
		failCat = diag.Category
		missHdr = diag.MissingHeader
		errFP = diag.Fingerprint
	}
	if cacheHit {
		linkMode = "cache"
	} else if linkMode == "" {
		linkMode = "standard"
	}
	a.cfg.Analytics.EnqueueBuildFact(analytics.BuildFact{
		JobID:            job.JobID,
		CreatedAt:        job.CreatedAt,
		FinishedAt:       &now,
		OwnerHash:        analytics.HashOwner(a.cfg.Analytics.Secret(), job.OwnerID),
		BaseFQBN:         job.BaseFQBN,
		FullFQBN:         job.FullFQBN,
		ArchPool:         string(job.ArchPool),
		CoreVersion:      job.CoreVersion,
		OptionsSummary:   analytics.FormatOptionsSummary(job.BoardOptions),
		Status:           status,
		NoCache:          job.NoCache,
		CacheHit:         cacheHit,
		StandardLink:     job.StandardLink,
		LinkMode:         linkMode,
		LinkReason:       trace.Reason,
		PCHClass:         trace.PCH,
		CompileMS:        compileMS,
		QueueMS:          int(trace.Queue),
		E2EMS:            e2eMS,
		PrepareMS:        int(trace.Prepare),
		GateMS:           int(trace.Gate),
		PublishMS:        int(trace.Publish),
		Stages:           trace.Stages,
		FirmwareSize:     fwSize,
		FlashBytes:       flashB,
		RAMBytes:         ramB,
		Libraries:        libs,
		FailureCategory:  failCat,
		MissingHeader:    missHdr,
		ErrorFingerprint: errFP,
	})
}

func (a *Agent) recordTerminalSuccessMetrics(job *jobs.Job, compileSec float64) {
	labels := map[string]string{
		"arch_pool": string(job.ArchPool),
		"board":     job.BaseFQBN,
	}
	if compileSec > 0 {
		a.cfg.Metrics.ObserveHistogram("acbe_job_compile_duration_seconds", labels, compileSec)
	}
	e2e := time.Since(job.CreatedAt).Seconds()
	if e2e < 0 {
		e2e = 0
	}
	a.cfg.Metrics.ObserveHistogram("acbe_job_end_to_end_seconds", labels, e2e)
	a.cfg.Metrics.IncCounter("acbe_jobs_total", map[string]string{
		"arch_pool": string(job.ArchPool),
		"board":     job.BaseFQBN,
		"status":    string(jobs.StatusSucceeded),
	}, 1)
}
