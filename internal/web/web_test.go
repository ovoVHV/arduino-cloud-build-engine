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
		{"/sitemap.xml", http.StatusOK, "<loc>https://goodicc.shop/arduino-online/</loc>"},
		{"/sitemap.xml", http.StatusOK, "<loc>https://goodicc.shop/esp32-online/</loc>"},
		{"/sitemap.xml", http.StatusOK, "<loc>https://goodicc.shop/libraries/</loc>"},
		{"/arduino-online/", http.StatusOK, "Arduino 在线编译与网页烧录 IDE"},
		{"/esp32-online/", http.StatusOK, "ESP32 在线编译与 WebSerial 网页烧录 IDE"},
		{"/arduino-blocks/", http.StatusOK, "图形化积木编程"},
		{"/mobile-otg/", http.StatusOK, "WebUSB"},
		{"/stm32-online/", http.StatusOK, "STM32F103C8T6"},
		{"/libraries/", http.StatusOK, "U8g2lib.h"},
		{"/arduino-online", http.StatusMovedPermanently, ""},
		{"/libraries", http.StatusMovedPermanently, ""},
		{"/static/og-cover.png", http.StatusOK, ""},
		{"/static/app.js", http.StatusOK, "ESPLoader"},
		{"/static/projects.mjs", http.StatusOK, "openProjects"},
		{"/static/project-ui.mjs", http.StatusOK, "createProjectUI"},
		{"/static/zip.mjs", http.StatusOK, "exportArduinoZip"},
		{"/static/board-picker.mjs", http.StatusOK, "createBoardPicker"},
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

func TestSEOPagesDynamicLibrariesAndCanonicalRedirects(t *testing.T) {
	h := HandlerWithOptions(HandlerOptions{
		LibrariesProvider: func() []SEOLibrary {
			return []SEOLibrary{
				{Name: "CustomSensorLib", Version: "1.2.3", Header: "CustomSensor.h", Sentence: "Test sensor", Architectures: []string{"esp32", "avr"}},
			}
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/libraries/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /libraries/: status=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"CustomSensorLib",
		"#include &lt;CustomSensor.h&gt;",
		`rel="canonical" href="https://goodicc.shop/libraries/"`,
		`"FAQPage"`,
		`"BreadcrumbList"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /libraries/: missing %q", want)
		}
	}

	reqRedir := httptest.NewRequest(http.MethodGet, "/arduino-online", nil)
	recRedir := httptest.NewRecorder()
	h.ServeHTTP(recRedir, reqRedir)
	if recRedir.Code != http.StatusMovedPermanently || recRedir.Header().Get("Location") != "/arduino-online/" {
		t.Fatalf("GET /arduino-online: got status=%d loc=%q, want 301 /arduino-online/", recRedir.Code, recRedir.Header().Get("Location"))
	}
}
