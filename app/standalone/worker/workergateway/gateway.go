// Package workergateway implements standalone's WorkerGateway: the post office
// that owns per-worker mail queues, activation leases/epochs (coordinated with
// the local Directory) and delivery into worker-runtime inboxes. It is not an
// EventBus: it receives already-routed target events as a bus.EventSink and
// exposes activation-scoped ExternalSource leases to worker runtimes.
package workergateway

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/niq-run/niq/app/standalone/worker/directoryregistry"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

var (
	// ErrInactive reports a delivery to a worker with no active activation lease.
	// It wraps bus.ErrNotDeliverable so Router can continue to another sink.
	ErrInactive = fmt.Errorf("workergateway: worker has no active lease: %w", corebus.ErrNotDeliverable)
	// ErrLeaseRevoked reports use of a lease after it was released or replaced.
	ErrLeaseRevoked = errors.New("workergateway: lease revoked")
	// ErrQueueFull reports a mail queue at capacity.
	ErrQueueFull = errors.New("workergateway: queue full")
)

const DefaultCapacity = 64

// Config wires a WorkerGateway.
type Config struct {
	// Directory is the activation/lease/epoch authority. When nil, a local
	// standalone directory is created automatically.
	Directory coreworker.Directory
	// Capacity bounds each worker's pending + in-flight mail queue. Zero uses
	// DefaultCapacity.
	Capacity int
	// LeaseTTL controls activation lease expiry in Directory. Zero means a local
	// standalone owner does not expire.
	LeaseTTL time.Duration
	// OnGone is called after an activation lease is released so presence can
	// publish worker.gone. The gateway does not call Router directly.
	OnGone func(workerID string)
}

// WorkerGateway owns one MailQueue per worker identity in the project process.
type WorkerGateway struct {
	directory coreworker.Directory
	capacity  int
	leaseTTL  time.Duration
	onGone    func(workerID string)

	mu      sync.Mutex
	workers map[string]*MailQueue
}

// New creates a WorkerGateway.
func New(cfg Config) *WorkerGateway {
	if cfg.Directory == nil {
		cfg.Directory = directoryregistry.New(directoryregistry.Config{})
	}
	capacity := cfg.Capacity
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &WorkerGateway{
		directory: cfg.Directory,
		capacity:  capacity,
		leaseTTL:  cfg.LeaseTTL,
		onGone:    cfg.OnGone,
		workers:   make(map[string]*MailQueue),
	}
}

// Directory exposes the activation/lease authority backing this gateway.
func (g *WorkerGateway) Directory() coreworker.Directory { return g.directory }

func (g *WorkerGateway) get(workerID string) *MailQueue {
	g.mu.Lock()
	defer g.mu.Unlock()
	q := g.workers[workerID]
	if q == nil {
		q = newMailQueue(workerID, g.capacity)
		g.workers[workerID] = q
	}
	return q
}

// Deliver implements bus.EventSink: it submits one authorized routed target
// event to the target worker's MailQueue.
func (g *WorkerGateway) Deliver(ctx context.Context, target string, evt event.Event) error {
	return g.deliver(ctx, target, evt)
}

func (g *WorkerGateway) deliver(ctx context.Context, workerID string, evt event.Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	q := g.get(workerID)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lease == nil {
		return ErrInactive
	}
	if owner, ok, _ := g.directory.Lookup(ctx, workerID); !ok || owner.Epoch != q.lease.epoch {
		return ErrInactive
	}
	if len(q.pending)+len(q.lease.inFlight) >= q.capacity {
		return ErrQueueFull
	}
	q.nextSeq++
	msgID := fmt.Sprintf("%s#%d", workerID, q.nextSeq)
	q.pending = append(q.pending, envelope{
		seq:        q.nextSeq,
		messageID:  msgID,
		evt:        evt,
		acceptedAt: time.Now(),
	})
	notifyLocked(q)
	return nil
}

// Online reports whether workerID has an active activation lease in both the
// local queue cache and the Directory authority.
func (g *WorkerGateway) Online(workerID string) bool {
	g.mu.Lock()
	q := g.workers[workerID]
	g.mu.Unlock()
	if q == nil {
		return false
	}
	q.mu.Lock()
	lease := q.lease
	q.mu.Unlock()
	if lease == nil {
		return false
	}
	owner, ok, _ := g.directory.Lookup(context.Background(), workerID)
	return ok && owner.Epoch == lease.epoch
}

// OnlineWorkers returns worker ids with an active activation lease.
func (g *WorkerGateway) OnlineWorkers() []string {
	g.mu.Lock()
	queues := make([]*MailQueue, 0, len(g.workers))
	for _, q := range g.workers {
		queues = append(queues, q)
	}
	g.mu.Unlock()
	out := make([]string, 0, len(queues))
	for _, q := range queues {
		q.mu.Lock()
		lease := q.lease
		q.mu.Unlock()
		if lease == nil {
			continue
		}
		owner, ok, _ := g.directory.Lookup(context.Background(), q.workerID)
		if ok && owner.Epoch == lease.epoch {
			out = append(out, q.workerID)
		}
	}
	sort.Strings(out)
	return out
}

// OpenLease creates a new activation lease for workerID, coordinating with the
// Directory to obtain a fresh fencing epoch and replacing any previous lease.
func (g *WorkerGateway) OpenLease(ctx context.Context, workerID string) (*Lease, error) {
	if workerID == "" {
		return nil, fmt.Errorf("workergateway: worker id is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	q := g.get(workerID)
	q.mu.Lock()
	if old := q.lease; old != nil {
		q.lease = nil
		requeueInFlightLocked(q, old)
		notifyLocked(q)
		_ = g.directory.ReleaseOwner(ctx, workerID, old.epoch)
	} else if owner, ok, _ := g.directory.Lookup(ctx, workerID); ok {
		// A stale owner from a previous process/activation: clear it so the new
		// activation receives a new fencing epoch.
		_ = g.directory.ReleaseOwner(ctx, workerID, owner.Epoch)
	}
	owner, err := g.directory.EnsureOwner(ctx, workerID, g.leaseTTL)
	if err != nil {
		q.mu.Unlock()
		return nil, err
	}
	lease := &Lease{
		gateway:  g,
		queue:    q,
		workerID: workerID,
		epoch:    owner.Epoch,
		inFlight: make(map[string]envelope),
	}
	q.epoch = owner.Epoch
	q.lease = lease
	notifyLocked(q)
	q.mu.Unlock()
	return lease, nil
}

// Pending reports queued plus in-flight mail for workerID.
func (g *WorkerGateway) Pending(workerID string) int {
	g.mu.Lock()
	q := g.workers[workerID]
	g.mu.Unlock()
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.pending)
	if q.lease != nil {
		n += len(q.lease.inFlight)
	}
	return n
}

// Epoch returns the latest lease epoch assigned to workerID.
func (g *WorkerGateway) Epoch(workerID string) uint64 {
	g.mu.Lock()
	q := g.workers[workerID]
	g.mu.Unlock()
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.epoch
}

// QueueIdle reports whether workerID has no queued or in-flight mail.
func (g *WorkerGateway) QueueIdle(workerID string) bool {
	return g.Pending(workerID) == 0
}

// MailQueue is the per-worker mail storage: a bounded FIFO of pending mails,
// the current activation lease, its in-flight set and the wake channel.
// The gateway holds one per worker id; Lease takes/acks through it.
type MailQueue struct {
	mu sync.Mutex

	workerID string
	capacity int
	epoch    uint64
	lease    *Lease
	pending  []envelope
	nextSeq  uint64
	stateCh  chan struct{}
}

func newMailQueue(workerID string, capacity int) *MailQueue {
	return &MailQueue{
		workerID: workerID,
		capacity: capacity,
		stateCh:  make(chan struct{}),
	}
}

type envelope struct {
	seq        uint64
	messageID  string
	evt        event.Event
	acceptedAt time.Time
}

func notifyLocked(q *MailQueue) {
	close(q.stateCh)
	q.stateCh = make(chan struct{})
}

func requeueInFlightLocked(q *MailQueue, lease *Lease) {
	for _, env := range lease.inFlight {
		q.pending = append(q.pending, env)
	}
	lease.inFlight = nil
	if len(q.pending) > 1 {
		sort.SliceStable(q.pending, func(i, j int) bool { return q.pending[i].seq < q.pending[j].seq })
	}
}

// Lease is one activation's ExternalSource over a worker's MailQueue.
type Lease struct {
	gateway  *WorkerGateway
	queue    *MailQueue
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
	q := l.queue
	for {
		if err := ctx.Err(); err != nil {
			return coreworker.ExternalDelivery{}, err
		}
		q.mu.Lock()
		if q.lease != l {
			q.mu.Unlock()
			return coreworker.ExternalDelivery{}, ErrLeaseRevoked
		}
		if len(q.pending) > 0 {
			env := q.pending[0]
			q.pending = q.pending[1:]
			if l.inFlight == nil {
				l.inFlight = make(map[string]envelope)
			}
			l.inFlight[env.messageID] = env
			notifyLocked(q)
			q.mu.Unlock()
			return coreworker.ExternalDelivery{
				MessageID:  env.messageID,
				Event:      env.evt,
				ReceivedAt: env.acceptedAt,
			}, nil
		}
		ch := q.stateCh
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return coreworker.ExternalDelivery{}, ctx.Err()
		case <-ch:
		}
	}
}

func (l *Lease) Ack(_ context.Context, messageID string) error {
	q := l.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lease != l {
		return ErrLeaseRevoked
	}
	if _, ok := l.inFlight[messageID]; !ok {
		return nil
	}
	delete(l.inFlight, messageID)
	notifyLocked(q)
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

func (g *WorkerGateway) releaseLease(l *Lease) error {
	q := l.queue
	q.mu.Lock()
	if q.lease != l {
		q.mu.Unlock()
		return nil
	}
	q.lease = nil
	requeueInFlightLocked(q, l)
	notifyLocked(q)
	q.mu.Unlock()
	err := g.directory.ReleaseOwner(context.Background(), l.workerID, l.epoch)
	if g.onGone != nil {
		g.onGone(l.workerID)
	}
	return err
}
