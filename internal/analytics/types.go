package analytics

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// BJLocation is fixed Asia/Shanghai (UTC+8) used consistently across all product operations rollups and UI.
var BJLocation = time.FixedZone("Asia/Shanghai", 8*3600)

// TrafficClass classifies requests strictly on the server side.
// NEVER infer test traffic solely from no_cache=true.
type TrafficClass string

const (
	TrafficExternal            TrafficClass = "external"
	TrafficAITest              TrafficClass = "ai_test"
	TrafficAdminInternal       TrafficClass = "admin_internal"
	TrafficAutomatedTest       TrafficClass = "automated_test"
	TrafficWarmup              TrafficClass = "warmup"
	TrafficHealthCheck         TrafficClass = "health_check"
	TrafficBot                 TrafficClass = "bot"
	TrafficHistoricalUncertain TrafficClass = "historical_uncertain"
)

// IsValidTrafficClass validates an explicit traffic class tag for reclassification / APIs.
func IsValidTrafficClass(raw string) (TrafficClass, bool) {
	switch TrafficClass(strings.TrimSpace(raw)) {
	case TrafficExternal, TrafficAITest, TrafficAdminInternal, TrafficAutomatedTest,
		TrafficWarmup, TrafficHealthCheck, TrafficBot, TrafficHistoricalUncertain:
		return TrafficClass(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// TrafficFilterMode selects which TrafficClasses are included in an analytics query.
type TrafficFilterMode string

const (
	FilterRealOnly           TrafficFilterMode = "external"            // Default: real external traffic only (excludes known AI/internal/automated/bot/warmup/health)
	FilterRealAndHistorical  TrafficFilterMode = "external_historical" // External + historical_uncertain pre-upgrade rows
	FilterAll                TrafficFilterMode = "all"                 // All traffic classes
	FilterAITestOnly         TrafficFilterMode = "ai_test"             // Only AI agent testing traffic
	FilterAIAndAutomated     TrafficFilterMode = "ai_and_auto"         // AI agent tests + automated CI/headless/load tests
	FilterInternalAndTesting TrafficFilterMode = "internal_test"       // Admin internal + AI test + automated test + warmup + health
)

func ParseTrafficFilter(raw string) TrafficFilterMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "external", "real":
		return FilterRealOnly
	case "external_historical", "with_historical", "historical":
		return FilterRealAndHistorical
	case "all":
		return FilterAll
	case "ai_test", "ai":
		return FilterAITestOnly
	case "ai_and_auto", "ai_auto", "automated":
		return FilterAIAndAutomated
	case "internal_test", "test", "internal":
		return FilterInternalAndTesting
	default:
		return FilterRealOnly
	}
}

func (m TrafficFilterMode) Classes() []string {
	switch m {
	case FilterRealOnly:
		return []string{string(TrafficExternal)}
	case FilterRealAndHistorical:
		return []string{string(TrafficExternal), string(TrafficHistoricalUncertain)}
	case FilterAITestOnly:
		return []string{string(TrafficAITest)}
	case FilterAIAndAutomated:
		return []string{string(TrafficAITest), string(TrafficAutomatedTest)}
	case FilterInternalAndTesting:
		return []string{string(TrafficAdminInternal), string(TrafficAITest), string(TrafficAutomatedTest), string(TrafficWarmup), string(TrafficHealthCheck)}
	default:
		return []string{
			string(TrafficExternal),
			string(TrafficHistoricalUncertain),
			string(TrafficAdminInternal),
			string(TrafficAITest),
			string(TrafficAutomatedTest),
			string(TrafficWarmup),
			string(TrafficHealthCheck),
			string(TrafficBot),
		}
	}
}

func BJTime(t time.Time) time.Time {
	return t.In(BJLocation)
}

func BJDayString(t time.Time) string {
	return t.In(BJLocation).Format("2006-01-02")
}

func BJDayStart(t time.Time) time.Time {
	bt := t.In(BJLocation)
	return time.Date(bt.Year(), bt.Month(), bt.Day(), 0, 0, 0, 0, BJLocation)
}

func BJHourStart(t time.Time) time.Time {
	bt := t.In(BJLocation)
	return time.Date(bt.Year(), bt.Month(), bt.Day(), bt.Hour(), 0, 0, 0, BJLocation)
}

// DateRange represents an inclusive Beijing-time date range [StartDay, EndDay] and its exact timestamps [StartAt, EndExclusive).
type DateRange struct {
	Preset       string    `json:"preset"`
	StartDay     string    `json:"start_day"`
	EndDay       string    `json:"end_day"`
	StartAt      time.Time `json:"-"`
	EndExclusive time.Time `json:"-"`
	Days         int       `json:"days"`
}

func ResolveDateRange(now time.Time, preset, customStart, customEnd string) DateRange {
	today := BJDayStart(now)
	var start, end time.Time
	p := strings.ToLower(strings.TrimSpace(preset))
	switch p {
	case "today":
		start, end = today, today
	case "yesterday":
		y := today.AddDate(0, 0, -1)
		start, end = y, y
	case "7d", "last7d":
		p = "7d"
		start, end = today.AddDate(0, 0, -6), today
	case "30d", "last30d", "":
		p = "30d"
		start, end = today.AddDate(0, 0, -29), today
	case "90d", "last90d":
		p = "90d"
		start, end = today.AddDate(0, 0, -89), today
	case "ytd", "year":
		p = "ytd"
		start = time.Date(today.Year(), 1, 1, 0, 0, 0, 0, BJLocation)
		end = today
	case "all":
		start = time.Date(2026, 1, 1, 0, 0, 0, 0, BJLocation)
		end = today
	case "custom":
		s, err1 := time.ParseInLocation("2006-01-02", strings.TrimSpace(customStart), BJLocation)
		e, err2 := time.ParseInLocation("2006-01-02", strings.TrimSpace(customEnd), BJLocation)
		if err1 != nil || err2 != nil {
			p = "30d"
			start, end = today.AddDate(0, 0, -29), today
		} else {
			if e.Before(s) {
				s, e = e, s
			}
			if e.Sub(s) > 730*24*time.Hour {
				s = e.AddDate(0, 0, -729)
			}
			start, end = s, e
		}
	default:
		p = "30d"
		start, end = today.AddDate(0, 0, -29), today
	}
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if days < 1 {
		days = 1
	}
	return DateRange{
		Preset:       p,
		StartDay:     start.Format("2006-01-02"),
		EndDay:       end.Format("2006-01-02"),
		StartAt:      start,
		EndExclusive: end.AddDate(0, 0, 1),
		Days:         days,
	}
}

// ResolveCompareRange computes the comparison DateRange ("yesterday", "last_week", "last_month") with equal span.
func ResolveCompareRange(base DateRange, mode string) DateRange {
	var shiftStart, shiftEnd time.Time
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "last_week", "wow":
		shiftStart = base.StartAt.AddDate(0, 0, -7)
		shiftEnd = base.EndExclusive.AddDate(0, 0, -8)
	case "last_month", "mom":
		shiftStart = base.StartAt.AddDate(0, -1, 0)
		shiftEnd = shiftStart.AddDate(0, 0, base.Days-1)
	default:
		// "yesterday" / previous adjacent period of identical length
		shiftStart = base.StartAt.AddDate(0, 0, -base.Days)
		shiftEnd = base.StartAt.AddDate(0, 0, -1)
		m = "previous"
	}
	return DateRange{
		Preset:       m,
		StartDay:     shiftStart.Format("2006-01-02"),
		EndDay:       shiftEnd.Format("2006-01-02"),
		StartAt:      shiftStart,
		EndExclusive: shiftEnd.AddDate(0, 0, 1),
		Days:         base.Days,
	}
}

// DeviceInfo holds normalized, non-invasive device/OS/browser classification.
type DeviceInfo struct {
	DeviceType    string // desktop | mobile | tablet | unknown
	OSFamily      string // Windows | macOS | Linux | Android | HarmonyOS | iOS | iPadOS | unknown
	BrowserFamily string // Chrome | Edge | Firefox | Safari | HuaweiBrowser | WeChat | QQ | Opera | Other | unknown
}

// ParseUserAgent parses UA strings conservatively. Never guesses when missing;
// distinguishes HarmonyOS ONLY on explicit HarmonyOS/OpenHarmony/HMOS/ArkWeb markers.
func ParseUserAgent(ua, chPlatform string) DeviceInfo {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return DeviceInfo{DeviceType: "unknown", OSFamily: "unknown", BrowserFamily: "unknown"}
	}
	low := strings.ToLower(ua)
	plat := strings.ToLower(strings.Trim(strings.TrimSpace(chPlatform), `"`))

	info := DeviceInfo{
		DeviceType:    "unknown",
		OSFamily:      "unknown",
		BrowserFamily: "unknown",
	}

	// OS detection (explicit HarmonyOS check BEFORE generic Android!)
	switch {
	case strings.Contains(low, "harmonyos") || strings.Contains(low, "openharmony") || strings.Contains(low, "hmos") || strings.Contains(low, "arkweb"):
		info.OSFamily = "HarmonyOS"
	case strings.Contains(low, "ipad") || (strings.Contains(low, "macintosh") && strings.Contains(low, "mobile")):
		info.OSFamily = "iPadOS"
	case strings.Contains(low, "iphone") || strings.Contains(low, "ipod"):
		info.OSFamily = "iOS"
	case strings.Contains(low, "android"):
		info.OSFamily = "Android"
	case strings.Contains(low, "windows") || plat == "windows":
		info.OSFamily = "Windows"
	case strings.Contains(low, "mac os x") || strings.Contains(low, "macintosh") || plat == "macos":
		info.OSFamily = "macOS"
	case strings.Contains(low, "linux") || strings.Contains(low, "cros") || plat == "linux" || plat == "chrome os":
		info.OSFamily = "Linux"
	}

	// Device type detection
	switch {
	case info.OSFamily == "iPadOS" || strings.Contains(low, "tablet") || strings.Contains(low, "pad") ||
		(info.OSFamily == "Android" && !strings.Contains(low, "mobile")) ||
		(info.OSFamily == "HarmonyOS" && strings.Contains(low, "tablet")):
		info.DeviceType = "tablet"
	case info.OSFamily == "iOS" || strings.Contains(low, "mobile") || strings.Contains(low, "phone") ||
		(info.OSFamily == "HarmonyOS" && strings.Contains(low, "phone")):
		info.DeviceType = "mobile"
	case info.OSFamily == "Windows" || info.OSFamily == "macOS" || info.OSFamily == "Linux":
		info.DeviceType = "desktop"
	}

	// Browser family detection
	switch {
	case strings.Contains(low, "micromessenger"):
		info.BrowserFamily = "WeChat"
	case strings.Contains(low, "qqbrowser") || strings.Contains(low, "mqqbrowser") || strings.Contains(low, " qq/"):
		info.BrowserFamily = "QQ"
	case strings.Contains(low, "huaweibrowser") || strings.Contains(low, "hbpc"):
		info.BrowserFamily = "HuaweiBrowser"
	case strings.Contains(low, "edg/") || strings.Contains(low, "edga/") || strings.Contains(low, "edgios/"):
		info.BrowserFamily = "Edge"
	case strings.Contains(low, "opr/") || strings.Contains(low, "opera"):
		info.BrowserFamily = "Opera"
	case strings.Contains(low, "firefox/") || strings.Contains(low, "fxios/"):
		info.BrowserFamily = "Firefox"
	case strings.Contains(low, "chrome/") || strings.Contains(low, "crios/") || strings.Contains(low, "chromium"):
		info.BrowserFamily = "Chrome"
	case strings.Contains(low, "safari/") && !strings.Contains(low, "chrome"):
		info.BrowserFamily = "Safari"
	case strings.Contains(low, "mozilla/"):
		info.BrowserFamily = "Other"
	}

	return info
}

// Attribution holds privacy-sanitized traffic source metadata.
type Attribution struct {
	Channel        string // direct | search | github | xianyu | wechat_qq | video | referral | utm_custom | unknown
	UTMSource      string
	UTMMedium      string
	UTMCampaign    string
	UTMContent     string
	ReferrerDomain string
}

var sensitiveQueryParamRe = regexp.MustCompile(`(?i)(token|key|secret|pass|pwd|auth|code|email|mail|phone|tel|cookie|session|sid|sig|signature|jwt|bearer)`)

func sanitizeTag(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}

// ExtractSafeReferrerDomain parses a referrer URL, strips all paths and sensitive query params,
// and returns ONLY the lowercase hostname (or "" if self-origin / invalid).
func ExtractSafeReferrerDomain(rawRef, selfHost string) string {
	rawRef = strings.TrimSpace(rawRef)
	if rawRef == "" {
		return ""
	}
	u, err := url.Parse(rawRef)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || len(host) > 120 {
		return ""
	}
	selfHost = strings.ToLower(strings.TrimSpace(selfHost))
	if selfHost != "" && (host == selfHost || host == "www."+selfHost || "www."+host == selfHost) {
		return ""
	}
	return host
}

// SanitizeQueryValues filters out sensitive query parameters so secrets are never retained.
func SanitizeQueryValues(rawQuery string) url.Values {
	out := url.Values{}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return out
	}
	for k, v := range vals {
		if sensitiveQueryParamRe.MatchString(k) || len(v) == 0 {
			continue
		}
		out.Set(strings.ToLower(k), sanitizeTag(v[0], 80))
	}
	return out
}

// ClassifyAttribution deterministically classifies traffic channel without fabricating sources.
func ClassifyAttribution(utmSource, utmMedium, utmCampaign, utmContent, rawReferrer, ua, selfHost string, hasBrowserContext bool) Attribution {
	a := Attribution{
		Channel:        "unknown",
		UTMSource:      strings.ToLower(sanitizeTag(utmSource, 64)),
		UTMMedium:      strings.ToLower(sanitizeTag(utmMedium, 64)),
		UTMCampaign:    sanitizeTag(utmCampaign, 80),
		UTMContent:     sanitizeTag(utmContent, 80),
		ReferrerDomain: ExtractSafeReferrerDomain(rawReferrer, selfHost),
	}

	// 1. Explicit UTM source takes highest precedence.
	src := a.UTMSource
	if src != "" {
		switch {
		case strings.Contains(src, "xianyu") || strings.Contains(src, "goofish") || strings.Contains(src, "闲鱼"):
			a.Channel = "xianyu"
		case strings.Contains(src, "github"):
			a.Channel = "github"
		case strings.Contains(src, "wechat") || strings.Contains(src, "weixin") || src == "wx" || src == "qq" || strings.Contains(src, "qqgroup") || strings.Contains(src, "qzone"):
			a.Channel = "wechat_qq"
		case strings.Contains(src, "baidu") || strings.Contains(src, "google") || strings.Contains(src, "bing") || strings.Contains(src, "search") || strings.Contains(src, "sogou") || strings.Contains(src, "quark"):
			a.Channel = "search"
		case strings.Contains(src, "bilibili") || strings.Contains(src, "b站") || strings.Contains(src, "douyin") || strings.Contains(src, "youtube") || strings.Contains(src, "kuaishou") || strings.Contains(src, "xhs") || strings.Contains(src, "xiaohongshu") || strings.Contains(src, "video"):
			a.Channel = "video"
		default:
			a.Channel = "utm_custom"
		}
		return a
	}

	// 2. Referrer domain classification
	dom := a.ReferrerDomain
	if dom != "" {
		switch {
		case strings.Contains(dom, "goofish.com") || strings.Contains(dom, "2.taobao.com") || strings.Contains(dom, "xianyu"):
			a.Channel = "xianyu"
		case dom == "github.com" || strings.HasSuffix(dom, ".github.com") || strings.HasSuffix(dom, ".github.io") || dom == "gitee.com":
			a.Channel = "github"
		case strings.Contains(dom, "weixin.qq.com") || strings.Contains(dom, "mp.weixin.qq.com") || strings.Contains(dom, "qzone.qq.com") || strings.Contains(dom, "im.qq.com") || dom == "qq.com" || strings.HasSuffix(dom, ".qq.com"):
			a.Channel = "wechat_qq"
		case strings.Contains(dom, "baidu.com") || strings.Contains(dom, "google.") || strings.Contains(dom, "bing.com") || strings.Contains(dom, "sogou.com") || strings.Contains(dom, "so.com") || strings.Contains(dom, "duckduckgo.com") || strings.Contains(dom, "yandex.") || strings.Contains(dom, "quark.cn"):
			a.Channel = "search"
		case strings.Contains(dom, "bilibili.com") || strings.Contains(dom, "douyin.com") || strings.Contains(dom, "youtube.com") || strings.Contains(dom, "youtu.be") || strings.Contains(dom, "xiaohongshu.com") || strings.Contains(dom, "kuaishou.com") || strings.Contains(dom, "zhihu.com"):
			a.Channel = "video"
		default:
			a.Channel = "referral"
		}
		return a
	}

	// 3. In-app browser hints (WeChat / QQ built-in browsers often strip Referrer!)
	lowUA := strings.ToLower(ua)
	if strings.Contains(lowUA, "micromessenger") || strings.Contains(lowUA, "mqqbrowser") || strings.Contains(lowUA, " qq/") {
		a.Channel = "wechat_qq"
		return a
	}

	// 4. Direct visit ONLY when we actually observed a browser page_view with empty referrer
	if hasBrowserContext {
		a.Channel = "direct"
		return a
	}
	return a
}

// AllowedEventNames enforces a strict allowlist on client telemetry ingestion.
var AllowedEventNames = map[string]bool{
	"page_view":           true,
	"editor_open":         true,
	"blocks_mode_open":    true,
	"code_edit":           true,
	"board_select":        true,
	"example_load":        true,
	"project_save":        true,
	"project_open":        true,
	"project_import":      true,
	"project_export":      true,
	"compile_submit":      true,
	"compile_succeeded":   true,
	"compile_failed":      true,
	"firmware_download":   true,
	"device_connect":      true,
	"device_connect_fail": true,
	"flash_start":         true,
	"flash_succeeded":     true,
	"flash_failed":        true,
	"serial_open":         true,
	"session_ping":        true,
	"survey_submit":       true,
	"lib_request_submit":  true,
}

func StageForEvent(name string) int16 {
	switch name {
	case "page_view", "session_ping":
		return 1
	case "editor_open", "blocks_mode_open", "project_open", "project_import", "example_load":
		return 2
	case "code_edit", "project_save", "project_export":
		return 3
	case "board_select":
		return 4
	case "compile_submit":
		return 5
	case "compile_succeeded":
		return 6
	case "firmware_download", "device_connect":
		return 7
	case "flash_start":
		return 8
	case "flash_succeeded":
		return 9
	default:
		return 0
	}
}

// AllowedMetaKeys prevents unbounded or sensitive keys from entering analytics_events.meta.
var AllowedMetaKeys = map[string]bool{
	"template":        true,
	"transport":       true, // webserial | webusb
	"chip_bridge":     true, // ch340 | cp2102 | ft232 | cdc | unknown
	"error_code":      true, // short normalized error category
	"duration_sec":    true,
	"file_count":      true,
	"preset":          true,
	"baud":            true,
	"erase_all":       true,
	"from_board":      true,
	"stage":           true,
	"retry_after_err": true,
	"editor_mode":     true,
}

// SanitizeMeta retains only allowlisted keys with bounded scalar values.
func SanitizeMeta(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if !AllowedMetaKeys[k] {
			continue
		}
		switch tv := v.(type) {
		case string:
			out[k] = sanitizeTag(tv, 80)
		case bool:
			out[k] = tv
		case float64:
			if tv >= 0 && tv <= 10000000 {
				out[k] = tv
			}
		case int:
			if tv >= 0 && tv <= 10000000 {
				out[k] = tv
			}
		}
	}
	return out
}

// BuildFailureDiagnosis separates genuine missing libraries from wrong board selection,
// architecture incompatibility, core version incompatibility, and user code bugs.
type BuildFailureDiagnosis struct {
	Category      string // missing_library | wrong_board | arch_incompatible | version_incompatible | user_code_error | link_error | timeout | runtime_infra | other
	MissingHeader string
	Fingerprint   string
}

var (
	missingHeaderRe = regexp.MustCompile(`fatal error:\s*([A-Za-z0-9_+./-]{1,100}\.(?:h|hpp|hh)): No such file or directory`)
	usedLibraryRe   = regexp.MustCompile(`(?m)^([A-Za-z0-9_ .-]{2,48}?)\s+[0-9]+\.[0-9]+(?:\.[0-9A-Za-z_-]+)?\s+/.*/libraries/([A-Za-z0-9_.-]+)`)
	includeLibRe    = regexp.MustCompile(`(?m)^\s*#\s*include\s*<([A-Za-z0-9_./-]{1,64}\.(?:h|hpp))>`)
)

// ClassifyBuildFailure categorizes build errors cleanly without keeping raw user code.
func ClassifyBuildFailure(baseFQBN, coreVersion, errMsg, logTail, reqHash string) BuildFailureDiagnosis {
	diag := BuildFailureDiagnosis{Category: "other"}
	isAVR := strings.HasPrefix(baseFQBN, "arduino:avr:")
	lowErr := strings.ToLower(errMsg)
	lowLog := strings.ToLower(logTail)

	if m := missingHeaderRe.FindStringSubmatch(logTail); len(m) == 2 {
		hdr := sanitizeTag(m[1], 96)
		diag.MissingHeader = hdr
		lowHdr := strings.ToLower(hdr)
		switch {
		case isAVR && (lowHdr == "wifi.h" || lowHdr == "webserver.h" || lowHdr == "httpclient.h" || lowHdr == "bledevice.h" || lowHdr == "preferences.h" || lowHdr == "esp_camera.h" || lowHdr == "littlefs.h" || lowHdr == "espmdns.h"):
			diag.Category = "wrong_board"
		case !isAVR && (strings.HasPrefix(lowHdr, "avr/") || lowHdr == "softwareserial.h" || lowHdr == "avr/sleep.h"):
			diag.Category = "wrong_board"
		case lowHdr == "esp_camera.h" && (baseFQBN == "esp32:esp32:esp32c3" || baseFQBN == "esp32:esp32:esp32c5" || baseFQBN == "esp32:esp32:esp32c6"):
			diag.Category = "wrong_board"
		default:
			diag.Category = "missing_library"
		}
	} else {
		switch {
		case strings.HasPrefix(lowErr, "fast-path link failed"):
			diag.Category = "link_error"
		case strings.Contains(lowErr, "timeout") || strings.Contains(lowErr, "deadline exceeded") || strings.Contains(lowLog, "timed out"):
			diag.Category = "timeout"
		case strings.Contains(lowErr, "lease") || strings.Contains(lowErr, "out of memory") || strings.Contains(lowErr, "no space left") ||
			strings.Contains(lowErr, "sandbox") || strings.Contains(lowErr, "artifact") || strings.Contains(lowErr, "upload firmware") ||
			strings.Contains(lowErr, "worker lost") || strings.Contains(lowErr, "environment drift"):
			diag.Category = "runtime_infra"
		case strings.Contains(lowLog, "not yet implemented for unknown esp32 target") ||
			strings.Contains(lowLog, "please define i/o register types here") ||
			strings.Contains(lowLog, "volatile gpio_in_reg_t") ||
			strings.Contains(lowLog, "unsupported architecture") ||
			strings.Contains(lowLog, "not supported on this architecture"):
			diag.Category = "arch_incompatible"
		case (coreVersion == "4.0.0" && (strings.Contains(lowLog, "'ledcsetup' was not declared") ||
			strings.Contains(lowLog, "'ledcattachpin' was not declared") ||
			strings.Contains(lowLog, "too many arguments to function 'hw_timer_t* timerbegin") ||
			strings.Contains(lowLog, "driver/rmt.h") || strings.Contains(lowLog, "bledevice.h"))):
			diag.Category = "version_incompatible"
		case strings.Contains(lowLog, "undefined reference") || strings.Contains(lowLog, "ld returned") || strings.Contains(lowLog, "overflowed by"):
			diag.Category = "link_error"
		case strings.Contains(lowLog, "error:") && (strings.Contains(lowLog, "sketch.ino:") || strings.Contains(lowLog, ".cpp:") || strings.Contains(lowLog, ".h:")):
			diag.Category = "user_code_error"
		default:
			diag.Category = "other"
		}
	}

	h := sha256.New()
	h.Write([]byte(baseFQBN + "|" + coreVersion + "|" + diag.Category + "|" + diag.MissingHeader + "|" + reqHash))
	diag.Fingerprint = hex.EncodeToString(h.Sum(nil))[:16]
	return diag
}

// ExtractLibrariesFromSourcesOrLogs extracts bounded, normalized library names for historical backfill
// without retaining any user source text.
func ExtractLibrariesFromSourcesOrLogs(sourceFiles map[string]string, logTail string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		name = sanitizeTag(name, 64)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, m := range usedLibraryRe.FindAllStringSubmatch(logTail, 24) {
		if len(m) == 3 {
			add(m[2])
		}
	}
	if len(out) == 0 {
		for _, content := range sourceFiles {
			for _, m := range includeLibRe.FindAllStringSubmatch(content, 32) {
				if len(m) == 2 {
					hdr := m[1]
					low := strings.ToLower(hdr)
					if low == "arduino.h" || low == "stdint.h" || low == "stdlib.h" || low == "stdio.h" || low == "string.h" || low == "math.h" || low == "stddef.h" {
						continue
					}
					if idx := strings.LastIndexByte(hdr, '/'); idx >= 0 {
						hdr = hdr[idx+1:]
					}
					hdr = strings.TrimSuffix(strings.TrimSuffix(hdr, ".hpp"), ".h")
					add(hdr)
				}
			}
		}
	}
	sort.Strings(out)
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

// FormatOptionsSummary returns a bounded, sorted summary of non-default board options.
func FormatOptionsSummary(opts map[string]string) string {
	if len(opts) == 0 {
		return "默认配置"
	}
	keys := make([]string, 0, len(opts))
	for k, v := range opts {
		if k != "" && v != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "默认配置"
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, sanitizeTag(k, 24)+"="+sanitizeTag(opts[k], 32))
	}
	res := strings.Join(parts, " ")
	if len(res) > 180 {
		res = res[:180]
	}
	return res
}

func NormalizeLibraryKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
