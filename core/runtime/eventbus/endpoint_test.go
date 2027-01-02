package eventbus

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

type captureSink struct {
	mu     sync.Mutex
	online map[string]bool
	got    map[string][]event.Event
}

func (s *captureSink) Deliver(_ context.Context, target string, evt event.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.online[target] {
		return corebus.ErrNotDeliverable
	}
	s.got[target] = append(s.got[target], evt)
	return nil
}

func (s *captureSink) Online(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.online[id]
}

func (s *captureSink) OnlineWorkers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.online))
	for id, on := range s.online {
		if on {
			out = append(out, id)
		}
	}
	return out
}

func (s *captureSink) events(id string) []event.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]event.Event(nil), s.got[id]...)
}

func TestEventSinkRoutesAndBroadcastsGone(t *testing.T) {
	registry, err := NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []corebus.Identity{
		{WorkerID: "sender", PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")}},
		{WorkerID: "target", SubscribeAllow: []event.EventPattern{event.NewPattern("*")}},
		{WorkerID: "observer", SubscribeAllow: []event.EventPattern{event.NewPattern("worker.gone")}},
	} {
		if err := registry.Register(id); err != nil {
			t.Fatalf("register %s: %v", id.WorkerID, err)
		}
	}

	router := NewRouter(registry, nil)
	sink := &captureSink{
		online: map[string]bool{"sender": true, "target": true, "observer": true},
		got:    make(map[string][]event.Event),
	}
	router.AddSink(sink)
	if !router.Online("target") || router.Channel("target") != nil {
		t.Fatalf("sink online state wrong: online=%v channel=%v", router.Online("target"), router.Channel("target"))
	}

	router.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{event.New("ping", "sender", nil)},
		Targets: []string{"target"},
	}, "sender")
	router.HandleRequest(context.Background(), corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{event.New("notice", "sender", nil)},
	}, "sender")
	if got := sink.events("target"); len(got) != 2 {
		t.Fatalf("target got %d events, want 2 (send + broadcast)", len(got))
	}

	// Activation ended: the gateway reports offline and activates gone via the
	// router's BroadcastGone presence helper.
	sink.mu.Lock()
	sink.online["target"] = false
	sink.mu.Unlock()
	router.BroadcastGone("target")
	if router.Online("target") {
		t.Fatal("offline sink target still online")
	}
	if got := sink.events("observer"); len(got) != 1 || got[0].Type != event.TypeWorkerGone {
		t.Fatalf("observer got %+v, want one worker.gone", got)
	}

	// A directed event to the now-offline target reports request.failed to the
	// sender through the same sink.
	req := event.New("lost", "sender", nil)
	req.RequestId = "req-1"
	router.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{req},
		Targets: []string{"target"},
	}, "sender")
	senderGot := sink.events("sender")
	if len(senderGot) != 1 || senderGot[0].Type != event.TypeRequestFailed || senderGot[0].RequestId != "req-1" {
		t.Fatalf("sender got %+v, want request.failed for req-1", senderGot)
	}
}
