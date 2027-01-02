// Package runtimegateway implements standalone's WorkerRuntimeGateway: the
// consumer of routed EventBus events that owns per-worker logical inboxes,
// activation leases/epochs and delivery into worker-runtime mailboxes. It is
// not part of the EventBus; it implements bus.EventSink and wakes/delivers
// workers through activation leases.
package runtimegateway

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

var (
	// ErrInactive reports a delivery to a worker with no active activation lease.
	// It wraps bus.ErrNotDeliverable so Router can continue to another sink.
	ErrInactive = fmt.Errorf("runtimegateway: worker has no active lease: %w", corebus.ErrNotDeliverable)
	// ErrLeaseRevoked reports use of a lease after it was released or replaced.
	ErrLeaseRevoked = errors.New("runtimegateway: lease revoked")
	// ErrQueueFull reports a logical inbox at capacity.
	ErrQueueFull = errors.New("runtimegateway: queue full")
)

const DefaultCapacity = 64

// BusHost is the minimal outbound Router surface the gateway needs.
type BusHost interface {
	HandleRequest(ctx context.Context, req corebus.Request, from string)
}

// Gateway owns one logical inbox per worker identity in the project process.
type Gateway struct {
	bus      BusHost
	capacity int
	onGone   func(workerID string)

	mu      sync.Mutex
	workers map[string]*workerInbox
}

// New creates a WorkerRuntimeGateway. onGone, when set, is called after an
// activation lease is released so presence can publish worker.gone.
func New(bus BusHost, onGone func(workerID string)) *Gateway {
	return &Gateway{
		bus:      bus,
		capacity: DefaultCapacity,
		onGone:   onGone,
		workers:  make(map[string]*workerInbox),
	}
}

func (g *Gateway) get(workerID string) *workerInbox {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.workers[workerID]
	if st == nil {
		st = &workerInbox{
			workerID: workerID,
			stateCh:  make(chan struct{}),
		}
		g.workers[workerID] = st
	}
	return st
}

// EventSender returns the event-facing outbound capability bound to workerID.
func (g *Gateway) EventSender(workerID string) corebus.EventSender {
	return &eventSender{bus: g.bus, workerID: workerID}
}

type eventSender struct {
	bus      BusHost
	workerID string
}

func (p *eventSender) Send(ctx context.Context, evt event.Event, targets ...string) error {
	if len(targets) == 0 {
		return fmt.Errorf("runtimegateway: %s: send needs at least one target", p.workerID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.bus.HandleRequest(ctx, corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{evt},
		Targets: append([]string(nil), targets...),
	}, p.workerID)
	return nil
}

func (p *eventSender) Broadcast(ctx context.Context, evt event.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.bus.HandleRequest(ctx, corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{evt},
	}, p.workerID)
	return nil
}

// Deliver implements bus.EventSink: it submits one authorized routed target
// event to the target worker's logical inbox.
func (g *Gateway) Deliver(_ context.Context, target string, evt event.Event) error {
	return g.deliver(target, evt)
}

func (g *Gateway) deliver(workerID string, evt event.Event) error {
	st := g.get(workerID)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lease == nil {
		return ErrInactive
	}
	if len(st.pending)+len(st.lease.inFlight) >= g.capacity {
		return ErrQueueFull
	}
	st.nextSeq++
	msgID := fmt.Sprintf("%s#%d", workerID, st.nextSeq)
	st.pending = append(st.pending, envelope{
		seq:        st.nextSeq,
		messageID:  msgID,
		evt:        evt,
		acceptedAt: time.Now(),
	})
	notifyLocked(st)
	return nil
}

// Online reports whether workerID currently has an active activation lease.
// It is a transitional helper for standalone API/roster diagnostics; it is not
// part of the EventBus sink contract.
func (g *Gateway) Online(workerID string) bool {
	g.mu.Lock()
	st := g.workers[workerID]
	g.mu.Unlock()
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.lease != nil
}

// OnlineWorkers returns worker ids with an active activation lease.
func (g *Gateway) OnlineWorkers() []string {
	g.mu.Lock()
	states := make([]*workerInbox, 0, len(g.workers))
	for _, st := range g.workers {
		states = append(states, st)
	}
	g.mu.Unlock()
	out := make([]string, 0, len(states))
	for _, st := range states {
		st.mu.Lock()
		if st.lease != nil {
			out = append(out, st.workerID)
		}
		st.mu.Unlock()
	}
	sort.Strings(out)
	return out
}

// OpenLease creates a new activation lease for workerID, incrementing the
// per-worker fencing epoch and replacing any previous lease.
func (g *Gateway) OpenLease(workerID string) (*Lease, error) {
	if workerID == "" {
		return nil, fmt.Errorf("runtimegateway: worker id is required")
	}
	st := g.get(workerID)
	st.mu.Lock()
	if old := st.lease; old != nil {
		st.lease = nil
		requeueInFlightLocked(st, old)
	}
	st.epoch++
	lease := &Lease{
		gateway:  g,
		inbox:    st,
		workerID: workerID,
		epoch:    st.epoch,
		inFlight: make(map[string]envelope),
	}
	st.lease = lease
	notifyLocked(st)
	st.mu.Unlock()
	return lease, nil
}

// Pending reports queued plus in-flight external events for workerID.
func (g *Gateway) Pending(workerID string) int {
	g.mu.Lock()
	st := g.workers[workerID]
	g.mu.Unlock()
	if st == nil {
		return 0
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	n := len(st.pending)
	if st.lease != nil {
		n += len(st.lease.inFlight)
	}
	return n
}

// Epoch returns the latest lease epoch assigned to workerID.
func (g *Gateway) Epoch(workerID string) uint64 {
	g.mu.Lock()
	st := g.workers[workerID]
	g.mu.Unlock()
	if st == nil {
		return 0
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.epoch
}

type workerInbox struct {
	mu sync.Mutex

	workerID string
	epoch    uint64
	lease    *Lease
	pending  []envelope
	nextSeq  uint64
	stateCh  chan struct{}
}

type envelope struct {
	seq        uint64
	messageID  string
	evt        event.Event
	acceptedAt time.Time
}

func notifyLocked(st *workerInbox) {
	close(st.stateCh)
	st.stateCh = make(chan struct{})
}

func requeueInFlightLocked(st *workerInbox, lease *Lease) {
	for _, env := range lease.inFlight {
		st.pending = append(st.pending, env)
	}
	lease.inFlight = nil
	if len(st.pending) > 1 {
		sort.SliceStable(st.pending, func(i, j int) bool { return st.pending[i].seq < st.pending[j].seq })
	}
}

// Lease is one activation's ExternalSource over a worker's logical inbox.
type Lease struct {
	gateway  *Gateway
	inbox    *workerInbox
	workerID string
	epoch    uint64
	inFlight map[string]envelope

	closeOnce sync.Once
	closeErr  error
}

var _ coreworker.ExternalSource = (*Lease)(nil)

func (l *Lease) WorkerID() string { return l.workerID }
func (l *Lease) Epoch() uint64    { return l.epoch }

func (l *Lease) Take(ctx context.Context) (coreworker.ExternalDelivery, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	st := l.inbox
	for {
		if err := ctx.Err(); err != nil {
			return coreworker.ExternalDelivery{}, err
		}
		st.mu.Lock()
		if st.lease != l {
			st.mu.Unlock()
			return coreworker.ExternalDelivery{}, ErrLeaseRevoked
		}
		if len(st.pending) > 0 {
			env := st.pending[0]
			st.pending = st.pending[1:]
			if l.inFlight == nil {
				l.inFlight = make(map[string]envelope)
			}
			l.inFlight[env.messageID] = env
			notifyLocked(st)
			st.mu.Unlock()
			return coreworker.ExternalDelivery{
				MessageID:  env.messageID,
				Event:      env.evt,
				ReceivedAt: env.acceptedAt,
			}, nil
		}
		ch := st.stateCh
		st.mu.Unlock()
		select {
		case <-ctx.Done():
			return coreworker.ExternalDelivery{}, ctx.Err()
		case <-ch:
		}
	}
}

func (l *Lease) Ack(_ context.Context, messageID string) error {
	st := l.inbox
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lease != l {
		return ErrLeaseRevoked
	}
	if _, ok := l.inFlight[messageID]; !ok {
		return nil
	}
	delete(l.inFlight, messageID)
	notifyLocked(st)
	return nil
}

// Close releases the lease and notifies activation-ended presence. It is
// idempotent; closing a superseded lease is a no-op and does not affect the
// newer activation.
func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		l.closeErr = l.gateway.releaseLease(l)
	})
	return l.closeErr
}

func (g *Gateway) releaseLease(l *Lease) error {
	st := l.inbox
	st.mu.Lock()
	if st.lease != l {
		st.mu.Unlock()
		return nil
	}
	st.lease = nil
	requeueInFlightLocked(st, l)
	notifyLocked(st)
	st.mu.Unlock()
	if g.onGone != nil {
		g.onGone(l.workerID)
	}
	return nil
}
