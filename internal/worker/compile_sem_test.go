package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type gatedFakeCompiler struct {
	inflight atomic.Int32
	peak     atomic.Int32
	delay    time.Duration
}

func (f *gatedFakeCompiler) Compile(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error) {
	cur := f.inflight.Add(1)
	defer f.inflight.Add(-1)
	for {
		p := f.peak.Load()
		if cur <= p || f.peak.CompareAndSwap(p, cur) {
			break
		}
	}
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	fw := []byte("FW-" + in.JobID)
	sum := sha256.Sum256(fw)
	return &compiler.CompileOutput{
		JobID:         in.JobID,
		FQBN:          in.Input.FullFQBN,
		FirmwareName:  "firmware" + in.Input.Spec.Ext,
		FirmwareExt:   in.Input.Spec.Ext,
		FirmwareBytes: fw,
		FirmwareSize:  int64(len(fw)),
		SHA256:        hex.EncodeToString(sum[:]),
		CompileTime:   f.delay,
	}, nil
}

func TestSharedCompileSemCapsConcurrencyAcrossMultiplePools(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(64)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	makeEnv := func(fqbn string, pool boards.ArchPool) *bom.EnvironmentManifest {
		m := &bom.EnvironmentManifest{
			SchemaVersion:       bom.SchemaVersion,
			BaseFQBN:            fqbn,
			ArchPool:            pool,
			CoreVersion:         "1.0.0",
			ArduinoCLIVersion:   "1.0.4",
			LibraryAuditPolicy:  bom.LibraryAuditPolicy,
			LibraryExcludedDirs: bom.DefaultLibraryExcludedDirs,
		}
		d, err := bom.ComputeEnvironmentDigest(m)
		if err != nil {
			t.Fatalf("ComputeEnvironmentDigest: %v", err)
		}
		m.EnvironmentDigest = d
		return m
	}

	fc := &gatedFakeCompiler{delay: 60 * time.Millisecond}
	sharedSem := make(chan struct{}, 2) // cap at 2 simultaneous compiles across BOTH pools!

	avrAgent, err := NewAgent(Config{
		WorkerID:      "w-avr",
		ArchPool:      boards.PoolAVR,
		Slots:         4,
		LeaseDuration: 5 * time.Second,
		CompileSem:    sharedSem,
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		Compiler:      fc,
		Envs:          map[string]*bom.EnvironmentManifest{"arduino:avr:uno": makeEnv("arduino:avr:uno", boards.PoolAVR)},
	})
	if err != nil {
		t.Fatalf("NewAgent avr: %v", err)
	}
	c3Agent, err := NewAgent(Config{
		WorkerID:      "w-c3",
		ArchPool:      boards.PoolESP32RISCV,
		Slots:         4,
		LeaseDuration: 5 * time.Second,
		CompileSem:    sharedSem,
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		Compiler:      fc,
		Envs:          map[string]*bom.EnvironmentManifest{"esp32:esp32:esp32c3": makeEnv("esp32:esp32:esp32c3", boards.PoolESP32RISCV)},
	})
	if err != nil {
		t.Fatalf("NewAgent c3: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for _, ag := range []*Agent{avrAgent, c3Agent} {
		wg.Add(1)
		a := ag
		go func() {
			defer wg.Done()
			_ = a.Run(ctx)
		}()
	}

	// Submit 12 unique jobs across BOTH pools simultaneously
	var jobIDs []string
	for i := 0; i < 12; i++ {
		fqbn := "arduino:avr:uno"
		pool := boards.PoolAVR
		if i%2 == 1 {
			fqbn = "esp32:esp32:esp32c3"
			pool = boards.PoolESP32RISCV
		}
		j, _, err := repo.CreateJob(ctx, &jobs.Job{
			JobID:       fmt.Sprintf("job_sem_%02d", i),
			BaseFQBN:    fqbn,
			FullFQBN:    fqbn,
			ArchPool:    pool,
			SourceFiles: map[string]string{"sketch.ino": fmt.Sprintf("void setup(){} void loop(){delay(%d);}", i)},
			NoCache:     true,
		})
		if err != nil {
			t.Fatalf("CreateJob: %v", err)
		}
		if err := broker.PublishJob(ctx, queue.JobMessage{JobID: j.JobID, ArchPool: pool}); err != nil {
			t.Fatalf("PublishJob: %v", err)
		}
		jobIDs = append(jobIDs, j.JobID)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		done := 0
		for _, id := range jobIDs {
			j, _ := repo.GetJob(ctx, id)
			if j != nil && j.Status == jobs.StatusSucceeded {
				done++
			}
		}
		if done == len(jobIDs) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	wg.Wait()

	for _, id := range jobIDs {
		j, _ := repo.GetJob(context.Background(), id)
		if j == nil || j.Status != jobs.StatusSucceeded {
			t.Fatalf("job %s not succeeded: %+v", id, j)
		}
	}
	if peak := fc.peak.Load(); peak > 2 {
		t.Fatalf("shared CompileSem violated: peak concurrent compiles=%d, want <= 2", peak)
	}
}

func TestPriorityCompileGateOrderingAndAntiStarvation(t *testing.T) {
	gate := NewPriorityCompileGate(1, 80*time.Millisecond)
	ctx := context.Background()

	// Hold the single slot
	rel0, err := gate.Acquire(ctx, boards.PoolESP32Xtensa)
	if err != nil {
		t.Fatalf("acquire initial: %v", err)
	}

	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup

	// Enqueue slow ESP32 first, then fast AVR while slot is held
	wg.Add(2)
	go func() {
		defer wg.Done()
		rel, err := gate.Acquire(ctx, boards.PoolESP32Xtensa)
		if err != nil {
			t.Errorf("esp32 acquire: %v", err)
			return
		}
		mu.Lock()
		order = append(order, "esp32")
		mu.Unlock()
		rel()
	}()
	time.Sleep(10 * time.Millisecond)
	go func() {
		defer wg.Done()
		rel, err := gate.Acquire(ctx, boards.PoolAVR)
		if err != nil {
			t.Errorf("avr acquire: %v", err)
			return
		}
		mu.Lock()
		order = append(order, "avr")
		mu.Unlock()
		rel()
	}()
	time.Sleep(15 * time.Millisecond)

	// Release initial slot -> AVR must overtake fresh ESP32!
	rel0()
	wg.Wait()
	if len(order) != 2 || order[0] != "avr" || order[1] != "esp32" {
		t.Fatalf("expected [avr esp32] priority order, got %v", order)
	}

	// Anti-starvation check: an ESP32 waiter aged > starveWindow (80ms) must beat a brand-new AVR waiter!
	rel1, _ := gate.Acquire(ctx, boards.PoolAVR)
	order = nil
	wg.Add(2)
	go func() {
		defer wg.Done()
		rel, err := gate.Acquire(ctx, boards.PoolESP32Xtensa)
		if err != nil {
			return
		}
		mu.Lock()
		order = append(order, "aged_esp32")
		mu.Unlock()
		rel()
	}()
	time.Sleep(95 * time.Millisecond) // exceeds 80ms starveWindow!
	go func() {
		defer wg.Done()
		rel, err := gate.Acquire(ctx, boards.PoolAVR)
		if err != nil {
			return
		}
		mu.Lock()
		order = append(order, "fresh_avr")
		mu.Unlock()
		rel()
	}()
	time.Sleep(15 * time.Millisecond)
	rel1()
	wg.Wait()
	if len(order) != 2 || order[0] != "aged_esp32" || order[1] != "fresh_avr" {
		t.Fatalf("expected anti-starvation [aged_esp32 fresh_avr], got %v", order)
	}
}
