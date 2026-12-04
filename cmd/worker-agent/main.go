package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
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

// worker-agent is the decoupled Phase-3A compilation worker process.
// Each worker instance binds strictly to ONE architecture pool (avr, esp32_xtensa, or esp32_riscv),
// audits its own toolchain via fail-closed BoM v3 at startup, pulls leased jobs from NATS JetStream,
// runs isolated bwrap + cgroup v2 + tmpfs compiles, and uploads verified artifacts to A5 Object Storage.
func main() {
	poolFlag := flag.String("pool", envOrDefault("ACBE_ARCH_POOL", "esp32_xtensa"), "architecture pool: avr | esp32_xtensa | esp32_riscv")
	workerID := flag.String("worker-id", envOrDefault("ACBE_WORKER_ID", ""), "unique worker identifier (defaults to hostname-pool-pid)")
	slots := flag.Int("slots", 2, "concurrent compile slots (each runs arduino-cli --jobs 1)")
	baseDir := flag.String("base", envOrDefault("ACBE_BASE_DIR", "/opt/arduino-cloud-bench"), "read-only arduino-cli/core/SDK base dir")
	tmpBase := flag.String("tmp", envOrDefault("ACBE_TMP_BASE", "/dev/shm/arduino-jobs"), "tmpfs ephemeral job workspace root")
	requireTmpfs := flag.Bool("require-tmpfs", true, "enforce that -tmp resides on a Linux tmpfs mount")
	enableBwrap := flag.Bool("bwrap", true, "enable bubblewrap filesystem/network sandbox")
	enableCgroup := flag.Bool("cgroup", true, "enable cgroup v2 hard resource limits via systemd-run")
	enableFastPath := flag.Bool("fastpath", true, "enable direct sandboxed fast-path with automatic arduino-cli fallback")
	requirePrecompiled := flag.Bool("require-precompiled", true, "fail closed at startup if precompiled core.a is missing")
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
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	archPool := boards.ArchPool(*poolFlag)
	log.Printf("auditing BoM v3 environment for arch_pool=%s base=%s...", archPool, *baseDir)
	envs, err := worker.CollectPoolEnvironments(bom.CollectorOptions{
		BaseDir:                *baseDir,
		RequirePrecompiledCore: *requirePrecompiled,
	}, archPool)
	if err != nil {
		log.Fatalf("FAIL-CLOSED startup BoM v3 audit failed: %v", err)
	}
	for fqbn, env := range envs {
		log.Printf("  audited %-20s core=%s env_digest=%s", fqbn, env.CoreVersion, env.EnvironmentDigest[:16])
	}

	runner, err := compiler.NewRunner(compiler.RunnerConfig{
		BaseDir:        *baseDir,
		TmpBase:        *tmpBase,
		RequireTmpfs:   *requireTmpfs,
		EnableFastPath: *enableFastPath,
		CompileJobs:    1, // Phase-2 verified optimal per-slot parallelism
		Sandbox: sandbox.Config{
			BaseDir:        *baseDir,
			EnableBwrap:    *enableBwrap,
			EnableCgroupV2: *enableCgroup,
			UseCCache:      false,
		},
	})
	if err != nil {
		log.Fatalf("init compiler runner: %v", err)
	}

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
	agent, err := worker.NewAgent(worker.Config{
		WorkerID:      *workerID,
		ArchPool:      archPool,
		Slots:         *slots,
		LeaseDuration: *leaseDur,
		Repo:          pgRepo,
		Broker:        nb,
		Storage:       store,
		BoMStore:      bomStore,
		Compiler:      runner,
		Metrics:       reg,
		Envs:          envs,
	})
	if err != nil {
		log.Fatalf("init worker agent: %v", err)
	}

	if *metricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("/metrics", reg.Handler())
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

	log.Printf("worker-agent starting (pool=%s slots=%d bwrap=%v cgroupv2=%v tmpfs=%v)", archPool, *slots, *enableBwrap, *enableCgroup, *requireTmpfs)
	if err := agent.Run(ctx); err != nil {
		log.Fatalf("worker-agent exited with error: %v", err)
	}
	log.Printf("worker-agent shut down cleanly")
}
