package analytics

import (
	"context"
	"time"
)

type GrowthDailyPoint struct {
	Day            string `json:"day"`
	Label          string `json:"label"`
	DAU            int64  `json:"dau"`
	NewUsers       int64  `json:"new_users"`
	ReturningUsers int64  `json:"returning_users"`
	ActiveBuilders int64  `json:"active_builders"`
	Sessions       int64  `json:"sessions"`
}

// CohortRow holds exact D1/D7/D30 retention by first_seen_day.
// Any rate whose observation window hasn't closed yet MUST stay nil (never 0.0!).
type CohortRow struct {
	CohortDay  string   `json:"cohort_day"`
	CohortSize int64    `json:"cohort_size"`
	D1Users    int64    `json:"d1_users"`
	D1Pct      *float64 `json:"d1_pct"`
	D1Mature   bool     `json:"d1_mature"`
	D7Users    int64    `json:"d7_users"`
	D7Pct      *float64 `json:"d7_pct"`
	D7Mature   bool     `json:"d7_mature"`
	D30Users   int64    `json:"d30_users"`
	D30Pct     *float64 `json:"d30_pct"`
	D30Mature  bool     `json:"d30_mature"`
}

type BucketRow struct {
	Bucket string  `json:"bucket"`
	Users  int64   `json:"users"`
	Pct    float64 `json:"pct"`
}

type ChurnPoint struct {
	Day             string   `json:"day"`
	Label           string   `json:"label"`
	BaseActiveUsers int64    `json:"base_active_users"`
	ChurnedUsers    int64    `json:"churned_users"`
	ChurnRatePct    *float64 `json:"churn_rate_pct"`
}

type GrowthResponse struct {
	Range       DateRange `json:"range"`
	TrafficMode string    `json:"traffic_mode"`
	Disclaimer  string    `json:"disclaimer"`

	// Exact deduplicated active user counts (never summed from daily UV!)
	DAU          int64   `json:"dau"`
	WAU          int64   `json:"wau"`
	MAU          int64   `json:"mau"`
	Stickiness   float64 `json:"stickiness_pct"` // DAU/MAU * 100

	// Clear distinction among Visitor / Session / Active User / Build User
	RangeVisitors    int64 `json:"range_visitors"`
	RangeSessions    int64 `json:"range_sessions"`
	RangeActiveUsers int64 `json:"range_active_users"` // interacted with editor / board / compile
	RangeBuildUsers  int64 `json:"range_build_users"`

	FrequentUsers int64 `json:"frequent_users"` // active >= frequent_user_min_days in range
	HeavyUsers    int64 `json:"heavy_users"`    // >= heavy_user_min_builds in range
	MaxStreakDays int64 `json:"max_streak_days"`

	// Session duration summary (seconds)
	AvgSessionSec float64     `json:"avg_session_sec"`
	P50SessionSec float64     `json:"p50_session_sec"`
	P90SessionSec float64     `json:"p90_session_sec"`
	DurationDist  []BucketRow `json:"duration_distribution"`

	// Overall mature-only retention rates (nil if no cohort has reached maturity!)
	D1RetentionPct  *float64 `json:"d1_retention_pct"`
	D7RetentionPct  *float64 `json:"d7_retention_pct"`
	D30RetentionPct *float64 `json:"d30_retention_pct"`

	DailyGrowth   []GrowthDailyPoint `json:"daily_growth"`
	Cohorts       []CohortRow        `json:"cohorts"`
	FrequencyDist []BucketRow        `json:"frequency_distribution"`
	StreakDist    []BucketRow        `json:"streak_distribution"`
	ChurnTrend    []ChurnPoint       `json:"churn_trend"`
}

func (s *Store) QueryGrowth(ctx context.Context, dr DateRange, tf TrafficFilterMode) (GrowthResponse, error) {
	now := time.Now()
	todayBJ := BJDayStart(now)
	endDayTime, err := time.ParseInLocation("2006-01-02", dr.EndDay, BJLocation)
	if err != nil {
		endDayTime = todayBJ
	}
	classes := tf.Classes()

	resp := GrowthResponse{
		Range:       dr,
		TrafficMode: string(tf),
		Disclaimer:  "严格区分匿名访客标识（acbe_vid）、访问会话（session）、交互活跃访客与编译访客；匿名标识不等同于自然人数。尚未到达次日/7日/30日观察期的留存队列标记为「未满期(—)」，绝不展示为 0%。",
		DailyGrowth:   []GrowthDailyPoint{},
		Cohorts:       []CohortRow{},
		FrequencyDist: []BucketRow{},
		DurationDist:  []BucketRow{},
		StreakDist:    []BucketRow{},
		ChurnTrend:    []ChurnPoint{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// Read configurable frequent/heavy thresholds
	freqMinDays, heavyMinBuilds := 3, 15
	_ = s.pool.QueryRow(ctx, `SELECT frequent_user_min_days, heavy_user_min_builds FROM ops_commercial_config WHERE id = 1`).Scan(&freqMinDays, &heavyMinBuilds)
	if freqMinDays < 2 {
		freqMinDays = 2
	}
	if heavyMinBuilds < 3 {
		heavyMinBuilds = 3
	}

	// 1. Exact DAU (endDay), WAU (endDay-6..endDay), MAU (endDay-29..endDay) via DISTINCT visitor_id
	wauStart := endDayTime.AddDate(0, 0, -6).Format("2006-01-02")
	mauStart := endDayTime.AddDate(0, 0, -29).Format("2006-01-02")
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(DISTINCT visitor_id) FILTER (WHERE bj_day = $1::date)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE bj_day BETWEEN $2::date AND $1::date)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE bj_day BETWEEN $3::date AND $1::date)::bigint
		FROM analytics_visitor_days
		WHERE bj_day BETWEEN $3::date AND $1::date
		  AND traffic_class = ANY($4)
	`, dr.EndDay, wauStart, mauStart, classes).Scan(&resp.DAU, &resp.WAU, &resp.MAU)
	resp.Stickiness = safePct(resp.DAU, resp.MAU)

	// 2. Distinction: visitors vs sessions vs active_users vs build_users in range
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(DISTINCT visitor_id)::bigint,
			COALESCE(SUM(sessions), 0)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE opened_editor OR edited_code OR selected_board OR builds > 0)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE builds > 0)::bigint
		FROM analytics_visitor_days
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(&resp.RangeVisitors, &resp.RangeSessions, &resp.RangeActiveUsers, &resp.RangeBuildUsers)

	// 3. Frequent users, heavy users & build frequency distribution
	if rows, err := s.pool.Query(ctx, `
		WITH per_user AS (
			SELECT visitor_id,
			       COUNT(DISTINCT bj_day)::int AS active_days,
			       COALESCE(SUM(builds), 0)::int AS total_builds
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date
			  AND traffic_class = ANY($3)
			GROUP BY visitor_id
		)
		SELECT
			COUNT(*) FILTER (WHERE active_days >= $4)::bigint,
			COUNT(*) FILTER (WHERE total_builds >= $5)::bigint,
			COUNT(*) FILTER (WHERE total_builds = 0)::bigint,
			COUNT(*) FILTER (WHERE total_builds = 1)::bigint,
			COUNT(*) FILTER (WHERE total_builds BETWEEN 2 AND 3)::bigint,
			COUNT(*) FILTER (WHERE total_builds BETWEEN 4 AND 10)::bigint,
			COUNT(*) FILTER (WHERE total_builds BETWEEN 11 AND 30)::bigint,
			COUNT(*) FILTER (WHERE total_builds >= 31)::bigint
		FROM per_user
	`, dr.StartDay, dr.EndDay, classes, freqMinDays, heavyMinBuilds); err == nil {
		defer rows.Close()
		if rows.Next() {
			var b0, b1, b23, b410, b1130, b31 int64
			if rows.Scan(&resp.FrequentUsers, &resp.HeavyUsers, &b0, &b1, &b23, &b410, &b1130, &b31) == nil {
				tot := b0 + b1 + b23 + b410 + b1130 + b31
				resp.FrequencyDist = []BucketRow{
					{Bucket: "仅浏览 (0次编译)", Users: b0, Pct: safePct(b0, tot)},
					{Bucket: "轻度 (1次编译)", Users: b1, Pct: safePct(b1, tot)},
					{Bucket: "体验 (2-3次)", Users: b23, Pct: safePct(b23, tot)},
					{Bucket: "常规 (4-10次)", Users: b410, Pct: safePct(b410, tot)},
					{Bucket: "高频 (11-30次)", Users: b1130, Pct: safePct(b1130, tot)},
					{Bucket: "重度 (31次以上)", Users: b31, Pct: safePct(b31, tot)},
				}
			}
		}
	}

	// 4. Session duration distribution (from analytics_sessions)
	if rows, err := s.pool.Query(ctx, `
		SELECT
			COALESCE(AVG(duration_sec), 0)::float8,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY duration_sec), 0)::float8,
			COALESCE(percentile_cont(0.90) WITHIN GROUP (ORDER BY duration_sec), 0)::float8,
			COUNT(*) FILTER (WHERE duration_sec < 30)::bigint,
			COUNT(*) FILTER (WHERE duration_sec >= 30 AND duration_sec < 120)::bigint,
			COUNT(*) FILTER (WHERE duration_sec >= 120 AND duration_sec < 600)::bigint,
			COUNT(*) FILTER (WHERE duration_sec >= 600 AND duration_sec < 1800)::bigint,
			COUNT(*) FILTER (WHERE duration_sec >= 1800)::bigint
		FROM analytics_sessions
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		if rows.Next() {
			var s0, s1, s2, s3, s4 int64
			if rows.Scan(&resp.AvgSessionSec, &resp.P50SessionSec, &resp.P90SessionSec, &s0, &s1, &s2, &s3, &s4) == nil {
				resp.AvgSessionSec = round1(resp.AvgSessionSec)
				resp.P50SessionSec = round1(resp.P50SessionSec)
				resp.P90SessionSec = round1(resp.P90SessionSec)
				tot := s0 + s1 + s2 + s3 + s4
				resp.DurationDist = []BucketRow{
					{Bucket: "< 30秒", Users: s0, Pct: safePct(s0, tot)},
					{Bucket: "30秒 - 2分钟", Users: s1, Pct: safePct(s1, tot)},
					{Bucket: "2 - 10分钟", Users: s2, Pct: safePct(s2, tot)},
					{Bucket: "10 - 30分钟", Users: s3, Pct: safePct(s3, tot)},
					{Bucket: "30分钟以上", Users: s4, Pct: safePct(s4, tot)},
				}
			}
		}
	}

	// 5. Streak distribution across visitors active in range
	if rows, err := s.pool.Query(ctx, `
		WITH vis AS (
			SELECT DISTINCT v.visitor_id, v.max_streak_days
			FROM analytics_visitor_days vd
			JOIN analytics_visitors v ON v.visitor_id = vd.visitor_id
			WHERE vd.bj_day BETWEEN $1::date AND $2::date AND vd.traffic_class = ANY($3)
		)
		SELECT
			COALESCE(MAX(max_streak_days), 0)::bigint,
			COUNT(*) FILTER (WHERE max_streak_days <= 1)::bigint,
			COUNT(*) FILTER (WHERE max_streak_days BETWEEN 2 AND 3)::bigint,
			COUNT(*) FILTER (WHERE max_streak_days BETWEEN 4 AND 7)::bigint,
			COUNT(*) FILTER (WHERE max_streak_days BETWEEN 8 AND 14)::bigint,
			COUNT(*) FILTER (WHERE max_streak_days >= 15)::bigint
		FROM vis
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		if rows.Next() {
			var k1, k2, k3, k4, k5 int64
			if rows.Scan(&resp.MaxStreakDays, &k1, &k2, &k3, &k4, &k5) == nil {
				tot := k1 + k2 + k3 + k4 + k5
				resp.StreakDist = []BucketRow{
					{Bucket: "单日 (1天)", Users: k1, Pct: safePct(k1, tot)},
					{Bucket: "连续 2-3天", Users: k2, Pct: safePct(k2, tot)},
					{Bucket: "连续 4-7天", Users: k3, Pct: safePct(k3, tot)},
					{Bucket: "连续 8-14天", Users: k4, Pct: safePct(k4, tot)},
					{Bucket: "连续 15天+", Users: k5, Pct: safePct(k5, tot)},
				}
			}
		}
	}

	// 6. Daily new vs returning trend
	if rows, err := s.pool.Query(ctx, `
		WITH days AS (
			SELECT generate_series($1::date, $2::date, interval '1 day')::date AS d
		),
		agg AS (
			SELECT vd.bj_day AS d,
			       COUNT(DISTINCT vd.visitor_id)::bigint AS dau,
			       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE v.first_seen_day = vd.bj_day)::bigint AS new_u,
			       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE v.first_seen_day < vd.bj_day)::bigint AS ret_u,
			       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE vd.builds > 0)::bigint AS bld_u,
			       COALESCE(SUM(vd.sessions), 0)::bigint AS sess
			FROM analytics_visitor_days vd
			LEFT JOIN analytics_visitors v ON v.visitor_id = vd.visitor_id
			WHERE vd.bj_day BETWEEN $1::date AND $2::date AND vd.traffic_class = ANY($3)
			GROUP BY vd.bj_day
		)
		SELECT to_char(days.d, 'YYYY-MM-DD'), to_char(days.d, 'MM-DD'),
		       COALESCE(a.dau, 0), COALESCE(a.new_u, 0), COALESCE(a.ret_u, 0),
		       COALESCE(a.bld_u, 0), COALESCE(a.sess, 0)
		FROM days
		LEFT JOIN agg a ON a.d = days.d
		ORDER BY days.d ASC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pt GrowthDailyPoint
			if rows.Scan(&pt.Day, &pt.Label, &pt.DAU, &pt.NewUsers, &pt.ReturningUsers, &pt.ActiveBuilders, &pt.Sessions) == nil {
				resp.DailyGrowth = append(resp.DailyGrowth, pt)
			}
		}
	}

	// 7. Cohort Retention Matrix by first_seen_day (STRICTLY respecting maturity dates!)
	// Never display 0% for an immature D1/D7/D30 cell!
	var d1Num, d1Den, d7Num, d7Den, d30Num, d30Den int64
	if rows, err := s.pool.Query(ctx, `
		WITH cohort_visitors AS (
			SELECT visitor_id, first_seen_day
			FROM analytics_visitors
			WHERE first_seen_day BETWEEN $1::date AND $2::date
			  AND traffic_class = ANY($3)
		)
		SELECT
			to_char(c.first_seen_day, 'YYYY-MM-DD') AS cday,
			COUNT(DISTINCT c.visitor_id)::bigint AS cohort_size,
			COUNT(DISTINCT CASE WHEN d1.visitor_id IS NOT NULL THEN c.visitor_id END)::bigint AS d1_u,
			COUNT(DISTINCT CASE WHEN d7.visitor_id IS NOT NULL THEN c.visitor_id END)::bigint AS d7_u,
			COUNT(DISTINCT CASE WHEN d30.visitor_id IS NOT NULL THEN c.visitor_id END)::bigint AS d30_u
		FROM cohort_visitors c
		LEFT JOIN analytics_visitor_days d1
			ON d1.visitor_id = c.visitor_id AND d1.bj_day = c.first_seen_day + 1 AND d1.traffic_class = ANY($3)
		LEFT JOIN analytics_visitor_days d7
			ON d7.visitor_id = c.visitor_id AND d7.bj_day = c.first_seen_day + 7 AND d7.traffic_class = ANY($3)
		LEFT JOIN analytics_visitor_days d30
			ON d30.visitor_id = c.visitor_id AND d30.bj_day = c.first_seen_day + 30 AND d30.traffic_class = ANY($3)
		GROUP BY c.first_seen_day
		ORDER BY c.first_seen_day DESC
		LIMIT 35
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var row CohortRow
			if rows.Scan(&row.CohortDay, &row.CohortSize, &row.D1Users, &row.D7Users, &row.D30Users) == nil {
				cTime, err := time.ParseInLocation("2006-01-02", row.CohortDay, BJLocation)
				if err == nil {
					// A cohort on day C is mature for +N day retention ONLY when C + N days <= todayBJ
					if !cTime.AddDate(0, 0, 1).After(todayBJ) {
						row.D1Mature = true
						p := safePct(row.D1Users, row.CohortSize)
						row.D1Pct = &p
						d1Num += row.D1Users
						d1Den += row.CohortSize
					}
					if !cTime.AddDate(0, 0, 7).After(todayBJ) {
						row.D7Mature = true
						p := safePct(row.D7Users, row.CohortSize)
						row.D7Pct = &p
						d7Num += row.D7Users
						d7Den += row.CohortSize
					}
					if !cTime.AddDate(0, 0, 30).After(todayBJ) {
						row.D30Mature = true
						p := safePct(row.D30Users, row.CohortSize)
						row.D30Pct = &p
						d30Num += row.D30Users
						d30Den += row.CohortSize
					}
				}
				resp.Cohorts = append(resp.Cohorts, row)
			}
		}
	}
	if d1Den > 0 {
		p := safePct(d1Num, d1Den)
		resp.D1RetentionPct = &p
	}
	if d7Den > 0 {
		p := safePct(d7Num, d7Den)
		resp.D7RetentionPct = &p
	}
	if d30Den > 0 {
		p := safePct(d30Num, d30Den)
		resp.D30RetentionPct = &p
	}

	// 8. 7-day rolling inactivity churn trend (visitors active in [d-13..d-7] who did NOT return in [d-6..d])
	if rows, err := s.pool.Query(ctx, `
		WITH sample_days AS (
			SELECT generate_series(
				GREATEST($1::date, $2::date - 29),
				$2::date,
				interval '1 day'
			)::date AS d
		)
		SELECT
			to_char(sd.d, 'YYYY-MM-DD'),
			to_char(sd.d, 'MM-DD'),
			(SELECT COUNT(DISTINCT visitor_id)::bigint FROM analytics_visitor_days
			 WHERE bj_day BETWEEN sd.d - 13 AND sd.d - 7 AND traffic_class = ANY($3)) AS prev_w,
			(SELECT COUNT(DISTINCT a.visitor_id)::bigint FROM analytics_visitor_days a
			 WHERE a.bj_day BETWEEN sd.d - 13 AND sd.d - 7 AND a.traffic_class = ANY($3)
			   AND NOT EXISTS (
				   SELECT 1 FROM analytics_visitor_days b
				   WHERE b.visitor_id = a.visitor_id AND b.bj_day BETWEEN sd.d - 6 AND sd.d AND b.traffic_class = ANY($3)
			   )) AS churned
		FROM sample_days sd
		ORDER BY sd.d ASC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pt ChurnPoint
			if rows.Scan(&pt.Day, &pt.Label, &pt.BaseActiveUsers, &pt.ChurnedUsers) == nil {
				if pt.BaseActiveUsers > 0 {
					r := safePct(pt.ChurnedUsers, pt.BaseActiveUsers)
					pt.ChurnRatePct = &r
				}
				resp.ChurnTrend = append(resp.ChurnTrend, pt)
			}
		}
	}

	return resp, nil
}
