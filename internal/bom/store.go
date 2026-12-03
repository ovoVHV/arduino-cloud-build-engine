package bom

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var hexDigestRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Store persists immutable Schema v3 BoM manifests keyed by digest
// (both build_hash and environment_digest) and serves GET /v1/bom/{digest}.
type Store struct {
	dir string
	mu  sync.RWMutex
	mem map[string][]byte
}

func NewStore(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("bom store directory is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create bom store dir: %w", err)
	}
	return &Store{
		dir: dir,
		mem: make(map[string][]byte),
	}, nil
}

// SaveEnvironment persists an EnvironmentManifest keyed by its environment_digest.
func (s *Store) SaveEnvironment(m *EnvironmentManifest) error {
	if m == nil || !hexDigestRe.MatchString(m.EnvironmentDigest) {
		return errors.New("invalid environment manifest or digest")
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return s.putImmutable(m.EnvironmentDigest, raw)
}

// SaveBuild persists a BuildManifest keyed by its build_hash.
func (s *Store) SaveBuild(m *BuildManifest) error {
	if m == nil || !hexDigestRe.MatchString(m.BuildHash) {
		return errors.New("invalid build manifest or digest")
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return s.putImmutable(m.BuildHash, raw)
}

func (s *Store) putImmutable(digest string, raw []byte) error {
	dst := filepath.Join(s.dir, digest+".json")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	s.mu.Lock()
	s.mem[digest] = raw
	s.mu.Unlock()
	return nil
}

// Get retrieves the raw JSON manifest for a 64-char hex digest (build_hash or environment_digest),
// verifying JSON integrity and internal digest consistency on disk read.
func (s *Store) Get(digest string) ([]byte, error) {
	if !hexDigestRe.MatchString(digest) {
		return nil, fmt.Errorf("invalid bom digest %q", digest)
	}
	s.mu.RLock()
	if b, ok := s.mem[digest]; ok {
		s.mu.RUnlock()
		return b, nil
	}
	s.mu.RUnlock()

	raw, err := os.ReadFile(filepath.Join(s.dir, digest+".json"))
	if err != nil {
		return nil, err
	}
	// Integrity check: ensure stored JSON parses and matches requested digest
	var probe struct {
		SchemaVersion     int    `json:"schema_version"`
		BuildHash         string `json:"build_hash"`
		EnvironmentDigest string `json:"environment_digest"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("corrupted bom manifest %s: %w", digest, err)
	}
	if probe.SchemaVersion != SchemaVersion || (probe.BuildHash != digest && probe.EnvironmentDigest != digest) {
		return nil, fmt.Errorf("bom manifest digest mismatch for %s", digest)
	}

	s.mu.Lock()
	s.mem[digest] = raw
	s.mu.Unlock()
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
