package jobs

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestLivePostgresSurveyDedup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, livePGDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	key := NewLeaseToken()
	defer func() {
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM studio_survey WHERE respondent_key=$1`, key)
	}()
	a := SurveyAnswer{Rating: 5, Device: "电脑", OS: "Windows", Boards: "需要", BoardModel: key, Blocks: "还不确定", Simulation: "不需要"}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := repo.SubmitSurvey(ctx, key, a); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	duplicate := a
	duplicate.Rating = 1
	if err := repo.SubmitSurvey(ctx, key, duplicate); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.SurveyAnswered(ctx, key); err != nil || !ok {
		t.Fatal("lost survey", err)
	}
	answers, err := repo.RecentSurvey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, row := range answers {
		if row.BoardModel == key {
			count++
			if row.Rating != 5 || row.CreatedAt.IsZero() {
				t.Error("response overwritten or missing timestamp")
			}
		}
	}
	if count != 1 {
		t.Fatalf("got %d answers, want 1", count)
	}
}
