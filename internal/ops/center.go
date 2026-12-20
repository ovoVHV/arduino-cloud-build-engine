package ops

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
)

//go:embed assets/center.html assets/ops.css assets/charts.js assets/ops.js
var centerAssets embed.FS

func writeOpsJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, `{"error":"json marshal error"}`, 500)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

func (p *portal) serveCenterHTML(w http.ResponseWriter, _ *http.Request) {
	b, err := centerAssets.ReadFile("assets/center.html")
	if err != nil {
		http.Error(w, "center page unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (p *portal) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/ops/assets/")
	var ct string
	switch name {
	case "ops.css":
		ct = "text/css; charset=utf-8"
	case "charts.js", "ops.js":
		ct = "application/javascript; charset=utf-8"
	default:
		http.NotFound(w, r)
		return
	}
	b, err := centerAssets.ReadFile("assets/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func parseCommonQuery(r *http.Request) (analytics.DateRange, string, analytics.TrafficFilterMode) {
	q := r.URL.Query()
	dr := analytics.ResolveDateRange(time.Now(), q.Get("preset"), q.Get("start"), q.Get("end"))
	cmp := strings.TrimSpace(q.Get("compare"))
	if cmp == "" {
		cmp = "previous"
	}
	tf := analytics.ParseTrafficFilter(q.Get("traffic"))
	return dr, cmp, tf
}

func metricDefinitions() []map[string]string {
	return []map[string]string{
		{"metric": "访问人数 (UV)", "scope": "经营总览 / 增长", "definition": "所选北京时间区间内去重后的匿名浏览器标识（acbe_vid）及会话归属哈希数。跨日区间按全局 COUNT(DISTINCT visitor_id) 精确计算，绝不累加每日 UV。"},
		{"metric": "页面访问量 (PV) 与会话", "scope": "经营总览 / 增长", "definition": "前端上报的 page_view 事件总数；同一浏览器标签页周期内连续活动归为一个会话（session），通过每 30 秒可见心跳计算真实停留时长。"},
		{"metric": "新增 / 回访 / 活跃 / 编译用户", "scope": "用户增长与留存", "definition": "严格区分四类口径：匿名访客（所有访问）、交互活跃访客（打开编辑器/编辑代码/选板/编译）、编译访客（真实提交过服务端编译）；新增指首次出现日期落在所选区间内。匿名标识不等同于严格自然人数。"},
		{"metric": "次日 / 7日 / 30日留存率", "scope": "用户增长与留存", "definition": "按首访北京时间日期（Cohort）分组，统计该组在 +1/+7/+30 天再次活跃的比例。若某队列尚未到达对应观察日（cohort_day + N > 今日北京日期），结果返回空值并展示「未满期」，绝不显示为 0%。"},
		{"metric": "流量分类与测试隔离", "scope": "全局筛选", "definition": "由服务端通过密码学签名 Cookie（管理员登录自动签发 __Secure-acbe_internal）、签名 Header（X-ACBE-Traffic-Token）、管理员 API Key 及已知爬虫/压测 UA 严格判定。no_cache=true 绝不直接视为测试流量；升级前的历史构建如实标记为「历史不确定流量」。"},
		{"metric": "编译成功 / 耗时 P50 / P95 / P99", "scope": "经营 / 板卡 / 运维", "definition": "以 PostgreSQL 中权威的 analytics_build_facts 终态记录为准（不受 7 天 build_jobs GC 清理影响）。多日百分位直接基于原始样本 percentile_cont 精确计算，绝不对每日 P95 求平均。"},
		{"metric": "缺失库去重防误判口径", "scope": "库生态与缺失库", "definition": "每条缺失头文件同时展示「总失败次数」「独立受影响用户数」「独立构建指纹数」，并按独立用户数优先排序，防止单用户重复编译失败 50 次误导库适配决策；明确区分真正缺库、板卡选错、架构/内核版本不兼容与用户代码错误。"},
		{"metric": "产品转化漏斗双分支", "scope": "产品使用路径", "definition": "访问 → 编辑器 → 编辑代码 → 选板 → 提交编译 → 编译成功 → 分支 A（API 200 SHA-256 验签固件下载）与 分支 B（设备连接 → 开始烧录 → 烧录校验成功）。点击按钮绝不直接计为成功。"},
		{"metric": "需求优先级排序公式", "scope": "问卷与需求中心", "definition": "透明可解释打分：得分 = 受影响用户数 × 3 + 提及/投票数 × 2 + 商业化价值(1-5) × 4 − 开发成本(1-5) × 1.5。"},
		{"metric": "真实数据 vs 商业假设测算", "scope": "商业分析中心", "definition": "当前未接入支付系统，实际收款固定展示 ¥0.00。算力消耗与缓存节省基于真实编译耗时；目标月收入所需活跃用户与付费用户数严格标注为「商业假设测算模型」，绝不伪造收入。"},
	}
}

func (p *portal) handleAPI(w http.ResponseWriter, r *http.Request) {
	store := p.monitor.Analytics()
	if store == nil {
		writeOpsJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "运营分析存储未初始化"})
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/ops/api/")
	ctx := r.Context()

	if r.Method == http.MethodGet {
		dr, cmp, tf := parseCommonQuery(r)
		switch sub {
		case "bootstrap":
			internalActive := false
			if c, err := r.Cookie(analytics.InternalMarkerCookieName); err == nil {
				internalActive = analytics.VerifyInternalMarker(store.Secret(), c.Value, time.Now())
			}
			writeOpsJSON(w, 200, map[string]any{
				"user":                   p.user,
				"origin":                 p.origin,
				"internal_marker_active": internalActive,
				"meta":                   store.GetMeta(ctx),
				"definitions":            metricDefinitions(),
				"server_bj_time":         analytics.BJTime(time.Now()).Format("2006-01-02 15:04:05"),
			})
			return

		case "overview":
			cacheKey := fmt.Sprintf("ov|%s|%s|%s|%s", dr.StartDay, dr.EndDay, cmp, tf)
			if r.URL.Query().Get("refresh") != "1" {
				if raw, ok := store.GetCached(cacheKey); ok {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(200)
					_, _ = w.Write(raw)
					return
				}
			}
			res, err := store.QueryOverview(ctx, dr, cmp, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			if raw, err := json.Marshal(res); err == nil {
				store.PutCached(cacheKey, raw, 10*time.Second)
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(200)
				_, _ = w.Write(raw)
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "drilldown":
			q := r.URL.Query()
			res, err := store.QueryDrilldown(ctx, dr, tf, q.Get("dim"), q.Get("val"))
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "growth":
			res, err := store.QueryGrowth(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "sources":
			res, err := store.QuerySources(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "devices":
			res, err := store.QueryDevices(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "boards":
			res, err := store.QueryBoards(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "libraries":
			q := r.URL.Query()
			res, err := store.QueryLibraries(ctx, dr, tf, q.Get("status"), q.Get("q"))
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "funnel":
			res, err := store.QueryFunnel(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "feedback":
			q := r.URL.Query()
			res, err := store.QuerySurveyAndDemand(ctx, q.Get("status"), q.Get("q"), q.Get("demand_status"))
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "commercial":
			res, err := store.QueryCommercial(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, res)
			return

		case "sysops":
			hist, err := store.QuerySysOpsHistory(ctx, dr, tf)
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			liveSnap, snapErr := p.monitor.snapshot(ctx)
			livePayload := map[string]any{"available": snapErr == nil}
			if snapErr == nil {
				livePayload["ready_pools"] = liveSnap.Ready
				livePayload["queue"] = liveSnap.Queue
				livePayload["running"] = liveSnap.Running
				livePayload["active_owners_10m"] = liveSnap.ActiveOwners
				livePayload["capacity"] = liveSnap.Capacity
				livePayload["cache"] = liveSnap.Cache
				livePayload["last_sweep"] = liveSnap.LastSweep
				livePayload["freed_bytes"] = liveSnap.Freed
				livePayload["recent_traces"] = liveSnap.Recent
				livePayload["now"] = liveSnap.Now
			}
			writeOpsJSON(w, 200, map[string]any{
				"history": hist,
				"live":    livePayload,
			})
			return

		default:
			writeOpsJSON(w, 404, map[string]string{"error": "unknown ops api route"})
			return
		}
	}

	// Authenticated same-origin POST mutations (body already capped <= 4KB by portal.ServeHTTP)
	var body map[string]any
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		writeOpsJSON(w, 400, map[string]string{"error": "无效的 JSON 请求体"})
		return
	}
	strField := func(k string) string {
		if v, ok := body[k].(string); ok {
			return v
		}
		return ""
	}
	intField := func(k string) int64 {
		if v, ok := body[k].(float64); ok {
			return int64(v)
		}
		return 0
	}
	floatField := func(k string) float64 {
		if v, ok := body[k].(float64); ok {
			return v
		}
		return 0
	}
	boolField := func(k string) bool {
		if v, ok := body[k].(bool); ok {
			return v
		}
		return false
	}

	switch sub {
	case "internal-marker":
		enable := boolField("enable")
		if enable {
			if len(store.Secret()) == 0 {
				writeOpsJSON(w, 400, map[string]string{"error": "未配置 ACBE_SESSION_SECRET，无法签发内部测试标记"})
				return
			}
			marker := analytics.SignInternalMarker(store.Secret(), p.user, time.Now().Add(30*24*time.Hour))
			http.SetCookie(w, &http.Cookie{
				Name: analytics.InternalMarkerCookieName, Value: marker, Path: "/",
				Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 86400,
			})
		} else {
			http.SetCookie(w, &http.Cookie{
				Name: analytics.InternalMarkerCookieName, Value: "", Path: "/",
				Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1,
			})
		}
		writeOpsJSON(w, 200, map[string]any{"internal_marker_active": enable})
		return

	case "backfill":
		meta := store.GetMeta(ctx)
		var startedAt time.Time
		if raw := meta["analytics_started_at"]; raw != "" {
			if t, err := time.Parse(time.RFC3339, raw); err == nil {
				startedAt = t
			}
		}
		sum, err := store.BackfillFromBuildJobs(ctx, startedAt)
		if err != nil {
			writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		store.RecordAudit(ctx, p.user, "manual_backfill", "analytics", "build_jobs",
			fmt.Sprintf("scanned=%d inserted=%d skipped=%d", sum.ScannedJobs, sum.InsertedFacts, sum.SkippedExisting))
		writeOpsJSON(w, 200, sum)
		return

	case "utm-links":
		switch strField("action") {
		case "create":
			link, err := store.CreateUTMLink(ctx, p.origin, strField("label"), strField("utm_source"), strField("utm_medium"), strField("utm_campaign"), strField("utm_content"), strField("target_path"), strField("notes"))
			if err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, link)
		case "delete":
			if err := store.DeleteUTMLink(ctx, intField("id")); err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		default:
			writeOpsJSON(w, 400, map[string]string{"error": "未知操作"})
		}
		return

	case "libraries":
		switch strField("action") {
		case "update":
			if err := store.UpdateLibraryRequest(ctx, intField("id"), strField("status"), strField("priority"), strField("admin_notes")); err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		case "merge":
			n, err := store.MergeLibraryRequests(ctx, strField("normalized_key"), intField("canonical_id"))
			if err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]any{"ok": true, "merged": n})
		case "delete":
			if err := store.DeleteLibraryRequest(ctx, intField("id")); err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		default:
			writeOpsJSON(w, 400, map[string]string{"error": "未知操作"})
		}
		return

	case "surveys":
		switch strField("action") {
		case "update":
			if err := store.UpdateSurvey(ctx, intField("id"), strField("status"), strField("priority"), strField("category"), strField("admin_notes")); err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		case "delete":
			if err := store.DeleteSurvey(ctx, intField("id")); err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		case "promote":
			item, err := store.CreateDemandItem(ctx, analytics.DemandItem{
				Title:            strField("title"),
				DemandType:       strField("demand_type"),
				Category:         strField("category"),
				Status:           "pending",
				Priority:         "medium",
				SourceKind:       "survey",
				SourceRef:        fmt.Sprintf("survey#%d", intField("id")),
				VotesCount:       1,
				AffectedUsers:    1,
				CommercialImpact: 3,
				EffortScore:      3,
				AdminNotes:       strField("admin_notes"),
			})
			if err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, item)
		default:
			writeOpsJSON(w, 400, map[string]string{"error": "未知操作"})
		}
		return

	case "demands":
		switch strField("action") {
		case "create":
			item, err := store.CreateDemandItem(ctx, analytics.DemandItem{
				Title:            strField("title"),
				DemandType:       strField("demand_type"),
				Category:         strField("category"),
				Status:           strField("status"),
				Priority:         strField("priority"),
				SourceKind:       "manual",
				VotesCount:       int(intField("votes_count")),
				AffectedUsers:    int(intField("affected_users")),
				CommercialImpact: int(intField("commercial_impact")),
				EffortScore:      int(intField("effort_score")),
				AdminNotes:       strField("admin_notes"),
			})
			if err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, item)
		case "update":
			err := store.UpdateDemandItem(ctx, analytics.DemandItem{
				ID:               intField("id"),
				Title:            strField("title"),
				DemandType:       strField("demand_type"),
				Category:         strField("category"),
				Status:           strField("status"),
				Priority:         strField("priority"),
				VotesCount:       int(intField("votes_count")),
				AffectedUsers:    int(intField("affected_users")),
				CommercialImpact: int(intField("commercial_impact")),
				EffortScore:      int(intField("effort_score")),
				AdminNotes:       strField("admin_notes"),
			})
			if err != nil {
				writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		case "delete":
			if err := store.DeleteDemandItem(ctx, intField("id")); err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			writeOpsJSON(w, 200, map[string]bool{"ok": true})
		default:
			writeOpsJSON(w, 400, map[string]string{"error": "未知操作"})
		}
		return

	case "commercial/config":
		updated, err := store.UpdateCommercialConfig(ctx, analytics.CommercialConfig{
			MonthlyServerCostCNY:    floatField("monthly_server_cost_cny"),
			MonthlyExtraCostCNY:     floatField("monthly_extra_cost_cny"),
			ProMonthlyPriceCNY:      floatField("pro_monthly_price_cny"),
			ExpectedConversionPct:   floatField("expected_conversion_pct"),
			TargetMonthlyRevenueCNY: floatField("target_monthly_revenue_cny"),
			HeavyUserMinBuilds:      int(intField("heavy_user_min_builds")),
			FrequentUserMinDays:     int(intField("frequent_user_min_days")),
		})
		if err != nil {
			writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeOpsJSON(w, 200, updated)
		return

	default:
		writeOpsJSON(w, 404, map[string]string{"error": "unknown ops api mutation"})
	}
}

func (p *portal) handleExport(w http.ResponseWriter, r *http.Request) {
	store := p.monitor.Analytics()
	if store == nil {
		http.Error(w, "analytics store unavailable", 503)
		return
	}
	format := strings.TrimPrefix(r.URL.Path, "/ops/export/")
	dr, _, tf := parseCommonQuery(r)
	module := r.URL.Query().Get("module")
	if module == "" {
		module = "all"
	}

	sheets, err := store.BuildExportSheets(r.Context(), module, dr, tf)
	if err != nil {
		http.Error(w, "导出失败: "+err.Error(), 500)
		return
	}
	stamp := analytics.BJTime(time.Now()).Format("20060102_1504")
	safeMod := strings.Map(func(c rune) rune {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			return c
		}
		return '_'
	}, strings.ToLower(module))

	switch format {
	case "csv":
		var buf bytes.Buffer
		if err := analytics.WriteCSV(&buf, sheets[0]); err != nil {
			http.Error(w, "CSV 生成失败", 500)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ck_ops_%s_%s.csv"`, safeMod, stamp))
		w.WriteHeader(200)
		_, _ = w.Write(buf.Bytes())
	case "xlsx":
		var buf bytes.Buffer
		if err := analytics.WriteXLSX(&buf, sheets); err != nil {
			http.Error(w, "Excel 生成失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ck_ops_%s_%s.xlsx"`, safeMod, stamp))
		w.WriteHeader(200)
		_, _ = w.Write(buf.Bytes())
	default:
		http.NotFound(w, r)
	}
}
