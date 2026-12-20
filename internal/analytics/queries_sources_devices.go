package analytics

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// ========== Module 3: Traffic Sources & UTM Link Builder ==========

type ChannelRow struct {
	Channel        string  `json:"channel"`
	Label          string  `json:"label"`
	Visitors       int64   `json:"visitors"`
	Sessions       int64   `json:"sessions"`
	Pageviews      int64   `json:"pageviews"`
	Builders       int64   `json:"builders"`
	BuildOKUsers   int64   `json:"build_ok_users"`
	Builds         int64   `json:"builds"`
	Downloads      int64   `json:"downloads"`
	FlashSuccesses int64   `json:"flash_successes"`
	ConversionPct  float64 `json:"conversion_pct"`
	SharePct       float64 `json:"share_pct"`
}

type ReferrerRow struct {
	Domain        string  `json:"domain"`
	Channel       string  `json:"channel"`
	Visitors      int64   `json:"visitors"`
	Sessions      int64   `json:"sessions"`
	Builders      int64   `json:"builders"`
	ConversionPct float64 `json:"conversion_pct"`
}

type UTMCampaignRow struct {
	UTMSource     string  `json:"utm_source"`
	UTMMedium     string  `json:"utm_medium"`
	UTMCampaign   string  `json:"utm_campaign"`
	UTMContent    string  `json:"utm_content"`
	Channel       string  `json:"channel"`
	Visitors      int64   `json:"visitors"`
	Sessions      int64   `json:"sessions"`
	Builders      int64   `json:"builders"`
	ConversionPct float64 `json:"conversion_pct"`
}

type SavedUTMLink struct {
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	Channel     string `json:"channel"`
	UTMSource   string `json:"utm_source"`
	UTMMedium   string `json:"utm_medium"`
	UTMCampaign string `json:"utm_campaign"`
	UTMContent  string `json:"utm_content"`
	TargetPath  string `json:"target_path"`
	FullURL     string `json:"full_url"`
	Notes       string `json:"notes"`
	CreatedAt   string `json:"created_at"`
}

type SourcesResponse struct {
	Range        DateRange        `json:"range"`
	TrafficMode  string           `json:"traffic_mode"`
	Disclaimer   string           `json:"disclaimer"`
	TotalUV      int64            `json:"total_uv"`
	Channels     []ChannelRow     `json:"channels"`
	Referrers    []ReferrerRow    `json:"referrers"`
	UTMCampaigns []UTMCampaignRow `json:"utm_campaigns"`
	SavedLinks   []SavedUTMLink   `json:"saved_links"`
}

func (s *Store) QuerySources(ctx context.Context, dr DateRange, tf TrafficFilterMode) (SourcesResponse, error) {
	classes := tf.Classes()
	resp := SourcesResponse{
		Range:        dr,
		TrafficMode:  string(tf),
		Disclaimer:   "来源归因仅基于真实 UTM 参数、安全过滤后的引荐域名（仅保留主域名、去除敏感参数）及微信/QQ内置浏览器特征；无法可靠识别时如实归为「未知来源」，绝不伪造归因。",
		Channels:     []ChannelRow{},
		Referrers:    []ReferrerRow{},
		UTMCampaigns: []UTMCampaignRow{},
		SavedLinks:   []SavedUTMLink{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	// 1. Channel summary from analytics_visitor_days (exact per-channel distinct visitors)
	var sumUV int64
	if rows, err := s.pool.Query(ctx, `
		SELECT channel,
		       COUNT(DISTINCT visitor_id)::bigint AS uv,
		       COALESCE(SUM(sessions), 0)::bigint AS sess,
		       COALESCE(SUM(pageviews), 0)::bigint AS pv,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE builds > 0)::bigint AS builders,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE build_successes > 0)::bigint AS ok_u,
		       COALESCE(SUM(builds), 0)::bigint AS builds,
		       COALESCE(SUM(downloads), 0)::bigint AS dl,
		       COALESCE(SUM(flash_successes), 0)::bigint AS fl
		FROM analytics_visitor_days
		WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
		GROUP BY channel
		ORDER BY uv DESC, builds DESC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r ChannelRow
			if rows.Scan(&r.Channel, &r.Visitors, &r.Sessions, &r.Pageviews, &r.Builders, &r.BuildOKUsers, &r.Builds, &r.Downloads, &r.FlashSuccesses) == nil {
				r.Label = FriendlyChannelName(r.Channel)
				r.ConversionPct = safePct(r.Builders, r.Visitors)
				sumUV += r.Visitors
				resp.Channels = append(resp.Channels, r)
			}
		}
	}
	resp.TotalUV = sumUV
	for i := range resp.Channels {
		resp.Channels[i].SharePct = safePct(resp.Channels[i].Visitors, sumUV)
	}

	// 2. External referrer domains
	if rows, err := s.pool.Query(ctx, `
		SELECT referrer_domain, channel,
		       COUNT(DISTINCT visitor_id)::bigint AS uv,
		       COUNT(*)::bigint AS sess,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE furthest_stage >= 5)::bigint AS builders
		FROM analytics_sessions
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND referrer_domain <> ''
		GROUP BY referrer_domain, channel
		ORDER BY uv DESC LIMIT 30
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r ReferrerRow
			if rows.Scan(&r.Domain, &r.Channel, &r.Visitors, &r.Sessions, &r.Builders) == nil {
				r.ConversionPct = safePct(r.Builders, r.Visitors)
				resp.Referrers = append(resp.Referrers, r)
			}
		}
	}

	// 3. UTM Campaigns
	if rows, err := s.pool.Query(ctx, `
		SELECT utm_source, utm_medium, utm_campaign, utm_content, channel,
		       COUNT(DISTINCT visitor_id)::bigint AS uv,
		       COUNT(*)::bigint AS sess,
		       COUNT(DISTINCT visitor_id) FILTER (WHERE furthest_stage >= 5)::bigint AS builders
		FROM analytics_sessions
		WHERE bj_day BETWEEN $1::date AND $2::date
		  AND traffic_class = ANY($3)
		  AND (utm_source <> '' OR utm_campaign <> '')
		GROUP BY utm_source, utm_medium, utm_campaign, utm_content, channel
		ORDER BY uv DESC LIMIT 50
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r UTMCampaignRow
			if rows.Scan(&r.UTMSource, &r.UTMMedium, &r.UTMCampaign, &r.UTMContent, &r.Channel, &r.Visitors, &r.Sessions, &r.Builders) == nil {
				r.ConversionPct = safePct(r.Builders, r.Visitors)
				resp.UTMCampaigns = append(resp.UTMCampaigns, r)
			}
		}
	}

	// 4. Saved UTM promotion links
	resp.SavedLinks, _ = s.ListUTMLinks(ctx)
	return resp, nil
}

func (s *Store) ListUTMLinks(ctx context.Context) ([]SavedUTMLink, error) {
	out := []SavedUTMLink{}
	if s == nil || s.pool == nil {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, label, channel, utm_source, utm_medium, utm_campaign, utm_content, target_path, full_url, notes,
		       to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
		FROM ops_utm_links
		ORDER BY created_at DESC LIMIT 100
	`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var l SavedUTMLink
		if rows.Scan(&l.ID, &l.Label, &l.Channel, &l.UTMSource, &l.UTMMedium, &l.UTMCampaign, &l.UTMContent, &l.TargetPath, &l.FullURL, &l.Notes, &l.CreatedAt) == nil {
			out = append(out, l)
		}
	}
	return out, nil
}

func (s *Store) CreateUTMLink(ctx context.Context, baseOrigin, label, utmSource, utmMedium, utmCampaign, utmContent, targetPath, notes string) (SavedUTMLink, error) {
	var link SavedUTMLink
	utmSource = strings.ToLower(sanitizeTag(utmSource, 64))
	utmMedium = strings.ToLower(sanitizeTag(utmMedium, 64))
	utmCampaign = sanitizeTag(utmCampaign, 80)
	utmContent = sanitizeTag(utmContent, 80)
	label = sanitizeTag(label, 80)
	notes = sanitizeTag(notes, 200)
	if utmSource == "" {
		return link, fmt.Errorf("utm_source 不能为空")
	}
	if label == "" {
		label = utmSource + " / " + utmCampaign
	}
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" || !strings.HasPrefix(targetPath, "/") || strings.HasPrefix(targetPath, "//") {
		targetPath = "/"
	}
	if baseOrigin == "" {
		baseOrigin = "https://goodicc.shop"
	}
	baseOrigin = strings.TrimRight(baseOrigin, "/")

	q := url.Values{}
	q.Set("utm_source", utmSource)
	if utmMedium != "" {
		q.Set("utm_medium", utmMedium)
	}
	if utmCampaign != "" {
		q.Set("utm_campaign", utmCampaign)
	}
	if utmContent != "" {
		q.Set("utm_content", utmContent)
	}
	fullURL := baseOrigin + targetPath + "?" + q.Encode()
	attr := ClassifyAttribution(utmSource, utmMedium, utmCampaign, utmContent, "", "", "", true)

	err := s.pool.QueryRow(ctx, `
		INSERT INTO ops_utm_links (label, channel, utm_source, utm_medium, utm_campaign, utm_content, target_path, full_url, notes)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI')
	`, label, attr.Channel, utmSource, utmMedium, utmCampaign, utmContent, targetPath, fullURL, notes).Scan(&link.ID, &link.CreatedAt)
	if err != nil {
		return link, err
	}
	link.Label = label
	link.Channel = attr.Channel
	link.UTMSource = utmSource
	link.UTMMedium = utmMedium
	link.UTMCampaign = utmCampaign
	link.UTMContent = utmContent
	link.TargetPath = targetPath
	link.FullURL = fullURL
	link.Notes = notes
	s.RecordAudit(ctx, "admin", "create_utm_link", "utm_link", fmt.Sprintf("%d", link.ID), label+" -> "+utmSource)
	return link, nil
}

func (s *Store) DeleteUTMLink(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM ops_utm_links WHERE id = $1`, id)
	if err == nil {
		s.RecordAudit(ctx, "admin", "delete_utm_link", "utm_link", fmt.Sprintf("%d", id), "deleted UTM link")
	}
	return err
}

// ========== Module 4: User Device Profile & Compatibility ==========

type DeviceMetricRow struct {
	Name             string  `json:"name"`
	Label            string  `json:"label"`
	Visitors         int64   `json:"visitors"`
	SharePct         float64 `json:"share_pct"`
	Builds           int64   `json:"builds"`
	BuildSuccessRate float64 `json:"build_success_rate"`
	FlashStarts      int64   `json:"flash_starts"`
	FlashSuccesses   int64   `json:"flash_successes"`
	FlashSuccessRate float64 `json:"flash_success_rate"`
}

type CapabilitySummary struct {
	WebSerialYes     int64   `json:"webserial_yes"`
	WebSerialNo      int64   `json:"webserial_no"`
	WebSerialUnknown int64   `json:"webserial_unknown"`
	WebSerialPct     float64 `json:"webserial_pct"`
	WebUSBYes        int64   `json:"webusb_yes"`
	WebUSBNo         int64   `json:"webusb_no"`
	WebUSBUnknown    int64   `json:"webusb_unknown"`
	WebUSBPct        float64 `json:"webusb_pct"`
}

type DeviceTrendPoint struct {
	Day     string `json:"day"`
	Label   string `json:"label"`
	Desktop int64  `json:"desktop"`
	Mobile  int64  `json:"mobile"`
	Tablet  int64  `json:"tablet"`
	Unknown int64  `json:"unknown"`
}

type CompatIssueRow struct {
	DeviceType  string `json:"device_type"`
	OSFamily    string `json:"os_family"`
	Browser     string `json:"browser"`
	EventName   string `json:"event_name"`
	ErrorCode   string `json:"error_code"`
	Events      int64  `json:"events"`
	UniqueUsers int64  `json:"unique_users"`
}

type DevicesResponse struct {
	Range        DateRange          `json:"range"`
	TrafficMode  string             `json:"traffic_mode"`
	Disclaimer   string             `json:"disclaimer"`
	DeviceTypes  []DeviceMetricRow  `json:"device_types"`
	OSFamilies   []DeviceMetricRow  `json:"os_families"`
	Browsers     []DeviceMetricRow  `json:"browsers"`
	Capabilities CapabilitySummary  `json:"capabilities"`
	Trend        []DeviceTrendPoint `json:"trend"`
	CompatIssues []CompatIssueRow   `json:"compat_issues"`
}

func FriendlyDeviceType(d string) string {
	switch d {
	case "desktop":
		return "电脑端 (Desktop)"
	case "mobile":
		return "手机端 (Mobile)"
	case "tablet":
		return "平板端 (Tablet)"
	default:
		return "未知设备"
	}
}

func (s *Store) QueryDevices(ctx context.Context, dr DateRange, tf TrafficFilterMode) (DevicesResponse, error) {
	classes := tf.Classes()
	resp := DevicesResponse{
		Range:        dr,
		TrafficMode:  string(tf),
		Disclaimer:   "设备画像仅基于标准 User-Agent 与浏览器接口能力检测（非侵入式指纹）。鸿蒙系统仅在出现明确 HarmonyOS/OpenHarmony/HMOS/ArkWeb 标识时归为 HarmonyOS；部分鸿蒙 4.x 兼容安卓 WebView 的浏览器无法可靠区分，会如实保留为 Android 或未知。",
		DeviceTypes:  []DeviceMetricRow{},
		OSFamilies:   []DeviceMetricRow{},
		Browsers:     []DeviceMetricRow{},
		Trend:        []DeviceTrendPoint{},
		CompatIssues: []CompatIssueRow{},
	}
	if s == nil || s.pool == nil {
		return resp, nil
	}

	queryDim := func(col string, labelFn func(string) string) []DeviceMetricRow {
		out := []DeviceMetricRow{}
		rows, err := s.pool.Query(ctx, fmt.Sprintf(`
			SELECT %s AS dim,
			       COUNT(DISTINCT visitor_id)::bigint AS uv,
			       COALESCE(SUM(builds), 0)::bigint AS builds,
			       COALESCE(SUM(build_successes), 0)::bigint AS bok,
			       COALESCE(SUM(build_failures), 0)::bigint AS bfail,
			       COALESCE(SUM(flash_starts), 0)::bigint AS fstart,
			       COALESCE(SUM(flash_successes), 0)::bigint AS fok
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY %s
			ORDER BY uv DESC, builds DESC
		`, col, col), dr.StartDay, dr.EndDay, classes)
		if err != nil {
			return out
		}
		defer rows.Close()
		var tot int64
		for rows.Next() {
			var r DeviceMetricRow
			var bok, bfail int64
			if rows.Scan(&r.Name, &r.Visitors, &r.Builds, &bok, &bfail, &r.FlashStarts, &r.FlashSuccesses) == nil {
				r.Label = labelFn(r.Name)
				r.BuildSuccessRate = safePct(bok, bok+bfail)
				r.FlashSuccessRate = safePct(r.FlashSuccesses, r.FlashStarts)
				tot += r.Visitors
				out = append(out, r)
			}
		}
		for i := range out {
			out[i].SharePct = safePct(out[i].Visitors, tot)
		}
		return out
	}

	resp.DeviceTypes = queryDim("device_type", FriendlyDeviceType)
	resp.OSFamilies = queryDim("os_family", func(v string) string {
		if v == "" || v == "unknown" {
			return "未知系统"
		}
		return v
	})
	resp.Browsers = queryDim("browser_family", func(v string) string {
		if v == "" || v == "unknown" {
			return "未知浏览器"
		}
		return v
	})

	// WebSerial & WebUSB capability counts (distinct visitors in period)
	_ = s.pool.QueryRow(ctx, `
		WITH vis AS (
			SELECT DISTINCT vd.visitor_id, v.supports_webserial, v.supports_webusb
			FROM analytics_visitor_days vd
			JOIN analytics_visitors v ON v.visitor_id = vd.visitor_id
			WHERE vd.bj_day BETWEEN $1::date AND $2::date AND vd.traffic_class = ANY($3)
		)
		SELECT
			COUNT(*) FILTER (WHERE supports_webserial IS TRUE)::bigint,
			COUNT(*) FILTER (WHERE supports_webserial IS FALSE)::bigint,
			COUNT(*) FILTER (WHERE supports_webserial IS NULL)::bigint,
			COUNT(*) FILTER (WHERE supports_webusb IS TRUE)::bigint,
			COUNT(*) FILTER (WHERE supports_webusb IS FALSE)::bigint,
			COUNT(*) FILTER (WHERE supports_webusb IS NULL)::bigint
		FROM vis
	`, dr.StartDay, dr.EndDay, classes).Scan(
		&resp.Capabilities.WebSerialYes, &resp.Capabilities.WebSerialNo, &resp.Capabilities.WebSerialUnknown,
		&resp.Capabilities.WebUSBYes, &resp.Capabilities.WebUSBNo, &resp.Capabilities.WebUSBUnknown,
	)
	resp.Capabilities.WebSerialPct = safePct(resp.Capabilities.WebSerialYes, resp.Capabilities.WebSerialYes+resp.Capabilities.WebSerialNo)
	resp.Capabilities.WebUSBPct = safePct(resp.Capabilities.WebUSBYes, resp.Capabilities.WebUSBYes+resp.Capabilities.WebUSBNo)

	// Mobile vs Desktop daily trend
	if rows, err := s.pool.Query(ctx, `
		WITH days AS (
			SELECT generate_series($1::date, $2::date, interval '1 day')::date AS d
		),
		agg AS (
			SELECT bj_day AS d,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE device_type = 'desktop')::bigint AS desk,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE device_type = 'mobile')::bigint AS mob,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE device_type = 'tablet')::bigint AS tab,
			       COUNT(DISTINCT visitor_id) FILTER (WHERE device_type NOT IN ('desktop','mobile','tablet'))::bigint AS unk
			FROM analytics_visitor_days
			WHERE bj_day BETWEEN $1::date AND $2::date AND traffic_class = ANY($3)
			GROUP BY bj_day
		)
		SELECT to_char(days.d, 'YYYY-MM-DD'), to_char(days.d, 'MM-DD'),
		       COALESCE(a.desk, 0), COALESCE(a.mob, 0), COALESCE(a.tab, 0), COALESCE(a.unk, 0)
		FROM days LEFT JOIN agg a ON a.d = days.d
		ORDER BY days.d ASC
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var pt DeviceTrendPoint
			if rows.Scan(&pt.Day, &pt.Label, &pt.Desktop, &pt.Mobile, &pt.Tablet, &pt.Unknown) == nil {
				resp.Trend = append(resp.Trend, pt)
			}
		}
	}

	// Device compatibility issue rankings (connect_fail / flash_failed grouped by device/OS/browser/error_code)
	if rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(s.device_type, 'unknown'),
		       COALESCE(s.os_family, 'unknown'),
		       COALESCE(s.browser_family, 'unknown'),
		       e.event_name,
		       COALESCE(NULLIF(e.meta->>'error_code', ''), 'unspecified') AS err_code,
		       COUNT(*)::bigint AS evs,
		       COUNT(DISTINCT e.visitor_id)::bigint AS uniq_u
		FROM analytics_events e
		LEFT JOIN analytics_sessions s ON s.session_id = e.session_id
		WHERE e.bj_day BETWEEN $1::date AND $2::date
		  AND e.traffic_class = ANY($3)
		  AND e.event_name IN ('device_connect_fail', 'flash_failed')
		GROUP BY 1,2,3,4,5
		ORDER BY uniq_u DESC, evs DESC
		LIMIT 30
	`, dr.StartDay, dr.EndDay, classes); err == nil {
		defer rows.Close()
		for rows.Next() {
			var r CompatIssueRow
			if rows.Scan(&r.DeviceType, &r.OSFamily, &r.Browser, &r.EventName, &r.ErrorCode, &r.Events, &r.UniqueUsers) == nil {
				resp.CompatIssues = append(resp.CompatIssues, r)
			}
		}
	}

	return resp, nil
}

// RecordAudit writes an immutable operational audit trail row.
func (s *Store) RecordAudit(ctx context.Context, actor, action, targetType, targetID, summary string) {
	if s == nil || s.pool == nil {
		return
	}
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO ops_audit_log (actor, action, target_type, target_id, summary)
		VALUES ($1,$2,$3,$4,$5)
	`, sanitizeTag(actor, 32), sanitizeTag(action, 48), sanitizeTag(targetType, 32), sanitizeTag(targetID, 64), sanitizeTag(summary, 240))
}
