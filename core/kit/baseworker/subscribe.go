package baseworker

// Inbound interest: how a worker observes events it is not serving as tools —
// the conversation it forwards, a control reply it renders, the traffic a bridge
// relays. Delivery is per subscription, in arrival order, on the subscription's
// own goroutine, so a slow observer cannot stall the bus loop (or another
// observer). A request issued from inside an observer therefore still resolves.

import (
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
)

// Subscription is an inbound-interest registration.
type Subscription interface {
	// Close detaches the subscription. It is safe to call more than once, and
	// safe to call after the worker stopped.
	Close()
}

// subscriptionQueue is how many events may be in flight to one subscriber. A
// subscriber that falls further behind drops events (and says so) rather than
// growing without bound or blocking the worker's loop.
const subscriptionQueue = 256

// OnEvent registers interest in inbound events. No types means every event
// delivered to this worker; otherwise only the listed types (exact match, plus
// "*" for all).
//
// Delivery sees what Step sees after the reply check: a reply that resolves a
// request is offered to subscribers but does not reach the tool registry, and an
// event with a matching subscriber is not also dispatched as a tool. A
// subscription is therefore the way a worker takes ownership of a message it
// forwards or observes, rather than leaving it to be answered as an unknown
// tool.
func (w *BaseWorker) OnEvent(fn func(event.Event), types ...event.EventType) Subscription {
	s := &subscription{
		worker: w,
		fn:     fn,
		types:  types,
		ch:     make(chan event.Event, subscriptionQueue),
		done:   make(chan struct{}),
	}
	b := w.bus()
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(s.done)
		return s
	}
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	go s.run()
	return s
}

type subscription struct {
	worker *BaseWorker
	fn     func(event.Event)
	types  []event.EventType
	ch     chan event.Event
	done   chan struct{}
	once   sync.Once
}

func (s *subscription) run() {
	for {
		select {
		case evt, ok := <-s.ch:
			if !ok {
				return
			}
			s.deliver(evt)
		case <-s.done:
			return
		}
	}
}

// deliver isolates a failing subscriber: a panic in one observer must not take
// down the worker's event loop (and with it every other observer).
func (s *subscription) deliver(evt event.Event) {
	if s.fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			logf("%s: subscriber panic on %s: %v", s.worker.ID(), evt.Type, r)
		}
	}()
	s.fn(evt)
}

// Close detaches the subscription.
func (s *subscription) Close() {
	s.once.Do(func() {
		b := s.worker.bus()
		b.mu.Lock()
		delete(b.subs, s)
		b.mu.Unlock()
		close(s.done)
	})
}

// matches reports whether the subscription wants evt.
func (s *subscription) matches(evt event.Event) bool {
	if len(s.types) == 0 {
		return true
	}
	for _, t := range s.types {
		if t == "*" || t == evt.Type {
			return true
		}
	}
	return false
}

// publish fans evt out to every interested subscription, reporting whether any
// subscription took it.
func (w *BaseWorker) publish(evt event.Event) bool {
	b := w.bus()
	b.mu.Lock()
	subs := make([]*subscription, 0, len(b.subs))
	for s := range b.subs {
		if s.matches(evt) {
			subs = append(subs, s)
		}
	}
	b.mu.Unlock()

	for _, s := range subs {
		select {
		case s.ch <- evt:
		default:
			logf("%s: dropping %s for a slow subscriber", w.ID(), evt.Type)
		}
	}
	return len(subs) > 0
}
