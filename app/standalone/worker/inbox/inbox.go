// Package inbox implements standalone's in-process logical inbox and activation
// lease dispatcher. It is a deployment-owned ingress/delivery component, not a
// core protocol: the bus routes authorized target events to its endpoints and
// each activation mailbox consumes them through worker.ExternalSource.
package inbox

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
	ErrInactive = errors.New("standalone inbox: worker has no active lease")
	// ErrLeaseRevoked reports use of a lease after it was released or replaced.
	ErrLeaseRevoked = errors.New("standalone inbox: lease revoked")
	// ErrQueueFull reports a logical inbox at capacity.
	ErrQueueFull = errors.New("standalone inbox: queue full")
)

const DefaultCapacity = 64

// BusHost is the minimal bus-side surface the dispatcher needs: submit a
// worker's outbound request and register/unregister its internal delivery
// endpoint.
type BusHost interface {
	HandleRequest(ctx context.Context, req corebus.Request, from string)
	ConnectEndpoint(workerID string, deliver func(context.Context, event.Event) error) error
	DisconnectEndpoint(workerID string)
}

// Dispatcher owns one logical inbox per worker identity in the project process.
type Dispatcher struct {
	bus      BusHost
	capacity int

	mu      sync.Mutex
	workers map[string]*workerInbox
}

func New(bus BusHost) *Dispatcher {
	return &Dispatcher{
		bus:      bus,
		capacity: DefaultCapacity,
		workers:  make(map[string]*workerInbox),
	}
}

func (d *Dispatcher) get(workerID string) *workerInbox {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.workers[workerID]
	if st == nil {
		st = &workerInbox{
			workerID: workerID,
			stateCh:  make(chan struct{}),
		}
		d.workers[workerID] = st
	}
	return st
}

// EgressPort returns the transport-neutral outbound port bound to workerID.
func (d *Dispatcher) EgressPort(workerID string) corebus.WorkerEgressPort {
	return &egressPort{bus: d.bus, workerID: workerID}
}

type egressPort struct {
	bus      BusHost
	workerID string
}

func (p *egressPort) Send(ctx context.Context, evt event.Event, targets ...string) error {
	if len(targets) == 0 {
		return fmt.Errorf("standalone inbox: %s: send needs at least one target", p.workerID)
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

func (p *egressPort) Broadcast(ctx context.Context, evt event.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.bus.HandleRequest(ctx, corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{evt},
	}, p.workerID)
	return nil
}

// OpenLease creates a new activation lease for workerID, incrementing the
// per-worker fencing epoch and replacing any previous lease. The worker becomes
// an online internal bus endpoint until the lease is closed.
func (d *Dispatcher) OpenLease(workerID string) (*Lease, error) {
	if workerID == "" {
		return nil, fmt.Errorf("standalone inbox: worker id is required")
	}
	st := d.get(workerID)
	st.mu.Lock()
	if old := st.lease; old != nil {
		st.lease = nil
		requeueInFlightLocked(st, old)
	}
	st.epoch++
	lease := &Lease{
		dispatcher: d,
		inbox:      st,
		workerID:   workerID,
		epoch:      st.epoch,
		inFlight:   make(map[string]envelope),
	}
	st.lease = lease
	notifyLocked(st)
	st.mu.Unlock()

	if err := d.bus.ConnectEndpoint(workerID, func(ctx context.Context, evt event.Event) error {
		return d.Deliver(workerID, evt)
	}); err != nil {
		st.mu.Lock()
		if st.lease == lease {
			st.lease = nil
			notifyLocked(st)
		}
		st.mu.Unlock()
		return nil, fmt.Errorf("standalone inbox: open endpoint %s: %w", workerID, err)
	}
	return lease, nil
}

// Deliver submits one authorized external event to workerID's logical inbox.
// It is called by the bus endpoint registered for an active lease.
func (d *Dispatcher) Deliver(workerID string, evt event.Event) error {
	st := d.get(workerID)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lease == nil {
		return ErrInactive
	}
	if len(st.pending)+len(st.lease.inFlight) >= d.capacity {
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

// Pending reports queued plus in-flight external events for workerID.
func (d *Dispatcher) Pending(workerID string) int {
	d.mu.Lock()
	st := d.workers[workerID]
	d.mu.Unlock()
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
func (d *Dispatcher) Epoch(workerID string) uint64 {
	d.mu.Lock()
	st := d.workers[workerID]
	d.mu.Unlock()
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
// Its epoch fences stale Take/Ack calls after release or replacement.
type Lease struct {
	dispatcher *Dispatcher
	inbox      *workerInbox
	workerID   string
	epoch      uint64
	inFlight   map[string]envelope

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
		// Idempotent for duplicate/stale same-epoch acknowledgements.
		return nil
	}
	delete(l.inFlight, messageID)
	notifyLocked(st)
	return nil
}

// Close releases the lease. It is idempotent; calling it on a lease that was
// already superseded by a newer epoch is a no-op and does not disturb the new
// endpoint.
func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		l.closeErr = l.dispatcher.releaseLease(l)
	})
	return l.closeErr
}

func (d *Dispatcher) releaseLease(l *Lease) error {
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
	d.bus.DisconnectEndpoint(l.workerID)
	return nil
}
