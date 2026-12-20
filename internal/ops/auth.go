package ops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"golang.org/x/crypto/bcrypt"
)

const cookieName = "__Secure-acbe_ops"

type adminStore interface {
	StartOpsSession(context.Context, []byte, time.Time) error
	OpsSessionActive(context.Context, []byte) (bool, error)
	EndOpsSession(context.Context, []byte) error
	RequestCounts(context.Context) (jobs.RequestCounts, error)
	OpsRequests(context.Context, string, string, int) ([]jobs.LibraryRequest, error)
	UpdateRequestStatus(context.Context, int64, string, string) (bool, error)
	OpsFailures(context.Context, int) ([]jobs.BuildFailure, error)
}

type portal struct {
	monitor            *Monitor
	repo               adminStore
	origin, user, hash string
	slots              chan struct{}
	mu                 sync.Mutex
	attempts           map[string]attempts
}

type attempts struct {
	until time.Time
	n     int
}

// WithLogin wraps the loopback listener. The proxy preserves /ops/ and Origin.
// An absent config keeps the original local-only view, never a public route.
func (m *Monitor) WithLogin(file string) (http.Handler, error) {
	if file == "" {
		return m, nil
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 2048 {
		return nil, errors.New("private ops file missing or permissions too broad")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	f := strings.Fields(string(b))
	if len(f) != 3 {
		return nil, errors.New("expected HTTPS origin, username and bcrypt hash")
	}
	u, err := url.Parse(f[0])
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || f[0] != "https://"+u.Host {
		return nil, errors.New("invalid ops origin")
	}
	if _, err := bcrypt.Cost([]byte(f[2])); err != nil {
		return nil, errors.New("invalid ops password hash")
	}
	repo, ok := m.repo.(adminStore)
	if !ok {
		return nil, errors.New("ops requires PostgreSQL")
	}
	return &portal{monitor: m, repo: repo, origin: f[0], user: f[1], hash: f[2], slots: make(chan struct{}, 2), attempts: make(map[string]attempts)}, nil
}

// Bind stored sessions to the configured credentials so rotation invalidates them.
func (p *portal) digest(token string) []byte {
	sum := sha256.Sum256([]byte(p.origin + "\x00" + p.user + "\x00" + p.hash + "\x00" + token))
	return sum[:]
}

func (p *portal) allowLogin(ip string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if len(p.attempts) >= 1024 {
		for k, a := range p.attempts {
			if !now.Before(a.until) {
				delete(p.attempts, k)
			}
		}
	}
	a, ok := p.attempts[ip]
	if !ok && len(p.attempts) >= 1024 {
		return false
	}
	if !now.Before(a.until) {
		a = attempts{until: now.Add(time.Minute)}
	}
	if a.n >= 6 {
		return false
	}
	a.n++
	p.attempts[ip] = a
	return true
}

func sessionCookie(token string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: cookieName, Value: token, Path: "/ops/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

func (p *portal) login(w http.ResponseWriter, r *http.Request) {
	ip := net.ParseIP(r.Header.Get("X-Real-IP")).String()
	if !p.allowLogin(ip) {
		w.Header().Set("Retry-After", "60")
		loginPage(w, 429, "尝试过于频繁，请一分钟后再试。", r.FormValue("next"))
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		loginPage(w, 429, "登录繁忙，请稍后再试。", r.FormValue("next"))
		return
	}
	password := r.PostForm.Get("password")
	if len(password) > 72 || bcrypt.CompareHashAndPassword([]byte(p.hash), []byte(password)) != nil || r.PostForm.Get("username") != p.user {
		loginPage(w, 401, "账号或密码不正确。", r.FormValue("next"))
		return
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		unavailable(w)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(random[:])
	lifetime, age := 12*time.Hour, 0
	if r.PostForm.Get("remember") == "yes" {
		lifetime = 30 * 24 * time.Hour
		age = int(lifetime / time.Second)
	}
	if err := p.repo.StartOpsSession(r.Context(), p.digest(token), time.Now().Add(lifetime)); err != nil {
		unavailable(w)
		return
	}
	http.SetCookie(w, sessionCookie(token, age))
	if st := p.monitor.Analytics(); st != nil && len(st.Secret()) > 0 {
		// Automatically mark the authenticated administrator's browser as admin_internal
		// so their own IDE visits/builds do not pollute external business analytics.
		marker := analytics.SignInternalMarker(st.Secret(), p.user, time.Now().Add(lifetime))
		http.SetCookie(w, &http.Cookie{
			Name:     analytics.InternalMarkerCookieName,
			Value:    marker,
			Path:     "/",
			Secure:   true,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   age,
		})
	}
	http.Redirect(w, r, nextPage(r.FormValue("next")), http.StatusSeeOther)
}

func nextPage(path string) string {
	switch path {
	case "/ops/requests", "/ops/failures", "/ops/survey":
		return path
	}
	return "/ops/"
}

func unavailable(w http.ResponseWriter) {
	http.Error(w, "后台暂时不可用，请稍后重试。", 503)
}

func (p *portal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !localRequest(r) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	path := r.URL.Path
	if path == "/" && r.Method == "GET" {
		w.Write([]byte("ok\n"))
		return
	}
	isAPI := strings.HasPrefix(path, "/ops/api/")
	isExport := strings.HasPrefix(path, "/ops/export/")
	isAsset := strings.HasPrefix(path, "/ops/assets/")
	isLegacy := path == "/ops/requests" || path == "/ops/failures" || path == "/ops/survey"
	if path != "/ops/" && path != "/ops/login" && path != "/ops/logout" && !isLegacy && !isAPI && !isExport && !isAsset {
		http.NotFound(w, r)
		return
	}
	if r.Method == "POST" {
		// Only same-origin submissions (HTML forms or authenticated JSON API) may change state.
		site := r.Header.Get("Sec-Fetch-Site")
		if r.Header.Get("Origin") != p.origin || (site != "" && site != "same-origin") {
			http.Error(w, "请求来源无效", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if !isAPI {
			if err := r.ParseForm(); err != nil || len(r.PostForm) == 0 {
				http.Error(w, "表单无效", 400)
				return
			}
		}
	} else if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	reqTimeout := 4 * time.Second
	if isAPI || isExport {
		reqTimeout = 15 * time.Second
	}
	ctx, stop := context.WithTimeout(r.Context(), reqTimeout)
	defer stop()
	r = r.WithContext(ctx)
	if path == "/ops/login" && r.Method == "POST" {
		p.login(w, r)
		return
	}
	var active bool
	var key []byte
	if c, err := r.Cookie(cookieName); err == nil && len(c.Value) == 43 {
		key = p.digest(c.Value)
		active, err = p.repo.OpsSessionActive(ctx, key)
		if err != nil {
			unavailable(w)
			return
		}
	}
	if !active {
		if path == "/ops/login" {
			loginPage(w, 200, "", r.URL.Query().Get("next"))
			return
		}
		if isAPI || isExport || r.Method != "GET" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"登录已失效，请重新登录。"}`))
			return
		}
		http.Redirect(w, r, "/ops/login?next="+url.QueryEscape(nextPage(path)), 303)
		return
	}
	if r.Method == "POST" {
		if isAPI {
			p.handleAPI(w, r)
			return
		}
		switch path {
		case "/ops/logout":
			if err := p.repo.EndOpsSession(ctx, key); err != nil {
				unavailable(w)
				return
			}
			http.SetCookie(w, sessionCookie("", -1))
			http.SetCookie(w, &http.Cookie{
				Name: analytics.InternalMarkerCookieName, Value: "", Path: "/",
				Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1,
			})
			http.Redirect(w, r, "/ops/login", 303)
		case "/ops/requests":
			p.update(w, r)
		default:
			http.Error(w, "method not allowed", 405)
		}
		return
	}
	if path == "/ops/login" {
		http.Redirect(w, r, nextPage(r.URL.Query().Get("next")), 303)
		return
	}
	if path == "/ops/logout" {
		http.Error(w, "method not allowed", 405)
		return
	}
	if isAsset {
		p.serveAsset(w, r)
		return
	}
	if isAPI {
		p.handleAPI(w, r)
		return
	}
	if isExport {
		p.handleExport(w, r)
		return
	}
	if path == "/ops/" && p.monitor.Analytics() != nil {
		p.serveCenterHTML(w, r)
		return
	}
	p.render(w, r)
}
