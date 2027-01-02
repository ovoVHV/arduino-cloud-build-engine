package analytics

import (
	"context"
	"fmt"
	"math"
)

// ========== Module 9: Commercial Analytics & Revenue Modeling ==========

type CommercialConfig struct {
	MonthlyServerCostCNY    float64 `json:"monthly_server_cost_cny"`
	MonthlyExtraCostCNY     float64 `json:"monthly_extra_cost_cny"`
	ProMonthlyPriceCNY      float64 `json:"pro_monthly_price_cny"`
	ExpectedConversionPct   float64 `json:"expected_conversion_pct"`
	TargetMonthlyRevenueCNY float64 `json:"target_monthly_revenue_cny"`
	HeavyUserMinBuilds      int     `json:"heavy_user_min_builds"`
	FrequentUserMinDays     int     `json:"frequent_user_min_days"`
	UpdatedAt               string  `json:"updated_at"`
}

type UserSegmentRow struct {
	Segment     string  `json:"segment"`
	Rule        string  `json:"rule"`
	Users       int64   `json:"users"`
	Builds      int64   `json:"builds"`
	BuildShare  float64 `json:"build_share_pct"`
	AvgBuilds   float64 `json:"avg_builds"`
}

type DailyComputePoint struct {
	Day           string  `json:"day"`
	Label         string  `json:"label"`
	Builds        int64   `json:"builds"`
	CacheHits     int64   `json:"cache_hits"`
	ComputeSec    float64 `json:"compute_sec"`
	SavedSec      float64 `json:"saved_sec"`
	EstCostCNY    float64 `json:"est_cost_cny"`
}

type BoardCostRow struct {
	BaseFQBN      string  `json:"base_fqbn"`
	BoardName     string  `json:"board_name"`
	Builds        int64   `json:"builds"`
	ColdBuilds    int64   `json:"cold_builds"`
	CacheHits     int64   `json:"cache_hits"`
	ComputeSec    float64 `json:"compute_sec"`
	ComputeShare  float64 `json:"compute_share_pct"`
	EstCostCNY    float64 `json:"est_cost_cny"`
	AvgCostCNY    float64 `json:"avg_cost_cny"`
}

type MonthlyCostTrendRow struct {
	Month           string  `json:"month"`
	TotalBuilds     int64   `json:"total_builds"`
	ActiveUsers     int64   `json:"active_users"`
	ComputeSec      float64 `json:"compute_sec"`
	ServerCostCNY   float64 `json:"server_cost_cny"`
	CostPerBuildCNY float64 `json:"cost_per_build_cny"`
}

type PaidDemandSignal struct {
	Signal      string `json:"signal"`
	MetricValue string `json:"metric_value"`
	Explanation string `json:"explanation"`
}

type CommercialResponse struct {
	Range       DateRange        `json:"range"`
	TrafficMode string           `json:"traffic_mode"`
	Config      CommercialConfig `json:"config"`

	// STRICT SEPARATION: Real observed operational metrics ONLY
	RealData struct {
		CurrentMAU           int64                 `json:"current_mau"`
		RangeActiveUsers     int64                 `json:"range_active_users"`
		FrequentUsers        int64                 `json:"frequent_users"`
		HeavyUsers           int64                 `json:"heavy_users"`
		TotalBuilds          int64                 `json:"total_builds"`
		ColdBuilds           int64                 `json:"cold_builds"`
		CacheHits            int64                 `json:"cache_hits"`
		TotalComputeSec      float64               `json:"total_compute_sec"`
		CacheSavedSec        float64               `json:"cache_saved_sec"`
		CacheSavedCostCNY    float64               `json:"cache_saved_cost_cny"`
		RangeServerCostCNY   float64               `json:"range_server_cost_cny"`
		EstCostPerBuildCNY   float64               `json:"est_cost_per_build_cny"`
		EstCostPerActiveCNY  float64               `json:"est_cost_per_active_cny"`
		ActualPaidRevenueCNY float64               `json:"actual_paid_revenue_cny"` // Always 0 until real billing exists!
		PaymentIntegrated    bool                  `json:"payment_integrated"`
		Segments             []UserSegmentRow      `json:"segments"`
		DailyCompute         []DailyComputePoint   `json:"daily_compute"`
		BoardCosts           []BoardCostRow        `json:"board_costs"`
		MonthlyCostTrend     []MonthlyCostTrendRow `json:"monthly_cost_trend"`
		PaidSignals          []PaidDemandSignal    `json:"paid_signals"`
	} `json:"real_data"`

	// STRICT SEPARATION: Editable commercial assumption model (NEVER presented as actual revenue!)
	AssumptionModel struct {
		Label                     string  `json:"label"`
		TotalMonthlyCostCNY       float64 `json:"total_monthly_cost_cny"`
		TargetNetProfitCNY        float64 `json:"target_net_profit_cny"`
		TargetGrossRevenueCNY     float64 `json:"target_gross_revenue_cny"`
		RequiredPayingUsers       int64   `json:"required_paying_users"`
		RequiredMAU               int64   `json:"required_mau"`
		BreakevenPayingUsers      int64   `json:"breakeven_paying_users"`
		BreakevenMAU              int64   `json:"breakeven_mau"`
		MAUGapToTarget            int64   `json:"mau_gap_to_target"`
		SimulatedPayingAtCurMAU   float64 `json:"simulated_paying_at_cur_mau"`
		SimulatedRevenueAtCurMAU  float64 `json:"simulated_revenue_at_cur_mau"`
		TargetProgressPct         float64 `json:"target_progress_pct"`
	} `json:"assumption_model"`
}

func (s *Store) GetCommercialConfig(ctx context.Context) CommercialConfig {
	cfg := CommercialConfig{
		MonthlyServerCostCNY:    150,
		MonthlyExtraCostCNY:     30,
		ProMonthlyPriceCNY:      19,
		ExpectedConversionPct:   3.0,
		TargetMonthlyRevenueCNY: 3000,
		HeavyUserMinBuilds:      15,
		FrequentUserMinDays:     3,
	}
	if s == nil || s.pool == nil {
		return cfg
	}
	_ = s.pool.QueryRow(ctx, `
		SELECT monthly_server_cost_cny::float8, monthly_extra_cost_cny::float8,
		       pro_monthly_price_cny::float8, expected_conversion_pct::float8,
		       target_monthly_revenue_cny::float8, heavy_user_min_builds, frequent_user_min_days,
		       to_char(updated_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM ops_commercial_config WHERE id = 1
	`).Scan(&cfg.MonthlyServerCostCNY, &cfg.MonthlyExtraCostCNY,
		&cfg.ProMonthlyPriceCNY, &cfg.ExpectedConversionPct,
		&cfg.TargetMonthlyRevenueCNY, &cfg.HeavyUserMinBuilds, &cfg.FrequentUserMinDays, &cfg.UpdatedAt)
	return cfg
}

func (s *Store) UpdateCommercialConfig(ctx context.Context, cfg CommercialConfig) (CommercialConfig, error) {
	if cfg.MonthlyServerCostCNY < 0 || cfg.MonthlyServerCostCNY > 1000000 {
		return cfg, fmt.Errorf("服务器月成本超出范围")
	}
	if cfg.MonthlyExtraCostCNY < 0 || cfg.MonthlyExtraCostCNY > 1000000 {
		return cfg, fmt.Errorf("其他月成本超出范围")
	}
	if cfg.ProMonthlyPriceCNY <= 0 || cfg.ProMonthlyPriceCNY > 10000 {
		return cfg, fmt.Errorf("会员单价必须大于 0")
	}
	if cfg.ExpectedConversionPct <= 0 || cfg.ExpectedConversionPct > 100 {
		return cfg, fmt.Errorf("预期付费率须在 0.01%% ~ 100%% 之间")
	}
	if cfg.TargetMonthlyRevenueCNY <= 0 || cfg.TargetMonthlyRevenueCNY > 10000000 {
		return cfg, fmt.Errorf("目标月收入必须大于 0")
	}
	if cfg.HeavyUserMinBuilds < 3 {
		cfg.HeavyUserMinBuilds = 3
	}
	if cfg.FrequentUserMinDays < 2 {
		cfg.FrequentUserMinDays = 2
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ops_commercial_config SET
			monthly_server_cost_cny = $1,
			monthly_extra_cost_cny = $2,
			pro_monthly_price_cny = $3,
			expected_conversion_pct = $4,
			target_monthly_revenue_cny = $5,
			heavy_user_min_builds = $6,
			frequent_user_min_days = $7,
			updated_at = NOW()
		WHERE id = 1
	`, cfg.MonthlyServerCostCNY, cfg.MonthlyExtraCostCNY, cfg.ProMonthlyPriceCNY,
		cfg.ExpectedConversionPct, cfg.TargetMonthlyRevenueCNY, cfg.HeavyUserMinBuilds, cfg.FrequentUserMinDays)
	if err != nil {
		return cfg, err
	}
	s.RecordAudit(ctx, "admin", "update_commercial_config", "commercial_config", "1",
		fmt.Sprintf("cost=%.0f+%.0f price=%.1f conv=%.2f%% target=%.0f",
			cfg.MonthlyServerCostCNY, cfg.MonthlyExtraCostCNY, cfg.ProMonthlyPriceCNY, cfg.ExpectedConversionPct, cfg.TargetMonthlyRevenueCNY))
	s.InvalidateCache()
	return s.GetCommercialConfig(ctx), nil
}

func (s *Store) QueryCommercial(ctx context.Context, dr DateRange, tf TrafficFilterMode) (CommercialResponse, error) {
	classes := tf.Classes()
	cfg := s.GetCommercialConfig(ctx)
	resp := CommercialResponse{
		Range:       dr,
		TrafficMode: string(tf),
		Config:      cfg,
	}
	resp.RealData.PaymentIntegrated = false
	resp.RealData.ActualPaidRevenueCNY = 0
	resp.RealData.Segments = []UserSegmentRow{}
	resp.RealData.DailyCompute = []DailyComputePoint{}
	resp.RealData.BoardCosts = []BoardCostRow{}
	resp.RealData.MonthlyCostTrend = []MonthlyCostTrendRow{}
	resp.RealData.PaidSignals = []PaidDemandSignal{}

	if s == nil || s.pool == nil {
		return resp, nil
	}

	monthlyTotalCost := cfg.MonthlyServerCostCNY + cfg.MonthlyExtraCostCNY
	dailyCost := monthlyTotalCost / 30.0
	rangeServerCost := round2(dailyCost * float64(dr.Days))
	resp.RealData.RangeServerCostCNY = rangeServerCost

	// 1. Current 30d MAU + range active/frequent/heavy users
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT visitor_id)::bigint
		FROM analytics_visitor_days
		WHERE bj_day BETWEEN ($1::date - 29) AND $1::date AND traffic_class = ANY($2)
	`, dr.EndDay, classes).Scan(&resp.RealData.CurrentMAU)

	_ = s.pool.QueryRow(ctx, `
		WITH per_u AS (
			SELECT visitor_id,
			       COUNT(DISTINCT bj_day)::int AS days,
			       COALESCE(SUM(builds), 0)::int AS builds
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY visitor_id
		)
		SELECT COUNT(*)::bigint,
		       COUNT(*) FILTER (WHERE days >= $4)::bigint,
		       COUNT(*) FILTER (WHERE builds >= $5)::bigint
		FROM per_u
	`, dr.StartDay, dr.EndDay, classes, cfg.FrequentUserMinDays, cfg.HeavyUserMinBuilds).Scan(
		&resp.RealData.RangeActiveUsers, &resp.RealData.FrequentUsers, &resp.RealData.HeavyUsers,
	)

	// 2. User segments by usage intensity
	if rows, err := s.pool.Query(ctx, `
		WITH per_u AS (
			SELECT visitor_id,
			       COUNT(DISTINCT bj_day)::int AS days,
			       COALESCE(SUM(builds), 0)::int AS builds
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY visitor_id
		),
		seg AS (
			SELECT CASE
				WHEN builds >= $5 THEN '重度编译用户'
				WHEN days >= $4 OR builds >= 5 THEN '高频活跃用户'
				WHEN builds >= 1 THEN '轻度尝试用户'
				ELSE '仅访问未编译'
			END AS name,
			CASE
				WHEN builds >= $5 THEN '周期编译 ≥ ' || $5::text || ' 次'
				WHEN days >= $4 OR builds >= 5 THEN '活跃 ≥ ' || $4::text || ' 天或编译 5-' || ($5-1)::text || ' 次'
				WHEN builds >= 1 THEN '编译 1-4 次'
				ELSE '0 次编译'
			END AS rule,
			CASE
				WHEN builds >= $5 THEN 1
				WHEN days >= $4 OR builds >= 5 THEN 2
				WHEN builds >= 1 THEN 3
				ELSE 4
			END AS ord,
			builds
			FROM per_u
		)
		SELECT name, rule, COUNT(*)::bigint, COALESCE(SUM(builds), 0)::bigint
		FROM seg
		GROUP BY name, rule, ord
		ORDER BY ord ASC
	`, dr.StartDay, dr.EndDay, classes, cfg.FrequentUserMinDays, cfg.HeavyUserMinBuilds); err == nil {
		defer rows.Close()
		var sumBuilds int64
		for rows.Next() {
			var r UserSegmentRow
			if rows.Scan(&r.Segment, &r.Rule, &r.Users, &r.Builds) == nil {
				if r.Users > 0 {
					r.AvgBuilds = round2(float64(r.Builds) / float64(r.Users))
				}
				sumBuilds += r.Builds
				resp.RealData.Segments = append(resp.RealData.Segments, r)
			}
		}
		for i := range resp.RealData.Segments {
			resp.RealData.Segments[i].BuildShare = safePct(resp.RealData.Segments[i].Builds, sumBuilds)
		}
	}

	// 3. Real compute consumption & cache savings
	var totalCompileMS, avgColdMS int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*)::bigint,
		       COUNT(*) FILTER (WHERE NOT cache_hit)::bigint,
		       COUNT(*) FILTER (WHERE cache_hit)::bigint,
		       COALESCE(SUM(compile_ms), 0)::bigint,
		       COALESCE(AVG(compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND compile_ms > 0), 0)::bigint
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(
		&resp.RealData.TotalBuilds, &resp.RealData.ColdBuilds, &resp.RealData.CacheHits,
		&totalCompileMS, &avgColdMS,
	)
	resp.RealData.TotalComputeSec = round1(float64(totalCompileMS) / 1000.0)
	// Saved compute seconds = cache_hits * observed avg cold compile duration for same period
	if avgColdMS == 0 {
		avgColdMS = 6000 // conservative 6s fallback only if 0 cold builds in range
	}
	savedSec := float64(resp.RealData.CacheHits) * float64(avgColdMS) / 1000.0
	resp.RealData.CacheSavedSec = round1(savedSec)

	if resp.RealData.TotalBuilds > 0 {
		resp.RealData.EstCostPerBuildCNY = round2(rangeServerCost / float64(resp.RealData.TotalBuilds))
	}
	if resp.RealData.RangeActiveUsers > 0 {
		resp.RealData.EstCostPerActiveCNY = round2(rangeServerCost / float64(resp.RealData.RangeActiveUsers))
	}
	if totalSecWithSavings := resp.RealData.TotalComputeSec + savedSec; totalSecWithSavings > 0 {
		resp.RealData.CacheSavedCostCNY = round2(rangeServerCost * (savedSec / totalSecWithSavings))
	}

	// 4. Daily compute & cost series
	if rows, err := s.pool.Query(ctx, `
		WITH days AS (
			SELECT generate_series($1::date, $2::date, interval '1 day')::date AS d
		),
		agg AS (
			SELECT bj_day AS d,
			       COUNT(*)::bigint AS builds,
			       COUNT(*) FILTER (WHERE cache_hit)::bigint AS hits,
			       COALESCE(SUM(compile_ms), 0)::bigint AS cms
			FROM analytics_build_facts
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY bj_day
		)
		SELECT to_char(days.d, 'YYYY-MM-DD'), to_char(days.d, 'MM-DD'),
		       COALESCE(a.builds, 0), COALESCE(a.hits, 0), COALESCE(a.cms, 0)
		FROM days LEFT JOIN agg a ON a.d = days.d
		ORDER BY days.d ASC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pt DailyComputePoint
			var cms int64
			if rows.Scan(&pt.Day, &pt.Label, &pt.Builds, &pt.CacheHits, &cms) == nil {
				pt.ComputeSec = round1(float64(cms) / 1000.0)
				pt.SavedSec = round1(float64(pt.CacheHits) * float64(avgColdMS) / 1000.0)
				pt.EstCostCNY = round2(dailyCost)
				resp.RealData.DailyCompute = append(resp.RealData.DailyCompute, pt)
			}
		}
	}

	// 5. Per-board compute & allocated server cost
	if rows, err := s.pool.Query(ctx, `
		SELECT base_fqbn,
		       COUNT(*)::bigint AS builds,
		       COUNT(*) FILTER (WHERE NOT cache_hit)::bigint AS cold,
		       COUNT(*) FILTER (WHERE cache_hit)::bigint AS hit,
		       COALESCE(SUM(compile_ms), 0)::bigint AS cms
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY base_fqbn
		ORDER BY cms DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r BoardCostRow
			var cms int64
			if rows.Scan(&r.BaseFQBN, &r.Builds, &r.ColdBuilds, &r.CacheHits, &cms) == nil {
				r.BoardName = FriendlyBoardName(r.BaseFQBN)
				r.ComputeSec = round1(float64(cms) / 1000.0)
				if totalCompileMS > 0 {
					share := float64(cms) / float64(totalCompileMS)
					r.ComputeShare = round1(share * 100.0)
					r.EstCostCNY = round2(rangeServerCost * share)
					if r.Builds > 0 {
						r.AvgCostCNY = round2(r.EstCostCNY / float64(r.Builds))
					}
				}
				resp.RealData.BoardCosts = append(resp.RealData.BoardCosts, r)
			}
		}
	}

	// 6. Monthly operating cost & unit economics trend (last 12 months)
	if rows, err := s.pool.Query(ctx, `
		SELECT to_char(date_trunc('month', bj_day), 'YYYY-MM') AS m,
		       COUNT(*)::bigint AS builds,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE visitor_id <> '')::bigint AS u,
		       COALESCE(SUM(compile_ms), 0)::bigint AS cms
		FROM analytics_build_facts
		WHERE traffic_class = ANY($1)
		GROUP BY 1
		ORDER BY 1 DESC LIMIT 12
	`, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r MonthlyCostTrendRow
			var cms int64
			if rows.Scan(&r.Month, &r.TotalBuilds, &r.ActiveUsers, &cms) == nil {
				r.ComputeSec = round1(float64(cms) / 1000.0)
				r.ServerCostCNY = round2(monthlyTotalCost)
				if r.TotalBuilds > 0 {
					r.CostPerBuildCNY = round2(monthlyTotalCost / float64(r.TotalBuilds))
				}
				resp.RealData.MonthlyCostTrend = append(resp.RealData.MonthlyCostTrend, r)
			}
		}
	}

	// 7. Potential paid demand signals (strictly real observations from surveys + advanced usage)
	var customBoardSurveys, wantSimSurveys, wantBlocksSurveys, multiFileOrCustomOpt int64
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE boards = '需要' OR trim(board_model) <> '')::bigint,
			COUNT(*) FILTER (WHERE simulation = '需要')::bigint,
			COUNT(*) FILTER (WHERE blocks = '需要')::bigint
		FROM studio_survey
	`).Scan(&customBoardSurveys, &wantSimSurveys, &wantBlocksSurveys)
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT visitor_id)::bigint
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		  AND options_summary <> '默认配置' AND options_summary <> ''
	`, dr.StartDay, dr.EndDay, classes).Scan(&multiFileOrCustomOpt)

	resp.RealData.PaidSignals = []PaidDemandSignal{
		{
			Signal:      "重度编译用户",
			MetricValue: fmt.Sprintf("%d 位访客（≥%d次编译）", resp.RealData.HeavyUsers, cfg.HeavyUserMinBuilds),
			Explanation: "对云端队列优先权、更长编译缓存保留、自定义分区/PSRAM 与多文件云同步有最强付费动机。",
		},
		{
			Signal:      "高级板卡参数定制用户",
			MetricValue: fmt.Sprintf("%d 位访客使用非默认配置", multiFileOrCustomOpt),
			Explanation: "主动调整 Flash/PSRAM/Partition/Core 版本的进阶开发者，通常是 Pro 会员与定制板支持的核心客群。",
		},
		{
			Signal:      "定制板卡 / 积木 / 仿真问卷呼声",
			MetricValue: fmt.Sprintf("定制板 %d · 仿真 %d · 积木 %d", customBoardSurveys, wantSimSurveys, wantBlocksSurveys),
			Explanation: "可用于评估教育机构/工作室付费套餐或一次性定制板适配服务。",
		},
	}

	// 8. Commercial Assumption Calculator (strictly labeled as assumption model!)
	resp.AssumptionModel.Label = "商业假设测算模型（基于可配置参数推演，非实际已收款收入）"
	resp.AssumptionModel.TotalMonthlyCostCNY = round2(monthlyTotalCost)
	resp.AssumptionModel.TargetNetProfitCNY = round2(cfg.TargetMonthlyRevenueCNY)
	// Gross revenue required to achieve target net income AFTER paying monthly server + extra costs
	targetGross := cfg.TargetMonthlyRevenueCNY + monthlyTotalCost
	resp.AssumptionModel.TargetGrossRevenueCNY = round2(targetGross)
	if cfg.ProMonthlyPriceCNY > 0 {
		reqPay := int64(math.Ceil(targetGross / cfg.ProMonthlyPriceCNY))
		bePay := int64(math.Ceil(monthlyTotalCost / cfg.ProMonthlyPriceCNY))
		resp.AssumptionModel.RequiredPayingUsers = reqPay
		resp.AssumptionModel.BreakevenPayingUsers = bePay
		if cfg.ExpectedConversionPct > 0 {
			conv := cfg.ExpectedConversionPct / 100.0
			reqMAU := int64(math.Ceil(float64(reqPay) / conv))
			beMAU := int64(math.Ceil(float64(bePay) / conv))
			resp.AssumptionModel.RequiredMAU = reqMAU
			resp.AssumptionModel.BreakevenMAU = beMAU
			if gap := reqMAU - resp.RealData.CurrentMAU; gap > 0 {
				resp.AssumptionModel.MAUGapToTarget = gap
			}
			simPay := float64(resp.RealData.CurrentMAU) * conv
			simRev := simPay * cfg.ProMonthlyPriceCNY
			resp.AssumptionModel.SimulatedPayingAtCurMAU = round2(simPay)
			resp.AssumptionModel.SimulatedRevenueAtCurMAU = round2(simRev)
			if reqMAU > 0 {
				resp.AssumptionModel.TargetProgressPct = round1(math.Min(100.0, float64(resp.RealData.CurrentMAU)*100.0/float64(reqMAU)))
			}
		}
	}

	return resp, nil
}

// ========== Module 10: Durable System Operations History & DB Disk Monitor ==========

type WorkerSamplePoint struct {
	SampledAt       string  `json:"sampled_at"`
	Label           string  `json:"label"`
	WorkerID        string  `json:"worker_id"`
	CPUPct          float64 `json:"cpu_pct"`
	MemPct          float64 `json:"mem_pct"`
	FreeMiB         int     `json:"free_mib"`
	DiskUsedPct     float64 `json:"disk_used_pct"`
	ShmUsedMB       int     `json:"shm_used_mb"`
	SlotLimit       int     `json:"slot_limit"`
	SlotMax         int     `json:"slot_max"`
	QueueDepth      int     `json:"queue_depth"`
	RunningJobs     int     `json:"running_jobs"`
	PGOK            bool    `json:"pg_ok"`
	NATSOK          bool    `json:"nats_ok"`
	CacheTotalBytes int64   `json:"cache_total_bytes"`
	PressureReason  string  `json:"pressure_reason"`
}

type PerfLatencySummary struct {
	TotalBuilds    int64   `json:"total_builds"`
	SuccessBuilds  int64   `json:"success_builds"`
	FailedBuilds   int64   `json:"failed_builds"`
	CacheHitRate   float64 `json:"cache_hit_rate"`
	SplitLinkRate  float64 `json:"split_link_rate"`
	CompileP50MS   int64   `json:"compile_p50_ms"`
	CompileP95MS   int64   `json:"compile_p95_ms"`
	CompileP99MS   int64   `json:"compile_p99_ms"`
	QueueP50MS     int64   `json:"queue_p50_ms"`
	QueueP95MS     int64   `json:"queue_p95_ms"`
	QueueP99MS     int64   `json:"queue_p99_ms"`
	E2EP50MS       int64   `json:"e2e_p50_ms"`
	E2EP95MS       int64   `json:"e2e_p95_ms"`
	E2EP99MS       int64   `json:"e2e_p99_ms"`
}

type PCHSplitStatRow struct {
	Key        string  `json:"key"`
	Builds     int64   `json:"builds"`
	SharePct   float64 `json:"share_pct"`
	P50MS      int64   `json:"p50_ms"`
	P95MS      int64   `json:"p95_ms"`
}

type GCRunRow struct {
	ID              int64  `json:"id"`
	RanAt           string `json:"ran_at"`
	Source          string `json:"source"`
	DryRun          bool   `json:"dry_run"`
	JobsDeleted     int64  `json:"jobs_deleted"`
	CacheDeleted    int64  `json:"cache_deleted"`
	EventsDeleted   int64  `json:"events_deleted"`
	SessionsDeleted int64  `json:"sessions_deleted"`
	BytesReclaimed  int64  `json:"bytes_reclaimed"`
	KeptBytes       int64  `json:"kept_bytes"`
	DurationMS      int    `json:"duration_ms"`
	Notes           string `json:"notes"`
}

type SystemEventRow struct {
	ID         int64  `json:"id"`
	OccurredAt string `json:"occurred_at"`
	Severity   string `json:"severity"`
	Component  string `json:"component"`
	EventCode  string `json:"event_code"`
	Summary    string `json:"summary"`
}

type FailureDiagRow struct {
	JobID           string `json:"job_id"`
	CreatedAt       string `json:"created_at"`
	BaseFQBN        string `json:"base_fqbn"`
	BoardName       string `json:"board_name"`
	CoreVersion     string `json:"core_version"`
	FailureCategory string `json:"failure_category"`
	CategoryLabel   string `json:"category_label"`
	MissingHeader   string `json:"missing_header"`
	TrafficClass    string `json:"traffic_class"`
	CompileMS       int    `json:"compile_ms"`
	LogExcerpt      string `json:"log_excerpt"`
	LogNote         string `json:"log_note,omitempty"`
}

type TableStorageRow struct {
	TableName  string `json:"table_name"`
	RowCount   int64  `json:"row_count"`
	TotalBytes int64  `json:"total_bytes"`
	Retention  string `json:"retention"`
}

type SysOpsHistoryResponse struct {
	Range           DateRange           `json:"range"`
	TrafficMode     string              `json:"traffic_mode"`
	Latency         PerfLatencySummary  `json:"latency"`
	WorkerHistory   []WorkerSamplePoint `json:"worker_history"`
	LinkModeStats   []PCHSplitStatRow   `json:"link_mode_stats"`
	PCHStats        []PCHSplitStatRow   `json:"pch_stats"`
	GCRuns          []GCRunRow          `json:"gc_runs"`
	SystemEvents    []SystemEventRow    `json:"system_events"`
	RecentFailures  []FailureDiagRow    `json:"recent_failures"`
	StorageMonitor  []TableStorageRow   `json:"storage_monitor"`
	TotalAnalyticsB int64               `json:"total_analytics_bytes"`
	DroppedEvents   int64               `json:"dropped_events"`
}

func (s *Store) QuerySysOpsHistory(ctx context.Context, dr DateRange, tf TrafficFilterMode) (SysOpsHistoryResponse, error) {
	classes := tf.Classes()
	resp := SysOpsHistoryResponse{
		Range:          dr,
		TrafficMode:    string(tf),
		WorkerHistory:  []WorkerSamplePoint{},
		LinkModeStats:  []PCHSplitStatRow{},
		PCHStats:       []PCHSplitStatRow{},
		GCRuns:         []GCRunRow{},
		SystemEvents:   []SystemEventRow{},
		RecentFailures: []FailureDiagRow{},
		StorageMonitor: []TableStorageRow{},
		DroppedEvents:  s.DroppedCount(),
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Exact P50/P95/P99 compile, queue, e2e latencies (survives Worker restart & GC!)
	var cacheHits, splitLinks, nonCacheOK int64
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*)::bigint,
			COUNT(*) FILTER (WHERE status = 'succeeded')::bigint,
			COUNT(*) FILTER (WHERE status = 'failed')::bigint,
			COUNT(*) FILTER (WHERE cache_hit)::bigint,
			COUNT(*) FILTER (WHERE status = 'succeeded' AND NOT cache_hit)::bigint,
			COUNT(*) FILTER (WHERE status = 'succeeded' AND NOT cache_hit AND link_mode = 'split-link')::bigint,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint,
			COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::bigint,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY queue_ms) FILTER (WHERE status = 'succeeded'), 0)::bigint,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY queue_ms) FILTER (WHERE status = 'succeeded'), 0)::bigint,
			COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY queue_ms) FILTER (WHERE status = 'succeeded'), 0)::bigint,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY e2e_ms) FILTER (WHERE status = 'succeeded'), 0)::bigint,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY e2e_ms) FILTER (WHERE status = 'succeeded'), 0)::bigint,
			COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY e2e_ms) FILTER (WHERE status = 'succeeded'), 0)::bigint
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
	`, dr.StartDay, dr.EndDay, classes).Scan(
		&resp.Latency.TotalBuilds, &resp.Latency.SuccessBuilds, &resp.Latency.FailedBuilds,
		&cacheHits, &nonCacheOK, &splitLinks,
		&resp.Latency.CompileP50MS, &resp.Latency.CompileP95MS, &resp.Latency.CompileP99MS,
		&resp.Latency.QueueP50MS, &resp.Latency.QueueP95MS, &resp.Latency.QueueP99MS,
		&resp.Latency.E2EP50MS, &resp.Latency.E2EP95MS, &resp.Latency.E2EP99MS,
	)
	resp.Latency.CacheHitRate = safePct(cacheHits, resp.Latency.SuccessBuilds)
	resp.Latency.SplitLinkRate = safePct(splitLinks, nonCacheOK)

	// 2. Link Mode & PCH performance breakdown
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(link_mode,''), 'standard') AS lm,
		       COUNT(*)::bigint,
		       COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY compile_ms), 0)::bigint,
		       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms), 0)::bigint
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3) AND status = 'succeeded'
		GROUP BY lm ORDER BY COUNT(*) DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r PCHSplitStatRow
			if rows.Scan(&r.Key, &r.Builds, &r.P50MS, &r.P95MS) == nil {
				r.SharePct = safePct(r.Builds, resp.Latency.SuccessBuilds)
				resp.LinkModeStats = append(resp.LinkModeStats, r)
			}
		}
	}

	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(pch_class,''), '未记录/不适用') AS pch,
		       COUNT(*)::bigint,
		       COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY compile_ms), 0)::bigint,
		       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms), 0)::bigint
		FROM analytics_build_facts
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3) AND status = 'succeeded' AND NOT cache_hit
		GROUP BY pch ORDER BY COUNT(*) DESC LIMIT 12
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r PCHSplitStatRow
			if rows.Scan(&r.Key, &r.Builds, &r.P50MS, &r.P95MS) == nil {
				r.SharePct = safePct(r.Builds, nonCacheOK)
				resp.PCHStats = append(resp.PCHStats, r)
			}
		}
	}

	// 3. Persisted Worker resource telemetry samples (downsampled cleanly to <= 120 points)
	if rows, err := s.pool.Query(ctx, `
		WITH scoped AS (
			SELECT sampled_at, worker_id, cpu_pct, mem_pct, free_mib, disk_used_pct, shm_used_mb,
			       slot_limit, slot_max, queue_depth, running_jobs, pg_ok, nats_ok, cache_total_bytes, pressure_reason,
			       ROW_NUMBER() OVER (ORDER BY sampled_at ASC) AS rn,
			       COUNT(*) OVER () AS tot
			FROM analytics_worker_samples
			WHERE bj_day BETWEEN $1::date AND $2::date
		)
		SELECT to_char(sampled_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI'),
		       to_char(sampled_at AT TIME ZONE 'Asia/Shanghai', 'MM-DD HH24:MI'),
		       worker_id, cpu_pct, mem_pct, free_mib, disk_used_pct, shm_used_mb,
		       slot_limit, slot_max, queue_depth, running_jobs, pg_ok, nats_ok, cache_total_bytes, pressure_reason
		FROM scoped
		WHERE tot <= 120 OR (rn % GREATEST(1, (tot / 120)::int)) = 0 OR rn = tot
		ORDER BY sampled_at ASC
	`, dr.StartDay, dr.EndDay); err == nil {
		defer rows.Close()
		for rows.Next() {
			var p WorkerSamplePoint
			if rows.Scan(&p.SampledAt, &p.Label, &p.WorkerID, &p.CPUPct, &p.MemPct, &p.FreeMiB,
				&p.DiskUsedPct, &p.ShmUsedMB, &p.SlotLimit, &p.SlotMax, &p.QueueDepth, &p.RunningJobs,
				&p.PGOK, &p.NATSOK, &p.CacheTotalBytes, &p.PressureReason) == nil {
				p.CPUPct = round1(p.CPUPct)
				p.MemPct = round1(p.MemPct)
				p.DiskUsedPct = round1(p.DiskUsedPct)
				resp.WorkerHistory = append(resp.WorkerHistory, p)
			}
		}
	}

	// 4. GC & cache reclamation history
	if rows, err := s.pool.Query(ctx, `
		SELECT id, to_char(ran_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI:SS'),
		       source, dry_run, jobs_deleted, cache_deleted, events_deleted, sessions_deleted,
		       bytes_reclaimed, kept_bytes, duration_ms, notes
		FROM analytics_gc_runs
		ORDER BY ran_at DESC LIMIT 40
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var g GCRunRow
			if rows.Scan(&g.ID, &g.RanAt, &g.Source, &g.DryRun, &g.JobsDeleted, &g.CacheDeleted,
				&g.EventsDeleted, &g.SessionsDeleted, &g.BytesReclaimed, &g.KeptBytes, &g.DurationMS, &g.Notes) == nil {
				resp.GCRuns = append(resp.GCRuns, g)
			}
		}
	}

	// 5. System anomaly events
	if rows, err := s.pool.Query(ctx, `
		SELECT id, to_char(occurred_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI:SS'),
		       severity, component, event_code, summary
		FROM analytics_system_events
		ORDER BY occurred_at DESC LIMIT 40
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var ev SystemEventRow
			if rows.Scan(&ev.ID, &ev.OccurredAt, &ev.Severity, &ev.Component, &ev.EventCode, &ev.Summary) == nil {
				resp.SystemEvents = append(resp.SystemEvents, ev)
			}
		}
	}

	// 6. Recent build failure diagnostics (from durable facts + optional live log excerpt if still retained)
	if rows, err := s.pool.Query(ctx, `
		SELECT f.job_id,
		       to_char(f.created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI:SS'),
		       f.base_fqbn, f.core_version, f.failure_category, f.missing_header, f.traffic_class, f.compile_ms,
		       `+buildLogColumns+`
		FROM analytics_build_facts f
		LEFT JOIN build_jobs j ON j.job_id = f.job_id
		WHERE f.bj_day BETWEEN $1::date AND $2::date
		  AND f.traffic_class = ANY($3)
		  AND f.status = 'failed'
		ORDER BY f.created_at DESC LIMIT 40
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var d FailureDiagRow
			var log buildLog
			if rows.Scan(&d.JobID, &d.CreatedAt, &d.BaseFQBN, &d.CoreVersion, &d.FailureCategory,
				&d.MissingHeader, &d.TrafficClass, &d.CompileMS, &log.tail, &log.message, &log.truncated) == nil {
				d.LogExcerpt, d.LogNote = log.excerpt(true)
				d.BoardName = FriendlyBoardName(d.BaseFQBN)
				d.CategoryLabel = FriendlyFailureCategory(d.FailureCategory)
				resp.RecentFailures = append(resp.RecentFailures, d)
			}
		}
	}

	// 7. PostgreSQL analytics storage & disk growth monitor
	retentionMap := map[string]string{
		"analytics_daily_rollups":  "永久保留（汇总）",
		"analytics_hourly_rollups": "永久保留（汇总）",
		"analytics_build_facts":    "永久保留（去标识化）",
		"analytics_visitors":       "永久保留（去标识化）",
		"analytics_visitor_days":   "永久保留（去标识化）",
		"analytics_events":         "限期 90 天（自动清理）",
		"analytics_sessions":       "限期 90 天（自动清理）",
		"analytics_worker_samples": "限期 180 天（自动清理）",
		"analytics_gc_runs":        "永久保留（审计）",
		"analytics_system_events":  "永久保留（审计）",
		"ops_demand_items":         "长期保留（可编辑/删除）",
		"ops_utm_links":            "长期保留",
		"studio_survey":            "支持管理员按隐私删除",
		"library_requests":         "支持管理员按隐私删除",
		"build_jobs":               "限期 7 天（含源码，GC 清理）",
		"artifact_cache_index":     "限期 30 天（可重建缓存）",
	}
	if rows, err := s.pool.Query(ctx, `
		SELECT c.relname,
		       GREATEST(0, COALESCE(s.n_live_tup, 0))::bigint,
		       pg_total_relation_size(c.oid)::bigint
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
		WHERE n.nspname = 'public'
		  AND c.relkind = 'r'
		  AND (c.relname LIKE 'analytics_%' OR c.relname LIKE 'ops_%' OR c.relname IN ('build_jobs','artifact_cache_index','studio_survey','library_requests'))
		ORDER BY pg_total_relation_size(c.oid) DESC
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r TableStorageRow
			if rows.Scan(&r.TableName, &r.RowCount, &r.TotalBytes) == nil {
				r.Retention = retentionMap[r.TableName]
				if r.Retention == "" {
					r.Retention = "标准保留"
				}
				if r.TableName != "build_jobs" && r.TableName != "artifact_cache_index" {
					resp.TotalAnalyticsB += r.TotalBytes
				}
				resp.StorageMonitor = append(resp.StorageMonitor, r)
			}
		}
	}

	return resp, nil
}
