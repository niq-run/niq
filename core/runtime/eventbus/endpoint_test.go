package eventbus

import (
	"context"
	"path/filepath"
	"testing"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

func TestInternalEndpointRoutesAndBroadcastsGone(t *testing.T) {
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

	engine := NewEngine(registry, nil)
	var targetGot []event.Event
	var observerGot []event.Event
	if err := engine.ConnectEndpoint("target", func(_ context.Context, evt event.Event) error {
		targetGot = append(targetGot, evt)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := engine.ConnectEndpoint("observer", func(_ context.Context, evt event.Event) error {
		observerGot = append(observerGot, evt)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !engine.Online("target") || engine.Channel("target") != nil {
		t.Fatalf("internal endpoint online state wrong: online=%v channel=%v", engine.Online("target"), engine.Channel("target"))
	}

	engine.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{event.New("ping", "sender", nil)},
		Targets: []string{"target"},
	}, "sender")
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{event.New("notice", "sender", nil)},
	}, "sender")
	if len(targetGot) != 2 {
		t.Fatalf("target got %d events, want 2 (send + broadcast)", len(targetGot))
	}

	engine.DisconnectEndpoint("target")
	if engine.Online("target") {
		t.Fatal("disconnected endpoint still online")
	}
	if len(observerGot) != 1 || observerGot[0].Type != event.TypeWorkerGone {
		t.Fatalf("observer got %+v, want one worker.gone", observerGot)
	}

	// A directed event to the now-offline target reports request.failed to the
	// sender; an endpoint-backed sender receives that diagnostic reply.
	var senderGot []event.Event
	if err := engine.ConnectEndpoint("sender", func(_ context.Context, evt event.Event) error {
		senderGot = append(senderGot, evt)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	req := event.New("lost", "sender", nil)
	req.RequestId = "req-1"
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{req},
		Targets: []string{"target"},
	}, "sender")
	if len(senderGot) != 1 || senderGot[0].Type != event.TypeRequestFailed || senderGot[0].RequestId != "req-1" {
		t.Fatalf("sender got %+v, want request.failed for req-1", senderGot)
	}
}
