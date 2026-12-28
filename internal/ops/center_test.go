package ops

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"golang.org/x/crypto/bcrypt"
)

func TestOpsCenterAuthAndCSRFGuards(t *testing.T) {
	const origin = "https://goodicc.shop"
	store := &portalTestStore{sessions: map[string]time.Time{}, status: "pending"}
	monitor := New(nil)
	monitor.repo = store
	// Attach a non-nil analytics.Store (nil pool) with a signing secret to verify auth/CSRF/cookie behavior
	monitor.SetAnalytics(analytics.NewStore(nil, []byte("ops-test-secret-key")))

	hash, err := bcrypt.GenerateFromPassword([]byte("strongpass"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(t.TempDir(), "ops.auth")
	if err := os.WriteFile(authFile, []byte(origin+" admin "+string(hash)), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := monitor.WithLogin(authFile)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unauthenticated access to API, Export, Assets MUST fail with 401/303
	for _, p := range []string{"/ops/api/overview", "/ops/api/bootstrap", "/ops/export/xlsx", "/ops/export/csv"} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9092"+p, nil)
		r.RemoteAddr = "127.0.0.1:4100"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s expected 401, got %d", p, w.Code)
		}
	}

	// 2. Login issues session cookie FIRST and admin_internal marker cookie SECOND
	loginReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9092/ops/login", strings.NewReader("username=admin&password=strongpass"))
	loginReq.RemoteAddr = "127.0.0.1:4100"
	loginReq.Header.Set("Origin", origin)
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, loginReq)
	if lw.Code != http.StatusSeeOther {
		t.Fatalf("login expected 303, got %d", lw.Code)
	}
	cookies := lw.Result().Cookies()
	if len(cookies) < 2 || cookies[0].Name != cookieName || cookies[1].Name != analytics.InternalMarkerCookieName {
		t.Fatalf("expected ops session + internal marker cookies, got %+v", cookies)
	}
	if !analytics.VerifyInternalMarker([]byte("ops-test-secret-key"), cookies[1].Value, time.Now()) {
		t.Fatalf("internal marker cookie failed HMAC verification")
	}

	// 3. Authenticated GET /ops/ serves Product Operations Center HTML with strict zero-CDN CSP
	homeReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9092/ops/", nil)
	homeReq.RemoteAddr = "127.0.0.1:4100"
	homeReq.AddCookie(cookies[0])
	hw := httptest.NewRecorder()
	h.ServeHTTP(hw, homeReq)
	if hw.Code != http.StatusOK || !strings.Contains(hw.Body.String(), "产品运营中心") {
		t.Fatalf("expected ops center HTML, got %d", hw.Code)
	}
	if csp := hw.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("missing strict zero-CDN CSP: %q", csp)
	}

	// 4. Cross-origin POST to /ops/api/internal-marker MUST be blocked with 403 CSRF defense
	badPost := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9092/ops/api/internal-marker", strings.NewReader(`{"enable":false}`))
	badPost.RemoteAddr = "127.0.0.1:4100"
	badPost.Header.Set("Origin", "https://evil.example")
	badPost.AddCookie(cookies[0])
	bw := httptest.NewRecorder()
	h.ServeHTTP(bw, badPost)
	if bw.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST expected 403, got %d", bw.Code)
	}

	// 5. Same-origin POST to /ops/api/internal-marker succeeds
	okPost := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9092/ops/api/internal-marker", strings.NewReader(`{"enable":false}`))
	okPost.RemoteAddr = "127.0.0.1:4100"
	okPost.Header.Set("Origin", origin)
	okPost.Header.Set("Sec-Fetch-Site", "same-origin")
	okPost.AddCookie(cookies[0])
	ow := httptest.NewRecorder()
	h.ServeHTTP(ow, okPost)
	if ow.Code != http.StatusOK || !strings.Contains(ow.Body.String(), `"internal_marker_active":false`) {
		t.Fatalf("same-origin internal-marker toggle failed: %d %s", ow.Code, ow.Body.String())
	}

	// 6. Same-origin POST to /ops/api/traffic-token mints a verifiable ai_test token + browser URL
	tokPost := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9092/ops/api/traffic-token", strings.NewReader(`{"traffic_class":"ai_test","hours":24}`))
	tokPost.RemoteAddr = "127.0.0.1:4100"
	tokPost.Header.Set("Origin", origin)
	tokPost.Header.Set("Sec-Fetch-Site", "same-origin")
	tokPost.AddCookie(cookies[0])
	tw := httptest.NewRecorder()
	h.ServeHTTP(tw, tokPost)
	if tw.Code != http.StatusOK || !strings.Contains(tw.Body.String(), `"traffic_class":"ai_test"`) || !strings.Contains(tw.Body.String(), "/v1/ai-session?token=t1.ai_test.") {
		t.Fatalf("traffic-token issuance failed: %d %s", tw.Code, tw.Body.String())
	}
}
