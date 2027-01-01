package analytics

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// MetricDelta reports a metric value alongside its comparison baseline and percentage change.
// ChangePct is nil when Previous == 0 so UI never fabricates an infinite percentage.
type MetricDelta struct {
	Current   float64  `json:"current"`
	Previous  float64  `json:"previous"`
	Delta     float64  `json:"delta"`
	ChangePct *float64 `json:"change_pct"`
}

func makeDelta(cur, prev float64) MetricDelta {
	d := MetricDelta{
		Current:  round2(cur),
		Previous: round2(prev),
		Delta:    round2(cur - prev),
	}
	if prev > 0 {
		pct := round1(((cur - prev) / prev) * 100.0)
		d.ChangePct = &pct
	}
	return d
}

func round1(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func safePct(num, den int64) float64 {
	if den <= 0 {
		return 0
	}
	return round1(float64(num) * 100.0 / float64(den))
}

type OverviewTrendPoint struct {
	Label           string  `json:"label"`
	Day             string  `json:"day,omitempty"`
	UV              int64   `json:"uv"`
	PV              int64   `json:"pv"`
	NewUsers        int64   `json:"new_users"`
	ReturningUsers  int64   `json:"returning_users"`
	Builds          int64   `json:"builds"`
	BuildSuccesses  int64   `json:"build_successes"`
	BuildFailures   int64   `json:"build_failures"`
	Downloads       int64   `json:"downloads"`
	FlashSuccesses  int64   `json:"flash_successes"`
	P95CompileMS    int64   `json:"p95_compile_ms"`
}

type OverviewRankRow struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Count       int64   `json:"count"`
	UniqueUsers int64   `json:"unique_users"`
	SuccessRate float64 `json:"success_rate"`
	Extra       string  `json:"extra,omitempty"`
}

type OverviewFunnelMini struct {
	Stage   string  `json:"stage"`
	Label   string  `json:"label"`
	Users   int64   `json:"users"`
	RatePct float64 `json:"rate_pct"`
}

type TrafficClassSummary struct {
	TrafficClass string `json:"traffic_class"`
	Label        string `json:"label"`
	Builds       int64  `json:"builds"`
	Visitors     int64  `json:"visitors"`
}

type DataCoverage struct {
	AnalyticsStartedAt   string `json:"analytics_started_at"`
	HistoricalBackfillAt string `json:"historical_backfill_at"`
	EarliestBuildDay     string `json:"earliest_build_day"`
	EarliestEventDay     string `json:"earliest_event_day"`
	Timezone             string `json:"timezone"`
	VisitorDisclaimer    string `json:"visitor_disclaimer"`
}

type OverviewResponse struct {
	Range        DateRange `json:"range"`
	CompareRange DateRange `json:"compare_range"`
	CompareMode  string    `json:"compare_mode"`
	TrafficMode  string    `json:"traffic_mode"`
	GeneratedAt  string    `json:"generated_at"`

	// Today's live snapshot (Beijing time) + all-time cumulative counters
	TodayUV              int64 `json:"today_uv"`
	TodayPV              int64 `json:"today_pv"`
	TodayNewUsers        int64 `json:"today_new_users"`
	TodayReturningUsers  int64 `json:"today_returning_users"`
	CurrentActiveUsers   int64 `json:"current_active_users"`
	CumulativeUsers      int64 `json:"cumulative_users"`
	TodayBuilds          int64 `json:"today_builds"`
	CumulativeBuilds     int64 `json:"cumulative_builds"`
	TodayDownloads       int64 `json:"today_downloads"`
	TodayFlashSuccesses  int64 `json:"today_flash_successes"`
	TodaySurveys         int64 `json:"today_surveys"`
	PendingLibRequests   int64 `json:"pending_lib_requests"`
	PendingDemands       int64 `json:"pending_demands"`

	// Selected date-range KPIs with exact period-over-period comparisons
	KPIs struct {
		UV                MetricDelta `json:"uv"`
		PV                MetricDelta `json:"pv"`
		NewUsers          MetricDelta `json:"new_users"`
		ReturningUsers    MetricDelta `json:"returning_users"`
		Builds            MetricDelta `json:"builds"`
		BuildSuccessRate  MetricDelta `json:"build_success_rate"`
		Downloads         MetricDelta `json:"downloads"`
		FlashSuccesses    MetricDelta `json:"flash_successes"`
		AvgBuildsPerUser  MetricDelta `json:"avg_builds_per_user"`
		NewSurveys        MetricDelta `json:"new_surveys"`
	} `json:"kpis"`

	RangeBuilders       int64 `json:"range_builders"`
	RangeBuildSuccesses int64 `json:"range_build_successes"`
	RangeBuildFailures  int64 `json:"range_build_failures"`
	RangeCacheHitRate   float64 `json:"range_cache_hit_rate"`
	RangeP95CompileMS   int64 `json:"range_p95_compile_ms"`

	Trend            []OverviewTrendPoint  `json:"trend"`
	TrendGranularity string                `json:"trend_granularity"` // "hour" | "day"
	TopBoards        []OverviewRankRow     `json:"top_boards"`
	TopChannels      []OverviewRankRow     `json:"top_channels"`
	TopLibraries     []OverviewRankRow     `json:"top_libraries"`
	FunnelSnapshot   []OverviewFunnelMini  `json:"funnel_snapshot"`
	TrafficBreakdown []TrafficClassSummary `json:"traffic_breakdown"`
	Coverage         DataCoverage          `json:"coverage"`
}

type periodSummary struct {
	uv            int64
	pv            int64
	newUsers      int64
	retUsers      int64
	builders      int64
	builds        int64
	buildOK       int64
	buildFail     int64
	cacheHits     int64
	p95CompileMS  int64
	downloads     int64
	flashOK       int64
	surveys       int64
}

func (s *Store) queryPeriodSummary(ctx context.Context, dr DateRange, classes []string) (periodSummary, error) {
	var ps periodSummary
	// Exact multi-day UV (never summing daily UV!), PV, disjoint new vs returning visitors, downloads, flashes.
	// Returning visitor definition:
	//   - Single-day range: visited on an earlier day (first_seen_day < StartDay). Reopening never increments NewUsers.
	//   - Multi-day range: visited before StartDay OR returned across >= 2 distinct days within the range,
	//     so an old user who came back on multiple days is counted in ReturningUsers (never mislabeled as New!).
	multiDay := dr.Days > 1
	err := s.pool.QueryRow(ctx, `
		WITH per_v AS (
			SELECT vd.visitor_id,
			       v.first_seen_day,
			       COUNT(DISTINCT vd.bj_day)::int AS days_in_range,
			       COALESCE(SUM(vd.pageviews), 0)::bigint AS pv,
			       COALESCE(SUM(vd.downloads), 0)::bigint AS dl,
			       COALESCE(SUM(vd.flash_successes), 0)::bigint AS fl
			FROM analytics_visitor_days vd
			LEFT JOIN analytics_visitors v ON v.visitor_id = vd.visitor_id
			WHERE vd.bj_day BETWEEN $1::date AND $2::date
			  AND vd.traffic_class = ANY($3)
			GROUP BY vd.visitor_id, v.first_seen_day
		)
		SELECT
			COUNT(*)::bigint,
			COALESCE(SUM(pv), 0)::bigint,
			COUNT(*) FILTER (WHERE NOT (COALESCE(first_seen_day < $1::date, FALSE) OR ($4::boolean AND days_in_range >= 2)))::bigint,
			COUNT(*) FILTER (WHERE COALESCE(first_seen_day < $1::date, FALSE) OR ($4::boolean AND days_in_range >= 2))::bigint,
			COALESCE(SUM(dl), 0)::bigint,
			COALESCE(SUM(fl), 0)::bigint
		FROM per_v
	`, dr.StartDay, dr.EndDay, classes, multiDay).Scan(
		&ps.uv, &ps.pv, &ps.newUsers, &ps.retUsers, &ps.downloads, &ps.flashOK,
	)
	if err != nil {
		return ps, err
	}

	// Authoritative build counts & exact multi-day P95 compile latency (never averaging daily P95!)
	err = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*)::bigint,
			COUNT(*) FILTER (WHERE status = 'succeeded')::bigint,
			COUNT(*) FILTER (WHERE status = 'failed')::bigint,
			COUNT(*) FILTER (WHERE cache_hit)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(
		&ps.builds, &ps.buildOK, &ps.buildFail, &ps.cacheHits, &ps.builders, &ps.p95CompileMS,
	)
	if err != nil {
		return ps, err
	}

	// Surveys submitted in window
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*)::bigint
		FROM studio_survey
		WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(&ps.surveys)

	return ps, nil
}

// QueryOverview builds the complete Executive Dashboard response with Beijing-time rollups and comparisons.
func (s *Store) QueryOverview(ctx context.Context, dr DateRange, compareMode string, tf TrafficFilterMode) (OverviewResponse, error) {
	now := time.Now()
	todayStr := BJDayString(now)
	todayRange := DateRange{StartDay: todayStr, EndDay: todayStr, StartAt: BJDayStart(now), EndExclusive: BJDayStart(now).AddDate(0, 0, 1), Days: 1}
	cmpRange := ResolveCompareRange(dr, compareMode)
	classes := tf.Classes()

	resp := OverviewResponse{
		Range:        dr,
		CompareRange: cmpRange,
		CompareMode:  cmpRange.Preset,
		TrafficMode:  string(tf),
		GeneratedAt:  BJTime(now).Format("2006-01-02 15:04:05"),
		Trend:        []OverviewTrendPoint{},
		TopBoards:    []OverviewRankRow{},
		TopChannels:  []OverviewRankRow{},
		TopLibraries: []OverviewRankRow{},
		FunnelSnapshot: []OverviewFunnelMini{},
		TrafficBreakdown: []TrafficClassSummary{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Today's snapshot
	todayPS, err := s.queryPeriodSummary(ctx, todayRange, classes)
	if err != nil {
		return resp, err
	}
	resp.TodayUV = todayPS.uv
	resp.TodayPV = todayPS.pv
	resp.TodayNewUsers = todayPS.newUsers
	resp.TodayReturningUsers = todayPS.retUsers
	resp.TodayBuilds = todayPS.builds
	resp.TodayDownloads = todayPS.downloads
	resp.TodayFlashSuccesses = todayPS.flashOK
	resp.TodaySurveys = todayPS.surveys

	// Current active visitors (events or builds within last 15 minutes)
	activeCutoff := now.UTC().Add(-15 * time.Minute)
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT visitor_id)::bigint FROM (
			SELECT visitor_id FROM analytics_events WHERE occurred_at >= $1 AND traffic_class = ANY($2)
			UNION
			SELECT visitor_id FROM analytics_build_facts WHERE created_at >= $1 AND traffic_class = ANY($2) AND visitor_id <> ''
		) t
	`, activeCutoff, classes).Scan(&resp.CurrentActiveUsers)

	// All-time cumulative totals
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM analytics_visitors WHERE traffic_class = ANY($1)`, classes).Scan(&resp.CumulativeUsers)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM analytics_build_facts WHERE traffic_class = ANY($1)`, classes).Scan(&resp.CumulativeBuilds)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM library_requests WHERE status IN ('pending','reviewing') AND merged_into_id IS NULL`).Scan(&resp.PendingLibRequests)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM ops_demand_items WHERE status IN ('pending','planned','in_progress')`).Scan(&resp.PendingDemands)

	// 2. Selected range & comparison range KPIs
	curPS, err := s.queryPeriodSummary(ctx, dr, classes)
	if err != nil {
		return resp, err
	}
	prevPS, err := s.queryPeriodSummary(ctx, cmpRange, classes)
	if err != nil {
		return resp, err
	}

	curSuccRate := safePct(curPS.buildOK, curPS.buildOK+curPS.buildFail)
	prevSuccRate := safePct(prevPS.buildOK, prevPS.buildOK+prevPS.buildFail)
	curAvgBuilds := 0.0
	if curPS.builders > 0 {
		curAvgBuilds = float64(curPS.builds) / float64(curPS.builders)
	}
	prevAvgBuilds := 0.0
	if prevPS.builders > 0 {
		prevAvgBuilds = float64(prevPS.builds) / float64(prevPS.builders)
	}

	resp.KPIs.UV = makeDelta(float64(curPS.uv), float64(prevPS.uv))
	resp.KPIs.PV = makeDelta(float64(curPS.pv), float64(prevPS.pv))
	resp.KPIs.NewUsers = makeDelta(float64(curPS.newUsers), float64(prevPS.newUsers))
	resp.KPIs.ReturningUsers = makeDelta(float64(curPS.retUsers), float64(prevPS.retUsers))
	resp.KPIs.Builds = makeDelta(float64(curPS.builds), float64(prevPS.builds))
	resp.KPIs.BuildSuccessRate = makeDelta(curSuccRate, prevSuccRate)
	resp.KPIs.Downloads = makeDelta(float64(curPS.downloads), float64(prevPS.downloads))
	resp.KPIs.FlashSuccesses = makeDelta(float64(curPS.flashOK), float64(prevPS.flashOK))
	resp.KPIs.AvgBuildsPerUser = makeDelta(curAvgBuilds, prevAvgBuilds)
	resp.KPIs.NewSurveys = makeDelta(float64(curPS.surveys), float64(prevPS.surveys))

	resp.RangeBuilders = curPS.builders
	resp.RangeBuildSuccesses = curPS.buildOK
	resp.RangeBuildFailures = curPS.buildFail
	resp.RangeCacheHitRate = safePct(curPS.cacheHits, curPS.buildOK)
	resp.RangeP95CompileMS = curPS.p95CompileMS

	// 3. Trend series (hourly for single-day views, daily for multi-day views)
	if dr.Days == 1 {
		resp.TrendGranularity = "hour"
		rows, err := s.pool.Query(ctx, `
			WITH hrs AS (
				SELECT generate_series($1::timestamptz, $2::timestamptz - interval '1 hour', interval '1 hour') AS hr
			),
			ev AS (
				SELECT e.bj_hour AS hr,
				       COUNT(DISTINCT e.visitor_id)::bigint AS uv,
				       COUNT(DISTINCT e.visitor_id) FILTER (
				           WHERE v.first_seen_day = $3::date AND date_trunc('hour', v.first_seen_at) = e.bj_hour
				       )::bigint AS new_u,
				       COUNT(DISTINCT e.visitor_id) FILTER (
				           WHERE v.first_seen_day < $3::date OR (v.first_seen_day = $3::date AND date_trunc('hour', v.first_seen_at) < e.bj_hour)
				       )::bigint AS ret_u,
				       COUNT(*) FILTER (WHERE e.event_name = 'page_view')::bigint AS pv,
				       COUNT(*) FILTER (WHERE e.event_name = 'firmware_download' AND e.source = 'api')::bigint AS dl,
				       COUNT(*) FILTER (WHERE e.event_name = 'flash_succeeded')::bigint AS fl
				FROM analytics_events e
				LEFT JOIN analytics_visitors v ON v.visitor_id = e.visitor_id
				WHERE e.bj_day = $3::date AND e.traffic_class = ANY($4)
				GROUP BY e.bj_hour
			),
			bl AS (
				SELECT bj_hour AS hr,
				       COUNT(*)::bigint AS builds,
				       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
				       COUNT(*) FILTER (WHERE status = 'failed')::bigint AS fail,
				       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS buv,
				       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p95
				FROM analytics_build_facts
				WHERE bj_day = $3::date AND traffic_class = ANY($4)
				GROUP BY bj_hour
			)
			SELECT to_char(h.hr AT TIME ZONE 'Asia/Shanghai', 'HH24:00'),
			       GREATEST(COALESCE(e.uv, 0), COALESCE(b.buv, 0)),
			       COALESCE(e.pv, 0),
			       COALESCE(e.new_u, 0),
			       COALESCE(e.ret_u, 0),
			       COALESCE(b.builds, 0), COALESCE(b.ok, 0), COALESCE(b.fail, 0),
			       COALESCE(e.dl, 0), COALESCE(e.fl, 0), COALESCE(b.p95, 0)
			FROM hrs h
			LEFT JOIN ev e ON e.hr = h.hr
			LEFT JOIN bl b ON b.hr = h.hr
			ORDER BY h.hr ASC
		`, dr.StartAt, dr.EndExclusive, dr.StartDay, classes)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var pt OverviewTrendPoint
				pt.Day = dr.StartDay
				if rows.Scan(&pt.Label, &pt.UV, &pt.PV, &pt.NewUsers, &pt.ReturningUsers, &pt.Builds, &pt.BuildSuccesses, &pt.BuildFailures, &pt.Downloads, &pt.FlashSuccesses, &pt.P95CompileMS) == nil {
					resp.Trend = append(resp.Trend, pt)
				}
			}
		}
	} else {
		resp.TrendGranularity = "day"
		rows, err := s.pool.Query(ctx, `
			WITH days AS (
				SELECT generate_series($1::date, $2::date, interval '1 day')::date AS d
			),
			vis AS (
				SELECT vd.bj_day AS d,
				       COUNT(DISTINCT vd.visitor_id)::bigint AS uv,
				       COALESCE(SUM(vd.pageviews), 0)::bigint AS pv,
				       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE v.first_seen_day = vd.bj_day)::bigint AS new_u,
				       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE v.first_seen_day < vd.bj_day)::bigint AS ret_u,
				       COALESCE(SUM(vd.downloads), 0)::bigint AS dl,
				       COALESCE(SUM(vd.flash_successes), 0)::bigint AS fl
				FROM analytics_visitor_days vd
				LEFT JOIN analytics_visitors v ON v.visitor_id = vd.visitor_id
				WHERE vd.bj_day BETWEEN $1::date AND $2::date AND vd.traffic_class = ANY($3)
				GROUP BY vd.bj_day
			),
			bl AS (
				SELECT bj_day AS d,
				       COUNT(*)::bigint AS builds,
				       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
				       COUNT(*) FILTER (WHERE status = 'failed')::bigint AS fail,
				       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p95
				FROM analytics_build_facts
				WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
				GROUP BY bj_day
			)
			SELECT to_char(days.d, 'MM-DD'), to_char(days.d, 'YYYY-MM-DD'),
			       COALESCE(v.uv, 0), COALESCE(v.pv, 0), COALESCE(v.new_u, 0), COALESCE(v.ret_u, 0),
			       COALESCE(b.builds, 0), COALESCE(b.ok, 0), COALESCE(b.fail, 0),
			       COALESCE(v.dl, 0), COALESCE(v.fl, 0), COALESCE(b.p95, 0)
			FROM days
			LEFT JOIN vis v ON v.d = days.d
			LEFT JOIN bl b ON b.d = days.d
			ORDER BY days.d ASC
		`, dr.StartDay, dr.EndDay, classes)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var pt OverviewTrendPoint
				if rows.Scan(&pt.Label, &pt.Day, &pt.UV, &pt.PV, &pt.NewUsers, &pt.ReturningUsers,
					&pt.Builds, &pt.BuildSuccesses, &pt.BuildFailures, &pt.Downloads, &pt.FlashSuccesses, &pt.P95CompileMS) == nil {
					resp.Trend = append(resp.Trend, pt)
				}
			}
		}
	}

	// 4. Top Boards
	if rows, err := s.pool.Query(ctx, `
		SELECT base_fqbn,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY base_fqbn
		ORDER BY cnt DESC LIMIT 8
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var fqbn string
			var cnt, u, ok, fin int64
			if rows.Scan(&fqbn, &cnt, &u, &ok, &fin) == nil {
				resp.TopBoards = append(resp.TopBoards, OverviewRankRow{
					Key: fqbn, Label: FriendlyBoardName(fqbn), Count: cnt, UniqueUsers: u, SuccessRate: safePct(ok, fin),
				})
			}
		}
	}

	// 5. Top Channels
	if rows, err := s.pool.Query(ctx, `
		SELECT channel,
		       COUNT(DISTINCT visitor_id)::bigint AS uv,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE builds > 0)::bigint AS builders,
		       COALESCE(SUM(builds), 0)::bigint AS builds
		FROM analytics_visitor_days
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY channel
		ORDER BY uv DESC LIMIT 8
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var ch string
			var uv, builders, builds int64
			if rows.Scan(&ch, &uv, &builders, &builds) == nil {
				resp.TopChannels = append(resp.TopChannels, OverviewRankRow{
					Key: ch, Label: FriendlyChannelName(ch), Count: uv, UniqueUsers: builders, SuccessRate: safePct(builders, uv),
				})
			}
		}
	}

	// 6. Top Libraries
	if rows, err := s.pool.Query(ctx, `
		SELECT lib,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin
		FROM analytics_build_facts, unnest(libraries) AS lib
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY lib
		ORDER BY cnt DESC LIMIT 8
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var lib string
			var cnt, u, ok, fin int64
			if rows.Scan(&lib, &cnt, &u, &ok, &fin) == nil {
				resp.TopLibraries = append(resp.TopLibraries, OverviewRankRow{
					Key: lib, Label: lib, Count: cnt, UniqueUsers: u, SuccessRate: safePct(ok, fin),
				})
			}
		}
	}

	// 7. Compact Funnel Snapshot
	var fVisit, fEdit, fBuild, fOK, fDL, fFlash int64
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(DISTINCT visitor_id)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE opened_editor OR edited_code OR builds > 0)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE builds > 0)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE build_successes > 0)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE downloads > 0)::bigint,
			COUNT(DISTINCT visitor_id) FILTER (WHERE flash_successes > 0)::bigint
		FROM analytics_visitor_days
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(&fVisit, &fEdit, &fBuild, &fOK, &fDL, &fFlash)
	resp.FunnelSnapshot = []OverviewFunnelMini{
		{Stage: "visit", Label: "访问网站", Users: fVisit, RatePct: 100},
		{Stage: "editor", Label: "打开编辑器", Users: fEdit, RatePct: safePct(fEdit, fVisit)},
		{Stage: "compile_submit", Label: "提交编译", Users: fBuild, RatePct: safePct(fBuild, fVisit)},
		{Stage: "compile_ok", Label: "编译成功", Users: fOK, RatePct: safePct(fOK, fVisit)},
		{Stage: "download", Label: "下载固件", Users: fDL, RatePct: safePct(fDL, fOK)},
		{Stage: "flash_ok", Label: "在线烧录成功", Users: fFlash, RatePct: safePct(fFlash, fOK)},
	}

	// 8. Traffic Class Breakdown (unfiltered by traffic mode so admin sees test vs external ratio!)
	if rows, err := s.pool.Query(ctx, `
		WITH b AS (
			SELECT traffic_class, COUNT(*)::bigint AS builds FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date GROUP BY traffic_class
		),
		v AS (
			SELECT traffic_class, COUNT(DISTINCT visitor_id)::bigint AS vis FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date GROUP BY traffic_class
		)
		SELECT COALESCE(b.traffic_class, v.traffic_class) AS tc,
		       COALESCE(b.builds, 0), COALESCE(v.vis, 0)
		FROM b FULL OUTER JOIN v ON b.traffic_class = v.traffic_class
		ORDER BY COALESCE(b.builds, 0) + COALESCE(v.vis, 0) DESC
	`, dr.StartDay, dr.EndDay); err == nil {
		defer rows.Close()
		for rows.Next() {
			var tc string
			var b, v int64
			if rows.Scan(&tc, &b, &v) == nil {
				resp.TrafficBreakdown = append(resp.TrafficBreakdown, TrafficClassSummary{
					TrafficClass: tc, Label: FriendlyTrafficClassName(tc), Builds: b, Visitors: v,
				})
			}
		}
	}

	// 9. Honest data coverage metadata
	meta := s.GetMeta(ctx)
	var earliestBuild, earliestEvent string
	_ = s.pool.QueryRow(ctx, `SELECT COALESCE(to_char(MIN(bj_day), 'YYYY-MM-DD'), '') FROM analytics_build_facts`).Scan(&earliestBuild)
	_ = s.pool.QueryRow(ctx, `SELECT COALESCE(to_char(MIN(bj_day), 'YYYY-MM-DD'), '') FROM analytics_events`).Scan(&earliestEvent)
	resp.Coverage = DataCoverage{
		AnalyticsStartedAt:   meta["analytics_started_at"],
		HistoricalBackfillAt: meta["historical_backfill_at"],
		EarliestBuildDay:     earliestBuild,
		EarliestEventDay:     earliestEvent,
		Timezone:             "Asia/Shanghai (UTC+8)",
		VisitorDisclaimer:    "访问人数与留存基于第一方匿名浏览器标识（acbe_vid）与去标识化会话哈希统计，不等同于严格自然人数；2026-12-20 升级前历史编译无浏览器归因，已如实标记为「历史不确定流量」。",
	}
	return resp, nil
}

// DrilldownRow returns structured detail rows when clicking charts/rankings in Overview or sub-modules.
type DrilldownResponse struct {
	Dimension string           `json:"dimension"`
	Value     string           `json:"value"`
	Title     string           `json:"title"`
	Summary   map[string]any   `json:"summary"`
	Rows      []map[string]any `json:"rows"`
}

func (s *Store) QueryDrilldown(ctx context.Context, dr DateRange, tf TrafficFilterMode, dim, val string) (DrilldownResponse, error) {
	resp := DrilldownResponse{
		Dimension: dim,
		Value:     val,
		Title:     dim + ": " + val,
		Summary:   map[string]any{},
		Rows:      []map[string]any{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}
	classes := tf.Classes()

	switch strings.ToLower(strings.TrimSpace(dim)) {
	case "day":
		resp.Title = "单日明细 · " + val + " (北京时间)"
		rows, err := s.pool.Query(ctx, `
			SELECT job_id, to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'HH24:MI:SS'),
			       base_fqbn, core_version, status, cache_hit, link_mode, compile_ms, queue_ms,
			       failure_category, missing_header, traffic_class, device_type, os_family
			FROM analytics_build_facts
			WHERE bj_day = $1::date AND traffic_class = ANY($2)
			ORDER BY created_at DESC LIMIT 80
		`, val, classes)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var jid, ts, fqbn, cv, st, lm, fc, mh, tc, dev, osf string
				var hit bool
				var cms, qms int
				if rows.Scan(&jid, &ts, &fqbn, &cv, &st, &hit, &lm, &cms, &qms, &fc, &mh, &tc, &dev, &osf) == nil {
					resp.Rows = append(resp.Rows, map[string]any{
						"job_id": jid, "time": ts, "board": FriendlyBoardName(fqbn), "core": cv,
						"status": st, "cache_hit": hit, "link_mode": lm, "compile_ms": cms, "queue_ms": qms,
						"failure_category": fc, "missing_header": mh, "traffic_class": tc, "device": dev + "/" + osf,
					})
				}
			}
		}
	case "board":
		resp.Title = "开发板下钻 · " + FriendlyBoardName(val)
		rows, err := s.pool.Query(ctx, `
			SELECT core_version, options_summary, COUNT(*)::bigint,
			       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint,
			       COUNT(DISTINCT visitor_id)::bigint,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3) AND base_fqbn = $4
			GROUP BY core_version, options_summary
			ORDER BY COUNT(*) DESC LIMIT 40
		`, dr.StartDay, dr.EndDay, classes, val)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var cv, opt string
				var cnt, ok, u, p95 int64
				if rows.Scan(&cv, &opt, &cnt, &ok, &u, &p95) == nil {
					resp.Rows = append(resp.Rows, map[string]any{
						"core_version": cv, "options": opt, "builds": cnt, "unique_users": u,
						"success_rate": safePct(ok, cnt), "p95_compile_ms": p95,
					})
				}
			}
		}
	case "library":
		resp.Title = "库生态下钻 · " + val
		rows, err := s.pool.Query(ctx, `
			SELECT base_fqbn, core_version, COUNT(*)::bigint,
			       COUNT(DISTINCT visitor_id)::bigint,
			       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint,
			       COUNT(*) FILTER (WHERE status = 'failed')::bigint
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3) AND $4 = ANY(libraries)
			GROUP BY base_fqbn, core_version
			ORDER BY COUNT(*) DESC LIMIT 40
		`, dr.StartDay, dr.EndDay, classes, val)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var fqbn, cv string
				var cnt, u, ok, fail int64
				if rows.Scan(&fqbn, &cv, &cnt, &u, &ok, &fail) == nil {
					resp.Rows = append(resp.Rows, map[string]any{
						"board": FriendlyBoardName(fqbn), "core_version": cv, "builds": cnt,
						"unique_users": u, "succeeded": ok, "failed": fail, "success_rate": safePct(ok, ok+fail),
					})
				}
			}
		}
	case "missing_header":
		resp.Title = "缺失头文件下钻 · " + val
		rows, err := s.pool.Query(ctx, `
			SELECT base_fqbn, core_version, failure_category, COUNT(*)::bigint,
			       COUNT(DISTINCT visitor_id)::bigint,
			       COUNT(DISTINCT error_fingerprint)::bigint,
			       to_char(MAX(created_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3) AND missing_header = $4
			GROUP BY base_fqbn, core_version, failure_category
			ORDER BY COUNT(DISTINCT visitor_id) DESC, COUNT(*) DESC LIMIT 40
		`, dr.StartDay, dr.EndDay, classes, val)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var fqbn, cv, cat, lastSeen string
				var cnt, u, builds int64
				if rows.Scan(&fqbn, &cv, &cat, &cnt, &u, &builds, &lastSeen) == nil {
					resp.Rows = append(resp.Rows, map[string]any{
						"board": FriendlyBoardName(fqbn), "core_version": cv, "category": FriendlyFailureCategory(cat),
						"total_failures": cnt, "unique_users": u, "unique_builds": builds, "last_seen": lastSeen,
					})
				}
			}
		}
	case "channel":
		resp.Title = "来源渠道下钻 · " + FriendlyChannelName(val)
		rows, err := s.pool.Query(ctx, `
			SELECT COALESCE(NULLIF(referrer_domain,''), '(直接/无引荐)') AS ref,
			       utm_source, utm_campaign,
			       COUNT(DISTINCT visitor_id)::bigint AS vis,
			       COUNT(*)::bigint AS sess,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE furthest_stage >= 5)::bigint AS builders
			FROM analytics_sessions
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3) AND channel = $4
			GROUP BY ref, utm_source, utm_campaign
			ORDER BY vis DESC LIMIT 40
		`, dr.StartDay, dr.EndDay, classes, val)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var ref, src, camp string
				var vis, sess, builders int64
				if rows.Scan(&ref, &src, &camp, &vis, &sess, &builders) == nil {
					resp.Rows = append(resp.Rows, map[string]any{
						"referrer": ref, "utm_source": src, "utm_campaign": camp,
						"visitors": vis, "sessions": sess, "builders": builders, "conversion_pct": safePct(builders, vis),
					})
				}
			}
		}
	}
	return resp, nil
}

// Friendly label mappers (Simplified Chinese, consistent across UI and exports)
func FriendlyBoardName(fqbn string) string {
	if _, ok := boards.ExtendedPlatform(fqbn); ok || boards.IsModelBoard(fqbn) {
		return boards.DisplayName(fqbn)
	}
	switch fqbn {
	case "arduino:avr:uno":
		return "Arduino Uno (AVR)"
	case "arduino:avr:nano":
		return "Arduino Nano (AVR)"
	case "arduino:avr:mega":
		return "Arduino Mega 2560 (AVR)"
	case "arduino:avr:leonardo":
		return "Arduino Leonardo (ATmega32U4)"
	case "arduino:avr:micro":
		return "Arduino Micro (ATmega32U4)"
	case "esp32:esp32:esp32":
		return "ESP32 Dev Module"
	case "esp32:esp32:esp32s2":
		return "ESP32-S2"
	case "esp32:esp32:esp32s3":
		return "ESP32-S3"
	case "esp32:esp32:esp32c3":
		return "ESP32-C3"
	case "esp32:esp32:esp32c5":
		return "ESP32-C5"
	case "esp32:esp32:esp32c6":
		return "ESP32-C6"
	default:
		if fqbn == "" {
			return "未知板卡"
		}
		return fqbn
	}
}

func FriendlyChannelName(ch string) string {
	switch ch {
	case "direct":
		return "直接访问"
	case "search":
		return "搜索引擎"
	case "github":
		return "GitHub"
	case "xianyu":
		return "闲鱼推广"
	case "wechat_qq":
		return "微信 / QQ"
	case "video":
		return "视频 / 社区平台"
	case "referral":
		return "外部网站引荐"
	case "utm_custom":
		return "自定义推广链接"
	default:
		return "未知来源"
	}
}

func FriendlyTrafficClassName(tc string) string {
	switch tc {
	case string(TrafficExternal):
		return "真实外部用户"
	case string(TrafficAITest):
		return "AI 测试流量"
	case string(TrafficHistoricalUncertain):
		return "历史不确定流量"
	case string(TrafficAdminInternal):
		return "管理员人工内测"
	case string(TrafficAutomatedTest):
		return "自动化回归/压测"
	case string(TrafficWarmup):
		return "系统缓存预热"
	case string(TrafficHealthCheck):
		return "健康检查"
	case string(TrafficBot):
		return "爬虫/监控扫描"
	default:
		return tc
	}
}

func FriendlyFailureCategory(cat string) string {
	switch cat {
	case "missing_library":
		return "真正缺失库"
	case "wrong_board":
		return "开发板选错/跨架构头文件"
	case "arch_incompatible":
		return "芯片架构不兼容"
	case "version_incompatible":
		return "ESP32 Core 版本不兼容"
	case "user_code_error":
		return "用户代码语法/逻辑错误"
	case "link_error":
		return "链接/Flash 溢出错误"
	case "timeout":
		return "编译超时"
	case "runtime_infra":
		return "编译环境/沙箱异常"
	default:
		return "其他错误"
	}
}
