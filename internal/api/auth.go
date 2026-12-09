package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

const (
	sessionCookieName = "acbe_sid"
	sessionHeaderName = "X-ACBE-Session"
)

// APIKeyEntry describes one configured API key credential mapped to a tenant identity.
type APIKeyEntry struct {
	TenantID string
	Secret   string
	IsAdmin  bool
}

// Principal represents the authenticated (or signed-session) caller identity for a request.
type Principal struct {
	OwnerID       string
	TenantID      string
	IsAPIKey      bool
	IsAdmin       bool
	SessionToken  string
	Authenticated bool
}

// ParseAPIKeys parses ACBE_API_KEYS in comma-separated format:
//   - "tenant:secret"         (regular tenant API key)
//   - "tenant:secret:admin"   (admin API key with cross-tenant visibility)
//   - "secret"                (bare key mapped to tenant "default")
func ParseAPIKeys(spec string) []APIKeyEntry {
	var out []APIKeyEntry
	for _, raw := range strings.Split(spec, ",") {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		parts := strings.Split(item, ":")
		switch len(parts) {
		case 1:
			out = append(out, APIKeyEntry{TenantID: "default", Secret: parts[0]})
		case 2:
			tenant := strings.TrimSpace(parts[0])
			secret := strings.TrimSpace(parts[1])
			if tenant != "" && secret != "" {
				out = append(out, APIKeyEntry{TenantID: tenant, Secret: secret})
			}
		default:
			tenant := strings.TrimSpace(parts[0])
			secret := strings.TrimSpace(parts[1])
			role := strings.ToLower(strings.TrimSpace(parts[2]))
			if tenant != "" && secret != "" {
				out = append(out, APIKeyEntry{
					TenantID: tenant,
					Secret:   secret,
					IsAdmin:  role == "admin",
				})
			}
		}
	}
	return out
}

func randomHexBytes(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) signSessionID(sid string) string {
	mac := hmac.New(sha256.New, s.sessionKey)
	mac.Write([]byte("v1."))
	mac.Write([]byte(sid))
	sig := hex.EncodeToString(mac.Sum(nil))
	return "v1." + sid + "." + sig
}

func (s *Server) verifySessionToken(tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] != "v1" || len(parts[1]) < 16 || len(parts[1]) > 64 || len(parts[2]) != 64 {
		return "", false
	}
	expected := s.signSessionID(parts[1])
	if subtle.ConstantTimeCompare([]byte(tok), []byte(expected)) != 1 {
		return "", false
	}
	return parts[1], true
}

func extractAPIKey(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, signedToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    signedToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   30 * 24 * 3600,
	})
	w.Header().Set(sessionHeaderName, signedToken)
}

// resolvePrincipal extracts the caller's Principal from API key, signed session cookie, or
// X-ACBE-Session header. Returns (principal, ok); when ok is false an HTTP 401 has already been written.
func (s *Server) resolvePrincipal(w http.ResponseWriter, r *http.Request, mintGuestIfMissing bool) (Principal, bool) {
	if presented := extractAPIKey(r); presented != "" {
		for _, entry := range s.apiKeys {
			if subtle.ConstantTimeCompare([]byte(presented), []byte(entry.Secret)) == 1 {
				return Principal{
					OwnerID:       "key:" + entry.TenantID,
					TenantID:      entry.TenantID,
					IsAPIKey:      true,
					IsAdmin:       entry.IsAdmin,
					Authenticated: true,
				}, true
			}
		}
		writeJSONError(w, http.StatusUnauthorized, "invalid api key")
		return Principal{}, false
	}

	if c, err := r.Cookie(sessionCookieName); err == nil {
		if sid, ok := s.verifySessionToken(c.Value); ok {
			return Principal{
				OwnerID:       "sess:" + sid,
				TenantID:      "guest",
				SessionToken:  c.Value,
				Authenticated: !s.cfg.RequireAuth,
			}, true
		}
	}
	if hdrTok := r.Header.Get(sessionHeaderName); hdrTok != "" {
		if sid, ok := s.verifySessionToken(hdrTok); ok {
			return Principal{
				OwnerID:       "sess:" + sid,
				TenantID:      "guest",
				SessionToken:  hdrTok,
				Authenticated: !s.cfg.RequireAuth,
			}, true
		}
	}

	if s.cfg.RequireAuth {
		writeJSONError(w, http.StatusUnauthorized, "authentication required (provide Authorization: Bearer <key> or X-API-Key)")
		return Principal{}, false
	}

	if mintGuestIfMissing {
		sid := randomHexBytes(16)
		signed := s.signSessionID(sid)
		s.setSessionCookie(w, r, signed)
		return Principal{
			OwnerID:       "sess:" + sid,
			TenantID:      "guest",
			SessionToken:  signed,
			Authenticated: true,
		}, true
	}
	return Principal{}, true
}

func (s *Server) ensureBrowserSessionCookie(w http.ResponseWriter, r *http.Request) {
	if s.cfg.RequireAuth || extractAPIKey(r) != "" {
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if _, ok := s.verifySessionToken(c.Value); ok {
			return
		}
	}
	sid := randomHexBytes(16)
	s.setSessionCookie(w, r, s.signSessionID(sid))
}

func (s *Server) canAccessJob(p Principal, j *jobs.Job) bool {
	if j == nil {
		return false
	}
	if p.IsAdmin {
		return true
	}
	if j.OwnerID == "" {
		return !s.cfg.RequireAuth
	}
	return p.OwnerID != "" && p.OwnerID == j.OwnerID
}

// computeSubmitRequestHash returns a canonical SHA-256 fingerprint of a build submission
// so reusing an Idempotency-Key with a different payload is rejected with 409 Conflict.
func computeSubmitRequestHash(norm *boards.NormalizedInput, noCache, standardLink bool) string {
	h := sha256.New()
	fmt.Fprintf(h, "v1\nfqbn:%s\nno_cache:%t\nstandard_link:%t\n", norm.Spec.BaseFQBN, noCache, standardLink)
	optKeys := make([]string, 0, len(norm.BoardOptions))
	for k := range norm.BoardOptions {
		optKeys = append(optKeys, k)
	}
	sort.Strings(optKeys)
	for _, k := range optKeys {
		fmt.Fprintf(h, "opt:%s=%s\n", k, norm.BoardOptions[k])
	}
	fileKeys := make([]string, 0, len(norm.Files))
	for k := range norm.Files {
		fileKeys = append(fileKeys, k)
	}
	sort.Strings(fileKeys)
	for _, k := range fileKeys {
		content := norm.Files[k]
		fmt.Fprintf(h, "file:%s:%d\n%s\n", k, len(content), content)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func extractClientIP(r *http.Request, trustProxy bool) string {
	remote := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = host
	}
	if trustProxy {
		ip := net.ParseIP(remote)
		if ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
			if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
				parts := strings.Split(xff, ",")
				if first := strings.TrimSpace(parts[0]); first != "" {
					return first
				}
			}
			if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
				return xri
			}
		}
	}
	if remote == "" {
		return "unknown"
	}
	return remote
}
