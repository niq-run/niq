package eventbus

import (
	"context"
	"testing"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

func TestRouteTableEffectiveSubscriptionAndDecision(t *testing.T) {
	registry := NewMemoryIdentityRegistry()
	if err := registry.Register(corebus.Identity{
		WorkerID:       "sender",
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:       "target",
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("a"), event.NewPattern("b")},
	}); err != nil {
		t.Fatal(err)
	}
	attention := map[string][]event.EventPattern{
		"target": {event.NewPattern("b")},
	}
	rt := NewRouteTable(registry, func(id string) []event.EventPattern { return attention[id] })
	if !rt.matchesSubscription("target", event.New("b", "sender", nil)) {
		t.Fatal("attention-allowed b did not match")
	}
	if rt.matchesSubscription("target", event.New("a", "sender", nil)) {
		t.Fatal("identity-allowed but attention-excluded a matched")
	}
	decision := rt.DecideBroadcast("sender", event.New("b", "sender", nil), []string{"target"})
	if !decision.PublishAllowed || len(decision.Targets) != 1 || decision.Targets[0] != "target" {
		t.Fatalf("broadcast decision = %+v", decision)
	}
	decision = rt.DecideBroadcast("sender", event.New("a", "sender", nil), []string{"target"})
	if !decision.PublishAllowed || len(decision.Targets) != 0 {
		t.Fatalf("attention-narrowed decision = %+v", decision)
	}
}

func TestRouterUsesAttentionResolver(t *testing.T) {
	registry := NewMemoryIdentityRegistry()
	for _, id := range []corebus.Identity{
		{WorkerID: "sender", PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")}, SubscribeAllow: []event.EventPattern{event.NewPattern("*")}},
		{WorkerID: "target", SubscribeAllow: []event.EventPattern{event.NewPattern("a"), event.NewPattern("b")}},
	} {
		if err := registry.Register(id); err != nil {
			t.Fatal(err)
		}
	}
	router := NewRouter(registry, nil)
	router.SetAttentionResolver(func(id string) []event.EventPattern {
		if id == "target" {
			return []event.EventPattern{event.NewPattern("b")}
		}
		return nil
	})
	sink := &captureSink{online: map[string]bool{"sender": true, "target": true}, got: map[string][]event.Event{}}
	router.AddSink(sink)
	router.HandleRequest(context.Background(), corebus.Request{Type: corebus.RequestBroadcast, Events: []event.Event{event.New("a", "sender", nil)}}, "sender")
	router.HandleRequest(context.Background(), corebus.Request{Type: corebus.RequestBroadcast, Events: []event.Event{event.New("b", "sender", nil)}}, "sender")
	got := sink.events("target")
	if len(got) != 1 || got[0].Type != "b" {
		t.Fatalf("target got %+v, want only b", got)
	}
}
