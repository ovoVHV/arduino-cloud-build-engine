package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrNotFound indicates the requested object key does not exist.
	ErrNotFound = errors.New("storage: object not found")
	// ErrInvalidKey indicates an empty, unsafe, or non-canonical object key.
	ErrInvalidKey = errors.New("storage: invalid object key")
	// ErrInvalidDigest indicates a digest that is not 64 lowercase hex characters.
	ErrInvalidDigest = errors.New("storage: invalid sha256 digest format")
	// ErrConflict indicates the same key already exists with different content (immutable violation).
	ErrConflict = errors.New("storage: immutable conflict (key already exists with different content)")
	// ErrChecksumMismatch indicates computed streaming SHA-256 did not match expected SHA-256.
	ErrChecksumMismatch = errors.New("storage: sha256 checksum mismatch")
	// ErrTruncatedObject indicates fewer bytes were read/received than expected.
	ErrTruncatedObject = errors.New("storage: truncated object")
	// ErrCorruptObject indicates missing/invalid integrity metadata or unexpected size overflow.
	ErrCorruptObject = errors.New("storage: corrupt object or metadata")
)

var (
	hexSHA256Re = regexp.MustCompile(`^[a-f0-9]{64}$`)
	safeKeyRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9/._-]{0,255}$`)
)

// ObjectMeta describes an immutable stored object and its verified cryptographic digest.
type ObjectMeta struct {
	Key         string            `json:"key"`
	Size        int64             `json:"size"`
	SHA256      string            `json:"sha256"`
	ContentType string            `json:"content_type,omitempty"`
	ETag        string            `json:"etag,omitempty"`
	CreatedAt   time.Time         `json:"created_at,omitempty"`
	UserMeta    map[string]string `json:"user_meta,omitempty"`
}

// PutOptions controls streaming upload assertions and metadata.
type PutOptions struct {
	ContentType    string
	ExpectedSHA256 string // optional; if set, upload fails closed if streamed bytes do not match
	ExpectedSize   int64  // optional (>0); if set, upload fails closed on truncation or overflow
	UserMeta       map[string]string
}

// GetOptions controls streaming download verification assertions.
type GetOptions struct {
	ExpectedSHA256 string // optional; if set, download fails closed if metadata or bytes disagree
	ExpectedSize   int64  // optional (>0); if set, download fails closed on truncation or overflow
}

// VerifiedReadCloser streams object bytes while computing SHA-256 and byte count on the fly.
// When the underlying stream reaches EOF, Read returns ErrTruncatedObject or ErrChecksumMismatch
// instead of io.EOF if integrity verification fails.
type VerifiedReadCloser interface {
	io.ReadCloser
	ComputedSHA256() string
	BytesRead() int64
	Verified() bool
}

// Store defines the immutable, streaming-verified object storage contract for build artifacts.
//
// Immutability & Streaming Integrity Contract:
//   - Put computes SHA-256 while streaming r without overwriting an existing key with different content.
//   - Put retrying the same key with byte-identical content (same SHA-256 and size) succeeds idempotently.
//   - Put attempting to write different content to an existing key MUST fail with ErrConflict.
//   - Get streams bytes through a VerifiedReadCloser that recomputes SHA-256 and checks exact byte length.
//   - Head returns object metadata (size, verified SHA-256, content type) without transferring object bytes.
type Store interface {
	Put(ctx context.Context, key string, r io.Reader, opts PutOptions) (*ObjectMeta, error)
	Get(ctx context.Context, key string, opts GetOptions) (VerifiedReadCloser, *ObjectMeta, error)
	Head(ctx context.Context, key string) (*ObjectMeta, error)
}

// ValidateKey strictly validates a canonical relative object key.
func ValidateKey(key string) error {
	if key == "" || strings.TrimSpace(key) != key {
		return fmt.Errorf("%w: empty or whitespace-padded key", ErrInvalidKey)
	}
	if strings.Contains(key, "\\") || strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") || strings.Contains(key, "//") {
		return fmt.Errorf("%w: non-canonical slashes in %q", ErrInvalidKey, key)
	}
	if !safeKeyRe.MatchString(key) {
		return fmt.Errorf("%w: unsafe characters in %q", ErrInvalidKey, key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return fmt.Errorf("%w: path traversal segment in %q", ErrInvalidKey, key)
		}
	}
	if path.Clean(key) != key {
		return fmt.Errorf("%w: non-clean key %q", ErrInvalidKey, key)
	}
	return nil
}

// NormalizeSHA256 validates and lowercases a 64-character hex SHA-256 digest.
func NormalizeSHA256(digest string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(digest))
	if !hexSHA256Re.MatchString(d) {
		return "", fmt.Errorf("%w: %q", ErrInvalidDigest, digest)
	}
	return d, nil
}

// FirmwareObjectKey returns the canonical immutable object key for a compiled firmware artifact.
func FirmwareObjectKey(buildHash, ext string) (string, error) {
	bh, err := NormalizeSHA256(buildHash)
	if err != nil {
		return "", err
	}
	if ext != ".hex" && ext != ".bin" && ext != ".merged.bin" && ext != ".uf2" {
		return "", fmt.Errorf("%w: unsupported firmware extension %q", ErrInvalidKey, ext)
	}
	return fmt.Sprintf("artifacts/v3/%s/%s/firmware%s", bh[:2], bh, ext), nil
}

// FirmwareRecoveryObjectKey returns a new immutable, content-addressed object key used when
// the canonical FirmwareObjectKey already holds corrupted/conflicting bytes in storage.
// Optional non-empty suffix disambiguates even if a prior recovery key was subsequently corrupted.
func FirmwareRecoveryObjectKey(buildHash, firmwareSHA256, ext, suffix string) (string, error) {
	bh, err := NormalizeSHA256(buildHash)
	if err != nil {
		return "", err
	}
	sha, err := NormalizeSHA256(firmwareSHA256)
	if err != nil {
		return "", err
	}
	if ext != ".hex" && ext != ".bin" && ext != ".merged.bin" && ext != ".uf2" {
		return "", fmt.Errorf("%w: unsupported firmware extension %q", ErrInvalidKey, ext)
	}
	if suffix != "" {
		clean := strings.ToLower(strings.TrimSpace(suffix))
		for _, r := range clean {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
				return "", fmt.Errorf("%w: invalid recovery suffix %q", ErrInvalidKey, suffix)
			}
		}
		return fmt.Sprintf("artifacts/v3/%s/%s/firmware-%s-%s%s", bh[:2], bh, sha[:16], clean, ext), nil
	}
	return fmt.Sprintf("artifacts/v3/%s/%s/firmware-%s%s", bh[:2], bh, sha[:16], ext), nil
}

// BoMObjectKey returns the canonical immutable object key for a Schema v3 BoM manifest.
func BoMObjectKey(digest string) (string, error) {
	d, err := NormalizeSHA256(digest)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("bom/v3/%s/%s.json", d[:2], d), nil
}

func cloneMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
