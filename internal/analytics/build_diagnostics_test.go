package analytics

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuildLogExcerpt(t *testing.T) {
	const syntax = "blink.ino:17:3: error: expected ';' before '}' token"
	const missing = "main.cpp:3:10: fatal error: SH1106Wire.h: No such file or directory"
	for _, tc := range []struct{ name, message, log, want string }{
		{"late compiler errors", "exit status 1",
			strings.Repeat("Using library Wire\n", 3000) + "/tmp/secret/" + syntax + "\r\n  17 | private source\n" +
				"  |    ^\n" + syntax + "\n\x1b[31m" + missing + "\x1b[0m\nError during build: exit status 1",
			syntax + "\n" + missing},
		{"windows paths", "exit status 1", "C:\\Users\\user name\\demo\\" + missing, missing},
		{"link", "exit status 1", "/opt/tool/ld: /tmp/sketch.cpp:45: undefined reference to 'setup'\ncollect2: error: ld returned 1 exit status",
			"sketch.cpp:45: undefined reference to 'setup'"},
		{"overflow", "exit status 1", "ld: region 'iram0' overflowed by 235 bytes", "region 'iram0' overflowed by 235 bytes"},
		{"link symbol", "exit status 1", "ld: undefined reference to 'error_handler'", "undefined reference to 'error_handler'"},
		{"secret", "exit status 1", "foo.h:2:1: error: #error MY_PRIVATE_TEXT\n" +
			"3 | const char* text = \"undefined reference to private\";\nfoo.h:4:5: error: bad token=hidden",
			"foo.h:2:1: error: #error [已隐藏]\nfoo.h:4:5: error: bad token= [已隐藏]"},
		{"string literal", "exit status 1", "main.cpp:2: error: invalid \"hidden\" value", "main.cpp:2: error: invalid \"...\" value"},
		{"operator", "exit status 1", "main.cpp:9: error: no match for 'operator|'", "main.cpp:9: error: no match for 'operator|'"},
		{"worker", "context deadline exceeded", "unrelated output", "context deadline exceeded"},
		{"CLI", "exit status 1", "Error during build: platform not installed", "Error during build: platform not installed"},
		{"legacy source", "exit status 1", "Serial.println(\"undefined reference to private\");\n" + syntax, syntax},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, note := (buildLog{tail: &tc.log, message: tc.message}).excerpt(true)
			if got != tc.want || note != "" {
				t.Fatalf("got %q (%q), want %q", got, note, tc.want)
			}
		})
	}
}

func TestBuildLogLimitsAndRetention(t *testing.T) {
	output := "collect2: error: ld returned 1 exit status\nexit status 1"
	log := buildLog{tail: &output, message: "exit status 1", truncated: true}
	if got, note := log.excerpt(true); got != "" || !strings.Contains(note, "未采集") || !strings.Contains(note, "截断") {
		t.Fatalf("exit alone: %q %q", got, note)
	}
	if got, note := (buildLog{}).excerpt(true); got != "" || !strings.Contains(note, "历史归类") {
		t.Fatalf("expired: %q %q", got, note)
	}
	for i := 1; i <= 10; i++ {
		output += fmt.Sprintf("\na.ino:%d: error: %s", i, strings.Repeat("错", 500))
	}
	got, note := log.excerpt(true)
	if !utf8.ValidString(got) || len(strings.Split(got, "\n")) != 8 || utf8.RuneCountInString(got) > 8*322 ||
		!strings.Contains(note, "前 8 条") || !strings.Contains(note, "截断") {
		t.Fatalf("bounded summary: %d bytes, note %q", len(got), note)
	}
}
