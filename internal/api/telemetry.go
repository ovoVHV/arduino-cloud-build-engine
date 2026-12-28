package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
)

const (
	maxTelemetryBodyBytes  = 16 * 1024
	maxTelemetryBatchSize  = 25
	visitorFreshCookieName = "acbe_vid_fresh"
)

type telemetryBatchPayload struct {
	ClientVisitorID   string                  `json:"client_vid,omitempty"`
	SessionID         string                  `json:"session_id"`
	UTMSource         string                  `json:"utm_source"`
	UTMMedium         string                  `json:"utm_medium"`
	UTMCampaign       string                  `json:"utm_campaign"`
	UTMContent        string                  `json:"utm_content"`
	Referrer          string                  `json:"referrer"`
	SupportsWebSerial *bool                   `json:"supports_webserial,omitempty"`
	SupportsWebUSB    *bool                   `json:"supports_webusb,omitempty"`
	Events            []telemetryEventPayload `json:"events"`
}

type telemetryEventPayload struct {
	EventID          string         `json:"event_id"`
	EventName        string         `json:"event_name"`
	BoardFQBN        string         `json:"board_fqbn,omitempty"`
	CoreVersion      string         `json:"core_version,omitempty"`
	JobID            string         `json:"job_id,omitempty"`
	DurationDeltaSec int            `json:"duration_delta_sec,omitempty"`
	Meta             map[string]any `json:"meta,omitempty"`
}

// ensureVisitorCookie reads or mints the first-party anonymous browser visitor ID (acbe_vid).
// Uses an opaque random ID (never invasive device fingerprinting).
// When freshly minting on GET /, also sets a short-lived acbe_vid_fresh=1 marker so that if a
// returning browser lost its cookie (e.g. mobile/WeChat/ITP cleanup) while keeping localStorage,
// the very next /v1/telemetry call restores the original historical visitor ID without splitting it.
func (s *Server) ensureVisitorCookie(w http.ResponseWriter, r *http.Request, mintIfMissing bool) string {
	if c, err := r.Cookie(analytics.VisitorCookieName); err == nil {
		if vid := analytics.SanitizeVisitorID(c.Value); vid != "" {
			return vid
		}
	}
	if !mintIfMissing {
		return ""
	}
	vid := analytics.NewAnonymousID("vid_")
	secure := isSecureRequest(r)
	http.SetCookie(w, &http.Cookie{
		Name:     analytics.VisitorCookieName,
		Value:    vid,
		Path:     "/",
		MaxAge:   365 * 86400,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     visitorFreshCookieName,
		Value:    "1",
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return vid
}

// resolveTelemetryVisitorID returns the authoritative visitor ID for /v1/telemetry,
// restoring a returning browser's localStorage client_vid when cookies were cleared/freshly minted.
func (s *Server) resolveTelemetryVisitorID(w http.ResponseWriter, r *http.Request, rawClientVid string) string {
	secure := isSecureRequest(r)
	cookieVid := ""
	if c, err := r.Cookie(analytics.VisitorCookieName); err == nil {
		cookieVid = analytics.SanitizeVisitorID(c.Value)
	}
	isFresh := false
	if fc, err := r.Cookie(visitorFreshCookieName); err == nil && fc.Value == "1" {
		isFresh = true
	}
	clientVid := analytics.SanitizeVisitorID(rawClientVid)
	if !strings.HasPrefix(clientVid, "vid_") || len(clientVid) < 16 {
		clientVid = ""
	}

	var vid string
	needSetCookie := false
	switch {
	case cookieVid != "" && !isFresh:
		// Existing persistent cookie always wins.
		vid = cookieVid
	case clientVid != "":
		// Cookie was absent or just freshly minted on GET / -> restore returning user's saved ID!
		vid = clientVid
		needSetCookie = (vid != cookieVid)
	case cookieVid != "":
		vid = cookieVid
	default:
		vid = analytics.NewAnonymousID("vid_")
		needSetCookie = true
	}

	if needSetCookie {
		http.SetCookie(w, &http.Cookie{
			Name:     analytics.VisitorCookieName,
			Value:    vid,
			Path:     "/",
			MaxAge:   365 * 86400,
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
	if isFresh {
		http.SetCookie(w, &http.Cookie{
			Name:     visitorFreshCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
	w.Header().Set("X-ACBE-Vid", vid)
	return vid
}

func (s *Server) currentOwnerHash(r *http.Request) string {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if sid, ok := s.verifySessionToken(c.Value); ok {
			return analytics.HashOwner(s.sessionKey, "sess:"+sid)
		}
	}
	return ""
}

// handleAISession verifies an admin-signed ai_test traffic token passed via query string
// (e.g. /v1/ai-session?token=t1.ai_test.<exp>.<hmac>), sets the HttpOnly __Secure-acbe_ai_test
// cookie for this browser session, and redirects cleanly to "/" (stripping the token from URL).
// Pass ?clear=1 to exit AI test mode in the current browser.
func (s *Server) handleAISession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if r.URL.Query().Get("clear") == "1" {
		http.SetCookie(w, &http.Cookie{
			Name:     analytics.AITestCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   isSecureRequest(r),
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	now := s.now()
	cls, ok := analytics.VerifyTrafficToken(s.sessionKey, tok, now)
	if !ok || cls != analytics.TrafficAITest {
		writeJSONError(w, http.StatusUnauthorized, "invalid or expired ai test token")
		return
	}
	maxAge := 24 * 3600
	if parts := strings.Split(tok, "."); len(parts) == 4 {
		if expUnix, err := strconv.ParseInt(parts[2], 10, 64); err == nil && expUnix > now.UTC().Unix() {
			rem := int(expUnix - now.UTC().Unix())
			if rem > 0 && rem < 30*86400 {
				maxAge = rem
			}
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     analytics.AITestCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleTelemetry receives lightweight batched behavioral events from the Web IDE.
// Hardened with strict size limit (16KB), batch limit (25), IP/visitor rate limits,
// event/meta allowlists, server-side traffic classification, and non-blocking async enqueue.
func (s *Server) handleTelemetry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.cfg.Analytics == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	clientIP := extractClientIP(r, s.cfg.TrustProxy)
	if s.telemetryIPLimiter != nil {
		if allowed, retrySec := s.telemetryIPLimiter.Allow(clientIP); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSONError(w, http.StatusTooManyRequests, "telemetry rate limited")
			return
		}
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTelemetryBodyBytes))
	if err != nil {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "telemetry payload too large")
		return
	}
	var batch telemetryBatchPayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&batch); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid telemetry payload")
		return
	}
	if len(batch.Events) == 0 {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if len(batch.Events) > maxTelemetryBatchSize {
		batch.Events = batch.Events[:maxTelemetryBatchSize]
	}

	vid := s.resolveTelemetryVisitorID(w, r, batch.ClientVisitorID)
	if s.telemetryVisLimiter != nil {
		if allowed, _ := s.telemetryVisLimiter.Allow(vid); !allowed {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}

	now := s.now()
	tc := analytics.ClassifyHTTPRequest(r, s.sessionKey, false, false, now)
	dev := analytics.ParseUserAgent(r.UserAgent(), r.Header.Get("Sec-CH-UA-Platform"))
	attr := analytics.ClassifyAttribution(
		batch.UTMSource, batch.UTMMedium, batch.UTMCampaign, batch.UTMContent,
		batch.Referrer, r.UserAgent(), r.Host, true,
	)
	sessID := analytics.SanitizeVisitorID(batch.SessionID)
	if sessID == "" {
		sessID = "ses_" + vid + "_" + analytics.BJDayString(now)
	}
	ownerHash := s.currentOwnerHash(r)

	for _, item := range batch.Events {
		name := strings.TrimSpace(item.EventName)
		if !analytics.AllowedEventNames[name] {
			continue
		}
		// Never trust client-reported authoritative server events (compile results & firmware downloads).
		if name == "firmware_download" || name == "compile_succeeded" || name == "compile_failed" || name == "compile_submit" {
			continue
		}
		evID := analytics.SanitizeVisitorID(item.EventID)
		if evID == "" {
			evID = analytics.NewAnonymousID("web_")
		}
		s.cfg.Analytics.EnqueueEvent(analytics.TelemetryEvent{
			EventID:           evID,
			OccurredAt:        now,
			VisitorID:         vid,
			SessionID:         sessID,
			OwnerHash:         ownerHash,
			TrafficClass:      tc,
			Source:            "web",
			EventName:         name,
			BoardFQBN:         item.BoardFQBN,
			CoreVersion:       item.CoreVersion,
			JobID:             item.JobID,
			Device:            dev,
			Attribution:       attr,
			SupportsWebSerial: batch.SupportsWebSerial,
			SupportsWebUSB:    batch.SupportsWebUSB,
			DurationDeltaSec:  item.DurationDeltaSec,
			Meta:              item.Meta,
		})
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// recordJobSubmitAnalytics tags build_jobs metadata and enqueues an authoritative compile_submit event
// completely asynchronously so analytics failure or latency NEVER blocks build admission.
func (s *Server) recordJobSubmitAnalytics(r *http.Request, principal Principal, jobID, baseFQBN, coreVer string) {
	if s.cfg.Analytics == nil || jobID == "" {
		return
	}
	now := s.now()
	tc := analytics.ClassifyHTTPRequest(r, s.sessionKey, principal.IsAdmin && principal.IsAPIKey, false, now)
	dev := analytics.ParseUserAgent(r.UserAgent(), r.Header.Get("Sec-CH-UA-Platform"))
	attr := analytics.ClassifyAttribution("", "", "", "", r.Referer(), r.UserAgent(), r.Host, false)
	vid := ""
	if c, err := r.Cookie(analytics.VisitorCookieName); err == nil {
		vid = analytics.SanitizeVisitorID(c.Value)
	}
	ownerHash := analytics.HashOwner(s.sessionKey, principal.OwnerID)

	// Best-effort tightly bounded synchronous tag so the Worker immediately sees server-verified
	// traffic_class (e.g. admin_internal / automated_test) when claiming the job. Never blocks or fails submit.
	tagCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	_ = s.cfg.Analytics.TagBuildJobMeta(tagCtx, jobID, tc, vid, attr.Channel, dev)
	cancel()

	s.cfg.Analytics.EnqueueEvent(analytics.TelemetryEvent{
		EventID:      "sub_" + jobID,
		OccurredAt:   now,
		VisitorID:    vid,
		OwnerHash:    ownerHash,
		TrafficClass: tc,
		Source:       "api",
		EventName:    "compile_submit",
		BoardFQBN:    baseFQBN,
		CoreVersion:  coreVer,
		JobID:        jobID,
		Device:       dev,
		Attribution:  attr,
	})
}

// recordFirmwareDownloadAnalytics records an authoritative firmware download ONLY after full
// artifact SHA-256 verification succeeds on HTTP GET (never on button click or corrupt fetch).
func (s *Server) recordFirmwareDownloadAnalytics(r *http.Request, principal Principal, jobID, baseFQBN, coreVer string) {
	if s.cfg.Analytics == nil || r.Method != http.MethodGet || jobID == "" {
		return
	}
	now := s.now()
	tc := analytics.ClassifyHTTPRequest(r, s.sessionKey, principal.IsAdmin && principal.IsAPIKey, false, now)
	dev := analytics.ParseUserAgent(r.UserAgent(), r.Header.Get("Sec-CH-UA-Platform"))
	vid := ""
	if c, err := r.Cookie(analytics.VisitorCookieName); err == nil {
		vid = analytics.SanitizeVisitorID(c.Value)
	}
	ownerHash := analytics.HashOwner(s.sessionKey, principal.OwnerID)
	// Deduplicate rapid duplicate fetches for the same job+owner within the same minute
	evID := "dl_" + jobID + "_" + strconv.FormatInt(now.Unix()/60, 10)
	s.cfg.Analytics.EnqueueEvent(analytics.TelemetryEvent{
		EventID:      evID,
		OccurredAt:   now,
		VisitorID:    vid,
		OwnerHash:    ownerHash,
		TrafficClass: tc,
		Source:       "api",
		EventName:    "firmware_download",
		BoardFQBN:    baseFQBN,
		CoreVersion:  coreVer,
		JobID:        jobID,
		Device:       dev,
	})
}
