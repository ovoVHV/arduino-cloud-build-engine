package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

const maxLibraryRequestBodyBytes = 8 * 1024

type createLibraryRequestPayload struct {
	LibraryName string `json:"library_name"`
	BoardFQBN   string `json:"board_fqbn"`
	CoreVersion string `json:"core_version"`
	RepoURL     string `json:"repo_url"`
	Notes       string `json:"notes"`
	Contact     string `json:"contact"`
}

func sanitizeSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func (s *Server) handleLibraryRequests(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.handleCreateLibraryRequest(w, r)
	case http.MethodGet:
		s.handleListLibraryRequests(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleCreateLibraryRequest(w http.ResponseWriter, r *http.Request) {
	store, ok := s.cfg.Repo.(jobs.LibraryRequestStore)
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "library requests storage unavailable")
		return
	}

	principal, ok := s.resolvePrincipal(w, r, true)
	if !ok {
		return
	}

	clientIP := extractClientIP(r, s.cfg.TrustProxy)
	if !principal.IsAdmin {
		if allowed, retrySec := s.libReqOwnerLimiter.Allow(principal.OwnerID); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSONError(w, http.StatusTooManyRequests, "提交过于频繁，请稍后再试")
			return
		}
		if allowed, retrySec := s.libReqIPLimiter.Allow(clientIP); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSONError(w, http.StatusTooManyRequests, "当前网络提交过于频繁，请稍后再试")
			return
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxLibraryRequestBodyBytes)
	var payload createLibraryRequestPayload
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求内容格式不正确")
		return
	}

	libName := sanitizeSingleLine(payload.LibraryName)
	boardFQBN := sanitizeSingleLine(payload.BoardFQBN)
	coreVer := sanitizeSingleLine(payload.CoreVersion)
	repoURL := sanitizeSingleLine(payload.RepoURL)
	contact := sanitizeSingleLine(payload.Contact)
	notes := strings.TrimSpace(payload.Notes)

	if utf8.RuneCountInString(libName) < 2 || utf8.RuneCountInString(libName) > 120 {
		writeJSONError(w, http.StatusBadRequest, "库名称长度需在 2 到 120 个字符之间")
		return
	}
	if utf8.RuneCountInString(boardFQBN) > 160 {
		writeJSONError(w, http.StatusBadRequest, "板型参数过长")
		return
	}
	if utf8.RuneCountInString(coreVer) > 32 {
		writeJSONError(w, http.StatusBadRequest, "内核版本字段过长")
		return
	}
	if utf8.RuneCountInString(repoURL) > 300 {
		writeJSONError(w, http.StatusBadRequest, "链接长度不能超过 300 个字符")
		return
	}
	if repoURL != "" && !strings.HasPrefix(repoURL, "https://") && !strings.HasPrefix(repoURL, "http://") {
		writeJSONError(w, http.StatusBadRequest, "库链接需以 http:// 或 https:// 开头")
		return
	}
	if utf8.RuneCountInString(contact) > 120 {
		writeJSONError(w, http.StatusBadRequest, "联系方式不能超过 120 个字符")
		return
	}
	if utf8.RuneCountInString(notes) > 1000 {
		writeJSONError(w, http.StatusBadRequest, "补充说明不能超过 1000 个字符")
		return
	}

	created, err := store.CreateLibraryRequest(r.Context(), &jobs.LibraryRequest{
		OwnerID:     principal.OwnerID,
		ClientIP:    clientIP,
		LibraryName: libName,
		BoardFQBN:   boardFQBN,
		CoreVersion: coreVer,
		RepoURL:     repoURL,
		Notes:       notes,
		Contact:     contact,
		Status:      "pending",
	})
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "保存申请失败，请稍后重试")
		return
	}

	log.Printf("[library-request] id=%d board=%q core=%q", created.ID, boardFQBN, coreVer)
	if s.cfg.Analytics != nil {
		now := s.now()
		tc := analytics.ClassifyHTTPRequest(r, s.sessionKey, principal.IsAdmin && principal.IsAPIKey, false, now)
		dev := analytics.ParseUserAgent(r.UserAgent(), r.Header.Get("Sec-CH-UA-Platform"))
		vid := s.ensureVisitorCookie(w, r, false)
		ownerHash := analytics.HashOwner(s.sessionKey, principal.OwnerID)
		reqID := created.ID
		normKey := analytics.NormalizeLibraryKey(libName)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.cfg.Analytics.TagLibraryRequestMeta(ctx, reqID, normKey, tc)
		}()
		s.cfg.Analytics.EnqueueEvent(analytics.TelemetryEvent{
			EventID:      fmt.Sprintf("libreq_%d", reqID),
			OccurredAt:   now,
			VisitorID:    vid,
			OwnerHash:    ownerHash,
			TrafficClass: tc,
			Source:       "api",
			EventName:    "lib_request_submit",
			BoardFQBN:    boardFQBN,
			CoreVersion:  coreVer,
			Device:       dev,
		})
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":           created.ID,
		"library_name": created.LibraryName,
		"status":       created.Status,
		"created_at":   created.CreatedAt,
		"message":      "已收到你的库兼容申请，作者会尽快查看处理。",
	})
}

func (s *Server) handleListLibraryRequests(w http.ResponseWriter, r *http.Request) {
	store, ok := s.cfg.Repo.(jobs.LibraryRequestStore)
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "library requests storage unavailable")
		return
	}

	principal, ok := s.resolvePrincipal(w, r, false)
	if !ok {
		return
	}
	if !principal.IsAdmin {
		if !principal.Authenticated {
			writeJSONError(w, http.StatusUnauthorized, "admin api key required")
			return
		}
		writeJSONError(w, http.StatusForbidden, "admin api key required")
		return
	}

	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}

	items, err := store.ListLibraryRequests(r.Context(), limit)
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, fmt.Sprintf("list library requests: %v", err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"requests": items,
		"count":    len(items),
	})
}
