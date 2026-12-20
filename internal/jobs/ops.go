package jobs

import (
	"context"
	"time"
)

// Store only a digest. Logout revokes a single browser across Worker restarts.
func (p *PostgresRepository) StartOpsSession(ctx context.Context, key []byte, until time.Time) error {
	_, err := p.pool.Exec(ctx, `WITH expired AS (DELETE FROM ops_sessions WHERE expires_at <= now())
 INSERT INTO ops_sessions(token_digest,expires_at) VALUES ($1,$2)`, key, until)
	return err
}

func (p *PostgresRepository) OpsSessionActive(ctx context.Context, key []byte) (bool, error) {
	var ok bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ops_sessions WHERE token_digest=$1 AND expires_at>now())`, key).Scan(&ok)
	return ok, err
}

func (p *PostgresRepository) EndOpsSession(ctx context.Context, key []byte) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM ops_sessions WHERE token_digest=$1`, key)
	return err
}

type RequestCounts struct{ Total, Pending, Reviewing, Supported, Declined int }

func (p *PostgresRepository) RequestCounts(ctx context.Context) (RequestCounts, error) {
	var c RequestCounts
	err := p.pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE status='pending'),
 count(*) FILTER (WHERE status='reviewing'),count(*) FILTER (WHERE status='supported'),
 count(*) FILTER (WHERE status='declined') FROM library_requests`).Scan(&c.Total, &c.Pending, &c.Reviewing, &c.Supported, &c.Declined)
	return c, err
}

// Keep contact details on the authenticated request page. Never fetch IP or owner.
func (p *PostgresRepository) OpsRequests(ctx context.Context, status, search string, offset int) ([]LibraryRequest, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,library_name,board_fqbn,core_version,repo_url,notes,contact,status,created_at
 FROM library_requests WHERE ($1='' OR status=$1)
 AND ($2='' OR strpos(lower(library_name||' '||board_fqbn),lower($2))>0)
 ORDER BY id DESC LIMIT 21 OFFSET $3`, status, search, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LibraryRequest
	for rows.Next() {
		var item LibraryRequest
		if err := rows.Scan(&item.ID, &item.LibraryName, &item.BoardFQBN, &item.CoreVersion, &item.RepoURL, &item.Notes, &item.Contact, &item.Status, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *PostgresRepository) UpdateRequestStatus(ctx context.Context, id int64, previous, next string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE library_requests SET status=$3 WHERE id=$1 AND status=$2`, id, previous, next)
	return tag.RowsAffected() == 1, err
}

type BuildFailure struct {
	ID, Board, Core, Header, Category, Advice string
	CreatedAt                                 time.Time
	CompileMS                                 int64
}

func (p *PostgresRepository) OpsFailures(ctx context.Context, days int) ([]BuildFailure, error) {
	// Limit log extraction to the newest failures. Only emit known categories
	// and short header names to the dashboard, never lines of user code.
	rows, err := p.pool.Query(ctx, `SELECT job_id,base_fqbn,core_version,created_at,compile_ms,
 coalesce(substring(log_tail from 'fatal error: ([[:alnum:]_+./-]{1,120}): No such file or directory'),''),
 CASE
 WHEN error_message ~* 'lease|out of memory|no space left|sandbox|artifact|upload failed|worker lost|worker stopped'
 THEN 'runtime'
 WHEN error_message ~* 'timeout|deadline exceeded|timed out' THEN 'timeout'
 WHEN log_tail ~ 'undefined reference|ld returned [0-9]+ exit status' THEN 'link'
 WHEN log_tail ~ ': (fatal )?error:' THEN 'compile'
 ELSE 'unknown' END
 FROM (SELECT job_id,base_fqbn,core_version,created_at,compile_ms,log_tail,error_message FROM build_jobs
 WHERE status='failed' AND created_at>=now()-make_interval(days=>$1)
 ORDER BY created_at DESC,job_id LIMIT 100) recent`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BuildFailure
	for rows.Next() {
		var f BuildFailure
		if err := rows.Scan(&f.ID, &f.Board, &f.Core, &f.CreatedAt, &f.CompileMS, &f.Header, &f.Category); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
