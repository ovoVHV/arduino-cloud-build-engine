package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type Req struct {
	FQBN         string            `json:"fqbn"`
	BoardOptions map[string]string `json:"board_options,omitempty"`
	Code         string            `json:"code"`
}

type Resp struct {
	JobID        string `json:"job_id"`
	BuildHash    string `json:"build_hash"`
	EnvDigest    string `json:"env_digest"`
	Status       string `json:"status"`
	CacheHit     bool   `json:"cache_hit"`
	Coalesced    bool   `json:"coalesced"`
	QueueMs      int64  `json:"queue_ms"`
	CompileMs    int64  `json:"compile_ms"`
	TotalMs      int64  `json:"total_ms"`
	FirmwareURL  string `json:"firmware_url"`
	FirmwareSize int64  `json:"firmware_size"`
	SHA256       string `json:"sha256"`
	Error        string `json:"error"`
}

func makeSketch(kind string, variant int) string {
	switch kind {
	case "avr":
		return fmt.Sprintf(`#define STUDENT_ID %d
#define BLINK_DELAY_MS %d
void setup() {
  pinMode(LED_BUILTIN, OUTPUT);
  Serial.begin(115200);
  Serial.println("AVR_USER_" + String(STUDENT_ID));
}
void loop() {
  digitalWrite(LED_BUILTIN, HIGH);
  delay(BLINK_DELAY_MS);
  digitalWrite(LED_BUILTIN, LOW);
  delay(BLINK_DELAY_MS + %d);
}
`, variant, 100+(variant%500), variant%50)
	case "esp32-wifi":
		return fmt.Sprintf(`#include <Arduino.h>
#include <WiFi.h>
#include <HTTPClient.h>

#define STUDENT_ID %d
#define BLINK_MS %d
#define GPIO_PIN %d

const char* DEVICE_ID = "esp32-user-%d";

void setup() {
  Serial.begin(115200);
  pinMode(GPIO_PIN, OUTPUT);
  WiFi.mode(WIFI_STA);
  Serial.printf("%%s id=%%d\n", DEVICE_ID, STUDENT_ID);
}

void loop() {
  digitalWrite(GPIO_PIN, (millis() / BLINK_MS) & 1);
  if (WiFi.status() == WL_CONNECTED) {
    HTTPClient http;
    http.begin("http://example.com/ping/%d");
    http.end();
  }
  delay(BLINK_MS);
}
`, variant, 200+(variant%800), 2+(variant%3), variant, variant)
	default: // esp32-blink
		return fmt.Sprintf(`#include <Arduino.h>

#define STUDENT_ID %d
#define DELAY_MS %d
const char* TAG = "esp32-blink-%d";

void setup() {
  Serial.begin(115200);
  pinMode(2, OUTPUT);
  Serial.printf("%%s #%%d\n", TAG, STUDENT_ID);
}

void loop() {
  digitalWrite(2, !digitalRead(2));
  delay(DELAY_MS);
}
`, variant, 100+(variant%900), variant)
	}
}

func pct(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func sortedNonNeg(vals []int64) []int64 {
	out := make([]int64, 0, len(vals))
	for _, v := range vals {
		if v >= 0 {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func main() {
	baseURL := flag.String("url", "http://127.0.0.1:18080", "server URL")
	fqbn := flag.String("fqbn", "esp32:esp32:esp32", "FQBN")
	sketchKind := flag.String("sketch", "esp32-blink", "avr | esp32-blink | esp32-wifi")
	total := flag.Int("total", 20, "total user requests")
	concurrency := flag.Int("concurrency", 20, "simultaneous users")
	unique := flag.Int("unique", 20, "number of unique code variants (modulo)")
	offset := flag.Int("offset", 0, "variant ID offset to avoid prior cache")
	download := flag.Bool("download", true, "download and verify firmware SHA256")
	flag.Parse()

	transport := &http.Transport{
		MaxIdleConns:        *concurrency + 64,
		MaxIdleConnsPerHost: *concurrency + 64,
		MaxConnsPerHost:     *concurrency + 64,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   30 * time.Minute,
	}

	var okCount, errCount, cacheHits, coalescedHits, dlOK, dlBytes atomic.Int64
	latencies := make([]int64, *total)
	queueMs := make([]int64, *total)
	compileMs := make([]int64, *total)
	dlLatencies := make([]int64, *total)
	for i := range latencies {
		latencies[i] = -1
		queueMs[i] = -1
		compileMs[i] = -1
		dlLatencies[i] = -1
	}
	uniqueHashes := sync.Map{}
	var uniqueHashCount atomic.Int64
	var firstErr sync.Once

	sem := make(chan struct{}, *concurrency)
	var wg sync.WaitGroup
	t0 := time.Now()

	for i := 0; i < *total; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()

			variant := *offset + (idx % *unique)
			payload, _ := json.Marshal(Req{
				FQBN: *fqbn,
				Code: makeSketch(*sketchKind, variant),
			})

			reqStart := time.Now()
			resp, err := client.Post(*baseURL+"/v1/builds", "application/json", bytes.NewReader(payload))
			if err != nil {
				errCount.Add(1)
				firstErr.Do(func() { fmt.Printf("FIRST ERR (post): %v\n", err) })
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()

			if resp.StatusCode != 200 {
				errCount.Add(1)
				firstErr.Do(func() { fmt.Printf("FIRST ERR (status %d): %s\n", resp.StatusCode, string(body)) })
				return
			}

			var br Resp
			if err := json.Unmarshal(body, &br); err != nil || br.Status != "done" {
				errCount.Add(1)
				firstErr.Do(func() { fmt.Printf("FIRST ERR (build): %s\n", string(body)) })
				return
			}
			if br.CacheHit {
				cacheHits.Add(1)
			}
			if br.Coalesced {
				coalescedHits.Add(1)
			}
			if br.BuildHash != "" {
				if _, loaded := uniqueHashes.LoadOrStore(br.BuildHash, struct{}{}); !loaded {
					uniqueHashCount.Add(1)
				}
			}
			queueMs[idx] = br.QueueMs
			compileMs[idx] = br.CompileMs

			if *download && br.FirmwareURL != "" {
				dlStart := time.Now()
				dlResp, err := client.Get(*baseURL + br.FirmwareURL)
				if err != nil {
					errCount.Add(1)
					firstErr.Do(func() { fmt.Printf("FIRST ERR (dl): %v\n", err) })
					return
				}
				fwData, err := io.ReadAll(dlResp.Body)
				dlResp.Body.Close()
				if err != nil || dlResp.StatusCode != 200 {
					errCount.Add(1)
					firstErr.Do(func() { fmt.Printf("FIRST ERR (dl status): %v %d\n", err, dlResp.StatusCode) })
					return
				}
				sum := sha256.Sum256(fwData)
				gotHex := hex.EncodeToString(sum[:])
				if br.SHA256 != "" && gotHex != br.SHA256 {
					errCount.Add(1)
					firstErr.Do(func() { fmt.Printf("FIRST ERR (sha mismatch): got %s want %s\n", gotHex, br.SHA256) })
					return
				}
				dlLatencies[idx] = time.Since(dlStart).Milliseconds()
				dlOK.Add(1)
				dlBytes.Add(int64(len(fwData)))
			}

			latencies[idx] = time.Since(reqStart).Milliseconds()
			okCount.Add(1)
		}(i)
	}
	wg.Wait()
	wall := time.Since(t0)

	sLat := sortedNonNeg(latencies)
	sQ := sortedNonNeg(queueMs)
	sC := sortedNonNeg(compileMs)
	sDL := sortedNonNeg(dlLatencies)

	fmt.Printf("=== LOADTEST SUMMARY ===\n")
	fmt.Printf("FQBN=%s Sketch=%s Total=%d Concurrency=%d UniqueReq=%d UniqueHashes=%d\n",
		*fqbn, *sketchKind, *total, *concurrency, *unique, uniqueHashCount.Load())
	fmt.Printf("WallTime=%.2fs | OK=%d Err=%d | CacheHits=%d Coalesced=%d\n",
		wall.Seconds(), okCount.Load(), errCount.Load(), cacheHits.Load(), coalescedHits.Load())
	fmt.Printf("Throughput=%.2f req/s | Downloaded=%d (%.2f MB, %.2f MB/s)\n",
		float64(okCount.Load())/wall.Seconds(), dlOK.Load(),
		float64(dlBytes.Load())/(1024*1024),
		float64(dlBytes.Load())/(1024*1024)/wall.Seconds())
	fmt.Printf("E2E Latency (ms):     P50=%d P90=%d P95=%d P99=%d Max=%d\n",
		pct(sLat, 0.50), pct(sLat, 0.90), pct(sLat, 0.95), pct(sLat, 0.99), pct(sLat, 1.0))
	fmt.Printf("Queue Wait (ms):      P50=%d P95=%d P99=%d Max=%d\n",
		pct(sQ, 0.50), pct(sQ, 0.95), pct(sQ, 0.99), pct(sQ, 1.0))
	fmt.Printf("Compile Time (ms):    P50=%d P95=%d P99=%d Max=%d\n",
		pct(sC, 0.50), pct(sC, 0.95), pct(sC, 0.99), pct(sC, 1.0))
	if len(sDL) > 0 {
		fmt.Printf("Download Latency(ms): P50=%d P95=%d Max=%d\n",
			pct(sDL, 0.50), pct(sDL, 0.95), pct(sDL, 1.0))
	}
}
