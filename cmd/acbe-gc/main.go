package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/manifestfile"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type gcConfig struct {
	PostgresDSN  string
	StorageDir   string
	BoMDir       string
	JobTTL          time.Duration
	CacheTTL        time.Duration
	EventTTL        time.Duration
	SessionTTL      time.Duration
	WorkerSampleTTL time.Duration
	MaxStorageMB    int64
	MinAge       time.Duration
	DryRun       bool
}

type liveRefs struct {
	ArtifactKeys map[string]bool
	BuildHashes  map[string]bool
	EnvDigests   map[string]bool
}

type gcStats struct {
	JobsDeleted      int64
	CacheTTLDeleted  int64
	CacheCapDeleted  int64
	EventsDeleted    int64
	SessionsDeleted  int64
	SamplesDeleted   int64
	TmpFilesDeleted  int64
	ArtifactsDeleted int64
	MetaDeleted      int64
	BoMsDeleted      int64
	EmptyDirsRemoved int64
	BytesReclaimed   int64
	KeptObjects      int64
	KeptBytes        int64
}

func envDurationHours(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
		return d
	}
	if days, err := strconv.Atoi(raw); err == nil && days >= 0 {
		return time.Duration(days) * 24 * time.Hour
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return fallback
	}
	return v
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[acbe-gc] ")

	defaultJobTTL := envDurationHours("ACBE_GC_JOB_TTL", envDurationHours("ACBE_GC_JOB_TTL_DAYS", 7*24*time.Hour))
	defaultCacheTTL := envDurationHours("ACBE_GC_CACHE_TTL", envDurationHours("ACBE_GC_CACHE_TTL_DAYS", 7*24*time.Hour))
	defaultEventTTL := envDurationHours("ACBE_GC_EVENT_TTL", envDurationHours("ACBE_GC_EVENT_TTL_DAYS", 90*24*time.Hour))
	defaultSessionTTL := envDurationHours("ACBE_GC_SESSION_TTL", envDurationHours("ACBE_GC_SESSION_TTL_DAYS", 90*24*time.Hour))
	defaultSampleTTL := envDurationHours("ACBE_GC_WORKER_SAMPLE_TTL", envDurationHours("ACBE_GC_WORKER_SAMPLE_TTL_DAYS", 180*24*time.Hour))
	defaultMaxMB := envInt64("ACBE_GC_MAX_STORAGE_MB", 4096)

	var cfg gcConfig
	flag.StringVar(&cfg.PostgresDSN, "postgres-dsn", strings.TrimSpace(os.Getenv("ACBE_POSTGRES_DSN")), "PostgreSQL DSN (defaults to ACBE_POSTGRES_DSN)")
	flag.StringVar(&cfg.StorageDir, "storage-dir", strings.TrimSpace(os.Getenv("ACBE_STORAGE_DIR")), "LocalStore root directory (defaults to ACBE_STORAGE_DIR)")
	flag.StringVar(&cfg.BoMDir, "bom-dir", strings.TrimSpace(os.Getenv("ACBE_BOM_DIR")), "Optional BoM store directory to prune stale non-env manifests (defaults to ACBE_BOM_DIR)")
	flag.DurationVar(&cfg.JobTTL, "job-ttl", defaultJobTTL, "Retention TTL for terminal build_jobs rows (cascades build_job_events)")
	flag.DurationVar(&cfg.CacheTTL, "cache-ttl", defaultCacheTTL, "Retention TTL for artifact_cache_index rows")
	flag.DurationVar(&cfg.EventTTL, "event-ttl", defaultEventTTL, "Retention TTL for raw analytics_events rows (permanent rollups & build facts are NEVER deleted)")
	flag.DurationVar(&cfg.SessionTTL, "session-ttl", defaultSessionTTL, "Retention TTL for raw analytics_sessions rows")
	flag.DurationVar(&cfg.WorkerSampleTTL, "worker-sample-ttl", defaultSampleTTL, "Retention TTL for analytics_worker_samples rows")
	flag.Int64Var(&cfg.MaxStorageMB, "max-storage-mb", defaultMaxMB, "Maximum total cached firmware size in MiB (0 disables size cap)")
	flag.DurationVar(&cfg.MinAge, "min-age", 15*time.Minute, "Safety grace period; files/rows newer than this are never deleted")
	flag.BoolVar(&cfg.DryRun, "dry-run", false, "Report what would be reclaimed without modifying DB or files")
	flag.Parse()

	if cfg.PostgresDSN == "" {
		log.Fatal("ACBE_POSTGRES_DSN or -postgres-dsn is required")
	}
	if cfg.StorageDir == "" {
		log.Fatal("ACBE_STORAGE_DIR or -storage-dir is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	t0 := time.Now()
	pool, err := pgxpool.New(ctx, cfg.PostgresDSN)
	if err != nil {
		log.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("ping postgres: %v", err)
	}

	if !cfg.DryRun {
		unlock, err := storage.BeginSweep(ctx, cfg.StorageDir)
		if err != nil {
			log.Fatalf("lock local storage before snapshot: %v", err)
		}
		defer unlock()
	}
	stats := &gcStats{}
	now := time.Now()

	// Ensure EVERY terminal build_jobs row is durably synced into permanent analytics_build_facts
	// and daily rollups BEFORE deleting expired build_jobs!
	analyticsStore := analytics.NewStore(pool, []byte(os.Getenv("ACBE_SESSION_SECRET")))
	defer analyticsStore.Close()
	if !cfg.DryRun {
		if sum, berr := analyticsStore.BackfillFromBuildJobs(ctx, time.Time{}); berr != nil {
			log.Printf("warn: pre-GC analytics sync failed (continuing safely): %v", berr)
		} else if sum.InsertedFacts > 0 {
			log.Printf("pre-GC analytics sync preserved %d build fact(s) before job expiration", sum.InsertedFacts)
		}
	}

	refs, err := prunePostgresAndCollectLiveRefs(ctx, pool, cfg, now, stats)
	if err != nil {
		log.Fatalf("db gc: %v", err)
	}

	// Prune limited-retention raw behavioral events/sessions/samples (keeping permanent rollups & facts intact!)
	if evDel, sessDel, sampDel, perr := analyticsStore.PruneRawTelemetry(ctx, cfg.EventTTL, cfg.SessionTTL, cfg.WorkerSampleTTL, cfg.DryRun); perr != nil {
		log.Printf("warn: prune raw analytics telemetry: %v", perr)
	} else {
		stats.EventsDeleted = evDel
		stats.SessionsDeleted = sessDel
		stats.SamplesDeleted = sampDel
	}

	if err := sweepLocalStore(cfg.StorageDir, refs, now.Add(-cfg.MinAge), cfg.DryRun, stats); err != nil {
		log.Fatalf("storage gc: %v", err)
	}

	if cfg.BoMDir != "" {
		if st, err := os.Stat(cfg.BoMDir); err == nil && st.IsDir() {
			if err := sweepLocalBoMDir(cfg.BoMDir, refs, now.Add(-cfg.MinAge), cfg.DryRun, stats); err != nil {
				log.Printf("warn: bom-dir gc (%s): %v", cfg.BoMDir, err)
			}
		}
	}

	dur := time.Since(t0)
	_ = analyticsStore.RecordGCRun(ctx, analytics.GCRunRecord{
		RanAt:           time.Now().UTC(),
		Source:          "acbe-gc",
		DryRun:          cfg.DryRun,
		JobsDeleted:     stats.JobsDeleted,
		CacheDeleted:    stats.CacheTTLDeleted + stats.CacheCapDeleted,
		EventsDeleted:   stats.EventsDeleted,
		SessionsDeleted: stats.SessionsDeleted,
		BytesReclaimed:  stats.BytesReclaimed,
		KeptBytes:       stats.KeptBytes,
		DurationMS:      int(dur.Milliseconds()),
		Notes:           fmt.Sprintf("artifacts=%d boms=%d samples=%d", stats.ArtifactsDeleted, stats.BoMsDeleted, stats.SamplesDeleted),
	})

	log.Printf(
		"done in %s | dry_run=%v jobs_del=%d cache_ttl_del=%d cache_cap_del=%d events_del=%d sessions_del=%d samples_del=%d tmp_del=%d artifacts_del=%d boms_del=%d meta_del=%d dirs_del=%d reclaimed=%.2fMiB kept_objects=%d kept=%.2fMiB",
		dur.Round(time.Millisecond),
		cfg.DryRun,
		stats.JobsDeleted,
		stats.CacheTTLDeleted,
		stats.CacheCapDeleted,
		stats.EventsDeleted,
		stats.SessionsDeleted,
		stats.SamplesDeleted,
		stats.TmpFilesDeleted,
		stats.ArtifactsDeleted,
		stats.BoMsDeleted,
		stats.MetaDeleted,
		stats.EmptyDirsRemoved,
		float64(stats.BytesReclaimed)/(1024*1024),
		stats.KeptObjects,
		float64(stats.KeptBytes)/(1024*1024),
	)
}

func prunePostgresAndCollectLiveRefs(ctx context.Context, pool *pgxpool.Pool, cfg gcConfig, now time.Time, stats *gcStats) (*liveRefs, error) {
	graceCutoff := now.Add(-cfg.MinAge)

	// 1. Prune expired terminal build_jobs (build_job_events cascades automatically via FK).
	if cfg.JobTTL > 0 {
		jobCutoff := now.Add(-cfg.JobTTL)
		if jobCutoff.After(graceCutoff) {
			jobCutoff = graceCutoff
		}
		if cfg.DryRun {
			if err := pool.QueryRow(ctx, `
				SELECT COUNT(*) FROM build_jobs
				WHERE status IN ('succeeded', 'failed', 'cancelled')
				  AND COALESCE(finished_at, updated_at, created_at) < $1
			`, jobCutoff).Scan(&stats.JobsDeleted); err != nil {
				return nil, fmt.Errorf("count expired jobs: %w", err)
			}
		} else {
			tag, err := pool.Exec(ctx, `
				DELETE FROM build_jobs
				WHERE status IN ('succeeded', 'failed', 'cancelled')
				  AND COALESCE(finished_at, updated_at, created_at) < $1
			`, jobCutoff)
			if err != nil {
				return nil, fmt.Errorf("delete expired jobs: %w", err)
			}
			stats.JobsDeleted = tag.RowsAffected()
		}
	}

	// 2. Prune expired artifact_cache_index rows by TTL.
	if cfg.CacheTTL > 0 {
		cacheCutoff := now.Add(-cfg.CacheTTL)
		if cacheCutoff.After(graceCutoff) {
			cacheCutoff = graceCutoff
		}
		if cfg.DryRun {
			if err := pool.QueryRow(ctx, `
				SELECT COUNT(*) FROM artifact_cache_index
				WHERE created_at < $1
			`, cacheCutoff).Scan(&stats.CacheTTLDeleted); err != nil {
				return nil, fmt.Errorf("count expired cache rows: %w", err)
			}
		} else {
			tag, err := pool.Exec(ctx, `
				DELETE FROM artifact_cache_index
				WHERE created_at < $1
			`, cacheCutoff)
			if err != nil {
				return nil, fmt.Errorf("delete expired cache rows: %w", err)
			}
			stats.CacheTTLDeleted = tag.RowsAffected()
		}
	}

	// 3. Enforce max storage size cap on artifact_cache_index (keep newest rows first, protect grace window).
	if cfg.MaxStorageMB > 0 {
		maxBytes := cfg.MaxStorageMB * 1024 * 1024
		type cacheRow struct {
			buildHash string
			size      int64
			createdAt time.Time
		}
		rows, err := pool.Query(ctx, `
			SELECT build_hash, firmware_size, created_at
			FROM artifact_cache_index
			ORDER BY created_at DESC
		`)
		if err != nil {
			return nil, fmt.Errorf("query cache rows for size cap: %w", err)
		}
		var all []cacheRow
		for rows.Next() {
			var cr cacheRow
			if err := rows.Scan(&cr.buildHash, &cr.size, &cr.createdAt); err != nil {
				rows.Close()
				return nil, err
			}
			all = append(all, cr)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}

		var running int64
		var evictHashes []string
		for _, cr := range all {
			if running+cr.size <= maxBytes || !cr.createdAt.Before(graceCutoff) {
				running += cr.size
				continue
			}
			evictHashes = append(evictHashes, cr.buildHash)
		}
		if len(evictHashes) > 0 {
			if cfg.DryRun {
				stats.CacheCapDeleted = int64(len(evictHashes))
			} else {
				tag, err := pool.Exec(ctx, `DELETE FROM artifact_cache_index WHERE build_hash = ANY($1)`, evictHashes)
				if err != nil {
					return nil, fmt.Errorf("evict cache rows over size cap: %w", err)
				}
				stats.CacheCapDeleted = tag.RowsAffected()
			}
		}
	}

	// 4. Snapshot ALL live references still present in PostgreSQL.
	refs := &liveRefs{
		ArtifactKeys: make(map[string]bool),
		BuildHashes:  make(map[string]bool),
		EnvDigests:   make(map[string]bool),
	}
	collectStrings := func(query string, dst map[string]bool) error {
		rows, err := pool.Query(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			s = strings.TrimSpace(s)
			if s != "" {
				dst[s] = true
			}
		}
		return rows.Err()
	}
	if err := collectStrings(`
		SELECT artifact_key FROM build_jobs WHERE artifact_key <> ''
		UNION
		SELECT artifact_key FROM artifact_cache_index WHERE artifact_key <> ''
	`, refs.ArtifactKeys); err != nil {
		return nil, fmt.Errorf("collect live artifact_keys: %w", err)
	}
	if err := collectStrings(`
		SELECT build_hash FROM build_jobs WHERE build_hash <> ''
		UNION
		SELECT build_hash FROM artifact_cache_index WHERE build_hash <> ''
	`, refs.BuildHashes); err != nil {
		return nil, fmt.Errorf("collect live build_hashes: %w", err)
	}
	if err := collectStrings(`
		SELECT environment_digest FROM build_jobs WHERE environment_digest <> ''
		UNION
		SELECT environment_digest FROM artifact_cache_index WHERE environment_digest <> ''
	`, refs.EnvDigests); err != nil {
		return nil, fmt.Errorf("collect live environment_digests: %w", err)
	}
	return refs, nil
}

// Only a complete, recognizable per-build manifest can expire. In particular
// a damaged packed stream must never be mistaken for an unreferenced build.
func isEnvironmentBoMFile(path string) bool {
	f, err := manifestfile.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	buf := bufio.NewReader(f)
	// Environment records start with the schema and base_fqbn. Keeping
	// these only needs a prefix; deletion always requires a full read.
	if head, _ := buf.Peek(128); bytes.HasPrefix(head, []byte("{\n  \"schema_version\": 3,\n  \"base_fqbn\":")) {
		return true
	}
	raw, err := io.ReadAll(io.LimitReader(buf, manifestfile.MaxSize+1))
	if err != nil || len(raw) > manifestfile.MaxSize {
		return true
	}
	var probe struct {
		Schema    int    `json:"schema_version"`
		Kind      string `json:"kind"`
		BuildHash string `json:"build_hash"`
		EnvDigest string `json:"environment_digest"`
	}
	return json.Unmarshal(raw, &probe) != nil || probe.Schema != 3 ||
		(probe.Kind != "" && probe.Kind != "build") || probe.EnvDigest == "" ||
		probe.BuildHash == "" || probe.BuildHash+".json" != filepath.Base(path)
}

func sweepLocalStore(root string, refs *liveRefs, cutoff time.Time, dryRun bool, stats *gcStats) error {
	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return err
	}
	objectsRoot := filepath.Join(absRoot, "objects")
	metaRoot := filepath.Join(absRoot, "meta")
	tmpRoot := filepath.Join(absRoot, ".tmp")

	rmFile := func(path string, size int64, counter *int64) {
		if !dryRun {
			if err := os.Remove(path); err != nil {
				return
			}
		}
		*counter++
		stats.BytesReclaimed += size
	}

	// 1. Clean stale staged files in .tmp/
	if entries, err := os.ReadDir(tmpRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			p := filepath.Join(tmpRoot, e.Name())
			if fi, err := e.Info(); err == nil && !fi.ModTime().After(cutoff) {
				rmFile(p, fi.Size(), &stats.TmpFilesDeleted)
			}
		}
	}

	// 2. Sweep objects/ (firmware artifacts + per-build BoMs; never delete live refs or env BoMs)
	removedKeys := make(map[string]bool)
	if st, err := os.Stat(objectsRoot); err == nil && st.IsDir() {
		err = filepath.WalkDir(objectsRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(objectsRoot, path)
			if err != nil {
				return nil
			}
			key := filepath.ToSlash(rel)

			if fi.ModTime().After(cutoff) {
				stats.KeptObjects++
				stats.KeptBytes += fi.Size()
				return nil
			}

			switch {
			case strings.HasPrefix(key, "artifacts/"):
				if refs.ArtifactKeys[key] {
					stats.KeptObjects++
					stats.KeptBytes += fi.Size()
					return nil
				}
				rmFile(path, fi.Size(), &stats.ArtifactsDeleted)
				removedKeys[key] = true
				mp := filepath.Join(metaRoot, filepath.FromSlash(key)+".meta.json")
				if mfi, merr := os.Stat(mp); merr == nil && !mfi.IsDir() {
					rmFile(mp, mfi.Size(), &stats.MetaDeleted)
				}
			case strings.HasPrefix(key, "bom/"):
				digest := strings.TrimSuffix(filepath.Base(key), ".json")
				if refs.BuildHashes[digest] || refs.EnvDigests[digest] || isEnvironmentBoMFile(path) {
					stats.KeptObjects++
					stats.KeptBytes += fi.Size()
					return nil
				}
				rmFile(path, fi.Size(), &stats.BoMsDeleted)
				removedKeys[key] = true
				mp := filepath.Join(metaRoot, filepath.FromSlash(key)+".meta.json")
				if mfi, merr := os.Stat(mp); merr == nil && !mfi.IsDir() {
					rmFile(mp, mfi.Size(), &stats.MetaDeleted)
				}
			default:
				// Unknown prefix -> fail-closed preserve.
				stats.KeptObjects++
				stats.KeptBytes += fi.Size()
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	// 3. Sweep orphaned .meta.json files whose corresponding object no longer exists.
	if st, err := os.Stat(metaRoot); err == nil && st.IsDir() {
		err = filepath.WalkDir(metaRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".meta.json") {
				return nil
			}
			fi, err := d.Info()
			if err != nil || fi.ModTime().After(cutoff) {
				return nil
			}
			rel, err := filepath.Rel(metaRoot, path)
			if err != nil {
				return nil
			}
			key := strings.TrimSuffix(filepath.ToSlash(rel), ".meta.json")
			if removedKeys[key] {
				return nil // already counted above (including in dry-run)
			}
			objPath := filepath.Join(objectsRoot, filepath.FromSlash(key))
			if _, statErr := os.Stat(objPath); os.IsNotExist(statErr) {
				rmFile(path, fi.Size(), &stats.MetaDeleted)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	// 4. Prune empty shard subdirectories bottom-up (preserving root objects/ and meta/).
	if !dryRun {
		pruneEmptyDirs(objectsRoot, stats)
		pruneEmptyDirs(metaRoot, stats)
	}
	return nil
}

func sweepLocalBoMDir(bomRoot string, refs *liveRefs, cutoff time.Time, dryRun bool, stats *gcStats) error {
	absRoot, err := filepath.Abs(filepath.Clean(bomRoot))
	if err != nil {
		return err
	}
	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.ModTime().After(cutoff) {
			return nil
		}
		digest := strings.TrimSuffix(d.Name(), ".json")
		if refs.BuildHashes[digest] || refs.EnvDigests[digest] || isEnvironmentBoMFile(path) {
			return nil
		}
		if !dryRun {
			if err := os.Remove(path); err != nil {
				return nil
			}
		}
		stats.BoMsDeleted++
		stats.BytesReclaimed += fi.Size()
		return nil
	})
	if err != nil {
		return err
	}
	if !dryRun {
		pruneEmptyDirs(absRoot, stats)
	}
	return nil
}

func pruneEmptyDirs(root string, stats *gcStats) {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	// Deepest directories first
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err == nil && len(entries) == 0 {
			if os.Remove(d) == nil {
				stats.EmptyDirsRemoved++
			}
		}
	}
}
