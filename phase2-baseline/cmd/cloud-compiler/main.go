package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type BoardSpec struct {
	BaseFQBN string
	Ext      string
	Chip     string // avr, esp32, esp32s3, esp32c3
	PlatDir  string
	SDKDir   string
	Compiler string
}

var allowedBoards = map[string]BoardSpec{
	"arduino:avr:uno": {
		BaseFQBN: "arduino:avr:uno",
		Ext:      ".hex",
		Chip:     "avr",
		PlatDir:  "data/packages/arduino/hardware/avr",
		Compiler: "data/packages/arduino/tools/avr-gcc",
	},
	"esp32:esp32:esp32": {
		BaseFQBN: "esp32:esp32:esp32",
		Ext:      ".merged.bin",
		Chip:     "esp32",
		PlatDir:  "data/packages/esp32/hardware/esp32",
		SDKDir:   "data/packages/esp32/tools/esp32-libs",
		Compiler: "data/packages/esp32/tools/esp-x32",
	},
	"esp32:esp32:esp32s3": {
		BaseFQBN: "esp32:esp32:esp32s3",
		Ext:      ".merged.bin",
		Chip:     "esp32s3",
		PlatDir:  "data/packages/esp32/hardware/esp32",
		SDKDir:   "data/packages/esp32/tools/esp32s3-libs",
		Compiler: "data/packages/esp32/tools/esp-x32",
	},
	"esp32:esp32:esp32c3": {
		BaseFQBN: "esp32:esp32:esp32c3",
		Ext:      ".merged.bin",
		Chip:     "esp32c3",
		PlatDir:  "data/packages/esp32/hardware/esp32",
		SDKDir:   "data/packages/esp32/tools/esp32c3-libs",
		Compiler: "data/packages/esp32/tools/esp-rv32",
	},
}

// Strict allowlist for optional board menu options (e.g., PartitionScheme=huge_app)
var allowedOptionKeys = map[string]*regexp.Regexp{
	"PartitionScheme": regexp.MustCompile(`^[a-zA-Z0-9_]+$`),
	"FlashMode":       regexp.MustCompile(`^(qio|dio|qout|dout)$`),
	"FlashFreq":       regexp.MustCompile(`^(40|80)$`),
	"FlashSize":       regexp.MustCompile(`^(4M|8M|16M)$`),
	"CPUFreq":         regexp.MustCompile(`^(80|160|240)$`),
	"PSRAM":           regexp.MustCompile(`^(disabled|enabled|opi|qspi)$`),
}

var allowedFileExt = map[string]bool{
	".ino": true,
	".c":   true,
	".cpp": true,
	".h":   true,
	".hpp": true,
}

var safeFileNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

type BuildRequest struct {
	FQBN         string            `json:"fqbn"`
	BoardOptions map[string]string `json:"board_options,omitempty"`
	Code         string            `json:"code,omitempty"`
	Files        map[string]string `json:"files,omitempty"`
}

type BuildResult struct {
	JobID        string `json:"job_id"`
	BuildHash    string `json:"build_hash"`
	EnvDigest    string `json:"env_digest"`
	FQBN         string `json:"fqbn"`
	Status       string `json:"status"` // queued, compiling, done, failed
	CacheHit     bool   `json:"cache_hit"`
	Coalesced    bool   `json:"coalesced"`
	QueueMs      int64  `json:"queue_ms"`
	CompileMs    int64  `json:"compile_ms"`
	TotalMs      int64  `json:"total_ms"`
	FirmwareURL  string `json:"firmware_url,omitempty"`
	FirmwareFile string `json:"firmware_file,omitempty"`
	FirmwareSize int64  `json:"firmware_size,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Error        string `json:"error,omitempty"`
	Logs         string `json:"logs,omitempty"`
}

type InFlightJob struct {
	id         string
	hash       string
	envDigest  string
	baseFQBN   string
	fullFQBN   string
	files      map[string]string
	enqueuedAt time.Time
	done       chan struct{}
	res        BuildResult
}

type Config struct {
	Addr          string
	BaseDir       string
	TmpBase       string
	Workers       int
	CompileJobs   int
	QueueSize     int
	TimeoutSec    int
	EnableCache   bool
	EnableSandbox bool
	UseCCache     bool
	CCacheRO      bool
}

type Server struct {
	cfg        Config
	envDigests map[string]string // baseFQBN -> full BoM environment SHA256
	queue      chan *InFlightJob
	mu         sync.Mutex
	inflight   map[string]*InFlightJob
	jobsByID   map[string]*InFlightJob
	jobSeq     atomic.Uint64

	// Metrics
	totalReqs       atomic.Int64
	l0Hits          atomic.Int64
	singleflightHit atomic.Int64
	compiledOK      atomic.Int64
	compiledErr     atomic.Int64
	activeWorkers   atomic.Int64
	totalCompileMs  atomic.Int64
	totalQueueMs    atomic.Int64
	downloadsOK     atomic.Int64
	downloadBytes   atomic.Int64
}

func hashFileInto(h io.Writer, path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	fmt.Fprintf(h, "FILE:%s:%d\n", path, len(b))
	_, _ = h.Write(b)
	_, _ = h.Write([]byte("\n"))
}

func computeEnvDigest(baseDir string, spec BoardSpec) string {
	h := sha256.New()
	fmt.Fprintf(h, "BOARD:%s|CHIP:%s\n", spec.BaseFQBN, spec.Chip)

	// 1. arduino-cli version
	if out, err := exec.Command(filepath.Join(baseDir, "bin", "arduino-cli"), "version").Output(); err == nil {
		fmt.Fprintf(h, "CLI:%s\n", strings.TrimSpace(string(out)))
	}

	// 2. Platform configs: boards.txt, platform.txt, platform.local.txt + version directory names
	platRoot := filepath.Join(baseDir, spec.PlatDir)
	if entries, err := os.ReadDir(platRoot); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			vdir := filepath.Join(platRoot, e.Name())
			fmt.Fprintf(h, "CORE_VER:%s\n", e.Name())
			for _, cfg := range []string{"boards.txt", "platform.txt", "platform.local.txt"} {
				hashFileInto(h, filepath.Join(vdir, cfg))
			}
			// Precompiled libraries manifest & .a archives for this chip
			libRoot := filepath.Join(vdir, "libraries")
			if libs, err := os.ReadDir(libRoot); err == nil {
				sort.Slice(libs, func(i, j int) bool { return libs[i].Name() < libs[j].Name() })
				for _, l := range libs {
					lp := filepath.Join(libRoot, l.Name(), "library.properties")
					hashFileInto(h, lp)
					archDir := filepath.Join(libRoot, l.Name(), "src", spec.Chip)
					if archives, err := os.ReadDir(archDir); err == nil {
						sort.Slice(archives, func(i, j int) bool { return archives[i].Name() < archives[j].Name() })
						for _, a := range archives {
							if strings.HasSuffix(a.Name(), ".a") {
								hashFileInto(h, filepath.Join(archDir, a.Name()))
							}
						}
					}
				}
			}
		}
	}

	// 3. SDK flags (ESP32 c_flags, cpp_flags, defines, includes, ld_flags*, ld_libs, ld_scripts, sdkconfig)
	if spec.SDKDir != "" {
		sdkRoot := filepath.Join(baseDir, spec.SDKDir)
		if entries, err := os.ReadDir(sdkRoot); err == nil {
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				vdir := filepath.Join(sdkRoot, e.Name())
				fmt.Fprintf(h, "SDK_VER:%s\n", e.Name())
				hashFileInto(h, filepath.Join(vdir, "sdkconfig"))
				flagDir := filepath.Join(vdir, "flags")
				if fents, err := os.ReadDir(flagDir); err == nil {
					sort.Slice(fents, func(i, j int) bool { return fents[i].Name() < fents[j].Name() })
					for _, fe := range fents {
						if !fe.IsDir() && !strings.HasSuffix(fe.Name(), ".orig") {
							hashFileInto(h, filepath.Join(flagDir, fe.Name()))
						}
					}
				}
			}
		}
	}

	// 4. Compiler toolchain version folder & precompiled core.a digests
	compRoot := filepath.Join(baseDir, spec.Compiler)
	if entries, err := os.ReadDir(compRoot); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			fmt.Fprintf(h, "TOOLCHAIN:%s\n", e.Name())
		}
	}

	coresDir := filepath.Join(baseDir, "precompiled-cores", "cores")
	if entries, err := os.ReadDir(coresDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		prefix := strings.ReplaceAll(spec.BaseFQBN, ":", "_") + "_"
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) {
				hashFileInto(h, filepath.Join(coresDir, e.Name(), "core.a"))
			}
		}
	}

	return hex.EncodeToString(h.Sum(nil))
}

func NewServer(cfg Config) *Server {
	s := &Server{
		cfg:        cfg,
		envDigests: make(map[string]string),
		queue:      make(chan *InFlightJob, cfg.QueueSize),
		inflight:   make(map[string]*InFlightJob),
		jobsByID:   make(map[string]*InFlightJob),
	}
	for fqbn, spec := range allowedBoards {
		d := computeEnvDigest(cfg.BaseDir, spec)
		s.envDigests[fqbn] = d
		log.Printf("BoM env_digest[%s] = %s", fqbn, d[:16])
	}
	_ = os.MkdirAll(filepath.Join(cfg.BaseDir, "artifacts"), 0o755)
	_ = os.MkdirAll(cfg.TmpBase, 0o755)
	for i := 0; i < cfg.Workers; i++ {
		go s.worker(i)
	}
	return s
}

func (s *Server) artifactPaths(hash, ext string) (dir, filePath, metaPath, fileName string) {
	dir = filepath.Join(s.cfg.BaseDir, "artifacts", hash)
	fileName = "firmware" + ext
	filePath = filepath.Join(dir, fileName)
	metaPath = filepath.Join(dir, "meta.json")
	return
}

func (s *Server) checkL0Cache(hash, envDigest, fullFQBN, ext string) (BuildResult, bool) {
	if !s.cfg.EnableCache {
		return BuildResult{}, false
	}
	_, filePath, metaPath, fileName := s.artifactPaths(hash, ext)
	st, err := os.Stat(filePath)
	if err != nil || st.Size() == 0 {
		return BuildResult{}, false
	}
	var meta struct {
		SHA256    string `json:"sha256"`
		EnvDigest string `json:"env_digest"`
	}
	if b, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	if meta.EnvDigest != "" && meta.EnvDigest != envDigest {
		return BuildResult{}, false
	}
	return BuildResult{
		JobID:        "cached-" + hash[:12],
		BuildHash:    hash,
		EnvDigest:    envDigest,
		FQBN:         fullFQBN,
		Status:       "done",
		CacheHit:     true,
		FirmwareURL:  fmt.Sprintf("/v1/artifacts/%s/%s", hash, fileName),
		FirmwareFile: fileName,
		FirmwareSize: st.Size(),
		SHA256:       meta.SHA256,
	}, true
}

func (s *Server) worker(workerID int) {
	for job := range s.queue {
		s.activeWorkers.Add(1)
		start := time.Now()
		queueMs := start.Sub(job.enqueuedAt).Milliseconds()
		s.totalQueueMs.Add(queueMs)

		res := s.runCompile(workerID, job)
		res.QueueMs = queueMs
		res.TotalMs = time.Since(job.enqueuedAt).Milliseconds()

		s.mu.Lock()
		job.res = res
		delete(s.inflight, job.hash)
		s.mu.Unlock()
		close(job.done)
		s.activeWorkers.Add(-1)
	}
}

func (s *Server) runCompile(workerID int, job *InFlightJob) BuildResult {
	compileStart := time.Now()
	spec := allowedBoards[job.baseFQBN]
	ext := spec.Ext
	res := BuildResult{
		JobID:     job.id,
		BuildHash: job.hash,
		EnvDigest: job.envDigest,
		FQBN:      job.fullFQBN,
		Status:    "failed",
	}

	jobDir := filepath.Join(s.cfg.TmpBase, job.id)
	sketchDir := filepath.Join(jobDir, "sketch")
	cacheDir := filepath.Join(jobDir, "cache")
	outDir := filepath.Join(jobDir, "out")
	if err := os.MkdirAll(sketchDir, 0o755); err != nil {
		res.Error = err.Error()
		s.compiledErr.Add(1)
		return res
	}
	defer os.RemoveAll(jobDir)
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(outDir, 0o755)

	for fname, content := range job.files {
		if err := os.WriteFile(filepath.Join(sketchDir, fname), []byte(content), 0o644); err != nil {
			res.Error = err.Error()
			s.compiledErr.Add(1)
			return res
		}
	}

	workRoot := jobDir
	if s.cfg.EnableSandbox {
		workRoot = "/work"
	}

	cliCfg := fmt.Sprintf(`directories:
  data: %s/data
  downloads: %s/downloads-disabled
  user: %s/user
build_cache:
  path: %s/cache
  extra_paths:
    - %s/precompiled-cores
  compilations_before_purge: 0
`, s.cfg.BaseDir, workRoot, s.cfg.BaseDir, workRoot, s.cfg.BaseDir)

	cfgPath := filepath.Join(jobDir, "arduino-cli.yaml")
	if err := os.WriteFile(cfgPath, []byte(cliCfg), 0o644); err != nil {
		res.Error = err.Error()
		s.compiledErr.Add(1)
		return res
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(s.cfg.TimeoutSec)*time.Second)
	defer cancel()

	cliBin := filepath.Join(s.cfg.BaseDir, "bin", "arduino-cli")
	cliArgs := []string{
		"compile",
		"--config-file", filepath.Join(workRoot, "arduino-cli.yaml"),
		"--fqbn", job.fullFQBN,
		"--jobs", fmt.Sprintf("%d", s.cfg.CompileJobs),
		"--output-dir", filepath.Join(workRoot, "out"),
		"--no-color",
		filepath.Join(workRoot, "sketch"),
	}

	var cmd *exec.Cmd
	if s.cfg.EnableSandbox {
		bwrapArgs := []string{
			"--unshare-all",
			"--die-with-parent",
			"--ro-bind", "/usr", "/usr",
			"--ro-bind", "/bin", "/bin",
			"--ro-bind", "/lib", "/lib",
			"--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
			"--ro-bind", filepath.Join(s.cfg.BaseDir, "bin"), filepath.Join(s.cfg.BaseDir, "bin"),
			"--ro-bind", filepath.Join(s.cfg.BaseDir, "data"), filepath.Join(s.cfg.BaseDir, "data"),
			"--ro-bind", filepath.Join(s.cfg.BaseDir, "user"), filepath.Join(s.cfg.BaseDir, "user"),
			"--ro-bind", filepath.Join(s.cfg.BaseDir, "precompiled-cores"), filepath.Join(s.cfg.BaseDir, "precompiled-cores"),
			"--bind", jobDir, "/work",
			"--dev", "/dev",
			"--proc", "/proc",
			"--tmpfs", "/tmp",
			"--chdir", "/work",
		}
		if _, err := os.Stat("/lib64"); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", "/lib64", "/lib64")
		}
		if s.cfg.UseCCache {
			ccDir := filepath.Join(s.cfg.BaseDir, "ccache")
			if s.cfg.CCacheRO {
				bwrapArgs = append(bwrapArgs, "--ro-bind", ccDir, ccDir)
			} else {
				bwrapArgs = append(bwrapArgs, "--bind", ccDir, ccDir)
			}
		}
		bwrapArgs = append(bwrapArgs, cliBin)
		bwrapArgs = append(bwrapArgs, cliArgs...)
		cmd = exec.CommandContext(ctx, "bwrap", bwrapArgs...)
	} else {
		cmd = exec.CommandContext(ctx, cliBin, cliArgs...)
	}

	env := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + workRoot,
		"TMPDIR=/tmp",
	}
	if s.cfg.UseCCache {
		env = append(env, "CCACHE_DIR="+filepath.Join(s.cfg.BaseDir, "ccache"))
		if s.cfg.CCacheRO {
			env = append(env, "CCACHE_READONLY=1", "CCACHE_TEMPDIR=/tmp")
		}
	} else {
		env = append(env, "CCACHE_DISABLE=1")
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if err := cmd.Start(); err != nil {
		res.Error = "start error: " + err.Error()
		s.compiledErr.Add(1)
		return res
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	var runErr error
	select {
	case runErr = <-waitDone:
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-waitDone
		runErr = errors.New("compile timeout exceeded")
	}

	compileMs := time.Since(compileStart).Milliseconds()
	res.CompileMs = compileMs
	s.totalCompileMs.Add(compileMs)

	if runErr != nil {
		res.Error = runErr.Error()
		logs := outBuf.String()
		if len(logs) > 2000 {
			logs = logs[len(logs)-2000:]
		}
		res.Logs = logs
		s.compiledErr.Add(1)
		return res
	}

	var srcFirmware string
	entries, _ := os.ReadDir(outDir)
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ext) && !strings.Contains(name, "with_bootloader") {
			srcFirmware = filepath.Join(outDir, name)
			break
		}
	}
	if srcFirmware == "" && ext == ".merged.bin" {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".ino.bin") {
				srcFirmware = filepath.Join(outDir, e.Name())
				ext = ".bin"
				break
			}
		}
	}
	if srcFirmware == "" {
		res.Error = "firmware output not found in " + outDir
		s.compiledErr.Add(1)
		return res
	}

	artDir, dstFirmware, metaPath, fileName := s.artifactPaths(job.hash, ext)
	_ = os.MkdirAll(artDir, 0o755)

	fwBytes, err := os.ReadFile(srcFirmware)
	if err != nil {
		res.Error = err.Error()
		s.compiledErr.Add(1)
		return res
	}
	sum := sha256.Sum256(fwBytes)
	sumHex := hex.EncodeToString(sum[:])

	tmpDst := dstFirmware + "." + job.id + ".tmp"
	if err := os.WriteFile(tmpDst, fwBytes, 0o644); err != nil {
		res.Error = err.Error()
		s.compiledErr.Add(1)
		return res
	}
	_ = os.Rename(tmpDst, dstFirmware)
	metaBytes, _ := json.Marshal(map[string]any{
		"sha256":     sumHex,
		"size":       len(fwBytes),
		"fqbn":       job.fullFQBN,
		"env_digest": job.envDigest,
		"build_hash": job.hash,
	})
	_ = os.WriteFile(metaPath, metaBytes, 0o644)

	res.Status = "done"
	res.FirmwareURL = fmt.Sprintf("/v1/artifacts/%s/%s", job.hash, fileName)
	res.FirmwareFile = fileName
	res.FirmwareSize = int64(len(fwBytes))
	res.SHA256 = sumHex
	s.compiledOK.Add(1)
	return res
}

func normalizeAndValidateRequest(req BuildRequest) (baseFQBN, fullFQBN string, files map[string]string, err error) {
	spec, ok := allowedBoards[req.FQBN]
	if !ok {
		return "", "", nil, errors.New("unsupported fqbn")
	}
	baseFQBN = spec.BaseFQBN
	fullFQBN = baseFQBN

	// Validate & canonically sort board_options
	if len(req.BoardOptions) > 0 {
		keys := make([]string, 0, len(req.BoardOptions))
		for k := range req.BoardOptions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			re, allowed := allowedOptionKeys[k]
			if !allowed || !re.MatchString(req.BoardOptions[k]) {
				return "", "", nil, fmt.Errorf("disallowed board_option: %s=%s", k, req.BoardOptions[k])
			}
			parts = append(parts, k+"="+req.BoardOptions[k])
		}
		fullFQBN = baseFQBN + ":" + strings.Join(parts, ",")
	}

	files = make(map[string]string)
	if len(req.Files) > 0 {
		if len(req.Files) > 20 {
			return "", "", nil, errors.New("too many files (max 20)")
		}
		hasIno := false
		for name, content := range req.Files {
			if !safeFileNameRe.MatchString(name) || strings.Contains(name, "..") {
				return "", "", nil, fmt.Errorf("invalid filename: %s", name)
			}
			ext := strings.ToLower(filepath.Ext(name))
			if !allowedFileExt[ext] {
				return "", "", nil, fmt.Errorf("disallowed file extension: %s", name)
			}
			if name == "sketch.ino" {
				hasIno = true
			}
			files[name] = content
		}
		if !hasIno {
			return "", "", nil, errors.New("files map must include sketch.ino")
		}
	} else {
		if len(strings.TrimSpace(req.Code)) == 0 {
			return "", "", nil, errors.New("empty code")
		}
		files["sketch.ino"] = req.Code
	}
	return baseFQBN, fullFQBN, files, nil
}

func computeBuildHash(fullFQBN, envDigest string, files map[string]string) string {
	h := sha256.New()
	fmt.Fprintf(h, "V2\nFQBN:%s\nENV:%s\n", fullFQBN, envDigest)
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, n := range names {
		fsum := sha256.Sum256([]byte(files[n]))
		fmt.Fprintf(h, "SRC:%s:%d:%s\n", n, len(files[n]), hex.EncodeToString(fsum[:]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.totalReqs.Add(1)

	body, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var req BuildRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	baseFQBN, fullFQBN, files, err := normalizeAndValidateRequest(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	envDigest := s.envDigests[baseFQBN]
	buildHash := computeBuildHash(fullFQBN, envDigest, files)
	ext := allowedBoards[baseFQBN].Ext

	// L0 cache check
	if cached, hit := s.checkL0Cache(buildHash, envDigest, fullFQBN, ext); hit {
		s.l0Hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cached)
		return
	}

	// Singleflight check
	s.mu.Lock()
	job, exists := s.inflight[buildHash]
	coalesced := false
	if exists && s.cfg.EnableCache {
		coalesced = true
		s.singleflightHit.Add(1)
	} else {
		seq := s.jobSeq.Add(1)
		job = &InFlightJob{
			id:         fmt.Sprintf("job-%d-%s", seq, buildHash[:8]),
			hash:       buildHash,
			envDigest:  envDigest,
			baseFQBN:   baseFQBN,
			fullFQBN:   fullFQBN,
			files:      files,
			enqueuedAt: time.Now(),
			done:       make(chan struct{}),
		}
		if s.cfg.EnableCache {
			s.inflight[buildHash] = job
		}
		s.jobsByID[job.id] = job
		select {
		case s.queue <- job:
		default:
			delete(s.inflight, buildHash)
			delete(s.jobsByID, job.id)
			s.mu.Unlock()
			http.Error(w, "queue full", http.StatusTooManyRequests)
			return
		}
	}
	s.mu.Unlock()

	if r.URL.Query().Get("async") == "1" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(BuildResult{
			JobID:     job.id,
			BuildHash: buildHash,
			EnvDigest: envDigest,
			FQBN:      fullFQBN,
			Status:    "queued",
			Coalesced: coalesced,
		})
		return
	}

	select {
	case <-job.done:
		res := job.res
		res.Coalesced = coalesced
		w.Header().Set("Content-Type", "application/json")
		if res.Status != "done" {
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		_ = json.NewEncoder(w).Encode(res)
	case <-r.Context().Done():
		return
	}
}

func (s *Server) handleArtifact(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/artifacts/"), "/")
	if len(parts) != 2 || len(parts[0]) != 64 || strings.Contains(parts[1], "..") {
		http.Error(w, "invalid artifact path", http.StatusBadRequest)
		return
	}
	artDir := filepath.Join(s.cfg.BaseDir, "artifacts", parts[0])
	filePath := filepath.Join(artDir, filepath.Base(parts[1]))
	st, err := os.Stat(filePath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if b, err := os.ReadFile(filepath.Join(artDir, "meta.json")); err == nil {
		var meta struct {
			SHA256 string `json:"sha256"`
		}
		if json.Unmarshal(b, &meta) == nil && meta.SHA256 != "" {
			w.Header().Set("X-Firmware-SHA256", meta.SHA256)
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(parts[1])))
	http.ServeFile(w, r, filePath)
	s.downloadsOK.Add(1)
	s.downloadBytes.Add(st.Size())
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	compiledTotal := s.compiledOK.Load() + s.compiledErr.Load()
	var avgCompile, avgQueue int64
	if compiledTotal > 0 {
		avgCompile = s.totalCompileMs.Load() / compiledTotal
		avgQueue = s.totalQueueMs.Load() / compiledTotal
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"workers":           s.cfg.Workers,
		"compile_jobs":      s.cfg.CompileJobs,
		"sandbox":           s.cfg.EnableSandbox,
		"ccache":            s.cfg.UseCCache,
		"cache_enabled":     s.cfg.EnableCache,
		"env_digests":       s.envDigests,
		"active_workers":    s.activeWorkers.Load(),
		"queue_depth":       len(s.queue),
		"total_requests":    s.totalReqs.Load(),
		"l0_cache_hits":     s.l0Hits.Load(),
		"singleflight_hits": s.singleflightHit.Load(),
		"compiled_ok":       s.compiledOK.Load(),
		"compiled_err":      s.compiledErr.Load(),
		"avg_compile_ms":    avgCompile,
		"avg_queue_ms":      avgQueue,
		"downloads_ok":      s.downloadsOK.Load(),
		"download_bytes":    s.downloadBytes.Load(),
	})
}

func main() {
	var cfg Config
	flag.StringVar(&cfg.Addr, "addr", "127.0.0.1:18080", "listen address")
	flag.StringVar(&cfg.BaseDir, "base", "/opt/arduino-cloud-bench", "base directory")
	flag.StringVar(&cfg.TmpBase, "tmp", "/dev/shm/arduino-jobs", "tmpfs jobs directory")
	flag.IntVar(&cfg.Workers, "workers", 4, "concurrent compile slots")
	flag.IntVar(&cfg.CompileJobs, "jobs", 1, "arduino-cli --jobs per slot")
	flag.IntVar(&cfg.QueueSize, "queue", 2000, "max queued jobs")
	flag.IntVar(&cfg.TimeoutSec, "timeout", 120, "compile timeout seconds")
	flag.BoolVar(&cfg.EnableCache, "cache", true, "enable L0 artifact cache + singleflight")
	flag.BoolVar(&cfg.EnableSandbox, "sandbox", true, "enable bubblewrap sandbox")
	flag.BoolVar(&cfg.UseCCache, "ccache", false, "enable ccache")
	flag.BoolVar(&cfg.CCacheRO, "ccache-ro", true, "mount ccache read-only")
	flag.Parse()

	srv := NewServer(cfg)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/builds", srv.handleBuild)
	mux.HandleFunc("/v1/artifacts/", srv.handleArtifact)
	mux.HandleFunc("/v1/metrics", srv.handleMetrics)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("cloud-compiler v2 listening on %s (workers=%d, jobs=%d, sandbox=%v, cache=%v)",
		cfg.Addr, cfg.Workers, cfg.CompileJobs, cfg.EnableSandbox, cfg.EnableCache)
	log.Fatal(httpSrv.ListenAndServe())
}
