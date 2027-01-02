package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestPackRoundTrip(t *testing.T) {
	ctx := context.Background()
	p := packer{local: t.TempDir(), root: t.TempDir(), cutoff: time.Now().Add(-time.Hour)}
	local, err := bom.NewStore(p.local)
	if err != nil {
		t.Fatal(err)
	}
	objects, err := storage.NewLocalStore(p.root)
	if err != nil {
		t.Fatal(err)
	}
	env := &bom.EnvironmentManifest{SchemaVersion: 3, CoreSources: []bom.FileEntry{{Path: strings.Repeat("src/", 4096)}}}
	id, err := bom.ComputeEnvironmentDigest(env)
	if err != nil {
		t.Fatal(err)
	}
	env.EnvironmentDigest = id
	if err := local.SaveEnvironment(env); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.local, id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	key, _ := storage.BoMObjectKey(id)
	opts := storage.PutOptions{ExpectedSize: int64(len(raw)), ExpectedSHA256: sum}
	if _, err := objects.Put(ctx, key, bytes.NewReader(raw), opts); err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(p.root, "objects", key)
	original, _ := os.Stat(path)
	run := func(apply, restore bool, want int) {
		t.Helper()
		q := p
		q.apply, q.restore = apply, restore
		if err := q.run(); err != nil || q.count != want {
			t.Fatalf("apply=%t restore=%t count=%d want=%d err=%v", apply, restore, q.count, want, err)
		}
	}
	run(true, false, 0)
	p.cutoff = time.Now().Add(time.Minute)
	run(false, false, 2)
	run(true, false, 2)
	run(true, false, 0)
	a, _ := os.Stat(path)
	b, _ := os.Stat(mirror)
	if os.SameFile(a, b) || a.Size() >= original.Size() || !a.ModTime().Equal(original.ModTime()) || a.Mode() != original.Mode() {
		t.Fatal("copies, size, timestamp or mode not preserved")
	}
	if !local.VerifyFileSHA(id, sum, int64(len(raw))) || local.VerifyFileSHA(id, sum, int64(len(raw)-1)) {
		t.Fatal("packed file verification failed")
	}
	if err := local.SaveEnvironment(env); err != nil {
		t.Fatal(err)
	}
	for _, upload := range []storage.PutOptions{opts, {}} {
		if _, err := objects.Put(ctx, key, bytes.NewReader(raw), upload); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	local.HandleGetBoM(rec, httptest.NewRequest("GET", "/v1/bom/"+id, nil))
	if rec.Code != 200 || rec.Header().Get("X-BoM-Manifest-SHA256") != sum || !bytes.Equal(rec.Body.Bytes(), raw) {
		t.Fatal("HTTP representation changed")
	}
	if _, err := storage.DownloadAndVerify(ctx, objects, key, io.Discard, storage.GetOptions{ExpectedSHA256: sum, ExpectedSize: int64(len(raw))}); err != nil {
		t.Fatal(err)
	}
	run(true, true, 2)
	for _, file := range []string{path, mirror} {
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatalf("restore failed: %s %v", file, err)
		}
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", len(raw))), 0600); err != nil {
		t.Fatal(err)
	}
	p.apply = true
	if p.run() == nil {
		t.Fatal("invalid input accepted")
	}
}

// ACBE_BENCH_MANIFEST points to a representative plain JSON; both copies
// are created under b.TempDir, not in the input directory.
func BenchmarkManifestCopies(b *testing.B) {
	file := os.Getenv("ACBE_BENCH_MANIFEST")
	if file == "" {
		b.Skip("set ACBE_BENCH_MANIFEST")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		b.Fatal(err)
	}
	id := strings.TrimSuffix(filepath.Base(file), ".json")
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	ctx := context.Background()
	localDir := b.TempDir()
	local, err := bom.NewStore(localDir)
	if err != nil {
		b.Fatal(err)
	}
	root := b.TempDir()
	objects, err := storage.NewLocalStore(root)
	if err != nil {
		b.Fatal(err)
	}
	key, _ := storage.BoMObjectKey(id)
	opts := storage.PutOptions{ExpectedSize: int64(len(raw)), ExpectedSHA256: sum}
	put := func(b *testing.B) {
		if err := local.SaveBuildRaw(id, raw); err != nil {
			b.Fatal(err)
		}
		if _, err := objects.Put(ctx, key, bytes.NewReader(raw), opts); err != nil {
			b.Fatal(err)
		}
	}
	put(b)
	for _, mode := range []string{"plain", "packed"} {
		if mode == "packed" {
			p := packer{root: root, local: localDir, cutoff: time.Now().Add(time.Minute), apply: true}
			if err := p.run(); err != nil || p.count != 2 {
				b.Fatalf("pack: %d %v", p.count, err)
			}
		}
		b.Run(mode+"/verify", func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if !local.VerifyFileSHA(id, sum, int64(len(raw))) {
					b.Fatal("local verification failed")
				}
				if _, err := storage.DownloadAndVerify(ctx, objects, key, io.Discard, storage.GetOptions{}); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(mode+"/retry", func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				put(b)
			}
		})
	}
}
