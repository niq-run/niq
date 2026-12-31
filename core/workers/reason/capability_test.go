package reason

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// TestCapabilitiesProjectRegistry verifies the tool universe is a projection of
// this worker's own extension registry, not a bus-discovered set.
func TestCapabilitiesProjectRegistry(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.Register(baseworker.Extension{Event: "foo.bar", Description: "foo"}, func(event.Event) {})

	var found bool
	for _, c := range w.Capabilities() {
		if c.Event == "foo.bar" && c.Description == "foo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("registry extension missing from Capabilities: %+v", w.Capabilities())
	}
}

// TestToolNameOfCapabilityOwn pins the own-only naming: dots become
// underscores, with no provider prefix.
func TestToolNameOfCapabilityOwn(t *testing.T) {
	if got := toolNameOfCapability(Capability{Event: "context.compress"}); got != "context_compress" {
		t.Fatalf("dotted = %q, want context_compress", got)
	}
	if got := toolNameOfCapability(Capability{Event: "send_message"}); got != "send_message" {
		t.Fatalf("bare = %q, want send_message", got)
	}
}

// TestCapabilityByToolNameOwn verifies reverse lookup agrees with the naming.
func TestCapabilityByToolNameOwn(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.Register(baseworker.Extension{Event: "foo.bar", Description: "foo"}, func(event.Event) {})
	cap, ok := w.capabilityByToolName("foo_bar")
	if !ok || cap.Event != "foo.bar" {
		t.Fatalf("capabilityByToolName = %+v,%v; want foo.bar", cap, ok)
	}
}

// TestDefaultToolListBuilderIsWhitelist verifies the default policy is the
// three-tool Own whitelist, not "all own capabilities".
func TestDefaultToolListBuilderIsWhitelist(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.Register(baseworker.Extension{Event: TypeMessage, Internal: true, Description: "message"}, func(event.Event) {})
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "request"}, func(event.Event) {})
	w.Register(baseworker.Extension{Event: TypeRunProgram, Internal: true, Description: "run"}, func(event.Event) {})
	w.Register(baseworker.Extension{Event: event.TypeWorkerReadme, Description: "readme"}, func(event.Event) {})

	names := map[string]bool{}
	for _, d := range w.LLMToolDefs() {
		names[d.Name] = true
	}
	for _, want := range []string{"message", "request", "run"} {
		if !names[want] {
			t.Fatalf("%s missing from default tool list: %v", want, names)
		}
	}
	for _, unwanted := range []string{"worker_readme", "provider_list", "provider_current", "provider_switch"} {
		if names[unwanted] {
			t.Fatalf("%s must not be in the default tool list: %v", unwanted, names)
		}
	}
}

// TestScopedToolListBuilderOwn verifies a custom scope narrows the whitelist.
func TestScopedToolListBuilderOwn(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.Register(baseworker.Extension{Event: TypeMessage, Internal: true, Description: "message"}, func(event.Event) {})
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "request"}, func(event.Event) {})

	defs := ScopedToolListBuilder(ToolScope{Own: []event.EventType{TypeMessage}})(w)
	if len(defs) != 1 || defs[0].Name != "message" {
		t.Fatalf("scoped defs = %+v, want only message", defs)
	}
}

// TestReadyIsPresenceOnly verifies a peer's ready no longer becomes capabilities.
func TestReadyIsPresenceOnly(t *testing.T) {
	w := newTestWorker(nil, newTestChannel())
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "workspace", map[string]any{
		"type": "workspace",
		"watch": []map[string]any{{
			"event": "bash", "desc": "run a command",
		}},
	}))

	if _, ok := w.capabilityByToolName("workspace__bash"); ok {
		t.Fatal("a peer's ready must not become a local capability")
	}
	if got := w.peers["workspace"]; got != "workspace" {
		t.Fatalf("peer type = %q, want workspace", got)
	}
}

// TestResponseHintIsCapped verifies a huge declared schema cannot bloat every
// request's tool list.
func TestResponseHintIsCapped(t *testing.T) {
	big := map[string]any{"type": "object", "description": strings.Repeat("x", responseHintMaxBytes*2)}
	hint := withResponseHint("desc", big)
	if len(hint) > responseHintMaxBytes+100 {
		t.Fatalf("hint length %d, want it capped near %d", len(hint), responseHintMaxBytes)
	}
	if withResponseHint("desc", nil) != "desc" {
		t.Fatal("no Response must leave the description untouched")
	}
}

// TestOwnCapabilitiesDeclareResponse verifies this worker's own generated tools
// describe their reply too.
func TestOwnCapabilitiesDeclareResponse(t *testing.T) {
	w := newTestWorker(nil, nil)
	want := []event.EventType{TypeProviderCurrent, TypeProviderList, TypeProviderSwitch}
	have := map[event.EventType]bool{}
	for _, e := range w.WatchEntries(true) {
		ev, _ := e["event"].(string)
		if _, ok := e["response"]; ok {
			have[event.EventType(ev)] = true
		}
	}
	for _, ev := range want {
		if !have[ev] {
			t.Errorf("%s does not declare a response schema", ev)
		}
	}
}

// TestRoundWatchdogUsesConfiguredTimer pins the mechanism fallback: an
// unanswered round gets a timer armed on the configured timer worker.
func TestRoundWatchdogUsesConfiguredTimer(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeMessage, Internal: true, Description: "message"}, func(event.Event) {})

	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "message",
		ToolArguments: `{"target":"peer","text":"hi"}`,
	}}, "trace1")

	if !w.activeTimeout.armed() {
		t.Fatal("no watchdog armed")
	}
	if w.activeTimeout.provider != "timer" {
		t.Fatalf("activeTimeoutProvider = %q, want timer", w.activeTimeout.provider)
	}
	evts := ch.eventsOf(event.EventType(timeoutTool))
	if len(evts) != 1 || evts[0].RequestId != w.activeTimeout.id {
		t.Fatalf("watchdog events = %+v, want one with the armed id", evts)
	}
	// The watchdog is mechanism bookkeeping: delivered live, never persisted.
	if !evts[0].Transient {
		t.Fatalf("watchdog arm is durable; want Transient=true: %+v", evts[0])
	}
	if !strings.HasPrefix(evts[0].RequestId, watchdogCallIDPrefix) {
		t.Fatalf("watchdog request id %q lacks %q prefix", evts[0].RequestId, watchdogCallIDPrefix)
	}
}

// TestAsyncRequestSetsInvocationAsyncField verifies the request tool's async
// choice is carried as first-class Event.Async on the invocation event only.
func TestAsyncRequestSetsInvocationAsyncField(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "request"}, func(event.Event) {})

	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c-async", ToolName: "request",
		ToolArguments: `{"target":"workspace","event":"bash","payload":{"command":"sleep 1"},"async":true}`,
	}}, "trace1")

	reqs := ch.eventsOf("bash")
	if len(reqs) != 1 {
		t.Fatalf("bash events = %+v, want 1", reqs)
	}
	if !reqs[0].Async {
		t.Fatalf("async request invocation lacks Event.Async: %+v", reqs[0])
	}
	if reqs[0].RequestId != "c-async" {
		t.Fatalf("request id = %q, want c-async", reqs[0].RequestId)
	}
}

// TestRequestRoutedTimeoutArmsRoundTimer pins that a request-routed timeout
// arms the round timer without the timer worker's tools being listed.
func TestRequestRoutedTimeoutArmsRoundTimer(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "request"}, func(event.Event) {})

	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "request",
		ToolArguments: `{"target":"timer","event":"timeout","payload":{"duration_ms":1000}}`,
	}}, "trace1")

	if w.activeTimeout.id != "c1" {
		t.Fatalf("activeTimeout = %q, want c1", w.activeTimeout.id)
	}
	if w.activeTimeout.provider != "timer" {
		t.Fatalf("activeTimeoutProvider = %q, want timer", w.activeTimeout.provider)
	}
	evts := ch.eventsOf(event.EventType("timeout"))
	if len(evts) != 1 || evts[0].RequestId != "c1" {
		t.Fatalf("timeout not forwarded with the call id: %+v", evts)
	}
	// A model-armed timeout is a real tool call: durable, unlike the watchdog.
	if evts[0].Transient {
		t.Fatalf("model-armed timeout should stay durable: %+v", evts[0])
	}
}

// TestCancelTimeoutMarksWatchdogTransient pins that cancelling a round-watchdog
// timer is non-durable bookkeeping, while a model-armed timer's cancellation
// stays durable alongside its arm.
func TestCancelTimeoutMarksWatchdogTransient(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)

	w.activeTimeout = timerTicket{id: watchdogCallIDPrefix + "1", provider: "timer"}
	w.cancelTimeout()
	evts := ch.eventsOf(event.TypeRequestCancel)
	if len(evts) != 1 || !evts[0].Transient {
		t.Fatalf("watchdog cancel = %+v, want one transient request.cancel", evts)
	}

	w.activeTimeout = timerTicket{id: "c1", provider: "timer"}
	w.cancelTimeout()
	evts = ch.eventsOf(event.TypeRequestCancel)
	if len(evts) != 2 || evts[1].Transient {
		t.Fatalf("model cancel = %+v, want a durable request.cancel", evts)
	}
}

// TestCollaborationScopeHidesOutOfScopeReasonPeers pins the spawn-time scope:
// an out-of-scope reason peer is refused even when its id is known elsewhere.
func TestCollaborationScopeHidesOutOfScopeReasonPeers(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Bus: ch, Provider: &staticProvider{}, Collaborators: []string{"ally"}})
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "request"}, func(event.Event) {})
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "ally", map[string]any{"type": "reason"}))
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "stranger", map[string]any{"type": "reason"}))
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "workspace", map[string]any{"type": "workspace"}))

	if !w.MayAddress("ally") {
		t.Fatal("in-scope reason peer must be addressable")
	}
	if !w.MayAddress("workspace") {
		t.Fatal("capability worker must be addressable")
	}
	if w.MayAddress("stranger") {
		t.Fatal("out-of-scope reason peer must be refused")
	}

	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "request",
		ToolArguments: `{"target":"stranger","event":"worker.readme","payload":{}}`,
	}}, "trace1")
	if evts := ch.eventsOf(event.TypeWorkerReadme); len(evts) != 0 {
		t.Fatalf("request to an out-of-scope peer was forwarded: %+v", evts)
	}
}

// TestRunProgramUsesConfiguredProgram verifies run targets the injected
// program worker id.
func TestRunProgramUsesConfiguredProgram(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(&staticProvider{}, ch)
	w.programWorkerID = "runner"
	w.Register(baseworker.Extension{Event: TypeRunProgram, Internal: true, Description: "run"}, func(event.Event) {})

	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run",
		ToolArguments: `{"source":"sdk.result(1)"}`,
	}}, "trace1")

	evts := ch.eventsOf(event.EventType("run"))
	if len(evts) != 1 {
		t.Fatalf("expected one run event, got %d", len(evts))
	}
	if evts[0].RequestId != "c1" {
		t.Fatalf("request id = %q, want c1", evts[0].RequestId)
	}
	if evts[0].WorkerId != "r1" {
		t.Fatalf("caller = %q, want r1", evts[0].WorkerId)
	}
}

// TestRunProgramWithoutConfiguredProgramFails verifies run fails rather than
// emitting an unanswerable event when no program worker is configured.
func TestRunProgramWithoutConfiguredProgramFails(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(&staticProvider{}, ch)
	w.Register(baseworker.Extension{Event: TypeRunProgram, Internal: true, Description: "run"}, func(event.Event) {})

	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run",
		ToolArguments: `{"source":"1"}`,
	}}, "trace1")

	if evts := ch.eventsOf(event.EventType("run")); len(evts) != 0 {
		t.Fatalf("nothing should be sent without a program worker, got %+v", evts)
	}
}
