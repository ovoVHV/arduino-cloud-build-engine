package ops

import (
	"context"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeOverview struct{}

func (fakeOverview) Overview(context.Context) (jobs.Snapshot, error) {
	return jobs.Snapshot{Total: 3, ActiveOwners: 1}, nil
}
func TestPrivateBoundedEscaped(t *testing.T) {
	m := New(nil)
	m.repo = fakeOverview{}
	for i := 0; i < 700; i++ {
		m.Record(Trace{ID: "job_12345678private", Options: "<script>alert(1)</script>", Compile: 1, Status: "ok"})
	}
	view, e := m.snapshot(context.Background())
	if e != nil || view.N != 512 || len(view.Recent) != 32 {
		t.Fatal("unbounded or missing window")
	}
	for _, c := range []struct {
		host, peer, origin string
		status             int
	}{
		{"127.0.0.1:9092", "127.0.0.1:45", "", 200},
		{"example.test:9092", "127.0.0.1:45", "", 404},
		{"127.0.0.1:9092", "192.0.2.3:80", "", 404},
		{"127.0.0.1:9092", "127.0.0.1:45", "https://example.test", 404},
	} {
		req := httptest.NewRequest("GET", "http://"+c.host+"/", nil)
		req.RemoteAddr = c.peer
		req.Header.Set("Origin", c.origin)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		if w.Code != c.status || strings.Contains(w.Body.String(), "<script>") || strings.Contains(w.Body.String(), "private") {
			t.Fatal("unexpected response", w.Code)
		}
	}
}
