package ops

import (
	"context"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

type surveyReader interface {
	RecentSurvey(context.Context) ([]jobs.SurveyAnswer, error)
}
type surveyFeature struct {
	Label          string
	Yes, No, Maybe int
}
type surveyNote struct{ At, Board, Text string }
type surveyReport struct {
	Count                  int
	Average                float64
	Devices, Systems, Uses map[string]int
	Rating                 [5]int
	Features               [3]surveyFeature
	Notes                  []surveyNote
}

func summarizeSurvey(answers []jobs.SurveyAnswer) *surveyReport {
	r := &surveyReport{Devices: map[string]int{}, Systems: map[string]int{}, Uses: map[string]int{}}
	r.Features[0].Label = "新增或定制板卡"
	r.Features[1].Label = "图形化积木编程"
	r.Features[2].Label = "在线仿真"
	for _, a := range answers {
		if a.Rating < 1 || a.Rating > 5 {
			continue
		}
		r.Count++
		r.Average += float64(a.Rating)
		r.Rating[a.Rating-1]++
		r.Devices[a.Device]++
		r.Systems[a.OS]++
		if a.MainUse != "" {
			r.Uses[a.MainUse]++
		}
		for i, choice := range []string{a.Boards, a.Blocks, a.Simulation} {
			switch choice {
			case "需要":
				r.Features[i].Yes++
			case "不需要":
				r.Features[i].No++
			case "还不确定":
				r.Features[i].Maybe++
			}
		}
		if len(r.Notes) < 12 && (a.BoardModel != "" || a.Suggestion != "") {
			at := a.CreatedAt.UTC().Add(8 * time.Hour).Format("01-02 15:04")
			r.Notes = append(r.Notes, surveyNote{at, a.BoardModel, a.Suggestion})
		}
	}
	if r.Count > 0 {
		r.Average /= float64(r.Count)
	}
	return r
}
