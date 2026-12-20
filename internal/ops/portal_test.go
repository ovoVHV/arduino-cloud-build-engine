package ops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"golang.org/x/crypto/bcrypt"
)

type portalTestStore struct {
	fakeOverview
	sessions map[string]time.Time
	status   string
}

func (s *portalTestStore) StartOpsSession(_ context.Context, k []byte, t time.Time) error {
	s.sessions[string(k)] = t
	return nil
}
func (s *portalTestStore) OpsSessionActive(_ context.Context, k []byte) (bool, error) {
	return s.sessions[string(k)].After(time.Now()), nil
}
func (s *portalTestStore) EndOpsSession(_ context.Context, k []byte) error {
	delete(s.sessions, string(k))
	return nil
}
func (s *portalTestStore) RequestCounts(context.Context) (jobs.RequestCounts, error) {
	return jobs.RequestCounts{Total: 1}, nil
}
func (s *portalTestStore) OpsRequests(context.Context, string, string, int) ([]jobs.LibraryRequest, error) {
	return []jobs.LibraryRequest{{ID: 42, LibraryName: "LCD", Notes: "<script>evil</script>", Status: s.status, Contact: "private.contact", ClientIP: "192.0.2.4", OwnerID: "private.owner"}}, nil
}
func (s *portalTestStore) UpdateRequestStatus(_ context.Context, id int64, from, to string) (bool, error) {
	if id != 42 || s.status != from {
		return false, nil
	}
	s.status = to
	return true, nil
}
func (s *portalTestStore) OpsFailures(context.Context, int) ([]jobs.BuildFailure, error) {
	return []jobs.BuildFailure{{ID: "job_test", Board: "esp32:esp32:esp32c3", Header: "esp_camera.h"}}, nil
}

func TestPortalLoginAndRequests(t *testing.T) {
	const origin = "https://studio.test"
	store := &portalTestStore{sessions: map[string]time.Time{}, status: "pending"}
	monitor := New(nil)
	monitor.repo = store
	hash, err := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "login")
	if err = os.WriteFile(path, []byte(origin+" demo "+string(hash)), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := monitor.WithLogin(path)
	if err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	call := func(code int, path, body, src string) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "http://127.0.0.1:9092"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:4000"
		if src != "" {
			r.Header.Set("Origin", src)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s expected %d got %d", path, code, w.Code)
		}
		return w
	}
	for _, p := range []string{"/ops/", "/ops/requests", "/ops/failures", "/ops/survey"} {
		w := call(303, p, "", "")
		if strings.Contains(w.Body.String(), "private") {
			t.Fatal("data leaked")
		}
	}
	w := call(200, "/ops/login", "", "")
	if !strings.Contains(w.Body.String(), `autocomplete="current-password"`) {
		t.Fatal("no password autocomplete")
	}
	login := "username=demo&password=fixture&remember=yes&next=" + url.QueryEscape("https://elsewhere.test")
	call(403, "/ops/login", login, "https://elsewhere.test")
	call(401, "/ops/login", "username=demo&password=wrong", origin)
	w = call(303, "/ops/login", login, origin)
	if w.Header().Get("Location") != "/ops/" {
		t.Fatal("external redirect")
	}
	cookie = w.Result().Cookies()[0]
	if cookie.MaxAge != 30*86400 || !cookie.HttpOnly || !cookie.Secure || cookie.Path != "/ops/" || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("invalid cookie")
	}
	// Sessions survive an application restart and stop working on logout.
	h, err = monitor.WithLogin(path)
	if err != nil {
		t.Fatal(err)
	}
	w = call(200, "/ops/requests", "", "")
	for _, bad := range []string{"private.owner", "192.0.2.4", "<script>"} {
		if strings.Contains(w.Body.String(), bad) {
			t.Fatal("unsafe request output")
		}
	}
	if !strings.Contains(w.Body.String(), "private.contact") || !strings.Contains(w.Body.String(), "esp_camera.h") {
		t.Fatal("missing detail")
	}
	w = call(200, "/ops/failures", "", "")
	if !strings.Contains(w.Body.String(), "板卡不兼容") {
		t.Fatal("missing diagnosis")
	}
	edit := "id=42&previous=pending&new_status=reviewing"
	call(403, "/ops/requests", edit, "")
	call(400, "/ops/requests", edit+"bad", origin)
	call(303, "/ops/requests", edit, origin)
	if store.status != "reviewing" {
		t.Fatal("update failed")
	}
	w = call(303, "/ops/requests", edit, origin)
	if !strings.Contains(w.Header().Get("Location"), "conflict") {
		t.Fatal("stale write")
	}
	call(405, "/ops/logout", "", "")
	call(303, "/ops/logout", "logout=1", origin)
	call(303, "/ops/requests", "", "")
	cookie = call(303, "/ops/login", "username=demo&password=fixture", origin).Result().Cookies()[0]
	if cookie.MaxAge != 0 {
		t.Fatal("remember enabled without selection")
	}
	for k := range store.sessions {
		store.sessions[k] = time.Now().Add(-time.Hour)
	}
	call(303, "/ops/", "", "")
	h, err = monitor.WithLogin(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		call(401, "/ops/login", "password=bad", origin)
	}
	call(429, "/ops/login", login, origin)
}
