package queue

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// MemoryBroker is an in-process, concurrency-safe Broker for unit/integration tests
// supporting isolated per-ArchPool channels, Ack, delayed Nak redelivery, InProgress, and Term.
type MemoryBroker struct {
	mu       sync.Mutex
	closed   bool
	done     chan struct{}
	channels map[boards.ArchPool]chan JobMessage
	wg       sync.WaitGroup
}

func NewMemoryBroker(bufferSize int) *MemoryBroker {
	if bufferSize <= 0 {
		bufferSize = 1024
	}
	return &MemoryBroker{
		done: make(chan struct{}),
		channels: map[boards.ArchPool]chan JobMessage{
			boards.PoolAVR:         make(chan JobMessage, bufferSize),
			boards.PoolExtended:    make(chan JobMessage, bufferSize),
			boards.PoolSTM32:       make(chan JobMessage, bufferSize),
			boards.PoolESP32Xtensa: make(chan JobMessage, bufferSize),
			boards.PoolESP32RISCV:  make(chan JobMessage, bufferSize),
		},
	}
}

func (b *MemoryBroker) EnsureStreams(_ context.Context) error { return nil }

func (b *MemoryBroker) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return errors.New("queue: memory broker closed")
	}
	return nil
}

func (b *MemoryBroker) channelFor(pool boards.ArchPool) (chan JobMessage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("queue: broker closed")
	}
	ch, ok := b.channels[pool]
	if !ok {
		ch = make(chan JobMessage, 1024)
		b.channels[pool] = ch
	}
	return ch, nil
}

func (b *MemoryBroker) PublishJob(ctx context.Context, msg JobMessage) error {
	ch, err := b.channelFor(msg.ArchPool)
	if err != nil {
		return err
	}
	if msg.EnqueuedAt.IsZero() {
		msg.EnqueuedAt = time.Now().UTC()
	}
	select {
	case ch <- msg:
		return nil
	case <-b.done:
		return errors.New("queue: broker closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

type memoryDelivery struct {
	broker *MemoryBroker
	msg    JobMessage
	mu     sync.Mutex
	done   bool
}

func (d *memoryDelivery) Message() JobMessage { return d.msg }

func (d *memoryDelivery) Ack() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = true
	return nil
}

func (d *memoryDelivery) Term() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = true
	return nil
}

func (d *memoryDelivery) InProgress() error { return nil }

func (d *memoryDelivery) Nak(delay time.Duration) error {
	d.mu.Lock()
	if d.done {
		d.mu.Unlock()
		return nil
	}
	d.done = true
	d.mu.Unlock()

	d.broker.mu.Lock()
	if d.broker.closed {
		d.broker.mu.Unlock()
		return errors.New("queue: broker closed")
	}
	d.broker.wg.Add(1)
	d.broker.mu.Unlock()
	go func() {
		defer d.broker.wg.Done()
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-d.broker.done:
				return
			}
		}
		_ = d.broker.PublishJob(context.Background(), d.msg)
	}()
	return nil
}

// SubscribePool consumes messages for pool until ctx is cancelled or Close is called.
func (b *MemoryBroker) SubscribePool(ctx context.Context, pool boards.ArchPool, _ string, handler func(context.Context, Delivery) error) error {
	ch, err := b.channelFor(pool)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.done:
			return nil
		case msg := <-ch:
			select {
			case <-b.done:
				return nil
			default:
			}
			del := &memoryDelivery{broker: b, msg: msg}
			if err := handler(ctx, del); err != nil {
				// If handler did not explicitly Ack/Term/Nak, redeliver after brief backoff.
				del.mu.Lock()
				alreadySettled := del.done
				del.mu.Unlock()
				if !alreadySettled {
					_ = del.Nak(100 * time.Millisecond)
				}
			}
		}
	}
}

func (b *MemoryBroker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	// Publishers may already be blocked on a full channel. Signal them
	// separately instead of closing a channel they may still send to.
	close(b.done)
	b.mu.Unlock()
	b.wg.Wait()
	return nil
}
