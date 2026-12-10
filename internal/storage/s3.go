package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// S3Provider identifies the S3-compatible object storage flavor so provider-specific
// addressing and overwrite-protection semantics are applied accurately.
type S3Provider string

const (
	ProviderS3    S3Provider = "s3"
	ProviderMinIO S3Provider = "minio"
	ProviderOSS   S3Provider = "oss"
)

const (
	metaHeaderSHA256 = "X-Amz-Meta-Sha256"
	metaHeaderSize   = "X-Amz-Meta-Size"
)

var validUserMetaKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// S3Config configures an S3, Aliyun OSS (S3-compatible), or MinIO Store.
type S3Config struct {
	Provider       S3Provider   // s3 | minio | oss
	Endpoint       string       // e.g. https://s3.us-east-1.amazonaws.com, http://127.0.0.1:9000, https://oss-cn-hangzhou.aliyuncs.com
	Region         string       // e.g. us-east-1, oss-cn-hangzhou
	Bucket         string       // target bucket name
	KeyPrefix      string       // optional key prefix inside bucket (e.g. "prod")
	AccessKeyID    string       // access key
	SecretKey      string       // secret key
	ForcePathStyle bool         // true -> <endpoint>/<bucket>/<key>; false -> <scheme>://<bucket>.<host>/<key>
	SpoolDir       string       // optional local temp directory for O(1)-RAM streaming upload spooling
	HTTPClient     *http.Client // optional custom HTTP client (for tests / TLS tuning)
}

// S3Store implements Store against AWS S3, Aliyun OSS (S3-compatible), and MinIO
// using AWS Signature Version 4, conditional create-only PUTs, and streaming SHA-256 verification.
type S3Store struct {
	cfg    S3Config
	base   *url.URL
	signer *sigV4Signer
	client *http.Client
}

// NewS3Store creates an AWS S3 (or generic S3-compatible) immutable Store.
func NewS3Store(cfg S3Config) (*S3Store, error) {
	if cfg.Provider == "" {
		cfg.Provider = ProviderS3
	}
	return newS3CompatibleStore(cfg)
}

// NewMinIOStore creates a MinIO immutable Store (defaults to path-style addressing and us-east-1 region).
func NewMinIOStore(cfg S3Config) (*S3Store, error) {
	cfg.Provider = ProviderMinIO
	cfg.ForcePathStyle = true
	if strings.TrimSpace(cfg.Region) == "" {
		cfg.Region = "us-east-1"
	}
	return newS3CompatibleStore(cfg)
}

// NewOSSStore creates an Aliyun OSS S3-compatible immutable Store.
// In addition to standard If-None-Match: *, OSS uploads include x-oss-forbid-overwrite: true
// and treat OSS 409 FileAlreadyExists responses as create-only conflicts.
func NewOSSStore(cfg S3Config) (*S3Store, error) {
	cfg.Provider = ProviderOSS
	return newS3CompatibleStore(cfg)
}

func newS3CompatibleStore(cfg S3Config) (*S3Store, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, errors.New("storage: S3Config.Endpoint is required")
	}
	if strings.TrimSpace(cfg.Bucket) == "" || strings.ContainsAny(cfg.Bucket, `/\ `) {
		return nil, fmt.Errorf("storage: invalid bucket %q", cfg.Bucket)
	}
	if strings.TrimSpace(cfg.Region) == "" {
		return nil, errors.New("storage: S3Config.Region is required")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, errors.New("storage: S3Config AccessKeyID and SecretKey are required")
	}

	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("storage: invalid endpoint URL %q", cfg.Endpoint)
	}

	// If endpoint is a raw IP address (e.g. 127.0.0.1:9000 in tests), virtual-hosted style cannot resolve;
	// automatically enforce path-style unless the caller explicitly configured a hostname.
	if !cfg.ForcePathStyle {
		hostOnly := u.Hostname()
		if net.ParseIP(hostOnly) != nil || hostOnly == "localhost" {
			cfg.ForcePathStyle = true
		}
	}

	if cfg.KeyPrefix != "" {
		cfg.KeyPrefix = strings.Trim(cfg.KeyPrefix, "/")
		if err := ValidateKey(cfg.KeyPrefix); err != nil {
			return nil, fmt.Errorf("storage: invalid KeyPrefix %q: %w", cfg.KeyPrefix, err)
		}
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   15 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConns:          64,
				MaxIdleConnsPerHost:   32,
			},
		}
	}

	return &S3Store{
		cfg:    cfg,
		base:   u,
		signer: newSigV4Signer(cfg.AccessKeyID, cfg.SecretKey, cfg.Region),
		client: client,
	}, nil
}

// Provider returns the configured backend provider (s3, minio, or oss).
func (s *S3Store) Provider() S3Provider {
	return s.cfg.Provider
}

func (s *S3Store) fullKey(key string) string {
	if s.cfg.KeyPrefix == "" {
		return key
	}
	return s.cfg.KeyPrefix + "/" + key
}

func (s *S3Store) objectURL(key string) (*url.URL, string) {
	fk := s.fullKey(key)
	u := *s.base
	if s.cfg.ForcePathStyle {
		u.Path = strings.TrimRight(s.base.Path, "/") + "/" + s.cfg.Bucket + "/" + fk
		return &u, u.Host
	}
	u.Host = s.cfg.Bucket + "." + s.base.Host
	u.Path = strings.TrimRight(s.base.Path, "/") + "/" + fk
	return &u, u.Host
}

func parseS3MetaHeaders(key string, h http.Header, contentLength int64) (*ObjectMeta, int64, error) {
	shaRaw := strings.TrimSpace(h.Get(metaHeaderSHA256))
	if shaRaw == "" {
		shaRaw = strings.TrimSpace(h.Get("X-Oss-Meta-Sha256"))
	}
	normSHA := ""
	if shaRaw != "" {
		var err error
		normSHA, err = NormalizeSHA256(shaRaw)
		if err != nil {
			return nil, -1, fmt.Errorf("%w: malformed sha256 header %q for %s", ErrCorruptObject, shaRaw, key)
		}
	}

	metaSize := int64(-1)
	sizeRaw := strings.TrimSpace(h.Get(metaHeaderSize))
	if sizeRaw == "" {
		sizeRaw = strings.TrimSpace(h.Get("X-Oss-Meta-Size"))
	}
	if sizeRaw != "" {
		parsed, err := strconv.ParseInt(sizeRaw, 10, 64)
		if err != nil || parsed < 0 {
			return nil, -1, fmt.Errorf("%w: malformed size header %q for %s", ErrCorruptObject, sizeRaw, key)
		}
		metaSize = parsed
	}

	if contentLength >= 0 && metaSize >= 0 && contentLength != metaSize {
		if contentLength < metaSize {
			return nil, -1, fmt.Errorf("%w: content-length %d < stored meta size %d for %s", ErrTruncatedObject, contentLength, metaSize, key)
		}
		return nil, -1, fmt.Errorf("%w: content-length %d > stored meta size %d for %s", ErrCorruptObject, contentLength, metaSize, key)
	}

	effSize := contentLength
	if effSize < 0 {
		effSize = metaSize
	}

	userMeta := make(map[string]string)
	for k, vals := range h {
		lk := strings.ToLower(k)
		var mk string
		if strings.HasPrefix(lk, "x-amz-meta-") {
			mk = strings.TrimPrefix(lk, "x-amz-meta-")
		} else if strings.HasPrefix(lk, "x-oss-meta-") {
			mk = strings.TrimPrefix(lk, "x-oss-meta-")
		} else {
			continue
		}
		if mk == "sha256" || mk == "size" || len(vals) == 0 {
			continue
		}
		userMeta[mk] = vals[0]
	}
	if len(userMeta) == 0 {
		userMeta = nil
	}

	var createdAt time.Time
	if lm := h.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			createdAt = t.UTC()
		}
	}

	return &ObjectMeta{
		Key:         key,
		Size:        effSize,
		SHA256:      normSHA,
		ContentType: h.Get("Content-Type"),
		ETag:        strings.Trim(h.Get("ETag"), `"`),
		CreatedAt:   createdAt,
		UserMeta:    userMeta,
	}, effSize, nil
}

// Head retrieves immutable object metadata (including verified SHA-256 and size) without transferring body bytes.
func (s *S3Store) Head(ctx context.Context, key string) (*ObjectMeta, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	u, host := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("storage: build HEAD request: %w", err)
	}
	req.Host = host
	s.signer.Sign(req, emptyPayloadSHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("storage: HEAD %s: %w", key, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("storage: HEAD %s unexpected status %d", key, resp.StatusCode)
	}

	meta, effSize, err := parseS3MetaHeaders(key, resp.Header, resp.ContentLength)
	if err != nil {
		return nil, err
	}
	if meta.SHA256 == "" || effSize < 0 {
		return nil, fmt.Errorf("%w: HEAD %s missing sha256 or size metadata", ErrCorruptObject, key)
	}
	meta.Size = effSize
	return meta, nil
}

// Put streams r to a local spool file while computing SHA-256 in O(1) RAM, verifies optional expected
// digest/size before network transfer, enforces create-only immutability (If-None-Match: * and
// x-oss-forbid-overwrite: true for OSS), and resolves retries/races idempotently vs ErrConflict.
func (s *S3Store) Put(ctx context.Context, key string, r io.Reader, opts PutOptions) (*ObjectMeta, error) {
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

	// Spool stream to temporary file while computing exact SHA-256 and byte length in a single pass.
	spoolFile, err := os.CreateTemp(s.cfg.SpoolDir, "acbe-s3-put-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("storage: create upload spool file: %w", err)
	}
	spoolPath := spoolFile.Name()
	defer func() {
		_ = spoolFile.Close()
		_ = os.Remove(spoolPath)
	}()

	written, computedSHA, copyErr := copyContextAndHash(ctx, spoolFile, r)
	if copyErr != nil {
		return nil, copyErr
	}
	if opts.ExpectedSize > 0 {
		if written < opts.ExpectedSize {
			return nil, fmt.Errorf("%w: uploaded %d bytes, expected %d", ErrTruncatedObject, written, opts.ExpectedSize)
		}
		if written > opts.ExpectedSize {
			return nil, fmt.Errorf("%w: uploaded %d bytes, expected %d", ErrCorruptObject, written, opts.ExpectedSize)
		}
	}
	if wantSHA != "" && computedSHA != wantSHA {
		return nil, fmt.Errorf("%w: uploaded sha256=%s, expected %s", ErrChecksumMismatch, computedSHA, wantSHA)
	}

	// Fast-path immutability & idempotency check before uploading body over the network.
	// NEVER trust HEAD metadata alone: stream-verify existing body bytes before reusing an existing key
	// so corrupted S3/MinIO/OSS objects surface as ErrConflict and trigger recovery key publication.
	if existing, headErr := s.Head(ctx, key); headErr == nil {
		if existing.SHA256 == computedSHA && existing.Size == written {
			verifiedMeta, verErr := s.verifyExistingObject(ctx, key, computedSHA, written)
			if verErr == nil {
				return verifiedMeta, nil
			}
			if !errors.Is(verErr, ErrNotFound) {
				return nil, verErr
			}
			// Object vanished between HEAD and GET; fall through to upload cleanly.
		} else {
			return nil, fmt.Errorf("%w: key=%s existing=%s(%dB) incoming=%s(%dB)",
				ErrConflict, key, existing.SHA256, existing.Size, computedSHA, written)
		}
	} else if !errors.Is(headErr, ErrNotFound) {
		if errors.Is(headErr, ErrCorruptObject) {
			return nil, fmt.Errorf("%w: %w", ErrConflict, headErr)
		}
		return nil, headErr
	}

	if _, err := spoolFile.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("storage: rewind spool file: %w", err)
	}

	var bodyReader io.Reader = spoolFile
	if written == 0 {
		bodyReader = http.NoBody
	}
	u, host := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bodyReader)
	if err != nil {
		return nil, fmt.Errorf("storage: build PUT request: %w", err)
	}
	req.Host = host
	req.ContentLength = written
	if opts.ContentType != "" {
		req.Header.Set("Content-Type", opts.ContentType)
	} else {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	req.Header.Set(metaHeaderSHA256, computedSHA)
	req.Header.Set(metaHeaderSize, strconv.FormatInt(written, 10))
	req.Header.Set("If-None-Match", "*")
	if s.cfg.Provider == ProviderOSS {
		req.Header.Set("X-Oss-Forbid-Overwrite", "true")
	}
	for mk, mv := range opts.UserMeta {
		lmk := strings.ToLower(strings.TrimSpace(mk))
		if lmk == "sha256" || lmk == "size" || !validUserMetaKeyRe.MatchString(lmk) {
			continue
		}
		req.Header.Set("X-Amz-Meta-"+lmk, mv)
	}
	s.signer.Sign(req, computedSHA)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("storage: PUT %s: %w", key, err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusNoContent {
		meta, verifyErr := s.verifyExistingObject(ctx, key, computedSHA, written)
		if verifyErr != nil {
			return nil, fmt.Errorf("storage: verify newly published object %s: %w", key, verifyErr)
		}
		if meta == nil {
			return nil, fmt.Errorf("storage: verify newly published object %s returned no metadata", key)
		}
		return meta, nil
	}

	// Concurrent create-only race: S3/MinIO returns 412 Precondition Failed, OSS returns 409 Conflict (FileAlreadyExists).
	isOverwriteRejected := resp.StatusCode == http.StatusPreconditionFailed ||
		resp.StatusCode == http.StatusConflict ||
		(resp.StatusCode == http.StatusForbidden && strings.Contains(string(respBody), "FileAlreadyExists"))
	if isOverwriteRejected {
		existing, headErr := s.Head(ctx, key)
		if headErr != nil {
			return nil, fmt.Errorf("%w: key=%s after concurrent write rejection (head err: %v)", ErrConflict, key, headErr)
		}
		if existing.SHA256 == computedSHA && existing.Size == written {
			verifiedMeta, verErr := s.verifyExistingObject(ctx, key, computedSHA, written)
			if verErr != nil {
				return nil, verErr
			}
			return verifiedMeta, nil // concurrent upload of identical content verified intact
		}
		return nil, fmt.Errorf("%w: key=%s existing=%s(%dB) incoming=%s(%dB)",
			ErrConflict, key, existing.SHA256, existing.Size, computedSHA, written)
	}

	return nil, fmt.Errorf("storage: PUT %s failed with status %d: %s", key, resp.StatusCode, strings.TrimSpace(string(respBody)))
}

// verifyExistingObject streams the full body of an existing object and cryptographically verifies
// its SHA-256 and exact byte length before allowing Put to reuse it idempotently.
// Integrity mismatches return ErrConflict so callers can heal by publishing to a fresh immutable key.
func (s *S3Store) verifyExistingObject(ctx context.Context, key, expectedSHA string, expectedSize int64) (*ObjectMeta, error) {
	rc, meta, err := s.Get(ctx, key, GetOptions{
		ExpectedSHA256: expectedSHA,
		ExpectedSize:   expectedSize,
	})
	if err != nil {
		if errors.Is(err, ErrChecksumMismatch) || errors.Is(err, ErrTruncatedObject) || errors.Is(err, ErrCorruptObject) {
			return nil, fmt.Errorf("%w: existing object at key=%s failed body integrity check: %v", ErrConflict, key, err)
		}
		return nil, err
	}
	_, copyErr := io.Copy(io.Discard, rc)
	closeErr := rc.Close()
	if copyErr != nil {
		if errors.Is(copyErr, ErrChecksumMismatch) || errors.Is(copyErr, ErrTruncatedObject) || errors.Is(copyErr, ErrCorruptObject) {
			return nil, fmt.Errorf("%w: existing object at key=%s failed body integrity check: %v", ErrConflict, key, copyErr)
		}
		return nil, copyErr
	}
	if closeErr != nil {
		if errors.Is(closeErr, ErrChecksumMismatch) || errors.Is(closeErr, ErrTruncatedObject) || errors.Is(closeErr, ErrCorruptObject) {
			return nil, fmt.Errorf("%w: existing object at key=%s failed body integrity check: %v", ErrConflict, key, closeErr)
		}
		return nil, closeErr
	}
	return meta, nil
}

// Get opens a streaming download from S3/OSS/MinIO wrapped in a VerifiedReadCloser that
// recomputes SHA-256 and exact byte count as the caller reads.
func (s *S3Store) Get(ctx context.Context, key string, opts GetOptions) (VerifiedReadCloser, *ObjectMeta, error) {
	if err := ValidateKey(key); err != nil {
		return nil, nil, err
	}
	var wantSHA string
	if opts.ExpectedSHA256 != "" {
		var err error
		wantSHA, err = NormalizeSHA256(opts.ExpectedSHA256)
		if err != nil {
			return nil, nil, err
		}
	}

	u, host := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: build GET request: %w", err)
	}
	req.Host = host
	s.signer.Sign(req, emptyPayloadSHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: GET %s: %w", key, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, nil, fmt.Errorf("storage: GET %s unexpected status %d: %s", key, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	meta, effSize, err := parseS3MetaHeaders(key, resp.Header, resp.ContentLength)
	if err != nil {
		_ = resp.Body.Close()
		return nil, nil, err
	}

	expectedSHA := meta.SHA256
	if expectedSHA == "" {
		// Fail closed unless caller explicitly supplied an authoritative expected SHA-256.
		if wantSHA == "" {
			_ = resp.Body.Close()
			return nil, nil, fmt.Errorf("%w: GET %s missing stored sha256 metadata", ErrCorruptObject, key)
		}
		expectedSHA = wantSHA
		meta.SHA256 = wantSHA
	} else if wantSHA != "" && expectedSHA != wantSHA {
		_ = resp.Body.Close()
		return nil, nil, fmt.Errorf("%w: stored meta sha256=%s, expected %s", ErrChecksumMismatch, expectedSHA, wantSHA)
	}

	enforceSize := false
	expectedSize := int64(0)
	if effSize >= 0 {
		enforceSize = true
		expectedSize = effSize
	}
	if opts.ExpectedSize > 0 {
		if enforceSize {
			if effSize < opts.ExpectedSize {
				_ = resp.Body.Close()
				return nil, nil, fmt.Errorf("%w: object size %d < expected %d", ErrTruncatedObject, effSize, opts.ExpectedSize)
			}
			if effSize > opts.ExpectedSize {
				_ = resp.Body.Close()
				return nil, nil, fmt.Errorf("%w: object size %d > expected %d", ErrCorruptObject, effSize, opts.ExpectedSize)
			}
		} else {
			enforceSize = true
			expectedSize = opts.ExpectedSize
		}
	}
	if enforceSize {
		meta.Size = expectedSize
	}

	vr, err := newVerifiedReader(resp.Body, expectedSHA, expectedSize, enforceSize)
	if err != nil {
		return nil, nil, err
	}
	return vr, meta, nil
}
