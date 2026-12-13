package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedWebIDEHandler(t *testing.T) {
	h := Handler()

	for _, tc := range []struct {
		path        string
		wantStatus  int
		wantContain string
	}{
		{"/", http.StatusOK, "CK Arduino Studio"},
		{"/static/app.js", http.StatusOK, "ESPLoader"},
		{"/static/projects.mjs", http.StatusOK, "openProjects"},
		{"/static/project-ui.mjs", http.StatusOK, "createProjectUI"},
		{"/", http.StatusOK, "projectsDialog"},
		{"/static/highlighter.js", http.StatusOK, "highlightCpp"},
		{"/static/editor-assist.mjs", http.StatusOK, "computeEditorKeyEdit"},
		{"/static/avr-flasher.js", http.StatusOK, "flashAvrUno"},
		{"/static/webusb-serial.js", http.StatusOK, "WebUSBSerialPort"},
		{"/static/templates.js", http.StatusOK, "TEMPLATES"},
		{"/static/styles.css", http.StatusOK, "--tok-kw:"},
		{"/static/esptool.bundle.js", http.StatusOK, "ESPLoader"},
		{"/does-not-exist", http.StatusNotFound, ""},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.wantStatus {
			t.Errorf("GET %s: got status %d, want %d", tc.path, rec.Code, tc.wantStatus)
		}
		if tc.wantContain != "" && !strings.Contains(rec.Body.String(), tc.wantContain) {
			t.Errorf("GET %s: body missing %q", tc.path, tc.wantContain)
		}
	}
}
