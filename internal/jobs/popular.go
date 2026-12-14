package jobs

import "context"

type PopularOptions struct {
	Board   string
	Options map[string]string
}

// Only aggregate options are returned. Exclude default settings, forced full
// links and one-off activity. Limit work to a bounded recent sample.
func (p *PostgresRepository) PopularOptions(ctx context.Context, version string) ([]PopularOptions, error) {
	rows, err := p.pool.Query(ctx, `WITH recent AS (
 SELECT base_fqbn,board_options,owner_id FROM build_jobs
 WHERE status='succeeded' AND core_version=$1 AND created_at>now()-interval '7 days'
 AND NOT standard_link AND owner_id<>'' AND board_options<>'{}'::jsonb
 ORDER BY created_at DESC LIMIT 512)
 SELECT base_fqbn,board_options FROM recent GROUP BY 1,2
 HAVING COUNT(*)>=3 AND COUNT(DISTINCT owner_id)>=2
 ORDER BY COUNT(*) DESC,1,2 LIMIT 24`, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PopularOptions
	for rows.Next() {
		var item PopularOptions
		if err := rows.Scan(&item.Board, &item.Options); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
