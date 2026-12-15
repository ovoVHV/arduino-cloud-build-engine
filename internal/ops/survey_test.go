package ops

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

type surveyOverview struct{ fakeOverview }

func (surveyOverview) RecentSurvey(context.Context) ([]jobs.SurveyAnswer, error) {
	return []jobs.SurveyAnswer{
		{Rating: 5, Device: "电脑", OS: "Linux", MainUse: "教学", Boards: "需要", BoardModel: "Uno R4", Blocks: "不需要", Simulation: "还不确定", Suggestion: "<script>alert(1)</script>"},
		{Rating: 2, Device: "手机", OS: "鸿蒙", Boards: "还不确定", Blocks: "不需要", Simulation: "需要"},
	}, nil
}

func TestSurveyDashboard(t *testing.T) {
	m := New(nil)
	m.repo = surveyOverview{}
	r := httptest.NewRequest("GET", "http://127.0.0.1:9092/", nil)
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "<script>") {
		t.Fatal("invalid overview")
	}
	for _, s := range []string{"3.50 / 5", "50.0%", "Uno R4", "鸿蒙 1", "教学 1", "&lt;script&gt;"} {
		if !strings.Contains(body, s) {
			t.Errorf("missing %q", s)
		}
	}
}
