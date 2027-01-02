package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPackedManifestRetention(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		body string
		keep bool
	}{
		{`{"schema_version":3,"environment_digest":"abc"}`, true},
		{`{"schema_version":3,"environment_digest":"env","build_hash":"abc"}`, false},
		{`{"schema_version":3,"environment_digest":"env","build_hash":"def"}`, true},
		{`{"schema_version":3}`, true},
	} {
		path := filepath.Join(dir, "abc.json")
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		z.Write([]byte(tc.body))
		z.Close()
		for _, truncate := range []int{0, 1} {
			if err := os.WriteFile(path, buf.Bytes()[:buf.Len()-truncate], 0600); err != nil {
				t.Fatal(err)
			}
			if isEnvironmentBoMFile(path) != (tc.keep || truncate == 1) {
				t.Fatalf("incorrect retention for %s (truncated=%d)", tc.body, truncate)
			}
		}
	}
}

func TestSweepLocalStore_PreservesLiveFreshAndEnvBoM(t *testing.T) {
	root := t.TempDir()
	wf := func(rel, body string, age time.Duration) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		_ = os.Chtimes(p, ts, ts)
		return p
	}

	liveKey := "artifacts/v3/aa/aaaa/firmware.merged.bin"
	deadKey := "artifacts/v3/bb/bbbb/firmware.merged.bin"
	freshKey := "artifacts/v3/cc/cccc/firmware.merged.bin"

	liveObj := wf("objects/"+liveKey, "LIVEFW", 2*time.Hour)
	liveMeta := wf("meta/"+liveKey+".meta.json", `{"key":"live"}`, 2*time.Hour)
	deadObj := wf("objects/"+deadKey, "DEADFW1234", 2*time.Hour)
	deadMeta := wf("meta/"+deadKey+".meta.json", `{"key":"dead"}`, 2*time.Hour)
	freshObj := wf("objects/"+freshKey, "FRESH", 1*time.Minute)
	orphanMeta := wf("meta/artifacts/v3/dd/dddd/firmware.hex.meta.json", `{"key":"orphan"}`, 2*time.Hour)
	staleTmp := wf(".tmp/stage-123", "TMPDATA", 2*time.Hour)
	freshTmp := wf(".tmp/stage-456", "TMPNEW", 1*time.Minute)

	envBoM := wf("objects/bom/v3/e1/e111.json", `{"schema_version":3,"kind":"environment","environment_digest":"e111"}`, 48*time.Hour)
	liveBuildBoM := wf("objects/bom/v3/a1/a111.json", `{"schema_version":3,"kind":"build","build_hash":"a111","environment_digest":"e111"}`, 48*time.Hour)
	deadBuildBoM := wf("objects/bom/v3/b1/b111.json", `{"schema_version":3,"kind":"build","build_hash":"b111","environment_digest":"e111"}`, 48*time.Hour)
	deadBuildBoMMeta := wf("meta/bom/v3/b1/b111.json.meta.json", `{"key":"bom"}`, 48*time.Hour)

	refs := &liveRefs{
		ArtifactKeys: map[string]bool{liveKey: true},
		BuildHashes:  map[string]bool{"a111": true},
		EnvDigests:   map[string]bool{},
	}
	cutoff := time.Now().Add(-15 * time.Minute)

	// Dry-run must leave every file intact while reporting accurate counts.
	dryStats := &gcStats{}
	if err := sweepLocalStore(root, refs, cutoff, true, dryStats); err != nil {
		t.Fatalf("dry-run sweep: %v", err)
	}
	if dryStats.ArtifactsDeleted != 1 || dryStats.BoMsDeleted != 1 || dryStats.MetaDeleted != 3 || dryStats.TmpFilesDeleted != 1 {
		t.Fatalf("unexpected dry-run stats: %+v", dryStats)
	}
	if _, err := os.Stat(deadObj); err != nil {
		t.Fatalf("dry-run must not delete deadObj: %v", err)
	}

	// Real sweep deletes only unreferenced expired artifacts, build BoMs, orphan metas, and stale tmp files.
	realStats := &gcStats{}
	if err := sweepLocalStore(root, refs, cutoff, false, realStats); err != nil {
		t.Fatalf("real sweep: %v", err)
	}
	if realStats.ArtifactsDeleted != 1 || realStats.BoMsDeleted != 1 || realStats.MetaDeleted != 3 || realStats.TmpFilesDeleted != 1 {
		t.Fatalf("unexpected real stats: %+v", realStats)
	}
	for _, mustKeep := range []string{liveObj, liveMeta, freshObj, freshTmp, envBoM, liveBuildBoM} {
		if _, err := os.Stat(mustKeep); err != nil {
			t.Fatalf("expected file to be preserved: %s (%v)", mustKeep, err)
		}
	}
	for _, mustDrop := range []string{deadObj, deadMeta, orphanMeta, staleTmp, deadBuildBoM, deadBuildBoMMeta} {
		if _, err := os.Stat(mustDrop); !os.IsNotExist(err) {
			t.Fatalf("expected file to be removed: %s", mustDrop)
		}
	}
}
