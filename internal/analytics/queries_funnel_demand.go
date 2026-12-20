package analytics

import (
	"context"
	"fmt"
	"strings"
)

// ========== Module 7: Product Usage Path & Conversion Funnel ==========

type FunnelStageRow struct {
	Key            string  `json:"key"`
	Label          string  `json:"label"`
	PathGroup      string  `json:"path_group"` // main | download | flash
	Users          int64   `json:"users"`
	StepConvPct    float64 `json:"step_conv_pct"`
	OverallConvPct float64 `json:"overall_conv_pct"`
	DropOffPct     float64 `json:"drop_off_pct"`
}

type FeatureUsageRow struct {
	EventName   string `json:"event_name"`
	Label       string `json:"label"`
	Events      int64  `json:"events"`
	UniqueUsers int64  `json:"unique_users"`
}

type ExampleUsageRow struct {
	Template    string `json:"template"`
	Loads       int64  `json:"loads"`
	UniqueUsers int64  `json:"unique_users"`
}

type FunnelResponse struct {
	Range       DateRange `json:"range"`
	TrafficMode string    `json:"traffic_mode"`
	Disclaimer  string    `json:"disclaimer"`

	MainStages     []FunnelStageRow `json:"main_stages"`
	DownloadBranch []FunnelStageRow `json:"download_branch"`
	FlashBranch    []FunnelStageRow `json:"flash_branch"`

	// Post-compile outcome split (strictly separating Download vs Online Flash!)
	PostCompile struct {
		CompileOKUsers     int64   `json:"compile_ok_users"`
		DownloadOnlyUsers  int64   `json:"download_only_users"`
		FlashOnlyUsers     int64   `json:"flash_only_users"`
		BothPathsUsers     int64   `json:"both_paths_users"`
		NeitherActionUsers int64   `json:"neither_action_users"`
		ActionAdoptionPct  float64 `json:"action_adoption_pct"`
	} `json:"post_compile"`

	// Time to first successful compile (seconds from visitor first_seen_at -> first compile success)
	FirstSuccessAvgSec float64 `json:"first_success_avg_sec"`
	FirstSuccessP50Sec float64 `json:"first_success_p50_sec"`
	FirstSuccessSample int64   `json:"first_success_sample"`

	// First-build failure retry & recovery behavior
	FirstFailUsers       int64   `json:"first_fail_users"`
	RetriedAfterFail     int64   `json:"retried_after_fail"`
	RetryRatePct         float64 `json:"retry_rate_pct"`
	RecoveredAfterFail   int64   `json:"recovered_after_fail"`
	RecoveryRatePct      float64 `json:"recovery_rate_pct"`

	FeatureUsage []FeatureUsageRow `json:"feature_usage"`
	ExampleUsage []ExampleUsageRow `json:"example_usage"`
}

func (s *Store) QueryFunnel(ctx context.Context, dr DateRange, tf TrafficFilterMode) (FunnelResponse, error) {
	classes := tf.Classes()
	resp := FunnelResponse{
		Range:          dr,
		TrafficMode:    string(tf),
		Disclaimer:     "漏斗严格按真实服务端编译结果与实际下载/烧录完成事件统计；点击下载按钮或点击烧录按钮绝不直接视为成功。下载固件与在线烧录作为独立分支分别计算转化。",
		MainStages:     []FunnelStageRow{},
		DownloadBranch: []FunnelStageRow{},
		FlashBranch:    []FunnelStageRow{},
		FeatureUsage:   []FeatureUsageRow{},
		ExampleUsage:   []ExampleUsageRow{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Distinct visitors reaching each stage within the selected date range
	var sVisit, sEditor, sEdit, sBoard, sSubmit, sOK, sDL, sConn, sFlashStart, sFlashOK int64
	var dlOnly, flOnly, both, neither int64
	_ = s.pool.QueryRow(ctx, `
		WITH per_v AS (
			SELECT visitor_id,
			       BOOL_OR(opened_editor) AS opened_editor,
			       BOOL_OR(edited_code) AS edited_code,
			       BOOL_OR(selected_board) AS selected_board,
			       SUM(builds) > 0 AS submitted,
			       SUM(build_successes) > 0 AS build_ok,
			       SUM(downloads) > 0 AS did_dl,
			       SUM(connect_devices) > 0 AS did_conn,
			       SUM(flash_starts) > 0 AS did_fstart,
			       SUM(flash_successes) > 0 AS did_fok
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY visitor_id
		)
		SELECT
			COUNT(*)::bigint,
			COUNT(*) FILTER (WHERE opened_editor OR edited_code OR selected_board OR submitted)::bigint,
			COUNT(*) FILTER (WHERE edited_code OR submitted)::bigint,
			COUNT(*) FILTER (WHERE selected_board OR submitted)::bigint,
			COUNT(*) FILTER (WHERE submitted)::bigint,
			COUNT(*) FILTER (WHERE build_ok)::bigint,
			COUNT(*) FILTER (WHERE did_dl)::bigint,
			COUNT(*) FILTER (WHERE did_conn OR did_fstart OR did_fok)::bigint,
			COUNT(*) FILTER (WHERE did_fstart OR did_fok)::bigint,
			COUNT(*) FILTER (WHERE did_fok)::bigint,
			COUNT(*) FILTER (WHERE build_ok AND did_dl AND NOT did_fok)::bigint,
			COUNT(*) FILTER (WHERE build_ok AND NOT did_dl AND did_fok)::bigint,
			COUNT(*) FILTER (WHERE build_ok AND did_dl AND did_fok)::bigint,
			COUNT(*) FILTER (WHERE build_ok AND NOT did_dl AND NOT did_fok)::bigint
		FROM per_v
	`, dr.StartDay, dr.EndDay, classes).Scan(
		&sVisit, &sEditor, &sEdit, &sBoard, &sSubmit, &sOK,
		&sDL, &sConn, &sFlashStart, &sFlashOK,
		&dlOnly, &flOnly, &both, &neither,
	)

	makeStage := func(key, label, group string, users, prev, top int64) FunnelStageRow {
		step := 100.0
		drop := 0.0
		if prev > 0 {
			step = safePct(users, prev)
			drop = round1(100.0 - step)
			if drop < 0 {
				drop = 0
			}
		} else if key != "visit" {
			step = 0
		}
		overall := safePct(users, top)
		if key == "visit" && users > 0 {
			overall = 100.0
		}
		return FunnelStageRow{
			Key: key, Label: label, PathGroup: group, Users: users,
			StepConvPct: step, OverallConvPct: overall, DropOffPct: drop,
		}
	}

	resp.MainStages = []FunnelStageRow{
		makeStage("visit", "访问网站", "main", sVisit, sVisit, sVisit),
		makeStage("editor_open", "打开编辑器", "main", sEditor, sVisit, sVisit),
		makeStage("code_edit", "编辑代码", "main", sEdit, sEditor, sVisit),
		makeStage("board_select", "选择开发板", "main", sBoard, sEdit, sVisit),
		makeStage("compile_submit", "提交编译", "main", sSubmit, sBoard, sVisit),
		makeStage("compile_succeeded", "编译成功", "main", sOK, sSubmit, sVisit),
	}
	resp.DownloadBranch = []FunnelStageRow{
		makeStage("firmware_download", "路径 A：实际下载固件（API 200 验签）", "download", sDL, sOK, sVisit),
	}
	resp.FlashBranch = []FunnelStageRow{
		makeStage("device_connect", "路径 B1：成功连接串口/USB 设备", "flash", sConn, sOK, sVisit),
		makeStage("flash_start", "路径 B2：开始在线烧录", "flash", sFlashStart, sConn, sVisit),
		makeStage("flash_succeeded", "路径 B3：烧录校验成功", "flash", sFlashOK, sFlashStart, sVisit),
	}

	resp.PostCompile.CompileOKUsers = sOK
	resp.PostCompile.DownloadOnlyUsers = dlOnly
	resp.PostCompile.FlashOnlyUsers = flOnly
	resp.PostCompile.BothPathsUsers = both
	resp.PostCompile.NeitherActionUsers = neither
	resp.PostCompile.ActionAdoptionPct = safePct(dlOnly+flOnly+both, sOK)

	// 2. Time to first compile success (from analytics_visitors active in range)
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COALESCE(AVG(v.first_build_success_sec), 0)::float8,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY v.first_build_success_sec), 0)::float8,
			COUNT(*)::bigint
		FROM analytics_visitors v
		WHERE v.first_build_success_sec IS NOT NULL
		  AND v.first_build_success_sec > 0
		  AND v.first_seen_day BETWEEN $1::date AND $2::date
		  AND v.traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(&resp.FirstSuccessAvgSec, &resp.FirstSuccessP50Sec, &resp.FirstSuccessSample)
	resp.FirstSuccessAvgSec = round1(resp.FirstSuccessAvgSec)
	resp.FirstSuccessP50Sec = round1(resp.FirstSuccessP50Sec)

	// 3. First-failure retry & recovery rate
	_ = s.pool.QueryRow(ctx, `
		WITH ranked AS (
			SELECT visitor_id, status, created_at,
			       ROW_NUMBER() OVER (PARTITION BY visitor_id ORDER BY created_at ASC) AS rn,
			       COUNT(*) OVER (PARTITION BY visitor_id) AS total_b,
			       BOOL_OR(status = 'succeeded') OVER (PARTITION BY visitor_id) AS ever_ok
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date
			  AND traffic_class = ANY($3)
			  AND visitor_id <> ''
		)
		SELECT
			COUNT(*) FILTER (WHERE rn = 1 AND status = 'failed')::bigint,
			COUNT(*) FILTER (WHERE rn = 1 AND status = 'failed' AND total_b > 1)::bigint,
			COUNT(*) FILTER (WHERE rn = 1 AND status = 'failed' AND ever_ok)::bigint
		FROM ranked
	`, dr.StartDay, dr.EndDay, classes).Scan(&resp.FirstFailUsers, &resp.RetriedAfterFail, &resp.RecoveredAfterFail)
	resp.RetryRatePct = safePct(resp.RetriedAfterFail, resp.FirstFailUsers)
	resp.RecoveryRatePct = safePct(resp.RecoveredAfterFail, resp.FirstFailUsers)

	// 4. Workspace & IDE feature usage (project save/open/import/export, example load, serial monitor)
	featureLabels := map[string]string{
		"example_load":   "加载示例模板",
		"project_save":   "保存工程",
		"project_open":   "打开工程",
		"project_import": "导入工程",
		"project_export": "导出工程",
		"serial_open":    "打开串口监视器",
	}
	if rows, err := s.pool.Query(ctx, `
		SELECT event_name, COUNT(*)::bigint, COUNT(DISTINCT visitor_id)::bigint
		FROM analytics_events
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND event_name IN ('example_load','project_save','project_open','project_import','project_export','serial_open')
		GROUP BY event_name
		ORDER BY COUNT(*) DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r FeatureUsageRow
			if rows.Scan(&r.EventName, &r.Events, &r.UniqueUsers) == nil {
				r.Label = featureLabels[r.EventName]
				if r.Label == "" {
					r.Label = r.EventName
				}
				resp.FeatureUsage = append(resp.FeatureUsage, r)
			}
		}
	}

	// 5. Example template popularity
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(meta->>'template',''), '(未命名模板)') AS tpl,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id)::bigint AS u
		FROM analytics_events
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND event_name = 'example_load'
		GROUP BY tpl
		ORDER BY cnt DESC LIMIT 20
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r ExampleUsageRow
			if rows.Scan(&r.Template, &r.Loads, &r.UniqueUsers) == nil {
				resp.ExampleUsage = append(resp.ExampleUsage, r)
			}
		}
	}

	return resp, nil
}

// ========== Module 8: Survey & Unified Product Demand Center ==========

type SurveyItem struct {
	ID            int64  `json:"id"`
	Rating        int    `json:"rating"`
	DeviceType    string `json:"device_type"`
	OSFamily      string `json:"os_family"`
	UseCase       string `json:"use_case"`
	WantBoards    string `json:"want_boards"`
	BoardModel    string `json:"board_model"`
	WantBlocks    string `json:"want_blocks"`
	WantSimulator string `json:"want_simulator"`
	Suggestion    string `json:"suggestion"`
	Status        string `json:"status"`
	Priority      string `json:"priority"`
	Category      string `json:"category"`
	AdminNotes    string `json:"admin_notes"`
	TrafficClass  string `json:"traffic_class"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

type RatingTrendPoint struct {
	Day       string  `json:"day"`
	Label     string  `json:"label"`
	Count     int64   `json:"count"`
	AvgRating float64 `json:"avg_rating"`
}

type KeyCountRow struct {
	Key   string  `json:"key"`
	Count int64   `json:"count"`
	Pct   float64 `json:"pct"`
}

type DemandItem struct {
	ID               int64   `json:"id"`
	Title            string  `json:"title"`
	DemandType       string  `json:"demand_type"` // feature | board | library | blocks | simulator | ux
	Category         string  `json:"category"`
	Status           string  `json:"status"`   // pending | planned | in_progress | done | declined
	Priority         string  `json:"priority"` // low | medium | high
	SourceKind       string  `json:"source_kind"`
	SourceRef        string  `json:"source_ref"`
	VotesCount       int     `json:"votes_count"`
	AffectedUsers    int     `json:"affected_users"`
	CommercialImpact int     `json:"commercial_impact"` // 1..5
	EffortScore      int     `json:"effort_score"`      // 1..5
	PriorityScore    float64 `json:"priority_score"`    // transparent calculated score!
	AdminNotes       string  `json:"admin_notes"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type AuditLogRow struct {
	ID         int64  `json:"id"`
	ActedAt    string `json:"acted_at"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Summary    string `json:"summary"`
}

type SurveyDemandResponse struct {
	TotalSurveys     int64              `json:"total_surveys"`
	AvgRating        float64            `json:"avg_rating"`
	SatisfiedPct     float64            `json:"satisfied_pct"` // rating >= 4
	RatingDist       [5]int64           `json:"rating_dist"`   // index 0 => 1 star .. index 4 => 5 star
	RatingTrend      []RatingTrendPoint `json:"rating_trend"`
	ByDevice         []KeyCountRow      `json:"by_device"`
	ByUseCase        []KeyCountRow      `json:"by_use_case"`
	BlocksDemand     []KeyCountRow      `json:"blocks_demand"`
	SimulatorDemand  []KeyCountRow      `json:"simulator_demand"`
	BoardCustomList  []KeyCountRow      `json:"board_custom_list"`
	Surveys          []SurveyItem       `json:"surveys"`
	Demands          []DemandItem       `json:"demands"`
	ScoringFormula   string             `json:"scoring_formula"`
	RecentAuditLogs  []AuditLogRow      `json:"recent_audit_logs"`
}

// ComputeDemandPriorityScore is a transparent, explainable prioritization rule:
// Score = affected_users*3 + votes*2 + commercial_impact*4 - effort_score*1.5
func ComputeDemandPriorityScore(affectedUsers, votes, commercialImpact, effortScore int) float64 {
	return round1(float64(affectedUsers)*3.0 + float64(votes)*2.0 + float64(commercialImpact)*4.0 - float64(effortScore)*1.5)
}

func (s *Store) QuerySurveyAndDemand(ctx context.Context, statusFilter, search, demandStatus string) (SurveyDemandResponse, error) {
	resp := SurveyDemandResponse{
		RatingTrend:     []RatingTrendPoint{},
		ByDevice:        []KeyCountRow{},
		ByUseCase:       []KeyCountRow{},
		BlocksDemand:    []KeyCountRow{},
		SimulatorDemand: []KeyCountRow{},
		BoardCustomList: []KeyCountRow{},
		Surveys:         []SurveyItem{},
		Demands:         []DemandItem{},
		ScoringFormula:  "优先级得分 = 受影响用户数 × 3 + 需求提及/投票数 × 2 + 商业化价值(1-5) × 4 − 开发成本(1-5) × 1.5（完全透明可解释，按得分降序排列）",
		RecentAuditLogs: []AuditLogRow{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Survey aggregates
	var sumRating, satCount int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*)::bigint,
		       COALESCE(SUM(rating), 0)::bigint,
		       COUNT(*) FILTER (WHERE rating >= 4)::bigint,
		       COUNT(*) FILTER (WHERE rating = 1)::bigint,
		       COUNT(*) FILTER (WHERE rating = 2)::bigint,
		       COUNT(*) FILTER (WHERE rating = 3)::bigint,
		       COUNT(*) FILTER (WHERE rating = 4)::bigint,
		       COUNT(*) FILTER (WHERE rating = 5)::bigint
		FROM studio_survey
	`).Scan(&resp.TotalSurveys, &sumRating, &satCount,
		&resp.RatingDist[0], &resp.RatingDist[1], &resp.RatingDist[2], &resp.RatingDist[3], &resp.RatingDist[4])
	if resp.TotalSurveys > 0 {
		resp.AvgRating = round2(float64(sumRating) / float64(resp.TotalSurveys))
		resp.SatisfiedPct = safePct(satCount, resp.TotalSurveys)
	}

	// Rating trend
	if rows, err := s.pool.Query(ctx, `
		SELECT to_char((created_at AT TIME ZONE 'Asia/Shanghai')::date, 'YYYY-MM-DD') AS d,
		       to_char((created_at AT TIME ZONE 'Asia/Shanghai')::date, 'MM-DD') AS lbl,
		       COUNT(*)::bigint,
		       ROUND(AVG(rating)::numeric, 2)::float8
		FROM studio_survey
		GROUP BY 1, 2
		ORDER BY 1 ASC LIMIT 60
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pt RatingTrendPoint
			if rows.Scan(&pt.Day, &pt.Label, &pt.Count, &pt.AvgRating) == nil {
				resp.RatingTrend = append(resp.RatingTrend, pt)
			}
		}
	}

	// Breakdown helpers
	queryKV := func(sql string) []KeyCountRow {
		out := []KeyCountRow{}
		rows, err := s.pool.Query(ctx, sql)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var r KeyCountRow
			if rows.Scan(&r.Key, &r.Count) == nil {
				r.Pct = safePct(r.Count, resp.TotalSurveys)
				out = append(out, r)
			}
		}
		return out
	}
	resp.ByDevice = queryKV(`SELECT COALESCE(NULLIF(device,''), '未填写'), COUNT(*)::bigint FROM studio_survey GROUP BY 1 ORDER BY 2 DESC`)
	resp.ByUseCase = queryKV(`SELECT COALESCE(NULLIF(main_use,''), '未填写'), COUNT(*)::bigint FROM studio_survey GROUP BY 1 ORDER BY 2 DESC`)
	resp.BlocksDemand = queryKV(`SELECT COALESCE(NULLIF(blocks,''), '未填写'), COUNT(*)::bigint FROM studio_survey GROUP BY 1 ORDER BY 2 DESC`)
	resp.SimulatorDemand = queryKV(`SELECT COALESCE(NULLIF(simulation,''), '未填写'), COUNT(*)::bigint FROM studio_survey GROUP BY 1 ORDER BY 2 DESC`)
	resp.BoardCustomList = queryKV(`SELECT trim(board_model), COUNT(*)::bigint FROM studio_survey WHERE trim(board_model) <> '' GROUP BY 1 ORDER BY 2 DESC LIMIT 15`)

	// 2. Searchable & filterable survey list
	var sWhere []string
	var sArgs []any
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	if statusFilter != "" && statusFilter != "all" {
		sArgs = append(sArgs, statusFilter)
		sWhere = append(sWhere, fmt.Sprintf("status = $%d", len(sArgs)))
	}
	search = strings.TrimSpace(search)
	if search != "" {
		sArgs = append(sArgs, "%"+search+"%")
		sWhere = append(sWhere, fmt.Sprintf("(suggestion ILIKE $%d OR board_model ILIKE $%d OR main_use ILIKE $%d OR device ILIKE $%d OR os_name ILIKE $%d OR admin_notes ILIKE $%d)",
			len(sArgs), len(sArgs), len(sArgs), len(sArgs), len(sArgs), len(sArgs)))
	}
	sw := ""
	if len(sWhere) > 0 {
		sw = "WHERE " + strings.Join(sWhere, " AND ")
	}
	if rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id, rating, device, os_name, main_use, boards, board_model, blocks, simulation,
		       suggestion, status, priority, category, admin_notes, traffic_class,
		       to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI'),
		       to_char(updated_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM studio_survey
		%s
		ORDER BY created_at DESC LIMIT 200
	`, sw), sArgs...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var it SurveyItem
			if rows.Scan(&it.ID, &it.Rating, &it.DeviceType, &it.OSFamily, &it.UseCase, &it.WantBoards, &it.BoardModel,
				&it.WantBlocks, &it.WantSimulator, &it.Suggestion,
				&it.Status, &it.Priority, &it.Category, &it.AdminNotes, &it.TrafficClass,
				&it.CreatedAt, &it.UpdatedAt) == nil {
				resp.Surveys = append(resp.Surveys, it)
			}
		}
	}

	// 3. Unified Demand Backlog sorted by explainable priority score
	var dWhere []string
	var dArgs []any
	demandStatus = strings.ToLower(strings.TrimSpace(demandStatus))
	if demandStatus != "" && demandStatus != "all" {
		dArgs = append(dArgs, demandStatus)
		dWhere = append(dWhere, fmt.Sprintf("status = $%d", len(dArgs)))
	}
	if search != "" {
		dArgs = append(dArgs, "%"+search+"%")
		dWhere = append(dWhere, fmt.Sprintf("(title ILIKE $%d OR category ILIKE $%d OR admin_notes ILIKE $%d)", len(dArgs), len(dArgs), len(dArgs)))
	}
	dw := ""
	if len(dWhere) > 0 {
		dw = "WHERE " + strings.Join(dWhere, " AND ")
	}
	if rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id, title, demand_type, category, status, priority, source_kind, source_ref,
		       votes_count, affected_users, commercial_impact, effort_score, admin_notes,
		       to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI'),
		       to_char(updated_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM ops_demand_items
		%s
		ORDER BY (affected_users * 3.0 + votes_count * 2.0 + commercial_impact * 4.0 - effort_score * 1.5) DESC, updated_at DESC
		LIMIT 200
	`, dw), dArgs...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var it DemandItem
			if rows.Scan(&it.ID, &it.Title, &it.DemandType, &it.Category, &it.Status, &it.Priority,
				&it.SourceKind, &it.SourceRef, &it.VotesCount, &it.AffectedUsers, &it.CommercialImpact,
				&it.EffortScore, &it.AdminNotes, &it.CreatedAt, &it.UpdatedAt) == nil {
				it.PriorityScore = ComputeDemandPriorityScore(it.AffectedUsers, it.VotesCount, it.CommercialImpact, it.EffortScore)
				resp.Demands = append(resp.Demands, it)
			}
		}
	}

	// 4. Recent operational audit history
	if rows, err := s.pool.Query(ctx, `
		SELECT id, to_char(acted_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI:SS'),
		       actor, action, target_type, target_id, summary
		FROM ops_audit_log
		ORDER BY acted_at DESC LIMIT 30
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var a AuditLogRow
			if rows.Scan(&a.ID, &a.ActedAt, &a.Actor, &a.Action, &a.TargetType, &a.TargetID, &a.Summary) == nil {
				resp.RecentAuditLogs = append(resp.RecentAuditLogs, a)
			}
		}
	}

	return resp, nil
}

func (s *Store) UpdateSurvey(ctx context.Context, id int64, status, priority, category, adminNotes string) error {
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case "", "new", "reviewed", "planned", "resolved", "archived":
	default:
		return fmt.Errorf("无效的问卷状态: %s", status)
	}
	priority = strings.ToLower(strings.TrimSpace(priority))
	switch priority {
	case "", "low", "medium", "high":
	default:
		return fmt.Errorf("无效的优先级: %s", priority)
	}
	category = sanitizeTag(category, 40)
	adminNotes = sanitizeTag(adminNotes, 500)
	_, err := s.pool.Exec(ctx, `
		UPDATE studio_survey SET
			status = CASE WHEN $2 <> '' THEN $2 ELSE status END,
			priority = CASE WHEN $3 <> '' THEN $3 ELSE priority END,
			category = CASE WHEN $4 <> '' THEN $4 ELSE category END,
			admin_notes = $5,
			updated_at = NOW()
		WHERE id = $1
	`, id, status, priority, category, adminNotes)
	if err == nil {
		s.RecordAudit(ctx, "admin", "update_survey", "survey", fmt.Sprintf("%d", id), fmt.Sprintf("status=%s priority=%s cat=%s", status, priority, category))
		s.InvalidateCache()
	}
	return err
}

func (s *Store) DeleteSurvey(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM studio_survey WHERE id = $1`, id)
	if err == nil {
		s.RecordAudit(ctx, "admin", "delete_survey", "survey", fmt.Sprintf("%d", id), "deleted survey row (privacy retention)")
		s.InvalidateCache()
	}
	return err
}

func (s *Store) CreateDemandItem(ctx context.Context, it DemandItem) (DemandItem, error) {
	it.Title = sanitizeTag(it.Title, 140)
	if it.Title == "" {
		return it, fmt.Errorf("需求标题不能为空")
	}
	if it.DemandType == "" {
		it.DemandType = "feature"
	}
	if it.Category == "" {
		it.Category = "general"
	}
	if it.Status == "" {
		it.Status = "pending"
	}
	if it.Priority == "" {
		it.Priority = "medium"
	}
	if it.SourceKind == "" {
		it.SourceKind = "manual"
	}
	if it.VotesCount < 1 {
		it.VotesCount = 1
	}
	if it.AffectedUsers < 1 {
		it.AffectedUsers = 1
	}
	if it.CommercialImpact < 1 || it.CommercialImpact > 5 {
		it.CommercialImpact = 3
	}
	if it.EffortScore < 1 || it.EffortScore > 5 {
		it.EffortScore = 3
	}
	it.AdminNotes = sanitizeTag(it.AdminNotes, 500)
	err := s.pool.QueryRow(ctx, `
		INSERT INTO ops_demand_items (
			title, demand_type, category, status, priority, source_kind, source_ref,
			votes_count, affected_users, commercial_impact, effort_score, admin_notes
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI'),
		          to_char(updated_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
	`, it.Title, sanitizeTag(it.DemandType, 32), sanitizeTag(it.Category, 40), sanitizeTag(it.Status, 24),
		sanitizeTag(it.Priority, 16), sanitizeTag(it.SourceKind, 24), sanitizeTag(it.SourceRef, 64),
		it.VotesCount, it.AffectedUsers, it.CommercialImpact, it.EffortScore, it.AdminNotes,
	).Scan(&it.ID, &it.CreatedAt, &it.UpdatedAt)
	if err == nil {
		it.PriorityScore = ComputeDemandPriorityScore(it.AffectedUsers, it.VotesCount, it.CommercialImpact, it.EffortScore)
		s.RecordAudit(ctx, "admin", "create_demand", "demand", fmt.Sprintf("%d", it.ID), it.Title)
		s.InvalidateCache()
	}
	return it, err
}

func (s *Store) UpdateDemandItem(ctx context.Context, it DemandItem) error {
	if it.ID <= 0 {
		return fmt.Errorf("invalid demand id")
	}
	if it.CommercialImpact < 1 || it.CommercialImpact > 5 {
		it.CommercialImpact = 3
	}
	if it.EffortScore < 1 || it.EffortScore > 5 {
		it.EffortScore = 3
	}
	if it.VotesCount < 0 {
		it.VotesCount = 0
	}
	if it.AffectedUsers < 0 {
		it.AffectedUsers = 0
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ops_demand_items SET
			title = CASE WHEN $2 <> '' THEN $2 ELSE title END,
			demand_type = CASE WHEN $3 <> '' THEN $3 ELSE demand_type END,
			category = CASE WHEN $4 <> '' THEN $4 ELSE category END,
			status = CASE WHEN $5 <> '' THEN $5 ELSE status END,
			priority = CASE WHEN $6 <> '' THEN $6 ELSE priority END,
			votes_count = $7,
			affected_users = $8,
			commercial_impact = $9,
			effort_score = $10,
			admin_notes = $11,
			updated_at = NOW()
		WHERE id = $1
	`, it.ID, sanitizeTag(it.Title, 140), sanitizeTag(it.DemandType, 32), sanitizeTag(it.Category, 40),
		sanitizeTag(it.Status, 24), sanitizeTag(it.Priority, 16),
		it.VotesCount, it.AffectedUsers, it.CommercialImpact, it.EffortScore, sanitizeTag(it.AdminNotes, 500))
	if err == nil {
		s.RecordAudit(ctx, "admin", "update_demand", "demand", fmt.Sprintf("%d", it.ID), fmt.Sprintf("status=%s votes=%d", it.Status, it.VotesCount))
		s.InvalidateCache()
	}
	return err
}

func (s *Store) DeleteDemandItem(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM ops_demand_items WHERE id = $1`, id)
	if err == nil {
		s.RecordAudit(ctx, "admin", "delete_demand", "demand", fmt.Sprintf("%d", id), "deleted demand item")
		s.InvalidateCache()
	}
	return err
}
