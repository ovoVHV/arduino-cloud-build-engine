package analytics

import (
	"context"
	"fmt"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/buildtrace"
)

// ========== Build Audit & AI / Traffic Attribution Center ==========

type TrafficClassAuditRow struct {
	TrafficClass   string  `json:"traffic_class"`
	Label          string  `json:"label"`
	Description    string  `json:"description"`
	Builds         int64   `json:"builds"`
	Succeeded      int64   `json:"succeeded"`
	Failed         int64   `json:"failed"`
	SuccessRate    float64 `json:"success_rate"`
	NoCacheBuilds  int64   `json:"no_cache_builds"`
	CacheHits      int64   `json:"cache_hits"`
	ComputeSec     float64 `json:"compute_sec"`
	Visitors       int64   `json:"visitors"`
	Downloads      int64   `json:"downloads"`
	FlashSuccesses int64   `json:"flash_successes"`
	SharePct       float64 `json:"share_pct"`
}

type BuildAuditRow struct {
	Stages *buildtrace.Stages `json:"compile_stages,omitempty"`
	JobID          string   `json:"job_id"`
	JobShort       string   `json:"job_short"`
	CreatedAt      string   `json:"created_at"`
	BJDay          string   `json:"bj_day"`
	TrafficClass   string   `json:"traffic_class"`
	TrafficLabel   string   `json:"traffic_label"`
	VisitorID      string   `json:"visitor_id"`
	VisitorShort   string   `json:"visitor_short"`
	OwnerShort     string   `json:"owner_short"`
	BaseFQBN       string   `json:"base_fqbn"`
	BoardName      string   `json:"board_name"`
	ArchPool       string   `json:"arch_pool"`
	ArchLabel      string   `json:"arch_label"`
	CoreVersion    string   `json:"core_version"`
	OptionsSummary string   `json:"options_summary"`
	Status         string   `json:"status"`
	NoCache        bool     `json:"no_cache"`
	CacheHit       bool     `json:"cache_hit"`
	StandardLink   bool     `json:"standard_link"`
	LinkMode       string   `json:"link_mode"`
	LinkModeLabel  string   `json:"link_mode_label"`
	LinkReason     string   `json:"link_reason"`
	PCHClass       string   `json:"pch_class"`
	PCHLabel       string   `json:"pch_label"`
	CompileMS      int      `json:"compile_ms"`
	QueueMS        int      `json:"queue_ms"`
	PrepareMS      int      `json:"prepare_ms"`
	GateMS         int      `json:"gate_ms"`
	PublishMS      int      `json:"publish_ms"`
	E2EMS          int      `json:"e2e_ms"`
	FirmwareSize   int      `json:"firmware_size"`
	FlashBytes     int      `json:"flash_bytes"`
	RAMBytes       int      `json:"ram_bytes"`
	Libraries      []string `json:"libraries"`
	FailureCat     string   `json:"failure_category"`
	FailureLabel   string   `json:"failure_label"`
	MissingHeader  string   `json:"missing_header"`
	LogExcerpt     string   `json:"log_excerpt"`
	LogNote        string   `json:"log_note,omitempty"`
	Downloaded     bool     `json:"downloaded"`
	DownloadCount  int      `json:"download_count"`
	FlashStarted   bool     `json:"flash_started"`
	FlashSucceeded bool     `json:"flash_succeeded"`
	FlashFailed    bool     `json:"flash_failed"`
	DeviceType     string   `json:"device_type"`
	OSFamily       string   `json:"os_family"`
	BrowserFamily  string   `json:"browser_family"`
	Channel        string   `json:"channel"`
	ChannelLabel   string   `json:"channel_label"`
	Backfilled     bool     `json:"backfilled"`
	Signals        []string `json:"signals"`
}

type VisitorAuditRow struct {
	VisitorID      string   `json:"visitor_id"`
	VisitorShort   string   `json:"visitor_short"`
	TrafficClass   string   `json:"traffic_class"`
	TrafficLabel   string   `json:"traffic_label"`
	DeviceSummary  string   `json:"device_summary"`
	ChannelLabel   string   `json:"channel_label"`
	Builds         int64    `json:"builds"`
	Succeeded      int64    `json:"succeeded"`
	Failed         int64    `json:"failed"`
	SuccessRate    float64  `json:"success_rate"`
	NoCacheBuilds  int64    `json:"no_cache_builds"`
	CacheHits      int64    `json:"cache_hits"`
	Pageviews      int64    `json:"pageviews"`
	Downloads      int64    `json:"downloads"`
	FlashSuccesses int64    `json:"flash_successes"`
	ComputeSec     float64  `json:"compute_sec"`
	FirstSeen      string   `json:"first_seen"`
	LastSeen       string   `json:"last_seen"`
	Boards         []string `json:"boards"`
	HintTag        string   `json:"hint_tag"`
}

type BuildAuditFilter struct {
	TrafficClass string // optional single-class override; empty respects TrafficFilterMode
	Status       string // all | succeeded | failed | cancelled
	Board        string // optional base_fqbn
	NoCacheOnly  bool
	VisitorJob   string // resolve the exact visitor from an existing job, not a display prefix
	Query        string
	Limit        int
}

type BuildAuditResponse struct {
	Range           DateRange              `json:"range"`
	TrafficMode     string                 `json:"traffic_mode"`
	TotalMatched    int64                  `json:"total_matched"`
	ClassBreakdown  []TrafficClassAuditRow `json:"class_breakdown"`
	TotalAllBuilds  int64                  `json:"total_all_builds"`
	RealBuilds      int64                  `json:"real_builds"`
	AITestBuilds    int64                  `json:"ai_test_builds"`
	AutoTestBuilds  int64                  `json:"auto_test_builds"`
	InternalBuilds  int64                  `json:"internal_builds"`
	TotalComputeSec float64                `json:"total_compute_sec"`
	TestComputePct  float64                `json:"test_compute_pct"`
	Builds          []BuildAuditRow        `json:"builds"`
	VisitorClusters []VisitorAuditRow      `json:"visitor_clusters"`
	AvailableBoards []string               `json:"available_boards"`
}

type ReclassifyResult struct {
	Scope          string   `json:"scope"`
	TargetID       string   `json:"target_id"`
	NewClass       string   `json:"new_class"`
	FactsUpdated   int64    `json:"facts_updated"`
	EventsUpdated  int64    `json:"events_updated"`
	DaysRefreshed  []string `json:"days_refreshed"`
}

func FriendlyTrafficClassDesc(tc string) string {
	switch tc {
	case string(TrafficExternal):
		return "普通开发者通过浏览器正常访问与编译（默认纳入经营统计）"
	case string(TrafficAITest):
		return "由 AI 代理（Antigravity / Codex / Claude 等）通过专用链接、签名 Token 或 AI UA 发起的测试"
	case string(TrafficAutomatedTest):
		return "无头浏览器（Playwright/HeadlessChrome）、回归脚本、curl/Python 自动化与压力测试"
	case string(TrafficAdminInternal):
		return "站长/管理员开启「内部标记」后在浏览器进行的自测与调试"
	case string(TrafficWarmup):
		return "提前预编译热门库与 PCH 缓存的系统预热任务"
	case string(TrafficBot):
		return "搜索引擎爬虫与监控安全扫描器"
	case string(TrafficHealthCheck):
		return "服务存活与就绪状态健康检查"
	case string(TrafficHistoricalUncertain):
		return "2026-12-20 运营系统上线前已存在的历史编译，当时未记录访问归因"
	default:
		return "未分类流量"
	}
}

func FriendlyArchLabel(pool string) string {
	switch pool {
	case "stm32":
		return "STM32 Cortex-M3"
	case "avr":
		return "AVR 8位芯片"
	case "esp32_xtensa":
		return "ESP32 Xtensa"
	case "esp32_riscv":
		return "ESP32 RISC-V"
	default:
		if pool == "" {
			return "其他"
		}
		return pool
	}
}

func FriendlyLinkModeLabel(mode string, cacheHit bool) string {
	if cacheHit || mode == "cache" {
		return "缓存秒出"
	}
	switch mode {
	case "split-link":
		return "分体加速 (Split-Link)"
	case "standard", "":
		return "标准全链接"
	default:
		return mode
	}
}

func FriendlyPCHLabel(pch string) string {
	switch {
	case pch == "", pch == "none":
		return "无预编译头"
	case pch == "static":
		return "静态预编译头 (static)"
	case pch == "core":
		return "核心预编译头 (core)"
	case pch == "wifi_http":
		return "WiFi 预编译头"
	case pch == "iot_full":
		return "全量 IoT 预编译头"
	case strings.HasPrefix(pch, "dyn:"):
		return "动态重库 PCH (" + strings.TrimPrefix(pch, "dyn:") + ")"
	default:
		return pch
	}
}

func shortID(id string, n int) string {
	if len(id) <= n {
		return id
	}
	return id[:n]
}

// QueryBuildAudit returns the complete all-class traffic split, detailed per-build audit log,
// and visitor-level clusters so the operator can clearly distinguish real users vs AI/automated tests.
func (s *Store) QueryBuildAudit(ctx context.Context, dr DateRange, tf TrafficFilterMode, f BuildAuditFilter) (BuildAuditResponse, error) {
	resp := BuildAuditResponse{
		Range:           dr,
		TrafficMode:     string(tf),
		ClassBreakdown:  []TrafficClassAuditRow{},
		Builds:          []BuildAuditRow{},
		VisitorClusters: []VisitorAuditRow{},
		AvailableBoards: []string{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}

	// 1. Unfiltered all-class breakdown for this date range so admin always sees real vs AI vs automated clearly!
	if rows, err := s.pool.Query(ctx, `
		WITH b AS (
			SELECT traffic_class,
			       COUNT(*)::bigint AS builds,
			       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
			       COUNT(*) FILTER (WHERE status = 'failed')::bigint AS fail,
			       COUNT(*) FILTER (WHERE no_cache)::bigint AS nocache,
			       COUNT(*) FILTER (WHERE cache_hit)::bigint AS hits,
			       COALESCE(SUM(compile_ms), 0)::bigint AS cms,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS vis,
			       COUNT(*) FILTER (WHERE downloaded)::bigint AS dl,
			       COUNT(*) FILTER (WHERE flash_succeeded)::bigint AS fl
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date
			GROUP BY traffic_class
		),
		v AS (
			SELECT traffic_class, COUNT(DISTINCT visitor_id)::bigint AS vis
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date
			GROUP BY traffic_class
		)
		SELECT COALESCE(b.traffic_class, v.traffic_class) AS tc,
		       COALESCE(b.builds, 0), COALESCE(b.ok, 0), COALESCE(b.fail, 0),
		       COALESCE(b.nocache, 0), COALESCE(b.hits, 0), COALESCE(b.cms, 0),
		       GREATEST(COALESCE(b.vis, 0), COALESCE(v.vis, 0)),
		       COALESCE(b.dl, 0), COALESCE(b.fl, 0)
		FROM b FULL OUTER JOIN v ON b.traffic_class = v.traffic_class
		ORDER BY COALESCE(b.builds, 0) DESC, GREATEST(COALESCE(b.vis, 0), COALESCE(v.vis, 0)) DESC
	`, dr.StartDay, dr.EndDay); err == nil {
		defer rows.Close()
		var testComputeMS, allComputeMS int64
		for rows.Next() {
			var r TrafficClassAuditRow
			var cms int64
			if rows.Scan(&r.TrafficClass, &r.Builds, &r.Succeeded, &r.Failed,
				&r.NoCacheBuilds, &r.CacheHits, &cms, &r.Visitors, &r.Downloads, &r.FlashSuccesses) == nil {
				r.Label = FriendlyTrafficClassName(r.TrafficClass)
				r.Description = FriendlyTrafficClassDesc(r.TrafficClass)
				r.SuccessRate = safePct(r.Succeeded, r.Succeeded+r.Failed)
				r.ComputeSec = round1(float64(cms) / 1000.0)
				resp.TotalAllBuilds += r.Builds
				allComputeMS += cms
				switch r.TrafficClass {
				case string(TrafficExternal):
					resp.RealBuilds += r.Builds
				case string(TrafficAITest):
					resp.AITestBuilds += r.Builds
					testComputeMS += cms
				case string(TrafficAutomatedTest):
					resp.AutoTestBuilds += r.Builds
					testComputeMS += cms
				case string(TrafficAdminInternal), string(TrafficWarmup):
					resp.InternalBuilds += r.Builds
					testComputeMS += cms
				}
				resp.ClassBreakdown = append(resp.ClassBreakdown, r)
			}
		}
		resp.TotalComputeSec = round1(float64(allComputeMS) / 1000.0)
		resp.TestComputePct = safePct(testComputeMS, allComputeMS)
		for i := range resp.ClassBreakdown {
			resp.ClassBreakdown[i].SharePct = safePct(resp.ClassBreakdown[i].Builds, resp.TotalAllBuilds)
		}
	}

	// Determine effective traffic classes for the detailed list
	classes := tf.Classes()
	if f.TrafficClass != "" && f.TrafficClass != "all" {
		if valid, ok := IsValidTrafficClass(f.TrafficClass); ok {
			classes = []string{string(valid)}
		}
	} else if f.TrafficClass == "all" {
		classes = FilterAll.Classes()
	}

	// Build dynamic SQL WHERE predicates cleanly
	args := []any{dr.StartDay, dr.EndDay, classes}
	where := []string{"f.bj_day BETWEEN $1::date AND $2::date", "f.traffic_class = ANY($3)"}
	argIdx := 4

	if st := strings.ToLower(strings.TrimSpace(f.Status)); st == "succeeded" || st == "failed" || st == "cancelled" {
		where = append(where, fmt.Sprintf("f.status = $%d", argIdx))
		args = append(args, st)
		argIdx++
	}
	if b := strings.TrimSpace(f.Board); b != "" && b != "all" {
		where = append(where, fmt.Sprintf("f.base_fqbn = $%d", argIdx))
		args = append(args, b)
		argIdx++
	}
	if f.NoCacheOnly {
		where = append(where, "f.no_cache = TRUE")
	}
	if job := strings.TrimSpace(f.VisitorJob); job != "" {
		where = append(where, fmt.Sprintf(
			"f.visitor_id = (SELECT NULLIF(visitor_id, '') FROM analytics_build_facts WHERE job_id = $%d)", argIdx))
		args = append(args, job)
		argIdx++
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + q + "%"
		where = append(where, fmt.Sprintf(`(
			f.job_id ILIKE $%d OR f.visitor_id ILIKE $%d OR f.owner_hash ILIKE $%d
			OR f.base_fqbn ILIKE $%d OR f.missing_header ILIKE $%d OR f.options_summary ILIKE $%d
			OR array_to_string(f.libraries, ',') ILIKE $%d
		)`, argIdx, argIdx, argIdx, argIdx, argIdx, argIdx, argIdx))
		args = append(args, like)
		argIdx++
	}
	whereSQL := strings.Join(where, " AND ")

	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM analytics_build_facts f WHERE `+whereSQL, args...).Scan(&resp.TotalMatched)

	// Collect available boards in range
	if bRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT base_fqbn FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date ORDER BY base_fqbn
	`, dr.StartDay, dr.EndDay); err == nil {
		defer bRows.Close()
		for bRows.Next() {
			var b string
			if bRows.Scan(&b) == nil && b != "" {
				resp.AvailableBoards = append(resp.AvailableBoards, b)
			}
		}
	}

	// 2. Detailed per-build records (with visitor pageviews lookup to surface honest behavioral hints)
	listArgs := append(append([]any{}, args...), limit)
	querySQL := fmt.Sprintf(`
		WITH vis_pv AS (
			SELECT visitor_id, COALESCE(SUM(pageviews), 0)::bigint AS pvs
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date
			GROUP BY visitor_id
		)
		SELECT f.job_id,
		       to_char(f.created_at AT TIME ZONE 'Asia/Shanghai', 'MM-DD HH24:MI:SS'),
		       to_char(f.bj_day, 'YYYY-MM-DD'),
		       f.traffic_class, f.visitor_id, f.owner_hash,
		       f.base_fqbn, f.arch_pool, f.core_version, f.options_summary,
		       f.status, f.no_cache, f.cache_hit, f.standard_link, f.link_mode, f.link_reason, f.pch_class,
		       f.compile_ms, f.queue_ms, f.prepare_ms, f.gate_ms, f.publish_ms, f.e2e_ms,
		       f.firmware_size, f.flash_bytes, f.ram_bytes, f.libraries,
		       f.failure_category, f.missing_header,
		       `+buildLogColumns+`,
		       f.downloaded, f.download_count, f.flash_started, f.flash_succeeded, f.flash_failed,
		       f.device_type, f.os_family, f.browser_family, f.channel, f.backfilled,
		       COALESCE(vp.pvs, 0), f.compile_stages
		FROM analytics_build_facts f
		LEFT JOIN build_jobs j ON j.job_id = f.job_id
		LEFT JOIN vis_pv vp ON vp.visitor_id = f.visitor_id
		WHERE %s
		ORDER BY f.created_at DESC
		LIMIT $%d
	`, whereSQL, argIdx)

	if rows, err := s.pool.Query(ctx, querySQL, listArgs...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r BuildAuditRow
			var log buildLog
			var ownerHash string
			var visPVs int64
			if rows.Scan(
				&r.JobID, &r.CreatedAt, &r.BJDay,
				&r.TrafficClass, &r.VisitorID, &ownerHash,
				&r.BaseFQBN, &r.ArchPool, &r.CoreVersion, &r.OptionsSummary,
				&r.Status, &r.NoCache, &r.CacheHit, &r.StandardLink, &r.LinkMode, &r.LinkReason, &r.PCHClass,
				&r.CompileMS, &r.QueueMS, &r.PrepareMS, &r.GateMS, &r.PublishMS, &r.E2EMS,
				&r.FirmwareSize, &r.FlashBytes, &r.RAMBytes, &r.Libraries,
				&r.FailureCat, &r.MissingHeader, &log.tail, &log.message, &log.truncated,
				&r.Downloaded, &r.DownloadCount, &r.FlashStarted, &r.FlashSucceeded, &r.FlashFailed,
				&r.DeviceType, &r.OSFamily, &r.BrowserFamily, &r.Channel, &r.Backfilled, &visPVs, &r.Stages,
			) == nil {
				r.JobShort = shortID(r.JobID, 14)
				r.TrafficLabel = FriendlyTrafficClassName(r.TrafficClass)
				r.VisitorShort = shortID(r.VisitorID, 14)
				r.OwnerShort = shortID(ownerHash, 10)
				r.BoardName = FriendlyBoardName(r.BaseFQBN)
				r.ArchLabel = FriendlyArchLabel(r.ArchPool)
				r.LinkModeLabel = FriendlyLinkModeLabel(r.LinkMode, r.CacheHit)
				r.PCHLabel = FriendlyPCHLabel(r.PCHClass)
				r.FailureLabel = FriendlyFailureCategory(r.FailureCat)
				r.LogExcerpt, r.LogNote = log.excerpt(r.Status == "failed")
				r.ChannelLabel = FriendlyChannelName(r.Channel)
				if r.Libraries == nil {
					r.Libraries = []string{}
				}
				// Advisory transparent behavioral signals (NEVER auto-mutates authoritative traffic_class)
				signals := []string{}
				if r.Backfilled {
					signals = append(signals, "升级前存量")
				}
				if r.NoCache {
					signals = append(signals, "强制重编")
				}
				if visPVs == 0 && !r.Backfilled {
					signals = append(signals, "无页面访问(纯API/无头)")
				}
				if r.FlashSucceeded {
					signals = append(signals, "真机烧录成功")
				} else if r.Downloaded {
					signals = append(signals, "已下载固件")
				}
				r.Signals = signals
				resp.Builds = append(resp.Builds, r)
			}
		}
	}

	// 3. Visitor-level clusters across ALL traffic classes (or filtered classes) so admin can spot & batch-retag AI sessions!
	if rows, err := s.pool.Query(ctx, `
		WITH bf AS (
			SELECT visitor_id,
			       (ARRAY_AGG(traffic_class ORDER BY created_at DESC))[1] AS tc,
			       (ARRAY_AGG(device_type ORDER BY created_at DESC))[1] AS dev,
			       (ARRAY_AGG(os_family ORDER BY created_at DESC))[1] AS osf,
			       (ARRAY_AGG(browser_family ORDER BY created_at DESC))[1] AS br,
			       (ARRAY_AGG(channel ORDER BY created_at DESC))[1] AS ch,
			       COUNT(*)::bigint AS builds,
			       COUNT(*) FILTER (WHERE status = 'succeeded')::bigint AS ok,
			       COUNT(*) FILTER (WHERE status = 'failed')::bigint AS fail,
			       COUNT(*) FILTER (WHERE no_cache)::bigint AS nocache,
			       COUNT(*) FILTER (WHERE cache_hit)::bigint AS hits,
			       COUNT(*) FILTER (WHERE downloaded)::bigint AS dl,
			       COUNT(*) FILTER (WHERE flash_succeeded)::bigint AS fl,
			       COALESCE(SUM(compile_ms), 0)::bigint AS cms,
			       to_char(MIN(created_at) AT TIME ZONE 'Asia/Shanghai', 'MM-DD HH24:MI') AS first_t,
			       to_char(MAX(created_at) AT TIME ZONE 'Asia/Shanghai', 'MM-DD HH24:MI') AS last_t,
			       ARRAY_AGG(DISTINCT base_fqbn) AS boards
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date
			  AND traffic_class = ANY($3)
			  AND visitor_id <> ''
			GROUP BY visitor_id
		),
		vp AS (
			SELECT visitor_id, COALESCE(SUM(pageviews), 0)::bigint AS pvs
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date
			GROUP BY visitor_id
		)
		SELECT bf.visitor_id, bf.tc, bf.dev, bf.osf, bf.br, bf.ch,
		       bf.builds, bf.ok, bf.fail, bf.nocache, bf.hits,
		       COALESCE(vp.pvs, 0), bf.dl, bf.fl, bf.cms,
		       bf.first_t, bf.last_t, bf.boards
		FROM bf
		LEFT JOIN vp ON vp.visitor_id = bf.visitor_id
		ORDER BY bf.builds DESC, bf.cms DESC
		LIMIT 60
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var v VisitorAuditRow
			var dev, osf, br, ch string
			var cms int64
			var rawBoards []string
			if rows.Scan(&v.VisitorID, &v.TrafficClass, &dev, &osf, &br, &ch,
				&v.Builds, &v.Succeeded, &v.Failed, &v.NoCacheBuilds, &v.CacheHits,
				&v.Pageviews, &v.Downloads, &v.FlashSuccesses, &cms,
				&v.FirstSeen, &v.LastSeen, &rawBoards) == nil {
				v.VisitorShort = shortID(v.VisitorID, 16)
				v.TrafficLabel = FriendlyTrafficClassName(v.TrafficClass)
				v.DeviceSummary = fmt.Sprintf("%s · %s · %s", dev, osf, br)
				v.ChannelLabel = FriendlyChannelName(ch)
				v.SuccessRate = safePct(v.Succeeded, v.Succeeded+v.Failed)
				v.ComputeSec = round1(float64(cms) / 1000.0)
				v.Boards = make([]string, 0, len(rawBoards))
				for _, b := range rawBoards {
					v.Boards = append(v.Boards, FriendlyBoardName(b))
				}
				// Advisory behavioral clue
				switch {
				case v.TrafficClass == string(TrafficAITest):
					v.HintTag = "已归类为 AI 测试"
				case v.TrafficClass == string(TrafficAutomatedTest):
					v.HintTag = "已归类为自动化回归"
				case v.TrafficClass == string(TrafficAdminInternal):
					v.HintTag = "已归类为管理员内测"
				case v.TrafficClass == string(TrafficWarmup):
					v.HintTag = "系统预热"
				case v.TrafficClass == string(TrafficHistoricalUncertain):
					v.HintTag = "升级前历史访客"
				case v.Pageviews == 0 && v.Builds >= 2:
					v.HintTag = "疑似脚本/AI(无页面埋点)"
				case v.NoCacheBuilds >= 5 && v.FlashSuccesses == 0 && v.Downloads == 0:
					v.HintTag = "高频强制重编(建议核实)"
				case v.FlashSuccesses > 0:
					v.HintTag = "真实开发闭环(含烧录)"
				case v.Downloads > 0:
					v.HintTag = "真实开发(含下载)"
				default:
					v.HintTag = "正常浏览器访问"
				}
				resp.VisitorClusters = append(resp.VisitorClusters, v)
			}
		}
	}

	return resp, nil
}

// ReclassifyTraffic retroactively updates the authoritative traffic_class of a single build job
// OR an entire visitor_id (across build facts, build_jobs, events, sessions, visitor_days, and visitors),
// refreshes affected daily rollups, clears the query cache, and writes an admin audit log.
func (s *Store) ReclassifyTraffic(ctx context.Context, actor, scope, targetID, newClassRaw, reason string) (ReclassifyResult, error) {
	var res ReclassifyResult
	if s == nil || s.pool == nil {
		return res, fmt.Errorf("analytics store unavailable")
	}
	newClass, ok := IsValidTrafficClass(newClassRaw)
	if !ok {
		return res, fmt.Errorf("无效的流量分类：%q", newClassRaw)
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" || len(targetID) > 80 {
		return res, fmt.Errorf("目标标识无效")
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope != "job" && scope != "visitor" {
		return res, fmt.Errorf("scope 仅支持 job 或 visitor")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	daySet := map[string]bool{}
	collectDays := func(query string, arg any) error {
		rows, err := tx.Query(ctx, query, arg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			if rows.Scan(&d) == nil && d != "" {
				daySet[d] = true
			}
		}
		return rows.Err()
	}

	switch scope {
	case "job":
		if err := collectDays(`SELECT DISTINCT to_char(bj_day, 'YYYY-MM-DD') FROM analytics_build_facts WHERE job_id = $1`, targetID); err != nil {
			return res, err
		}
		tag, err := tx.Exec(ctx, `UPDATE analytics_build_facts SET traffic_class = $2, updated_at = NOW() WHERE job_id = $1`, targetID, string(newClass))
		if err != nil {
			return res, err
		}
		res.FactsUpdated = tag.RowsAffected()
		_, _ = tx.Exec(ctx, `UPDATE build_jobs SET traffic_class = $2 WHERE job_id = $1`, targetID, string(newClass))
		if evTag, err := tx.Exec(ctx, `UPDATE analytics_events SET traffic_class = $2 WHERE job_id = $1`, targetID, string(newClass)); err == nil {
			res.EventsUpdated = evTag.RowsAffected()
		}
	case "visitor":
		if err := collectDays(`SELECT DISTINCT to_char(bj_day, 'YYYY-MM-DD') FROM analytics_build_facts WHERE visitor_id = $1`, targetID); err != nil {
			return res, err
		}
		if err := collectDays(`SELECT DISTINCT to_char(bj_day, 'YYYY-MM-DD') FROM analytics_visitor_days WHERE visitor_id = $1`, targetID); err != nil {
			return res, err
		}
		tag, err := tx.Exec(ctx, `UPDATE analytics_build_facts SET traffic_class = $2, updated_at = NOW() WHERE visitor_id = $1`, targetID, string(newClass))
		if err != nil {
			return res, err
		}
		res.FactsUpdated = tag.RowsAffected()
		_, _ = tx.Exec(ctx, `UPDATE build_jobs SET traffic_class = $2 WHERE visitor_id = $1`, targetID, string(newClass))
		if evTag, err := tx.Exec(ctx, `UPDATE analytics_events SET traffic_class = $2 WHERE visitor_id = $1`, targetID, string(newClass)); err == nil {
			res.EventsUpdated = evTag.RowsAffected()
		}
		_, _ = tx.Exec(ctx, `UPDATE analytics_sessions SET traffic_class = $2 WHERE visitor_id = $1`, targetID, string(newClass))
		_, _ = tx.Exec(ctx, `UPDATE analytics_visitor_days SET traffic_class = $2 WHERE visitor_id = $1`, targetID, string(newClass))
		_, _ = tx.Exec(ctx, `UPDATE analytics_visitors SET traffic_class = $2 WHERE visitor_id = $1`, targetID, string(newClass))
	}

	if err := tx.Commit(ctx); err != nil {
		return res, err
	}

	days := make([]string, 0, len(daySet))
	for d := range daySet {
		days = append(days, d)
		_ = s.RefreshDailyRollup(ctx, d)
	}

	res.Scope = scope
	res.TargetID = targetID
	res.NewClass = string(newClass)
	res.DaysRefreshed = days

	s.RecordAudit(ctx, actor, "reclassify_traffic", scope, targetID,
		fmt.Sprintf("to=%s facts=%d events=%d reason=%s", newClass, res.FactsUpdated, res.EventsUpdated, sanitizeTag(reason, 100)))
	s.InvalidateCache()
	return res, nil
}
