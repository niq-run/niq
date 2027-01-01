// Package mailboxtest provides a simple in-memory Mailbox implementation for
// tests. Production code must inject the real mailbox from core/runtime/mailbox.
package mailboxtest

import (
	"context"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

// Mailbox pumps the worker channel's raw event stream into Deliveries with a
// single in-flight delivery, mirroring the real mailbox's window and Idle
// meaning for tests that want a lightweight mock.
type Mailbox struct {
	ch        corebus.WorkerSideChannel
	raw       <-chan event.Event
	patcher   coreworker.ConfigPatcher
	out       chan coreworker.Delivery
	ctx       context.Context
	mu        sync.Mutex
	seq       uint64
	inFlight  uint64
	sub       []event.EventPattern
	closeOnce sync.Once
	closeErr  error
}

// New creates a Mailbox reading from ch until ctx is cancelled.
func New(ctx context.Context, ch corebus.WorkerSideChannel, patcher coreworker.ConfigPatcher) (*Mailbox, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := ch.Receive(ctx)
	if err != nil {
		return nil, err
	}
	m := &Mailbox{ch: ch, raw: raw, patcher: patcher, out: make(chan coreworker.Delivery), ctx: ctx}
	go m.pump()
	return m, nil
}

func (m *Mailbox) pump() {
	defer close(m.out)
	for {
		select {
		case <-m.ctx.Done():
			return
		case evt, ok := <-m.raw:
			if !ok {
				return
			}
			m.mu.Lock()
			m.seq++
			seq := m.seq
			m.inFlight = seq
			d := coreworker.Delivery{Event: evt, Seq: seq}
			m.mu.Unlock()
			select {
			case m.out <- d:
			case <-m.ctx.Done():
				m.mu.Lock()
				if m.inFlight == seq {
					m.inFlight = 0
				}
				m.mu.Unlock()
				return
			}
		}
	}
}

func (m *Mailbox) Receive(context.Context) (<-chan coreworker.Delivery, error) {
	return m.out, nil
}

func (m *Mailbox) Ack(seq uint64) {
	m.mu.Lock()
	if m.inFlight == seq {
		m.inFlight = 0
	}
	m.mu.Unlock()
}

func (m *Mailbox) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inFlight == 0 && len(m.raw) == 0
}

func (m *Mailbox) Subscribe(ctx context.Context, patterns []event.EventPattern) error {
	if m.patcher == nil {
		return coreworker.ErrConfigUnavailable
	}
	next := make([]event.EventPattern, len(patterns))
	copy(next, patterns)
	if err := m.patcher.PatchConfig(ctx, map[string]any{"subscribe": next}); err != nil {
		return err
	}
	m.mu.Lock()
	m.sub = next
	m.mu.Unlock()
	return nil
}

func (m *Mailbox) Close() error {
	m.closeOnce.Do(func() {
		m.closeErr = m.ch.Close()
	})
	return m.closeErr
}

var _ coreworker.Mailbox = (*Mailbox)(nil)
