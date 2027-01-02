package analytics_test

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/buildtrace"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

func TestTrafficClassificationAndAntiSpoofing(t *testing.T) {
	secret := []byte("super-secret-signing-key-for-tests")
	now := time.Now().UTC()

	// 1. Plain external browser request -> external
	req := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0.0.0")
	if got := analytics.ClassifyHTTPRequest(req, secret, false, false, now); got != analytics.TrafficExternal {
		t.Fatalf("expected external, got %s", got)
	}

	// 2. Spoofed internal cookie & spoofed traffic token MUST be rejected -> external
	spoof := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	spoof.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	spoof.Header.Set(analytics.TrafficTokenHeader, "t1.automated_test.9999999999.00000000000000000000000000000000")
	spoof.AddCookie(&http.Cookie{Name: analytics.InternalMarkerCookieName, Value: "v1.admin.9999999999.deadbeefdeadbeefdeadbeefdeadbeef"})
	if got := analytics.ClassifyHTTPRequest(spoof, secret, false, false, now); got != analytics.TrafficExternal {
		t.Fatalf("spoofed headers must stay external, got %s", got)
	}

	// 3. Cryptographically valid admin internal cookie -> admin_internal
	validInternal := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	validInternal.AddCookie(&http.Cookie{
		Name:  analytics.InternalMarkerCookieName,
		Value: analytics.SignInternalMarker(secret, "owner", now.Add(time.Hour)),
	})
	if got := analytics.ClassifyHTTPRequest(validInternal, secret, false, false, now); got != analytics.TrafficAdminInternal {
		t.Fatalf("expected admin_internal, got %s", got)
	}

	// 4. Expired internal cookie -> rejected
	expired := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	expired.AddCookie(&http.Cookie{
		Name:  analytics.InternalMarkerCookieName,
		Value: analytics.SignInternalMarker(secret, "owner", now.Add(-time.Minute)),
	})
	if got := analytics.ClassifyHTTPRequest(expired, secret, false, false, now); got != analytics.TrafficExternal {
		t.Fatalf("expired marker must not classify as internal, got %s", got)
	}

	// 5. Valid HMAC traffic token -> ai_test / automated_test / warmup
	ciReq := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	ciReq.Header.Set(analytics.TrafficTokenHeader, analytics.SignTrafficToken(secret, analytics.TrafficAutomatedTest, now.Add(time.Hour)))
	if got := analytics.ClassifyHTTPRequest(ciReq, secret, false, false, now); got != analytics.TrafficAutomatedTest {
		t.Fatalf("expected automated_test, got %s", got)
	}
	aiTokReq := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	aiTokReq.Header.Set(analytics.TrafficTokenHeader, analytics.SignTrafficToken(secret, analytics.TrafficAITest, now.Add(time.Hour)))
	if got := analytics.ClassifyHTTPRequest(aiTokReq, secret, false, false, now); got != analytics.TrafficAITest {
		t.Fatalf("expected ai_test from signed header, got %s", got)
	}
	// Valid AI test browser cookie -> ai_test; spoofed AI cookie -> external
	aiCookieReq := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	aiCookieReq.AddCookie(&http.Cookie{
		Name:  analytics.AITestCookieName,
		Value: analytics.SignTrafficToken(secret, analytics.TrafficAITest, now.Add(time.Hour)),
	})
	if got := analytics.ClassifyHTTPRequest(aiCookieReq, secret, false, false, now); got != analytics.TrafficAITest {
		t.Fatalf("expected ai_test from signed browser cookie, got %s", got)
	}
	aiSpoofCookie := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	aiSpoofCookie.AddCookie(&http.Cookie{
		Name:  analytics.AITestCookieName,
		Value: "t1.ai_test.9999999999.deadbeefdeadbeefdeadbeefdeadbeef",
	})
	if got := analytics.ClassifyHTTPRequest(aiSpoofCookie, secret, false, false, now); got != analytics.TrafficExternal {
		t.Fatalf("spoofed ai_test cookie must stay external, got %s", got)
	}

	// 6. Known AI agent UA -> ai_test; HeadlessChrome / curl / Sec-CH-UA HeadlessChrome -> automated_test
	aiUAReq := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	aiUAReq.Header.Set("User-Agent", "Antigravity-Agent/1.0")
	if got := analytics.ClassifyHTTPRequest(aiUAReq, secret, false, false, now); got != analytics.TrafficAITest {
		t.Fatalf("expected ai_test for AI agent UA, got %s", got)
	}
	chHeadless := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	chHeadless.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0.0.0")
	chHeadless.Header.Set("Sec-CH-UA", `"HeadlessChrome";v="130", "Chromium";v="130"`)
	if got := analytics.ClassifyHTTPRequest(chHeadless, secret, false, false, now); got != analytics.TrafficAutomatedTest {
		t.Fatalf("expected automated_test for Sec-CH-UA HeadlessChrome, got %s", got)
	}
	curlReq := httptest.NewRequest(http.MethodPost, "/v1/jobs", nil)
	curlReq.Header.Set("User-Agent", "curl/8.5.0")
	if got := analytics.ClassifyHTTPRequest(curlReq, secret, false, false, now); got != analytics.TrafficAutomatedTest {
		t.Fatalf("expected automated_test for curl UA, got %s", got)
	}

	// 7. Known search bot -> bot
	botReq := httptest.NewRequest(http.MethodGet, "/", nil)
	botReq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1)")
	if got := analytics.ClassifyHTTPRequest(botReq, secret, false, false, now); got != analytics.TrafficBot {
		t.Fatalf("expected bot, got %s", got)
	}
}

func TestDeviceAndAttributionParsing(t *testing.T) {
	// Explicit HarmonyOS UA
	hm := analytics.ParseUserAgent("Mozilla/5.0 (Phone; OpenHarmony 5.0) AppleWebKit/537.36 ArkWeb/4.1.6.1 Mobile HuaweiBrowser/5.0", "")
	if hm.OSFamily != "HarmonyOS" || hm.DeviceType != "mobile" || hm.BrowserFamily != "HuaweiBrowser" {
		t.Fatalf("unexpected HarmonyOS parse: %+v", hm)
	}
	// Generic Huawei Android without HarmonyOS marker MUST stay Android (honest, never guessed)
	and := analytics.ParseUserAgent("Mozilla/5.0 (Linux; Android 12; ALN-AL00) AppleWebKit/537.36 Chrome/114.0 Mobile Safari/537.36", "")
	if and.OSFamily != "Android" || and.DeviceType != "mobile" {
		t.Fatalf("unexpected Android parse: %+v", and)
	}
	// Empty UA -> unknown
	unk := analytics.ParseUserAgent("", "")
	if unk.OSFamily != "unknown" || unk.DeviceType != "unknown" || unk.BrowserFamily != "unknown" {
		t.Fatalf("empty UA must be unknown, got %+v", unk)
	}

	// Attribution + sensitive query stripping
	attr := analytics.ClassifyAttribution("xianyu", "listing", "esp32_otg", "img1", "https://example.com/path?token=secret123", "", "goodicc.shop", true)
	if attr.Channel != "xianyu" || attr.ReferrerDomain != "example.com" {
		t.Fatalf("unexpected attribution: %+v", attr)
	}
	san := analytics.SanitizeQueryValues("utm_source=github&token=abc&password=123&campaign=demo")
	if san.Get("token") != "" || san.Get("password") != "" || san.Get("utm_source") != "github" {
		t.Fatalf("sensitive query params leaked: %+v", san)
	}
	// Missing referrer without browser context -> unknown (never fabricated)
	noCtx := analytics.ClassifyAttribution("", "", "", "", "", "", "goodicc.shop", false)
	if noCtx.Channel != "unknown" {
		t.Fatalf("expected unknown without browser context, got %s", noCtx.Channel)
	}
}

func TestFailureClassificationAndExports(t *testing.T) {
	for message, want := range map[string]string{
		"fast-path link failed: multiple definition; arduino-cli fallback: compile timeout exceeded (1m40s)": "link_error",
		"compile timeout exceeded (2m0s)": "timeout",
	} {
		got := analytics.ClassifyBuildFailure("esp32:esp32:esp32s3", "3.3.13", message, "", "h0")
		if got.Category != want {
			t.Fatalf("%q: got %q, want %q", message, got.Category, want)
		}
	}

	// Wrong board vs genuine missing library
	wrong := analytics.ClassifyBuildFailure("arduino:avr:uno", "", "exit status 1", "sketch.ino:1:10: fatal error: WiFi.h: No such file or directory", "h1")
	if wrong.Category != "wrong_board" || wrong.MissingHeader != "WiFi.h" {
		t.Fatalf("expected wrong_board for WiFi.h on Uno, got %+v", wrong)
	}
	miss := analytics.ClassifyBuildFailure("esp32:esp32:esp32", "3.3.13", "exit status 1", "sketch.ino:1:10: fatal error: MyCustomSensor.h: No such file or directory", "h2")
	if miss.Category != "missing_library" || miss.MissingHeader != "MyCustomSensor.h" {
		t.Fatalf("expected missing_library, got %+v", miss)
	}

	// Formula injection sanitization
	for _, evil := range []string{"=CMD|' /C calc'!A0", "+1+1", "@SUM(A1:A5)", "-2+3"} {
		out := analytics.SanitizeSpreadsheetCell(evil)
		if !strings.HasPrefix(out, "'") {
			t.Fatalf("formula injection not neutralized for %q -> %q", evil, out)
		}
	}
	if analytics.SanitizeSpreadsheetCell("-12.5") != "-12.5" {
		t.Fatalf("valid negative number should remain numeric")
	}

	// CSV UTF-8 BOM + real XLSX zip validity
	sheet := analytics.ExportSheet{
		Name:    "测试表",
		Headers: []string{"名称", "公式测试", "数值"},
		Rows:    [][]string{{"ESP32-S3", "=SUM(A1:A2)", "42"}},
	}
	var csvBuf bytes.Buffer
	if err := analytics.WriteCSV(&csvBuf, sheet); err != nil {
		t.Fatalf("WriteCSV failed: %v", err)
	}
	if !bytes.HasPrefix(csvBuf.Bytes(), []byte{0xEF, 0xBB, 0xBF}) || !strings.Contains(csvBuf.String(), "'=SUM(A1:A2)") {
		t.Fatalf("CSV BOM or formula neutralization missing: %q", csvBuf.String())
	}

	var xlsxBuf bytes.Buffer
	if err := analytics.WriteXLSX(&xlsxBuf, []analytics.ExportSheet{sheet}); err != nil {
		t.Fatalf("WriteXLSX failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(xlsxBuf.Bytes()), int64(xlsxBuf.Len()))
	if err != nil {
		t.Fatalf("XLSX is not a valid zip: %v", err)
	}
	foundSheet := false
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			foundSheet = true
		}
	}
	if !foundSheet {
		t.Fatalf("XLSX missing xl/worksheets/sheet1.xml")
	}
}

// TestLivePostgresAnalyticsSuite verifies ALL end-to-end durability, idempotency, retention,
// cross-day/cross-month accuracy, GC survival, Worker restart persistence, and traffic isolation
// against an isolated PostgreSQL database (set ACBE_TEST_POSTGRES_DSN).
func TestLivePostgresAnalyticsSuite(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ACBE_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ACBE_TEST_POSTGRES_DSN not set; skipping live PostgreSQL analytics suite")
	}
	ctx := context.Background()

	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "acbe_test_") {
		t.Fatal("analytics integration requires a dedicated acbe_test_* database")
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	schema := "test_" + jobs.NewJobID()
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, "DROP SCHEMA "+quoted+" CASCADE")
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("invalid test DSN")
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schema
	}
	// 1. Apply migrations twice (verifying idempotency)
	repo, err := jobs.NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatalf("init postgres #1: %v", err)
	}
	if err := repo.Migrate(ctx); err != nil {
		t.Fatalf("idempotent re-migrate failed: %v", err)
	}
	secret := []byte("live-test-session-secret")
	store := analytics.NewStore(repo.Pool(), secret)

	now := time.Now().UTC()
	todayBJ := analytics.BJDayStart(now)
	dayMinus10 := todayBJ.AddDate(0, 0, -10).Add(4 * time.Hour) // 10 days ago -> D1 & D7 mature, D30 immature!
	dayMinus9 := todayBJ.AddDate(0, 0, -9).Add(5 * time.Hour)
	dayMinus3 := todayBJ.AddDate(0, 0, -3).Add(6 * time.Hour)
	dayToday := todayBJ.Add(3 * time.Hour) // today -> D1, D7, D30 all immature!

	// 2. Duplicate event idempotency: same event_id written 4 times MUST count PV = 1
	for i := 0; i < 4; i++ {
		if err := store.WriteEventSync(ctx, analytics.TelemetryEvent{
			EventID:      "evt_dup_check_0001",
			OccurredAt:   dayMinus10,
			VisitorID:    "vid_user_alpha_0001",
			SessionID:    "ses_alpha_day10_0001",
			TrafficClass: analytics.TrafficExternal,
			Source:       "web",
			EventName:    "page_view",
			Device:       analytics.DeviceInfo{DeviceType: "desktop", OSFamily: "Windows", BrowserFamily: "Chrome"},
			Attribution:  analytics.Attribution{Channel: "xianyu", UTMSource: "xianyu", UTMCampaign: "test"},
		}); err != nil {
			t.Fatalf("WriteEventSync dup %d: %v", i, err)
		}
	}
	// Same user returns on D+1 and D+7 (for cohort retention check + multi-day UV dedupe check!)
	for _, ts := range []time.Time{dayMinus9, dayMinus3} {
		_ = store.WriteEventSync(ctx, analytics.TelemetryEvent{
			EventID:      analytics.NewAnonymousID("evt_ret_"),
			OccurredAt:   ts,
			VisitorID:    "vid_user_alpha_0001",
			SessionID:    analytics.NewAnonymousID("ses_ret_"),
			TrafficClass: analytics.TrafficExternal,
			Source:       "web",
			EventName:    "page_view",
			Device:       analytics.DeviceInfo{DeviceType: "desktop", OSFamily: "Windows", BrowserFamily: "Chrome"},
			Attribution:  analytics.Attribution{Channel: "direct"},
		})
	}
	// Brand new visitor today (immature cohort!)
	_ = store.WriteEventSync(ctx, analytics.TelemetryEvent{
		EventID:      "evt_today_beta_0001",
		OccurredAt:   dayToday,
		VisitorID:    "vid_user_beta_0002",
		SessionID:    "ses_beta_today_0002",
		TrafficClass: analytics.TrafficExternal,
		Source:       "web",
		EventName:    "page_view",
		Device:       analytics.DeviceInfo{DeviceType: "mobile", OSFamily: "HarmonyOS", BrowserFamily: "HuaweiBrowser"},
		Attribution:  analytics.Attribution{Channel: "github", ReferrerDomain: "github.com"},
	})

	// 3. Automated test & admin internal traffic MUST NOT pollute FilterRealOnly overview
	fact := analytics.BuildFact{
		JobID:        "job_autotest_001",
		CreatedAt:    dayToday,
		VisitorID:    "vid_ci_runner_0001",
		TrafficClass: analytics.TrafficAutomatedTest,
		BaseFQBN:     "esp32:esp32:esp32",
		FullFQBN:     "esp32:esp32:esp32",
		ArchPool:     "esp32_xtensa",
		CoreVersion:  "3.3.13",
		Status:       "succeeded",
		CompileMS:    4200,
		Libraries:    []string{"U8g2"},
		Stages:       &buildtrace.Stages{WaitMS: 890, Libraries: []buildtrace.Library{{Status: "cold", WorkMS: 890}}},
	}
	event := analytics.TelemetryEvent{EventID: "dl_early", JobID: fact.JobID, VisitorID: fact.VisitorID,
		TrafficClass: fact.TrafficClass, Source: "api", EventName: "firmware_download", OccurredAt: dayToday}
	if err := store.WriteEventSync(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertBuildFactSync(ctx, fact); err != nil {
		t.Fatal(err)
	}
	fact.Stages = nil
	if err := store.UpsertBuildFactSync(ctx, fact); err != nil {
		t.Fatal(err)
	}

	// 4. Anti-skew missing header test: 1 user fails 8x on SingleSpam.h vs 3 users fail 1x each on RealNeed.h
	for i := 0; i < 8; i++ {
		_ = store.UpsertBuildFactSync(ctx, analytics.BuildFact{
			JobID:            analytics.NewAnonymousID("job_spam_"),
			CreatedAt:        dayToday,
			VisitorID:        "vid_spammer_00001",
			TrafficClass:     analytics.TrafficExternal,
			BaseFQBN:         "esp32:esp32:esp32s3",
			FullFQBN:         "esp32:esp32:esp32s3",
			ArchPool:         "esp32_xtensa",
			CoreVersion:      "3.3.13",
			Status:           "failed",
			FailureCategory:  "missing_library",
			MissingHeader:    "SingleSpam.h",
			ErrorFingerprint: "fp_same_sketch_01",
		})
	}
	for i := 0; i < 3; i++ {
		_ = store.UpsertBuildFactSync(ctx, analytics.BuildFact{
			JobID:            analytics.NewAnonymousID("job_real_"),
			CreatedAt:        dayToday,
			VisitorID:        analytics.NewAnonymousID("vid_real_"),
			TrafficClass:     analytics.TrafficExternal,
			BaseFQBN:         "esp32:esp32:esp32",
			FullFQBN:         "esp32:esp32:esp32",
			ArchPool:         "esp32_xtensa",
			CoreVersion:      "3.3.13",
			Status:           "failed",
			FailureCategory:  "missing_library",
			MissingHeader:    "RealNeed.h",
			ErrorFingerprint: analytics.NewAnonymousID("fp_"),
		})
	}

	if err := store.WriteEventSync(ctx, event); err != nil {
		t.Fatal(err)
	}
	event.EventID = "dl_after"
	if err := store.WriteEventSync(ctx, event); err != nil {
		t.Fatal(err)
	}
	event.EventID, event.OwnerHash = "dl_other_owner", "other"
	if err := store.WriteEventSync(ctx, event); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := repo.Pool().QueryRow(ctx, "SELECT download_count FROM analytics_build_facts WHERE job_id=$1 AND downloaded", fact.JobID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("download race: %d %v", count, err)
	}

	// 5. Simulate pre-GC build_jobs backfill + deletion of the fixture.
	oldJob, _, err := repo.CreateJob(ctx, &jobs.Job{
		JobID:       "job_gc_survive_01",
		OwnerID:     "sess:gc_test_owner_01",
		RequestHash: "reqhash_gc_01",
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		SourceFiles: map[string]string{"sketch.ino": "#include <Servo.h>\nvoid setup(){}\nvoid loop(){}"},
	})
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	claim, err := repo.ClaimJob(ctx, oldJob.JobID, "w-test", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimJob: %v", err)
	}
	_, err = repo.CompleteJob(ctx, oldJob.JobID, "w-test", claim.LeaseToken, jobs.CompletionResult{
		BuildHash: "bh_gc_01", EnvironmentDigest: "ed_gc_01", ArtifactKey: "artifacts/gc.hex",
		FirmwareName: "firmware.hex", FirmwareSize: 1024, FirmwareSHA256: strings.Repeat("a", 64),
		CompileMS: 950, LinkMode: "standard",
	})
	if err != nil {
		t.Fatalf("CompleteJob: %v", err)
	}
	// Backfill twice -> idempotent!
	bf1, err := store.BackfillFromBuildJobs(ctx, time.Time{})
	if err != nil || bf1.InsertedFacts < 1 {
		t.Fatalf("backfill #1 unexpected: %+v err=%v", bf1, err)
	}
	bf2, err := store.BackfillFromBuildJobs(ctx, time.Time{})
	if err != nil || bf2.InsertedFacts != 0 {
		t.Fatalf("backfill #2 MUST be idempotent (0 inserted), got %+v err=%v", bf2, err)
	}

	// Write a WorkerSample before simulating Worker restart
	if err := store.WriteWorkerSampleSync(ctx, analytics.WorkerSample{
		SampledAt: now, WorkerID: "w-before-restart", CPUPct: 22.5, MemPct: 18.0, FreeMiB: 3100, DiskUsedPct: 62.0,
		SlotLimit: 4, SlotMax: 4, PGOK: true, NATSOK: true,
	}); err != nil {
		t.Fatalf("WriteWorkerSampleSync: %v", err)
	}

	if _, err := repo.Pool().Exec(ctx, `DELETE FROM build_jobs WHERE job_id=$1`, oldJob.JobID); err != nil {
		t.Fatalf("delete build_jobs: %v", err)
	}
	store.Close()
	repo.Close()

	// Re-open fresh repo + store (simulating Worker & API restart!)
	repo2, err := jobs.NewPostgresRepository(ctx, dsn, false)
	if err != nil {
		t.Fatalf("reopen postgres: %v", err)
	}
	defer repo2.Close()
	store2 := analytics.NewStore(repo2.Pool(), secret)
	defer store2.Close()

	dr30 := analytics.ResolveDateRange(now, "30d", "", "")

	// Verify Overview after restart & GC:
	// - job_gc_survive_01 MUST still be counted (12 external builds total: 8 spam + 3 real + 1 gc_survive)
	// - job_autotest_001 MUST be excluded from FilterRealOnly, included in FilterAll!
	ovReal, err := store2.QueryOverview(ctx, dr30, "previous", analytics.FilterRealOnly)
	if err != nil {
		t.Fatalf("QueryOverview real: %v", err)
	}
	if int64(ovReal.KPIs.Builds.Current) != 12 {
		t.Fatalf("expected 12 external builds (automated_test excluded, GC-deleted job preserved), got %.0f", ovReal.KPIs.Builds.Current)
	}
	// Duplicate event_id check: vid_user_alpha_0001 had 4 dup page_views on day-10 (=1) + 2 return PVs + 1 beta PV = 4 total PVs!
	if int64(ovReal.KPIs.PV.Current) != 4 {
		t.Fatalf("expected exactly 4 deduplicated PVs, got %.0f", ovReal.KPIs.PV.Current)
	}
	// Multi-day disjoint new vs returning check:
	// 7 total external visitors (alpha + beta + spammer + 3 real + gc_survive); alpha returned across 3 days -> Returning=1, New=6 (never 7 / 0!)
	if int64(ovReal.KPIs.UV.Current) != 7 || int64(ovReal.KPIs.NewUsers.Current) != 6 || int64(ovReal.KPIs.ReturningUsers.Current) != 1 {
		t.Fatalf("expected 30d UV=7 New=6 Returning=1, got UV=%.0f New=%.0f Ret=%.0f",
			ovReal.KPIs.UV.Current, ovReal.KPIs.NewUsers.Current, ovReal.KPIs.ReturningUsers.Current)
	}
	// Old user (alpha) reopening today MUST count ONLY in ReturningUsers (both daily KPI & hourly trend), NEVER in NewUsers!
	_ = store2.WriteEventSync(ctx, analytics.TelemetryEvent{
		EventID:      "evt_alpha_reopen_today_1",
		OccurredAt:   dayToday.Add(time.Hour),
		VisitorID:    "vid_user_alpha_0001",
		SessionID:    "ses_alpha_today_reopen_1",
		TrafficClass: analytics.TrafficExternal,
		Source:       "web",
		EventName:    "page_view",
		Device:       analytics.DeviceInfo{DeviceType: "desktop", OSFamily: "Windows", BrowserFamily: "Chrome"},
		Attribution:  analytics.Attribution{Channel: "direct"},
	})
	drToday := analytics.ResolveDateRange(now, "today", "", "")
	ovToday, err := store2.QueryOverview(ctx, drToday, "previous", analytics.FilterRealOnly)
	if err != nil {
		t.Fatalf("QueryOverview today: %v", err)
	}
	if ovToday.TodayNewUsers != 6 || ovToday.TodayReturningUsers != 1 {
		t.Fatalf("expected today New=6 Returning=1 when old user reopens, got New=%d Ret=%d",
			ovToday.TodayNewUsers, ovToday.TodayReturningUsers)
	}
	var sumHrNew, sumHrRet int64
	for _, pt := range ovToday.Trend {
		sumHrNew += pt.NewUsers
		sumHrRet += pt.ReturningUsers
	}
	if sumHrNew != 1 || sumHrRet != 1 {
		t.Fatalf("expected hourly trend New=1 Ret=1, got New=%d Ret=%d", sumHrNew, sumHrRet)
	}
	ovAll, err := store2.QueryOverview(ctx, dr30, "previous", analytics.FilterAll)
	if err != nil {
		t.Fatalf("QueryOverview all: %v", err)
	}
	if int64(ovAll.KPIs.Builds.Current) != 13 {
		t.Fatalf("expected 13 total builds under FilterAll, got %.0f", ovAll.KPIs.Builds.Current)
	}

	// Verify Growth & Cohort Retention maturity rules!
	gr, err := store2.QueryGrowth(ctx, dr30, analytics.FilterRealOnly)
	if err != nil {
		t.Fatalf("QueryGrowth: %v", err)
	}
	day10Str := dayMinus10.In(analytics.BJLocation).Format("2006-01-02")
	todayStr := dayToday.In(analytics.BJLocation).Format("2006-01-02")
	var foundDay10, foundToday bool
	for _, c := range gr.Cohorts {
		if c.CohortDay == day10Str {
			foundDay10 = true
			if !c.D1Mature || c.D1Pct == nil || *c.D1Pct != 100.0 {
				t.Fatalf("day-10 D1 retention should be mature 100%%, got %+v", c)
			}
			if !c.D7Mature || c.D7Pct == nil || *c.D7Pct != 100.0 {
				t.Fatalf("day-10 D7 retention should be mature 100%%, got %+v", c)
			}
			if c.D30Mature || c.D30Pct != nil {
				t.Fatalf("day-10 D30 retention MUST be immature/nil (never 0%%!), got %+v", c)
			}
		}
		if c.CohortDay == todayStr {
			foundToday = true
			if c.D1Mature || c.D1Pct != nil || c.D7Pct != nil || c.D30Pct != nil {
				t.Fatalf("today cohort MUST have all retention cells nil/immature, got %+v", c)
			}
		}
	}
	if !foundDay10 || !foundToday {
		t.Fatalf("missing expected cohorts day10=%v today=%v", foundDay10, foundToday)
	}

	// Verify Missing Header anti-skew ordering: RealNeed.h (3 unique users) MUST beat SingleSpam.h (1 user, 8 failures)!
	libs, err := store2.QueryLibraries(ctx, dr30, analytics.FilterRealOnly, "all", "")
	if err != nil {
		t.Fatalf("QueryLibraries: %v", err)
	}
	if len(libs.MissingHeaders) < 2 || libs.MissingHeaders[0].Header != "RealNeed.h" || libs.MissingHeaders[0].UniqueUsers != 3 {
		t.Fatalf("expected RealNeed.h (3 unique users) ranked #1 above SingleSpam.h, got %+v", libs.MissingHeaders)
	}
	if libs.MissingHeaders[1].Header != "SingleSpam.h" || libs.MissingHeaders[1].TotalFailures != 8 || libs.MissingHeaders[1].UniqueUsers != 1 || libs.MissingHeaders[1].UniqueBuilds != 1 {
		t.Fatalf("expected SingleSpam.h to expose 8 failures / 1 unique user / 1 unique build, got %+v", libs.MissingHeaders[1])
	}

	// Verify Worker sample survived restart!
	sysops, err := store2.QuerySysOpsHistory(ctx, dr30, analytics.FilterAll)
	if err != nil {
		t.Fatalf("QuerySysOpsHistory: %v", err)
	}
	if len(sysops.WorkerHistory) == 0 || sysops.WorkerHistory[0].WorkerID != "w-before-restart" {
		t.Fatalf("expected worker history to survive restart, got %+v", sysops.WorkerHistory)
	}

	// 6. Verify BuildAudit & Retroactive Visitor Reclassification (external -> ai_test)
	auditBefore, err := store2.QueryBuildAudit(ctx, dr30, analytics.FilterAll, analytics.BuildAuditFilter{})
	if err != nil {
		t.Fatalf("QueryBuildAudit before: %v", err)
	}
	var found bool
	for _, row := range auditBefore.Builds {
		if row.JobID == fact.JobID {
			found = row.Stages != nil && row.Stages.WaitMS == 890 && len(row.Stages.Libraries) == 1 && row.Stages.Libraries[0].Status == "cold"
		}
	}
	if !found {
		t.Fatal("audit lost compile stages after a legacy upsert")
	}
	var anchor string
	for _, row := range auditBefore.Builds {
		if row.VisitorID == "vid_spammer_00001" {
			anchor = row.JobID
			break
		}
	}
	if anchor == "" {
		t.Fatal("missing anchor for visitor filter")
	}
	for _, tc := range []struct {
		job, status, query string
		want               int
	}{
		{anchor, "failed", "SingleSpam", 8},
		{anchor, "succeeded", "", 0},
		{"job_missing", "", "", 0},
	} {
		got, err := store2.QueryBuildAudit(ctx, dr30, analytics.FilterAll, analytics.BuildAuditFilter{
			VisitorJob: tc.job, Status: tc.status, Query: tc.query,
		})
		if err != nil || len(got.Builds) != tc.want || int(got.TotalMatched) != tc.want {
			t.Fatalf("visitor filter %+v: rows=%d total=%d err=%v", tc, len(got.Builds), got.TotalMatched, err)
		}
		for _, row := range got.Builds {
			if row.VisitorID != "vid_spammer_00001" {
				t.Fatal("unrelated visitor in filtered list")
			}
		}
	}
	if auditBefore.RealBuilds != 12 || auditBefore.AutoTestBuilds != 1 || auditBefore.AITestBuilds != 0 {
		t.Fatalf("unexpected audit counts before reclassify: real=%d auto=%d ai=%d",
			auditBefore.RealBuilds, auditBefore.AutoTestBuilds, auditBefore.AITestBuilds)
	}
	reRes, err := store2.ReclassifyTraffic(ctx, "admin", "visitor", "vid_spammer_00001", "ai_test", "live-test")
	if err != nil {
		t.Fatalf("ReclassifyTraffic: %v", err)
	}
	if reRes.FactsUpdated != 8 {
		t.Fatalf("expected 8 build facts updated for vid_spammer_00001, got %+v", reRes)
	}
	auditAfter, err := store2.QueryBuildAudit(ctx, dr30, analytics.FilterAll, analytics.BuildAuditFilter{})
	if err != nil {
		t.Fatalf("QueryBuildAudit after: %v", err)
	}
	if auditAfter.RealBuilds != 4 || auditAfter.AITestBuilds != 8 {
		t.Fatalf("expected 4 real + 8 ai_test after reclassify, got real=%d ai=%d",
			auditAfter.RealBuilds, auditAfter.AITestBuilds)
	}
	ovRealAfter, err := store2.QueryOverview(ctx, dr30, "previous", analytics.FilterRealOnly)
	if err != nil {
		t.Fatalf("QueryOverview after reclassify: %v", err)
	}
	if int64(ovRealAfter.KPIs.Builds.Current) != 4 {
		t.Fatalf("expected FilterRealOnly builds to drop from 12 to 4 after reclassify, got %.0f", ovRealAfter.KPIs.Builds.Current)
	}

	t.Run("failed job diagnostics before and after GC", func(t *testing.T) {
		job, _, err := repo2.CreateJob(ctx, &jobs.Job{
			JobID: "job_diag_01", OwnerID: "sess:diag", RequestHash: "reqhash_diag_01",
			BaseFQBN: "arduino:avr:uno", FullFQBN: "arduino:avr:uno", ArchPool: boards.PoolAVR,
			SourceFiles: map[string]string{"sketch.ino": "void setup(){}"},
		})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := repo2.ClaimJob(ctx, job.JobID, "w-test", 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		const want = "sketch.ino:5:7: error: expected ';'"
		_, err = repo2.FailJob(ctx, job.JobID, "w-test", claimed.LeaseToken, jobs.FailureResult{
			ErrorMessage: "exit status 1", LogTruncated: true,
			LogTail: strings.Repeat("warning\n", 300) + "/tmp/demo/" + want + "\n5 | private code\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store2.BackfillFromBuildJobs(ctx, time.Time{}); err != nil {
			t.Fatal(err)
		}
		check := func(excerpt, note string) {
			t.Helper()
			a, err := store2.QueryBuildAudit(ctx, dr30, analytics.FilterAll, analytics.BuildAuditFilter{Query: job.JobID})
			if err != nil || len(a.Builds) != 1 || a.Builds[0].LogExcerpt != excerpt || !strings.Contains(a.Builds[0].LogNote, note) {
				t.Fatalf("audit diagnostics: %+v %v", a.Builds, err)
			}
			h, err := store2.QuerySysOpsHistory(ctx, dr30, analytics.FilterAll)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range h.RecentFailures {
				if r.JobID == job.JobID && r.LogExcerpt == excerpt && r.LogNote == a.Builds[0].LogNote {
					return
				}
			}
			t.Fatal("recent failures and audit diagnostics differ")
		}
		check(want, "截断")
		if _, err := repo2.Pool().Exec(ctx, "DELETE FROM build_jobs WHERE job_id=$1", job.JobID); err != nil {
			t.Fatal(err)
		}
		check("", "历史归类")
	})
}
