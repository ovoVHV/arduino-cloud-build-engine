package bom

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

var (
	hexDigestRe          = regexp.MustCompile(`^[a-f0-9]{64}$`)
	ErrInvalidDigest     = errors.New("bom: invalid digest format")
	ErrImmutableConflict = errors.New("bom: immutable conflict (digest already exists with different content)")
	ErrManifestTampered  = errors.New("bom: manifest cryptographic verification failed (tampered or corrupted)")
)

// Store persists strictly immutable Schema v3 BoM manifests keyed by digest
// (both build_hash and environment_digest) and serves GET /v1/bom/{digest}.
//
// Immutability & Integrity guarantees:
//   - Create-only atomic link (os.Link): never overwrites an existing digest file.
//   - Identical retries succeed idempotently; differing content for the same digest fails with ErrImmutableConflict.
//   - Every Get reads directly from disk and recomputes full cryptographic digests
//     (environment_digest, source_digest, build_hash) to detect on-disk tampering.
type Store struct {
	dir     string
	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

func NewStore(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("bom store directory is required")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve bom store dir: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, fmt.Errorf("create bom store dir: %w", err)
	}
	return &Store{
		dir:   absDir,
		locks: make(map[string]*sync.Mutex),
	}, nil
}

func (s *Store) digestMutex(digest string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	m, ok := s.locks[digest]
	if !ok {
		m = &sync.Mutex{}
		s.locks[digest] = m
	}
	return m
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

// VerifyRawManifest parses a raw manifest JSON document strictly (disallowing unknown fields
// or trailing tokens) and cryptographically recomputes its full environment_digest
// (and for BuildManifest, also source_digest, build_hash, and BoardOptions/FQBN consistency)
// to guarantee zero on-disk tampering.
func VerifyRawManifest(expectedDigest string, raw []byte) error {
	if !hexDigestRe.MatchString(expectedDigest) {
		return ErrInvalidDigest
	}
	var probe struct {
		SchemaVersion     int    `json:"schema_version"`
		BuildHash         string `json:"build_hash"`
		EnvironmentDigest string `json:"environment_digest"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("%w: invalid json: %v", ErrManifestTampered, err)
	}
	if probe.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: schema_version=%d want %d", ErrManifestTampered, probe.SchemaVersion, SchemaVersion)
	}

	if probe.BuildHash != "" {
		var bm BuildManifest
		if err := decodeStrictJSON(raw, &bm); err != nil {
			return fmt.Errorf("%w: invalid build manifest: %v", ErrManifestTampered, err)
		}
		if bm.BuildHash != expectedDigest {
			return fmt.Errorf("%w: build_hash=%s != expected=%s", ErrManifestTampered, bm.BuildHash, expectedDigest)
		}
		normCheck, err := boards.ValidateAndNormalize(bm.BaseFQBN, bm.BoardOptions, "void setup(){} void loop(){}", nil)
		if err != nil {
			return fmt.Errorf("%w: invalid base_fqbn/board_options: %v", ErrManifestTampered, err)
		}
		if normCheck.FullFQBN != bm.FQBN {
			return fmt.Errorf("%w: fqbn=%q != canonical(%q, opts)=%q", ErrManifestTampered, bm.FQBN, bm.BaseFQBN, normCheck.FullFQBN)
		}
		env := bm.ExtractEnvironment()
		recompEnv, err := ComputeEnvironmentDigest(&env)
		if err != nil {
			return fmt.Errorf("%w: recompute env digest: %v", ErrManifestTampered, err)
		}
		if recompEnv != bm.EnvironmentDigest {
			return fmt.Errorf("%w: recomputed environment_digest=%s != stored=%s", ErrManifestTampered, recompEnv, bm.EnvironmentDigest)
		}
		recompSrc, err := ComputeSourceDigest(bm.Sources)
		if err != nil {
			return fmt.Errorf("%w: recompute source digest: %v", ErrManifestTampered, err)
		}
		if recompSrc != bm.SourceDigest {
			return fmt.Errorf("%w: recomputed source_digest=%s != stored=%s", ErrManifestTampered, recompSrc, bm.SourceDigest)
		}
		recompBH, err := ComputeBuildHash(bm.FQBN, recompEnv, recompSrc)
		if err != nil {
			return fmt.Errorf("%w: recompute build_hash: %v", ErrManifestTampered, err)
		}
		if recompBH != expectedDigest {
			return fmt.Errorf("%w: recomputed build_hash=%s != expected=%s", ErrManifestTampered, recompBH, expectedDigest)
		}
		return nil
	}

	var em EnvironmentManifest
	if err := decodeStrictJSON(raw, &em); err != nil {
		return fmt.Errorf("%w: invalid environment manifest: %v", ErrManifestTampered, err)
	}
	if em.EnvironmentDigest != expectedDigest {
		return fmt.Errorf("%w: environment_digest=%s != expected=%s", ErrManifestTampered, em.EnvironmentDigest, expectedDigest)
	}
	recompEnv, err := ComputeEnvironmentDigest(&em)
	if err != nil {
		return fmt.Errorf("%w: recompute env digest: %v", ErrManifestTampered, err)
	}
	if recompEnv != expectedDigest {
		return fmt.Errorf("%w: recomputed environment_digest=%s != expected=%s", ErrManifestTampered, recompEnv, expectedDigest)
	}
	return nil
}

// SaveEnvironment persists an EnvironmentManifest immutably keyed by environment_digest.
func (s *Store) SaveEnvironment(m *EnvironmentManifest) error {
	if m == nil || !hexDigestRe.MatchString(m.EnvironmentDigest) {
		return errors.New("invalid environment manifest or digest")
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := VerifyRawManifest(m.EnvironmentDigest, raw); err != nil {
		return err
	}
	return s.putImmutable(m.EnvironmentDigest, raw)
}

// SaveBuild persists a BuildManifest immutably keyed by build_hash.
func (s *Store) SaveBuild(m *BuildManifest) error {
	if m == nil || !hexDigestRe.MatchString(m.BuildHash) {
		return errors.New("invalid build manifest or digest")
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return s.SaveBuildRaw(m.BuildHash, raw)
}

// SaveBuildRaw verifies and immutably persists pre-marshaled BuildManifest JSON bytes,
// avoiding redundant json.MarshalIndent passes when callers also upload raw to object storage.
func (s *Store) SaveBuildRaw(digest string, raw []byte) error {
	if !hexDigestRe.MatchString(digest) {
		return errors.New("invalid build manifest or digest")
	}
	if err := VerifyRawManifest(digest, raw); err != nil {
		return err
	}
	return s.putImmutable(digest, raw)
}

// VerifyFileSHA checks that <dir>/<digest>.json exists on disk with exact size and raw SHA-256.
// Used by workers on repeated cache hits to cryptographically confirm local BoM presence (~1ms)
// without repeating multi-megabyte JSON marshal/unmarshal passes.
func (s *Store) VerifyFileSHA(digest, expectedSHA string, expectedSize int64) bool {
	if !hexDigestRe.MatchString(digest) || expectedSHA == "" || expectedSize <= 0 {
		return false
	}
	f, err := os.Open(filepath.Join(s.dir, digest+".json"))
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, expectedSize))
	if err != nil || n != expectedSize {
		return false
	}
	var extra [1]byte
	nExtra, eof := f.Read(extra[:])
	return nExtra == 0 && eof == io.EOF && hex.EncodeToString(h.Sum(nil)) == expectedSHA
}

// putImmutable writes raw to <dir>/<digest>.json using create-only atomic linking (os.Link).
// Callers MUST have already validated raw via VerifyRawManifest(digest, raw).
// Existing files are NEVER overwritten. Identical retries are idempotent; different bytes fail with ErrImmutableConflict.
func (s *Store) putImmutable(digest string, raw []byte) error {
	if !hexDigestRe.MatchString(digest) {
		return ErrInvalidDigest
	}
	mu := s.digestMutex(digest)
	mu.Lock()
	defer mu.Unlock()

	dst := filepath.Join(s.dir, digest+".json")

	// Fast path for idempotent retries / cache hits: if dst already exists on disk and is
	// byte-identical to freshly-verified raw, skip temp-file fsync and redundant JSON re-parse.
	if existing, readErr := os.ReadFile(dst); readErr == nil {
		if bytes.Equal(existing, raw) {
			return nil
		}
		if verErr := VerifyRawManifest(digest, existing); verErr != nil {
			return fmt.Errorf("existing manifest corrupted for %s: %w", digest, verErr)
		}
		return fmt.Errorf("%w: digest=%s", ErrImmutableConflict, digest)
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("read existing manifest %s: %w", dst, readErr)
	}

	// Write into a unique temporary file in the same directory so concurrent writers never collide.
	tmpFile, err := os.CreateTemp(s.dir, digest+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp manifest: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp manifest: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp manifest: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp manifest: %w", err)
	}

	// Atomic create-only link: fails with os.ErrExist if dst already exists, never overwrites.
	err = os.Link(tmpPath, dst)
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("immutable link %s: %w", dst, err)
	}

	// dst already exists: verify existing content on disk before deciding idempotency vs conflict.
	existing, readErr := os.ReadFile(dst)
	if readErr != nil {
		return fmt.Errorf("read existing manifest %s: %w", dst, readErr)
	}
	if verErr := VerifyRawManifest(digest, existing); verErr != nil {
		return fmt.Errorf("existing manifest corrupted for %s: %w", digest, verErr)
	}
	if bytes.Equal(existing, raw) {
		return nil // idempotent retry of byte-identical immutable manifest
	}
	return fmt.Errorf("%w: digest=%s", ErrImmutableConflict, digest)
}

// Get reads the manifest directly from disk and performs full cryptographic
// re-verification on every single call.
func (s *Store) Get(digest string) ([]byte, error) {
	if !hexDigestRe.MatchString(digest) {
		return nil, ErrInvalidDigest
	}
	dst := filepath.Join(s.dir, digest+".json")
	raw, err := os.ReadFile(dst)
	if err != nil {
		return nil, err
	}
	if err := VerifyRawManifest(digest, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// HandleGetBoM serves GET /v1/bom/{digest}.
func (s *Store) HandleGetBoM(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	digest := strings.TrimPrefix(r.URL.Path, "/v1/bom/")
	if !hexDigestRe.MatchString(digest) {
		http.Error(w, "invalid digest format (expected 64 lowercase hex chars)", http.StatusBadRequest)
		return
	}
	raw, err := s.Get(digest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "bom manifest not found", http.StatusNotFound)
			return
		}
		http.Error(w, "bom integrity error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(raw)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-BoM-Schema-Version", strconv.Itoa(SchemaVersion))
	w.Header().Set("X-BoM-Manifest-SHA256", hex.EncodeToString(sum[:]))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
