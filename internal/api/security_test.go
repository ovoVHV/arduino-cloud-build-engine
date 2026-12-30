package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func newTestCookieClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

func TestIdempotencyCannotBypassQueueBackpressureAndDetectsPayloadConflict(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		MaxQueueDepth: 2,
		SessionSecret: "test-session-secret-0123456789abcdef",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	client := newTestCookieClient(t)
	submit := func(key, code string) (*http.Response, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
			strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"`+code+`"}`))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/jobs: %v", err)
		}
		var doc map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		_ = resp.Body.Close()
		return resp, doc
	}

	// Fill queue to MaxQueueDepth=2.
	r1, d1 := submit("k1", "void setup(){} void loop(){delay(1);}")
	if r1.StatusCode != http.StatusAccepted {
		t.Fatalf("job1 status=%d body=%v", r1.StatusCode, d1)
	}
	r2, d2 := submit("k2", "void setup(){} void loop(){delay(2);}")
	if r2.StatusCode != http.StatusAccepted {
		t.Fatalf("job2 status=%d body=%v", r2.StatusCode, d2)
	}

	// 1. Fresh Idempotency-Key MUST NOT bypass MaxQueueDepth -> 429 Too Many Requests!
	rBypass, dBypass := submit("brand-new-key-3", "void setup(){} void loop(){delay(3);}")
	if rBypass.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when queue full even with fresh Idempotency-Key, got %d (%v)", rBypass.StatusCode, dBypass)
	}

	// 2. Genuine retry of existing Idempotency-Key with IDENTICAL payload still succeeds (deduplicated=true).
	rRetry, dRetry := submit("k1", "void setup(){} void loop(){delay(1);}")
	if rRetry.StatusCode != http.StatusAccepted || dRetry["job_id"] != d1["job_id"] || dRetry["deduplicated"] != true {
		t.Fatalf("expected idempotent retry of k1 to return job1, got status=%d body=%v", rRetry.StatusCode, dRetry)
	}

	// 3. Reusing existing Idempotency-Key with DIFFERENT payload MUST return 409 Conflict!
	rConflict, dConflict := submit("k1", "void setup(){} void loop(){delay(999);}")
	if rConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on idempotency payload mismatch, got %d (%v)", rConflict.StatusCode, dConflict)
	}
}

func TestSessionOwnershipIsolationAndScopedIdempotency(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:          metadataOnlyRepo{repo},
		Broker:        broker,
		Storage:       store,
		SessionSecret: "test-session-secret-0123456789abcdef",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	clientA := newTestCookieClient(t)
	clientB := newTestCookieClient(t)

	reqA, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(10);}"}`))
	reqA.Header.Set("Content-Type", "application/json")
	reqA.Header.Set("Idempotency-Key", "shared-key-01")
	respA, err := clientA.Do(reqA)
	if err != nil || respA.StatusCode != http.StatusAccepted {
		t.Fatalf("clientA submit failed: status=%v err=%v", respA.StatusCode, err)
	}
	var docA struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(respA.Body).Decode(&docA)
	_ = respA.Body.Close()

	// Client A can view its own job.
	getA, _ := clientA.Get(ts.URL + "/v1/jobs/" + docA.JobID)
	_ = getA.Body.Close()
	if getA.StatusCode != http.StatusOK {
		t.Fatalf("owner GET failed: %d", getA.StatusCode)
	}

	// Client B (different session) CANNOT read, stream SSE, download, or cancel Client A's job!
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/jobs/" + docA.JobID},
		{http.MethodGet, "/v1/jobs/" + docA.JobID + "/events"},
		{http.MethodGet, "/v1/jobs/" + docA.JobID + "/firmware"},
		{http.MethodPost, "/v1/jobs/" + docA.JobID + "/cancel"},
	} {
		req, _ := http.NewRequest(tc.method, ts.URL+tc.path, nil)
		resp, err := clientB.Do(req)
		if err != nil {
			t.Fatalf("clientB %s %s: %v", tc.method, tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-session %s %s expected 404, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Client B using the SAME Idempotency-Key gets its OWN separate job (no cross-user leak!).
	reqB, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(99);}"}`))
	reqB.Header.Set("Content-Type", "application/json")
	reqB.Header.Set("Idempotency-Key", "shared-key-01")
	respB, err := clientB.Do(reqB)
	if err != nil || respB.StatusCode != http.StatusAccepted {
		t.Fatalf("clientB submit failed: status=%v err=%v", respB.StatusCode, err)
	}
	var docB struct {
		JobID        string `json:"job_id"`
		Deduplicated bool   `json:"deduplicated"`
	}
	_ = json.NewDecoder(respB.Body).Decode(&docB)
	_ = respB.Body.Close()
	if docB.JobID == docA.JobID || docB.Deduplicated {
		t.Fatalf("expected isolated job for clientB, got %+v (clientA=%s)", docB, docA.JobID)
	}
}

func TestAPIKeyTenantIsolationRequireAuthAndQuotas(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:                   repo,
		Broker:                 broker,
		Storage:                store,
		APIKeys:                ParseAPIKeys("schoolA:key-a,schoolB:key-b,ops:key-admin:admin"),
		RequireAuth:            true,
		RateLimitPerOwnerRPM:   60,
		RateLimitPerOwnerBurst: 2,
		MaxActivePerTenant:     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Unauthenticated request -> 401
	respNoAuth, _ := http.Post(ts.URL+"/v1/jobs", "application/json",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`))
	_ = respNoAuth.Body.Close()
	if respNoAuth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without API key, got %d", respNoAuth.StatusCode)
	}

	// Wrong API key -> 401
	reqBadKey, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`))
	reqBadKey.Header.Set("Authorization", "Bearer wrong-secret")
	respBadKey, _ := http.DefaultClient.Do(reqBadKey)
	_ = respBadKey.Body.Close()
	if respBadKey.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad API key, got %d", respBadKey.StatusCode)
	}

	// schoolA submits 1st job -> 202
	reqA1, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(1);}"}`))
	reqA1.Header.Set("Authorization", "Bearer key-a")
	respA1, _ := http.DefaultClient.Do(reqA1)
	var dA1 struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(respA1.Body).Decode(&dA1)
	_ = respA1.Body.Close()
	if respA1.StatusCode != http.StatusAccepted {
		t.Fatalf("schoolA job1 expected 202, got %d", respA1.StatusCode)
	}

	// schoolA 2nd active job exceeds MaxActivePerTenant=1 -> 429
	reqA2, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(2);}"}`))
	reqA2.Header.Set("X-API-Key", "key-a")
	respA2, _ := http.DefaultClient.Do(reqA2)
	_ = respA2.Body.Close()
	if respA2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when tenant exceeds MaxActivePerTenant=1, got %d", respA2.StatusCode)
	}

	// schoolB cannot view schoolA's job -> 404
	reqBGet, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/jobs/"+dA1.JobID, nil)
	reqBGet.Header.Set("X-API-Key", "key-b")
	respBGet, _ := http.DefaultClient.Do(reqBGet)
	_ = respBGet.Body.Close()
	if respBGet.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant GET, got %d", respBGet.StatusCode)
	}

	// admin CAN view schoolA's job -> 200
	reqAdm, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/jobs/"+dA1.JobID, nil)
	reqAdm.Header.Set("Authorization", "Bearer key-admin")
	respAdm, _ := http.DefaultClient.Do(reqAdm)
	_ = respAdm.Body.Close()
	if respAdm.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin GET, got %d", respAdm.StatusCode)
	}

	// schoolA cancels job1 -> rate limiter burst=2 exhausted after 3rd submit -> 429!
	reqCancel, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs/"+dA1.JobID+"/cancel", nil)
	reqCancel.Header.Set("X-API-Key", "key-a")
	respCancel, _ := http.DefaultClient.Do(reqCancel)
	_ = respCancel.Body.Close()
	if respCancel.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 cancelling own job, got %d", respCancel.StatusCode)
	}
	reqA3, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(3);}"}`))
	reqA3.Header.Set("X-API-Key", "key-a")
	respA3, _ := http.DefaultClient.Do(reqA3)
	_ = respA3.Body.Close()
	if respA3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after exhausting per-owner rate limit burst, got %d", respA3.StatusCode)
	}
}

func TestStrictRequireAuthRejectsExistingGuestCookieWithSameSecret(t *testing.T) {
	const sharedSecret = "persistent-session-secret-0123456789abcdef"
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(16)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Mint a valid guest session cookie while RequireAuth=false.
	guestSrv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		SessionSecret: sharedSecret,
		RequireAuth:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	wMint := httptest.NewRecorder()
	guestSrv.ServeHTTP(wMint, httptest.NewRequest(http.MethodGet, "/v1/boards", nil))
	var guestCookie *http.Cookie
	for _, c := range wMint.Result().Cookies() {
		if c.Name == sessionCookieName {
			guestCookie = c
		}
	}
	if guestCookie == nil {
		t.Fatal("expected acbe_sid cookie to be issued in guest mode")
	}

	// 2. Switch to RequireAuth=true keeping the EXACT SAME SessionSecret.
	//    The existing signed guest cookie MUST be rejected with 401 on all protected routes!
	strictSrv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		SessionSecret: sharedSecret,
		APIKeys:       ParseAPIKeys("tenant1:secret-t1"),
		RequireAuth:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/jobs", `{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`},
		{http.MethodGet, "/v1/jobs/job_any", ""},
		{http.MethodGet, "/v1/jobs/job_any/events", ""},
		{http.MethodGet, "/v1/jobs/job_any/firmware", ""},
		{http.MethodPost, "/v1/jobs/job_any/cancel", ""},
		{http.MethodGet, "/v1/bom/" + strings.Repeat("a", 64), ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(guestCookie)
		w := httptest.NewRecorder()
		strictSrv.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("strict mode %s %s with valid guest cookie expected 401, got %d (%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestStrictRequireAuthCoversAllAPIEndpointsButLeavesHealthPublic(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:        repo,
		Broker:      broker,
		Storage:     store,
		RequireAuth: true,
		APIKeys:     ParseAPIKeys("tenant:key"),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/v1/survey", "/v1/boards", "/v1/libraries", "/v1/jobs", "/v1/bom/" + strings.Repeat("a", 64), "/metrics"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated GET %s: status=%d, want 401", path, w.Code)
		}
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Errorf("public GET %s: status=%d, want 200", path, w.Code)
		}
	}

	for _, path := range []string{"/v1/boards", "/v1/libraries", "/metrics"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-API-Key", "key")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("authenticated GET %s: status=%d, want 200", path, w.Code)
		}
	}
}

func TestHardAdmissionRequiresAtomicRepositoryCapability(t *testing.T) {
	repo := &failingStatsRepo{Repository: jobs.NewMemoryRepository()}
	broker := queue.NewMemoryBroker(1)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(Config{Repo: repo, Broker: broker, Storage: store}); err == nil {
		t.Fatal("expected default hard queue cap to reject repository without AdmissionStore")
	}
	if _, err := NewServer(Config{
		Repo: repo, Broker: broker, Storage: store, MaxQueueDepth: -1,
	}); err != nil {
		t.Fatalf("disabled admission caps should allow a legacy repository: %v", err)
	}
}

func TestOwnerlessLegacyJobsAreAdminOnly(t *testing.T) {
	ctx := context.Background()
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(16)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a pre-migration legacy row with empty owner_id.
	_, _, err = repo.CreateJob(ctx, &jobs.Job{
		JobID:       "job_legacy_unowned",
		OwnerID:     "",
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		SessionSecret: "test-secret-0123456789abcdef0123",
		APIKeys:       ParseAPIKeys("schoolA:key-a,ops:key-admin:admin"),
		RequireAuth:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Guest browser session -> 404 on every job endpoint.
	guest := newTestCookieClient(t)
	_, _ = guest.Get(ts.URL + "/v1/boards")
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/jobs/job_legacy_unowned"},
		{http.MethodGet, "/v1/jobs/job_legacy_unowned/events"},
		{http.MethodGet, "/v1/jobs/job_legacy_unowned/firmware"},
		{http.MethodPost, "/v1/jobs/job_legacy_unowned/cancel"},
	} {
		req, _ := http.NewRequest(tc.method, ts.URL+tc.path, nil)
		resp, err := guest.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("guest %s %s on ownerless job expected 404, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Non-admin tenant API key -> 404.
	reqTenant, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/jobs/job_legacy_unowned", nil)
	reqTenant.Header.Set("X-API-Key", "key-a")
	respTenant, _ := http.DefaultClient.Do(reqTenant)
	_ = respTenant.Body.Close()
	if respTenant.StatusCode != http.StatusNotFound {
		t.Fatalf("non-admin tenant on ownerless job expected 404, got %d", respTenant.StatusCode)
	}

	// Admin API key -> 200 OK.
	reqAdmin, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/jobs/job_legacy_unowned", nil)
	reqAdmin.Header.Set("Authorization", "Bearer key-admin")
	respAdmin, _ := http.DefaultClient.Do(reqAdmin)
	_ = respAdmin.Body.Close()
	if respAdmin.StatusCode != http.StatusOK {
		t.Fatalf("admin on ownerless job expected 200, got %d", respAdmin.StatusCode)
	}
}

func TestHttpOnlyCookieNotEchoedAndServerEnforcesExpiry(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(16)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	srv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		SessionSecret: "expiry-secret-0123456789abcdef0123",
		SessionTTL:    1 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.nowFunc = func() time.Time { return now }

	// 1. Submit job -> must set HttpOnly acbe_sid cookie and MUST NOT echo X-ACBE-Session header!
	wSub := httptest.NewRecorder()
	reqSub := httptest.NewRequest(http.MethodPost, "/v1/jobs",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`))
	reqSub.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(wSub, reqSub)
	if wSub.Code != http.StatusAccepted {
		t.Fatalf("submit failed: %d %s", wSub.Code, wSub.Body.String())
	}
	if echoed := wSub.Header().Get("X-ACBE-Session"); echoed != "" {
		t.Fatalf("session credential must NEVER be echoed in X-ACBE-Session response header, got %q", echoed)
	}
	var sessCookie *http.Cookie
	for _, c := range wSub.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly {
		t.Fatalf("expected HttpOnly acbe_sid cookie, got %+v", sessCookie)
	}
	var subDoc struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(wSub.Body.Bytes(), &subDoc)

	// 2. Passing the cookie token via X-ACBE-Session header alone MUST NOT grant access.
	wHdr := httptest.NewRecorder()
	reqHdr := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+subDoc.JobID, nil)
	reqHdr.Header.Set("X-ACBE-Session", sessCookie.Value)
	srv.ServeHTTP(wHdr, reqHdr)
	if wHdr.Code != http.StatusNotFound {
		t.Fatalf("header-only session token must be ignored (expected 404), got %d", wHdr.Code)
	}

	// 3. Before expiry, cookie grants access (200).
	wBefore := httptest.NewRecorder()
	reqBefore := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+subDoc.JobID, nil)
	reqBefore.AddCookie(sessCookie)
	srv.ServeHTTP(wBefore, reqBefore)
	if wBefore.Code != http.StatusOK {
		t.Fatalf("expected 200 before session expiry, got %d", wBefore.Code)
	}

	// 4. Advance server clock past SessionTTL -> server MUST reject expired cookie (404)!
	now = now.Add(61 * time.Minute)
	wAfter := httptest.NewRecorder()
	reqAfter := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+subDoc.JobID, nil)
	reqAfter.AddCookie(sessCookie)
	srv.ServeHTTP(wAfter, reqAfter)
	if wAfter.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after server-side session expiry, got %d", wAfter.Code)
	}
}

type failingStatsRepo struct {
	jobs.Repository
	err error
}

type failingAdmissionRepo struct {
	jobs.Repository
	err error
}

func (f *failingAdmissionRepo) CreateJobWithLimits(context.Context, *jobs.Job, jobs.CreateLimits) (*jobs.Job, bool, error) {
	return nil, false, f.err
}

func (f *failingStatsRepo) QueueStats(ctx context.Context) (map[boards.ArchPool]jobs.PoolQueueStats, error) {
	return nil, f.err
}
func (f *failingStatsRepo) QueuePosition(ctx context.Context, jobID string) (int, error) {
	return 0, f.err
}

func TestAtomicHardAdmissionUnderConcurrentBurstAndFailClosedOnRepoError(t *testing.T) {
	// Part A: 20 concurrent submissions from ONE session under MaxActivePerOwner=3 -> EXACTLY 3 accepted, 17 get 429!
	t.Run("atomic_per_owner_cap", func(t *testing.T) {
		repo := jobs.NewMemoryRepository()
		broker := queue.NewMemoryBroker(64)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{
			Repo:              repo,
			Broker:            broker,
			Storage:           store,
			MaxActivePerOwner: 3,
			MaxQueueDepth:     100,
			SessionSecret:     "burst-secret-0123456789abcdef0123",
		})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv)
		defer ts.Close()

		// Prime one shared guest session cookie.
		client := newTestCookieClient(t)
		_, _ = client.Get(ts.URL + "/v1/boards")

		const N = 20
		start := make(chan struct{})
		codes := make([]int, N)
		var wg sync.WaitGroup
		wg.Add(N)
		for i := 0; i < N; i++ {
			idx := i
			go func() {
				defer wg.Done()
				<-start
				body := fmt.Sprintf(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(%d);}"}`, idx+1)
				resp, err := client.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(body))
				if err != nil {
					t.Errorf("req %d: %v", idx, err)
					return
				}
				codes[idx] = resp.StatusCode
				_ = resp.Body.Close()
			}()
		}
		close(start)
		wg.Wait()

		accepted, limited := 0, 0
		for _, c := range codes {
			switch c {
			case http.StatusAccepted:
				accepted++
			case http.StatusTooManyRequests:
				limited++
			default:
				t.Fatalf("unexpected status code %d in burst", c)
			}
		}
		if accepted != 3 || limited != N-3 {
			t.Fatalf("hard per-owner cap violated: accepted=%d limited=%d (want 3 / %d)", accepted, limited, N-3)
		}
	})

	// Part B: 20 concurrent submissions from 20 DISTINCT sessions under MaxQueueDepth=2 -> EXACTLY 2 accepted, 18 get 429!
	t.Run("atomic_global_queue_cap", func(t *testing.T) {
		repo := jobs.NewMemoryRepository()
		broker := queue.NewMemoryBroker(64)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{
			Repo:              repo,
			Broker:            broker,
			Storage:           store,
			MaxActivePerOwner: 10,
			MaxQueueDepth:     2,
			SessionSecret:     "qcap-secret-0123456789abcdef0123",
		})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv)
		defer ts.Close()

		const N = 20
		start := make(chan struct{})
		codes := make([]int, N)
		var wg sync.WaitGroup
		wg.Add(N)
		for i := 0; i < N; i++ {
			idx := i
			c := newTestCookieClient(t)
			go func() {
				defer wg.Done()
				<-start
				body := fmt.Sprintf(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){delay(%d);}"}`, idx+1)
				req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", fmt.Sprintf("fresh-k-%d", idx))
				resp, err := c.Do(req)
				if err != nil {
					t.Errorf("req %d: %v", idx, err)
					return
				}
				codes[idx] = resp.StatusCode
				_ = resp.Body.Close()
			}()
		}
		close(start)
		wg.Wait()

		accepted, limited := 0, 0
		for _, c := range codes {
			switch c {
			case http.StatusAccepted:
				accepted++
			case http.StatusTooManyRequests:
				limited++
			default:
				t.Fatalf("unexpected status code %d in queue burst", c)
			}
		}
		if accepted != 2 || limited != N-2 {
			t.Fatalf("hard global queue cap violated: accepted=%d limited=%d (want 2 / %d)", accepted, limited, N-2)
		}
	})

	// Part C: Fail closed when the atomic admission operation fails.
	t.Run("fail_closed_on_admission_error", func(t *testing.T) {
		baseRepo := jobs.NewMemoryRepository()
		repo := &failingAdmissionRepo{Repository: baseRepo, err: errors.New("postgres read timeout")}
		broker := queue.NewMemoryBroker(8)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{
			Repo:          repo,
			Broker:        broker,
			Storage:       store,
			MaxQueueDepth: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/jobs",
			strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`))
		req.Header.Set("Content-Type", "application/json")
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
			t.Fatalf("expected 503 + Retry-After when stats query fails, got status=%d retry=%q body=%s",
				w.Code, w.Header().Get("Retry-After"), w.Body.String())
		}
	})
}
