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
		{"metric": "真实用户 vs AI 测试 vs 自动化测试", "scope": "全局流量隔离", "definition": "后台严格区分 8 类流量：① 真实外部用户（external，默认经营口径）；② AI 测试流量（ai_test，AI 代理通过签名链接/Token/AI UA 触发）；③ 自动化回归/压测（automated_test，Playwright/无头浏览器/curl/Python 脚本）；④ 管理员人工内测（admin_internal）；⑤ 系统缓存预热（warmup）；⑥ 爬虫/健康检查；⑦ 历史不确定流量。漏标的 AI 测试可在「编译与 AI 审计」中一键纠偏归类。"},
		{"metric": "去重 UV、新访客与回访老用户", "scope": "经营总览 / 增长", "definition": "UV 是所选北京时间区间内去重后的匿名浏览器标识（Cookie + localStorage 双重防丢失恢复）数量，跨多日精确去重。单日视角下，历史上来过的老用户重复打开只计入「回访老用户」与 PV，绝不计入「新访客」；多日视角下，区间前已来过或跨多天重复回来使用的访客均归入「回访老用户」，仅单日首访者计入「新访客」，两者互斥相加等于区间去重 UV。"},
		{"metric": "DAU / WAU / MAU 与粘性", "scope": "用户增长与留存", "definition": "分别代表日活跃、周活跃、月活跃去重访客数。「粘性 = DAU ÷ MAU」，衡量用户回来的频率：10% 以上说明工具开始有复购习惯，20% 以上属于高频刚需工具。"},
		{"metric": "次日 / 7日 / 30日留存（Cohort 矩阵）", "scope": "用户增长与留存", "definition": "把同一天第一次访问的新用户分为一组（一个队列 Cohort），观察他们在第 2 天（D+1）、第 8 天（D+7）、第 31 天（D+30）是否再次回来使用。还没到观察日期的格子显示「未满期」，绝不显示为 0% 误导判断。"},
		{"metric": "编译耗时 P50 / P95 / P99", "scope": "开发板 / 系统运维", "definition": "P50 是中位数（一半用户的编译比这更快）；P95 表示 95% 的编译都在该时间内完成，最能代表用户实际体感到的“慢不慢”；P99 是最慢 1% 的长尾情况（如首次冷编 220 文件超大库）。跨多日基于原始明细精确计算，绝不对每日 P95 求平均。"},
		{"metric": "缓存秒出 / 分体加速 (Split-Link) / 标准全链接", "scope": "编译加速引擎", "definition": "① 缓存秒出：相同代码+环境直接命中成品缓存（<0.1s 验签交付）；② 分体加速 (Split-Link)：提前链接好 ESP32 大底座，每次只链接用户小代码再拼接（通常 1~4s）；③ 标准全链接：完整调用官方链接器兜底，确保 100% 工具链兼容。"},
		{"metric": "PCH（预编译头）与 no_cache（强制重编）", "scope": "编译加速 / 审计", "definition": "PCH 是把 Arduino.h / WiFi / U8g2 等超大头文件提前解析成二进制快照，省去每次重复解析头文件的时间。no_cache 表示本次提交主动跳过成品缓存强制重编（可能是用户测速或验证，绝不自动认定为测试流量）。"},
		{"metric": "缺失库防误判三维度（总失败 / 独立用户 / 独立构建）", "scope": "库生态与缺失库", "definition": "同一个人反复点 20 次同一段报错代码，总失败=20，但「独立受影响用户=1」「独立构建指纹=1」。榜单按独立用户数优先排序，帮你识别真正多人急需的缺库，同时自动剔除“选错开发板”和“代码语法错”。"},
		{"metric": "产品转化漏斗双分支 & WebSerial / WebUSB", "scope": "产品转化 / 设备画像", "definition": "完整追踪「访问 → 编辑器 → 改代码 → 选板 → 提交编译 → 编译成功 → 交付」。交付拆成独立双路径：分支 A（API 200 SHA-256 验签下载固件）与分支 B（浏览器 WebSerial 串口 / 安卓 OTG WebUSB 直连烧录成功）。点击按钮不等于成功。"},
		{"metric": "需求优先级透明公式 & 商业测算边界", "scope": "需求中心 / 商业分析", "definition": "需求得分 = 受影响用户×3 + 票数×2 + 商业价值(1-5)×4 − 开发成本(1-5)×1.5。商业中心严格隔离真实数据（未接支付前实收固定 ¥0.00）与假设推演模型，绝不伪造收入。"},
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

		case "builds":
			q := r.URL.Query()
			res, err := store.QueryBuildAudit(ctx, dr, tf, analytics.BuildAuditFilter{
				TrafficClass: q.Get("class_filter"),
				Status:       q.Get("status"),
				Board:        q.Get("board"),
				NoCacheOnly:  q.Get("no_cache") == "1" || q.Get("no_cache") == "true",
				VisitorJob:   q.Get("visitor_job"),
				Query:        q.Get("q"),
				Limit:        120,
			})
			if err != nil {
				writeOpsJSON(w, 500, map[string]string{"error": err.Error()})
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

	case "reclassify":
		res, err := store.ReclassifyTraffic(ctx, p.user, strField("scope"), strField("target_id"), strField("new_class"), strField("reason"))
		if err != nil {
			writeOpsJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeOpsJSON(w, 200, res)
		return

	case "traffic-token":
		if len(store.Secret()) == 0 {
			writeOpsJSON(w, 400, map[string]string{"error": "未配置 ACBE_SESSION_SECRET，无法签发测试令牌"})
			return
		}
		clsRaw := strField("traffic_class")
		if clsRaw == "" {
			clsRaw = string(analytics.TrafficAITest)
		}
		cls := analytics.TrafficClass(clsRaw)
		switch cls {
		case analytics.TrafficAITest, analytics.TrafficAutomatedTest, analytics.TrafficWarmup:
		default:
			writeOpsJSON(w, 400, map[string]string{"error": "仅支持签发 ai_test / automated_test / warmup 令牌"})
			return
		}
		hours := intField("hours")
		if hours <= 0 {
			hours = 24
		}
		if hours > 720 {
			hours = 720
		}
		exp := time.Now().Add(time.Duration(hours) * time.Hour)
		tok := analytics.SignTrafficToken(store.Secret(), cls, exp)
		browserURL := ""
		if cls == analytics.TrafficAITest {
			browserURL = fmt.Sprintf("%s/v1/ai-session?token=%s", p.origin, tok)
		}
		store.RecordAudit(ctx, p.user, "issue_traffic_token", "traffic_token", string(cls), fmt.Sprintf("hours=%d", hours))
		writeOpsJSON(w, 200, map[string]any{
			"traffic_class": string(cls),
			"label":         analytics.FriendlyTrafficClassName(string(cls)),
			"token":         tok,
			"header_name":   analytics.TrafficTokenHeader,
			"header_line":   fmt.Sprintf("%s: %s", analytics.TrafficTokenHeader, tok),
			"browser_url":   browserURL,
			"clear_url":     fmt.Sprintf("%s/v1/ai-session?clear=1", p.origin),
			"expires_at":    analytics.BJTime(exp).Format("2006-01-02 15:04:05") + " (北京时间)",
			"ai_prompt": fmt.Sprintf(
				"测试 %s 时，请先在浏览器打开专用测试入口：%s（会自动为本次浏览器会话打上 AI 测试标签并跳转到主页）；若通过 API/脚本请求，请在 HTTP 请求头带上 %s: %s，这样后台会自动归类为「AI 测试流量」，不会污染真实用户统计。",
				p.origin, browserURL, analytics.TrafficTokenHeader, tok,
			),
		})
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
