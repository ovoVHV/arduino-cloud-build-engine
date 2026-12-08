package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// LocalStore is a thread-safe, create-only immutable filesystem implementation of Store
// designed for local development, integration tests, and single-node verification.
type LocalStore struct {
	root    string
	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// NewLocalStore initializes a LocalStore rooted at rootDir.
func NewLocalStore(rootDir string) (*LocalStore, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, errors.New("storage: local store rootDir is required")
	}
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return nil, fmt.Errorf("storage: resolve local store root: %w", err)
	}
	for _, sub := range []string{"objects", "meta", ".tmp"} {
		if err := os.MkdirAll(filepath.Join(absRoot, sub), 0o755); err != nil {
			return nil, fmt.Errorf("storage: init %s dir: %w", sub, err)
		}
	}
	return &LocalStore{
		root:  absRoot,
		locks: make(map[string]*sync.Mutex),
	}, nil
}

func (s *LocalStore) keyMutex(key string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	m, ok := s.locks[key]
	if !ok {
		m = &sync.Mutex{}
		s.locks[key] = m
	}
	return m
}

func (s *LocalStore) objectPath(key string) string {
	return filepath.Join(s.root, "objects", filepath.FromSlash(key))
}

func (s *LocalStore) metaPath(key string) string {
	return filepath.Join(s.root, "meta", filepath.FromSlash(key)+".meta.json")
}

// copyContext streams src to dst while honoring ctx cancellation and computing SHA-256.
func copyContextAndHash(ctx context.Context, dst io.Writer, src io.Reader) (int64, string, error) {
	h := sha256.New()
	mw := io.MultiWriter(dst, h)
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, "", err
		}
		nr, rerr := src.Read(buf)
		if nr > 0 {
			nw, werr := mw.Write(buf[:nr])
			total += int64(nw)
			if werr != nil {
				return total, "", werr
			}
			if nw != nr {
				return total, "", io.ErrShortWrite
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			if errors.Is(rerr, io.ErrUnexpectedEOF) {
				return total, "", fmt.Errorf("%w: %v", ErrTruncatedObject, rerr)
			}
			return total, "", rerr
		}
	}
	return total, hex.EncodeToString(h.Sum(nil)), nil
}

func hashFileOnDisk(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func (s *LocalStore) readMeta(key string) (*ObjectMeta, error) {
	raw, err := os.ReadFile(s.metaPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("storage: read meta for %s: %w", key, err)
	}
	var m ObjectMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: invalid meta json for %s: %v", ErrCorruptObject, key, err)
	}
	if m.Key != key {
		return nil, fmt.Errorf("%w: meta key=%q != requested %q", ErrCorruptObject, m.Key, key)
	}
	normSHA, err := NormalizeSHA256(m.SHA256)
	if err != nil {
		return nil, fmt.Errorf("%w: meta sha256 for %s: %v", ErrCorruptObject, key, err)
	}
	if m.Size < 0 {
		return nil, fmt.Errorf("%w: negative size in meta for %s", ErrCorruptObject, key)
	}
	m.SHA256 = normSHA
	return &m, nil
}

// Put streams r to a staged file while computing SHA-256, validates optional expected size/digest,
// and publishes atomically using create-only os.Link without ever overwriting differing content.
func (s *LocalStore) Put(ctx context.Context, key string, r io.Reader, opts PutOptions) (*ObjectMeta, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errors.New("storage: nil reader passed to Put")
	}
	var wantSHA string
	if opts.ExpectedSHA256 != "" {
		var err error
		wantSHA, err = NormalizeSHA256(opts.ExpectedSHA256)
		if err != nil {
			return nil, err
		}
	}

	// Fast path for idempotent immutable writes (e.g. cache-hit BoM manifests): when expected
	// size + SHA-256 are provided and the existing on-disk object + meta already verify byte-exact,
	// skip creating and fsyncing temporary files while draining r only to verify caller bytes.
	if wantSHA != "" && opts.ExpectedSize > 0 {
		mu := s.keyMutex(key)
		mu.Lock()
		dstData := filepath.Clean(s.objectPath(key))
		if existingMeta, mErr := s.readMeta(key); mErr == nil && existingMeta.SHA256 == wantSHA && existingMeta.Size == opts.ExpectedSize {
			if actualSize, actualSHA, hErr := hashFileOnDisk(dstData); hErr == nil && actualSize == opts.ExpectedSize && actualSHA == wantSHA {
				mu.Unlock()
				// Still verify caller reader matches expected size & digest fail-closed.
				written, computedSHA, copyErr := copyContextAndHash(ctx, io.Discard, r)
				if copyErr != nil {
					return nil, copyErr
				}
				if written < opts.ExpectedSize {
					return nil, fmt.Errorf("%w: uploaded %d bytes, expected %d", ErrTruncatedObject, written, opts.ExpectedSize)
				}
				if written > opts.ExpectedSize {
					return nil, fmt.Errorf("%w: uploaded %d bytes, expected %d", ErrCorruptObject, written, opts.ExpectedSize)
				}
				if computedSHA != wantSHA {
					return nil, fmt.Errorf("%w: uploaded sha256=%s, expected %s", ErrChecksumMismatch, computedSHA, wantSHA)
				}
				return existingMeta, nil
			}
		}
		mu.Unlock()
	}

	tmpDir := filepath.Join(s.root, ".tmp")
	tmpData, err := os.CreateTemp(tmpDir, "obj-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("storage: create temp object: %w", err)
	}
	tmpDataPath := tmpData.Name()
	defer os.Remove(tmpDataPath)

	written, computedSHA, copyErr := copyContextAndHash(ctx, tmpData, r)
	if copyErr != nil {
		_ = tmpData.Close()
		return nil, copyErr
	}
	if opts.ExpectedSize > 0 {
		if written < opts.ExpectedSize {
			_ = tmpData.Close()
			return nil, fmt.Errorf("%w: uploaded %d bytes, expected %d", ErrTruncatedObject, written, opts.ExpectedSize)
		}
		if written > opts.ExpectedSize {
			_ = tmpData.Close()
			return nil, fmt.Errorf("%w: uploaded %d bytes, expected %d", ErrCorruptObject, written, opts.ExpectedSize)
		}
	}
	if wantSHA != "" && computedSHA != wantSHA {
		_ = tmpData.Close()
		return nil, fmt.Errorf("%w: uploaded sha256=%s, expected %s", ErrChecksumMismatch, computedSHA, wantSHA)
	}
	if err := tmpData.Sync(); err != nil {
		_ = tmpData.Close()
		return nil, fmt.Errorf("storage: sync temp object: %w", err)
	}
	if err := tmpData.Close(); err != nil {
		return nil, fmt.Errorf("storage: close temp object: %w", err)
	}

	meta := &ObjectMeta{
		Key:         key,
		Size:        written,
		SHA256:      computedSHA,
		ContentType: opts.ContentType,
		ETag:        computedSHA,
		CreatedAt:   time.Now().UTC(),
		UserMeta:    cloneMap(opts.UserMeta),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("storage: marshal meta: %w", err)
	}

	tmpMeta, err := os.CreateTemp(tmpDir, "meta-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("storage: create temp meta: %w", err)
	}
	tmpMetaPath := tmpMeta.Name()
	defer os.Remove(tmpMetaPath)
	if _, err := tmpMeta.Write(metaBytes); err != nil {
		_ = tmpMeta.Close()
		return nil, fmt.Errorf("storage: write temp meta: %w", err)
	}
	if err := tmpMeta.Sync(); err != nil {
		_ = tmpMeta.Close()
		return nil, fmt.Errorf("storage: sync temp meta: %w", err)
	}
	if err := tmpMeta.Close(); err != nil {
		return nil, fmt.Errorf("storage: close temp meta: %w", err)
	}

	mu := s.keyMutex(key)
	mu.Lock()
	defer mu.Unlock()

	dstData := filepath.Clean(s.objectPath(key))
	dstMeta := filepath.Clean(s.metaPath(key))
	objectsRoot := filepath.Join(s.root, "objects") + string(os.PathSeparator)
	metaRoot := filepath.Join(s.root, "meta") + string(os.PathSeparator)
	if !strings.HasPrefix(dstData, objectsRoot) || !strings.HasPrefix(dstMeta, metaRoot) {
		return nil, fmt.Errorf("%w: resolved path escapes store root for %q", ErrInvalidKey, key)
	}
	if err := os.MkdirAll(filepath.Dir(dstData), 0o755); err != nil {
		return nil, fmt.Errorf("storage: mkdir object parent: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dstMeta), 0o755); err != nil {
		return nil, fmt.Errorf("storage: mkdir meta parent: %w", err)
	}

	// Create-only atomic link of object data first, then metadata.
	// Readers inspect meta first, so until meta is linked, the object is invisible (atomic publication).
	if err := os.Link(tmpDataPath, dstData); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("storage: publish object %s: %w", key, err)
		}
		// Object already exists: verify existing bytes on disk to decide idempotency vs immutable conflict.
		existSize, existSHA, hashErr := hashFileOnDisk(dstData)
		if hashErr != nil {
			return nil, fmt.Errorf("storage: verify existing object %s: %w", key, hashErr)
		}
		if existSize != written || existSHA != computedSHA {
			return nil, fmt.Errorf("%w: key=%s existing=%s(%dB) incoming=%s(%dB)",
				ErrConflict, key, existSHA, existSize, computedSHA, written)
		}
		// Idempotent retry: ensure meta exists and matches.
		existingMeta, metaErr := s.readMeta(key)
		if metaErr == nil {
			if existingMeta.SHA256 != existSHA || existingMeta.Size != existSize {
				return nil, fmt.Errorf("%w: %w: existing meta mismatch for %s", ErrConflict, ErrCorruptObject, key)
			}
			return existingMeta, nil
		}
		if errors.Is(metaErr, ErrNotFound) {
			if linkMetaErr := os.Link(tmpMetaPath, dstMeta); linkMetaErr != nil && !errors.Is(linkMetaErr, os.ErrExist) {
				return nil, fmt.Errorf("storage: link meta for %s: %w", key, linkMetaErr)
			}
			return s.readMeta(key)
		}
		if errors.Is(metaErr, ErrCorruptObject) {
			return nil, fmt.Errorf("%w: %w", ErrConflict, metaErr)
		}
		return nil, metaErr
	}

	if err := os.Link(tmpMetaPath, dstMeta); err != nil && !errors.Is(err, os.ErrExist) {
		_ = os.Remove(dstData)
		return nil, fmt.Errorf("storage: publish meta %s: %w", key, err)
	}
	return meta, nil
}

// Head returns metadata for key without reading object contents.
func (s *LocalStore) Head(ctx context.Context, key string) (*ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	meta, err := s.readMeta(key)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(s.objectPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: object data missing for %s", ErrCorruptObject, key)
		}
		return nil, fmt.Errorf("storage: stat object %s: %w", key, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%w: object path is a directory for %s", ErrCorruptObject, key)
	}
	return meta, nil
}

// Get opens key and returns a streaming VerifiedReadCloser that recomputes SHA-256 and exact byte length.
func (s *LocalStore) Get(ctx context.Context, key string, opts GetOptions) (VerifiedReadCloser, *ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := ValidateKey(key); err != nil {
		return nil, nil, err
	}
	meta, err := s.readMeta(key)
	if err != nil {
		return nil, nil, err
	}
	if opts.ExpectedSHA256 != "" {
		wantSHA, err := NormalizeSHA256(opts.ExpectedSHA256)
		if err != nil {
			return nil, nil, err
		}
		if meta.SHA256 != wantSHA {
			return nil, nil, fmt.Errorf("%w: stored meta sha256=%s, expected %s", ErrChecksumMismatch, meta.SHA256, wantSHA)
		}
	}
	if opts.ExpectedSize > 0 {
		if meta.Size < opts.ExpectedSize {
			return nil, nil, fmt.Errorf("%w: stored meta size=%d, expected %d", ErrTruncatedObject, meta.Size, opts.ExpectedSize)
		}
		if meta.Size > opts.ExpectedSize {
			return nil, nil, fmt.Errorf("%w: stored meta size=%d, expected %d", ErrCorruptObject, meta.Size, opts.ExpectedSize)
		}
	}

	f, err := os.Open(s.objectPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("%w: object data missing for %s", ErrCorruptObject, key)
		}
		return nil, nil, fmt.Errorf("storage: open object %s: %w", key, err)
	}
	vr, err := newVerifiedReader(f, meta.SHA256, meta.Size, true)
	if err != nil {
		return nil, nil, err
	}
	return vr, meta, nil
}
