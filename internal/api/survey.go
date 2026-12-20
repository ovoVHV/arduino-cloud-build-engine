package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

const surveyCookie = "acbe_survey_done"

func validateSurvey(a *jobs.SurveyAnswer) bool {
	needs := []string{"需要", "不需要", "还不确定"}
	a.BoardModel = sanitizeSingleLine(a.BoardModel)
	a.Suggestion = strings.TrimSpace(a.Suggestion)
	if a.Boards != "需要" {
		a.BoardModel = ""
	}
	return a.Rating >= 1 && a.Rating <= 5 &&
		slices.Contains([]string{"手机", "电脑", "平板", "其他"}, a.Device) &&
		slices.Contains([]string{"Windows", "macOS", "Linux", "Android", "鸿蒙", "iOS / iPadOS", "其他"}, a.OS) &&
		slices.Contains([]string{"", "学习入门", "教学", "兴趣制作", "工作开发", "其他"}, a.MainUse) &&
		slices.Contains(needs, a.Boards) && slices.Contains(needs, a.Blocks) && slices.Contains(needs, a.Simulation) &&
		utf8.RuneCountInString(a.BoardModel) <= 100 && utf8.RuneCountInString(a.Suggestion) <= 500 &&
		!strings.ContainsRune(a.BoardModel+a.Suggestion, '\x00')
}

// The public endpoint reports only the caller's completion flag. Derive a
// purpose-specific deduplication key without keeping their session ID or IP.
func (s *Server) handleSurvey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	store, ok := s.cfg.Repo.(jobs.SurveyStore)
	if !ok {
		writeJSONError(w, 503, "问卷暂不可用")
		return
	}
	p, ok := s.resolvePrincipal(w, r, true)
	if !ok {
		return
	}
	mac := hmac.New(sha256.New, s.sessionKey)
	mac.Write([]byte("studio-survey\x00" + p.OwnerID))
	key := hex.EncodeToString(mac.Sum(nil))
	done, _ := r.Cookie(surveyCookie)
	answered := !p.IsAPIKey && done != nil && done.Value == "1"
	if !answered && r.Method == http.MethodGet {
		var err error
		answered, err = store.SurveyAnswered(r.Context(), key)
		if err != nil {
			writeJSONError(w, 503, "暂时无法读取问卷状态")
			return
		}
	} else if !answered {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			writeJSONError(w, 415, "请使用 JSON 提交问卷")
			return
		}
		if allowed, wait := s.surveyIPLimiter.Allow(extractClientIP(r, s.cfg.TrustProxy)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(wait))
			writeJSONError(w, 429, "提交较多，请稍后再试")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil {
			writeJSONError(w, 413, "问卷内容过长")
			return
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var a jobs.SurveyAnswer
		if !utf8.Valid(raw) || dec.Decode(&a) != nil || dec.Decode(new(any)) != io.EOF || !validateSurvey(&a) {
			writeJSONError(w, 400, "请检查必填项和文字长度")
			return
		}
		if err := store.SubmitSurvey(r.Context(), key, a); err != nil {
			writeJSONError(w, 503, "暂时无法保存，请稍后重试")
			return
		}
		if s.cfg.Analytics != nil {
			now := s.now()
			tc := analytics.ClassifyHTTPRequest(r, s.sessionKey, p.IsAdmin && p.IsAPIKey, false, now)
			dev := analytics.ParseUserAgent(r.UserAgent(), r.Header.Get("Sec-CH-UA-Platform"))
			vid := s.ensureVisitorCookie(w, r, false)
			ownerHash := analytics.HashOwner(s.sessionKey, p.OwnerID)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = s.cfg.Analytics.TagSurveyTrafficClass(ctx, key, tc)
			}()
			s.cfg.Analytics.EnqueueEvent(analytics.TelemetryEvent{
				EventID:      "srv_" + key[:min(24, len(key))],
				OccurredAt:   now,
				VisitorID:    vid,
				OwnerHash:    ownerHash,
				TrafficClass: tc,
				Source:       "api",
				EventName:    "survey_submit",
				Device:       dev,
			})
		}
		answered = true
	}
	if answered && !p.IsAPIKey && done == nil {
		http.SetCookie(w, &http.Cookie{Name: surveyCookie, Value: "1", Path: "/v1/survey", MaxAge: 365 * 86400,
			HttpOnly: true, Secure: isSecureRequest(r), SameSite: http.SameSiteLaxMode})
	}
	writeJSON(w, 200, map[string]bool{"answered": answered})
}
