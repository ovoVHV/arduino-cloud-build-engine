package analytics

import (
	"context"
	"fmt"
	"strings"
)

// ========== Module 5: Boards & Toolchain Analysis ==========

type BoardStatRow struct {
	BaseFQBN         string  `json:"base_fqbn"`
	BoardName        string  `json:"board_name"`
	ArchPool         string  `json:"arch_pool"`
	UniqueUsers      int64   `json:"unique_users"`
	Builds           int64   `json:"builds"`
	Succeeded        int64   `json:"succeeded"`
	Failed           int64   `json:"failed"`
	SuccessRate      float64 `json:"success_rate"`
	FailRate         float64 `json:"fail_rate"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
	P50CompileMS     int64   `json:"p50_compile_ms"`
	P95CompileMS     int64   `json:"p95_compile_ms"`
	SplitLinkCount   int64   `json:"split_link_count"`
	StandardLinkCnt  int64   `json:"standard_link_count"`
	SplitLinkPct     float64 `json:"split_link_pct"`
	FlashStarts      int64   `json:"flash_starts"`
	FlashSuccesses   int64   `json:"flash_successes"`
	FlashSuccessRate float64 `json:"flash_success_rate"`
}

type ArchShareRow struct {
	ArchPool    string  `json:"arch_pool"`
	Label       string  `json:"label"`
	Builds      int64   `json:"builds"`
	UniqueUsers int64   `json:"unique_users"`
	SharePct    float64 `json:"share_pct"`
	SuccessRate float64 `json:"success_rate"`
}

type CoreVersionRow struct {
	CoreVersion string  `json:"core_version"`
	Builds      int64   `json:"builds"`
	UniqueUsers int64   `json:"unique_users"`
	SharePct    float64 `json:"share_pct"`
	SuccessRate float64 `json:"success_rate"`
	P95MS       int64   `json:"p95_ms"`
}

type BoardOptionRow struct {
	BaseFQBN       string  `json:"base_fqbn"`
	BoardName      string  `json:"board_name"`
	OptionsSummary string  `json:"options_summary"`
	Builds         int64   `json:"builds"`
	UniqueUsers    int64   `json:"unique_users"`
	SuccessRate    float64 `json:"success_rate"`
}

type BoardLatencyPoint struct {
	Day       string `json:"day"`
	Label     string `json:"label"`
	AllP50MS  int64  `json:"all_p50_ms"`
	AllP95MS  int64  `json:"all_p95_ms"`
	AVRP95MS  int64  `json:"avr_p95_ms"`
	XtenP95MS int64  `json:"xtensa_p95_ms"`
	RiscP95MS int64  `json:"riscv_p95_ms"`
}

type BoardDemandRow struct {
	BoardText string `json:"board_text"`
	Source    string `json:"source"`
	Count     int64  `json:"count"`
	LatestAt  string `json:"latest_at"`
}

type BoardsResponse struct {
	Range           DateRange           `json:"range"`
	TrafficMode     string              `json:"traffic_mode"`
	TotalBuilds     int64               `json:"total_builds"`
	SplitLinkTotal  int64               `json:"split_link_total"`
	StandardTotal   int64               `json:"standard_link_total"`
	CacheHitTotal   int64               `json:"cache_hit_total"`
	SplitLinkPct    float64             `json:"split_link_pct"`
	Boards          []BoardStatRow      `json:"boards"`
	ArchShare       []ArchShareRow      `json:"arch_share"`
	CoreVersions    []CoreVersionRow    `json:"core_versions"`
	PopularOptions  []BoardOptionRow    `json:"popular_options"`
	LatencyTrend    []BoardLatencyPoint `json:"latency_trend"`
	NewBoardDemands []BoardDemandRow    `json:"new_board_demands"`
}

func FriendlyArchPool(arch string) string {
	switch strings.ToLower(arch) {
	case "stm32":
		return "STM32 (Blue Pill)"
	case "avr":
		return "AVR (Uno / Nano / Mega)"
	case "xtensa", "esp32_xtensa":
		return "Xtensa (ESP32 / S2 / S3)"
	case "riscv", "esp32_riscv":
		return "RISC-V (ESP32-C3 / C5 / C6)"
	default:
		if arch == "" {
			return "未知架构"
		}
		return arch
	}
}

func (s *Store) QueryBoards(ctx context.Context, dr DateRange, tf TrafficFilterMode) (BoardsResponse, error) {
	classes := tf.Classes()
	resp := BoardsResponse{
		Range:           dr,
		TrafficMode:     string(tf),
		Boards:          []BoardStatRow{},
		ArchShare:       []ArchShareRow{},
		CoreVersions:    []CoreVersionRow{},
		PopularOptions:  []BoardOptionRow{},
		LatencyTrend:    []BoardLatencyPoint{},
		NewBoardDemands: []BoardDemandRow{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Board leaderboard
	if rows, err := s.pool.Query(ctx, `
		SELECT base_fqbn,
		       COALESCE(MAX(arch_pool), '') AS arch,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*)::bigint AS total,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status = 'failed')::bigint AS fail,
		       COUNT(*) FILTER (WHERE cache_hit)::bigint AS hit,
		       COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p50,
		       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p95,
		       COUNT(*) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND link_mode = 'split-link')::bigint AS split_c,
		       COUNT(*) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND link_mode <> 'split-link')::bigint AS std_c,
		       COUNT(*) FILTER (WHERE flash_started)::bigint AS fstart,
		       COUNT(*) FILTER (WHERE flash_succeeded)::bigint AS fok
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY base_fqbn
		ORDER BY total DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r BoardStatRow
			var hit int64
			if rows.Scan(&r.BaseFQBN, &r.ArchPool, &r.UniqueUsers, &r.Builds, &r.Succeeded, &r.Failed, &hit,
				&r.P50CompileMS, &r.P95CompileMS, &r.SplitLinkCount, &r.StandardLinkCnt, &r.FlashStarts, &r.FlashSuccesses) == nil {
				r.BoardName = FriendlyBoardName(r.BaseFQBN)
				r.SuccessRate = safePct(r.Succeeded, r.Succeeded+r.Failed)
				r.FailRate = safePct(r.Failed, r.Succeeded+r.Failed)
				r.CacheHitRate = safePct(hit, r.Succeeded)
				r.SplitLinkPct = safePct(r.SplitLinkCount, r.SplitLinkCount+r.StandardLinkCnt)
				r.FlashSuccessRate = safePct(r.FlashSuccesses, r.FlashStarts)
				resp.TotalBuilds += r.Builds
				resp.SplitLinkTotal += r.SplitLinkCount
				resp.StandardTotal += r.StandardLinkCnt
				resp.CacheHitTotal += hit
				resp.Boards = append(resp.Boards, r)
			}
		}
	}
	resp.SplitLinkPct = safePct(resp.SplitLinkTotal, resp.SplitLinkTotal+resp.StandardTotal)

	// 2. Arch pool share
	if rows, err := s.pool.Query(ctx, `
		SELECT arch_pool,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY arch_pool
		ORDER BY cnt DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r ArchShareRow
			var ok, fin int64
			if rows.Scan(&r.ArchPool, &r.Builds, &r.UniqueUsers, &ok, &fin) == nil {
				r.Label = FriendlyArchPool(r.ArchPool)
				r.SharePct = safePct(r.Builds, resp.TotalBuilds)
				r.SuccessRate = safePct(ok, fin)
				resp.ArchShare = append(resp.ArchShare, r)
			}
		}
	}

	// 3. ESP32 Core version distribution
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(core_version,''), '默认(AVR/未指定)') AS cv,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin,
		       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p95
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		  AND base_fqbn LIKE 'esp32:%'
		GROUP BY cv
		ORDER BY cnt DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		var espTot int64
		for rows.Next() {
			var r CoreVersionRow
			var ok, fin int64
			if rows.Scan(&r.CoreVersion, &r.Builds, &r.UniqueUsers, &ok, &fin, &r.P95MS) == nil {
				r.SuccessRate = safePct(ok, fin)
				espTot += r.Builds
				resp.CoreVersions = append(resp.CoreVersions, r)
			}
		}
		for i := range resp.CoreVersions {
			resp.CoreVersions[i].SharePct = safePct(resp.CoreVersions[i].Builds, espTot)
		}
	}

	// 4. Flash / PSRAM / Partition / Options popularity
	if rows, err := s.pool.Query(ctx, `
		SELECT base_fqbn,
		       COALESCE(NULLIF(options_summary,''), '默认配置') AS opt,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY base_fqbn, opt
		ORDER BY cnt DESC LIMIT 25
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r BoardOptionRow
			var ok, fin int64
			if rows.Scan(&r.BaseFQBN, &r.OptionsSummary, &r.Builds, &r.UniqueUsers, &ok, &fin) == nil {
				r.BoardName = FriendlyBoardName(r.BaseFQBN)
				r.SuccessRate = safePct(ok, fin)
				resp.PopularOptions = append(resp.PopularOptions, r)
			}
		}
	}

	// 5. Daily compile latency trend by arch
	if rows, err := s.pool.Query(ctx, `
		WITH days AS (
			SELECT generate_series($1::date, $2::date, interval '1 day')::date AS d
		),
		agg AS (
			SELECT bj_day AS d,
			       COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p50,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint AS p95,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND arch_pool = 'avr'), 0)::bigint AS avr95,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND arch_pool = 'xtensa'), 0)::bigint AS xt95,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND arch_pool = 'riscv'), 0)::bigint AS rv95
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY bj_day
		)
		SELECT to_char(days.d, 'YYYY-MM-DD'), to_char(days.d, 'MM-DD'),
		       COALESCE(a.p50, 0), COALESCE(a.p95, 0), COALESCE(a.avr95, 0), COALESCE(a.xt95, 0), COALESCE(a.rv95, 0)
		FROM days LEFT JOIN agg a ON a.d = days.d
		ORDER BY days.d ASC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pt BoardLatencyPoint
			if rows.Scan(&pt.Day, &pt.Label, &pt.AllP50MS, &pt.AllP95MS, &pt.AVRP95MS, &pt.XtenP95MS, &pt.RiscP95MS) == nil {
				resp.LatencyTrend = append(resp.LatencyTrend, pt)
			}
		}
	}

	// 6. New board demand ranking (from studio_survey.board_model + ops_demand_items where demand_type='board')
	if rows, err := s.pool.Query(ctx, `
		WITH raw_demands AS (
			SELECT trim(board_model) AS txt, '用户问卷' AS src, created_at
			FROM studio_survey
			WHERE trim(board_model) <> ''
			UNION ALL
			SELECT trim(title) AS txt, '需求池' AS src, updated_at
			FROM ops_demand_items
			WHERE demand_type = 'board' AND status <> 'declined'
		)
		SELECT txt, MAX(src), COUNT(*)::bigint,
		       to_char(MAX(created_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM raw_demands
		GROUP BY txt
		ORDER BY COUNT(*) DESC, MAX(created_at) DESC
		LIMIT 20
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var d BoardDemandRow
			if rows.Scan(&d.BoardText, &d.Source, &d.Count, &d.LatestAt) == nil {
				resp.NewBoardDemands = append(resp.NewBoardDemands, d)
			}
		}
	}

	return resp, nil
}

// ========== Module 6: Library Ecosystem & Missing Libraries ==========

type LibraryUsageRow struct {
	Library     string   `json:"library"`
	Builds      int64    `json:"builds"`
	UniqueUsers int64    `json:"unique_users"`
	PrevBuilds  int64    `json:"prev_builds"`
	GrowthPct   *float64 `json:"growth_pct"`
	SuccessRate float64  `json:"success_rate"`
}

// MissingHeaderRow ALWAYS exposes total_failures, unique_users, and unique_builds side-by-side
// to prevent one user failing 50 times on the same sketch from skewing library priorities.
type MissingHeaderRow struct {
	Header         string   `json:"header"`
	Category       string   `json:"category"`
	CategoryLabel  string   `json:"category_label"`
	TotalFailures  int64    `json:"total_failures"`
	UniqueUsers    int64    `json:"unique_users"`
	UniqueBuilds   int64    `json:"unique_builds"`
	AffectedBoards []string `json:"affected_boards"`
	LastSeen       string   `json:"last_seen"`
}

type FailureCategoryRow struct {
	Category      string  `json:"category"`
	Label         string  `json:"label"`
	TotalFailures int64   `json:"total_failures"`
	UniqueUsers   int64   `json:"unique_users"`
	UniqueBuilds  int64   `json:"unique_builds"`
	SharePct      float64 `json:"share_pct"`
}

type LibBoardComboRow struct {
	Library     string  `json:"library"`
	BaseFQBN    string  `json:"base_fqbn"`
	BoardName   string  `json:"board_name"`
	Builds      int64   `json:"builds"`
	UniqueUsers int64   `json:"unique_users"`
	SuccessRate float64 `json:"success_rate"`
}

type LibraryRequestItem struct {
	ID            int64  `json:"id"`
	LibraryName   string `json:"library_name"`
	NormalizedKey string `json:"normalized_key"`
	Board         string `json:"board"`
	CoreVersion   string `json:"core_version"`
	RepoURL       string `json:"repo_url"`
	Note          string `json:"note"`
	Contact       string `json:"contact"`
	Status        string `json:"status"`
	Priority      string `json:"priority"`
	AdminNotes    string `json:"admin_notes"`
	TrafficClass  string `json:"traffic_class"`
	MergedIntoID  *int64 `json:"merged_into_id,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

type LibraryRequestGroup struct {
	NormalizedKey string   `json:"normalized_key"`
	CanonicalName string   `json:"canonical_name"`
	CanonicalID   int64    `json:"canonical_id"`
	RequestCount  int64    `json:"request_count"`
	MergedCount   int64    `json:"merged_count"`
	Status        string   `json:"status"`
	Priority      string   `json:"priority"`
	Boards        []string `json:"boards"`
	MissingUsers  int64    `json:"missing_header_users"` // cross-referenced from build failures!
	HeatScore     float64  `json:"heat_score"`
	LatestAt      string   `json:"latest_at"`
}

type LibrariesResponse struct {
	Range               DateRange             `json:"range"`
	TrafficMode         string                `json:"traffic_mode"`
	TopLibraries        []LibraryUsageRow     `json:"top_libraries"`
	MissingHeaders      []MissingHeaderRow    `json:"missing_headers"`
	IncompatibleIssues  []MissingHeaderRow    `json:"incompatible_issues"`
	FailureCategories   []FailureCategoryRow  `json:"failure_categories"`
	LibBoardMatrix      []LibBoardComboRow    `json:"lib_board_matrix"`
	RequestGroups       []LibraryRequestGroup `json:"request_groups"`
	Requests            []LibraryRequestItem  `json:"requests"`
	TotalRequests       int64                 `json:"total_requests"`
}

func (s *Store) QueryLibraries(ctx context.Context, dr DateRange, tf TrafficFilterMode, reqStatus, reqSearch string) (LibrariesResponse, error) {
	classes := tf.Classes()
	cmpRange := ResolveCompareRange(dr, "previous")
	resp := LibrariesResponse{
		Range:              dr,
		TrafficMode:        string(tf),
		TopLibraries:       []LibraryUsageRow{},
		MissingHeaders:     []MissingHeaderRow{},
		IncompatibleIssues: []MissingHeaderRow{},
		FailureCategories:  []FailureCategoryRow{},
		LibBoardMatrix:     []LibBoardComboRow{},
		RequestGroups:      []LibraryRequestGroup{},
		Requests:           []LibraryRequestItem{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Top libraries with growth vs previous equal window
	if rows, err := s.pool.Query(ctx, `
		WITH cur AS (
			SELECT lib,
			       COUNT(*)::bigint AS builds,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
			       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
			       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin
			FROM analytics_build_facts, unnest(libraries) AS lib
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($5)
			GROUP BY lib
		),
		prev AS (
			SELECT lib, COUNT(*)::bigint AS builds
			FROM analytics_build_facts, unnest(libraries) AS lib
			WHERE bj_day BETWEEN $3::date AND $4::date AND traffic_class = ANY($5)
			GROUP BY lib
		)
		SELECT c.lib, c.builds, c.u, COALESCE(p.builds, 0), c.ok, c.fin
		FROM cur c LEFT JOIN prev p ON p.lib = c.lib
		ORDER BY c.builds DESC, c.u DESC
		LIMIT 40
	`, dr.StartDay, dr.EndDay, cmpRange.StartDay, cmpRange.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r LibraryUsageRow
			var ok, fin int64
			if rows.Scan(&r.Library, &r.Builds, &r.UniqueUsers, &r.PrevBuilds, &ok, &fin) == nil {
				r.SuccessRate = safePct(ok, fin)
				if r.PrevBuilds > 0 {
					g := round1(float64(r.Builds-r.PrevBuilds) * 100.0 / float64(r.PrevBuilds))
					r.GrowthPct = &g
				}
				resp.TopLibraries = append(resp.TopLibraries, r)
			}
		}
	}

	// 2. Failure category breakdown (total_failures + unique_users + unique_builds!)
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(failure_category,''), 'other') AS cat,
		       COUNT(*)::bigint AS tot,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS uniq_u,
		       COUNT(DISTINCT error_fingerprint) FILTER (WHERE error_fingerprint <> '')::bigint AS uniq_b
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND status = 'failed'
		GROUP BY cat
		ORDER BY uniq_u DESC, tot DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		var sumFail int64
		for rows.Next() {
			var r FailureCategoryRow
			if rows.Scan(&r.Category, &r.TotalFailures, &r.UniqueUsers, &r.UniqueBuilds) == nil {
				r.Label = FriendlyFailureCategory(r.Category)
				sumFail += r.TotalFailures
				resp.FailureCategories = append(resp.FailureCategories, r)
			}
		}
		for i := range resp.FailureCategories {
			resp.FailureCategories[i].SharePct = safePct(resp.FailureCategories[i].TotalFailures, sumFail)
		}
	}

	// 3. Missing headers leaderboard (genuinely missing vs wrong_board, strictly showing total_failures + unique_users + unique_builds)
	missingByNorm := map[string]int64{}
	if rows, err := s.pool.Query(ctx, `
		SELECT missing_header, failure_category,
		       COUNT(*)::bigint AS tot,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS uniq_u,
		       COUNT(DISTINCT error_fingerprint) FILTER (WHERE error_fingerprint <> '')::bigint AS uniq_b,
		       array_agg(DISTINCT base_fqbn) AS boards,
		       to_char(MAX(created_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND status = 'failed'
		  AND missing_header <> ''
		GROUP BY missing_header, failure_category
		ORDER BY uniq_u DESC, uniq_b DESC, tot DESC
		LIMIT 40
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r MissingHeaderRow
			if rows.Scan(&r.Header, &r.Category, &r.TotalFailures, &r.UniqueUsers, &r.UniqueBuilds, &r.AffectedBoards, &r.LastSeen) == nil {
				r.CategoryLabel = FriendlyFailureCategory(r.Category)
				norm := NormalizeLibraryKey(strings.TrimSuffix(strings.TrimSuffix(r.Header, ".hpp"), ".h"))
				if norm != "" {
					missingByNorm[norm] += r.UniqueUsers
				}
				resp.MissingHeaders = append(resp.MissingHeaders, r)
			}
		}
	}

	// 4. Incompatible libraries / board-arch-version mismatch rankings
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(missing_header,''), array_to_string(libraries, ', '), '(未提取库名)') AS subject,
		       failure_category,
		       COUNT(*)::bigint AS tot,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS uniq_u,
		       COUNT(DISTINCT error_fingerprint) FILTER (WHERE error_fingerprint <> '')::bigint AS uniq_b,
		       array_agg(DISTINCT base_fqbn) AS boards,
		       to_char(MAX(created_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND status = 'failed'
		  AND failure_category IN ('wrong_board', 'arch_incompatible', 'version_incompatible')
		GROUP BY subject, failure_category
		ORDER BY uniq_u DESC, tot DESC
		LIMIT 30
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r MissingHeaderRow
			if rows.Scan(&r.Header, &r.Category, &r.TotalFailures, &r.UniqueUsers, &r.UniqueBuilds, &r.AffectedBoards, &r.LastSeen) == nil {
				r.CategoryLabel = FriendlyFailureCategory(r.Category)
				resp.IncompatibleIssues = append(resp.IncompatibleIssues, r)
			}
		}
	}

	// 5. Library × Board matrix
	if rows, err := s.pool.Query(ctx, `
		SELECT lib, base_fqbn,
		       COUNT(*)::bigint AS cnt,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
		       COUNT(*) FILTER (WHERE status IN ('succeeded','failed'))::bigint AS fin
		FROM analytics_build_facts, unnest(libraries) AS lib
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY lib, base_fqbn
		ORDER BY cnt DESC LIMIT 30
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r LibBoardComboRow
			var ok, fin int64
			if rows.Scan(&r.Library, &r.BaseFQBN, &r.Builds, &r.UniqueUsers, &ok, &fin) == nil {
				r.BoardName = FriendlyBoardName(r.BaseFQBN)
				r.SuccessRate = safePct(ok, fin)
				resp.LibBoardMatrix = append(resp.LibBoardMatrix, r)
			}
		}
	}

	// 6. Deduplicated library request demand groups (ranked by transparent heat_score!)
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(normalized_key,''), lower(library_name)) AS nkey,
		       MIN(id)::bigint AS canon_id,
		       (array_agg(library_name ORDER BY id ASC))[1] AS canon_name,
		       COUNT(*)::bigint AS total_cnt,
		       COUNT(*) FILTER (WHERE merged_into_id IS NOT NULL)::bigint AS merged_cnt,
		       (array_agg(status ORDER BY updated_at DESC))[1] AS latest_status,
		       (array_agg(priority ORDER BY updated_at DESC))[1] AS latest_prio,
		       array_agg(DISTINCT board_fqbn) FILTER (WHERE board_fqbn <> '') AS boards,
		       to_char(MAX(created_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM library_requests
		GROUP BY nkey
		ORDER BY total_cnt DESC, MAX(created_at) DESC
		LIMIT 50
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var g LibraryRequestGroup
			if rows.Scan(&g.NormalizedKey, &g.CanonicalID, &g.CanonicalName, &g.RequestCount, &g.MergedCount,
				&g.Status, &g.Priority, &g.Boards, &g.LatestAt) == nil {
				if g.Boards == nil {
					g.Boards = []string{}
				}
				g.MissingUsers = missingByNorm[g.NormalizedKey]
				prioBonus := 0.0
				switch g.Priority {
				case "high":
					prioBonus = 5.0
				case "medium":
					prioBonus = 2.0
				}
				// Transparent demand heat score: user_requests*4 + missing_header_unique_users*3 + priority_bonus
				g.HeatScore = round1(float64(g.RequestCount)*4.0 + float64(g.MissingUsers)*3.0 + prioBonus)
				resp.RequestGroups = append(resp.RequestGroups, g)
			}
		}
	}

	// 7. Individual library requests table (searchable & filterable)
	reqStatus = strings.ToLower(strings.TrimSpace(reqStatus))
	reqSearch = strings.TrimSpace(reqSearch)
	var where []string
	var args []any
	if reqStatus != "" && reqStatus != "all" {
		args = append(args, reqStatus)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	if reqSearch != "" {
		args = append(args, "%"+reqSearch+"%")
		where = append(where, fmt.Sprintf("(library_name ILIKE $%d OR board_fqbn ILIKE $%d OR core_version ILIKE $%d OR notes ILIKE $%d OR admin_notes ILIKE $%d)",
			len(args), len(args), len(args), len(args), len(args)))
	}
	wSQL := ""
	if len(where) > 0 {
		wSQL = "WHERE " + strings.Join(where, " AND ")
	}
	if rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id, library_name, normalized_key, board_fqbn, core_version, repo_url, notes, contact,
		       status, priority, admin_notes, traffic_class, merged_into_id,
		       to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI'),
		       to_char(updated_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM library_requests
		%s
		ORDER BY created_at DESC LIMIT 200
	`, wSQL), args...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var it LibraryRequestItem
			if rows.Scan(&it.ID, &it.LibraryName, &it.NormalizedKey, &it.Board, &it.CoreVersion, &it.RepoURL, &it.Note, &it.Contact,
				&it.Status, &it.Priority, &it.AdminNotes, &it.TrafficClass, &it.MergedIntoID, &it.CreatedAt, &it.UpdatedAt) == nil {
				resp.Requests = append(resp.Requests, it)
			}
		}
	}
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM library_requests`).Scan(&resp.TotalRequests)

	return resp, nil
}

func (s *Store) UpdateLibraryRequest(ctx context.Context, id int64, status, priority, adminNotes string) error {
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case "", "pending", "reviewing", "supported", "declined":
	default:
		return fmt.Errorf("无效的状态: %s", status)
	}
	priority = strings.ToLower(strings.TrimSpace(priority))
	switch priority {
	case "", "low", "medium", "high":
	default:
		return fmt.Errorf("无效的优先级: %s", priority)
	}
	adminNotes = sanitizeTag(adminNotes, 500)
	_, err := s.pool.Exec(ctx, `
		UPDATE library_requests SET
			status = CASE WHEN $2 <> '' THEN $2 ELSE status END,
			priority = CASE WHEN $3 <> '' THEN $3 ELSE priority END,
			admin_notes = $4,
			updated_at = NOW()
		WHERE id = $1
	`, id, status, priority, adminNotes)
	if err == nil {
		s.RecordAudit(ctx, "admin", "update_library_request", "library_request", fmt.Sprintf("%d", id), fmt.Sprintf("status=%s priority=%s", status, priority))
		s.InvalidateCache()
	}
	return err
}

func (s *Store) MergeLibraryRequests(ctx context.Context, normalizedKey string, canonicalID int64) (int64, error) {
	normalizedKey = NormalizeLibraryKey(normalizedKey)
	if normalizedKey == "" || canonicalID <= 0 {
		return 0, fmt.Errorf("invalid merge parameters")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE library_requests
		SET merged_into_id = $1, updated_at = NOW()
		WHERE normalized_key = $2 AND id <> $1 AND merged_into_id IS NULL
	`, canonicalID, normalizedKey)
	if err != nil {
		return 0, err
	}
	s.RecordAudit(ctx, "admin", "merge_library_requests", "library_request", fmt.Sprintf("%d", canonicalID), fmt.Sprintf("merged %d duplicates for key=%s", tag.RowsAffected(), normalizedKey))
	s.InvalidateCache()
	return tag.RowsAffected(), nil
}

func (s *Store) DeleteLibraryRequest(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM library_requests WHERE id = $1`, id)
	if err == nil {
		s.RecordAudit(ctx, "admin", "delete_library_request", "library_request", fmt.Sprintf("%d", id), "deleted library request")
		s.InvalidateCache()
	}
	return err
}
