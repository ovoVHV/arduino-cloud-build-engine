package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestTelemetryEndpointHardeningAndNonBlockingCompile(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Analytics store with nil pool simulates disabled/unavailable analytics persistence.
	// Neither /v1/telemetry nor /v1/jobs may block or error!
	anStore := analytics.NewStore(nil, []byte("test-secret-key"))
	defer anStore.Close()

	srv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		Analytics:     anStore,
		SessionSecret: "test-secret-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. Valid telemetry batch -> 204 No Content & sets acbe_vid cookie
	payload := `{"session_id":"ses_test_000000000001","utm_source":"xianyu","events":[{"event_id":"ev_0000000000000001","event_name":"page_view"},{"event_id":"ev_0000000000000002","event_name":"editor_open"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/telemetry", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w.Code, w.Body.String())
	}
	var gotVid bool
	for _, c := range w.Result().Cookies() {
		if c.Name == analytics.VisitorCookieName && len(c.Value) >= 16 {
			gotVid = true
		}
	}
	if !gotVid {
		t.Fatalf("expected %s cookie to be issued", analytics.VisitorCookieName)
	}

	// 2. Oversized telemetry payload (>16KB) -> 413 Request Entity Too Large
	big := `{"events":[{"event_name":"page_view","meta":{"template":"` + strings.Repeat("a", 20000) + `"}}]}`
	bigReq := httptest.NewRequest(http.MethodPost, "/v1/telemetry", strings.NewReader(big))
	bw := httptest.NewRecorder()
	srv.ServeHTTP(bw, bigReq)
	if bw.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized telemetry expected 413, got %d", bw.Code)
	}

	// 3. Unknown JSON fields rejected -> 400 Bad Request
	badReq := httptest.NewRequest(http.MethodPost, "/v1/telemetry", strings.NewReader(`{"raw_source_code":"void setup(){}"}`))
	badW := httptest.NewRecorder()
	srv.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("unknown field expected 400, got %d", badW.Code)
	}

	// 4. Normal job submit MUST succeed 202 even when analytics DB pool is unavailable!
	jobBody := `{"fqbn":"arduino:avr:uno","code":"void setup(){}\nvoid loop(){}"}`
	jReq := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewBufferString(jobBody))
	jReq.Header.Set("Content-Type", "application/json")
	jw := httptest.NewRecorder()
	srv.ServeHTTP(jw, jReq)
	if jw.Code != http.StatusAccepted {
		t.Fatalf("job submit must not be blocked by analytics outage, got %d: %s", jw.Code, jw.Body.String())
	}
}
