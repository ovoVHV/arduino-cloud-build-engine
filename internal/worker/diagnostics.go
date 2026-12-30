package worker

import (
	"regexp"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
)

// Do not use raw diagnostic lines, symbol names or project-specific cache keys
// as Prometheus labels or dashboard entries.
func linkReason(o *compiler.CompileOutput, allowed bool) string {
	if o.SplitLink {
		switch o.LinkReason {
		case "split:core", "split:wifi", "split:ble":
			return o.LinkReason
		}
		return "split"
	}
	if !allowed {
		return "standard"
	}
	if !o.FastPath {
		return "cli"
	}
	for _, prefix := range []string{"fallback:undef", "fallback:overflow", "fallback:post_link_check", "warmup:dyn", "skip:no_base", "skip:compile_opts", "skip:core", "fallback:overlay_ld"} {
		if strings.HasPrefix(o.LinkReason, prefix) {
			return prefix
		}
	}
	return "other-fallback"
}
func pchClass(tag string) string {
	switch {
	case strings.HasPrefix(tag, "dyn:"):
		return "dynamic"
	case tag == "" || strings.HasPrefix(tag, "none"):
		return "none"
	default:
		return "static"
	}
}

var headerMissing = regexp.MustCompile(`fatal error: ([a-zA-Z0-9_.+-]{1,54}\.h(pp)?): No such file or directory`)

func failureClass(log string) string {
	if m := headerMissing.FindStringSubmatch(log); len(m) > 1 {
		return "缺少头文件 " + m[1]
	}
	switch {
	case strings.Contains(log, "No such file"):
		return "缺少文件"
	case strings.Contains(log, "multiple definition"):
		return "链接符号重复定义"
	case strings.Contains(log, "undefined reference"):
		return "链接符号"
	case strings.HasPrefix(log, "fast-path link failed"):
		return "链接失败"
	case strings.Contains(log, "was not declared"):
		return "未声明标识符"
	case strings.Contains(log, "expected "):
		return "语法错误"
	case strings.Contains(log, "compile timeout") || strings.Contains(log, "timed out") || strings.Contains(log, "deadline exceeded"):
		return "编译超时"
	default:
		return "编译失败"
	}
}
