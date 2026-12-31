// Package runtimehost implements the per-pod worker runtime: activation-local
// mailboxes, delivery pumping and runtime membership. The distributed
// LifecycleController adapter routes EnsureActive/Deactivate here after the
// directory selects an owner runtime.
package runtimehost

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/mailbox"
)

// ErrNotActive reports a delivery to a worker with no local activation.
var ErrNotActive = errors.New("runtimehost: worker is not active")

// Handler consumes events delivered by an activation's mailbox. The runtime
// acknowledges the delivery only after Handle returns.
type Handler interface {
	Handle(ctx context.Context, evt event.Event)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(context.Context, event.Event)

func (f HandlerFunc) Handle(ctx context.Context, evt event.Event) { f(ctx, evt) }

// Config parameterizes a runtime host controller.
//
// RuntimeID identifies this pod. Endpoint is its dialable internal address,
// registered in worker-directory so LifecycleController adapters can call it.
// Directory is optional; when present the constructor registers/heartbeats the
// runtime.
type Config struct {
	RuntimeID  string
	Endpoint   string
	Directory  coreworker.Directory
	TTL        time.Duration
	PatcherFor func(workerID string) coreworker.ConfigPatcher
	HandlerFor func(workerID string, spec coreworker.WorkerManifest) Handler
	Logf       func(string, ...any)
}

type activation struct {
	info    coreworker.Activation
	spec    coreworker.WorkerManifest
	mb      *mailbox.Mailbox
	channel *memoryChannel
	cancel  context.CancelFunc
	handler Handler
}

// Controller owns the active workers hosted by this runtime.
type Controller struct {
	cfg Config

	mu   sync.Mutex
	acts map[string]*activation
}

// New creates a runtime host controller.
func New(cfg Config) *Controller {
	if cfg.RuntimeID == "" {
		cfg.RuntimeID = "worker-runtime"
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 15 * time.Second
	}
	return &Controller{cfg: cfg, acts: map[string]*activation{}}
}

// RegisterRuntime records this runtime in the directory when one is wired.
func (c *Controller) RegisterRuntime(ctx context.Context) error {
	if c.cfg.Directory == nil {
		return nil
	}
	return c.cfg.Directory.RegisterRuntime(ctx, coreworker.RuntimeInfo{
		RuntimeID: c.cfg.RuntimeID,
		Endpoint:  c.cfg.Endpoint,
		Capacity:  0,
	})
}

// RuntimeID returns this runtime's id.
func (c *Controller) RuntimeID() string { return c.cfg.RuntimeID }

// Activate ensures workerID is hosted by this runtime. It is idempotent for
// the same worker: an existing activation is returned unchanged. Every new
// activation gets its own mailbox and delivery pump.
func (c *Controller) Activate(_ context.Context, workerID string, spec coreworker.WorkerManifest, epoch uint64) (coreworker.Activation, error) {
	if workerID == "" {
		return coreworker.Activation{}, fmt.Errorf("runtimehost: worker id is required")
	}
	c.mu.Lock()
	if a, ok := c.acts[workerID]; ok {
		info := a.info
		c.mu.Unlock()
		return info, nil
	}
	c.mu.Unlock()

	ch := newMemoryChannel(workerID)
	var patcher coreworker.ConfigPatcher
	if c.cfg.PatcherFor != nil {
		patcher = c.cfg.PatcherFor(workerID)
	}
	mb, err := mailbox.New(mailbox.Config{
		WorkerID: workerID,
		Channel:  ch,
		Patcher:  patcher,
		Logf:     c.cfg.Logf,
	})
	if err != nil {
		return coreworker.Activation{}, fmt.Errorf("runtimehost: mailbox %s: %w", workerID, err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	deliveries, err := mb.Receive(runCtx)
	if err != nil {
		cancel()
		_ = mb.Close()
		return coreworker.Activation{}, fmt.Errorf("runtimehost: receive %s: %w", workerID, err)
	}
	handler := Handler(HandlerFunc(func(_ context.Context, evt event.Event) {
		c.cfg.Logf("[runtime %s] worker %s delivered %s", c.cfg.RuntimeID, workerID, evt.Type)
	}))
	if c.cfg.HandlerFor != nil {
		if h := c.cfg.HandlerFor(workerID, spec); h != nil {
			handler = h
		}
	}
	info := coreworker.Activation{
		WorkerID:  workerID,
		RuntimeID: c.cfg.RuntimeID,
		Endpoint:  c.cfg.Endpoint,
		Epoch:     epoch,
	}
	a := &activation{info: info, spec: spec, mb: mb, channel: ch, cancel: cancel, handler: handler}

	c.mu.Lock()
	if existing, ok := c.acts[workerID]; ok {
		c.mu.Unlock()
		cancel()
		_ = mb.Close()
		return existing.info, nil
	}
	c.acts[workerID] = a
	c.mu.Unlock()

	go func() {
		defer mb.Close()
		for {
			select {
			case d, ok := <-deliveries:
				if !ok {
					return
				}
				handler.Handle(runCtx, d.Event)
				mb.Ack(d.Seq)
			case <-runCtx.Done():
				return
			}
		}
	}()
	c.cfg.Logf("[runtime %s] activated worker %s", c.cfg.RuntimeID, workerID)
	return info, nil
}

// Deactivate stops a hosted worker and tears down its mailbox. It is a no-op
// when the worker is not hosted here.
func (c *Controller) Deactivate(_ context.Context, workerID string) error {
	c.mu.Lock()
	a, ok := c.acts[workerID]
	if ok {
		delete(c.acts, workerID)
	}
	c.mu.Unlock()
	if !ok {
		return nil
	}
	a.cancel()
	_ = a.mb.Close()
	c.cfg.Logf("[runtime %s] deactivated worker %s", c.cfg.RuntimeID, workerID)
	return nil
}

// Deliver hands one event to a hosted activation's mailbox. It is the local
// entry point the pod's bus transport will call after routing.
func (c *Controller) Deliver(_ context.Context, workerID string, evt event.Event) error {
	c.mu.Lock()
	a, ok := c.acts[workerID]
	c.mu.Unlock()
	if !ok {
		return ErrNotActive
	}
	if err := a.channel.deliver(evt); err != nil {
		return fmt.Errorf("runtimehost: deliver to %s: %w", workerID, err)
	}
	return nil
}

// Subscribe persists a hosted activation's runtime subscription through its
// mailbox ConfigPatcher.
func (c *Controller) Subscribe(ctx context.Context, workerID string, patterns []event.EventPattern) error {
	c.mu.Lock()
	a, ok := c.acts[workerID]
	c.mu.Unlock()
	if !ok {
		return ErrNotActive
	}
	return a.mb.Subscribe(ctx, patterns)
}

// Get returns one activation's identity.
func (c *Controller) Get(workerID string) (coreworker.Activation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.acts[workerID]
	if !ok {
		return coreworker.Activation{}, false
	}
	return a.info, true
}

// List returns all activations hosted by this runtime, sorted by worker id.
func (c *Controller) List() []coreworker.Activation {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]coreworker.Activation, 0, len(c.acts))
	for _, a := range c.acts {
		out = append(out, a.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkerID < out[j].WorkerID })
	return out
}

// Shutdown deactivates every hosted worker.
func (c *Controller) Shutdown() {
	c.mu.Lock()
	ids := make([]string, 0, len(c.acts))
	for id := range c.acts {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	for _, id := range ids {
		_ = c.Deactivate(context.Background(), id)
	}
}

// memoryChannel is the activation-local WorkerSideChannel used by the
// skeleton runtime. The mailbox receives from it; the runtime pushes routed
// events into it; Close is the single idempotent teardown path.
type memoryChannel struct {
	workerID string
	toWorker chan event.Event
	mu       sync.Mutex
	closed   bool
}

func newMemoryChannel(workerID string) *memoryChannel {
	return &memoryChannel{workerID: workerID, toWorker: make(chan event.Event, 64)}
}

func (c *memoryChannel) ID() string       { return c.workerID }
func (c *memoryChannel) WorkerID() string { return c.workerID }

func (c *memoryChannel) Send(context.Context, event.Event, ...string) error {
	return nil
}

func (c *memoryChannel) Broadcast(context.Context, event.Event) error { return nil }

func (c *memoryChannel) Receive(context.Context) (<-chan event.Event, error) {
	return c.toWorker, nil
}

func (c *memoryChannel) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		close(c.toWorker)
	}
	return nil
}

func (c *memoryChannel) deliver(evt event.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return corebus.ErrClosed
	}
	select {
	case c.toWorker <- evt:
		return nil
	default:
		return corebus.ErrDropped
	}
}

var _ corebus.WorkerSideChannel = (*memoryChannel)(nil)
