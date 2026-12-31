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
		{"/", http.StatusOK, `rel="canonical" href="https://goodicc.shop/"`},
		{"/", http.StatusOK, `application/ld+json`},
		{"/robots.txt", http.StatusOK, "Sitemap: https://goodicc.shop/sitemap.xml"},
		{"/sitemap.xml", http.StatusOK, "<loc>https://goodicc.shop/</loc>"},
		{"/static/og-cover.png", http.StatusOK, ""},
		{"/static/app.js", http.StatusOK, "ESPLoader"},
		{"/static/projects.mjs", http.StatusOK, "openProjects"},
		{"/static/project-ui.mjs", http.StatusOK, "createProjectUI"},
		{"/static/zip.mjs", http.StatusOK, "exportArduinoZip"},
		{"/", http.StatusOK, "projectsDialog"},
		{"/static/highlighter.js", http.StatusOK, "highlightCpp"},
		{"/static/editor-assist.mjs", http.StatusOK, "computeEditorKeyEdit"},
		{"/static/avr-flasher.js", http.StatusOK, "flashAvrUno"},
		{"/static/stm32-flasher.mjs", http.StatusOK, "flashBluePill"},
		{"/static/webusb-serial.js", http.StatusOK, "WebUSBSerialPort"},
		{"/static/templates.js", http.StatusOK, "TEMPLATES"},
		{"/static/styles.css", http.StatusOK, "--tok-kw:"},
		{"/static/esptool.bundle.js", http.StatusOK, "ESPLoader"},
		{"/static/blocks-boards.mjs", http.StatusOK, "getBoardProfile"},
		{"/static/blocks-arduino.mjs", http.StatusOK, "createArduinoGenerator"},
		{"/static/blocks-peripherals.mjs", http.StatusOK, "registerPeripheralBlocks"},
		{"/static/blocks-templates.mjs", http.StatusOK, "BLOCK_TEMPLATES"},
		{"/static/blocks-studio.mjs", http.StatusOK, "createBlocksStudio"},
		{"/static/blockly/blockly_compressed.js", http.StatusOK, "Blockly"},
		{"/static/blockly/zh-hans.js", http.StatusOK, "CONTROLS_IF_MSG_IF"},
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
