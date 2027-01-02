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

const (
	capacity        = 64
	internalReserve = 8
)

// Mailbox pumps the worker channel's raw event stream and local internal events
// into one delivery stream with a single in-flight delivery, mirroring the real
// mailbox's window and Idle meaning for tests that want a lightweight mock.
type Mailbox struct {
	ch      corebus.WorkerSideChannel
	raw     <-chan event.Event
	patcher coreworker.ConfigPatcher
	out     chan coreworker.Delivery
	ctx     context.Context

	mu            sync.Mutex
	queue         []queued
	inboundClosed bool
	closed        bool
	inFlight      bool
	inFlightSeq   uint64
	seq           uint64
	stateCh       chan struct{}
	sub           []event.EventPattern

	stopCh      chan struct{}
	inboundCh   chan struct{}
	inboundOnce sync.Once
	stopOnce    sync.Once
	closeOnce   sync.Once
	closeErr    error
	wg          sync.WaitGroup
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
		ch:        ch,
		raw:       raw,
		patcher:   patcher,
		out:       make(chan coreworker.Delivery),
		ctx:       ctx,
		stateCh:   make(chan struct{}),
		stopCh:    make(chan struct{}),
		inboundCh: make(chan struct{}),
	}
	m.wg.Add(2)
	go m.pumpRaw()
	go m.deliver()
	return m, nil
}

func (m *Mailbox) notifyLocked() {
	close(m.stateCh)
	m.stateCh = make(chan struct{})
}

func (m *Mailbox) pumpRaw() {
	defer m.wg.Done()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-m.inboundCh:
			return
		case evt, ok := <-m.raw:
			if !ok {
				return
			}
			m.mu.Lock()
			if m.closed || m.inboundClosed {
				m.mu.Unlock()
				return
			}
			m.queue = append(m.queue, queued{evt: evt})
			m.notifyLocked()
			m.mu.Unlock()
		}
	}
}

func (m *Mailbox) deliver() {
	defer m.wg.Done()
	defer close(m.out)
	for {
		m.mu.Lock()
		if m.closed || (m.inboundClosed && !m.inFlight && len(m.queue) == 0) {
			m.mu.Unlock()
			return
		}
		if m.inFlight || len(m.queue) == 0 {
			ch := m.stateCh
			m.mu.Unlock()
			select {
			case <-m.ctx.Done():
				return
			case <-m.stopCh:
				return
			case <-ch:
			}
			continue
		}
		q := m.queue[0]
		m.queue = m.queue[1:]
		m.seq++
		seq := m.seq
		m.inFlight = true
		m.inFlightSeq = seq
		m.notifyLocked()
		m.mu.Unlock()

		d := coreworker.Delivery{Event: q.evt, Internal: q.internal, Seq: seq}
		select {
		case m.out <- d:
		case <-m.ctx.Done():
			m.clearFlight(seq)
			return
		case <-m.stopCh:
			m.clearFlight(seq)
			return
		}

		for {
			m.mu.Lock()
			still := m.inFlight && m.inFlightSeq == seq
			ch := m.stateCh
			m.mu.Unlock()
			if !still {
				break
			}
			select {
			case <-m.ctx.Done():
				m.clearFlight(seq)
				return
			case <-m.stopCh:
				m.clearFlight(seq)
				return
			case <-ch:
			}
		}
	}
}

func (m *Mailbox) clearFlight(seq uint64) {
	m.mu.Lock()
	if m.inFlight && m.inFlightSeq == seq {
		m.inFlight = false
		m.inFlightSeq = 0
		m.notifyLocked()
	}
	m.mu.Unlock()
}

func (m *Mailbox) Receive(context.Context) (<-chan coreworker.Delivery, error) {
	return m.out, nil
}

func (m *Mailbox) Ack(seq uint64) {
	m.mu.Lock()
	if m.inFlight && m.inFlightSeq == seq {
		m.inFlight = false
		m.inFlightSeq = 0
		m.notifyLocked()
	}
	m.mu.Unlock()
}

func (m *Mailbox) SubmitInternal(ctx context.Context, evt coreworker.InternalEvent) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cp := evt
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return fmt.Errorf("mailboxtest: closed")
		}
		if m.inboundClosed {
			m.mu.Unlock()
			return fmt.Errorf("mailboxtest: inbound closed")
		}
		inFlight := 0
		if m.inFlight {
			inFlight = 1
		}
		limit := capacity + internalReserve
		if evt.BestEffort {
			limit = capacity
		}
		if len(m.queue)+inFlight >= limit {
			if evt.BestEffort {
				m.mu.Unlock()
				return nil
			}
			ch := m.stateCh
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-m.ctx.Done():
				return fmt.Errorf("mailboxtest: closed")
			case <-m.stopCh:
				return fmt.Errorf("mailboxtest: closed")
			case <-ch:
			}
			continue
		}
		m.queue = append(m.queue, queued{internal: &cp})
		m.notifyLocked()
		m.mu.Unlock()
		return nil
	}
}

func (m *Mailbox) CloseInbound() {
	m.mu.Lock()
	if m.inboundClosed {
		m.mu.Unlock()
		return
	}
	m.inboundClosed = true
	m.notifyLocked()
	m.mu.Unlock()
	m.inboundOnce.Do(func() { close(m.inboundCh) })
}

func (m *Mailbox) Drain(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return fmt.Errorf("mailboxtest: closed")
		}
		if m.inboundClosed && !m.inFlight && len(m.queue) == 0 {
			m.mu.Unlock()
			return nil
		}
		ch := m.stateCh
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.stopCh:
			return fmt.Errorf("mailboxtest: closed")
		case <-ch:
		}
	}
}

func (m *Mailbox) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.inFlight && len(m.queue) == 0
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
		m.mu.Lock()
		m.closed = true
		m.inboundClosed = true
		m.notifyLocked()
		m.mu.Unlock()
		m.inboundOnce.Do(func() { close(m.inboundCh) })
		m.stopOnce.Do(func() { close(m.stopCh) })
		m.closeErr = m.ch.Close()
		m.wg.Wait()
	})
	return m.closeErr
}

var _ coreworker.Mailbox = (*Mailbox)(nil)
