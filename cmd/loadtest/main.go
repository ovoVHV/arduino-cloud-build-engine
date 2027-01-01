package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type submitReq struct {
	FQBN    string            `json:"fqbn"`
	Code    string            `json:"code,omitempty"`
	Files   map[string]string `json:"files,omitempty"`
	NoCache bool              `json:"no_cache"`
}

type submitResp struct {
	JobID         string `json:"job_id"`
	Status        string `json:"status"`
	QueuePosition int    `json:"queue_position"`
	Error         string `json:"error"`
}

type sseDonePayload struct {
	Status         string    `json:"status"`
	FirmwareName   string    `json:"firmware_name"`
	FirmwareSize   int64     `json:"firmware_size"`
	FirmwareSHA256 string    `json:"firmware_sha256"`
	CompileMS      int64     `json:"compile_ms"`
	CacheHit       bool      `json:"cache_hit"`
	ErrorMessage   string    `json:"error_message"`
	LinkMode       string    `json:"link_mode"`
	CreatedAt      time.Time `json:"created_at"`
	StartedAt      time.Time `json:"started_at"`
}

type userResult struct {
	UserID        int
	FQBN          string
	JobID         string
	QueuePos      int
	QueueMS       int64
	LinkMode      string
	CoreVersion   string
	Stage         string
	RequestSHA256 string
	CompileMS     int64
	SubmitMS      int64
	DownloadMS    int64
	EndToEndMS    int64
	FirmwareSize  int64
	SHA256        string
	CacheHit      bool
	Err           error `json:"-"`
}

func makeSketch(mode string, userID, users int, runNonce string) (fqbn string, code string) {
	if users <= 0 || userID < 0 || userID >= users {
		return "", ""
	}
	switch mode {
	case "avr":
		return "arduino:avr:uno", fmt.Sprintf(
			"#include <Wire.h>\n#include <SPI.h>\n#include <EEPROM.h>\n#include <SoftwareSerial.h>\nSoftwareSerial sw(10, 11);\nvoid setup(){Wire.begin();SPI.begin();sw.begin(9600);EEPROM.read(%d);Serial.begin(115200);Serial.println(\"u%d-%s\");}\nvoid loop(){digitalWrite(LED_BUILTIN,HIGH);delay(%d);digitalWrite(LED_BUILTIN,LOW);delay(%d);}\n",
			userID%32, userID, runNonce, 100+userID, 120+(userID%50),
		)
	case "esp32c3_sensor":
		return "esp32:esp32:esp32c3", fmt.Sprintf(
			"#include <Arduino.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"u%d\");Serial.println(\"c3s-%d-%s\");}\nvoid loop(){Serial.println(%d);delay(%d);}\n",
			userID, userID, runNonce, userID*7+3, 100+userID,
		)
	case "esp32c3":
		// Realistic 50/50 split: half sensor+Wire+SPI+Preferences, half WiFi+WebServer+LittleFS+Wire!
		if userID%2 == 0 {
			return "esp32:esp32:esp32c3", fmt.Sprintf(
				"#include <Arduino.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"c3s%d\");Serial.println(\"c3s-%d-%s\");}\nvoid loop(){Serial.println(%d);delay(%d);}\n",
				userID, userID, runNonce, userID*11+5, 80+userID,
			)
		}
		return "esp32:esp32:esp32c3", fmt.Sprintf(
			"#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n#include <LittleFS.h>\nWebServer srv(80);\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"c3w%d\");LittleFS.begin();WiFi.mode(WIFI_STA);srv.begin();Serial.println(\"c3w-%d-%s\");}\nvoid loop(){srv.handleClient();delay(%d);}\n",
			userID, userID, runNonce, 15+userID,
		)
	case "esp32":
		return "esp32:esp32:esp32", fmt.Sprintf(
			"#include <WiFi.h>\n#include <HTTPClient.h>\n#include <Wire.h>\nvoid setup(){Serial.begin(115200);Wire.begin();WiFi.mode(WIFI_STA);Serial.println(\"e32-%d-%s\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/%d\");h.end();}delay(%d);}\n",
			userID, runNonce, userID, 100+userID,
		)
	case "mixed100", "esp32s3":
		// Use the midpoint of each user's percentile bin, not fixed user IDs.
		percentile := (2*userID + 1) * 50 / users
		if mode == "esp32s3" {
			percentile = 99
		}
		switch {
		case percentile < 50:
			return makeSketch("avr", userID, users, runNonce)
		case percentile < 80:
			return makeSketch("esp32c3", userID, users, runNonce)
		case percentile < 90:
			return "esp32:esp32:esp32", fmt.Sprintf(
				"#include <Arduino.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"e32_%d\");Serial.println(\"e32-%d-%s\");}\nvoid loop(){delay(%d);}\n",
				userID, userID, runNonce, 100+userID,
			)
		default:
			return "esp32:esp32:esp32s3", fmt.Sprintf(
				"#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\nWebServer srv(80);\nvoid setup(){Serial.begin(115200);Wire.begin();WiFi.mode(WIFI_STA);srv.begin();Serial.println(\"s3-%d-%s\");}\nvoid loop(){srv.handleClient();delay(%d);}\n",
				userID, runNonce, 50+userID,
			)
		}
	default:
		return "", ""
	}
}

func newUserClient(transport *http.Transport) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Transport: transport, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func runOneUser(ctx context.Context, client *http.Client, apiBase, apiKey string, userID int, payload submitReq) (res userResult) {
	applyAuth := func(req *http.Request) {
		if token := os.Getenv("ACBE_TRAFFIC_TOKEN"); token != "" {
			req.Header.Set("X-ACBE-Traffic-Token", token)
		}
		if apiKey != "" {
			req.Header.Set("X-API-Key", apiKey)
		}
	}
	res = userResult{UserID: userID, FQBN: payload.FQBN, QueueMS: -1, Stage: "submit"}
	tStart := time.Now()
	defer func() { res.EndToEndMS = time.Since(tStart).Milliseconds() }()

	// 1. POST /v1/jobs
	bodyBytes, _ := json.Marshal(payload)
	res.RequestSHA256 = fmt.Sprintf("%x", sha256.Sum256(bodyBytes))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/v1/jobs", bytes.NewReader(bodyBytes))
	if err != nil {
		res.Err = err
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	applyAuth(req)
	resp, err := client.Do(req)
	if err != nil {
		res.Err = fmt.Errorf("submit: %w", err)
		return res
	}
	rawResp, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	res.SubmitMS = time.Since(tStart).Milliseconds()
	if readErr != nil {
		res.Err = fmt.Errorf("submit response: %w", readErr)
		return res
	}
	if resp.StatusCode != http.StatusAccepted {
		res.Err = fmt.Errorf("submit status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
		return res
	}
	var sr submitResp
	if err := json.Unmarshal(rawResp, &sr); err != nil || sr.JobID == "" {
		res.Err = fmt.Errorf("parse submit resp: %v (%s)", err, string(rawResp))
		return res
	}
	res.JobID = sr.JobID
	res.QueuePos = sr.QueuePosition
	res.Stage = "events"

	// 2. Stream SSE GET /v1/jobs/{id}/events until terminal event
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/v1/jobs/"+sr.JobID+"/events", nil)
	if err != nil {
		res.Err = err
		return res
	}
	applyAuth(sseReq)
	sseResp, err := client.Do(sseReq)
	if err != nil {
		res.Err = fmt.Errorf("sse open: %w", err)
		return res
	}
	if sseResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(sseResp.Body)
		_ = sseResp.Body.Close()
		res.Err = fmt.Errorf("sse status=%d body=%s", sseResp.StatusCode, strings.TrimSpace(string(b)))
		return res
	}

	var curEvent string
	var terminalEvent string
	var termPayload sseDonePayload
	scanner := bufio.NewScanner(sseResp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			dataStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if curEvent == "succeeded" || curEvent == "failed" || curEvent == "cancelled" {
				terminalEvent = curEvent
				if err := json.Unmarshal([]byte(dataStr), &termPayload); err != nil || termPayload.Status != terminalEvent {
					_ = sseResp.Body.Close()
					res.Err = fmt.Errorf("invalid terminal SSE event %q (status=%q, parse=%v)", terminalEvent, termPayload.Status, err)
					return res
				}
				break
			}
		}
	}
	_ = sseResp.Body.Close()
	if err := scanner.Err(); err != nil && terminalEvent == "" {
		res.Err = fmt.Errorf("sse read: %w", err)
		return res
	}
	if termPayload.Status != "" {
		res.CompileMS = termPayload.CompileMS
		res.CacheHit = termPayload.CacheHit
		res.LinkMode = termPayload.LinkMode
		if !termPayload.CreatedAt.IsZero() && !termPayload.StartedAt.Before(termPayload.CreatedAt) {
			res.QueueMS = termPayload.StartedAt.Sub(termPayload.CreatedAt).Milliseconds()
		}
	}
	if terminalEvent != "succeeded" {
		res.Err = fmt.Errorf("job %s terminal=%q err=%q", sr.JobID, terminalEvent, termPayload.ErrorMessage)
		return res
	}
	res.Stage = "download"

	// 3. Download firmware GET /v1/jobs/{id}/firmware & verify SHA-256 end-to-end (upload-ready binary)
	tDL := time.Now()
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/v1/jobs/"+sr.JobID+"/firmware", nil)
	if err != nil {
		res.Err = err
		return res
	}
	applyAuth(dlReq)
	dlResp, err := client.Do(dlReq)
	if err != nil {
		res.Err = fmt.Errorf("download firmware: %w", err)
		return res
	}
	digest := sha256.New()
	size, dlReadErr := io.Copy(digest, dlResp.Body)
	_ = dlResp.Body.Close()
	res.DownloadMS = time.Since(tDL).Milliseconds()
	if dlReadErr != nil {
		res.Err = fmt.Errorf("read firmware body: %w", dlReadErr)
		return res
	}
	if dlResp.StatusCode != http.StatusOK {
		res.Err = fmt.Errorf("download status=%d", dlResp.StatusCode)
		return res
	}

	res.Stage = "verify"
	res.CoreVersion = dlResp.Header.Get("X-Core-Version")
	gotSHA := hex.EncodeToString(digest.Sum(nil))
	hdrSHA := dlResp.Header.Get("X-Firmware-SHA256")
	if size <= 0 || size != termPayload.FirmwareSize || gotSHA != termPayload.FirmwareSHA256 || hdrSHA != gotSHA {
		res.Err = fmt.Errorf("firmware SHA/size mismatch: got=%dB/%s want=%dB/%s hdr=%s",
			size, gotSHA, termPayload.FirmwareSize, termPayload.FirmwareSHA256, hdrSHA)
		return res
	}
	if strings.HasSuffix(termPayload.FirmwareName, ".merged.bin") && dlResp.Header.Get("X-Flash-Offset") != "0x0" {
		res.Err = fmt.Errorf("expected X-Flash-Offset=0x0 for %s, got %q", termPayload.FirmwareName, dlResp.Header.Get("X-Flash-Offset"))
		return res
	}

	res.FirmwareSize = size
	res.SHA256 = gotSHA
	res.Stage = "verified"
	return res
}

func percentile(sorted []int64, p int) int64 {
	if len(sorted) == 0 {
		return 0
	}
	// Nearest rank: the 95th of 100 samples has zero-based index 94.
	idx := (len(sorted)*max(1, min(p, 100))+99)/100 - 1
	return sorted[idx]
}

func main() {
	apiBase := flag.String("api", "http://127.0.0.1:8088", "API server base URL")
	apiKey := flag.String("api-key", os.Getenv("ACBE_API_KEY"), "optional API key (X-API-Key)")
	users := flag.Int("users", 100, "number of simultaneous users")
	mode := flag.String("mode", "mixed100", "workload mode: avr | esp32c3 | esp32c3_sensor | esp32 | esp32s3 | mixed100")
	noCache := flag.Bool("no-cache", true, "bypass finished firmware cache; does not clear compiler caches")
	seed := flag.Int64("seed", time.Now().UnixNano(), "repeatable workload identifier")
	path := flag.String("results", "", "new JSONL result file (default: generated name)")
	timeout := flag.Duration("timeout", 10*time.Minute, "overall load test timeout")
	cycle := flag.Bool("cycle", false, "run four multi-file phases: first, artifact, recompile, cpp-edit (overrides -no-cache)")
	state := flag.String("initial-state", "unknown", "operator-declared compiler cache state: unknown | isolated-cold | prewarmed")
	flag.Parse()
	if *state != "unknown" && *state != "isolated-cold" && *state != "prewarmed" {
		fmt.Fprintln(os.Stderr, "invalid -initial-state")
		os.Exit(2)
	}
	if fqbn, _ := makeSketch(*mode, 0, *users, "probe"); fqbn == "" || *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "invalid -mode, -users or -timeout")
		os.Exit(2)
	}
	if *path == "" {
		*path = fmt.Sprintf("acbe-load-%d.jsonl", time.Now().UnixNano())
	}
	file, err := os.OpenFile(*path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(file)

	base := strings.TrimRight(*apiBase, "/")
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	transport := &http.Transport{
		MaxIdleConns:        *users * 2,
		MaxIdleConnsPerHost: *users * 2,
		MaxConnsPerHost:     *users * 2,
		IdleConnTimeout:     90 * time.Second,
	}

	runNonce := fmt.Sprintf("r%d", *seed)
	fmt.Printf("=== ACBE Live Compile+SSE+Download Load Test ===\n")
	defer transport.CloseIdleConnections()
	phases := []string{"single"}
	if *cycle {
		phases = []string{"first", "artifact", "recompile", "cpp-edit"}
	}
	var baseline []userResult
	// Incremental objects are scoped to an owner. Share the transport, never
	// the session, and keep that user's cookies through all four passes.
	clients := make([]*http.Client, *users)
	for i := range clients {
		clients[i] = newUserClient(transport)
	}
	for _, phase := range phases {
		bypass := *noCache
		if *cycle {
			bypass = phase == "recompile" || phase == "cpp-edit"
		}
		fmt.Printf("phase=%s initial_state_declared=%s\n", phase, *state)
		distribution := make(map[string]int)
		fmt.Printf("api=%s users=%d mode=%s no_cache=%v nonce=%s\n", base, *users, *mode, bypass, runNonce)

		startBarrier := make(chan struct{})
		var readyWG sync.WaitGroup
		var doneWG sync.WaitGroup
		results := make([]userResult, *users)

		readyWG.Add(*users)
		doneWG.Add(*users)
		for i := 0; i < *users; i++ {
			uid := i
			fqbn, code := makeSketch(*mode, uid, *users, runNonce)
			distribution[fqbn]++
			go func() {
				defer doneWG.Done()
				readyWG.Done()
				<-startBarrier
				payload := phaseRequest(phase, fqbn, code, bypass)
				results[uid] = runOneUser(ctx, clients[uid], base, *apiKey, uid, payload)
				if *cycle {
					checkPhase(phase, &results[uid], baseline)
				}
			}()
		}

		fmt.Printf("submitted distribution=%v results=%s\n", distribution, *path)
		readyWG.Wait()
		wallStart := time.Now()
		close(startBarrier) // Release all N users at the EXACT same instant!
		doneWG.Wait()
		wall := time.Since(wallStart)

		if phase == "first" {
			baseline = results
		}
		var waits []int64
		hits := 0
		succeeded := 0
		failed := 0
		uniqueSHAs := make(map[string]bool)
		var totalBytes int64
		var allE2E, allCompile, allSubmit, allDL []int64
		byBoard := make(map[string][]userResult)

		for _, r := range results {
			msg := ""
			if r.Err != nil {
				msg = r.Err.Error()
			}
			if err := enc.Encode(map[string]any{"seed": *seed, "mode": *mode, "users": *users, "no_cache": bypass, "phase": phase, "initial_state_declared": *state, "result": r, "error": msg}); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if r.Err != nil {
				failed++
				if failed <= 10 {
					fmt.Printf("  FAIL user=%03d fqbn=%s job=%s: %v\n", r.UserID, r.FQBN, r.JobID, r.Err)
				}
				continue
			}
			succeeded++
			if r.CacheHit {
				hits++
			}
			if r.QueueMS >= 0 {
				waits = append(waits, r.QueueMS)
			}
			uniqueSHAs[r.SHA256] = true
			totalBytes += r.FirmwareSize
			allE2E = append(allE2E, r.EndToEndMS)
			allCompile = append(allCompile, r.CompileMS)
			allSubmit = append(allSubmit, r.SubmitMS)
			allDL = append(allDL, r.DownloadMS)
			byBoard[r.FQBN] = append(byBoard[r.FQBN], r)
		}

		if err := file.Sync(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		sort.Slice(allE2E, func(i, j int) bool { return allE2E[i] < allE2E[j] })
		sort.Slice(allCompile, func(i, j int) bool { return allCompile[i] < allCompile[j] })
		sort.Slice(allSubmit, func(i, j int) bool { return allSubmit[i] < allSubmit[j] })
		sort.Slice(allDL, func(i, j int) bool { return allDL[i] < allDL[j] })

		sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
		fmt.Printf("ARTIFACT hits=%d/%d | SUBMIT-TO-CLAIM n=%d P50=%dms P95=%dms\n", hits, succeeded, len(waits), percentile(waits, 50), percentile(waits, 95))
		tput := float64(succeeded) / wall.Seconds()
		fmt.Printf("\nRESULT [%s]: %d/%d SUCCEEDED | failed=%d | unique_sha256=%d | downloaded=%.2f MB\n",
			*mode, succeeded, *users, failed, len(uniqueSHAs), float64(totalBytes)/(1024*1024))
		fmt.Printf("WALL=%.2fs | THROUGHPUT=%.2f/s (%.1f/min)\n", wall.Seconds(), tput, tput*60)
		fmt.Printf("SUBMIT   P50=%dms  P95=%dms\n", percentile(allSubmit, 50), percentile(allSubmit, 95))
		fmt.Printf("COMPILE  P50=%dms  P95=%dms\n", percentile(allCompile, 50), percentile(allCompile, 95))
		fmt.Printf("DOWNLOAD P50=%dms  P95=%dms\n", percentile(allDL, 50), percentile(allDL, 95))
		fmt.Printf("E2E      P50=%dms  P95=%dms  MAX=%dms\n", percentile(allE2E, 50), percentile(allE2E, 95), percentile(allE2E, 100))

		boardsSorted := make([]string, 0, len(byBoard))
		for b := range byBoard {
			boardsSorted = append(boardsSorted, b)
		}
		sort.Strings(boardsSorted)
		for _, b := range boardsSorted {
			rs := byBoard[b]
			var cs, es []int64
			for _, r := range rs {
				cs = append(cs, r.CompileMS)
				es = append(es, r.EndToEndMS)
			}
			sort.Slice(cs, func(i, j int) bool { return cs[i] < cs[j] })
			sort.Slice(es, func(i, j int) bool { return es[i] < es[j] })
			fmt.Printf("  BOARD %-20s n=%3d | compile P50=%5dms P95=%5dms | e2e P50=%6dms P95=%6dms max=%6dms\n",
				b, len(rs), percentile(cs, 50), percentile(cs, 95), percentile(es, 50), percentile(es, 95), percentile(es, 100))
		}

		if failed > 0 || len(uniqueSHAs) != succeeded {
			fmt.Fprintf(os.Stderr, "LOADTEST FAILED: failed=%d unique_sha=%d succeeded=%d\n", failed, len(uniqueSHAs), succeeded)
			_ = file.Close()
			os.Exit(1)
		}
	}
	if err := file.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
