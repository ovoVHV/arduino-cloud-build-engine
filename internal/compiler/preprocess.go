package compiler

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PreprocessedSketch holds the Arduino-preprocessed sketch.ino.cpp plus any extra
// user .cpp/.c translation units to compile inside the fast-path sandbox.
type PreprocessedSketch struct {
	SketchCPPContent    string
	ExtraCPPFiles       []string
	ExtraCFiles         []string
	PrototypesGenerated int
	CTagsUsed           bool
	HasPreIncludeDefine bool
}

type ctagsFunc struct {
	Name       string
	Line       int
	ReturnType string
	Signature  string
	IsStatic   bool
	IsProto    bool
}

var (
	lineDirRe      = regexp.MustCompile(`^\s*#\s*line\s+(\d+)\s+"([^"]+)"`)
	firstDefineRe  = regexp.MustCompile(`^\s*#\s*(?:define|undef)\s+`)
	firstIncludeRe = regexp.MustCompile(`^\s*#\s*include\s+([<"])([^>"]+)[>"]`)
	funcFallbackRe = regexp.MustCompile(`^\s*(?:(static|inline)\s+)?([A-Za-z_][A-Za-z0-9_:<>\s*&]*?)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(\([^;{}]*\))\s*(?:const\s*)?\{`)
)

// PreprocessSketchFiles merges .ino tabs in Arduino canonical order (sketch.ino first,
// then remaining *.ino sorted lexicographically), generates forward function prototypes
// via bundled arduino-ctags (or pure-Go fallback), and enumerates extra .cpp/.c files.
func PreprocessSketchFiles(ctx context.Context, files map[string]string, ctagsBin, tmpDir string) (*PreprocessedSketch, error) {
	var inoFiles []string
	var extraCPP []string
	var extraC []string

	for name := range files {
		if name == "sketch.ino" {
			continue
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".ino":
			inoFiles = append(inoFiles, name)
		case ".cpp":
			extraCPP = append(extraCPP, name)
		case ".c":
			extraC = append(extraC, name)
		}
	}
	sort.Strings(inoFiles)
	sort.Strings(extraCPP)
	sort.Strings(extraC)

	// Concatenate sketch.ino followed by any extra .ino files with #line markers.
	var combined strings.Builder
	combined.WriteString("#line 1 \"sketch.ino\"\n")
	combined.WriteString(files["sketch.ino"])
	if !strings.HasSuffix(files["sketch.ino"], "\n") {
		combined.WriteByte('\n')
	}
	for _, fn := range inoFiles {
		fmt.Fprintf(&combined, "#line 1 \"%s\"\n", fn)
		combined.WriteString(files[fn])
		if !strings.HasSuffix(files[fn], "\n") {
			combined.WriteByte('\n')
		}
	}
	combinedSrc := combined.String()
	hasPreDef := hasDefineBeforeInclude(combinedSrc, files)

	// Determine whether Arduino.h is already included.
	cleaned := stripCComments(combinedSrc)
	hasArduinoH := false
	for _, m := range includeDirectiveRe.FindAllStringSubmatch(cleaned, -1) {
		if strings.TrimSpace(m[2]) == "Arduino.h" {
			hasArduinoH = true
			break
		}
	}

	// Extract top-level functions & existing prototypes using bundled arduino-ctags (~5ms).
	var funcs []ctagsFunc
	ctagsUsed := false
	if ctagsBin != "" {
		if st, err := os.Stat(ctagsBin); err == nil && !st.IsDir() {
			if parsed, err := extractFunctionsWithCTags(ctx, ctagsBin, combinedSrc, tmpDir); err == nil {
				funcs = parsed
				ctagsUsed = true
			}
		}
	}
	if !ctagsUsed {
		funcs = extractFunctionsFallback(combinedSrc)
	}

	finalSrc, protoCount := injectPrototypes(combinedSrc, funcs, hasArduinoH)
	return &PreprocessedSketch{
		SketchCPPContent:    finalSrc,
		ExtraCPPFiles:       extraCPP,
		ExtraCFiles:         extraC,
		PrototypesGenerated: protoCount,
		CTagsUsed:           ctagsUsed,
		HasPreIncludeDefine: hasPreDef,
	}, nil
}

// hasDefineBeforeInclude reports whether any #define, #undef, or local user header
// #include "..." appears BEFORE a subsequent #include directive across the concatenated
// .ino tabs. Standard Arduino pin/constant macros placed AFTER all #include lines
// (e.g. `#include <Wire.h>\n#define ONE_WIRE_BUS 4`) cannot affect included headers and
// therefore safely unlock precompiled header (-include *.h.gch) acceleration.
func hasDefineBeforeInclude(src string, userFiles map[string]string) bool {
	cleaned := stripCComments(src)
	seenDef := false
	for _, line := range strings.Split(cleaned, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || !strings.HasPrefix(trim, "#") {
			continue
		}
		if firstDefineRe.MatchString(trim) {
			seenDef = true
			continue
		}
		if m := firstIncludeRe.FindStringSubmatch(trim); len(m) == 3 {
			if seenDef {
				return true
			}
			// A local user header (e.g. #include "config.h") may itself contain #define
			// macros that modify subsequent system/library headers.
			if m[1] == `"` {
				if _, isLocal := userFiles[strings.TrimSpace(m[2])]; isLocal {
					seenDef = true
				}
			}
		}
	}
	return false
}

func extractFunctionsWithCTags(ctx context.Context, ctagsBin, combinedSrc, tmpDir string) ([]ctagsFunc, error) {
	if tmpDir == "" {
		tmpDir = os.TempDir()
	}
	tmpPath := filepath.Join(tmpDir, fmt.Sprintf(".acbe_ctags_%s.cpp", randomHex(6)))
	if err := os.WriteFile(tmpPath, []byte(combinedSrc), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(tmpPath)

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, ctagsBin,
		"-u",
		"--language-force=c++",
		"-f", "-",
		"--c++-kinds=fp",
		"--fields=KSTtzns",
		tmpPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	lines := strings.Split(combinedSrc, "\n")
	var result []ctagsFunc
	for _, row := range strings.Split(string(out), "\n") {
		row = strings.TrimSpace(row)
		if row == "" || strings.HasPrefix(row, "!") {
			continue
		}
		// Standard ctags format: name \t file \t /pattern/;" \t fields...
		idx := strings.Index(row, ";\"\t")
		if idx < 0 {
			continue
		}
		head := row[:idx]
		tail := row[idx+3:]
		headParts := strings.SplitN(head, "\t", 3)
		if len(headParts) < 2 {
			continue
		}
		name := headParts[0]
		fields := strings.Split(tail, "\t")
		var kind, sig, retType string
		lineNum := 0
		scoped := false
		for _, f := range fields {
			switch {
			case strings.HasPrefix(f, "kind:"):
				kind = f[5:]
			case strings.HasPrefix(f, "line:"):
				lineNum, _ = strconv.Atoi(f[5:])
			case strings.HasPrefix(f, "signature:"):
				sig = f[10:]
			case strings.HasPrefix(f, "returntype:"):
				retType = strings.TrimSpace(f[11:])
			case strings.HasPrefix(f, "class:"),
				strings.HasPrefix(f, "struct:"),
				strings.HasPrefix(f, "namespace:"),
				strings.HasPrefix(f, "union:"),
				strings.HasPrefix(f, "enum:"):
				scoped = true
			}
		}
		if scoped || (kind != "function" && kind != "prototype") || lineNum <= 0 || sig == "" {
			continue
		}
		if strings.Contains(name, "::") || strings.HasPrefix(name, "operator") {
			continue
		}
		isStatic := false
		if lineNum >= 1 && lineNum <= len(lines) {
			rawLine := strings.TrimSpace(lines[lineNum-1])
			if strings.HasPrefix(rawLine, "static ") || strings.Contains(rawLine, " static ") {
				isStatic = true
			}
			// Skip template functions (previous non-empty line or current line starts with template)
			if strings.HasPrefix(rawLine, "template") || isPrecededByTemplate(lines, lineNum-1) {
				continue
			}
		}
		result = append(result, ctagsFunc{
			Name:       name,
			Line:       lineNum,
			ReturnType: retType,
			Signature:  sig,
			IsStatic:   isStatic,
			IsProto:    kind == "prototype",
		})
	}
	return result, nil
}

func isPrecededByTemplate(lines []string, idx int) bool {
	for i := idx - 1; i >= 0 && i >= idx-3; i-- {
		trim := strings.TrimSpace(lines[i])
		if trim == "" || strings.HasPrefix(trim, "//") {
			continue
		}
		return strings.HasPrefix(trim, "template")
	}
	return false
}

// extractFunctionsFallback provides a lightweight regex extractor when ctags is unavailable (e.g. unit tests).
func extractFunctionsFallback(combinedSrc string) []ctagsFunc {
	cleaned := stripCComments(combinedSrc)
	lines := strings.Split(cleaned, "\n")
	var out []ctagsFunc
	braceDepth := 0
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if braceDepth == 0 && !strings.HasPrefix(trim, "#") && !strings.HasPrefix(trim, "template") {
			if m := funcFallbackRe.FindStringSubmatch(line); len(m) == 5 {
				name := m[3]
				if name != "if" && name != "for" && name != "while" && name != "switch" && name != "catch" &&
					!isPrecededByTemplate(lines, i) {
					ret := strings.TrimSpace(m[2])
					if ret != "" && !strings.HasPrefix(ret, "return") && !strings.HasPrefix(ret, "else") {
						out = append(out, ctagsFunc{
							Name:       name,
							Line:       i + 1,
							ReturnType: ret,
							Signature:  m[4],
							IsStatic:   m[1] == "static",
						})
					}
				}
			}
		}
		for j := 0; j < len(line); j++ {
			if line[j] == '{' {
				braceDepth++
			} else if line[j] == '}' && braceDepth > 0 {
				braceDepth--
			}
		}
	}
	return out
}

func injectPrototypes(combinedSrc string, funcs []ctagsFunc, hasArduinoH bool) (string, int) {
	lines := strings.Split(combinedSrc, "\n")

	existingProtos := make(map[string]bool)
	earliestFuncLine := 0
	for _, fn := range funcs {
		if fn.IsProto {
			existingProtos[fn.Name] = true
			continue
		}
		if earliestFuncLine == 0 || fn.Line < earliestFuncLine {
			earliestFuncLine = fn.Line
		}
	}

	// Build prototypes for all top-level non-setup/non-loop functions that aren't already declared.
	var protoDecls []string
	for _, fn := range funcs {
		if fn.IsProto || fn.Name == "setup" || fn.Name == "loop" || fn.Name == "main" {
			continue
		}
		if existingProtos[fn.Name] || fn.ReturnType == "" {
			continue
		}
		// Never emit prototype for a function defined inside a #if/#ifdef block (might reference inactive types).
		if isInsidePreprocessorBlock(lines, fn.Line-1) {
			continue
		}
		sig := fn.Signature
		if strings.Contains(sig, "=") {
			// Default arguments must live on the prototype and be stripped from the definition line;
			// only strip if the single definition line contains the full parameter list.
			if fn.Line >= 1 && fn.Line <= len(lines) {
				stripped, ok := stripDefaultArgsFromDefLine(lines[fn.Line-1])
				if !ok {
					continue
				}
				lines[fn.Line-1] = stripped
			} else {
				continue
			}
		}
		prefix := ""
		if fn.IsStatic && !strings.HasPrefix(fn.ReturnType, "static ") {
			prefix = "static "
		}
		protoDecls = append(protoDecls, fmt.Sprintf("%s%s %s%s;", prefix, fn.ReturnType, fn.Name, sig))
	}

	var out strings.Builder
	if !hasArduinoH {
		out.WriteString("#include <Arduino.h>\n")
	}
	if len(protoDecls) == 0 || earliestFuncLine <= 0 || earliestFuncLine > len(lines) {
		out.WriteString(strings.Join(lines, "\n"))
		return out.String(), 0
	}

	insertIdx := earliestFuncLine - 1
	// Track active #line filename/line number up to insertIdx so we restore accurate line numbers!
	curFile := "sketch.ino"
	curLine := 1
	for i := 0; i < insertIdx; i++ {
		out.WriteString(lines[i])
		out.WriteByte('\n')
		if m := lineDirRe.FindStringSubmatch(lines[i]); len(m) == 3 {
			curLine, _ = strconv.Atoi(m[1])
			curFile = m[2]
		} else {
			curLine++
		}
	}
	for _, p := range protoDecls {
		out.WriteString(p)
		out.WriteByte('\n')
	}
	fmt.Fprintf(&out, "#line %d \"%s\"\n", curLine, curFile)
	out.WriteString(strings.Join(lines[insertIdx:], "\n"))
	return out.String(), len(protoDecls)
}

func isInsidePreprocessorBlock(lines []string, targetIdx int) bool {
	depth := 0
	for i := 0; i < targetIdx && i < len(lines); i++ {
		m := ppDirectiveRe.FindStringSubmatch(lines[i])
		if len(m) != 3 {
			continue
		}
		switch m[1] {
		case "if", "ifdef", "ifndef":
			depth++
		case "endif":
			if depth > 0 {
				depth--
			}
		}
	}
	return depth > 0
}

// stripDefaultArgsFromDefLine removes "= <expr>" default parameter initializers from a single-line
// C++ function definition header so the prototype can carry the default arguments without GCC error.
func stripDefaultArgsFromDefLine(line string) (string, bool) {
	openIdx := strings.IndexByte(line, '(')
	if openIdx < 0 {
		return line, false
	}
	depth := 0
	closeIdx := -1
	inStr := byte(0)
	for i := openIdx; i < len(line); i++ {
		c := line[i]
		if inStr != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			continue
		}
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				closeIdx = i
				break
			}
		}
	}
	if closeIdx < 0 {
		return line, false
	}

	params := line[openIdx+1 : closeIdx]
	var cleaned strings.Builder
	cleaned.WriteString(line[:openIdx+1])
	inDefault := false
	nested := 0
	inStr = 0
	for i := 0; i < len(params); i++ {
		c := params[i]
		if inStr != 0 {
			if !inDefault {
				cleaned.WriteByte(c)
			}
			if c == '\\' && i+1 < len(params) {
				i++
				if !inDefault {
					cleaned.WriteByte(params[i])
				}
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			if !inDefault {
				cleaned.WriteByte(c)
			}
			continue
		}
		if c == '(' || c == '[' || c == '{' || c == '<' {
			nested++
		} else if (c == ')' || c == ']' || c == '}' || c == '>') && nested > 0 {
			nested--
		}
		if nested == 0 && !inDefault && c == '=' {
			inDefault = true
			// Trim trailing spaces before '='
			cur := cleaned.String()
			trimmed := strings.TrimRight(cur, " \t")
			cleaned.Reset()
			cleaned.WriteString(trimmed)
			continue
		}
		if nested == 0 && inDefault && c == ',' {
			inDefault = false
			cleaned.WriteByte(',')
			continue
		}
		if !inDefault {
			cleaned.WriteByte(c)
		}
	}
	cleaned.WriteString(line[closeIdx:])
	return cleaned.String(), true
}
