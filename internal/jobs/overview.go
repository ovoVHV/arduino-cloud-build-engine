package jobs

import "context"

// Snapshot contains aggregates only. Never select source, logs, owner IDs or tokens.
type Snapshot struct {
	Queue, Running, ActiveOwners, Total, Success, Failures, Cancelled, Hits, Split, Eligible int
	Queue95, End95                                                                           float64
	Boards                                                                                   []BoardCount
}
type BoardCount struct {
	Board, Core                 string
	Total, Success, Hits, Split int
	P95                         float64
}

func (p *PostgresRepository) Overview(ctx context.Context) (Snapshot, error) {
	var s Snapshot
	err := p.pool.QueryRow(ctx, `SELECT
 count(*) filter(where status='queued'),count(*) filter(where status='running'),
 count(distinct nullif(owner_id,'')) filter(where created_at>=now()-interval '10 min'),
 count(*) filter(where created_at>=now()-interval '24h'),
 count(*) filter(where status='succeeded' and created_at>=now()-interval '24h'),
 count(*) filter(where status='failed'),count(*) filter(where status='cancelled'),
 count(*) filter(where cache_hit),count(*) filter(where link_mode='split-link' and not cache_hit and status='succeeded'),
 count(*) filter(where arch_pool in ('esp32_riscv','esp32_xtensa') and not cache_hit and not standard_link and status='succeeded'),
 coalesce(percentile_cont(.95) within group(order by extract(epoch from started_at-created_at)) filter(where status='succeeded'),0),
 coalesce(percentile_cont(.95) within group(order by extract(epoch from finished_at-created_at)) filter(where status='succeeded'),0)
 FROM build_jobs WHERE created_at>=now()-interval '24h' OR status IN ('queued','running')`).Scan(&s.Queue, &s.Running, &s.ActiveOwners, &s.Total, &s.Success, &s.Failures, &s.Cancelled, &s.Hits, &s.Split, &s.Eligible, &s.Queue95, &s.End95)
	if err != nil {
		return s, err
	}
	rows, err := p.pool.Query(ctx, `SELECT base_fqbn,coalesce(nullif(core_version,''),'AVR'),count(*),
 count(*) filter(where status='succeeded'),count(*) filter(where cache_hit),count(*) filter(where link_mode='split-link'),
 coalesce(percentile_cont(.95) within group(order by extract(epoch from finished_at-created_at)) filter(where status='succeeded'),0)
 FROM build_jobs WHERE created_at>=now()-interval '24h' GROUP BY 1,2 ORDER BY 3 DESC,1,2 LIMIT 32`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var b BoardCount
		if err := rows.Scan(&b.Board, &b.Core, &b.Total, &b.Success, &b.Hits, &b.Split, &b.P95); err != nil {
			return s, err
		}
		s.Boards = append(s.Boards, b)
	}
	return s, rows.Err()
}
