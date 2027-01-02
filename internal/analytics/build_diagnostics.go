package analytics

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Only read the bounded compiler output for failed builds. NULL distinguishes
// a job already removed by GC from a retained job with no compiler output.
const buildLogColumns = `
	CASE WHEN f.status = 'failed' THEN j.log_tail
	     ELSE LEFT(COALESCE(NULLIF(j.error_message, ''), j.log_tail), 240) END,
	COALESCE(LEFT(j.error_message, 2048), ''), COALESCE(j.log_truncated, false)`

type buildLog struct {
	tail      *string
	message   string
	truncated bool
}

var (
	ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	// Accept diagnostics, not GCC's adjacent source lines, commands or context dumps.
	compilerError = regexp.MustCompile(`(?i)^(?:[^|]*[/\\])?([\pL\pN_.+<> -]+(?::\d+){0,2}:\s*)?((?:fatal |internal compiler |compilation )?error(?: during build| compiling for board)?:\s*.+)$`)
	sourceLine    = regexp.MustCompile(`^\d*\s*\|`)
	linkLocation  = regexp.MustCompile(`([\pL\pN_.+-]+\.(?:ino|c|cpp|cc|h|hpp):\d+(?::\d+)?:)\s*`)
	linkError     = regexp.MustCompile("(?i)(?:undefined reference to |multiple definition of |cannot find -l|region ['\x60][^']+' overflowed by |section .+ will not fit in region |text section exceeds |sketch too big|data section exceeds |relocation truncated to fit:).+")
	exitOnly      = regexp.MustCompile(`(?i)^(?:.*:\s*)?(?:exit status \d+|ld returned \d+ exit status|compilation terminated\.?)$`)
	privatePath   = regexp.MustCompile(`(?:[a-zA-Z]:)?[/\\](?:[^/\\\s:'"]+[/\\])+`)
	privateText   = regexp.MustCompile(`(?i)(#error\b|static assertion failed:|(?:password|passwd|pwd|ssid|secret|token|api[_-]?key|authorization)\s*[:=]|bearer\s+|[a-z]+://).*`)
	quotedText    = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
)

func cleanDiagnostic(s string) string {
	s = privateText.ReplaceAllString(s, "$1 [已隐藏]")
	s = quotedText.ReplaceAllString(s, `"..."`)
	s = privatePath.ReplaceAllString(s, "")
	if utf8.RuneCountInString(s) > 320 {
		s = string([]rune(s)[:320]) + "…"
	}
	return s
}

func (l buildLog) excerpt(failed bool) (string, string) {
	if !failed {
		if l.tail == nil {
			return "", ""
		}
		return *l.tail, ""
	}
	if l.tail == nil {
		return "", "原始任务日志已不在保留范围内，仅有历史归类。"
	}

	const maxErrors = 8
	var lines, notes []string
	seen := make(map[string]bool)
	for rest := *l.tail; rest != ""; {
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		if strings.Contains(line, "\x1b") {
			line = ansiEscape.ReplaceAllString(line, "")
		}
		line = strings.TrimSpace(line)
		if line == "" || sourceLine.MatchString(line) {
			continue
		}
		if m := compilerError.FindStringSubmatch(line); m != nil {
			if exitOnly.MatchString(line) {
				continue
			}
			line = m[1] + m[2]
		} else if pos := linkError.FindStringIndex(line); pos != nil && !strings.ContainsAny(line[:pos[0]], "\"=;") {
			line = linkLocation.FindString(line[:pos[0]]) + line[pos[0]:pos[1]]
		} else {
			continue
		}
		line = cleanDiagnostic(line)
		if seen[line] {
			continue
		}
		if len(lines) == maxErrors {
			notes = append(notes, "仅展示前 8 条不同的诊断。")
			break
		}
		seen[line] = true
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		message, _, _ := strings.Cut(strings.TrimSpace(l.message), "\n")
		if message != "" && !exitOnly.MatchString(message) {
			lines = append(lines, cleanDiagnostic(message))
		} else {
			notes = append(notes, "未采集到具体编译诊断。")
			if strings.HasPrefix(message, "exit status ") {
				notes = append(notes, "进程返回："+cleanDiagnostic(message))
			}
		}
	}
	if l.truncated {
		notes = append(notes, "编译输出已被截断，部分错误可能未记录。")
	}
	return strings.Join(lines, "\n"), strings.Join(notes, " ")
}
