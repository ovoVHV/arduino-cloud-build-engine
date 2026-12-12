package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestKeyAndDigestValidation(t *testing.T) {
	goodHash := strings.Repeat("a", 64)
	fwKey, err := FirmwareObjectKey(goodHash, ".merged.bin")
	if err != nil {
		t.Fatalf("FirmwareObjectKey: %v", err)
	}
	if fwKey != "artifacts/v3/aa/"+goodHash+"/firmware.merged.bin" {
		t.Fatalf("unexpected fw key: %s", fwKey)
	}
	goodSHA := strings.Repeat("b", 64)
	recKey, err := FirmwareRecoveryObjectKey(goodHash, goodSHA, ".hex", "")
	if err != nil {
		t.Fatalf("FirmwareRecoveryObjectKey: %v", err)
	}
	if recKey != "artifacts/v3/aa/"+goodHash+"/firmware-bbbbbbbbbbbbbbbb.hex" {
		t.Fatalf("unexpected recovery key: %s", recKey)
	}
	recKey2, err := FirmwareRecoveryObjectKey(goodHash, goodSHA, ".hex", "a1b2c3d4")
	if err != nil || recKey2 != "artifacts/v3/aa/"+goodHash+"/firmware-bbbbbbbbbbbbbbbb-a1b2c3d4.hex" {
		t.Fatalf("unexpected suffixed recovery key: %s err=%v", recKey2, err)
	}
	if _, err := FirmwareRecoveryObjectKey(goodHash, goodSHA, ".hex", "../bad"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("expected ErrInvalidKey on unsafe suffix, got %v", err)
	}
	bomKey, err := BoMObjectKey(goodHash)
	if err != nil {
		t.Fatalf("BoMObjectKey: %v", err)
	}
	if bomKey != "bom/v3/aa/"+goodHash+".json" {
		t.Fatalf("unexpected bom key: %s", bomKey)
	}

	if _, err := FirmwareObjectKey(goodHash, ".exe"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("expected ErrInvalidKey for .exe, got %v", err)
	}
	if _, err := FirmwareObjectKey("not-a-hash", ".hex"); !errors.Is(err, ErrInvalidDigest) {
		t.Fatalf("expected ErrInvalidDigest, got %v", err)
	}

	badKeys := []string{
		"",
		"   ",
		"/leading/slash",
		"trailing/slash/",
		"double//slash",
		"../escape.bin",
		"a/../b.bin",
		"a\\b.bin",
		".hidden/file.bin",
		"space in key.bin",
	}
	for _, k := range badKeys {
		if err := ValidateKey(k); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey for %q, got %v", k, err)
		}
	}
}

func TestSigV4DeterminismAndHeaders(t *testing.T) {
	signer := newSigV4Signer("AKIAEXAMPLE", "SECRETKEYEXAMPLE", "us-east-1")
	fixed := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	signer.now = func() time.Time { return fixed }

	req1, _ := http.NewRequest(http.MethodPut, "https://bucket.s3.us-east-1.amazonaws.com/artifacts/v3/ab/fw.bin", nil)
	req1.Header.Set("If-None-Match", "*")
	req1.Header.Set("X-Amz-Meta-Sha256", strings.Repeat("b", 64))
	signer.Sign(req1, strings.Repeat("b", 64))

	req2, _ := http.NewRequest(http.MethodPut, "https://bucket.s3.us-east-1.amazonaws.com/artifacts/v3/ab/fw.bin", nil)
	req2.Header.Set("If-None-Match", "*")
	req2.Header.Set("X-Amz-Meta-Sha256", strings.Repeat("b", 64))
	signer.Sign(req2, strings.Repeat("b", 64))

	auth := req1.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261203/us-east-1/s3/aws4_request, SignedHeaders=") {
		t.Fatalf("unexpected Authorization header: %s", auth)
	}
	if auth != req2.Header.Get("Authorization") {
		t.Fatalf("non-deterministic SigV4 signature")
	}
	if !strings.Contains(auth, "if-none-match") || !strings.Contains(auth, "x-amz-meta-sha256") {
		t.Fatalf("expected critical headers in SignedHeaders: %s", auth)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestS3OSSVirtualHostedAndMinIOPathStyleAddressing(t *testing.T) {
	ctx := context.Background()
	key := "artifacts/v3/aa/test/firmware.bin"

	var captured []*http.Request
	lastPut := func() *http.Request {
		t.Helper()
		for i := len(captured) - 1; i >= 0; i-- {
			if captured[i].Method == http.MethodPut {
				return captured[i]
			}
		}
		t.Fatal("no PUT request captured")
		return nil
	}
	objects := make(map[string][]byte)
	fakeClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			captured = append(captured, r.Clone(r.Context()))
			objectKey := r.URL.Host + r.URL.Path
			switch r.Method {
			case http.MethodHead:
				return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: http.NoBody}, nil
			case http.MethodPut:
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				objects[objectKey] = body
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": []string{`"etag123"`}}, Body: http.NoBody}, nil
			case http.MethodGet:
				body, ok := objects[objectKey]
				if !ok {
					return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: http.NoBody}, nil
				}
				headers := make(http.Header)
				headers.Set(metaHeaderSHA256, r.Header.Get(metaHeaderSHA256))
				headers.Set(metaHeaderSize, strconv.Itoa(len(body)))
				headers.Set("Content-Length", strconv.Itoa(len(body)))
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}, nil
			default:
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
			}
		}),
	}

	// AWS S3 DNS endpoint -> virtual-hosted style by default
	s3Store, err := NewS3Store(S3Config{
		Endpoint:    "https://s3.us-east-1.amazonaws.com",
		Region:      "us-east-1",
		Bucket:      "acbe-prod",
		AccessKeyID: "ak",
		SecretKey:   "sk",
		SpoolDir:    t.TempDir(),
		HTTPClient:  fakeClient,
	})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	if _, err := s3Store.Put(ctx, key, bytes.NewReader(nil), PutOptions{}); err != nil {
		t.Fatalf("S3 0-byte Put: %v", err)
	}
	putReq := lastPut()
	if putReq.URL.Host != "acbe-prod.s3.us-east-1.amazonaws.com" || putReq.URL.Path != "/"+key {
		t.Fatalf("expected virtual-hosted S3 URL, got host=%s path=%s", putReq.URL.Host, putReq.URL.Path)
	}
	if putReq.Header.Get("X-Amz-Content-Sha256") != emptyPayloadSHA256 {
		t.Fatalf("expected empty payload sha256 header, got %s", putReq.Header.Get("X-Amz-Content-Sha256"))
	}

	// Aliyun OSS DNS endpoint -> virtual-hosted style + x-oss-forbid-overwrite: true
	ossStore, err := NewOSSStore(S3Config{
		Endpoint:    "https://oss-cn-hangzhou.aliyuncs.com",
		Region:      "oss-cn-hangzhou",
		Bucket:      "acbe-oss",
		AccessKeyID: "ak",
		SecretKey:   "sk",
		SpoolDir:    t.TempDir(),
		HTTPClient:  fakeClient,
	})
	if err != nil {
		t.Fatalf("NewOSSStore: %v", err)
	}
	if _, err := ossStore.Put(ctx, key, bytes.NewReader([]byte("oss-fw")), PutOptions{}); err != nil {
		t.Fatalf("OSS Put: %v", err)
	}
	ossPut := lastPut()
	if ossPut.URL.Host != "acbe-oss.oss-cn-hangzhou.aliyuncs.com" || ossPut.URL.Path != "/"+key {
		t.Fatalf("expected virtual-hosted OSS URL, got host=%s path=%s", ossPut.URL.Host, ossPut.URL.Path)
	}
	if ossPut.Header.Get("X-Oss-Forbid-Overwrite") != "true" || ossPut.Header.Get("If-None-Match") != "*" {
		t.Fatalf("missing OSS overwrite protection headers: forbid=%q inm=%q",
			ossPut.Header.Get("X-Oss-Forbid-Overwrite"), ossPut.Header.Get("If-None-Match"))
	}

	// MinIO DNS endpoint -> path-style by default
	minioStore, err := NewMinIOStore(S3Config{
		Endpoint:    "https://minio.internal:9000",
		Bucket:      "acbe-minio",
		AccessKeyID: "ak",
		SecretKey:   "sk",
		SpoolDir:    t.TempDir(),
		HTTPClient:  fakeClient,
	})
	if err != nil {
		t.Fatalf("NewMinIOStore: %v", err)
	}
	if _, err := minioStore.Put(ctx, key, bytes.NewReader([]byte("minio-fw")), PutOptions{}); err != nil {
		t.Fatalf("MinIO Put: %v", err)
	}
	minioPut := lastPut()
	if minioPut.URL.Host != "minio.internal:9000" || minioPut.URL.Path != "/acbe-minio/"+key {
		t.Fatalf("expected path-style MinIO URL, got host=%s path=%s", minioPut.URL.Host, minioPut.URL.Path)
	}
}

func TestLocalStoreStreamingImmutabilityFaultsAndConcurrency(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := NewFromConfig(Config{Backend: "local", LocalDir: root})
	if err != nil {
		t.Fatalf("NewFromConfig local: %v", err)
	}
	ls := store.(*LocalStore)

	payload := bytes.Repeat([]byte("ESP32_FIRMWARE_BLOCK_"), 4096) // ~86 KB
	wantSHA := sha256Hex(payload)
	key, err := FirmwareObjectKey(wantSHA, ".merged.bin")
	if err != nil {
		t.Fatalf("key: %v", err)
	}

	// 1. Wrong ExpectedSHA256 on Put MUST fail closed and NOT publish object
	if _, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
		ExpectedSHA256: strings.Repeat("0", 64),
	}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on Put, got %v", err)
	}
	if _, err := store.Head(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("object should not exist after failed checksum Put, got %v", err)
	}

	// 2. Truncated upload (ExpectedSize > actual bytes) MUST fail closed
	if _, err := store.Put(ctx, key, bytes.NewReader(payload[:100]), PutOptions{
		ExpectedSize: int64(len(payload)),
	}); !errors.Is(err, ErrTruncatedObject) {
		t.Fatalf("expected ErrTruncatedObject on short Put, got %v", err)
	}

	// 3. Valid streaming Put + Head + streaming Get
	meta, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
		ContentType:    "application/octet-stream",
		ExpectedSHA256: wantSHA,
		ExpectedSize:   int64(len(payload)),
		UserMeta:       map[string]string{"fqbn": "esp32:esp32:esp32"},
	})
	if err != nil {
		t.Fatalf("Put failed: %v", err)
	}
	if meta.SHA256 != wantSHA || meta.Size != int64(len(payload)) {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	headMeta, err := store.Head(ctx, key)
	if err != nil || headMeta.SHA256 != wantSHA || headMeta.Size != int64(len(payload)) {
		t.Fatalf("Head mismatch: meta=%+v err=%v", headMeta, err)
	}

	var got bytes.Buffer
	dlMeta, err := DownloadAndVerify(ctx, store, key, &got, GetOptions{
		ExpectedSHA256: wantSHA,
		ExpectedSize:   int64(len(payload)),
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify: %v", err)
	}
	if dlMeta.SHA256 != wantSHA || !bytes.Equal(got.Bytes(), payload) {
		t.Fatal("downloaded payload mismatch")
	}

	// 4. Same key retry with identical content MUST succeed idempotently
	if _, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{}); err != nil {
		t.Fatalf("idempotent Put retry failed: %v", err)
	}

	// 5. Same key with DIFFERENT content MUST fail with ErrConflict (never overwrite!)
	different := append(append([]byte(nil), payload...), 0xFF)
	if _, err := store.Put(ctx, key, bytes.NewReader(different), PutOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on differing content overwrite, got %v", err)
	}
	// Verify original bytes remain completely intact
	got.Reset()
	if _, err := DownloadAndVerify(ctx, store, key, &got, GetOptions{ExpectedSHA256: wantSHA}); err != nil || !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("original object compromised after conflict attempt: err=%v", err)
	}

	// 6. Wrong ExpectedSHA256 on Get MUST fail immediately
	if _, _, err := store.Get(ctx, key, GetOptions{ExpectedSHA256: strings.Repeat("f", 64)}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on wrong Get digest, got %v", err)
	}

	// 7. Concurrent uploads: 32 identical retries (all pass) + 32 competing different payloads (exact 1 winner)
	concSameKey := "artifacts/v3/cc/concurrent-same/firmware.hex"
	concPayload := []byte(":100000000C9434000C944E000C944E000C944E0095\n:00000001FF\n")
	var wg sync.WaitGroup
	sameErrs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.Put(ctx, concSameKey, bytes.NewReader(concPayload), PutOptions{}); err != nil {
				sameErrs <- err
			}
		}()
	}
	wg.Wait()
	close(sameErrs)
	for e := range sameErrs {
		t.Fatalf("concurrent identical Put failed: %v", e)
	}

	concDiffKey := "artifacts/v3/dd/concurrent-diff/firmware.hex"
	var winners int64
	var conflicts int64
	otherErrs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		idx := i
		go func() {
			defer wg.Done()
			p := []byte(fmt.Sprintf("unique-payload-worker-%02d", idx))
			_, err := store.Put(ctx, concDiffKey, bytes.NewReader(p), PutOptions{})
			if err == nil {
				atomic.AddInt64(&winners, 1)
			} else if errors.Is(err, ErrConflict) {
				atomic.AddInt64(&conflicts, 1)
			} else {
				otherErrs <- err
			}
		}()
	}
	wg.Wait()
	close(otherErrs)
	for e := range otherErrs {
		t.Fatalf("unexpected error in competing concurrent Put: %v", e)
	}
	if winners != 1 || conflicts != 31 {
		t.Fatalf("expected 1 winner and 31 ErrConflict, got winners=%d conflicts=%d", winners, conflicts)
	}

	// 8. On-disk corruption & truncation detection + cache invalidation
	// 8a. Bit-flip corruption -> ErrChecksumMismatch + CacheLookupResult.Invalidated == true
	corruptKey := "artifacts/v3/ee/corrupt-case/firmware.bin"
	if _, err := store.Put(ctx, corruptKey, bytes.NewReader(payload), PutOptions{}); err != nil {
		t.Fatalf("put corruptKey: %v", err)
	}
	diskData := append([]byte(nil), payload...)
	diskData[len(diskData)/2] ^= 0x01 // single bit flip on disk
	if err := os.WriteFile(ls.objectPath(corruptKey), diskData, 0o644); err != nil {
		t.Fatalf("tamper disk data: %v", err)
	}
	var discard bytes.Buffer
	res := FetchVerifiedCacheArtifact(ctx, store, corruptKey, &discard, wantSHA, int64(len(payload)))
	if res.Hit || !res.Invalidated || res.Reason != "checksum_mismatch" || !errors.Is(res.Cause, ErrChecksumMismatch) {
		t.Fatalf("expected cache invalidation on checksum_mismatch, got %+v", res)
	}

	// 8b. Truncated file on disk -> ErrTruncatedObject + CacheLookupResult.Invalidated == true
	truncKey := "artifacts/v3/ff/trunc-case/firmware.bin"
	if _, err := store.Put(ctx, truncKey, bytes.NewReader(payload), PutOptions{}); err != nil {
		t.Fatalf("put truncKey: %v", err)
	}
	if err := os.Truncate(ls.objectPath(truncKey), int64(len(payload)-17)); err != nil {
		t.Fatalf("truncate disk file: %v", err)
	}
	discard.Reset()
	resTrunc := FetchVerifiedCacheArtifact(ctx, store, truncKey, &discard, wantSHA, int64(len(payload)))
	if resTrunc.Hit || !resTrunc.Invalidated || resTrunc.Reason != "truncated" || !errors.Is(resTrunc.Cause, ErrTruncatedObject) {
		t.Fatalf("expected cache invalidation on truncated object, got %+v", resTrunc)
	}
}

// mockS3Object represents an object inside the in-memory S3/MinIO/OSS HTTP test server.
type mockS3Object struct {
	data        []byte
	contentType string
	headers     map[string]string
	etag        string
	modTime     time.Time
}

type faultMode string

const (
	faultNone               faultMode = ""
	faultBitFlipBody        faultMode = "bit_flip"
	faultTruncateContentLen faultMode = "truncate_cl"
	faultHijackMidStream    faultMode = "hijack_mid_stream"
	faultChunkedShortEOF    faultMode = "chunked_short_eof"
)

// mockS3Server simulates AWS S3, MinIO (path-style + 412), and Aliyun OSS (x-oss-forbid-overwrite + 409)
// over real HTTP while validating AWS4-HMAC-SHA256 signatures and conditional create-only semantics.
type mockS3Server struct {
	t           *testing.T
	provider    S3Provider
	bucket      string
	accessKey   string
	secretKey   string
	region      string
	requireAuth bool

	mu           sync.RWMutex
	objects      map[string]*mockS3Object
	faults       map[string]faultMode
	putDelay     time.Duration
	sawOSSForbid bool
}

func newMockS3Server(t *testing.T, provider S3Provider, bucket, accessKey, secretKey, region string) (*mockS3Server, *httptest.Server) {
	t.Helper()
	m := &mockS3Server{
		t:           t,
		provider:    provider,
		bucket:      bucket,
		accessKey:   accessKey,
		secretKey:   secretKey,
		region:      region,
		requireAuth: true,
		objects:     make(map[string]*mockS3Object),
		faults:      make(map[string]faultMode),
	}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	return m, srv
}

func (m *mockS3Server) setFault(key string, f faultMode) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.faults[key] = f
}

func (m *mockS3Server) verifySigV4(r *http.Request) error {
	if !m.requireAuth {
		return nil
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
		return fmt.Errorf("missing AWS4-HMAC-SHA256 header")
	}
	amzDate := r.Header.Get("X-Amz-Date")
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if len(amzDate) != 16 || len(payloadHash) != 64 {
		return fmt.Errorf("invalid X-Amz-Date (%q) or X-Amz-Content-Sha256 (%q)", amzDate, payloadHash)
	}
	parsedTime, err := time.Parse("20060102T150405Z", amzDate)
	if err != nil {
		return err
	}
	// Recompute signature using exact same SigV4 algorithm to verify wire fidelity
	cloneReq := r.Clone(r.Context())
	cloneReq.Header = r.Header.Clone()
	cloneReq.Header.Del("Authorization")
	reSigner := newSigV4Signer(m.accessKey, m.secretKey, m.region)
	reSigner.now = func() time.Time { return parsedTime }
	reSigner.Sign(cloneReq, payloadHash)
	if cloneReq.Header.Get("Authorization") != auth {
		return fmt.Errorf("sigv4 mismatch:\n got: %s\nwant: %s", auth, cloneReq.Header.Get("Authorization"))
	}
	return nil
}

func (m *mockS3Server) extractKey(r *http.Request) (string, bool) {
	prefix := "/" + m.bucket + "/"
	if strings.HasPrefix(r.URL.Path, prefix) {
		return strings.TrimPrefix(r.URL.Path, prefix), true
	}
	if strings.HasPrefix(r.Host, m.bucket+".") {
		return strings.TrimPrefix(r.URL.Path, "/"), true
	}
	return "", false
}

func (m *mockS3Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := m.verifySigV4(r); err != nil {
		http.Error(w, "SignatureDoesNotMatch: "+err.Error(), http.StatusForbidden)
		return
	}
	key, ok := m.extractKey(r)
	if !ok || key == "" {
		http.Error(w, "NoSuchBucket", http.StatusNotFound)
		return
	}

	switch r.Method {
	case http.MethodHead:
		m.mu.RLock()
		obj, exists := m.objects[key]
		m.mu.RUnlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		for hk, hv := range obj.headers {
			w.Header().Set(hk, hv)
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.Header().Set("Last-Modified", obj.modTime.UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)

	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Verify payload matches X-Amz-Content-Sha256 just like real S3/MinIO/OSS
		gotPayloadSHA := sha256Hex(body)
		if gotPayloadSHA != r.Header.Get("X-Amz-Content-Sha256") {
			http.Error(w, "XAmzContentSHA256Mismatch", http.StatusBadRequest)
			return
		}
		if m.putDelay > 0 {
			time.Sleep(m.putDelay)
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if m.provider == ProviderOSS && strings.EqualFold(r.Header.Get("X-Oss-Forbid-Overwrite"), "true") {
			m.sawOSSForbid = true
		}
		_, exists := m.objects[key]
		if exists {
			if m.provider == ProviderOSS && strings.EqualFold(r.Header.Get("X-Oss-Forbid-Overwrite"), "true") {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`<Error><Code>FileAlreadyExists</Code></Error>`))
				return
			}
			if r.Header.Get("If-None-Match") == "*" {
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`<Error><Code>PreconditionFailed</Code></Error>`))
				return
			}
		}

		hdrs := make(map[string]string)
		for hk, vals := range r.Header {
			lhk := strings.ToLower(hk)
			if (strings.HasPrefix(lhk, "x-amz-meta-") || strings.HasPrefix(lhk, "x-oss-meta-")) && len(vals) > 0 {
				hdrs[hk] = vals[0]
			}
		}
		m.objects[key] = &mockS3Object{
			data:        body,
			contentType: r.Header.Get("Content-Type"),
			headers:     hdrs,
			etag:        gotPayloadSHA[:32],
			modTime:     time.Now().UTC(),
		}
		w.Header().Set("ETag", `"`+gotPayloadSHA[:32]+`"`)
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		m.mu.RLock()
		obj, exists := m.objects[key]
		fault := m.faults[key]
		m.mu.RUnlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		for hk, hv := range obj.headers {
			w.Header().Set(hk, hv)
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.Header().Set("Last-Modified", obj.modTime.UTC().Format(http.TimeFormat))

		switch fault {
		case faultBitFlipBody:
			corrupted := append([]byte(nil), obj.data...)
			corrupted[0] ^= 0x80
			w.Header().Set("Content-Length", strconv.Itoa(len(corrupted)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(corrupted)
		case faultTruncateContentLen:
			short := obj.data[:len(obj.data)/2]
			w.Header().Set("Content-Length", strconv.Itoa(len(short)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(short)
		case faultHijackMidStream:
			// Advertise full Content-Length, write half, then abruptly close TCP socket!
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = fmt.Fprintf(rw, "HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\n", obj.contentType, len(obj.data))
			for hk, hv := range obj.headers {
				_, _ = fmt.Fprintf(rw, "%s: %s\r\n", hk, hv)
			}
			_, _ = rw.WriteString("\r\n")
			_, _ = rw.Write(obj.data[:len(obj.data)/2])
			_ = rw.Flush()
		case faultChunkedShortEOF:
			// Chunked response (no Content-Length) that cleanly EOFs after half the bytes while X-Amz-Meta-Size claims full size!
			w.Header().Set("Transfer-Encoding", "chunked")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(obj.data[:len(obj.data)/2])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		default:
			w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(obj.data)
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestS3MinIOOSSAdaptersFullSuite(t *testing.T) {
	providers := []struct {
		name     string
		provider S3Provider
		backend  string
		region   string
	}{
		{"AWS_S3", ProviderS3, "s3", "us-east-1"},
		{"MinIO", ProviderMinIO, "minio", "us-east-1"},
		{"Aliyun_OSS", ProviderOSS, "oss", "oss-cn-hangzhou"},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			ctx := context.Background()
			mock, srv := newMockS3Server(t, p.provider, "acbe-firmware", "test-ak", "test-sk", p.region)

			store, err := NewFromConfig(Config{
				Backend: p.backend,
				S3: S3Config{
					Endpoint:       srv.URL,
					Region:         p.region,
					Bucket:         "acbe-firmware",
					KeyPrefix:      "phase3a",
					AccessKeyID:    "test-ak",
					SecretKey:      "test-sk",
					ForcePathStyle: true,
					SpoolDir:       t.TempDir(),
				},
			})
			if err != nil {
				t.Fatalf("NewFromConfig(%s): %v", p.backend, err)
			}
			s3s := store.(*S3Store)
			if s3s.Provider() != p.provider {
				t.Fatalf("provider=%s want %s", s3s.Provider(), p.provider)
			}

			payload := bytes.Repeat([]byte("ARDUINO_CLOUD_BUILD_ENGINE_FW_"), 2048) // ~60 KB
			wantSHA := sha256Hex(payload)
			key, _ := FirmwareObjectKey(wantSHA, ".merged.bin")
			fullMockKey := "phase3a/" + key

			// 1. Put with wrong ExpectedSHA256 must fail closed BEFORE uploading
			if _, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
				ExpectedSHA256: strings.Repeat("1", 64),
			}); !errors.Is(err, ErrChecksumMismatch) {
				t.Fatalf("expected ErrChecksumMismatch on Put, got %v", err)
			}
			if _, err := store.Head(ctx, key); !errors.Is(err, ErrNotFound) {
				t.Fatalf("object should not exist after rejected Put, got %v", err)
			}

			// 2. Streaming Put -> Head -> Streaming Get
			putMeta, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
				ContentType:    "application/octet-stream",
				ExpectedSHA256: wantSHA,
				ExpectedSize:   int64(len(payload)),
				UserMeta:       map[string]string{"board": "esp32s3"},
			})
			if err != nil {
				t.Fatalf("Put failed: %v", err)
			}
			if putMeta.SHA256 != wantSHA || putMeta.Size != int64(len(payload)) {
				t.Fatalf("unexpected putMeta: %+v", putMeta)
			}

			publishKey := "artifacts/v3/11/publish-readback/firmware.bin"
			mock.setFault("phase3a/"+publishKey, faultBitFlipBody)
			if _, err := store.Put(ctx, publishKey, bytes.NewReader(payload), PutOptions{
				ExpectedSHA256: wantSHA,
				ExpectedSize:   int64(len(payload)),
			}); !errors.Is(err, ErrConflict) {
				t.Fatalf("expected read-back corruption to fail closed, got %v", err)
			}
			mock.setFault("phase3a/"+publishKey, faultNone)

			headMeta, err := store.Head(ctx, key)
			if err != nil || headMeta.SHA256 != wantSHA || headMeta.Size != int64(len(payload)) || headMeta.UserMeta["board"] != "esp32s3" {
				t.Fatalf("Head mismatch: meta=%+v err=%v", headMeta, err)
			}

			rc, getMeta, err := store.Get(ctx, key, GetOptions{ExpectedSHA256: wantSHA, ExpectedSize: int64(len(payload))})
			if err != nil {
				t.Fatalf("Get failed: %v", err)
			}
			downloaded, readErr := io.ReadAll(rc)
			_ = rc.Close()
			if readErr != nil || !rc.Verified() || rc.ComputedSHA256() != wantSHA || rc.BytesRead() != int64(len(payload)) {
				t.Fatalf("streaming verify failed: readErr=%v verified=%v sha=%s bytes=%d", readErr, rc.Verified(), rc.ComputedSHA256(), rc.BytesRead())
			}
			if getMeta.SHA256 != wantSHA || !bytes.Equal(downloaded, payload) {
				t.Fatal("downloaded bytes mismatch")
			}

			// 3. Idempotent retry + immutable conflict rejection
			if _, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{}); err != nil {
				t.Fatalf("idempotent Put retry failed: %v", err)
			}
			altered := append(append([]byte(nil), payload...), 0x42)
			if _, err := store.Put(ctx, key, bytes.NewReader(altered), PutOptions{}); !errors.Is(err, ErrConflict) {
				t.Fatalf("expected ErrConflict on differing content, got %v", err)
			}

			// 4. Wrong expected digest on Get
			if _, _, err := store.Get(ctx, key, GetOptions{ExpectedSHA256: strings.Repeat("e", 64)}); !errors.Is(err, ErrChecksumMismatch) {
				t.Fatalf("expected ErrChecksumMismatch on wrong Get digest, got %v", err)
			}

			// 5. Fault injection: bit-flip corruption -> ErrChecksumMismatch + cache invalidation
			//    AND Put with identical valid payload MUST NOT trust HEAD metadata alone (must return ErrConflict!).
			mock.setFault(fullMockKey, faultBitFlipBody)
			var buf bytes.Buffer
			invCorrupt := FetchVerifiedCacheArtifact(ctx, store, key, &buf, wantSHA, int64(len(payload)))
			if invCorrupt.Hit || !invCorrupt.Invalidated || invCorrupt.Reason != "checksum_mismatch" || !errors.Is(invCorrupt.Cause, ErrChecksumMismatch) {
				t.Fatalf("expected checksum_mismatch cache invalidation, got %+v", invCorrupt)
			}
			if _, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
				ExpectedSHA256: wantSHA,
				ExpectedSize:   int64(len(payload)),
			}); !errors.Is(err, ErrConflict) {
				t.Fatalf("expected ErrConflict when existing S3 body is bit-flipped despite matching HEAD metadata, got %v", err)
			}

			// 6. Fault injection: truncated Content-Length -> ErrTruncatedObject + Put ErrConflict
			mock.setFault(fullMockKey, faultTruncateContentLen)
			buf.Reset()
			invTruncCL := FetchVerifiedCacheArtifact(ctx, store, key, &buf, wantSHA, int64(len(payload)))
			if invTruncCL.Hit || !invTruncCL.Invalidated || invTruncCL.Reason != "truncated" || !errors.Is(invTruncCL.Cause, ErrTruncatedObject) {
				t.Fatalf("expected truncated (Content-Length) cache invalidation, got %+v", invTruncCL)
			}
			if _, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
				ExpectedSHA256: wantSHA,
				ExpectedSize:   int64(len(payload)),
			}); !errors.Is(err, ErrConflict) {
				t.Fatalf("expected ErrConflict when existing S3 body is truncated despite matching HEAD metadata, got %v", err)
			}

			// 7. Fault injection: mid-stream TCP abrupt drop -> ErrTruncatedObject
			mock.setFault(fullMockKey, faultHijackMidStream)
			buf.Reset()
			invHijack := FetchVerifiedCacheArtifact(ctx, store, key, &buf, wantSHA, int64(len(payload)))
			if invHijack.Hit || !invHijack.Invalidated || invHijack.Reason != "truncated" || !errors.Is(invHijack.Cause, ErrTruncatedObject) {
				t.Fatalf("expected truncated (mid-stream drop) cache invalidation, got %+v", invHijack)
			}

			// 8. Fault injection: chunked premature EOF -> ErrTruncatedObject
			mock.setFault(fullMockKey, faultChunkedShortEOF)
			buf.Reset()
			invChunk := FetchVerifiedCacheArtifact(ctx, store, key, &buf, wantSHA, int64(len(payload)))
			if invChunk.Hit || !invChunk.Invalidated || invChunk.Reason != "truncated" || !errors.Is(invChunk.Cause, ErrTruncatedObject) {
				t.Fatalf("expected truncated (chunked EOF) cache invalidation, got %+v", invChunk)
			}
			mock.setFault(fullMockKey, faultNone)

			// 9. Concurrent uploads over HTTP:
			// 9a. 24 identical concurrent PUTs (exercise 412/409 -> Head idempotent resolution!)
			mock.putDelay = 5 * time.Millisecond
			concSameKey := "artifacts/v3/11/conc-same/firmware.bin"
			var wg sync.WaitGroup
			sameErrs := make(chan error, 24)
			for i := 0; i < 24; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, err := store.Put(ctx, concSameKey, bytes.NewReader(payload), PutOptions{}); err != nil {
						sameErrs <- err
					}
				}()
			}
			wg.Wait()
			close(sameErrs)
			for e := range sameErrs {
				t.Fatalf("concurrent identical S3 Put failed: %v", e)
			}

			// 9b. 24 competing DIFFERENT concurrent PUTs (exact 1 winner, 23 ErrConflict!)
			concDiffKey := "artifacts/v3/22/conc-diff/firmware.bin"
			var winners int64
			var conflicts int64
			otherErrs := make(chan error, 24)
			for i := 0; i < 24; i++ {
				wg.Add(1)
				idx := i
				go func() {
					defer wg.Done()
					data := []byte(fmt.Sprintf("competing-firmware-payload-%s-%02d", p.name, idx))
					_, err := store.Put(ctx, concDiffKey, bytes.NewReader(data), PutOptions{})
					if err == nil {
						atomic.AddInt64(&winners, 1)
					} else if errors.Is(err, ErrConflict) {
						atomic.AddInt64(&conflicts, 1)
					} else {
						otherErrs <- err
					}
				}()
			}
			wg.Wait()
			close(otherErrs)
			for e := range otherErrs {
				t.Fatalf("unexpected competing S3 Put error: %v", e)
			}
			if winners != 1 || conflicts != 23 {
				t.Fatalf("expected 1 winner and 23 ErrConflict, got winners=%d conflicts=%d", winners, conflicts)
			}

			// Verify OSS specifically sent x-oss-forbid-overwrite: true
			if p.provider == ProviderOSS {
				mock.mu.RLock()
				saw := mock.sawOSSForbid
				mock.mu.RUnlock()
				if !saw {
					t.Fatal("expected OSS adapter to send X-Oss-Forbid-Overwrite: true")
				}
			}
		})
	}
}

func writeTestEnvFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestBoMV3CacheInvalidationWithObjectStore(t *testing.T) {
	// End-to-end integration test tying A1 (BoM v3 BuildHash) + A5 (Immutable Object Storage):
	// Editing a third-party .hpp changes BuildHash -> changes FirmwareObjectKey -> automatic cache miss ->
	// new firmware stored immutably without touching old artifact.
	ctx := context.Background()
	base := t.TempDir()
	writeTestEnvFile(t, base, "bin/arduino-cli", "cli-1.6.0")
	plat := "data/packages/arduino/hardware/avr/1.8.8"
	writeTestEnvFile(t, base, plat+"/boards.txt", "uno.name=Arduino Uno\n")
	writeTestEnvFile(t, base, plat+"/platform.txt", "name=AVR\n")
	writeTestEnvFile(t, base, plat+"/cores/arduino/Arduino.h", "#pragma once\n")
	writeTestEnvFile(t, base, plat+"/variants/standard/pins_arduino.h", "#define LED_BUILTIN 13\n")
	writeTestEnvFile(t, base, plat+"/libraries/Wire/library.properties", "name=Wire\nversion=1.0\n")
	writeTestEnvFile(t, base, plat+"/libraries/Wire/src/Wire.h", "#pragma once\n")
	writeTestEnvFile(t, base, "user/libraries/SensorLib/library.properties", "name=SensorLib\nversion=1.0.0\n")
	writeTestEnvFile(t, base, "user/libraries/SensorLib/src/SensorLib.hpp", "#define SENSOR_SCALE 1\n")
	writeTestEnvFile(t, base, "data/packages/arduino/tools/avr-gcc/7.3.0/bin/avr-g++", "g++")
	writeTestEnvFile(t, base, "data/packages/arduino/tools/avr-gcc/7.3.0/bin/avr-ld", "ld")
	writeTestEnvFile(t, base, "data/packages/arduino/tools/avr-gcc/7.3.0/bin/avr-objcopy", "objcopy")
	writeTestEnvFile(t, base, "precompiled-cores/cores/arduino_avr_uno_abc123/core.a", "core-a")

	spec, _ := boards.Lookup("arduino:avr:uno")
	in, _ := boards.ValidateAndNormalize("arduino:avr:uno", nil, "#include <SensorLib.hpp>\nvoid setup(){} void loop(){}", nil)
	opts := bom.CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}

	_, srv := newMockS3Server(t, ProviderMinIO, "acbe-cache", "ak", "sk", "us-east-1")
	store, err := NewMinIOStore(S3Config{
		Endpoint:    srv.URL,
		Bucket:      "acbe-cache",
		AccessKeyID: "ak",
		SecretKey:   "sk",
		SpoolDir:    t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewMinIOStore: %v", err)
	}

	// Build v1 -> store firmware under key(bm1.BuildHash)
	env1, err := bom.CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("collect v1: %v", err)
	}
	bm1, _ := bom.ComputeBuildManifest(env1, in)
	key1, _ := FirmwareObjectKey(bm1.BuildHash, ".hex")
	fwV1 := []byte(":10000000V1FIRMWARE\n:00000001FF\n")
	meta1, err := store.Put(ctx, key1, bytes.NewReader(fwV1), PutOptions{ContentType: "application/octet-stream"})
	if err != nil {
		t.Fatalf("Put v1: %v", err)
	}

	// Cache hit for v1 succeeds with full streaming SHA-256 verification
	var outBuf bytes.Buffer
	hit1 := FetchVerifiedCacheArtifact(ctx, store, key1, &outBuf, meta1.SHA256, meta1.Size)
	if !hit1.Hit || !bytes.Equal(outBuf.Bytes(), fwV1) {
		t.Fatalf("expected verified cache hit for v1, got %+v", hit1)
	}

	// Mutate ONLY SensorLib.hpp (library.properties unchanged) -> BoM v3 invalidates cache key!
	writeTestEnvFile(t, base, "user/libraries/SensorLib/src/SensorLib.hpp", "#define SENSOR_SCALE 2\n")
	env2, err := bom.CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("collect v2: %v", err)
	}
	bm2, _ := bom.ComputeBuildManifest(env2, in)
	key2, _ := FirmwareObjectKey(bm2.BuildHash, ".hex")
	if key1 == key2 {
		t.Fatal("expected distinct firmware object key after .hpp edit")
	}

	outBuf.Reset()
	miss2 := FetchVerifiedCacheArtifact(ctx, store, key2, &outBuf, "", 0)
	if miss2.Hit || miss2.Reason != "not_found" {
		t.Fatalf("expected cache miss (not_found) after .hpp invalidation, got %+v", miss2)
	}

	// Publish v2 firmware under key2; verify both v1 and v2 remain immutably verifiable
	fwV2 := []byte(":10000000V2FIRMWARE_UPDATED\n:00000001FF\n")
	meta2, err := store.Put(ctx, key2, bytes.NewReader(fwV2), PutOptions{})
	if err != nil {
		t.Fatalf("Put v2: %v", err)
	}
	outBuf.Reset()
	hit2 := FetchVerifiedCacheArtifact(ctx, store, key2, &outBuf, meta2.SHA256, meta2.Size)
	if !hit2.Hit || !bytes.Equal(outBuf.Bytes(), fwV2) {
		t.Fatalf("expected verified cache hit for v2, got %+v", hit2)
	}
	outBuf.Reset()
	hit1Again := FetchVerifiedCacheArtifact(ctx, store, key1, &outBuf, meta1.SHA256, meta1.Size)
	if !hit1Again.Hit || !bytes.Equal(outBuf.Bytes(), fwV1) {
		t.Fatalf("expected v1 artifact to remain immutably intact, got %+v", hit1Again)
	}
}

func TestLocalPutWithOrphanedMetadata(t *testing.T) {
	ctx := context.Background()
	const key = "artifacts/v3/aa/old/firmware.hex"
	for _, tc := range []struct {
		name, old string
		conflict  bool
	}{
		{"same", "new", false},
		{"wrong_digest", "old", true},
		{"wrong_length", "longer", true},
		{"broken_json", "old", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := NewLocalStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Put(ctx, key, strings.NewReader(tc.old), PutOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(store.objectPath(key)); err != nil {
				t.Fatal(err)
			}
			if tc.name == "broken_json" {
				if err := os.WriteFile(store.metaPath(key), []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			want := sha256Hex([]byte("new"))
			_, err = store.Put(ctx, key, strings.NewReader("new"), PutOptions{ExpectedSize: 3, ExpectedSHA256: want})
			if tc.conflict {
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("wanted conflict, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DownloadAndVerify(ctx, store, key, io.Discard, GetOptions{ExpectedSize: 3, ExpectedSHA256: want}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalStorePutIdempotentFastPathFailClosed(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := NewLocalStore(root)
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	payload := []byte(`{"schema_version":3,"hello":"world"}`)
	sha := sha256Hex(payload)
	key := "bom/v3/ab/" + sha + ".json"

	m1, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
		ContentType:    "application/json",
		ExpectedSHA256: sha,
		ExpectedSize:   int64(len(payload)),
	})
	if err != nil {
		t.Fatalf("initial Put failed: %v", err)
	}

	// Idempotent repeat with ExpectedSHA256 + ExpectedSize hits fast path and returns identical metadata.
	m2, err := store.Put(ctx, key, bytes.NewReader(payload), PutOptions{
		ContentType:    "application/json",
		ExpectedSHA256: sha,
		ExpectedSize:   int64(len(payload)),
	})
	if err != nil {
		t.Fatalf("idempotent fast-path Put failed: %v", err)
	}
	if m2.SHA256 != m1.SHA256 || m2.Size != m1.Size {
		t.Fatalf("meta mismatch: got %+v want %+v", m2, m1)
	}

	// Fast path MUST still reject truncated or mismatched caller readers fail-closed!
	if _, err := store.Put(ctx, key, bytes.NewReader(payload[:len(payload)-3]), PutOptions{
		ExpectedSHA256: sha,
		ExpectedSize:   int64(len(payload)),
	}); !errors.Is(err, ErrTruncatedObject) {
		t.Fatalf("expected ErrTruncatedObject on truncated reader, got %v", err)
	}
	wrongSameLen := bytes.Repeat([]byte("X"), len(payload))
	if _, err := store.Put(ctx, key, bytes.NewReader(wrongSameLen), PutOptions{
		ExpectedSHA256: sha,
		ExpectedSize:   int64(len(payload)),
	}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on wrong bytes, got %v", err)
	}

	// Different expected digest for same immutable key MUST still fail with ErrConflict!
	other := []byte(`{"schema_version":3,"hello":"other"}`)
	if _, err := store.Put(ctx, key, bytes.NewReader(other), PutOptions{
		ExpectedSHA256: sha256Hex(other),
		ExpectedSize:   int64(len(other)),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on differing content for same key, got %v", err)
	}
}
