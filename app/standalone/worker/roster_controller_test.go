package worker

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/workers/reason"
	"github.com/niq-run/niq/core/workers/timer"
)

type fakeRosterEngine struct {
	online []string

	mu    sync.Mutex
	hooks []func(event.Event)
}

func (f *fakeRosterEngine) OnlineWorkers() []string { return append([]string(nil), f.online...) }
func (f *fakeRosterEngine) OnEvent(fn func(event.Event)) {
	f.mu.Lock()
	f.hooks = append(f.hooks, fn)
	f.mu.Unlock()
}
func (f *fakeRosterEngine) emit(evt event.Event) {
	f.mu.Lock()
	hooks := append([]func(event.Event){}, f.hooks...)
	f.mu.Unlock()
	for _, fn := range hooks {
		fn(evt)
	}
}

type fakeManifests struct{ infos []coreworker.WorkerInfo }

func (f fakeManifests) List(bool) []coreworker.WorkerInfo { return f.infos }

type fakeActivityReader struct{ stamps map[string]time.Time }

func (f fakeActivityReader) LastActive(id string) (time.Time, bool, error) {
	at, ok := f.stamps[id]
	return at, ok, nil
}

type fakeRequester struct {
	seen chan event.Event
}

func (f *fakeRequester) ID() string { return "user" }
func (f *fakeRequester) Request(_ context.Context, target string, evt event.Event) (event.Event, error) {
	f.seen <- evt
	return event.New(event.TypeRequestCompleted, target, map[string]any{
		"result": `{"reasoning":false,"pending_tools":1,"compacting":true}`,
	}), nil
}

func TestRosterObservesActivityAndDropsOnGone(t *testing.T) {
	eng := &fakeRosterEngine{}
	c := NewWorkerRosterController(RosterConfig{Engine: eng})
	eng.emit(event.New(reason.TypeWorkerActivityChanged, "worker-a", map[string]any{
		"reasoning": true, "compacting": false, "pending_tools": float64(2),
	}))
	raw, ok := c.cachedActivity("worker-a")
	if !ok {
		t.Fatal("activity.changed was not cached")
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("cached activity is not valid JSON: %v (%s)", err, raw)
	}
	if got["reasoning"] != true || got["pending_tools"] != float64(2) {
		t.Fatalf("cached activity = %#v", got)
	}

	eng.emit(event.New(event.TypeWorkerGone, "worker-a", nil))
	if _, ok := c.cachedActivity("worker-a"); ok {
		t.Fatal("worker.gone did not drop cached activity")
	}
}

func TestRosterListMergesFacetsAndSorts(t *testing.T) {
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	reg := eventbus.NewMemoryIdentityRegistry()
	for _, id := range []corebus.Identity{
		{WorkerID: "alpha", Type: "reason", PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")}},
		{WorkerID: "bravo", Type: "mcp"},
		{WorkerID: "charlie", Type: "reason"},
	} {
		if err := reg.Register(id); err != nil {
			t.Fatalf("register %s: %v", id.WorkerID, err)
		}
	}
	eng := &fakeRosterEngine{online: []string{"alpha", "bravo", "charlie"}}
	manifests := fakeManifests{infos: []coreworker.WorkerInfo{
		{ID: "alpha", Type: "reason", Placement: coreworker.PlacementInProcess, State: "running", Label: "Alpha"},
		{ID: "bravo", Type: "mcp", Placement: coreworker.PlacementManagedProcess, State: "running"},
		{ID: "idle", Type: "workspace", Placement: coreworker.PlacementInProcess, State: "stopped"},
	}}
	activity := fakeActivityReader{stamps: map[string]time.Time{
		"alpha": base.Add(time.Minute),
		"bravo": base,
	}}
	requester := &fakeRequester{seen: make(chan event.Event, 4)}
	c := NewWorkerRosterController(RosterConfig{Engine: eng, Registry: reg, Manifests: manifests})
	c.SetActivity(activity)
	c.SetRequester(requester)
	eng.emit(event.New(reason.TypeWorkerActivityChanged, "alpha", map[string]any{
		"compacting": true,
	}))

	entries, err := c.List(context.Background(), coreworker.WorkerRosterQuery{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(entries))
	}
	gotOrder := []string{entries[0].ID, entries[1].ID, entries[2].ID, entries[3].ID}
	wantOrder := []string{"alpha", "bravo", "charlie", "idle"}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
		}
	}

	byID := map[string]coreworker.WorkerRosterEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	if e := byID["alpha"]; !e.Online || e.Label != "Alpha" || e.State != "running" || len(e.Activity) == 0 || e.LastActiveAt == nil {
		t.Fatalf("alpha entry = %+v", e)
	}
	if e := byID["bravo"]; !e.Online || e.Placement != coreworker.PlacementManagedProcess || e.Activity != nil {
		t.Fatalf("bravo entry = %+v", e)
	}
	// Charlie is an online reason worker with no cached activity: the roster
	// must lazily ask it once with a transient worker.activity.status query.
	select {
	case evt := <-requester.seen:
		if evt.Type != reason.TypeWorkerActivityStatus || !evt.Transient {
			t.Fatalf("lazy activity query = %+v, want transient status event", evt)
		}
	default:
		t.Fatal("no lazy activity query sent for charlie")
	}
	if e := byID["charlie"]; len(e.Activity) == 0 {
		t.Fatalf("charlie entry did not receive lazily fetched activity: %+v", e)
	}
	if e := byID["idle"]; e.Online || e.Type != "workspace" || e.State != "stopped" {
		t.Fatalf("idle entry = %+v", e)
	}
}

type fakeTimerRequester struct {
	fakeRequester
	target string
	timers []map[string]any
}

func (f *fakeTimerRequester) Request(_ context.Context, target string, evt event.Event) (event.Event, error) {
	f.seen <- evt
	if evt.Type == timer.TypeList {
		f.target = target
		return event.New(event.TypeRequestCompleted, target, map[string]any{"timers": f.timers}), nil
	}
	return event.New(event.TypeRequestCompleted, target, map[string]any{
		"result": `{"reasoning":false,"pending_tools":1,"compacting":true}`,
	}), nil
}

func TestRosterListMapsFutureTimersToWorkers(t *testing.T) {
	reg := eventbus.NewMemoryIdentityRegistry()
	for _, id := range []corebus.Identity{
		{WorkerID: "alpha", Type: "reason"},
		{WorkerID: "timer", Type: "timer"},
	} {
		if err := reg.Register(id); err != nil {
			t.Fatalf("register %s: %v", id.WorkerID, err)
		}
	}
	eng := &fakeRosterEngine{online: []string{"alpha", "timer"}}
	manifests := fakeManifests{infos: []coreworker.WorkerInfo{
		{ID: "alpha", Type: "reason", Placement: coreworker.PlacementInProcess, State: "running"},
		{ID: "timer", Type: "timer", Placement: coreworker.PlacementInProcess, State: "running"},
	}}
	future := time.Now().Add(5 * time.Minute).UTC()
	later := time.Now().Add(10 * time.Minute).UTC()
	requester := &fakeTimerRequester{
		fakeRequester: fakeRequester{seen: make(chan event.Event, 8)},
		timers: []map[string]any{
			{"timer_id": "late", "caller_id": "alpha", "tick_type": "reminder", "purpose": "later", "fire_at": later.Format(time.RFC3339)},
			{"timer_id": "next", "caller_id": "alpha", "tick_type": "tool_call_timeout", "fire_at": future.Format(time.RFC3339)},
			// Mechanism watchdog timers share the working round and must not
			// surface as a user-visible timer marker.
			{"timer_id": "niq_wd_123", "caller_id": "alpha", "tick_type": "tool_call_timeout", "purpose": "round watchdog: no reply", "fire_at": future.Format(time.RFC3339)},
			// Rate-limit backoff timers have their own activity status too.
			{"timer_id": "niq_rl_456_1", "caller_id": "alpha", "tick_type": "reminder", "purpose": "API rate limit retry", "fire_at": future.Format(time.RFC3339)},
			{"timer_id": "past", "caller_id": "alpha", "tick_type": "reminder", "fire_at": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)},
			{"timer_id": "orphan", "caller_id": "missing", "tick_type": "reminder", "fire_at": future.Format(time.RFC3339)},
		},
	}
	c := NewWorkerRosterController(RosterConfig{Engine: eng, Registry: reg, Manifests: manifests})
	c.SetRequester(requester)

	entries, err := c.List(context.Background(), coreworker.WorkerRosterQuery{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	byID := map[string]coreworker.WorkerRosterEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	got := byID["alpha"].Timers
	if len(got) != 2 {
		t.Fatalf("alpha timers = %+v, want two future timers", got)
	}
	if got[0].TimerID != "next" || got[1].TimerID != "late" {
		t.Fatalf("timers order = %s, %s; want next, late", got[0].TimerID, got[1].TimerID)
	}
	if got[0].TickType != "tool_call_timeout" || !got[0].FireAt.Equal(future.Truncate(time.Second)) {
		t.Fatalf("first timer = %+v", got[0])
	}
	for _, timer := range got {
		if reason.IsWatchdogCallID(timer.TimerID) || reason.IsRateLimitRetryTimerID(timer.TimerID) {
			t.Fatalf("mechanism timer leaked into roster entry: %+v", timer)
		}
	}
	if len(byID["timer"].Timers) != 0 {
		t.Fatalf("timer worker must not receive its own caller markers: %+v", byID["timer"].Timers)
	}
	if requester.target != "timer" {
		t.Fatalf("timer list target = %q, want timer", requester.target)
	}
	found := false
	for len(requester.seen) > 0 {
		evt := <-requester.seen
		if evt.Type == timer.TypeList {
			found = true
			if !evt.Transient || evt.WorkerId != "user" {
				t.Fatalf("timer list query = %+v, want transient request from user", evt)
			}
		}
	}
	if !found {
		t.Fatal("roster did not send a timer list query")
	}
}
