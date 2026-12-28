package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

	// 5. /v1/ai-session rejects invalid or wrong-class tokens, sets HttpOnly cookie on valid ai_test token, and clears on ?clear=1
	badAI := httptest.NewRecorder()
	srv.ServeHTTP(badAI, httptest.NewRequest(http.MethodGet, "/v1/ai-session?token=forged", nil))
	if badAI.Code != http.StatusUnauthorized {
		t.Fatalf("forged /v1/ai-session token expected 401, got %d", badAI.Code)
	}

	autoTok := analytics.SignTrafficToken([]byte("test-secret-key"), analytics.TrafficAutomatedTest, time.Now().Add(time.Hour))
	wrongClassAI := httptest.NewRecorder()
	srv.ServeHTTP(wrongClassAI, httptest.NewRequest(http.MethodGet, "/v1/ai-session?token="+autoTok, nil))
	if wrongClassAI.Code != http.StatusUnauthorized {
		t.Fatalf("automated_test token on /v1/ai-session expected 401, got %d", wrongClassAI.Code)
	}

	aiTok := analytics.SignTrafficToken([]byte("test-secret-key"), analytics.TrafficAITest, time.Now().Add(time.Hour))
	okAI := httptest.NewRecorder()
	srv.ServeHTTP(okAI, httptest.NewRequest(http.MethodGet, "/v1/ai-session?token="+aiTok, nil))
	if okAI.Code != http.StatusSeeOther || okAI.Header().Get("Location") != "/" {
		t.Fatalf("valid /v1/ai-session expected 303 -> /, got %d loc=%q", okAI.Code, okAI.Header().Get("Location"))
	}
	var gotAICookie bool
	for _, c := range okAI.Result().Cookies() {
		if c.Name == analytics.AITestCookieName && c.HttpOnly && c.Value == aiTok {
			gotAICookie = true
		}
	}
	if !gotAICookie {
		t.Fatalf("expected HttpOnly %s cookie to be set", analytics.AITestCookieName)
	}

	clearAI := httptest.NewRecorder()
	srv.ServeHTTP(clearAI, httptest.NewRequest(http.MethodGet, "/v1/ai-session?clear=1", nil))
	if clearAI.Code != http.StatusSeeOther {
		t.Fatalf("clear /v1/ai-session expected 303, got %d", clearAI.Code)
	}

	// 6. Returning user whose cookie was cleared/freshly minted on GET / MUST restore client_vid from localStorage
	restoredVid := "vid_oldreturninguser123456"
	restoreBody := `{"client_vid":"` + restoredVid + `","session_id":"ses_ret_000000000001","events":[{"event_id":"ev_ret_000000000001","event_name":"page_view"}]}`
	restoreReq := httptest.NewRequest(http.MethodPost, "/v1/telemetry", strings.NewReader(restoreBody))
	restoreReq.Header.Set("Content-Type", "application/json")
	restoreReq.AddCookie(&http.Cookie{Name: analytics.VisitorCookieName, Value: "vid_tempfreshcookie999999"})
	restoreReq.AddCookie(&http.Cookie{Name: visitorFreshCookieName, Value: "1"})
	rw := httptest.NewRecorder()
	srv.ServeHTTP(rw, restoreReq)
	if rw.Code != http.StatusNoContent {
		t.Fatalf("restore telemetry expected 204, got %d: %s", rw.Code, rw.Body.String())
	}
	if got := rw.Header().Get("X-ACBE-Vid"); got != restoredVid {
		t.Fatalf("expected restored X-ACBE-Vid=%q, got %q", restoredVid, got)
	}
	var gotRestoredCookie bool
	for _, c := range rw.Result().Cookies() {
		if c.Name == analytics.VisitorCookieName && c.Value == restoredVid {
			gotRestoredCookie = true
		}
	}
	if !gotRestoredCookie {
		t.Fatalf("expected %s cookie to be restored to %q", analytics.VisitorCookieName, restoredVid)
	}
}
