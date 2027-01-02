package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/ops"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/worker"
)

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func parsePools(poolSingle, poolsCSV string) ([]boards.ArchPool, error) {
	raw := strings.TrimSpace(poolsCSV)
	if raw == "" {
		raw = strings.TrimSpace(poolSingle)
	}
	if raw == "" {
		return nil, fmt.Errorf("at least one architecture pool is required")
	}
	seen := make(map[boards.ArchPool]bool)
	var out []boards.ArchPool
	for _, part := range strings.Split(raw, ",") {
		p := boards.ArchPool(strings.TrimSpace(part))
		if p == "" {
			continue
		}
		if p != boards.PoolAVR && p != boards.PoolExtended && p != boards.PoolSTM32 && !p.IsESP32() {
			return nil, fmt.Errorf("unsupported arch pool %q (allowed: avr, esp32_xtensa, esp32_riscv, stm32, extended)", p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no valid architecture pools specified")
	}
	return out, nil
}

// worker-agent is the decoupled Phase-3A compilation worker process.
// It supports both dedicated single-pool mode (-pool esp32_xtensa) for multi-node clusters
// and shared-gate multi-pool mode (-pools avr,esp32_xtensa,esp32_riscv -max-compiles 4)
// for single-server 4C4G deployments without OOM risk.
func main() {
	poolFlag := flag.String("pool", envOrDefault("ACBE_ARCH_POOL", "esp32_xtensa"), "single architecture pool: avr | esp32_xtensa | esp32_riscv | stm32 | extended")
	poolsFlag := flag.String("pools", envOrDefault("ACBE_ARCH_POOLS", ""), "optional comma-separated architecture pools sharing one host compile gate (e.g. avr,esp32_xtensa,esp32_riscv)")
	workerID := flag.String("worker-id", envOrDefault("ACBE_WORKER_ID", ""), "unique worker identifier prefix (defaults to hostname-pool-pid)")
	slots := flag.Int("slots", envIntOrDefault("ACBE_SLOTS", 2), "concurrent consumer slots per pool")
	maxCompiles := flag.Int("max-compiles", envIntOrDefault("ACBE_MAX_COMPILES", 0), "host-wide simultaneous compile cap across all pools (0 -> slots)")
	baseDir := flag.String("base", envOrDefault("ACBE_BASE_DIR", "/opt/arduino-cloud-bench"), "read-only arduino-cli/core/SDK base dir")
	esp32CoreDirsRaw := flag.String("esp32-core-dirs", envOrDefault("ACBE_ESP32_CORE_DIRS", ""), "optional comma-separated ESP32 core version base dirs (first is default, e.g. 3.3.13=/opt/arduino-cloud-bench-esp32-3.3.13,4.0.0=/opt/arduino-cloud-bench)")
	tmpBase := flag.String("tmp", envOrDefault("ACBE_TMP_BASE", "/dev/shm/arduino-jobs"), "tmpfs ephemeral job workspace root")
	requireTmpfs := flag.Bool("require-tmpfs", true, "enforce that -tmp resides on a Linux tmpfs mount")
	enableBwrap := flag.Bool("bwrap", true, "enable bubblewrap filesystem/network sandbox")
	enableCgroup := flag.Bool("cgroup", true, "enable cgroup v2 hard resource limits via systemd-run")
	enableFastPath := flag.Bool("fastpath", true, "enable direct sandboxed fast-path with automatic arduino-cli fallback")
	splitLinkMode := flag.String("splitlink-mode", envOrDefault("ACBE_SPLIT_LINK_MODE", "off"), "experimental ESP32 Split-Link policy: off | allowlist | on (default off for strict toolchain equivalence)")
	splitLinkBoardsCSV := flag.String("splitlink-boards", envOrDefault("ACBE_SPLIT_LINK_BOARDS", ""), "comma-separated BaseFQBN allowlist when -splitlink-mode=allowlist")
	enableSplitLinkLegacy := flag.Bool("splitlink", false, "legacy alias for -splitlink-mode=on when explicitly set")
	enableHeuristicLibInherit := flag.Bool("heuristic-lib-inherit", strings.EqualFold(envOrDefault("ACBE_HEURISTIC_LIB_INHERIT", "false"), "true"), "opt-in heuristic cross-compile-option library inheritance (default false)")
	requirePrecompiled := flag.Bool("require-precompiled", true, "fail closed at startup if precompiled core.a is missing")
	enableAVR32U4 := flag.Bool("avr-32u4", strings.EqualFold(os.Getenv("ACBE_ENABLE_AVR32U4"), "true"), "audit and serve Leonardo and Micro on AVR workers")
	enableModels := flag.Bool("board-models", strings.EqualFold(os.Getenv("ACBE_ENABLE_BOARD_MODELS"), "true"), "audit and serve Pro Mini and ESP32 board models")
	pgDSN := flag.String("postgres", envOrDefault("ACBE_POSTGRES_DSN", ""), "PostgreSQL DSN (required in distributed mode)")
	natsURL := flag.String("nats", envOrDefault("ACBE_NATS_URL", ""), "NATS JetStream URL (required in distributed mode)")
	storageBackend := flag.String("storage", envOrDefault("ACBE_STORAGE_BACKEND", "local"), "storage backend: local | s3 | minio | oss")
	storageDir := flag.String("storage-dir", envOrDefault("ACBE_STORAGE_DIR", "./data/storage"), "local storage root dir")
	s3Endpoint := flag.String("s3-endpoint", envOrDefault("ACBE_S3_ENDPOINT", ""), "S3/MinIO/OSS endpoint URL")
	s3Region := flag.String("s3-region", envOrDefault("ACBE_S3_REGION", "us-east-1"), "S3/OSS region")
	s3Bucket := flag.String("s3-bucket", envOrDefault("ACBE_S3_BUCKET", ""), "S3/MinIO/OSS bucket name")
	s3Prefix := flag.String("s3-prefix", envOrDefault("ACBE_S3_PREFIX", ""), "optional S3 key prefix")
	s3AK := flag.String("s3-ak", envOrDefault("ACBE_S3_ACCESS_KEY", ""), "S3/MinIO/OSS access key")
	s3SK := flag.String("s3-sk", envOrDefault("ACBE_S3_SECRET_KEY", ""), "S3/MinIO/OSS secret key")
	bomDir := flag.String("bom-dir", envOrDefault("ACBE_BOM_DIR", ""), "optional local BoM v3 manifest directory")
	leaseDur := flag.Duration("lease", 45*time.Second, "job lease duration")
	metricsAddr := flag.String("metrics-addr", envOrDefault("ACBE_METRICS_ADDR", ":9091"), "worker /metrics & /healthz listen address")
	prewarmSTM32 := flag.Bool("stm32-prewarm", strings.EqualFold(os.Getenv("ACBE_STM32_PREWARM"), "true"), "prime isolated Blue Pill SDK objects after audit")
	warmPresets := flag.Bool("warm-presets", strings.EqualFold(os.Getenv("ACBE_WARM_PRESETS"), "true"), "refresh S3 N16R8 and C3 SuperMini on each configured core when idle")
	incremental := flag.Bool("incremental", strings.EqualFold(os.Getenv("ACBE_INCREMENTAL"), "true"), "reuse scoped multi-file objects in bwrap")
	adaptive := flag.Bool("adaptive-slots", strings.EqualFold(os.Getenv("ACBE_ADAPTIVE_SLOTS"), "true"), "reduce compile slots under sustained host pressure")
	prepare := flag.Bool("prepare-presets", false, "audit and seed fixed presets offline without connecting to PostgreSQL or NATS")
	prepareLibraries := flag.Bool("prepare-libraries", false, "verify and build installed heavy SDK libraries offline")
	presetDir := flag.String("preset-dir", os.Getenv("ACBE_PRESET_DIR"), "private path for verified preset snapshots")
	auditOnly := flag.Bool("audit-only", false, "audit configured pools without connecting to services")
	auditParallel := flag.Int("audit-parallel", envIntOrDefault("ACBE_AUDIT_PARALLEL", 2), "bounded pool audits (1-4)")
	opsAddr := flag.String("ops-addr", os.Getenv("ACBE_OPS_ADDR"), "optional private dashboard on loopback IP:port")
	cacheMode := flag.String("runtime-gc", envOrDefault("ACBE_RUNTIME_GC", "off"), "off | report | apply")
	budget := flag.Int("runtime-budget-mb", envIntOrDefault("ACBE_RUNTIME_BUDGET_MB", 6144), "total regenerable cache budget across cores")
	flag.Parse()
	if (*cacheMode != "off" && *cacheMode != "apply" && *cacheMode != "report") || *budget <= 0 {
		log.Fatal("invalid runtime cache policy")
	}
	capCompiles := *maxCompiles
	if capCompiles <= 0 {
		capCompiles = *slots
	}
	gate := worker.NewPriorityCompileGate(capCompiles, 15*time.Second)

	legacySplitSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "splitlink" {
			legacySplitSet = true
		}
	})
	modeStr := strings.ToLower(strings.TrimSpace(*splitLinkMode))
	if legacySplitSet {
		if *enableSplitLinkLegacy {
			modeStr = "on"
		} else {
			modeStr = "off"
		}
	}
	var splitEnabled bool
	var splitAllowlist map[string]bool
	switch modeStr {
	case "", "off", "false", "0":
		splitEnabled = false
	case "on", "true", "1":
		splitEnabled = true
	case "allowlist":
		splitEnabled = true
		splitAllowlist = make(map[string]bool)
		for _, part := range strings.Split(*splitLinkBoardsCSV, ",") {
			if f := strings.TrimSpace(part); f != "" {
				splitAllowlist[f] = true
			}
		}
		if len(splitAllowlist) == 0 {
			log.Fatalf("-splitlink-mode=allowlist requires at least one board in -splitlink-boards / ACBE_SPLIT_LINK_BOARDS")
		}
	default:
		log.Fatalf("invalid -splitlink-mode %q (allowed: off, allowlist, on)", *splitLinkMode)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	pools, err := parsePools(*poolFlag, *poolsFlag)
	if err != nil {
		log.Fatalf("invalid pool config: %v", err)
	}

	var esp32CoreSpecs []coreSpec
	if raw := strings.TrimSpace(*esp32CoreDirsRaw); raw != "" {
		seenVer := make(map[string]bool)
		for _, part := range strings.Split(raw, ",") {
			item := strings.TrimSpace(part)
			if item == "" {
				continue
			}
			eq := strings.IndexByte(item, '=')
			if eq <= 0 || eq == len(item)-1 {
				log.Fatalf("invalid -esp32-core-dirs entry %q (expected version=/path/to/base)", item)
			}
			ver := strings.TrimSpace(item[:eq])
			dir := strings.TrimSpace(item[eq+1:])
			if !boards.IsValidCoreVersion(ver) || dir == "" {
				log.Fatalf("invalid -esp32-core-dirs entry %q", item)
			}
			if seenVer[ver] {
				continue
			}
			seenVer[ver] = true
			esp32CoreSpecs = append(esp32CoreSpecs, coreSpec{Version: ver, BaseDir: dir})
		}
	}

	// Scope this worker's ephemeral job workspaces to a PID-isolated subdirectory under -tmp
	// so co-located workers (e.g. rolling blue-green upgrades) never delete each other's active builds.
	procTmpBase := filepath.Join(*tmpBase, fmt.Sprintf("w-%d", os.Getpid()))
	if err := os.MkdirAll(procTmpBase, 0o755); err != nil {
		log.Fatalf("create worker tmpfs subdir %s: %v", procTmpBase, err)
	}

	compileJobs := 1
	if len(pools) == 1 && *slots == 1 && (pools[0] == boards.PoolExtended || (*prewarmSTM32 && pools[0] == boards.PoolSTM32)) {
		compileJobs = 2
	}
	newPoolRunner := func(runnerBaseDir, tmpSub string) *compiler.Runner {
		tDir := procTmpBase
		if tmpSub != "" {
			tDir = filepath.Join(procTmpBase, tmpSub)
			if err := os.MkdirAll(tDir, 0o755); err != nil {
				_ = os.RemoveAll(procTmpBase)
				log.Fatalf("create runner tmpfs subdir %s: %v", tDir, err)
			}
		}
		r, err := compiler.NewRunner(compiler.RunnerConfig{
			Incremental: *incremental, PresetDir: *presetDir, BaseDir: runnerBaseDir, Idle: gate.WarmupAllowed, Load: gate.Load, Stopping: ctx.Done(), ManagedCache: *cacheMode != "off",
			TmpBase:                   tDir,
			RequireTmpfs:              *requireTmpfs,
			EnableFastPath:            *enableFastPath,
			EnableSplitLink:           splitEnabled,
			SplitLinkBoards:           splitAllowlist,
			EnableHeuristicLibInherit: *enableHeuristicLibInherit,
			CompileJobs:               compileJobs,
			Sandbox: sandbox.Config{
				BaseDir:        runnerBaseDir,
				EnableBwrap:    *enableBwrap,
				EnableCgroupV2: *enableCgroup,
				UseCCache:      false,
			},
		})
		if err != nil {
			_ = os.RemoveAll(procTmpBase)
			log.Fatalf("init compiler runner (%s): %v", runnerBaseDir, err)
		}
		return r
	}

	var allRunners []*compiler.Runner
	baseRunner := newPoolRunner(*baseDir, "")
	allRunners = append(allRunners, baseRunner)

	esp32RunnersByVer := make(map[string]*compiler.Runner, len(esp32CoreSpecs))
	for _, cs := range esp32CoreSpecs {
		if filepath.Clean(cs.BaseDir) == filepath.Clean(*baseDir) {
			esp32RunnersByVer[cs.Version] = baseRunner
		} else {
			r := newPoolRunner(cs.BaseDir, "esp32-"+strings.ReplaceAll(cs.Version, ".", "_"))
			esp32RunnersByVer[cs.Version] = r
			allRunners = append(allRunners, r)
		}
	}
	defer func() {
		for _, r := range allRunners {
			r.WaitPendingMaterializations()
		}
		_ = os.RemoveAll(procTmpBase)
	}()

	defaultESP32Core := ""
	fixedPresets := hotPresets
	if len(esp32CoreSpecs) > 0 {
		defaultESP32Core = esp32CoreSpecs[0].Version
		if info, err := os.Stat(filepath.Join(esp32CoreSpecs[0].BaseDir, "user", "libraries", "U8g2", "src", "U8g2lib.h")); err == nil && info.Mode().IsRegular() {
			fixedPresets = append(fixedPresets, oledPreset)
		}
	}
	audits := auditPools(ctx, pools, *baseDir, esp32CoreSpecs, baseRunner, esp32RunnersByVer, *requirePrecompiled, *enableAVR32U4, *enableModels, *auditParallel)
	presetRunner := baseRunner
	if defaultESP32Core != "" {
		presetRunner = esp32RunnersByVer[defaultESP32Core]
	}
	libraries := libraryPlan(presetRunner, baseRunner, defaultESP32Core)
	if *prepare || *auditOnly || *prepareLibraries {
		for res := range audits {
			if res.err != nil {
				log.Fatal(res.err)
			}
		}
		if *prepareLibraries {
			for _, target := range libraries {
				if err := target.build(ctx, func() bool { return ctx.Err() == nil }); err != nil {
					log.Fatalf("prebuild %s %s: %v", target.fqbn, target.header, err)
				}
			}
		}
		if *prepare {
			if *presetDir == "" {
				log.Fatal("prepare-presets requires a private preset directory")
			}
			if len(pools) == 1 && pools[0] == boards.PoolSTM32 {
				err = baseRunner.PrepareBluePillPresets(ctx)
			} else {
				err = preparePresets(ctx, presetRunner, defaultESP32Core, fixedPresets)
			}
			if err != nil {
				log.Fatal(err)
			}
		}
		return
	}

	// Reap orphaned tmpfs dirs left behind ONLY by dead worker PIDs (never live sibling workers).
	if cleaned := compiler.CleanupDeadWorkerDirs(*tmpBase, 10*time.Minute); cleaned > 0 {
		log.Printf("cleaned %d orphaned dead-worker tmpfs dir(s) in %s at startup", cleaned, *tmpBase)
	}
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				deadCleaned := compiler.CleanupDeadWorkerDirs(*tmpBase, 10*time.Minute)
				staleCleaned := 0
				for _, r := range allRunners {
					staleCleaned += r.CleanupStaleWorkDirs(10 * time.Minute)
				}
				if total := deadCleaned + staleCleaned; total > 0 {
					log.Printf("reaped %d stale tmpfs work dir(s) in %s", total, *tmpBase)
				}
			}
		}
	}()

	if *pgDSN == "" || *natsURL == "" {
		log.Fatalf("both -postgres (ACBE_POSTGRES_DSN) and -nats (ACBE_NATS_URL) are required for worker-agent")
	}

	pgRepo, err := jobs.NewPostgresRepository(ctx, *pgDSN, false)
	if err != nil {
		log.Fatalf("init postgres repo: %v", err)
	}
	defer pgRepo.Close()

	nb, err := queue.NewNATSBroker(queue.NATSConfig{URL: *natsURL, AckWait: *leaseDur})
	if err != nil {
		log.Fatalf("init NATS broker: %v", err)
	}
	if err := nb.EnsureStreams(ctx); err != nil {
		log.Fatalf("ensure JetStream stream: %v", err)
	}
	defer nb.Close()

	store, err := storage.NewFromConfig(storage.Config{
		Backend:  *storageBackend,
		LocalDir: *storageDir,
		S3: storage.S3Config{
			Endpoint:    *s3Endpoint,
			Region:      *s3Region,
			Bucket:      *s3Bucket,
			KeyPrefix:   *s3Prefix,
			AccessKeyID: *s3AK,
			SecretKey:   *s3SK,
		},
	})
	if err != nil {
		log.Fatalf("init object storage (%s): %v", *storageBackend, err)
	}

	var bomStore *bom.Store
	if *bomDir != "" {
		bs, err := bom.NewStore(*bomDir)
		if err != nil {
			log.Fatalf("init local BoM store: %v", err)
		}
		bomStore = bs
	}

	reg := metrics.NewRegistry()

	analyticsStore := analytics.NewStore(pgRepo.Pool(), []byte(os.Getenv("ACBE_SESSION_SECRET")))
	defer analyticsStore.Close()

	monitor := ops.New(pgRepo)
	monitor.SetAnalytics(analyticsStore)
	if *adaptive {
		go watchCapacity(ctx, gate, capCompiles, monitor, reg)
	}
	localDashboard(ctx, *opsAddr, monitor)
	if *cacheMode != "off" && *enableFastPath {
		go manage(ctx, allRunners, *cacheMode == "apply", *budget, monitor, reg, analyticsStore)
	}
	startAnalyticsLoops(ctx, analyticsStore, pgRepo, nb, monitor, gate, *workerID, capCompiles, *tmpBase)
	var ready atomic.Int32
	if *metricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("/metrics", reg.Handler())
		mux.HandleFunc("/readyz", func(w http.ResponseWriter, req *http.Request) {
			n := int(ready.Load())
			w.Header().Set("Content-Type", "application/json")
			probe, done := context.WithTimeout(req.Context(), 2*time.Second)
			defer done()
			if n != len(pools) || ctx.Err() != nil || pgRepo.Ping(probe) != nil || nb.Ping(probe) != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			fmt.Fprintf(w, `{"ready_pools":%d,"total_pools":%d}`, n, len(pools))
		})
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
		msrv := &http.Server{Addr: *metricsAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go func() {
			<-ctx.Done()
			sc, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			_ = msrv.Shutdown(sc)
		}()
		go func() {
			log.Printf("worker metrics listening on %s", *metricsAddr)
			if err := msrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("worker metrics server error: %v", err)
			}
		}()
	}

	log.Printf("worker-agent starting (pools=%v slots_per_pool=%d max_compiles=%d bwrap=%v cgroupv2=%v fastpath=%v splitlink=%s heuristic_lib_inherit=%v tmpfs=%v)",
		pools, *slots, capCompiles, *enableBwrap, *enableCgroup, *enableFastPath, modeStr, *enableHeuristicLibInherit, *requireTmpfs)

	var wg sync.WaitGroup
	errCh := make(chan error, len(pools))
	for res := range audits {
		if res.err != nil {
			if ctx.Err() != nil {
				break
			}
			log.Fatal(res.err)
		}
		archPool := res.pool
		if archPool == boards.PoolSTM32 && *prewarmSTM32 {
			start := time.Now()
			if err := baseRunner.PrepareBluePill(ctx); err != nil {
				log.Printf("STM32 prewarm incomplete, falling back for missing profiles: %v", err)
			} else {
				log.Printf("STM32 prewarm complete profiles=base,Wire duration=%s", time.Since(start))
			}
		}
		wid := *workerID
		if wid != "" && len(pools) > 1 {
			wid = fmt.Sprintf("%s-%s", wid, archPool)
		}
		agCfg := worker.Config{
			WorkerID:      wid,
			ArchPool:      archPool,
			Slots:         *slots,
			LeaseDuration: *leaseDur,
			CompileGate:   gate,
			Monitor:       monitor,
			Analytics:     analyticsStore,
			DrainTimeout:  60 * time.Second,
			Repo:          pgRepo,
			Broker:        nb,
			Storage:       store,
			BoMStore:      bomStore,
			Metrics:       reg,
		}
		if targets := res.targets; len(targets) > 0 {
			agCfg.RuntimeTargets = targets
			agCfg.DefaultCoreVersion = defaultESP32Core
		} else {
			agCfg.Compiler = baseRunner
			agCfg.BaseDir = *baseDir
			agCfg.Envs = res.envs
		}
		agent, err := worker.NewAgent(agCfg)
		if err != nil {
			log.Fatalf("init worker agent (%s): %v", archPool, err)
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			err := agent.RunReady(ctx, func() {
				reg.SetGauge("acbe_pool_ready", map[string]string{"arch_pool": string(archPool)}, 1)
				ready.Add(1)
				monitor.Ready(string(archPool))
				log.Printf("pool ready %s", archPool)
			})
			if err != nil {
				errCh <- err
				cancel()
			}
		}()
	}
	if len(pools) == 1 && pools[0] == boards.PoolExtended && *incremental && strings.EqualFold(os.Getenv("ACBE_EXTENDED_PREWARM"), "true") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			warmVariants(ctx, baseRunner, gate)
		}()
	}
	if *warmPresets && capCompiles >= 2 && *enableFastPath && len(libraries) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			refreshLibraries(ctx, libraries, gate)
		}()
	}
	if *warmPresets && capCompiles >= 2 && *enableFastPath {
		for _, target := range presetPlan(esp32CoreSpecs, esp32RunnersByVer, presetRunner, fixedPresets) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				refreshPresets(ctx, target, gate, pgRepo)
			}()
		}
	}
	wg.Wait()
	close(errCh)
	for runErr := range errCh {
		if runErr != nil {
			log.Fatalf("worker-agent exited with error: %v", runErr)
		}
	}
	log.Printf("worker-agent shut down cleanly")
}

// A single-slot worker cannot reserve a gate slot for background work.
// Cancel on foreground demand and bound retries on a busy host.
func warmVariants(ctx context.Context, r *compiler.Runner, gate *worker.PriorityCompileGate) {
	ctx, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	for _, id := range []string{boards.Pico, boards.Minima, boards.UnoR4WiFi} {
		for attempt := 0; attempt < 2; {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			if !gate.WarmupAllowed() {
				continue
			}
			attempt++
			build, cancel := context.WithCancel(ctx)
			go func() {
				tick := time.NewTicker(200 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-build.Done():
						return
					case <-tick.C:
						if !gate.WarmupAllowed() {
							cancel()
							return
						}
					}
				}
			}()
			size, err := r.WarmVariant(build, id)
			interrupted := build.Err() != nil
			cancel()
			if interrupted {
				continue
			}
			if err != nil {
				log.Printf("variant prewarm skipped %s: %v", id, err)
			} else {
				log.Printf("variant prewarm ready %s bytes=%d", id, size)
			}
			break
		}
	}
}
