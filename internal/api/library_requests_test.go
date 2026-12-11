package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestLibraryRequestsSubmitValidationRateLimitAndAdminList(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(16)
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:    repo,
		Broker:  broker,
		Storage: store,
		APIKeys: []APIKeyEntry{
			{TenantID: "ops", Secret: "adm-secret-123", IsAdmin: true},
			{TenantID: "usr", Secret: "usr-secret-456", IsAdmin: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. Validation rejects too-short library name and invalid repo_url.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/library-requests", bytes.NewBufferString(`{"library_name":"a"}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short lib name status=%d want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/library-requests", bytes.NewBufferString(`{"library_name":"LVGL","repo_url":"javascript:alert(1)"}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad url status=%d want 400", rec.Code)
	}

	// 2. Valid browser guest submission succeeds with 201 and mints HttpOnly session cookie.
	body := `{"library_name":"LVGL","board_fqbn":"esp32:esp32:esp32s3","core_version":"3.3.13","repo_url":"https://github.com/lvgl/lvgl","contact":"QQ 123456","notes":"need v9 support"}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/library-requests", bytes.NewBufferString(body))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid submit status=%d body=%s want 201", rec.Code, rec.Body.String())
	}
	var created struct {
		ID          int64  `json:"id"`
		LibraryName string `json:"library_name"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != 1 || created.LibraryName != "LVGL" || created.Status != "pending" {
		t.Fatalf("unexpected created response: %+v", created)
	}
	guestCookies := rec.Result().Cookies()

	// 3. Anonymous and non-admin callers cannot list library requests (no PII leak).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/library-requests", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET status=%d want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/library-requests", nil)
	for _, c := range guestCookies {
		req.AddCookie(c)
	}
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("guest cookie GET status=%d want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/library-requests", nil)
	req.Header.Set("X-API-Key", "usr-secret-456")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin key GET status=%d want 403", rec.Code)
	}

	// 4. Admin API key can list submitted requests.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/library-requests", nil)
	req.Header.Set("Authorization", "Bearer adm-secret-123")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET status=%d body=%s want 200", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Count    int                   `json:"count"`
		Requests []*jobs.LibraryRequest `json:"requests"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Count != 1 || listResp.Requests[0].LibraryName != "LVGL" || listResp.Requests[0].Contact != "QQ 123456" {
		t.Fatalf("unexpected list response: %+v", listResp)
	}

	// 5. Same guest hitting burst limit (>5) gets 429 Too Many Requests.
	got429 := false
	for i := 0; i < 8; i++ {
		r2 := httptest.NewRecorder()
		q2 := httptest.NewRequest(http.MethodPost, "/v1/library-requests", bytes.NewBufferString(`{"library_name":"OneButton"}`))
		for _, c := range guestCookies {
			q2.AddCookie(c)
		}
		srv.ServeHTTP(r2, q2)
		if r2.Code == http.StatusTooManyRequests {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatal("expected 429 rate limit after exceeding library-request burst")
	}
}
