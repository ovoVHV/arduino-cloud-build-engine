package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/api"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/shares"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/web"
)

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// api-server is the stateless Phase-3A Control Plane HTTP/SSE/BoM/Metrics server.
// It performs ZERO local compilation — all builds are dispatched via NATS JetStream
// to isolated architecture Worker pools and tracked durably in PostgreSQL.
func main() {
	addr := flag.String("addr", envOrDefault("ACBE_ADDR", ":8080"), "HTTP listen address")
	pgDSN := flag.String("postgres", envOrDefault("ACBE_POSTGRES_DSN", ""), "PostgreSQL DSN (empty -> in-memory repo for dev)")
	natsURL := flag.String("nats", envOrDefault("ACBE_NATS_URL", ""), "NATS JetStream URL (empty -> in-memory broker for dev)")
	storageBackend := flag.String("storage", envOrDefault("ACBE_STORAGE_BACKEND", "local"), "storage backend: local | s3 | minio | oss")
	storageDir := flag.String("storage-dir", envOrDefault("ACBE_STORAGE_DIR", "./data/storage"), "local storage root directory")
	s3Endpoint := flag.String("s3-endpoint", envOrDefault("ACBE_S3_ENDPOINT", ""), "S3/MinIO/OSS endpoint URL")
	s3Region := flag.String("s3-region", envOrDefault("ACBE_S3_REGION", "us-east-1"), "S3/OSS region")
	s3Bucket := flag.String("s3-bucket", envOrDefault("ACBE_S3_BUCKET", ""), "S3/MinIO/OSS bucket name")
	s3Prefix := flag.String("s3-prefix", envOrDefault("ACBE_S3_PREFIX", ""), "optional S3 key prefix")
	s3AK := flag.String("s3-ak", envOrDefault("ACBE_S3_ACCESS_KEY", ""), "S3/MinIO/OSS access key")
	s3SK := flag.String("s3-sk", envOrDefault("ACBE_S3_SECRET_KEY", ""), "S3/MinIO/OSS secret key")
	bomDir := flag.String("bom-dir", envOrDefault("ACBE_BOM_DIR", ""), "optional local BoM v3 manifest directory")
	defaultLibsDir := envOrDefault("ACBE_LIBRARIES_DIR", "")
	if defaultLibsDir == "" {
		if baseDir := envOrDefault("ACBE_BASE_DIR", ""); baseDir != "" {
			defaultLibsDir = filepath.Join(baseDir, "user", "libraries")
		}
	}
	librariesDir := flag.String("libraries-dir", defaultLibsDir, "optional read-only user/libraries directory for GET /v1/libraries")
	serveWeb := flag.Bool("web", envOrDefault("ACBE_SERVE_WEB", "true") != "false", "serve embedded Classroom Web IDE & WebSerial flasher on /")
	corsOrigin := flag.String("cors-origin", envOrDefault("ACBE_CORS_ORIGIN", "*"), "CORS Access-Control-Allow-Origin header (empty to disable)")
	maxQueueDepth := flag.Int("max-queue", envIntOrDefault("ACBE_MAX_QUEUE", 500), "maximum queued jobs before returning HTTP 429 backpressure")
	sessionSecret := flag.String("session-secret", envOrDefault("ACBE_SESSION_SECRET", ""), "HMAC-SHA256 secret for signing browser session cookies (set persistently in production)")
	defaultSessionTTL := 7 * 24 * time.Hour
	if raw := strings.TrimSpace(os.Getenv("ACBE_SESSION_TTL")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			defaultSessionTTL = d
		}
	}
	sessionTTL := flag.Duration("session-ttl", defaultSessionTTL, "server-enforced lifetime of signed browser session cookies")
	apiKeysRaw := flag.String("api-keys", envOrDefault("ACBE_API_KEYS", ""), "comma-separated API keys (tenant:secret or tenant:secret:admin)")
	requireAuth := flag.Bool("require-auth", strings.EqualFold(envOrDefault("ACBE_REQUIRE_AUTH", "false"), "true"), "require valid API key on job submission and access (disables anonymous browser sessions)")
	trustProxy := flag.Bool("trust-proxy", !strings.EqualFold(envOrDefault("ACBE_TRUST_PROXY", "true"), "false"), "trust X-Forwarded-For / X-Real-IP from loopback/private reverse proxies")
	rateOwnerRPM := flag.Int("rate-limit-owner-rpm", envIntOrDefault("ACBE_RATE_LIMIT_OWNER_RPM", 20), "per-session/tenant job submit rate limit (req/min; 0 disables)")
	rateOwnerBurst := flag.Int("rate-limit-owner-burst", envIntOrDefault("ACBE_RATE_LIMIT_OWNER_BURST", 10), "per-session/tenant job submit burst")
	rateIPRPM := flag.Int("rate-limit-ip-rpm", envIntOrDefault("ACBE_RATE_LIMIT_IP_RPM", 240), "per-IP job submit flood ceiling (req/min; NAT-friendly default; 0 disables)")
	rateIPBurst := flag.Int("rate-limit-ip-burst", envIntOrDefault("ACBE_RATE_LIMIT_IP_BURST", 120), "per-IP job submit burst")
	maxActiveOwner := flag.Int("max-active-per-owner", envIntOrDefault("ACBE_MAX_ACTIVE_PER_OWNER", 3), "max concurrent queued+running builds per browser session (0 disables)")
	maxActiveTenant := flag.Int("max-active-per-tenant", envIntOrDefault("ACBE_MAX_ACTIVE_PER_TENANT", 50), "max concurrent queued+running builds per API-key tenant (0 disables)")
	enableSTM32 := flag.Bool("stm32", strings.EqualFold(os.Getenv("ACBE_ENABLE_STM32"), "true"), "enable Blue Pill submissions (requires an audited stm32 worker)")
	enableAVR32U4 := flag.Bool("avr-32u4", strings.EqualFold(os.Getenv("ACBE_ENABLE_AVR32U4"), "true"), "expose Leonardo and Micro after AVR worker audit")
	enableExtended := flag.Bool("extended-boards", strings.EqualFold(os.Getenv("ACBE_ENABLE_EXTENDED_BOARDS"), "true"), "enable audited ESP8266, UNO R4 and Pico targets")
	enableModels := flag.Bool("board-models", strings.EqualFold(os.Getenv("ACBE_ENABLE_BOARD_MODELS"), "true"), "expose Pro Mini and ESP32 models after worker audit")
	esp32CoresRaw := flag.String("esp32-cores", envOrDefault("ACBE_ESP32_CORES", boards.DefaultESP32Core), "installed ESP32 core versions (first is default, e.g. 3.3.13,4.0.0)")
	sweepInterval := flag.Duration("sweep-interval", 5*time.Second, "expired-lease crash recovery sweep interval")
	defaultStaleQueued := 60 * time.Second
	if raw := os.Getenv("ACBE_STALE_QUEUED_AGE"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			defaultStaleQueued = d
		}
	}
	staleQueuedAge := flag.Duration("stale-queued-age", defaultStaleQueued, "re-dispatch unclaimed queued jobs older than this duration")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	var repo jobs.Repository
	var analyticsStore *analytics.Store
	var shareStore *shares.Store
	if *pgDSN != "" {
		pgRepo, err := jobs.NewPostgresRepository(ctx, *pgDSN, true)
		if err != nil {
			log.Fatalf("init postgres repository: %v", err)
		}
		defer pgRepo.Close()
		repo = pgRepo
		shareStore, err = shares.New(ctx, pgRepo.Pool())
		if err != nil {
			log.Fatalf("init project shares: %v", err)
		}
		go shareStore.RunCleanup(ctx)
		analyticsStore = analytics.NewStore(pgRepo.Pool(), []byte(*sessionSecret))
		defer analyticsStore.Close()
		log.Printf("connected to PostgreSQL and applied Phase-3A + Product Operations schema")
	} else {
		repo = jobs.NewMemoryRepository()
		log.Printf("WARNING: running with in-memory job repository (set -postgres / ACBE_POSTGRES_DSN for production)")
	}

	var broker queue.Broker
	if *natsURL != "" {
		nb, err := queue.NewNATSBroker(queue.NATSConfig{URL: *natsURL})
		if err != nil {
			log.Fatalf("init NATS JetStream broker: %v", err)
		}
		if err := nb.EnsureStreams(ctx); err != nil {
			log.Fatalf("ensure JetStream streams: %v", err)
		}
		defer nb.Close()
		broker = nb
		log.Printf("connected to NATS JetStream (%s)", *natsURL)
	} else {
		mb := queue.NewMemoryBroker(1024)
		defer mb.Close()
		broker = mb
		log.Printf("WARNING: running with in-memory queue broker (set -nats / ACBE_NATS_URL for production)")
	}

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
	sweeper := jobs.NewRecoverySweeper(repo, broker, reg, *sweepInterval)
	sweeper.SetStaleQueuedAge(*staleQueuedAge)
	go sweeper.Run(ctx)

	var webHandler http.Handler
	if *serveWeb {
		libRoot := *librariesDir
		webHandler = web.HandlerWithOptions(web.HandlerOptions{
			LibrariesProvider: func() []web.SEOLibrary {
				if libRoot == "" {
					return nil
				}
				src := api.ScanLibrariesDir(libRoot)
				out := make([]web.SEOLibrary, 0, len(src))
				for _, l := range src {
					out = append(out, web.SEOLibrary{
						Name:          l.Name,
						Version:       l.Version,
						Header:        l.Header,
						Category:      l.Category,
						Sentence:      l.Sentence,
						Architectures: l.Architectures,
					})
				}
				return out
			},
		})
	}

	if *sessionSecret == "" && !*requireAuth {
		log.Printf("WARNING: ACBE_SESSION_SECRET not set; using ephemeral per-process cookie signing key (set ACBE_SESSION_SECRET in production)")
	}
	parsedKeys := api.ParseAPIKeys(*apiKeysRaw)
	if *requireAuth && len(parsedKeys) == 0 {
		log.Fatalf("ACBE_REQUIRE_AUTH=true requires at least one entry in -api-keys / ACBE_API_KEYS")
	}

	esp32Cores, err := boards.ParseESP32CoreVersions(*esp32CoresRaw)
	if err != nil {
		log.Fatalf("invalid -esp32-cores / ACBE_ESP32_CORES: %v", err)
	}

	srv, err := api.NewServer(api.Config{
		Repo:                   repo,
		Broker:                 broker,
		Storage:                store,
		BoMStore:               bomStore,
		Metrics:                reg,
		Analytics:              analyticsStore,
		Shares:                 shareStore,
		CORSOrigin:             *corsOrigin,
		MaxQueueDepth:          *maxQueueDepth,
		LibrariesDir:           *librariesDir,
		WebHandler:             webHandler,
		SessionSecret:          *sessionSecret,
		SessionTTL:             *sessionTTL,
		APIKeys:                parsedKeys,
		RequireAuth:            *requireAuth,
		TrustProxy:             *trustProxy,
		RateLimitPerOwnerRPM:   *rateOwnerRPM,
		RateLimitPerOwnerBurst: *rateOwnerBurst,
		RateLimitPerIPRPM:      *rateIPRPM,
		RateLimitPerIPBurst:    *rateIPBurst,
		MaxActivePerOwner:      *maxActiveOwner,
		MaxActivePerTenant:     *maxActiveTenant,
		ESP32CoreVersions:      esp32Cores,
		EnableSTM32:            *enableSTM32,
		EnableAVR32U4:          *enableAVR32U4,
		EnableExtended:         *enableExtended,
		EnableModels:           *enableModels,
	})
	if err != nil {
		log.Fatalf("init API server: %v", err)
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		srv.Close()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("Arduino Cloud Build Engine Control Plane API listening on %s (storage=%s)", *addr, *storageBackend)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("HTTP server error: %v", err)
	}
}
