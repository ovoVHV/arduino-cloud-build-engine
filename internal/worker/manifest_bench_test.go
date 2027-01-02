package worker

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

// Use -benchtime=6x: each new build writes two real manifests in temporary stores.
// SDK collection is outside the timer. No queue, database or production cache is used.
func BenchmarkWorkerManifest(b *testing.B) {
	base := os.Getenv("ACBE_BENCH_SDK")
	if base == "" {
		b.Skip("set ACBE_BENCH_SDK to a provisioned SDK root")
	}
	board := os.Getenv("ACBE_BENCH_FQBN")
	if board == "" {
		board = "esp32:esp32:esp32s3"
	}
	spec, ok := boards.Lookup(board)
	if !ok {
		b.Fatal(board)
	}
	env, err := bom.CollectEnvironment(bom.CollectorOptions{
		BaseDir: base, RequirePrecompiledCore: board != boards.BluePillF103C8,
	}, spec)
	if err != nil {
		b.Fatal(err)
	}
	snap, err := bom.CaptureEnvironmentSnapshot(base, env)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Drift", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := bom.VerifyEnvironmentDrift(snap, env); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, mode := range []string{"New", "Hit"} {
		b.Run(mode, func(b *testing.B) {
			store, err := storage.NewLocalStore(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			local, err := bom.NewStore(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			a := &Agent{cfg: Config{Storage: store, BoMStore: local}}
			publish := func(i int) {
				source := fmt.Sprintf("void setup(){} void loop(){delay(%d);}", i)
				in, err := boards.ValidateAndNormalize(board, nil, source, nil)
				if err != nil {
					b.Fatal(err)
				}
				bm, err := bom.ComputeBuildManifest(env, in)
				if err != nil {
					b.Fatal(err)
				}
				if err := a.persistBuildBoM(context.Background(), bm); err != nil {
					b.Fatal(err)
				}
			}
			publish(0)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 1; i <= b.N; i++ {
				if mode == "Hit" {
					publish(0)
				} else {
					publish(i)
				}
			}
		})
	}
}
