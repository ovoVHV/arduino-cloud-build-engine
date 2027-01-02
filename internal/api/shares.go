package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/shares"
)

type sharedProject struct {
	Format          string            `json:"format"`
	Version         int               `json:"version"`
	Name            string            `json:"name"`
	FQBN            string            `json:"fqbn"`
	CoreVersion     string            `json:"coreVersion"`
	BoardOptions    map[string]string `json:"boardOptions"`
	StandardLink    bool              `json:"standardLink"`
	Files           map[string]string `json:"files"`
	ActiveFile      string            `json:"activeFile"`
	EditorMode      string            `json:"editorMode,omitempty"`
	BlocksWorkspace json.RawMessage   `json:"blocksWorkspace,omitempty"`
}

func (s *Server) validateShare(p *sharedProject) bool {
	if p.Format != "ck-arduino-project" || p.Version != 1 || p.BoardOptions == nil ||
		strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 64 ||
		strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
		return false
	}
	if _, ok := p.Files[p.ActiveFile]; !ok {
		return false
	}
	names := make(map[string]bool)
	for name, source := range p.Files {
		lower := strings.ToLower(name)
		if names[lower] || strings.ContainsRune(source, 0) {
			return false
		}
		names[lower] = true
	}
	norm, err := boards.ValidateAndNormalize(p.FQBN, p.BoardOptions, "", p.Files)
	if err != nil {
		return false
	}
	core, err := s.resolveRequestedCoreVersion(norm.Spec, p.CoreVersion)
	if err != nil || boards.ValidateOptionsForCore(p.FQBN, core, norm.BoardOptions) != nil {
		return false
	}
	if core != "" {
		p.CoreVersion = core
	}
	if p.EditorMode != "" && p.EditorMode != "blocks" && p.EditorMode != "code" {
		return false
	}
	if len(p.BlocksWorkspace) == 0 {
		return p.EditorMode != "blocks"
	}
	var ws struct {
		Blocks *struct {
			Items []json.RawMessage `json:"blocks"`
		} `json:"blocks"`
	}
	if len(p.BlocksWorkspace) > boards.MaxTotalSourceSize || json.Unmarshal(p.BlocksWorkspace, &ws) != nil || ws.Blocks == nil {
		return false
	}
	return p.EditorMode != "blocks" || len(ws.Blocks.Items) > 0
}

// Group IPv6 privacy addresses by /64. Never store the client address or cookie.
func shareNetwork(r *http.Request, trustProxy bool) string {
	raw := extractClientIP(r, trustProxy)
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return "unknown"
	}
	ip = ip.Unmap()
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().String()
	}
	return ip.String()
}

func (s *Server) shareHash(kind, value string) []byte {
	mac := hmac.New(sha256.New, s.sessionKey)
	mac.Write([]byte("project-share:" + kind + ":" + value))
	return mac.Sum(nil)
}

func shareBody(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	defer r.Body.Close()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "分享内容过大，请精简项目后重试")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if !utf8.Valid(body) || dec.Decode(target) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "分享数据格式无效")
		return false
	}
	return true
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if s.cfg.Shares == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "当前服务未开启项目分享")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" ||
		r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeJSONError(w, http.StatusForbidden, "请从编辑器内操作")
		return
	}
	network := shareNetwork(r, s.cfg.TrustProxy)
	create := r.URL.Path == "/v1/shares"
	limiter := s.shareReadLimiter
	if create {
		limiter = s.shareCreateLimiter
	}
	if ok, retry := limiter.Allow(network); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeJSONError(w, http.StatusTooManyRequests, "操作过于频繁，请稍后再试")
		return
	}
	// Browser fetches use a fragment in the IDE link and a JSON body here:
	// neither project data nor read/revoke capabilities appear in request URLs.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(15 * time.Second))
	defer http.NewResponseController(w).SetReadDeadline(time.Time{})
	if create {
		s.createShare(w, r, network)
		return
	}
	var req struct {
		ID     string `json:"id"`
		Revoke string `json:"revoke,omitempty"`
	}
	if !shareBody(w, r, 512, &req) {
		return
	}
	if _, err := hex.DecodeString(req.ID); err != nil || len(req.ID) != 32 {
		writeJSONError(w, http.StatusBadRequest, "分享链接格式无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	if r.URL.Path == "/v1/shares/revoke" {
		ok, err := s.cfg.Shares.Revoke(ctx, req.ID, s.shareHash("revoke", req.Revoke))
		if err != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "暂时无法撤销，请重试")
		} else if !ok {
			writeJSONError(w, http.StatusGone, "分享已失效或无法撤销")
		} else {
			writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
		}
		return
	}
	body, err := s.cfg.Shares.Open(ctx, req.ID)
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "暂时无法读取分享，请稍后重试")
	} else if body == nil {
		writeJSONError(w, http.StatusGone, "链接已过期、已撤销或不存在，请联系分享者重新生成")
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if !acceptsFirmwareGzip(r.Header) {
			gz, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "无法读取分享数据")
				return
			}
			defer gz.Close()
			io.Copy(w, gz)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(body)
	}
}

func (s *Server) createShare(w http.ResponseWriter, r *http.Request, network string) {
	principal, ok := s.resolvePrincipal(w, r, true)
	if !ok {
		return
	}
	select {
	case s.shareSlots <- struct{}{}:
		defer func() { <-s.shareSlots }()
	default:
		writeJSONError(w, http.StatusTooManyRequests, "分享服务正忙，请稍后再试")
		return
	}
	var req struct {
		Days    int           `json:"days"`
		Project sharedProject `json:"project"`
	}
	if !shareBody(w, r, maxSubmitBodyBytes, &req) {
		return
	}
	if req.Days != 5 && req.Days != 10 && req.Days != 30 {
		writeJSONError(w, http.StatusBadRequest, "免费分享仅支持 5、10、30 天")
		return
	}
	if !s.validateShare(&req.Project) {
		writeJSONError(w, http.StatusBadRequest, "请检查项目源码、积木和板卡配置，暂时无法分享")
		return
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	encoder := json.NewEncoder(gz)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(req.Project) != nil || gz.Close() != nil || buf.Len() > shares.MaxCompressed {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "免费分享压缩后上限为 128 KiB，大项目请导出完整项目")
		return
	}
	id, revoke := randomHexBytes(16), randomHexBytes(24)
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	expires, err := s.cfg.Shares.Create(ctx, shares.Snapshot{
		ID: id, Days: req.Days, Compressed: buf.Bytes(),
		OwnerHash: s.shareHash("owner", principal.OwnerID), NetworkHash: s.shareHash("network", network),
		RevokeHash: s.shareHash("revoke", revoke),
	})
	switch {
	case errors.Is(err, shares.ErrQuota):
		writeJSONError(w, http.StatusTooManyRequests, "此浏览器或网络的 24 小时分享额度已用完，请稍后再试")
	case errors.Is(err, shares.ErrFull):
		writeJSONError(w, http.StatusServiceUnavailable, "免费分享容量已满，请稍后重试或导出完整项目")
	case err != nil:
		writeJSONError(w, http.StatusServiceUnavailable, "暂时无法创建分享，请稍后重试")
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "expires_at": expires.UTC(), "revoke": revoke})
	}
}
