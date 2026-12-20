package analytics

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// InternalMarkerCookieName is an HttpOnly HMAC-signed cookie minted ONLY by an
	// authenticated /ops/ administrator to tag their own browser as admin_internal traffic.
	InternalMarkerCookieName = "__Secure-acbe_internal"
	// VisitorCookieName is a first-party anonymous browser visitor ID (no invasive fingerprinting).
	VisitorCookieName = "acbe_vid"
	// TrafficTokenHeader allows trusted CI/regression/warmup scripts to prove automated_test/warmup
	// classification cryptographically via HMAC; unverified client headers are ignored.
	TrafficTokenHeader = "X-ACBE-Traffic-Token"
)

func hmacHex(secret []byte, purpose, payload string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// HashOwner derives a de-identified 32-hex correlation ID from a session/owner ID
// without storing raw cookies, API keys, or IPs in analytics tables.
func HashOwner(secret []byte, ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return ""
	}
	if len(secret) == 0 {
		sum := sha256.Sum256([]byte("acbe-owner\x00" + ownerID))
		return hex.EncodeToString(sum[:16])
	}
	return hmacHex(secret, "acbe-owner-v1", ownerID)[:32]
}

// SignInternalMarker creates a server-verified HMAC token for admin_internal browser tagging.
func SignInternalMarker(secret []byte, actor string, exp time.Time) string {
	if len(secret) == 0 {
		return ""
	}
	actor = sanitizeTag(actor, 32)
	if actor == "" {
		actor = "admin"
	}
	body := "v1." + actor + "." + strconv.FormatInt(exp.UTC().Unix(), 10)
	sig := hmacHex(secret, "acbe-internal-marker", body)[:32]
	return body + "." + sig
}

// VerifyInternalMarker validates the admin_internal cookie value using constant-time HMAC comparison.
func VerifyInternalMarker(secret []byte, token string, now time.Time) bool {
	if len(secret) == 0 {
		return false
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 4 || parts[0] != "v1" || len(parts[3]) != 32 {
		return false
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || now.UTC().Unix() >= expUnix {
		return false
	}
	body := parts[0] + "." + parts[1] + "." + parts[2]
	want := hmacHex(secret, "acbe-internal-marker", body)[:32]
	return subtle.ConstantTimeCompare([]byte(parts[3]), []byte(want)) == 1
}

// SignTrafficToken signs an explicit automated_test / warmup / admin_internal token for trusted scripts.
func SignTrafficToken(secret []byte, class TrafficClass, exp time.Time) string {
	if len(secret) == 0 {
		return ""
	}
	switch class {
	case TrafficAutomatedTest, TrafficWarmup, TrafficAdminInternal, TrafficHealthCheck:
	default:
		return ""
	}
	body := "t1." + string(class) + "." + strconv.FormatInt(exp.UTC().Unix(), 10)
	sig := hmacHex(secret, "acbe-traffic-token", body)[:32]
	return body + "." + sig
}

// VerifyTrafficToken verifies X-ACBE-Traffic-Token cryptographically; returns ("", false) on any spoofed header.
func VerifyTrafficToken(secret []byte, token string, now time.Time) (TrafficClass, bool) {
	if len(secret) == 0 {
		return "", false
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 4 || parts[0] != "t1" || len(parts[3]) != 32 {
		return "", false
	}
	cls := TrafficClass(parts[1])
	switch cls {
	case TrafficAutomatedTest, TrafficWarmup, TrafficAdminInternal, TrafficHealthCheck:
	default:
		return "", false
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || now.UTC().Unix() >= expUnix {
		return "", false
	}
	body := parts[0] + "." + parts[1] + "." + parts[2]
	want := hmacHex(secret, "acbe-traffic-token", body)[:32]
	if subtle.ConstantTimeCompare([]byte(parts[3]), []byte(want)) != 1 {
		return "", false
	}
	return cls, true
}

var knownBotUASignatures = []string{
	"googlebot", "bingbot", "baiduspider", "bytespider", "yandexbot", "duckduckbot",
	"slurp", "sogou", "360spider", "petalbot", "semrushbot", "ahrefsbot", "mj12bot",
	"gptbot", "claudebot", "anthropic-ai", "ccbot", "facebookexternalhit", "twitterbot",
	"telegrambot", "discordbot", "uptimerobot", "pingdom", "statuscake", "kube-probe",
	"prometheus", "blackbox", "zgrab", "masscan", "nmap", "nikto", "sqlmap",
}

var knownAutomatedClientUAs = []string{
	"ck-chaos", "ck-archbench", "ck-probe", "ck-loadtest", "acbe-loadtest", "playwright", "headlesschrome",
}

func IsBotUserAgent(ua string) bool {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return false
	}
	for _, sig := range knownBotUASignatures {
		if strings.Contains(low, sig) {
			return true
		}
	}
	return false
}

func IsAutomatedClientUA(ua string) bool {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return false
	}
	for _, sig := range knownAutomatedClientUAs {
		if strings.Contains(low, sig) {
			return true
		}
	}
	return false
}

// ClassifyHTTPRequest determines authoritative server-side TrafficClass.
// Priority order (never spoofable by unauthenticated clients):
//  1. Health/metrics endpoints -> health_check
//  2. Cryptographically signed X-ACBE-Traffic-Token -> automated_test / warmup / admin_internal / health_check
//  3. Cryptographically signed __Secure-acbe_internal cookie -> admin_internal
//  4. Authenticated Admin API key -> admin_internal (or automated_test if automation UA)
//  5. Known search/monitor bots -> bot
//  6. Known automation/headless benchmark UAs -> automated_test
//  7. Default -> external (no_cache=true NEVER forces test classification!)
func ClassifyHTTPRequest(r *http.Request, secret []byte, isAdminAPIKey bool, isHealthPath bool, now time.Time) TrafficClass {
	if isHealthPath {
		return TrafficHealthCheck
	}
	if r == nil {
		return TrafficExternal
	}
	if tok := r.Header.Get(TrafficTokenHeader); tok != "" {
		if cls, ok := VerifyTrafficToken(secret, tok, now); ok {
			return cls
		}
	}
	if c, err := r.Cookie(InternalMarkerCookieName); err == nil {
		if VerifyInternalMarker(secret, c.Value, now) {
			return TrafficAdminInternal
		}
	}
	ua := r.UserAgent()
	if isAdminAPIKey {
		if IsAutomatedClientUA(ua) {
			return TrafficAutomatedTest
		}
		return TrafficAdminInternal
	}
	if IsBotUserAgent(ua) {
		return TrafficBot
	}
	if IsAutomatedClientUA(ua) {
		return TrafficAutomatedTest
	}
	return TrafficExternal
}

// SanitizeVisitorID accepts a valid opaque hex/alphanumeric visitor ID (16..64 chars) or returns "".
func SanitizeVisitorID(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) < 16 || len(raw) > 64 {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return ""
		}
	}
	return raw
}

func NewAnonymousID(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
