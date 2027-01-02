package bom

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// CollectorOptions controls fail-closed BoM collection behavior.
type CollectorOptions struct {
	EnableAVR32U4          bool // include optional Leonardo and Micro in AVR pool audits
	EnableModels           bool // include independently provisioned board-specific profiles
	Batch                  *AuditBatch
	BaseDir                string
	RequirePrecompiledCore bool // if true, missing precompiled core.a is a hard error
	SkipVersionExec        bool // for cross-platform unit tests with fake non-executable binaries
}

var libraryRelevantExts = map[string]bool{
	".h":   true,
	".hpp": true,
	".hh":  true,
	".hxx": true,
	".c":   true,
	".cpp": true,
	".cc":  true,
	".cxx": true,
	".s":   true,
	".inc": true,
	".tpp": true,
	".inl": true,
	".a":   true,
}

var coreSourceExts = map[string]bool{
	".h":   true,
	".hpp": true,
	".c":   true,
	".cpp": true,
	".s":   true,
	".inc": true,
}

func normalizeEnvSlices(m *EnvironmentManifest) EnvironmentManifest {
	cp := *m
	cp.EnvironmentDigest = ""
	if cp.LibraryExcludedDirs == nil {
		cp.LibraryExcludedDirs = []string{}
	}
	if cp.PlatformConfigs == nil {
		cp.PlatformConfigs = []FileEntry{}
	}
	if cp.CoreSources == nil {
		cp.CoreSources = []FileEntry{}
	}
	if cp.Variants == nil {
		cp.Variants = []FileEntry{}
	}
	if cp.SDKFlags == nil {
		cp.SDKFlags = []FileEntry{}
	}
	if cp.LinkerScripts == nil {
		cp.LinkerScripts = []FileEntry{}
	}
	if cp.SDKArchives == nil {
		cp.SDKArchives = []FileEntry{}
	}
	if cp.ToolScripts == nil {
		cp.ToolScripts = []FileEntry{}
	}
	if cp.Libraries == nil {
		cp.Libraries = []LibraryEntry{}
	} else {
		libs := make([]LibraryEntry, len(cp.Libraries))
		for i, l := range cp.Libraries {
			if l.Files == nil {
				l.Files = []FileEntry{}
			}
			libs[i] = l
		}
		cp.Libraries = libs
	}
	if cp.PrecompiledCores == nil {
		cp.PrecompiledCores = []FileEntry{}
	}
	if cp.PrecompiledHeaders == nil {
		cp.PrecompiledHeaders = []FileEntry{}
	}
	if cp.Bootloaders == nil {
		cp.Bootloaders = []FileEntry{}
	}
	return cp
}

// An unindented JSON encoder emits no literal newline except the terminator.
// Omit it so we hash exactly json.Marshal's bytes without a second large buffer.
type canonicalJSONWriter struct{ dst io.Writer }

func (w canonicalJSONWriter) Write(p []byte) (int, error) {
	n := len(p)
	if n != 0 && p[n-1] == '\n' {
		p = p[:n-1]
	}
	if _, err := w.dst.Write(p); err != nil {
		return 0, err
	}
	return n, nil
}

// ComputeEnvironmentDigest computes the canonical SHA-256 environment digest
// over all audited fields of an EnvironmentManifest.
func ComputeEnvironmentDigest(m *EnvironmentManifest) (string, error) {
	if m == nil {
		return "", errors.New("bom: nil EnvironmentManifest")
	}
	if m.SchemaVersion != SchemaVersion {
		return "", fmt.Errorf("bom: unsupported schema_version %d", m.SchemaVersion)
	}
	cp := normalizeEnvSlices(m)
	h := sha256.New()
	if err := json.NewEncoder(canonicalJSONWriter{h}).Encode(&cp); err != nil {
		return "", fmt.Errorf("bom: marshal environment manifest: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func VerifyEnvironmentManifestDigest(m *EnvironmentManifest) error {
	digest, err := ComputeEnvironmentDigest(m)
	if err != nil {
		return err
	}
	if digest != m.EnvironmentDigest {
		return fmt.Errorf("bom: environment manifest digest changed: got %s, want %s", digest, m.EnvironmentDigest)
	}
	return nil
}

func VerifyEnvironmentFiles(baseDir string, m *EnvironmentManifest) error {
	if m == nil {
		return errors.New("bom: nil EnvironmentManifest")
	}
	if strings.TrimSpace(baseDir) == "" {
		return errors.New("bom: BaseDir is required to verify environment files")
	}
	baseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return fmt.Errorf("bom: resolve BaseDir: %w", err)
	}
	if err := VerifyEnvironmentManifestDigest(m); err != nil {
		return err
	}
	verifyFile := func(fe FileEntry) error {
		if strings.TrimSpace(fe.Path) == "" {
			return errors.New("bom: environment manifest contains an empty file path")
		}
		rel := filepath.Clean(filepath.FromSlash(fe.Path))
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("bom: environment manifest path escapes BaseDir: %q", fe.Path)
		}
		actual, err := hashFileStrict(baseDir, filepath.Join(baseDir, rel), fe.Role, false)
		if err != nil {
			return fmt.Errorf("bom: verify %s: %w", fe.Path, err)
		}
		if actual.Size != fe.Size || !strings.EqualFold(actual.SHA256, fe.SHA256) {
			return fmt.Errorf("bom: environment file changed: %s", fe.Path)
		}
		return nil
	}
	verifyTool := func(tool ToolEntry) error {
		if strings.TrimSpace(tool.Path) == "" {
			return errors.New("bom: environment manifest contains an empty tool path")
		}
		return verifyFile(FileEntry{Path: tool.Path, Size: tool.Size, SHA256: tool.SHA256, Role: "tool_binary"})
	}
	for _, tool := range []ToolEntry{m.ArduinoCLI, m.Compiler, m.Linker} {
		if err := verifyTool(tool); err != nil {
			return err
		}
	}
	for _, tool := range []*ToolEntry{m.Esptool, m.Objcopy} {
		if tool != nil {
			if err := verifyTool(*tool); err != nil {
				return err
			}
		}
	}
	for _, files := range [][]FileEntry{m.PlatformConfigs, m.CoreSources, m.Variants, m.SDKFlags, m.LinkerScripts, m.SDKArchives, m.ToolScripts, m.PrecompiledCores, m.PrecompiledHeaders, m.Bootloaders, m.FastPathAssets} {
		for _, fe := range files {
			if err := verifyFile(fe); err != nil {
				return err
			}
		}
	}
	for _, lib := range m.Libraries {
		for _, fe := range lib.Files {
			if err := verifyFile(fe); err != nil {
				return err
			}
		}
	}
	return nil
}

type envFileSnapshot struct {
	RelPath   string
	Role      string
	Size      int64
	ModTimeNS int64
	SHA256    string
}

type envDirSnapshot struct {
	RelPath   string
	Exists    bool
	ModTimeNS int64
}

// EnvironmentSnapshot records startup filesystem state for every audited file and directory
// covered by an EnvironmentManifest so workers can detect on-disk toolchain drift in O(stat)
// before accepting cached artifacts or starting a compilation.
type EnvironmentSnapshot struct {
	BaseDir           string
	EnvironmentDigest string
	Files             []envFileSnapshot
	Dirs              []envDirSnapshot
}

func collectAuditedManifestFiles(m *EnvironmentManifest) ([]FileEntry, error) {
	if m == nil {
		return nil, errors.New("bom: nil EnvironmentManifest")
	}
	var out []FileEntry
	addTool := func(tool ToolEntry) error {
		if strings.TrimSpace(tool.Path) == "" {
			return errors.New("bom: environment manifest contains an empty tool path")
		}
		out = append(out, FileEntry{Path: tool.Path, Size: tool.Size, SHA256: tool.SHA256, Role: "tool_binary"})
		return nil
	}
	for _, tool := range []ToolEntry{m.ArduinoCLI, m.Compiler, m.Linker} {
		if err := addTool(tool); err != nil {
			return nil, err
		}
	}
	for _, tool := range []*ToolEntry{m.Esptool, m.Objcopy} {
		if tool != nil {
			if err := addTool(*tool); err != nil {
				return nil, err
			}
		}
	}
	for _, files := range [][]FileEntry{
		m.PlatformConfigs, m.CoreSources, m.Variants, m.SDKFlags, m.LinkerScripts,
		m.SDKArchives, m.ToolScripts, m.PrecompiledCores, m.PrecompiledHeaders,
		m.Bootloaders, m.FastPathAssets,
	} {
		out = append(out, files...)
	}
	for _, lib := range m.Libraries {
		out = append(out, lib.Files...)
	}
	return out, nil
}

// CaptureEnvironmentSnapshot captures a fail-closed filesystem snapshot of all audited files
// and parent/root directories for an already-collected EnvironmentManifest.
func CaptureEnvironmentSnapshot(baseDir string, m *EnvironmentManifest) (*EnvironmentSnapshot, error) {
	if m == nil {
		return nil, errors.New("bom: nil EnvironmentManifest")
	}
	if strings.TrimSpace(baseDir) == "" {
		return nil, errors.New("bom: BaseDir is required to capture environment snapshot")
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("bom: resolve BaseDir: %w", err)
	}
	if err := VerifyEnvironmentManifestDigest(m); err != nil {
		return nil, err
	}
	auditedFiles, err := collectAuditedManifestFiles(m)
	if err != nil {
		return nil, err
	}

	dirSet := make(map[string]struct{}, 64)
	snapFiles := make([]envFileSnapshot, 0, len(auditedFiles))
	for _, fe := range auditedFiles {
		if strings.TrimSpace(fe.Path) == "" {
			return nil, errors.New("bom: environment manifest contains an empty file path")
		}
		rel := filepath.Clean(filepath.FromSlash(fe.Path))
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return nil, fmt.Errorf("bom: environment manifest path escapes BaseDir: %q", fe.Path)
		}
		full := filepath.Join(absBase, rel)
		fi, statErr := os.Stat(full)
		if statErr != nil {
			return nil, fmt.Errorf("bom: stat audited file %s: %w", fe.Path, statErr)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("bom: audited file %s is not a regular file", fe.Path)
		}
		if fi.Size() != fe.Size {
			return nil, fmt.Errorf("bom: audited file size mismatch %s: got %d want %d", fe.Path, fi.Size(), fe.Size)
		}
		snapFiles = append(snapFiles, envFileSnapshot{
			RelPath:   filepath.ToSlash(rel),
			Role:      fe.Role,
			Size:      fe.Size,
			ModTimeNS: fi.ModTime().UnixNano(),
			SHA256:    fe.SHA256,
		})
		parent := filepath.ToSlash(filepath.Dir(rel))
		if parent != "." && parent != "" {
			dirSet[parent] = struct{}{}
		}
	}

	// Always watch root directories where newly added libraries, cores, bootloaders,
	// or fast-path assets could alter compilation without modifying an existing file.
	watchRoots := []string{
		"user/libraries",
		"precompiled-cores/cores",
		"precompiled-cores/bootloaders",
	}
	if spec, ok := boards.Lookup(m.BaseFQBN); ok && spec.Chip != "" {
		watchRoots = append(watchRoots, "precompiled-cores/fastpath/"+spec.ProfileKey())
	}
	for _, wr := range watchRoots {
		dirSet[wr] = struct{}{}
	}

	sortedDirs := make([]string, 0, len(dirSet))
	for d := range dirSet {
		sortedDirs = append(sortedDirs, d)
	}
	sort.Strings(sortedDirs)

	snapDirs := make([]envDirSnapshot, 0, len(sortedDirs))
	for _, d := range sortedDirs {
		full := filepath.Join(absBase, filepath.FromSlash(d))
		fi, statErr := os.Stat(full)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				snapDirs = append(snapDirs, envDirSnapshot{RelPath: d, Exists: false})
				continue
			}
			return nil, fmt.Errorf("bom: stat audited directory %s: %w", d, statErr)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("bom: audited path %s is not a directory", d)
		}
		snapDirs = append(snapDirs, envDirSnapshot{
			RelPath:   d,
			Exists:    true,
			ModTimeNS: fi.ModTime().UnixNano(),
		})
	}

	return &EnvironmentSnapshot{
		BaseDir:           absBase,
		EnvironmentDigest: m.EnvironmentDigest,
		Files:             snapFiles,
		Dirs:              snapDirs,
	}, nil
}

// VerifyEnvironmentDrift verifies that neither the in-memory manifest nor any audited file
// or watched directory on disk has drifted since CaptureEnvironmentSnapshot.
// Mature unchanged files complete in O(stat); any directory change, size mismatch, mtime
// change, or recently modified file (<2s) triggers fail-closed content verification.
func VerifyEnvironmentDrift(snap *EnvironmentSnapshot, m *EnvironmentManifest) error {
	if snap == nil || m == nil {
		return errors.New("bom: nil EnvironmentSnapshot or EnvironmentManifest")
	}
	if err := VerifyEnvironmentManifestDigest(m); err != nil {
		return err
	}
	if snap.EnvironmentDigest != m.EnvironmentDigest {
		return fmt.Errorf("bom: environment snapshot digest mismatch: snap=%s manifest=%s", snap.EnvironmentDigest, m.EnvironmentDigest)
	}

	for _, d := range snap.Dirs {
		full := filepath.Join(snap.BaseDir, filepath.FromSlash(d.RelPath))
		fi, err := os.Stat(full)
		if !d.Exists {
			if err == nil {
				return fmt.Errorf("bom: watched directory appeared after audit: %s", d.RelPath)
			}
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("bom: stat watched directory %s: %w", d.RelPath, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("bom: audited directory unavailable (%s): %w", d.RelPath, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("bom: audited directory replaced by non-directory: %s", d.RelPath)
		}
		if fi.ModTime().UnixNano() != d.ModTimeNS {
			return fmt.Errorf("bom: audited directory modified after audit: %s", d.RelPath)
		}
	}

	now := time.Now()
	for _, f := range snap.Files {
		// CaptureEnvironmentSnapshot already cleaned and checked the relative path.
		full := snap.BaseDir + string(os.PathSeparator) + filepath.FromSlash(f.RelPath)
		regular, size, mtime, err := auditedFileStat(full)
		if err != nil {
			return fmt.Errorf("bom: audited file unavailable (%s): %w", f.RelPath, err)
		}
		if !regular {
			return fmt.Errorf("bom: audited file replaced by non-regular file: %s", f.RelPath)
		}
		if size != f.Size {
			return fmt.Errorf("bom: audited file size drifted (%s): got %d want %d", f.RelPath, size, f.Size)
		}
		mtimeChanged := mtime != f.ModTimeNS
		age := now.Sub(time.Unix(0, mtime))
		freshFile := age < 2*time.Second && age > -2*time.Second
		if mtimeChanged || freshFile {
			actual, herr := hashFileStrict(snap.BaseDir, full, f.Role, false)
			if herr != nil {
				return fmt.Errorf("bom: rehash drifted file %s: %w", f.RelPath, herr)
			}
			if actual.Size != f.Size || !strings.EqualFold(actual.SHA256, f.SHA256) {
				return fmt.Errorf("bom: audited file content drifted: %s", f.RelPath)
			}
		}
	}
	return nil
}

// ComputeSourceDigest deterministically hashes a slice of source FileEntry records.
func ComputeSourceDigest(sources []FileEntry) (string, error) {
	if len(sources) == 0 {
		return "", errors.New("bom: empty sources list")
	}
	ordered := make([]FileEntry, len(sources))
	copy(ordered, sources)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })

	h := sha256.New()
	for _, s := range ordered {
		if s.Path == "" || len(s.SHA256) != 64 || s.Size < 0 {
			return "", fmt.Errorf("bom: invalid source entry %+v", s)
		}
		fmt.Fprintf(h, "SRC:%s:%d:%s\n", s.Path, s.Size, s.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ComputeBuildHash deterministically combines schema version, canonical FQBN,
// environment digest, and source digest into the cacheable build identity.
func ComputeBuildHash(fullFQBN, envDigest, sourceDigest, linkPolicy string) (string, error) {
	return computeBuildHash(fullFQBN, envDigest, sourceDigest, linkPolicy, BuildSemanticVersion)
}

func computeBuildHash(fullFQBN, envDigest, sourceDigest, linkPolicy string, version int) (string, error) {
	if version < 0 || version > BuildSemanticVersion {
		return "", fmt.Errorf("bom: unsupported build semantics %d", version)
	}
	if strings.TrimSpace(fullFQBN) == "" || len(envDigest) != 64 || len(sourceDigest) != 64 {
		return "", errors.New("bom: incomplete inputs for BuildHash (fail-closed)")
	}
	bh := sha256.New()
	fmt.Fprintf(bh, "BOM_V%d\nFQBN:%s\nENV:%s\nSRC:%s\n",
		SchemaVersion, fullFQBN, envDigest, sourceDigest)
	if version != 0 {
		fmt.Fprintf(bh, "ENGINE:%d\n", version)
	}
	switch linkPolicy {
	case "": // Legacy v3 manifests and AVR retain their original digest.
	case "standard", "split-allowed":
		fmt.Fprintf(bh, "LINK:%s\n", linkPolicy)
	default:
		return "", fmt.Errorf("bom: unknown link policy %q", linkPolicy)
	}
	return hex.EncodeToString(bh.Sum(nil)), nil
}

// ExtractEnvironment reconstructs the embedded EnvironmentManifest from a BuildManifest
// so any persisted BuildManifest can be cryptographically re-verified end-to-end.
func (bm *BuildManifest) ExtractEnvironment() EnvironmentManifest {
	return EnvironmentManifest{
		SchemaVersion:       bm.SchemaVersion,
		BaseFQBN:            bm.BaseFQBN,
		ArchPool:            bm.ArchPool,
		CoreVersion:         bm.CoreVersion,
		ArduinoCLIVersion:   bm.ArduinoCLIVersion,
		LibraryAuditPolicy:  bm.LibraryAuditPolicy,
		LibraryExcludedDirs: bm.LibraryExcludedDirs,
		ArduinoCLI:          bm.ArduinoCLI,
		Compiler:            bm.Compiler,
		Linker:              bm.Linker,
		Esptool:             bm.Esptool,
		Objcopy:             bm.Objcopy,
		PlatformConfigs:     bm.PlatformConfigs,
		CoreSources:         bm.CoreSources,
		Variants:            bm.Variants,
		SDKFlags:            bm.SDKFlags,
		LinkerScripts:       bm.LinkerScripts,
		SDKArchives:         bm.SDKArchives,
		ToolScripts:         bm.ToolScripts,
		Libraries:           bm.Libraries,
		PrecompiledCores:    bm.PrecompiledCores,
		PrecompiledHeaders:  bm.PrecompiledHeaders,
		Bootloaders:         bm.Bootloaders,
		FastPathAssets:      bm.FastPathAssets,
		EnvironmentDigest:   bm.EnvironmentDigest,
	}
}

// CollectEnvironment builds a strict fail-closed BoM v3 EnvironmentManifest for spec.
// Any missing required file, unreadable file, broken symlink, or empty required
// category returns an error and NEVER produces a partial EnvironmentDigest.
func CollectEnvironment(opts CollectorOptions, spec boards.Spec) (*EnvironmentManifest, error) {
	if strings.TrimSpace(opts.BaseDir) == "" {
		return nil, errors.New("bom: BaseDir is required")
	}
	baseDir, err := filepath.Abs(opts.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("bom: resolve BaseDir: %w", err)
	}

	m := &EnvironmentManifest{
		SchemaVersion:       SchemaVersion,
		BaseFQBN:            spec.BaseFQBN,
		ArchPool:            spec.ArchPool,
		LibraryAuditPolicy:  LibraryAuditPolicy,
		LibraryExcludedDirs: append([]string(nil), DefaultLibraryExcludedDirs...),
		PlatformConfigs:     []FileEntry{},
		CoreSources:         []FileEntry{},
		Variants:            []FileEntry{},
		SDKFlags:            []FileEntry{},
		LinkerScripts:       []FileEntry{},
		SDKArchives:         []FileEntry{},
		ToolScripts:         []FileEntry{},
		Libraries:           []LibraryEntry{},
		PrecompiledCores:    []FileEntry{},
		PrecompiledHeaders:  []FileEntry{},
		Bootloaders:         []FileEntry{},
	}

	// 1. arduino-cli executable (REQUIRED)
	cliPath := filepath.Join(baseDir, "bin", "arduino-cli")
	cliTool, err := opts.Batch.inspectToolStrict(baseDir, "arduino-cli", cliPath, []string{"version"}, opts.SkipVersionExec)
	if err != nil {
		return nil, fmt.Errorf("bom: arduino-cli: %w", err)
	}
	m.ArduinoCLI = cliTool
	m.ArduinoCLIVersion = parseCLIVersion(cliTool.Version)

	// 2. Platform version directory (REQUIRED)
	platVer, platVerDir, err := resolveSingleVersionDir(filepath.Join(baseDir, spec.PlatSubdir))
	if err != nil {
		return nil, fmt.Errorf("bom: platform dir (%s): %w", spec.PlatSubdir, err)
	}
	m.CoreVersion = platVer
	if p, ok := boards.ExtendedPlatform(spec.BaseFQBN); ok && p.Core != platVer {
		return nil, fmt.Errorf("bom: expected %s core %s, found %s", p.Name, p.Core, platVer)
	}
	if spec.ArchPool == boards.PoolSTM32 && platVer != boards.STM32Core {
		return nil, fmt.Errorf("bom: expected STM32 core %s, found %s", boards.STM32Core, platVer)
	}

	// 2a. Platform configs
	for _, reqCfg := range []string{"boards.txt", "platform.txt"} {
		fe, err := opts.Batch.hashFileStrict(baseDir, filepath.Join(platVerDir, reqCfg), "platform_config", true)
		if err != nil {
			return nil, fmt.Errorf("bom: required platform config %s: %w", reqCfg, err)
		}
		m.PlatformConfigs = append(m.PlatformConfigs, fe)
	}
	for _, optCfg := range []string{"platform.local.txt", "programmers.txt"} {
		p := filepath.Join(platVerDir, optCfg)
		if exists, statErr := fileExistsStrict(p); statErr != nil {
			return nil, fmt.Errorf("bom: stat optional platform config %s: %w", optCfg, statErr)
		} else if exists {
			fe, err := opts.Batch.hashFileStrict(baseDir, p, "platform_config", false)
			if err != nil {
				return nil, fmt.Errorf("bom: optional platform config %s: %w", optCfg, err)
			}
			m.PlatformConfigs = append(m.PlatformConfigs, fe)
		}
	}

	// 2b. Core source files & Precompiled Headers (.gch)
	coreSubName := "esp32"
	if !spec.ArchPool.IsESP32() {
		coreSubName = "arduino"
	}
	if strings.HasPrefix(spec.BaseFQBN, "esp8266:") {
		coreSubName = "esp8266"
	}
	coreDir := filepath.Join(platVerDir, "cores", coreSubName)
	coreFiles, err := opts.Batch.walkAndHashStrict(baseDir, coreDir, "core_source", func(rel string, d fs.DirEntry) bool {
		if strings.Contains(filepath.ToSlash(rel), ".gch/") || strings.HasSuffix(rel, ".gch") {
			return false
		}
		return spec.ArchPool == boards.PoolExtended || coreSourceExts[strings.ToLower(filepath.Ext(d.Name()))]
	})
	if err != nil {
		return nil, fmt.Errorf("bom: core sources (%s): %w", coreDir, err)
	}
	if len(coreFiles) == 0 {
		return nil, fmt.Errorf("bom: no core source files found in %s", coreDir)
	}
	m.CoreSources = coreFiles

	pchDir := filepath.Join(coreDir, "Arduino.h.gch")
	if exists, statErr := dirExistsStrict(pchDir); statErr != nil {
		return nil, fmt.Errorf("bom: stat PCH dir: %w", statErr)
	} else if exists {
		pchs, err := opts.Batch.walkAndHashStrict(baseDir, pchDir, "precompiled_header", func(_ string, d fs.DirEntry) bool {
			return strings.HasSuffix(strings.ToLower(d.Name()), ".gch")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: hash PCH dir: %w", err)
		}
		m.PrecompiledHeaders = pchs
	}

	// 2c. Variants directory (REQUIRED non-empty)
	variantDir := filepath.Join(platVerDir, "variants", spec.VariantName)
	variantFiles, err := opts.Batch.walkAndHashStrict(baseDir, variantDir, "variant", func(_ string, d fs.DirEntry) bool {
		return !strings.HasSuffix(d.Name(), ".bak")
	})
	if err != nil {
		return nil, fmt.Errorf("bom: variants (%s): %w", variantDir, err)
	}
	if len(variantFiles) == 0 {
		return nil, fmt.Errorf("bom: variants directory %s is empty", variantDir)
	}
	m.Variants = variantFiles

	// 3. Compiler & Linker binaries (REQUIRED)
	_, compVerDir, err := resolveSingleVersionDir(filepath.Join(baseDir, spec.CompilerSubdir))
	if err != nil {
		return nil, fmt.Errorf("bom: compiler dir (%s): %w", spec.CompilerSubdir, err)
	}
	compBin := filepath.Join(compVerDir, "bin", spec.CompilerBinName)
	m.Compiler, err = opts.Batch.inspectToolStrict(baseDir, spec.CompilerBinName, compBin, []string{"--version"}, opts.SkipVersionExec)
	if err != nil {
		return nil, fmt.Errorf("bom: compiler binary: %w", err)
	}
	ldBin := filepath.Join(compVerDir, "bin", spec.LinkerBinName)
	m.Linker, err = opts.Batch.inspectToolStrict(baseDir, spec.LinkerBinName, ldBin, []string{"--version"}, opts.SkipVersionExec)
	if err != nil {
		return nil, fmt.Errorf("bom: linker binary: %w", err)
	}

	// 4. Architecture-specific SDK, linker scripts, esptool / objcopy, bootloaders, and tool scripts
	if !spec.ArchPool.IsESP32() {
		objBin := filepath.Join(compVerDir, "bin", spec.ObjcopyBinName)
		objTool, err := opts.Batch.inspectToolStrict(baseDir, spec.ObjcopyBinName, objBin, []string{"--version"}, opts.SkipVersionExec)
		if err != nil {
			return nil, fmt.Errorf("bom: %s binary: %w", spec.ObjcopyBinName, err)
		}
		m.Objcopy = &objTool
		if coreSubName == "esp8266" {
			// Includes eboot, SDK archives, linker scripts and Python build hooks.
			files, err := opts.Batch.walkAndHashStrict(baseDir, filepath.Join(platVerDir, "tools"), "sdk_flag", func(_ string, d fs.DirEntry) bool {
				return !strings.HasSuffix(d.Name(), ".pyc")
			})
			if err != nil || len(files) == 0 {
				return nil, fmt.Errorf("bom: ESP8266 SDK missing or unreadable: %v", err)
			}
			m.SDKFlags = append(m.SDKFlags, files...)
			python, err := opts.Batch.hashFileStrict(baseDir, filepath.Join(baseDir, "data/packages/esp8266/tools/python3/3.7.2-post1/python3"), "tool_script", true)
			if err != nil {
				return nil, err
			}
			m.ToolScripts = append(m.ToolScripts, python)
		}
		if spec.BaseFQBN == boards.Pico {
			tool, err := opts.Batch.hashFileStrict(baseDir, filepath.Join(baseDir, "data/packages/arduino/tools/rp2040tools/1.0.6/elf2uf2"), "tool_script", true)
			if err != nil {
				return nil, err
			}
			m.ToolScripts = append(m.ToolScripts, tool)
		}
		if spec.ArchPool == boards.PoolSTM32 {
			// STM32duino compiles HAL, CMSIS and startup code outside cores/arduino.
			tools := filepath.Join(baseDir, "data/packages/STMicroelectronics/tools")
			for _, dir := range []string{
				filepath.Join(platVerDir, "system/STM32F1xx"),
				filepath.Join(platVerDir, "system/Drivers/STM32F1xx_HAL_Driver"),
				filepath.Join(platVerDir, "system/Drivers/CMSIS/Device/ST/STM32F1xx"),
				filepath.Join(platVerDir, "system/Middlewares/ST/STM32_USB_Device_Library/Core"),
				filepath.Join(platVerDir, "system/extras"),
				filepath.Join(tools, "CMSIS/6.2.0/CMSIS/Core/Include"),
				filepath.Join(tools, "CMSIS_DSP/1.16.2/Include"),
				filepath.Join(tools, "CMSIS_DSP/1.16.2/PrivateInclude"),
			} {
				files, err := opts.Batch.walkAndHashStrict(baseDir, dir, "sdk_flag", func(string, fs.DirEntry) bool { return true })
				if err != nil {
					return nil, fmt.Errorf("bom: STM32 SDK %s: %w", dir, err)
				}
				if len(files) == 0 {
					return nil, fmt.Errorf("bom: empty STM32 SDK directory %s", dir)
				}
				m.SDKFlags = append(m.SDKFlags, files...)
			}
		}
	} else {
		_, sdkVerDir, err := resolveSingleVersionDir(filepath.Join(baseDir, spec.SDKSubdir))
		if err != nil {
			return nil, fmt.Errorf("bom: sdk dir (%s): %w", spec.SDKSubdir, err)
		}

		sdkCfg, err := opts.Batch.hashFileStrict(baseDir, filepath.Join(sdkVerDir, "sdkconfig"), "sdk_flag", true)
		if err != nil {
			return nil, fmt.Errorf("bom: sdkconfig: %w", err)
		}
		flagFiles, err := opts.Batch.walkAndHashStrict(baseDir, filepath.Join(sdkVerDir, "flags"), "sdk_flag", func(_ string, d fs.DirEntry) bool {
			name := d.Name()
			return !strings.HasSuffix(name, ".orig") && !strings.Contains(name, ".bak")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: sdk flags: %w", err)
		}
		if len(flagFiles) == 0 {
			return nil, fmt.Errorf("bom: no SDK flag files in %s/flags", sdkVerDir)
		}
		m.SDKFlags = append([]FileEntry{sdkCfg}, flagFiles...)

		ldFiles, err := opts.Batch.walkAndHashStrict(baseDir, filepath.Join(sdkVerDir, "ld"), "linker_script", func(_ string, d fs.DirEntry) bool {
			return strings.HasSuffix(strings.ToLower(d.Name()), ".ld")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: linker scripts: %w", err)
		}
		if len(ldFiles) == 0 {
			return nil, fmt.Errorf("bom: no .ld linker scripts found in %s/ld", sdkVerDir)
		}
		m.LinkerScripts = ldFiles

		sdkLibs, err := opts.Batch.walkAndHashStrict(baseDir, filepath.Join(sdkVerDir, "lib"), "sdk_archive", func(_ string, d fs.DirEntry) bool {
			return strings.HasSuffix(strings.ToLower(d.Name()), ".a")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: sdk archives: %w", err)
		}
		if len(sdkLibs) == 0 {
			return nil, fmt.Errorf("bom: no SDK .a archives found in %s/lib", sdkVerDir)
		}
		m.SDKArchives = sdkLibs

		_, espVerDir, err := resolveSingleVersionDir(filepath.Join(baseDir, spec.EsptoolSubdir))
		if err != nil {
			return nil, fmt.Errorf("bom: esptool dir: %w", err)
		}
		esptoolBin := filepath.Join(espVerDir, spec.EsptoolBinName)
		et, err := opts.Batch.inspectToolStrict(baseDir, spec.EsptoolBinName, esptoolBin, []string{"version"}, opts.SkipVersionExec)
		if err != nil {
			return nil, fmt.Errorf("bom: esptool binary: %w", err)
		}
		m.Esptool = &et

		reqTools := []string{
			filepath.Join(platVerDir, "tools", "gen_esp32part.py"),
			filepath.Join(platVerDir, "tools", "partitions", "boot_app0.bin"),
		}
		for _, tp := range reqTools {
			fe, err := opts.Batch.hashFileStrict(baseDir, tp, "tool_script", true)
			if err != nil {
				return nil, fmt.Errorf("bom: required tool script %s: %w", tp, err)
			}
			m.ToolScripts = append(m.ToolScripts, fe)
		}
		// configure_link_libs.sh ships in esp32 4.x+ (absent in 3.x such as 3.3.13);
		// audit it strictly whenever present so 4.x manifests remain bit-for-bit identical.
		cfgLinkLibs := filepath.Join(platVerDir, "tools", "configure_link_libs.sh")
		if exists, statErr := fileExistsStrict(cfgLinkLibs); statErr != nil {
			return nil, fmt.Errorf("bom: stat configure_link_libs.sh: %w", statErr)
		} else if exists {
			fe, err := opts.Batch.hashFileStrict(baseDir, cfgLinkLibs, "tool_script", true)
			if err != nil {
				return nil, fmt.Errorf("bom: configure_link_libs.sh: %w", err)
			}
			m.ToolScripts = append(m.ToolScripts, fe)
		}
		partCSVs, err := opts.Batch.walkAndHashStrict(baseDir, filepath.Join(platVerDir, "tools", "partitions"), "partition_table", func(_ string, d fs.DirEntry) bool {
			return strings.HasSuffix(strings.ToLower(d.Name()), ".csv")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: partition csvs: %w", err)
		}
		if len(partCSVs) == 0 {
			return nil, fmt.Errorf("bom: no partition .csv files found")
		}
		m.ToolScripts = append(m.ToolScripts, partCSVs...)

		cachedBLScript := filepath.Join(baseDir, "bin", "cached-bootloader.sh")
		if exists, statErr := fileExistsStrict(cachedBLScript); statErr != nil {
			return nil, fmt.Errorf("bom: stat cached-bootloader.sh: %w", statErr)
		} else if exists {
			fe, err := opts.Batch.hashFileStrict(baseDir, cachedBLScript, "tool_script", true)
			if err != nil {
				return nil, fmt.Errorf("bom: cached-bootloader.sh: %w", err)
			}
			m.ToolScripts = append(m.ToolScripts, fe)
		}

		sdkBLs, err := opts.Batch.walkAndHashStrict(baseDir, filepath.Join(sdkVerDir, "bin"), "bootloader_elf", func(_ string, d fs.DirEntry) bool {
			name := strings.ToLower(d.Name())
			return strings.HasPrefix(name, "bootloader_") && strings.HasSuffix(name, ".elf")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: sdk bootloaders: %w", err)
		}
		if len(sdkBLs) == 0 {
			return nil, fmt.Errorf("bom: no bootloader_*.elf found in %s/bin", sdkVerDir)
		}
		m.Bootloaders = append(m.Bootloaders, sdkBLs...)

		cachedBLDir := filepath.Join(baseDir, "precompiled-cores", "bootloaders")
		if exists, statErr := dirExistsStrict(cachedBLDir); statErr != nil {
			return nil, fmt.Errorf("bom: stat cached bootloaders dir: %w", statErr)
		} else if exists {
			prefix := spec.Chip + "_"
			cachedBLs, err := opts.Batch.walkAndHashStrict(baseDir, cachedBLDir, "bootloader_cached_bin", func(_ string, d fs.DirEntry) bool {
				return strings.HasPrefix(d.Name(), prefix) && strings.HasSuffix(strings.ToLower(d.Name()), ".bin")
			})
			if err != nil {
				return nil, fmt.Errorf("bom: cached bootloaders: %w", err)
			}
			m.Bootloaders = append(m.Bootloaders, cachedBLs...)
		}
	}

	// 5. ALL Core Libraries AND ALL User Third-Party Libraries according to self-declared LibraryAuditPolicy.
	coreLibs, err := opts.Batch.collectLibrariesStrict(baseDir, filepath.Join(platVerDir, "libraries"), "core", spec.Chip)
	if err != nil {
		return nil, fmt.Errorf("bom: core libraries: %w", err)
	}
	m.Libraries = append(m.Libraries, coreLibs...)

	userLibRoot := filepath.Join(baseDir, "user", "libraries")
	if exists, statErr := dirExistsStrict(userLibRoot); statErr != nil {
		return nil, fmt.Errorf("bom: stat user libraries dir: %w", statErr)
	} else if exists {
		userLibs, err := opts.Batch.collectLibrariesStrict(baseDir, userLibRoot, "user", spec.Chip)
		if err != nil {
			return nil, fmt.Errorf("bom: user third-party libraries: %w", err)
		}
		m.Libraries = append(m.Libraries, userLibs...)
	}

	// 6. Precompiled core.a archives matching this board
	coresCacheDir := filepath.Join(baseDir, "precompiled-cores", "cores")
	if exists, statErr := dirExistsStrict(coresCacheDir); statErr != nil {
		return nil, fmt.Errorf("bom: stat precompiled-cores/cores: %w", statErr)
	} else if exists {
		prefix := strings.ReplaceAll(spec.BaseFQBN, ":", "_") + "_"
		entries, err := os.ReadDir(coresCacheDir)
		if err != nil {
			return nil, fmt.Errorf("bom: read precompiled-cores/cores: %w", err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
				continue
			}
			coreA := filepath.Join(coresCacheDir, e.Name(), "core.a")
			fe, err := opts.Batch.hashFileStrict(baseDir, coreA, "precompiled_core", true)
			if err != nil {
				return nil, fmt.Errorf("bom: precompiled core %s: %w", coreA, err)
			}
			m.PrecompiledCores = append(m.PrecompiledCores, fe)
		}
	}
	if opts.RequirePrecompiledCore && len(m.PrecompiledCores) == 0 {
		return nil, fmt.Errorf("bom: RequirePrecompiledCore=true but no core.a found for %s", spec.BaseFQBN)
	}

	// 7. Direct Fast-Path assets (profile.json, link_libs.txt, partitions.bin, composite .gch) if installed
	fpChipDir := filepath.Join(baseDir, "precompiled-cores", "fastpath", spec.ProfileKey())
	if exists, statErr := dirExistsStrict(fpChipDir); statErr != nil {
		return nil, fmt.Errorf("bom: stat fastpath dir: %w", statErr)
	} else if exists {
		fpFiles, err := opts.Batch.walkAndHashStrict(baseDir, fpChipDir, "fast_path_asset", func(_ string, d fs.DirEntry) bool {
			return !strings.HasPrefix(d.Name(), ".")
		})
		if err != nil {
			return nil, fmt.Errorf("bom: hash fastpath assets (%s): %w", fpChipDir, err)
		}
		if len(fpFiles) > 0 {
			m.FastPathAssets = fpFiles
		}
	}

	digest, err := ComputeEnvironmentDigest(m)
	if err != nil {
		return nil, err
	}
	m.EnvironmentDigest = digest
	return m, nil
}

// ComputeBuildManifest combines a validated EnvironmentManifest with normalized sketch sources
// and board options to produce the complete Schema v3 BuildManifest & BuildHash.
func ComputeBuildManifest(env *EnvironmentManifest, in *boards.NormalizedInput) (*BuildManifest, error) {
	return ComputeBuildManifestWithPolicy(env, in, false)
}

// Both ESP32 policies get new hashes: a legacy cache entry may contain either image layout.
func ComputeBuildManifestWithPolicy(env *EnvironmentManifest, in *boards.NormalizedInput, allowSplit bool) (*BuildManifest, error) {
	if env == nil || env.EnvironmentDigest == "" {
		return nil, errors.New("bom: invalid or incomplete EnvironmentManifest (fail-closed)")
	}
	if in == nil || len(in.Files) == 0 {
		return nil, errors.New("bom: empty normalized build input")
	}
	if env.BaseFQBN != in.Spec.BaseFQBN {
		return nil, fmt.Errorf("bom: environment board %q != input board %q", env.BaseFQBN, in.Spec.BaseFQBN)
	}

	names := make([]string, 0, len(in.Files))
	for k := range in.Files {
		names = append(names, k)
	}
	sort.Strings(names)

	sources := make([]FileEntry, 0, len(names))
	for _, n := range names {
		content := in.Files[n]
		sum := sha256.Sum256([]byte(content))
		sources = append(sources, FileEntry{
			Path:   n,
			Size:   int64(len(content)),
			SHA256: hex.EncodeToString(sum[:]),
			Role:   "source",
		})
	}
	sourceDigest, err := ComputeSourceDigest(sources)
	if err != nil {
		return nil, err
	}
	policy := ""
	if in.Spec.ArchPool.IsESP32() {
		policy = "standard"
		if allowSplit {
			policy = "split-allowed"
		}
	}
	buildHash, err := ComputeBuildHash(in.FullFQBN, env.EnvironmentDigest, sourceDigest, policy)
	if err != nil {
		return nil, err
	}

	return &BuildManifest{
		LinkPolicy:           policy,
		SchemaVersion:        SchemaVersion,
		FQBN:                 in.FullFQBN,
		BaseFQBN:             env.BaseFQBN,
		BoardOptions:         in.BoardOptions,
		ArchPool:             env.ArchPool,
		CoreVersion:          env.CoreVersion,
		ArduinoCLIVersion:    env.ArduinoCLIVersion,
		LibraryAuditPolicy:   env.LibraryAuditPolicy,
		LibraryExcludedDirs:  env.LibraryExcludedDirs,
		EnvironmentDigest:    env.EnvironmentDigest,
		SourceDigest:         sourceDigest,
		Sources:              sources,
		PlatformConfigs:      env.PlatformConfigs,
		CoreSources:          env.CoreSources,
		Variants:             env.Variants,
		SDKFlags:             env.SDKFlags,
		LinkerScripts:        env.LinkerScripts,
		SDKArchives:          env.SDKArchives,
		ToolScripts:          env.ToolScripts,
		Libraries:            env.Libraries,
		PrecompiledCores:     env.PrecompiledCores,
		PrecompiledHeaders:   env.PrecompiledHeaders,
		Bootloaders:          env.Bootloaders,
		FastPathAssets:       env.FastPathAssets,
		ArduinoCLI:           env.ArduinoCLI,
		Compiler:             env.Compiler,
		Linker:               env.Linker,
		Esptool:              env.Esptool,
		Objcopy:              env.Objcopy,
		BuildHash:            buildHash,
		BuildSemanticVersion: BuildSemanticVersion,
	}, nil
}

// collectLibrariesStrict hashes every matching source/header/archive/metadata file
// inside every library directory, excluding ONLY the self-declared DefaultLibraryExcludedDirs
// (".*", "examples", "src_cpp_backup"). Note: docs/, test/, tests/ are NOT skipped so
// any headers/sources placed there are still audited.
func (batch *AuditBatch) collectLibrariesStrict(baseDir, libRoot, scope, chip string) ([]LibraryEntry, error) {
	entries, err := os.ReadDir(libRoot)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	out := make([]LibraryEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		libDir := filepath.Join(libRoot, e.Name())
		relRoot, err := relSlash(baseDir, libDir)
		if err != nil {
			return nil, err
		}

		libName := e.Name()
		libVer := ""
		lpPath := filepath.Join(libDir, "library.properties")
		if exists, statErr := fileExistsStrict(lpPath); statErr != nil {
			return nil, fmt.Errorf("library %s properties stat: %w", e.Name(), statErr)
		} else if exists {
			props, err := parseProperties(lpPath)
			if err != nil {
				return nil, fmt.Errorf("library %s properties read: %w", e.Name(), err)
			}
			if v := props["name"]; v != "" {
				libName = v
			}
			libVer = props["version"]
		}

		var files []FileEntry
		err = filepath.WalkDir(libDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr // FAIL CLOSED
			}
			relFromLib, err := filepath.Rel(libDir, path)
			if err != nil {
				return err
			}
			slashRel := filepath.ToSlash(relFromLib)
			if d.IsDir() {
				if path == libDir {
					return nil
				}
				base := d.Name()
				if base == "examples" || base == "src_cpp_backup" || strings.HasPrefix(base, ".") {
					return filepath.SkipDir
				}
				return nil
			}

			name := d.Name()
			if strings.HasSuffix(name, ".orig") || strings.Contains(name, ".bak") {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(name))
			role := ""
			if name == "library.properties" {
				role = "library_metadata"
			} else if ext == ".a" {
				if strings.Contains(slashRel, "/src/") || strings.HasPrefix(slashRel, "src/") {
					parent := filepath.Base(filepath.Dir(path))
					if parent != "src" && parent != chip && parent != "avr" {
						return nil
					}
				}
				role = "library_archive"
			} else if libraryRelevantExts[ext] {
				role = "library_source"
			} else {
				return nil
			}

			fe, err := batch.hashFileStrict(baseDir, path, role, false)
			if err != nil {
				return err // FAIL CLOSED
			}
			files = append(files, fe)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk library %s: %w", e.Name(), err)
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		if len(files) == 0 {
			continue
		}
		out = append(out, LibraryEntry{
			Name:    libName,
			Scope:   scope,
			Version: libVer,
			Root:    relRoot,
			Files:   files,
		})
	}
	return out, nil
}

func (batch *AuditBatch) walkAndHashStrict(baseDir, rootDir, role string, match func(rel string, d fs.DirEntry) bool) ([]FileEntry, error) {
	info, err := os.Stat(rootDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", rootDir)
	}
	var out []FileEntry
	err = filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr // FAIL CLOSED
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		if !match(rel, d) {
			return nil
		}
		fe, err := batch.hashFileStrict(baseDir, path, role, false)
		if err != nil {
			return err // FAIL CLOSED
		}
		out = append(out, fe)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func hashFileStrict(baseDir, absPath, role string, nonEmpty bool) (FileEntry, error) {
	st, err := os.Stat(absPath)
	if err != nil {
		return FileEntry{}, fmt.Errorf("stat %s: %w", absPath, err)
	}
	if st.IsDir() {
		return FileEntry{}, fmt.Errorf("expected file, got directory: %s", absPath)
	}
	if nonEmpty && st.Size() == 0 {
		return FileEntry{}, fmt.Errorf("required file is empty (0 bytes): %s", absPath)
	}
	f, err := os.Open(absPath)
	if err != nil {
		return FileEntry{}, fmt.Errorf("open %s: %w", absPath, err)
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return FileEntry{}, fmt.Errorf("hash %s: %w", absPath, err)
	}
	rel, err := relSlash(baseDir, absPath)
	if err != nil {
		return FileEntry{}, err
	}
	return FileEntry{
		Path:   rel,
		Size:   n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Role:   role,
	}, nil
}

func (batch *AuditBatch) inspectToolStrict(baseDir, name, absPath string, versionArgs []string, skipExec bool) (ToolEntry, error) {
	fe, err := batch.hashFileStrict(baseDir, absPath, "tool_binary", true)
	if err != nil {
		return ToolEntry{}, err
	}
	verStr := "unexecuted-test"
	if !skipExec {
		out, err := exec.Command(absPath, versionArgs...).CombinedOutput()
		if err != nil {
			return ToolEntry{}, fmt.Errorf("exec %s %v failed: %w (out=%q)", absPath, versionArgs, err, strings.TrimSpace(string(out)))
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) > 0 {
			verStr = strings.TrimSpace(lines[0])
		}
	}
	return ToolEntry{
		Name:    name,
		Path:    fe.Path,
		Size:    fe.Size,
		SHA256:  fe.SHA256,
		Version: verStr,
	}, nil
}

func resolveSingleVersionDir(parent string) (string, string, error) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", "", err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		return "", "", fmt.Errorf("no version directory found under %s", parent)
	}
	if len(dirs) > 1 {
		return "", "", fmt.Errorf("ambiguous version directories under %s: %v", parent, dirs)
	}
	return dirs[0], filepath.Join(parent, dirs[0]), nil
}

func parseProperties(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	props := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.IndexByte(line, '='); idx > 0 {
			props[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	return props, sc.Err()
}

func parseCLIVersion(raw string) string {
	fields := strings.Fields(raw)
	for i, f := range fields {
		if strings.EqualFold(f, "Version:") && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return raw
}

func relSlash(baseDir, absPath string) (string, error) {
	rel, err := filepath.Rel(baseDir, absPath)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

func fileExistsStrict(p string) (bool, error) {
	st, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.IsDir() {
		return false, fmt.Errorf("%s is a directory, expected file", p)
	}
	return true, nil
}

func dirExistsStrict(p string) (bool, error) {
	st, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !st.IsDir() {
		return false, fmt.Errorf("%s is a file, expected directory", p)
	}
	return true, nil
}
