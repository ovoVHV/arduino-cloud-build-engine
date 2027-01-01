package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNearestRank(t *testing.T) {
	vals := make([]int64, 100)
	for i := range vals {
		vals[i] = int64(i + 1)
	}
	if percentile(vals, 95) != 95 || percentile(vals[:20], 95) != 19 || percentile(vals, 50) != 50 || percentile(nil, 95) != 0 {
		t.Fatal("wrong rank")
	}
}
func TestPhases(t *testing.T) {
	for _, mode := range []string{"avr", "esp32c3_sensor", "esp32c3", "esp32", "esp32s3", "mixed100"} {
		for i := 0; i < 30; i++ {
			fqbn, code := makeSketch(mode, i, 30, "r1")
			first := phaseRequest("first", fqbn, code, false)
			if !strings.Contains(first.Files["sketch.ino"], "delay(probeDelay());") {
				t.Fatal(mode, i)
			}
			if !reflect.DeepEqual(first, phaseRequest("artifact", fqbn, code, false)) {
				t.Fatal("artifact input changed")
			}
			next := phaseRequest("cpp-edit", fqbn, code, true)
			if first.Files["probe.cpp"] == next.Files["probe.cpp"] || first.Files["sketch.ino"] != next.Files["sketch.ino"] || first.Files["probe.h"] != next.Files["probe.h"] {
				t.Fatal("unexpected edit")
			}
		}
	}
	seed := []userResult{{SHA256: "initial"}}
	for _, p := range []string{"first", "artifact", "cpp-edit", "recompile"} {
		r := userResult{CacheHit: p != "artifact", SHA256: "initial"}
		checkPhase(p, &r, seed)
		if r.Err == nil {
			t.Fatal("missed", p)
		}
	}
}

func TestLoadtestResponseValidation(t *testing.T) {
	t.Setenv("ACBE_TRAFFIC_TOKEN", "test-marker")
	for _, variant := range []string{"success", "bad-sse", "missing-header", "failed"} {
		t.Run(variant, func(t *testing.T) {
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte("bin")))
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-ACBE-Traffic-Token") != "test-marker" {
					t.Error("missing marker")
				}
				switch r.URL.Path {
				case "/v1/jobs":
					time.Sleep(4 * time.Millisecond)
					w.WriteHeader(202)
					fmt.Fprint(w, `{"job_id":"id"}`)
				case "/v1/jobs/id/events":
					if variant == "bad-sse" {
						fmt.Fprint(w, "event: succeeded\ndata: invalid\n\n")
						return
					}
					if variant == "failed" {
						fmt.Fprint(w, "event: failed\ndata: {\"status\":\"failed\"}\n\n")
						return
					}
					fmt.Fprintf(w, "event: succeeded\ndata: "+`{"status":"succeeded","created_at":"2027-01-01T00:00:00Z","started_at":"2027-01-01T00:00:01Z","firmware_size":3,"firmware_sha256":"%s"}`+"\n\n", sum)
				case "/v1/jobs/id/firmware":
					if variant != "missing-header" {
						w.Header().Set("X-Firmware-SHA256", sum)
					}
					fmt.Fprint(w, "bin")
				}
			}))
			defer ts.Close()
			tr := &http.Transport{}
			defer tr.CloseIdleConnections()
			got := runOneUser(context.Background(), newUserClient(tr), ts.URL, "", 0, submitReq{FQBN: "arduino:avr:uno"})
			if (got.Err == nil) != (variant == "success") || got.EndToEndMS <= 0 {
				t.Fatalf("%+v", got)
			}
			if got.Err == nil && (got.QueueMS != 1000 || got.SHA256 != sum) {
				t.Fatal(got)
			}
		})
	}
}

func TestCycleSessionIsolation(t *testing.T) {
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	first, second := newUserClient(tr), newUserClient(tr)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := r.Cookie("test-owner")
		if err != nil {
			http.SetCookie(w, &http.Cookie{Name: "test-owner", Value: "a", Path: "/"})
			http.Error(w, "new", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "returning", http.StatusTooManyRequests)
	}))
	defer ts.Close()
	for _, tc := range []struct {
		client *http.Client
		want   string
	}{{first, "new"}, {first, "returning"}, {second, "new"}} {
		got := runOneUser(context.Background(), tc.client, ts.URL, "", 0, submitReq{})
		if got.Err == nil || !strings.Contains(got.Err.Error(), "body="+tc.want) {
			t.Fatal("session isolation", got.Err)
		}
	}
}
