package jobs

import (
	"context"
	"errors"
	"time"
)

type SurveyAnswer struct {
	Rating     int       `json:"rating"`
	Device     string    `json:"device"`
	OS         string    `json:"os"`
	MainUse    string    `json:"main_use"`
	Boards     string    `json:"boards"`
	BoardModel string    `json:"board_model"`
	Blocks     string    `json:"blocks"`
	Simulation string    `json:"simulation"`
	Suggestion string    `json:"suggestion"`
	CreatedAt  time.Time `json:"-"`
}

type SurveyStore interface {
	SurveyAnswered(context.Context, string) (bool, error)
	SubmitSurvey(context.Context, string, SurveyAnswer) error
}

func (p *PostgresRepository) SurveyAnswered(ctx context.Context, key string) (bool, error) {
	var found bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM studio_survey WHERE respondent_key=$1)`, key).Scan(&found)
	return found, err
}

// A retried POST or a second tab must never overwrite the first submission.
func (p *PostgresRepository) SubmitSurvey(ctx context.Context, key string, a SurveyAnswer) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO studio_survey
 (respondent_key,rating,device,os_name,main_use,boards,board_model,blocks,simulation,suggestion)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT (respondent_key) DO NOTHING`,
		key, a.Rating, a.Device, a.OS, a.MainUse, a.Boards, a.BoardModel, a.Blocks, a.Simulation, a.Suggestion)
	return err
}

// The private dashboard reads a bounded sample without any deduplication keys.
func (p *PostgresRepository) RecentSurvey(ctx context.Context) ([]SurveyAnswer, error) {
	rows, err := p.pool.Query(ctx, `SELECT rating, device, os_name, main_use, boards, board_model, blocks, simulation, suggestion, created_at
 FROM studio_survey ORDER BY id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SurveyAnswer
	for rows.Next() {
		var a SurveyAnswer
		if err := rows.Scan(&a.Rating, &a.Device, &a.OS, &a.MainUse, &a.Boards, &a.BoardModel, &a.Blocks, &a.Simulation, &a.Suggestion, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (m *MemoryRepository) SurveyAnswered(ctx context.Context, key string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, found := m.surveys[key]
	return found, ctx.Err()
}

func (m *MemoryRepository) SubmitSurvey(ctx context.Context, key string, a SurveyAnswer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.surveys == nil {
		m.surveys = make(map[string]SurveyAnswer)
	}
	if _, done := m.surveys[key]; done {
		return nil
	}
	if len(m.surveys) >= 4096 {
		return errors.New("survey memory store full")
	}
	a.CreatedAt = time.Now().UTC()
	m.surveys[key] = a
	return nil
}
