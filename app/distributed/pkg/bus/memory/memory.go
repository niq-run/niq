// Package memory is the in-memory bus transport for the skeleton.
package memory

import (
	"context"
	"sync"

	"github.com/niq-run/niq/app/distributed/pkg/bus"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
)

// Transport fans events out to in-process subscribers.
type Transport struct {
	mu   sync.Mutex
	subs map[string]chan contract.EventView
}

// New creates an empty Transport.
func New() *Transport {
	return &Transport{subs: make(map[string]chan contract.EventView)}
}

// Publish delivers evt to the named targets, or to everyone when none are given.
func (t *Transport) Publish(_ context.Context, evt contract.EventView, targets ...string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(targets) == 0 {
		for id := range t.subs {
			deliver(t.subs[id], evt)
		}
		return nil
	}
	for _, id := range targets {
		if ch, ok := t.subs[id]; ok {
			deliver(ch, evt)
		}
	}
	return nil
}

// Subscribe registers workerID and returns its channel and an unsubscribe func.
func (t *Transport) Subscribe(_ context.Context, workerID string) (<-chan contract.EventView, func(), error) {
	ch := make(chan contract.EventView, 32)
	t.mu.Lock()
	t.subs[workerID] = ch
	t.mu.Unlock()
	cancel := func() {
		t.mu.Lock()
		delete(t.subs, workerID)
		t.mu.Unlock()
	}
	return ch, cancel, nil
}

// Close clears all subscriptions.
func (t *Transport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.subs = make(map[string]chan contract.EventView)
	return nil
}

var _ bus.Transport = (*Transport)(nil)

func deliver(ch chan contract.EventView, evt contract.EventView) {
	select {
	case ch <- evt:
	default: // best effort, matching the bus's drop-on-slow-subscriber rule
	}
}
