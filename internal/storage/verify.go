package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
	"sync"
)

type verifiedReader struct {
	rc             io.ReadCloser
	hasher         hash.Hash
	expectedSHA256 string
	expectedSize   int64

	mu        sync.Mutex
	bytesRead int64
	computed  string
	verified  bool
	verifyErr error
	closed    bool
}

// newVerifiedReader wraps rc to compute SHA-256 and byte count on the fly.
// expectedSHA256 must be a valid 64-char lowercase hex digest.
// expectedSize must be >= 0 (if > 0, exact byte length is enforced; if 0 and expectedSHA256 matches empty hash, 0 bytes is enforced).
func newVerifiedReader(rc io.ReadCloser, expectedSHA256 string, expectedSize int64, enforceExactSize bool) (*verifiedReader, error) {
	normSHA, err := NormalizeSHA256(expectedSHA256)
	if err != nil {
		_ = rc.Close()
		return nil, err
	}
	if expectedSize < 0 {
		_ = rc.Close()
		return nil, fmt.Errorf("%w: negative expected size %d", ErrCorruptObject, expectedSize)
	}
	if !enforceExactSize {
		expectedSize = -1
	}
	return &verifiedReader{
		rc:             rc,
		hasher:         sha256.New(),
		expectedSHA256: normSHA,
		expectedSize:   expectedSize,
	}, nil
}

func (v *verifiedReader) Read(p []byte) (int, error) {
	v.mu.Lock()
	if v.verifyErr != nil {
		err := v.verifyErr
		v.mu.Unlock()
		return 0, err
	}
	if v.verified {
		v.mu.Unlock()
		return 0, io.EOF
	}
	v.mu.Unlock()

	n, err := v.rc.Read(p)

	v.mu.Lock()
	defer v.mu.Unlock()

	if n > 0 {
		_, _ = v.hasher.Write(p[:n])
		v.bytesRead += int64(n)
		if v.expectedSize >= 0 && v.bytesRead > v.expectedSize {
			v.verifyErr = fmt.Errorf("%w: object exceeded expected size %d (read %d bytes)", ErrCorruptObject, v.expectedSize, v.bytesRead)
			return n, v.verifyErr
		}
	}

	if err == nil {
		return n, nil
	}

	if errors.Is(err, io.ErrUnexpectedEOF) {
		v.verifyErr = fmt.Errorf("%w: unexpected EOF after %d bytes (expected %d): %v", ErrTruncatedObject, v.bytesRead, v.expectedSize, err)
		return n, v.verifyErr
	}

	if err != io.EOF {
		v.verifyErr = err
		return n, err
	}

	// Reached EOF: verify exact byte length first, then cryptographic SHA-256.
	if v.expectedSize >= 0 && v.bytesRead < v.expectedSize {
		v.verifyErr = fmt.Errorf("%w: read %d bytes, expected %d", ErrTruncatedObject, v.bytesRead, v.expectedSize)
		return n, v.verifyErr
	}
	v.computed = hex.EncodeToString(v.hasher.Sum(nil))
	if !strings.EqualFold(v.computed, v.expectedSHA256) {
		v.verifyErr = fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, v.computed, v.expectedSHA256)
		return n, v.verifyErr
	}
	v.verified = true
	return n, io.EOF
}

func (v *verifiedReader) Close() error {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	v.closed = true
	v.mu.Unlock()
	return v.rc.Close()
}

func (v *verifiedReader) ComputedSHA256() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.computed != "" {
		return v.computed
	}
	return hex.EncodeToString(v.hasher.Sum(nil))
}

func (v *verifiedReader) BytesRead() int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.bytesRead
}

func (v *verifiedReader) Verified() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.verified
}

// DownloadAndVerify streams key from store into dst while recomputing SHA-256 and exact byte count.
// Returns an error (ErrTruncatedObject / ErrChecksumMismatch / ErrCorruptObject / ErrNotFound) if verification fails.
func DownloadAndVerify(ctx context.Context, store Store, key string, dst io.Writer, opts GetOptions) (*ObjectMeta, error) {
	rc, meta, err := store.Get(ctx, key, opts)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	if _, err := io.Copy(dst, rc); err != nil {
		return nil, err
	}
	if !rc.Verified() {
		return nil, fmt.Errorf("%w: stream closed without completing sha256 verification", ErrTruncatedObject)
	}
	return meta, nil
}

// CacheLookupResult describes the verified result of an immutable artifact cache lookup.
type CacheLookupResult struct {
	Hit         bool
	Invalidated bool   // true when an object existed but failed integrity verification (corrupt/truncated/wrong digest)
	Reason      string // "hit", "not_found", "checksum_mismatch", "truncated", "corrupt"
	Meta        *ObjectMeta
	Cause       error
}

// FetchVerifiedCacheArtifact attempts to serve a cached artifact from store into dst.
// Unlike unverified caches, every cache hit is fully streamed and SHA-256 verified.
// If the stored object is missing, truncated, or corrupted, FetchVerifiedCacheArtifact
// classifies the cache miss / invalidation cleanly so the caller knows to rebuild rather than serve corrupt bytes.
func FetchVerifiedCacheArtifact(ctx context.Context, store Store, key string, dst io.Writer, expectedSHA256 string, expectedSize int64) CacheLookupResult {
	meta, err := DownloadAndVerify(ctx, store, key, dst, GetOptions{
		ExpectedSHA256: expectedSHA256,
		ExpectedSize:   expectedSize,
	})
	if err == nil {
		return CacheLookupResult{
			Hit:    true,
			Reason: "hit",
			Meta:   meta,
		}
	}
	if errors.Is(err, ErrNotFound) {
		return CacheLookupResult{
			Hit:    false,
			Reason: "not_found",
			Cause:  err,
		}
	}
	if errors.Is(err, ErrTruncatedObject) {
		return CacheLookupResult{
			Hit:         false,
			Invalidated: true,
			Reason:      "truncated",
			Cause:       err,
		}
	}
	if errors.Is(err, ErrChecksumMismatch) {
		return CacheLookupResult{
			Hit:         false,
			Invalidated: true,
			Reason:      "checksum_mismatch",
			Cause:       err,
		}
	}
	if errors.Is(err, ErrCorruptObject) {
		return CacheLookupResult{
			Hit:         false,
			Invalidated: true,
			Reason:      "corrupt",
			Cause:       err,
		}
	}
	return CacheLookupResult{
		Hit:    false,
		Reason: "error",
		Cause:  err,
	}
}
