package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type surveyRepo struct {
	*jobs.MemoryRepository
	fail bool
	last jobs.SurveyAnswer
}

func (r *surveyRepo) SubmitSurvey(ctx context.Context, key string, a jobs.SurveyAnswer) error {
	if r.fail {
		return errors.New("test storage unavailable")
	}
	r.last = a
	return r.MemoryRepository.SubmitSurvey(ctx, key, a)
}

func TestSurveyPrivateAndRetryable(t *testing.T) {
	repo := &surveyRepo{MemoryRepository: jobs.NewMemoryRepository()}
	broker := queue.NewMemoryBroker(16)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewServer(Config{Repo: repo, Broker: broker, Storage: store})
	if err != nil {
		t.Fatal(err)
	}
	call := func(code int, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/v1/survey", strings.NewReader(body))
		if body != "text" {
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("status %d, body %s", w.Code, w.Body.String())
		}
		if code != 200 && strings.Contains(w.Header().Get("Set-Cookie"), surveyCookie) {
			t.Fatal("failure marked as complete")
		}
		return w
	}
	status := func(answered bool, cookies ...*http.Cookie) {
		t.Helper()
		w := call(200, "", cookies...)
		want := `{"answered":false}`
		if answered {
			want = `{"answered":true}`
		}
		if strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("unexpected public response: %s", w.Body)
		}
	}
	guest := call(200, "").Result().Cookies()
	if len(guest) != 1 || guest[0].Name != sessionCookieName {
		t.Fatal("missing guest session")
	}
	const valid = `{"rating":4,"device":"手机","os":"鸿蒙","boards":"不需要","board_model":"discard","blocks":"需要","simulation":"还不确定","suggestion":"  体验反馈  "}`
	call(415, "text", guest...)
	call(413, strings.Repeat("a", 8193), guest...)
	for _, body := range []string{"{}", valid + "{}", strings.Replace(valid, "4", "6", 1), strings.Replace(valid, "鸿蒙", "unknown", 1),
		strings.Replace(valid, "体验反馈", strings.Repeat("字", 501), 1), strings.Replace(valid, "suggestion", "source_code", 1)} {
		call(400, body, guest...)
	}
	repo.fail = true
	call(503, valid, guest...)
	status(false, guest...)
	repo.fail = false
	w := call(200, valid, guest...)
	if repo.last.BoardModel != "" || repo.last.Suggestion != "体验反馈" {
		t.Fatal("invalid optional fields")
	}
	done := w.Result().Cookies()
	if len(done) != 1 || done[0].Name != surveyCookie || !done[0].HttpOnly || done[0].Path != "/v1/survey" {
		t.Fatal("missing completion cookie")
	}
	status(true, guest...)
	status(true, done...)
	status(false)
}
