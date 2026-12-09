package api

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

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
		Repo:          repo,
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
