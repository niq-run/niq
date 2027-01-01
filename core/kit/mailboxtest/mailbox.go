// Package mailboxtest provides a simple in-memory Mailbox implementation for
// tests. Production code must inject the real mailbox from core/runtime/mailbox.
package mailboxtest

import (
	"context"
	"fmt"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

type queued struct {
	evt      event.Event
	internal *coreworker.InternalEvent
}

// Mailbox pumps the worker channel's raw event stream and local internal events
// into one delivery stream with a single in-flight delivery, mirroring the real
// mailbox's window and Idle meaning for tests that want a lightweight mock.
type Mailbox struct {
	ch        corebus.WorkerSideChannel
	raw       <-chan event.Event
	patcher   coreworker.ConfigPatcher
	out       chan coreworker.Delivery
	in        chan queued
	rawDone   chan struct{}
	ctx       context.Context
	mu        sync.Mutex
	seq       uint64
	inFlight  uint64
	ackCh     chan struct{}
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
	m := &Mailbox{
		ch:      ch,
		raw:     raw,
		patcher: patcher,
		out:     make(chan coreworker.Delivery),
		in:      make(chan queued, 64),
		rawDone: make(chan struct{}),
		ctx:     ctx,
		ackCh:   make(chan struct{}, 1),
	}
	go m.pumpRaw()
	go m.deliver()
	return m, nil
}

func (m *Mailbox) pumpRaw() {
	defer close(m.rawDone)
	for {
		select {
		case <-m.ctx.Done():
			return
		case evt, ok := <-m.raw:
			if !ok {
				return
			}
			select {
			case m.in <- queued{evt: evt}:
			case <-m.ctx.Done():
				return
			}
		}
	}
}

func (m *Mailbox) deliver() {
	defer close(m.out)
	for {
		var q queued
		select {
		case <-m.ctx.Done():
			return
		case <-m.rawDone:
			return
		case q = <-m.in:
		}
		m.mu.Lock()
		m.seq++
		seq := m.seq
		m.inFlight = seq
		m.mu.Unlock()
		d := coreworker.Delivery{Event: q.evt, Internal: q.internal, Seq: seq}
		select {
		case m.out <- d:
		case <-m.ctx.Done():
			m.clearFlight(seq)
			return
		case <-m.rawDone:
			m.clearFlight(seq)
			return
		}
		for {
			m.mu.Lock()
			done := m.inFlight != seq
			m.mu.Unlock()
			if done {
				break
			}
			select {
			case <-m.ackCh:
			case <-m.ctx.Done():
				m.clearFlight(seq)
				return
			case <-m.rawDone:
				m.clearFlight(seq)
				return
			}
		}
	}
}

func (m *Mailbox) clearFlight(seq uint64) {
	m.mu.Lock()
	if m.inFlight == seq {
		m.inFlight = 0
	}
	m.mu.Unlock()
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
	select {
	case m.ackCh <- struct{}{}:
	default:
	}
}

func (m *Mailbox) SubmitInternal(ctx context.Context, evt coreworker.InternalEvent) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cp := evt
	q := queued{internal: &cp}
	if err := ctx.Err(); err != nil {
		return err
	}
	if evt.BestEffort {
		select {
		case <-m.ctx.Done():
			return fmt.Errorf("mailboxtest: closed")
		default:
		}
		select {
		case m.in <- q:
			return nil
		default:
			return nil // best-effort progress may be dropped
		}
	}
	select {
	case m.in <- q:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return fmt.Errorf("mailboxtest: closed")
	}
}

func (m *Mailbox) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inFlight == 0 && len(m.in) == 0 && len(m.raw) == 0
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
