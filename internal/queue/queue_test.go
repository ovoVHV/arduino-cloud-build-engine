package queue

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestSubjectForPoolAndMemoryBrokerIsolationAndNakRedelivery(t *testing.T) {
	if SubjectForPool(boards.PoolAVR) != "acbe.jobs.avr" ||
		SubjectForPool(boards.PoolESP32Xtensa) != "acbe.jobs.esp32_xtensa" ||
		SubjectForPool(boards.PoolESP32RISCV) != "acbe.jobs.esp32_riscv" {
		t.Fatal("unexpected pool subjects")
	}

	b := NewMemoryBroker(16)
	defer b.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Publish one AVR job and one RISC-V job
	if err := b.PublishJob(ctx, JobMessage{JobID: "job-avr-1", ArchPool: boards.PoolAVR}); err != nil {
		t.Fatalf("publish avr: %v", err)
	}
	if err := b.PublishJob(ctx, JobMessage{JobID: "job-rv-1", ArchPool: boards.PoolESP32RISCV}); err != nil {
		t.Fatalf("publish riscv: %v", err)
	}

	// AVR subscriber must see ONLY job-avr-1, and Nak(20ms) must redeliver it cleanly!
	var avrAttempts int32
	doneAVR := make(chan struct{})
	avrCtx, avrCancel := context.WithCancel(ctx)
	go func() {
		_ = b.SubscribePool(avrCtx, boards.PoolAVR, "worker-avr", func(_ context.Context, d Delivery) error {
			if d.Message().JobID != "job-avr-1" {
				t.Errorf("pool isolation violation: AVR consumer received %+v", d.Message())
			}
			n := atomic.AddInt32(&avrAttempts, 1)
			if n == 1 {
				return d.Nak(20 * time.Millisecond)
			}
			_ = d.Ack()
			close(doneAVR)
			avrCancel()
			return nil
		})
	}()

	select {
	case <-doneAVR:
	case <-ctx.Done():
		t.Fatal("timed out waiting for AVR Nak redelivery")
	}
	if atomic.LoadInt32(&avrAttempts) != 2 {
		t.Fatalf("expected 2 deliveries (initial + Nak redelivery), got %d", avrAttempts)
	}
}

func TestCloseUnblocksPublisherAndDelayedDelivery(t *testing.T) {
	b := NewMemoryBroker(1)
	ctx := context.Background()
	m := JobMessage{ArchPool: boards.PoolAVR}
	if err := b.PublishJob(ctx, m); err != nil {
		t.Fatal(err)
	}
	d := &memoryDelivery{broker: b, msg: m}
	if err := d.Nak(time.Hour); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- b.PublishJob(ctx, m) }()
	closed := make(chan struct{})
	go func() { _ = b.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("delayed retry blocked shutdown")
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("published after close")
		}
	case <-time.After(time.Second):
		t.Fatal("full channel blocked publisher")
	}
}
