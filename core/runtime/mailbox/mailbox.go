// Package mailbox implements the runtime-owned receive endpoint of one worker
// activation. A mailbox owns the bounded FIFO, expiry filtering, the single
// in-flight delivery window and request rejection when the buffer is full. It
// does no routing, ACL or subscription filtering: those happen before an event
// reaches the channel handed to the mailbox.
package mailbox

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
)

// DefaultCapacity is the default number of events a mailbox may hold,
// including the one currently in flight.
const DefaultCapacity = 64

// DefaultRejectTimeout bounds the best-effort request.rejected reply sent when
// a request is dropped because the mailbox is full.
const DefaultRejectTimeout = 2 * time.Second

// DefaultInternalReserve is extra capacity reserved for reliable self-inbound
// completions so external backpressure cannot drop them.
const DefaultInternalReserve = 8

// ErrClosed is returned by Submit after the mailbox has closed.
var ErrClosed = errors.New("mailbox: closed")

// ErrInboundClosed is returned by Submit after inbound has been closed
// for draining.
var ErrInboundClosed = errors.New("mailbox: inbound closed")

// Config parameterizes a Mailbox.
type Config struct {
	// WorkerID is the identity used as the sender of request.rejected replies.
	WorkerID string
	// Channel is the legacy direct-transport input. Exactly one of Channel or
	// Source must be set. Close closes it.
	Channel corebus.WorkerSideChannel
	// Source is the deployment-supplied external delivery source (for example a
	// standalone local logical-inbox lease). Exactly one of Channel or Source
	// must be set.
	Source worker.ExternalSource
	// Capacity is the maximum number of external events held by the mailbox,
	// including the in-flight delivery. Zero means DefaultCapacity.
	Capacity int
	// InternalReserve is additional queue capacity reserved for reliable
	// internal completions. Zero means DefaultInternalReserve.
	InternalReserve int
	// Now supplies the clock used for ExpiresAt filtering. Nil means time.Now.
	Now func() time.Time
	// RejectTimeout bounds request.rejected sends. Zero means
	// DefaultRejectTimeout.
	RejectTimeout time.Duration
	// Logf defaults to log.Printf.
	Logf func(string, ...any)
}

// Mailbox is the concrete worker.Mailbox implementation.
type Mailbox struct {
	workerID        string
	ch              corebus.WorkerSideChannel
	source          worker.ExternalSource
	recvCtx         context.Context
	capacity        int
	internalReserve int
	now             func() time.Time
	rejectTimeout   time.Duration
	logf            func(string, ...any)

	rawCh <-chan event.Event
	out   chan worker.Delivery

	stopCh      chan struct{}
	inboundCh   chan struct{}
	inboundOnce sync.Once
	stopOnce    sync.Once
	closeChOnce sync.Once
	closeErr    error
	wake        chan struct{}
	ackWake     chan struct{}
	stateCh     chan struct{}
	wg          sync.WaitGroup
	recvCancel  context.CancelFunc

	mu                sync.Mutex
	closed            bool
	inboundClosed     bool
	queue             []queuedEvent
	inFlight          bool
	inFlightSeq       uint64
	inFlightMessageID string
	pumping           bool
	nextSeq           uint64

	droppedExpired atomic.Uint64
	droppedFull    atomic.Uint64
}

type queuedEvent struct {
	evt        event.Event
	internal   *worker.InternalEvent
	messageID  string
	receivedAt time.Time
}

var _ worker.Mailbox = (*Mailbox)(nil)
var _ worker.InternalSink = (*Mailbox)(nil)

// New creates a mailbox over cfg.Channel and starts its receive pump. The
// mailbox runs until Close is called or the injected channel closes.
func New(cfg Config) (*Mailbox, error) {
	if (cfg.Channel == nil) == (cfg.Source == nil) {
		return nil, fmt.Errorf("mailbox: exactly one of channel or source is required")
	}
	if cfg.Capacity <= 0 {
		cfg.Capacity = DefaultCapacity
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RejectTimeout <= 0 {
		cfg.RejectTimeout = DefaultRejectTimeout
	}
	if cfg.InternalReserve <= 0 {
		cfg.InternalReserve = DefaultInternalReserve
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}

	runCtx, cancel := context.WithCancel(context.Background())
	var rawCh <-chan event.Event
	if cfg.Channel != nil {
		var err error
		rawCh, err = cfg.Channel.Receive(runCtx)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("mailbox: receive: %w", err)
		}
		if rawCh == nil {
			cancel()
			return nil, fmt.Errorf("mailbox: channel returned a nil receive stream")
		}
	}

	m := &Mailbox{
		workerID:        cfg.WorkerID,
		ch:              cfg.Channel,
		source:          cfg.Source,
		recvCtx:         runCtx,
		capacity:        cfg.Capacity,
		internalReserve: cfg.InternalReserve,
		now:             cfg.Now,
		rejectTimeout:   cfg.RejectTimeout,
		logf:            cfg.Logf,
		rawCh:           rawCh,
		out:             make(chan worker.Delivery),
		stopCh:          make(chan struct{}),
		inboundCh:       make(chan struct{}),
		wake:            make(chan struct{}, 1),
		ackWake:         make(chan struct{}, 1),
		stateCh:         make(chan struct{}),
		recvCancel:      cancel,
	}
	m.wg.Add(2)
	if cfg.Source != nil {
		go m.pumpSource()
	} else {
		go m.pump()
	}
	go m.deliver()
	return m, nil
}

// Take claims the next delivery from this activation's mailbox.
func (m *Mailbox) Take(ctx context.Context) (worker.Delivery, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case d, ok := <-m.out:
		if !ok {
			return worker.Delivery{}, worker.ErrMailboxClosed
		}
		return d, nil
	case <-ctx.Done():
		return worker.Delivery{}, ctx.Err()
	}
}

// Idle reports whether the mailbox has no queued event and no in-flight
// delivery awaiting Ack. A closed mailbox with undelivered buffered events is
// not idle; once empty it is idle regardless of closure.
func (m *Mailbox) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.inFlight && len(m.queue) == 0
}

// Ack releases the next queued delivery when seq is the in-flight delivery.
// Unknown or already-acknowledged sequence numbers are ignored.
func (m *Mailbox) Ack(seq uint64) {
	m.mu.Lock()
	released := false
	messageID := ""
	if m.inFlight && m.inFlightSeq == seq {
		messageID = m.inFlightMessageID
		m.inFlight = false
		m.inFlightSeq = 0
		m.inFlightMessageID = ""
		released = true
		m.notifyLocked()
	}
	m.mu.Unlock()
	if released {
		if messageID != "" {
			m.ackSource(messageID)
		}
		select {
		case m.ackWake <- struct{}{}:
		default:
		}
	}
}

// Dropped counts events dropped by reason. Intended for tests and diagnostics.
func (m *Mailbox) Dropped() (expired, full uint64) {
	return m.droppedExpired.Load(), m.droppedFull.Load()
}

// Submit enqueues a local-only internal event. Reliable completions
// (BestEffort=false) may use the reserved capacity and wait for space with ctx;
// progress events (BestEffort=true) use the external budget and are dropped
// when full without failing the caller.
func (m *Mailbox) Submit(ctx context.Context, evt worker.InternalEvent) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return ErrClosed
		}
		if m.inboundClosed {
			m.mu.Unlock()
			return ErrInboundClosed
		}
		inFlight := 0
		if m.inFlight {
			inFlight = 1
		}
		limit := m.capacity + m.internalReserve
		if evt.BestEffort {
			limit = m.capacity
		}
		pumping := 0
		if m.pumping {
			pumping = 1
		}
		if len(m.queue)+inFlight+pumping >= limit {
			if evt.BestEffort {
				m.droppedFull.Add(1)
				m.mu.Unlock()
				return nil
			}
			ch := m.stateCh
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-m.stopCh:
				return ErrClosed
			case <-ch:
			}
			continue
		}
		cp := evt
		m.queue = append(m.queue, queuedEvent{internal: &cp, receivedAt: m.now()})
		m.notifyLocked()
		m.mu.Unlock()
		m.signalWake()
		return nil
	}
}

// notifyLocked broadcasts a state change to waiters. Caller holds m.mu.
func (m *Mailbox) notifyLocked() {
	if m.stateCh == nil {
		return
	}
	close(m.stateCh)
	m.stateCh = make(chan struct{})
}

// CloseInbound stops accepting new external and internal events while keeping
// accepted deliveries in the queue for draining. It does not close the delivery
// stream: deliver exits naturally once inbound is closed, the queue is empty
// and no delivery is in flight.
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
	m.signalWake()
}

// Drain waits until inbound is closed, all accepted events have been
// acknowledged and no delivery is in flight.
func (m *Mailbox) Drain(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return ErrClosed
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
			return ErrClosed
		case <-ch:
		}
	}
}

// Close stops the pump and delivery loop, closes the injected channel and
// closes the delivery stream. It is idempotent.
func (m *Mailbox) Close() error {
	m.stop()
	if m.ch != nil {
		m.closeChOnce.Do(func() { m.closeErr = m.ch.Close() })
	}
	m.wg.Wait()
	if m.source != nil {
		if closer, ok := m.source.(interface{ Close() error }); ok {
			if err := closer.Close(); err != nil && m.closeErr == nil {
				m.closeErr = err
			}
		}
	}
	return m.closeErr
}

func (m *Mailbox) stop() {
	m.mu.Lock()
	m.closed = true
	m.inboundClosed = true
	m.notifyLocked()
	m.mu.Unlock()
	m.inboundOnce.Do(func() { close(m.inboundCh) })
	m.stopOnce.Do(func() {
		m.recvCancel()
		close(m.stopCh)
	})
	m.signalWake()
	m.signalAck()
}

func (m *Mailbox) pump() {
	defer m.wg.Done()
	for {
		select {
		case <-m.stopCh:
			return
		case <-m.inboundCh:
			return
		case evt, ok := <-m.rawCh:
			if !ok {
				m.stop()
				return
			}
			m.accept(evt)
		}
	}
}

func (m *Mailbox) pumpSource() {
	defer m.wg.Done()
	for {
		m.mu.Lock()
		if m.closed || m.inboundClosed {
			m.mu.Unlock()
			return
		}
		inFlight := 0
		if m.inFlight {
			inFlight = 1
		}
		if len(m.queue)+inFlight >= m.capacity {
			ch := m.stateCh
			m.mu.Unlock()
			select {
			case <-m.stopCh:
				return
			case <-m.inboundCh:
				return
			case <-ch:
			}
			continue
		}
		m.pumping = true
		m.mu.Unlock()

		d, err := m.source.Take(m.recvCtx)

		m.mu.Lock()
		m.pumping = false
		if err != nil {
			m.notifyLocked()
			m.mu.Unlock()
			return
		}
		if m.closed || m.inboundClosed {
			m.notifyLocked()
			m.mu.Unlock()
			return
		}
		now := m.now()
		if d.Event.ExpiresAt > 0 && now.UnixMilli() > d.Event.ExpiresAt {
			m.droppedExpired.Add(1)
			m.notifyLocked()
			m.mu.Unlock()
			m.ackSource(d.MessageID)
			continue
		}
		receivedAt := d.ReceivedAt
		if receivedAt.IsZero() {
			receivedAt = now
		}
		m.queue = append(m.queue, queuedEvent{evt: d.Event, messageID: d.MessageID, receivedAt: receivedAt})
		m.notifyLocked()
		m.mu.Unlock()
		m.signalWake()
	}
}

func (m *Mailbox) accept(evt event.Event) {
	now := m.now()
	if evt.ExpiresAt > 0 && now.UnixMilli() > evt.ExpiresAt {
		m.droppedExpired.Add(1)
		return
	}

	m.mu.Lock()
	if m.closed || m.inboundClosed {
		m.mu.Unlock()
		return
	}
	inFlight := 0
	if m.inFlight {
		inFlight = 1
	}
	if len(m.queue)+inFlight >= m.capacity {
		m.mu.Unlock()
		m.droppedFull.Add(1)
		m.reject(evt)
		return
	}
	m.queue = append(m.queue, queuedEvent{evt: evt, receivedAt: now})
	m.notifyLocked()
	m.mu.Unlock()
	m.signalWake()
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
			m.mu.Unlock()
			select {
			case <-m.stopCh:
				return
			case <-m.wake:
			}
			continue
		}
		item := m.queue[0]
		m.queue = m.queue[1:]
		m.nextSeq++
		seq := m.nextSeq
		m.inFlight = true
		m.inFlightSeq = seq
		m.inFlightMessageID = item.messageID
		m.notifyLocked()
		m.mu.Unlock()

		d := worker.Delivery{Event: item.evt, Internal: item.internal, Seq: seq, ReceivedAt: item.receivedAt}
		select {
		case m.out <- d:
		case <-m.stopCh:
			return
		}

		for {
			m.mu.Lock()
			still := m.inFlight && m.inFlightSeq == seq
			m.mu.Unlock()
			if !still {
				break
			}
			select {
			case <-m.ackWake:
			case <-m.stopCh:
				return
			}
		}
	}
}

// reject answers a dropped request on the worker's behalf. Non-request events
// are dropped silently.
func (m *Mailbox) reject(evt event.Event) {
	if m.ch == nil || evt.RequestId == "" || evt.WorkerId == "" {
		return
	}
	m.mu.Lock()
	if m.closed || m.inboundClosed {
		m.mu.Unlock()
		return
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), m.rejectTimeout)
		defer cancel()
		reply := event.New(event.TypeRequestRejected, m.workerID, map[string]any{
			"reason": "worker mailbox is full",
		})
		reply.RequestId = evt.RequestId
		reply.TraceID = evt.TraceID
		if err := m.ch.Send(ctx, reply, evt.WorkerId); err != nil {
			m.logf("[mailbox] %s: reject request %s to %s: %v", m.workerID, evt.RequestId, evt.WorkerId, err)
		}
	}()
}

func (m *Mailbox) ackSource(messageID string) {
	if m.source == nil || messageID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.source.Ack(ctx, messageID); err != nil {
		m.logf("[mailbox] %s: ack source %s: %v", m.workerID, messageID, err)
	}
}

func (m *Mailbox) signalWake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Mailbox) signalAck() {
	select {
	case m.ackWake <- struct{}{}:
	default:
	}
}
