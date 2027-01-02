package reason

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

func TestActivityFactsAndChanged(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)

	// First refresh publishes the initial (idle) snapshot; a second refresh with
	// unchanged facts publishes nothing.
	w.mu.Lock()
	idle := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	if !idle.Equal(ActivityFacts{}) {
		t.Fatalf("idle facts = %+v, want zero", idle)
	}
	changed := ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 1 {
		t.Fatalf("changed events = %d, want 1", len(changed))
	}
	if !changed[0].Transient {
		t.Fatalf("worker.activity.changed must be transient")
	}

	// Work facts: pending tools, queued urgent work, compaction and a
	// rate-limit retry are independent.
	w.mu.Lock()
	w.requestTracker.AddEvent("tool", "run", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "t"}})
	w.requestTracker.AddEvent("tool", "run", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "t"}})
	w.mu.Unlock()
	w.mu.Lock()
	w.enqueueUrgent()
	w.compaction = &compaction{}
	// waiting() == true and remaining() == 3 (2 of 5 attempts consumed).
	w.rateLimit = rateLimitState{attempts: 2, retry: timerTicket{id: "rl_test", provider: "timer"}}
	facts := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	if facts.Reasoning || facts.Unhandled != 1 || facts.Urgent != 1 || facts.PendingTools != 2 ||
		!facts.Compacting || !facts.RateLimitPending || facts.RateLimitRemaining != 3 {
		t.Fatalf("facts scalars = %+v", facts)
	}
	if len(facts.TrackedTools) != 2 {
		t.Fatalf("tracked_tools = %+v, want 2", facts.TrackedTools)
	}
	for _, tool := range facts.TrackedTools {
		if tool.Name != "t" || tool.Event != "run" || tool.TargetID != "tool" || tool.Status != "pending" || tool.IssuedAt == 0 {
			t.Fatalf("tracked tool = %+v, want pending t event=run on tool with issued_at", tool)
		}
	}
	changed = ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 2 {
		t.Fatalf("changed events = %d, want 2", len(changed))
	}
	changedTools, _ := changed[1].Payload["tracked_tools"].([]map[string]any)
	if len(changedTools) != 2 {
		t.Fatalf("changed tracked_tools = %#v, want 2", changed[1].Payload["tracked_tools"])
	}

	// worker.activity.status answers with the same facts.
	req := event.New(TypeWorkerActivityStatus, "user", nil)
	req.RequestId = "req-activity"
	w.mu.Lock()
	if !w.DispatchExtension(req) {
		w.mu.Unlock()
		t.Fatal("worker.activity.status was not handled")
	}
	w.mu.Unlock()
	replies := ch.eventsOf(event.TypeRequestCompleted)
	var reply *event.Event
	for i := range replies {
		if replies[i].RequestId == "req-activity" {
			reply = &replies[i]
		}
	}
	if reply == nil {
		t.Fatal("no request.completed reply")
	}
	if got, _ := reply.Payload["compacting"].(bool); !got {
		t.Fatalf("reply compacting = %v, want true", reply.Payload["compacting"])
	}
	if got, _ := reply.Payload["pending_tools"].(int); got != 2 && reply.Payload["pending_tools"] != 2 {
		t.Fatalf("reply pending_tools = %v, want 2", reply.Payload["pending_tools"])
	}
	if got, _ := reply.Payload["rate_limit_remaining"]; got != 3 && got != float64(3) {
		t.Fatalf("reply rate_limit_remaining = %v, want 3", got)
	}
	replyTools, ok := reply.Payload["tracked_tools"].([]map[string]any)
	if !ok || len(replyTools) != 2 {
		t.Fatalf("reply tracked_tools = %#v, want 2 entries", reply.Payload["tracked_tools"])
	}
	if replyTools[0]["status"] != "pending" || replyTools[0]["call_id"] == "" || replyTools[0]["name"] != "t" || replyTools[0]["event"] != "run" {
		t.Fatalf("reply tracked tool = %#v", replyTools[0])
	}

	// Neither activity event is a model tool.
	for _, def := range w.LLMToolDefs() {
		if def.Name == ToolNameOfCapability(Capability{Event: TypeWorkerActivityStatus}) {
			t.Fatalf("worker.activity.status must not be a model tool")
		}
	}
}

// TestActivityTrackedAsyncTools verifies parked async calls stay visible in
// activity facts and changed broadcasts until their late result arrives, and
// that changes to the tracker snapshot trigger activity.changed.
func TestActivityTrackedAsyncTools(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.mu.Lock()
	w.requestTracker.AddEvent("workspace", "bash", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "sync", ToolName: "bash"},
	})
	w.requestTracker.AddEvent("workspace", "worker.retry", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "bg", ToolName: "request"},
	})
	w.requestTracker.Park("bg", requesttracker.PreemptCauseAsync)
	facts := w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()

	if facts.PendingTools != 1 || len(facts.TrackedTools) != 2 {
		t.Fatalf("facts = %+v, want 1 pending and 2 tracked", facts)
	}
	byID := map[string]TrackedTool{}
	for _, tool := range facts.TrackedTools {
		byID[tool.CallID] = tool
	}
	bg := byID["bg"]
	if bg.Name != "request" || bg.Event != "worker.retry" || bg.TargetID != "workspace" ||
		bg.Status != "parked" || bg.ParkCause != "async" || bg.IssuedAt == 0 {
		t.Fatalf("async tracked tool = %+v", bg)
	}
	if sync := byID["sync"]; sync.Name != "bash" || sync.Event != "bash" || sync.Status != "pending" || sync.ParkCause != "" {
		t.Fatalf("sync tracked tool = %+v", sync)
	}

	changed := ch.eventsOf(TypeWorkerActivityChanged)
	if len(changed) != 1 {
		t.Fatalf("changed events = %d, want 1", len(changed))
	}
	payloadTools, _ := changed[0].Payload["tracked_tools"].([]map[string]any)
	if len(payloadTools) != 2 {
		t.Fatalf("changed tracked_tools = %#v, want 2", changed[0].Payload["tracked_tools"])
	}
	foundAsync := false
	for _, tool := range payloadTools {
		if tool["call_id"] == "bg" && tool["event"] == "worker.retry" && tool["status"] == "parked" && tool["park_cause"] == "async" {
			foundAsync = true
		}
	}
	if !foundAsync {
		t.Fatalf("changed payload lost the async tool: %#v", payloadTools)
	}

	// The late result removes the parked call and emits another change.
	late := event.New(event.TypeRequestCompleted, "workspace", nil)
	late.RequestId = "bg"
	w.mu.Lock()
	if got := w.requestTracker.ResolveLate(late); got == nil {
		w.mu.Unlock()
		t.Fatal("late result did not resolve parked async call")
	}
	facts = w.activityFactsLocked()
	w.refreshActivityLocked()
	w.mu.Unlock()
	if len(facts.TrackedTools) != 1 || facts.TrackedTools[0].CallID != "sync" || facts.PendingTools != 1 {
		t.Fatalf("after late result facts = %+v", facts)
	}
	if got := len(ch.eventsOf(TypeWorkerActivityChanged)); got != 2 {
		t.Fatalf("changed events after late result = %d, want 2", got)
	}
}

func TestRateLimitBackoffMarker(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	announceElapse(w, "timer")
	cause := &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429"}
	if err := w.scheduleRateLimitBackoff("tr", cause); err == nil {
		t.Fatal("want backoff error")
	}
	w.mu.Lock()
	waiting, remaining := w.rateLimit.waiting(), w.rateLimit.remaining()
	w.mu.Unlock()
	if !waiting || remaining != maxRateLimitRetries-1 {
		t.Fatalf("after first 429: waiting=%v remaining=%d, want true/%d", waiting, remaining, maxRateLimitRetries-1)
	}

	// No timer worker: no reminder can be scheduled, so the round fails with the
	// original error instead of pausing forever with a stale marker.
	ch2 := newTestChannel()
	w2 := newTestWorker(nil, ch2)
	if err := w2.scheduleRateLimitBackoff("tr", cause); err == nil || err.Error() != cause.Error() {
		t.Fatalf("without timer: err = %v, want original error", err)
	}
	w2.mu.Lock()
	if w2.rateLimit.waiting() || w2.rateLimit.attempts != 0 {
		t.Fatalf("without timer: waiting=%v attempts=%d, want false/0", w2.rateLimit.waiting(), w2.rateLimit.attempts)
	}
	w2.mu.Unlock()
}

// ── capability_test.go ──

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
	w := NewBaseReasonWorker(Config{ID: "r1", Events: ch, Provider: &staticProvider{}, Collaborators: []string{"ally"}})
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

// ── context_test.go ──

// TestContextStatusQuery verifies context.status answers with the round's
// accounting, the prompt composition rescaled to it, the live transcript size
// and the budgets — the same numbers reason.response reports, from one source.
func TestContextStatusQuery(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(&staticProvider{}, ch)
	cached := 900

	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: string(make([]byte, 400))}},
	}}})
	w.mu.Lock()
	w.contextWindow = 1000
	w.roundBreakdown = []contextSection{
		{Key: breakdownSystem, Tokens: 400},
		{Key: breakdownMessagesUser, Tokens: 600},
	}
	w.recordContextUsage(llm.Message{Usage: &llm.Usage{
		InputTokens: 1000, OutputTokens: 50, TotalTokens: 1050, CacheReadTokens: &cached,
	}})
	w.mu.Unlock()

	evt := event.New(TypeContextStatus, "caller", nil)
	evt.RequestId = "call-1"
	evt.TraceID = "trace-1"
	w.process(context.Background(), evt)

	replies := ch.eventsOf(event.TypeRequestCompleted)
	if len(replies) != 1 {
		t.Fatalf("expected one request.completed reply, got %d", len(replies))
	}
	if replies[0].TraceID != "trace-1" || replies[0].RequestId != "call-1" {
		t.Fatalf("reply did not echo the request: %+v", replies[0])
	}
	b, err := json.Marshal(replies[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		ContextWindow    int     `json:"context_window"`
		OccupancyPercent float64 `json:"occupancy_percent"`
		UsedTokens       int     `json:"used_tokens"`
		InputTokens      int     `json:"input_tokens"`
		CacheReadTokens  int     `json:"cache_read_tokens"`
		CacheHitPercent  float64 `json:"cache_hit_percent"`
		Rounds           uint64  `json:"rounds"`
		TranscriptTokens int     `json:"transcript_tokens"`
		Messages         int     `json:"messages"`
		BudgetSoft       float64 `json:"budget_soft"`
		BudgetHard       float64 `json:"budget_hard"`
		Breakdown        []struct {
			Key    string `json:"key"`
			Tokens int    `json:"tokens"`
		} `json:"breakdown"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v (payload=%s)", err, b)
	}

	if snap.ContextWindow != 1000 || snap.UsedTokens != 1050 || snap.Rounds != 1 {
		t.Fatalf("usage fields = %+v", snap)
	}
	if snap.OccupancyPercent != 105 {
		t.Fatalf("occupancy = %v, want 105", snap.OccupancyPercent)
	}
	if snap.CacheReadTokens != 900 || snap.CacheHitPercent != 90 {
		t.Fatalf("cache fields = %d / %v, want 900 / 90", snap.CacheReadTokens, snap.CacheHitPercent)
	}
	if snap.Messages != 1 || snap.TranscriptTokens <= 0 {
		t.Fatalf("transcript fields = %d messages / %d tokens", snap.Messages, snap.TranscriptTokens)
	}
	if snap.BudgetSoft <= 0 || snap.BudgetHard <= snap.BudgetSoft {
		t.Fatalf("budgets = %v / %v", snap.BudgetSoft, snap.BudgetHard)
	}
	sum := 0
	for _, s := range snap.Breakdown {
		sum += s.Tokens
	}
	// Two prompt sections plus the round's output segment, summing to the
	// reported total.
	if len(snap.Breakdown) != 3 || sum != 1050 {
		t.Fatalf("breakdown should rescale to the reported total 1050, got %+v", snap.Breakdown)
	}

	// Advertised to peers (not Internal), so the control plane can ask too —
	// but absent from the reason family's own tool scope, so the model never
	// sees it as one of its tools.
	var advertised bool
	for _, entry := range w.WatchEntries(false) {
		if entry["event"] == string(TypeContextStatus) {
			advertised = true
		}
	}
	if !advertised {
		t.Fatal("context.status should be in the peer-facing ready contract")
	}
	for _, def := range w.LLMToolDefs() {
		if def.Name == string(TypeContextStatus) {
			t.Fatalf("context.status must not be one of the model's tools: %+v", def)
		}
	}
}

// TestContextStatusBeforeFirstRound verifies the query still answers before any
// round completed: window, transcript size and budgets, with rounds=0 and no
// usage fields invented.
func TestContextStatusBeforeFirstRound(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(&staticProvider{}, ch)
	w.mu.Lock()
	w.contextWindow = 8000
	w.mu.Unlock()

	w.process(context.Background(), event.New(TypeContextStatus, "caller", nil))

	replies := ch.eventsOf(event.TypeRequestCompleted)
	if len(replies) != 1 {
		t.Fatalf("expected one reply, got %d", len(replies))
	}
	payload := replies[0].Payload
	if payload["context_window"] != 8000 {
		t.Fatalf("context_window = %v", payload["context_window"])
	}
	if payload["rounds"] != uint64(0) {
		t.Fatalf("rounds = %v, want 0", payload["rounds"])
	}
	if _, ok := payload["input_tokens"]; ok {
		t.Fatalf("no round yet, so no usage should be reported: %+v", payload)
	}
}

// TestContextUsageSurvivesSnapshot verifies the accounting is part of the
// worker state: it comes back after a restore, and the round counter keeps
// counting from where it left off.
func TestContextUsageSurvivesSnapshot(t *testing.T) {
	cached := 900
	w1 := newTestWorker(&staticProvider{}, newTestChannel())
	w1.mu.Lock()
	w1.contextWindow = 1000
	w1.roundBreakdown = []contextSection{{Key: breakdownSystem, Tokens: 1000}}
	w1.recordContextUsage(llm.Message{Usage: &llm.Usage{
		InputTokens: 1000, OutputTokens: 50, TotalTokens: 1050, CacheReadTokens: &cached,
	}})
	w1.mu.Unlock()

	snap, err := w1.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	w2 := newTestWorker(&staticProvider{}, newTestChannel())
	if err := w2.Restore(snap); err != nil {
		t.Fatal(err)
	}
	w2.mu.Lock()
	cu := w2.contextUsage
	w2.mu.Unlock()
	if cu == nil {
		t.Fatal("context usage did not survive the snapshot")
	}
	if cu.InputTokens != 1000 || cu.OutputTokens != 50 || cu.Rounds != 1 || cu.At == 0 {
		t.Fatalf("restored usage = %+v", cu)
	}
	if cu.CacheReadTokens == nil || *cu.CacheReadTokens != 900 {
		t.Fatalf("restored cache read = %+v", cu.CacheReadTokens)
	}
	if len(cu.Breakdown) != 1 || cu.Breakdown[0].Key != breakdownSystem {
		t.Fatalf("restored breakdown = %+v", cu.Breakdown)
	}

	// The counter continues across the restore rather than restarting at 1.
	w2.mu.Lock()
	w2.recordContextUsage(llm.Message{Usage: &llm.Usage{InputTokens: 10, OutputTokens: 1, TotalTokens: 11}})
	rounds := w2.contextUsage.Rounds
	w2.mu.Unlock()
	if rounds != 2 {
		t.Fatalf("rounds after restore = %d, want 2", rounds)
	}
}

// TestContextStatusRestoresLazyWorker verifies a transient context.status
// query still loads the persisted snapshot before answering. Without the
// reason-specific restore filter, a lazy-restored worker after a restart
// answered from a blank contextUsage and the detail panel showed no data.
func TestContextStatusRestoresLazyWorker(t *testing.T) {
	cached := 900
	w1 := newTestWorker(&staticProvider{}, newTestChannel())
	w1.mu.Lock()
	w1.contextWindow = 1000
	w1.roundBreakdown = []contextSection{{Key: breakdownSystem, Tokens: 1000}}
	w1.recordContextUsage(llm.Message{Usage: &llm.Usage{
		InputTokens: 1000, OutputTokens: 50, TotalTokens: 1050, CacheReadTokens: &cached,
	}})
	w1.mu.Unlock()
	snap, err := w1.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	ch := newTestChannel()
	w2 := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})
	w2.SetRestoreTrigger(func() error { return w2.Restore(snap) })
	if w2.Restored() {
		t.Fatal("worker with lazy restore trigger should start unrestored")
	}

	evt := event.New(TypeContextStatus, "caller", nil)
	evt.RequestId = "ctx-after-restart"
	evt.Transient = true // read-only query, omitted from durable history
	if !w2.PrepareEvent(evt) {
		t.Fatal("context.status should be prepared after restoring the snapshot")
	}
	w2.process(context.Background(), evt)

	replies := ch.eventsOf(event.TypeRequestCompleted)
	if len(replies) != 1 {
		t.Fatalf("expected one context.status reply, got %d", len(replies))
	}
	var snapOut struct {
		ContextWindow int    `json:"context_window"`
		UsedTokens    int    `json:"used_tokens"`
		Rounds        uint64 `json:"rounds"`
		Breakdown     []struct {
			Key    string `json:"key"`
			Tokens int    `json:"tokens"`
		} `json:"breakdown"`
	}
	b, _ := json.Marshal(replies[0].Payload)
	if err := json.Unmarshal(b, &snapOut); err != nil {
		t.Fatal(err)
	}
	if snapOut.UsedTokens != 1050 || snapOut.Rounds != 1 {
		t.Fatalf("context.status after lazy restore = %+v", snapOut)
	}
	if len(snapOut.Breakdown) == 0 {
		t.Fatal("context.status after lazy restore lost the breakdown")
	}
}

// ── contextbreakdown_test.go ──

// ── defaults_test.go ──

// TestCoreExtensionsRegistered verifies the default worker registers its
// toolkit on the extension registry: send_message / search / context
// ops each as their own event type, and the context ops as self-editing
// meta extensions.
func TestCoreExtensionsRegistered(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Events: newMockChannel()})

	// Own extensions reach the LLM through discovery (the self-directed
	// worker.ready), so the registry is the source of truth to assert against.
	registered := func(evt event.EventType) bool {
		for _, e := range w.Extensions() {
			if e.Event == evt {
				return true
			}
		}
		return false
	}

	if !registered(event.EventType("message")) {
		t.Fatal("message not registered under its own event type")
	}
	if !registered(TypeContextCompress) {
		t.Fatal("context.compress not registered as a self-editing meta extension")
	}
	// search / describe are NOT the reason worker's tools anymore
	// — the fleet directory lives on the HOST worker, so a reason worker does
	// not surface peer-reason capabilities as callable tools.
	if registered("search") || registered("describe") {
		t.Fatal("search / describe must not be registered on the reason worker (host owns the directory)")
	}
}

// TestHandleSendMessageSendsAppendInput verifies send_message delivers the
// message as a worker.input event in append mode (input_mode:"append") — a
// gentle wake-up that does not interrupt the target's in-flight reasoning.
func TestHandleSendMessageSendsAppendInput(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "w1", Events: ch})

	handleSendMessage(w.BaseReasonWorker, "call-1", "send_message", "w1", "trace-1", map[string]any{
		"target": "w2",
		"text":   "hi",
	})

	inputs := ch.eventsOf(event.TypeWorkerInput)
	if len(inputs) != 1 {
		t.Fatalf("sent %d worker.input events, want 1", len(inputs))
	}
	in := inputs[0]
	if in.WorkerId != "w1" {
		t.Fatalf("input from = %q, want w1", in.WorkerId)
	}
	if text, _ := in.Payload["text"].(string); text != "hi" {
		t.Fatalf("text = %q, want hi", text)
	}
	if mode, _ := in.Payload["input_mode"].(string); mode != "append" {
		t.Fatalf("input_mode = %q, want append", mode)
	}
}

// TestCoreToolPolicy verifies the reason worker's tool list is exactly the two
// built-in sends — message and request — and nothing else. Everything else
// (capability workers' tools, the directory's lookups, the worker's own meta
// events) is reachable only through request; run was retired.
func TestCoreToolPolicy(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Events: newMockChannel()})

	// The self-directed ready carries the full contract (Internal included).
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, w.ID(), map[string]any{
		"worker_id": w.ID(),
		"watch":     w.WatchEntries(true),
	}))
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "directory", map[string]any{
		"type":      "directory",
		"worker_id": "directory",
		"watch": []map[string]any{
			{"event": "search"},
			{"event": "describe"},
			{"event": "search"},
		},
	}))
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "workspace", map[string]any{
		"type":      "workspace",
		"worker_id": "workspace",
		"watch":     []map[string]any{{"event": "bash"}},
	}))
	// A directory worker, and a same-typed one with a non-default id: neither
	// contributes a tool any more — discovery is reached with request.
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "dir-2", map[string]any{
		"type":      "directory",
		"worker_id": "dir-2",
		"watch":     []map[string]any{{"event": "custom_lookup"}},
	}))

	got := make(map[string]bool)
	for _, d := range w.LLMToolDefs() {
		got[d.Name] = true
	}
	for _, want := range []string{"message", "request"} {
		if !got[want] {
			t.Fatalf("expected %q in LLM tool list, got %v", want, keysOf(got))
		}
	}
	for _, unwanted := range []string{
		"directory__search", "directory__describe", "dir-2__custom_lookup",
		"context_compress", "program_query", "program_attach", "program_detach",
		"provider_switch", "provider_list", "provider_current",
		"workspace__bash",
	} {
		if got[unwanted] {
			t.Fatalf("%q must be request-only, got %v", unwanted, keysOf(got))
		}
	}
}

func keysOf(m map[string]bool) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// TestPresenceAndContractSplit verifies ready is presence only (type +
// description, no watch) while Contract renders the peer-facing extension list.
func TestPresenceAndContractSplit(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "w1", Events: ch})

	w.AnnounceReady()

	ready := ch.eventsOf(event.TypeWorkerReady)
	if len(ready) != 1 {
		t.Fatalf("expected one ready announcement, got %d", len(ready))
	}
	if ready[0].ExcludeWorkerID != w.ID() {
		t.Fatal("presence broadcast must exclude the sender")
	}
	if _, has := ready[0].Payload["watch"]; has {
		t.Fatalf("ready must not carry a contract: %+v", ready[0].Payload)
	}
	if ready[0].Payload["type"] != "reason" {
		t.Fatalf("ready type = %v, want reason", ready[0].Payload["type"])
	}
	if _, has := ready[0].Payload["description"]; !has {
		t.Fatalf("ready must carry a description: %+v", ready[0].Payload)
	}

	contract := w.Contract()
	responds, _ := contract["responds_to"].([]map[string]any)
	has := func(evt string) bool {
		for _, e := range responds {
			if e["event"] == evt {
				return true
			}
		}
		return false
	}
	if !has("provider.switch") {
		t.Fatal("contract must include peer-facing provider.switch")
	}
	if has("message") {
		t.Fatal("contract must exclude Internal message")
	}
	if contract["worker_id"] != "w1" || contract["type"] != "reason" {
		t.Fatalf("contract identity = %+v", contract)
	}
}

// TestRequestToolSchemaShape verifies the request tool advertises the flat
// target/event/payload object contract explicitly, so models see the JSON
// object requirement and cannot mistake request/params for valid wrappers.
func TestRequestToolSchemaShape(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Events: newMockChannel()})
	var req *llm.ToolDef
	for _, d := range w.LLMToolDefs() {
		if d.Name == "request" {
			d := d
			req = &d
			break
		}
	}
	if req == nil {
		t.Fatal("request tool definition missing")
	}
	if !strings.Contains(req.Description, "flat JSON object") || !strings.Contains(req.Description, "never a JSON-encoded string") {
		t.Fatalf("request description does not state the shape constraint: %q", req.Description)
	}
	if got, _ := req.Parameters["additionalProperties"].(bool); got {
		t.Fatalf("request schema should forbid additionalProperties: %#v", req.Parameters)
	}
	required, _ := req.Parameters["required"].([]any)
	want := map[string]bool{"target": false, "event": false, "payload": false}
	for _, r := range required {
		if name, ok := r.(string); ok {
			if _, exists := want[name]; exists {
				want[name] = true
			}
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("request schema required missing %q: %#v", name, req.Parameters["required"])
		}
	}
	props, _ := req.Parameters["properties"].(map[string]any)
	payload, _ := props["payload"].(map[string]any)
	if payload["type"] != "object" {
		t.Fatalf("payload schema type = %v, want object", payload["type"])
	}
	desc, _ := payload["description"].(string)
	if !strings.Contains(desc, "never a string") || !strings.Contains(desc, "request/params/arguments") {
		t.Fatalf("payload description missing shape warning: %q", desc)
	}
	if _, ok := props["timeout_ms"]; ok {
		t.Fatalf("legacy timeout_ms property should be gone: %#v", props)
	}
	asyncProp, _ := props["async"].(map[string]any)
	if asyncProp["type"] != "boolean" {
		t.Fatalf("async schema type = %v, want boolean", asyncProp["type"])
	}
	timeout, _ := props["timeout"].(map[string]any)
	if timeout["type"] != "integer" {
		t.Fatalf("timeout schema type = %v, want integer", timeout["type"])
	}
	if _, ok := timeout["minimum"]; !ok {
		t.Fatalf("timeout schema missing minimum: %#v", timeout)
	}
	timeoutDesc, _ := timeout["description"].(string)
	for _, want := range []string{"Optional", "seconds", "longest", "payload", "async=true"} {
		if !strings.Contains(timeoutDesc, want) {
			t.Fatalf("timeout description missing %q: %q", want, timeoutDesc)
		}
	}
	for _, r := range required {
		if r == "timeout" {
			t.Fatalf("timeout must be optional: %#v", required)
		}
	}
	if !strings.Contains(req.Description, "timeout") {
		t.Fatalf("request description missing timeout: %q", req.Description)
	}
}

// TestDefaultToolsDeclareResponse verifies the reason toolkit's own generated
// tools describe their reply as well: the model sees them every round, and a
// PTC script can reach them through request, so an undeclared reply there would
// be the blind spot peer tools no longer have.
func TestDefaultToolsDeclareResponse(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Events: newMockChannel()})
	want := []event.EventType{
		TypeMessage, TypeRequest, TypeContextCompress,
		TypeProgramQuery, TypeProgramAttach, TypeProgramDetach,
	}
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

// ── program.* extensions (registered by defaults.go) ─────────────────────

const progTestTimeout = 2 * time.Second

// selfLoopChannel wraps mockChannel to model the engine's directed-delivery
// semantics: a Send addressed to the worker itself lands in its watch mailbox
// (production routes it there; plain mockChannel only records). Broadcasts
// stay record-only, matching what the assertions rely on.
type selfLoopChannel struct {
	*mockChannel
}

func (c *selfLoopChannel) Send(_ context.Context, evt event.Event, targets ...string) error {
	if err := c.mockChannel.Send(context.Background(), evt, targets...); err != nil {
		return err
	}
	for _, t := range targets {
		if t == "r1" {
			c.in <- evt
		}
	}
	return nil
}

// TestProgramQueryViaBus drives program.query through the real dispatch path
// (watch loop → process → DispatchExtension → handler). This is the path the
// direct method tests miss: process holds w.mu for the whole dispatch, so a
// handler that takes w.mu itself self-deadlocks the event loop — exactly the
// bug this guards against (the worker would hang and no reply would appear).
func TestProgramQueryViaBus(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop() })

	ch.in <- event.New(TypeProgramQuery, "tester", map[string]any{})
	waitCond(t, progTestTimeout, func() bool {
		return len(ch.eventsOf(event.TypeRequestCompleted)) > 0
	}, "request.completed reply for program.query")

	completed := ch.eventsOf(event.TypeRequestCompleted)[0]
	res := event.ReplyText(completed.Payload)
	var programs []program.Program
	if err := json.Unmarshal([]byte(res), &programs); err != nil {
		t.Fatalf("query result is not valid JSON: %v (result=%q)", err, res)
	}
	if len(programs) != 0 {
		t.Fatalf("expected empty program list, got %+v", programs)
	}
}

// TestProgramAttachDetachViaBus mounts and unmounts a program through the real
// dispatch path and verifies the durable-change signal fires and a follow-up
// query sees the change.
func TestProgramAttachDetachViaBus(t *testing.T) {
	var patch map[string]any
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch,
		PatchConfig: func(m map[string]any) error { patch = m; return nil }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop() })

	ch.in <- event.New(TypeProgramAttach, "tester", map[string]any{
		"name":         "p1",
		"content_type": "playbook",
		"description":  "test playbook",
	})
	waitCond(t, progTestTimeout, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if event.ReplyText(e.Payload) == "attached program p1" {
				return true
			}
		}
		return false
	}, "request.completed for program.attach")
	waitCond(t, progTestTimeout, func() bool { return patch != nil }, "declaration write")
	if progs, _ := patch["programs"].([]any); len(progs) != 1 {
		t.Fatalf("persisted programs = %v, want one entry", patch["programs"])
	}

	// Query again: the added program must be visible.
	ch.in <- event.New(TypeProgramQuery, "tester", map[string]any{})
	waitCond(t, progTestTimeout, func() bool {
		return len(ch.eventsOf(event.TypeRequestCompleted)) >= 2
	}, "request.completed reply for second program.query")
	completed := ch.eventsOf(event.TypeRequestCompleted)[1]
	res := event.ReplyText(completed.Payload)
	var programs []program.Program
	if err := json.Unmarshal([]byte(res), &programs); err != nil {
		t.Fatalf("query result is not valid JSON: %v (result=%q)", err, res)
	}
	if len(programs) != 1 || programs[0].Name != "p1" {
		t.Fatalf("query after add: programs=%+v", programs)
	}
	// The path travels with the entry so callers can load its content from
	// the program worker.
	if programs[0].Path != "p1" {
		t.Fatalf("query after add: Path = %q, want %q", programs[0].Path, "p1")
	}

	// Detaching the same program succeeds and is visible.
	ch.in <- event.New(TypeProgramDetach, "tester", map[string]any{"name": "p1"})
	waitCond(t, progTestTimeout, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if r, _ := e.Payload["result"].(string); r == "detached program p1" {
				return true
			}
		}
		return false
	}, "request.completed for program.detach")
}

// TestProgramFromArgsPinsPathAndPlaybookReference covers the two rules that
// make a query result usable: every program carries Path == its name (so
// program__read has an address to take), and a playbook stores no content
// (it is only a reference into the program worker).
func TestProgramFromArgsPinsPathAndPlaybookReference(t *testing.T) {
	instr, err := programFromArgs(map[string]any{
		"name": "rules", "content_type": "instruction", "content": "do this",
	})
	if err != nil {
		t.Fatalf("instruction: %v", err)
	}
	if instr.Path != "rules" || instr.EntryContent.Path != "rules" {
		t.Fatalf("instruction Path = %q / entry %q, want rules", instr.Path, instr.EntryContent.Path)
	}
	if instr.EntryContent.Content != "do this" {
		t.Fatalf("instruction content = %q, want it kept", instr.EntryContent.Content)
	}

	pb, err := programFromArgs(map[string]any{
		"name": "deploy", "content_type": "playbook", "content": "should be dropped",
	})
	if err != nil {
		t.Fatalf("playbook: %v", err)
	}
	if pb.Path != "deploy" {
		t.Fatalf("playbook Path = %q, want deploy", pb.Path)
	}
	if pb.EntryContent.Content != "" {
		t.Fatalf("playbook content = %q, want empty (reference only)", pb.EntryContent.Content)
	}

	if _, err := programFromArgs(map[string]any{
		"name": "bad", "content_type": "instruction",
	}); err == nil {
		t.Fatal("instruction without content: want error")
	}
}

// int32c is a tiny atomic counter for the durable-change hook.
type int32c struct {
	v atomic.Int32
}

func (c *int32c) add() { c.v.Add(1) }
func (c *int32c) get() int32 {
	return c.v.Load()
}

// scriptedProvider plays a fixed sequence of assistant messages: round 1 attaches
// a program via program_attach, round 2 lists them via program_query, round 3
// answers with text — the exact add→query flow, driven through real reasoning
// rounds so tool results land in the transcript.
type scriptedProvider struct {
	mu     sync.Mutex
	rounds int
}

func (p *scriptedProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, nil
}

func (p *scriptedProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.rounds++
	n := p.rounds
	p.mu.Unlock()
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextEnd{})
	switch n {
	case 1:
		es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "tool_calls",
			Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "program_attach",
				ToolCallID:    "call_add",
				ToolArguments: `{"name":"p1","content_type":"playbook","description":"d"}`}}})
	case 2:
		es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "tool_calls",
			Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "program_query",
				ToolCallID: "call_query", ToolArguments: `{}`}}})
	default:
		es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "done"}}})
	}
	return es, nil
}

func (p *scriptedProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

// TestProgramToolCallAdvancesRound is the end-to-end regression for the reply
// path: the update's tool result must resolve and start the next round, and
// the query's serialized list must reach the transcript as the tool's text —
// resultOutcome reads the reply's "result" field when present, so a reply that
// carries its data under any other key would otherwise leave the LLM an EMPTY
// tool result (it would conclude the list is empty even though the query
// succeeded).
func TestProgramToolCallAdvancesRound(t *testing.T) {
	prov := &scriptedProvider{}
	ch := &selfLoopChannel{mockChannel: newMockChannel()}
	w := NewWorker(Config{ID: "r1", Provider: prov, Events: ch})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop() })

	// The self-ready announcement is queued first: tool dispatch resolves
	// capabilities through the discovery universe (HandleWorkerReady), which
	// in production is fed by the self-ready round-trip. The mock channel's
	// Send only records — it does not loop back into the watch loop — so the
	// test replays that announcement explicitly. FIFO ordering guarantees it
	// is processed before the input.
	ch.in <- event.New(event.TypeWorkerReady, "r1", map[string]any{
		"worker_id": "r1",
		"type":      "reason",
		"watch":     w.WatchEntries(true),
	})
	ch.in <- event.New(event.TypeWorkerInput, "tester", map[string]any{"text": "add then list your programs"})

	// Round 3 runs ("done") only if both tool results resolved.
	waitCond(t, progTestTimeout, func() bool {
		for _, e := range ch.eventsOf("reason.response") {
			if texts, ok := e.Payload["content"].([]any); ok && len(texts) > 0 {
				if s, _ := texts[0].(string); s == "done" {
					return true
				}
			}
		}
		return false
	}, "final reasoning round after update and query tool results")

	// The query's serialized list reached the transcript as tool-result text.
	waitCond(t, progTestTimeout, func() bool {
		for _, msg := range w.Messages() {
			for _, block := range msg.Content {
				if block.Type == llm.ContentText && strings.Contains(block.Text, `"name":"p1"`) {
					return true
				}
			}
		}
		return false
	}, "query result JSON in the transcript")
}

// recordingProvider answers every reasoning round with plain text and records
// the system prompt each request carried, so a test can assert that the head of
// the request stayed byte-identical across a program change.
type recordingProvider struct {
	mu      sync.Mutex
	prompts []string
}

func (p *recordingProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, nil
}

func (p *recordingProvider) CompleteStream(_ context.Context, req *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.prompts = append(p.prompts, req.Context.SystemPrompt)
	p.mu.Unlock()
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}

func (p *recordingProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func (p *recordingProvider) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.prompts...)
}

// TestProgramChangeStaysOutOfPromptAfterFirstRound is the end-to-end contract of
// the prompt-cache optimization: once a request has gone out, an attach is
// recorded as a [system] note (carrying the instruction's text, so the rule is
// in force immediately) while every request's system prompt keeps its original
// bytes. Only a compaction folds the change in.
func TestProgramChangeStaysOutOfPromptAfterFirstRound(t *testing.T) {
	prov := &recordingProvider{}
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Provider: prov, Events: ch})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop() })

	// One round first: this is what puts a prompt into the provider's cache.
	ch.in <- event.New(event.TypeWorkerInput, "tester", map[string]any{"text": "begin"})
	waitCond(t, progTestTimeout, func() bool { return len(prov.recorded()) >= 1 }, "first reasoning round")

	ch.in <- event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "rules", "content_type": "instruction", "content": "ALWAYS-X",
	})
	waitCond(t, progTestTimeout, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if event.ReplyText(e.Payload) == "attached program rules" {
				return true
			}
		}
		return false
	}, "request.completed for program.attach")

	// The change is in force immediately: the note carries the rule's text.
	waitCond(t, progTestTimeout, func() bool {
		for _, msg := range w.Messages() {
			for _, block := range msg.Content {
				if block.Type == llm.ContentText &&
					strings.Contains(block.Text, "[system] A new instruction program") &&
					strings.Contains(block.Text, "ALWAYS-X") {
					return true
				}
			}
		}
		return false
	}, "[system] note describing the attach")

	// Another round must still not put it in the prompt (no reset boundary yet).
	ch.in <- event.New(event.TypeWorkerInput, "tester", map[string]any{"text": "keep going"})
	waitCond(t, progTestTimeout, func() bool { return len(prov.recorded()) >= 2 }, "second reasoning round")
	for i, prompt := range prov.recorded() {
		if strings.Contains(prompt, "ALWAYS-X") {
			t.Fatalf("round %d put the pending program into the system prompt; it belongs in the note until a compaction:\n%s", i, prompt)
		}
	}
}

// TestProgramOpNoteWording pins the note's contract: an attached instruction
// travels with its full text (it is in force only through this note until the
// prompt is re-rendered), a playbook travels as a reference, and an oversized
// instruction degrades to a pointer instead of a rule cut off mid-character.
func TestProgramOpNoteWording(t *testing.T) {
	instr := program.Program{
		Meta:         program.Meta{Name: "rules", ContentType: program.ContentTypeInstruction},
		Path:         "rules",
		EntryContent: program.ProgramContent{Content: "ALWAYS do X"},
	}
	n := programOpNote(ProgramOp{Kind: ProgramOpAttach, Program: &instr, Name: "rules", ContentType: program.ContentTypeInstruction})
	if !strings.Contains(n, "in force") || !strings.Contains(n, "ALWAYS do X") {
		t.Fatalf("instruction note must state the rule and its text, got: %q", n)
	}

	book := program.Program{
		Meta: program.Meta{Name: "deploy", ContentType: program.ContentTypePlaybook, Description: "how to deploy", Tags: []string{"ops"}},
		Path: "deploy",
	}
	n = programOpNote(ProgramOp{Kind: ProgramOpAttach, Program: &book, Name: "deploy", ContentType: program.ContentTypePlaybook})
	if !strings.Contains(n, "how to deploy") || !strings.Contains(n, `program__read("deploy")`) {
		t.Fatalf("playbook note must be a usable reference, got: %q", n)
	}

	n = programOpNote(ProgramOp{Kind: ProgramOpDetach, Name: "rules", ContentType: program.ContentTypeInstruction})
	if !strings.Contains(n, "no longer in force") {
		t.Fatalf("instruction detach must revoke the rule, got: %q", n)
	}

	// Oversized instruction: multibyte text must not be cut mid-rune, and the
	// note points at the authoritative copy instead.
	huge := instr
	huge.EntryContent.Content = strings.Repeat("規", programNoteMaxBytes)
	n = programOpNote(ProgramOp{Kind: ProgramOpAttach, Program: &huge, Name: "rules", ContentType: program.ContentTypeInstruction})
	if !utf8.ValidString(n) {
		t.Fatalf("note must stay valid UTF-8 after truncation: %q", n[len(n)-40:])
	}
	if !strings.Contains(n, `program__read("rules")`) {
		t.Fatalf("truncated instruction must hand over the path, got: %q", n)
	}
}

// TestProgramChangeBeforeFirstRoundIsNotNoted: with no request sent yet there is
// no cached prefix to protect, so the change is rendered directly and no note is
// appended (it would only duplicate the prompt).
func TestProgramChangeBeforeFirstRoundIsNotNoted(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop() })

	ch.in <- event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "rules", "content_type": "instruction", "content": "ALWAYS-X",
	})
	waitCond(t, progTestTimeout, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if event.ReplyText(e.Payload) == "attached program rules" {
				return true
			}
		}
		return false
	}, "request.completed for program.attach")

	for _, msg := range w.Messages() {
		for _, block := range msg.Content {
			if block.Type == llm.ContentText && strings.Contains(block.Text, "[system] A new instruction program") {
				t.Fatalf("no note should be appended before the first request: %q", block.Text)
			}
		}
	}
}

// reasoningPromptProvider records the system prompt of every reasoning request
// it serves. Summarization requests are recognized by the digest directive and
// excluded, so the recording is exactly the worker's own request head.
type reasoningPromptProvider struct {
	mu      sync.Mutex
	prompts []string
}

func (p *reasoningPromptProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return &llm.CompletionResponse{Message: llm.Message{Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}}}, nil
}

func (p *reasoningPromptProvider) CompleteStream(_ context.Context, req *llm.CompletionRequest) (*llm.EventStream, error) {
	summarizing := req.Context != nil && strings.Contains(req.Context.SystemPrompt, "Summarize the following reasoning transcript")
	p.mu.Lock()
	if !summarizing {
		p.prompts = append(p.prompts, req.Context.SystemPrompt)
	}
	p.mu.Unlock()

	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}

func (p *reasoningPromptProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

func (p *reasoningPromptProvider) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.prompts...)
}

// TestCompactionFoldsPendingProgramIntoPrompt closes the loop: a program attached
// while a prompt was cached stays out of it, and the compaction that follows is
// the boundary at which the next round renders it — the ledger is settled exactly
// once, at the moment a cache reset is already paid for.
func TestCompactionFoldsPendingProgramIntoPrompt(t *testing.T) {
	prov := &reasoningPromptProvider{}
	ch := newMockChannel()
	// TailTokens=1 makes the compaction fold the history away, i.e. a real
	// rewrite — the reset boundary the ledger waits for.
	w := NewWorker(Config{ID: "r1", Provider: prov, Events: ch, TailTokens: 1})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop() })

	// A first round puts a prompt into the provider's cache.
	ch.in <- event.New(event.TypeWorkerInput, "tester", map[string]any{"text": "begin"})
	waitCond(t, progTestTimeout, func() bool { return len(prov.recorded()) >= 1 }, "first reasoning round")

	ch.in <- event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "rules", "content_type": "instruction", "content": "ALWAYS-X",
	})
	waitCond(t, progTestTimeout, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if event.ReplyText(e.Payload) == "attached program rules" {
				return true
			}
		}
		return false
	}, "request.completed for program.attach")

	// The auto-fired compression path (no tool call id) rewrites the transcript
	// and schedules the round that settles the ledger.
	ch.in <- event.New(TypeContextCompress, "tester", nil)
	waitCond(t, progTestTimeout, func() bool {
		prompts := prov.recorded()
		return len(prompts) >= 2 && strings.Contains(prompts[len(prompts)-1], "ALWAYS-X")
	}, "post-compaction round rendering the pending program")
}

// ── program_ledger_test.go ──

// TestProgramAttachDetach exercises the runtime program mutations: pure-add
// semantics (duplicate name rejected), locked protection on detach, and
// not-found errors.
func TestProgramAttachDetach(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)

	if _, err := w.AttachProgram(program.Program{
		Meta:         program.Meta{Name: "p1", ContentType: "instruction"},
		EntryContent: program.ProgramContent{Content: "x"},
	}); err != nil {
		t.Fatalf("attach p1: %v", err)
	}
	if _, err := w.AttachProgram(program.Program{Meta: program.Meta{Name: "p1", ContentType: "instruction"}}); err == nil {
		t.Fatal("duplicate attach should fail")
	}
	if _, err := w.DetachProgram("nope"); err == nil {
		t.Fatal("detach of missing program should fail")
	}

	// Locked programs may be attached but not detached via the meta-extension.
	if _, err := w.AttachProgram(program.Program{Meta: program.Meta{Name: "locked", ContentType: "playbook", Locked: true}}); err != nil {
		t.Fatalf("attach locked: %v", err)
	}
	if _, err := w.DetachProgram("locked"); err == nil {
		t.Fatal("detach of locked program should fail")
	}

	if _, err := w.DetachProgram("p1"); err != nil {
		t.Fatalf("detach p1: %v", err)
	}
	got := w.Programs()
	if len(got) != 1 || got[0].Name != "locked" {
		t.Fatalf("after ops: %+v", got)
	}
}

// TestProgramSnapshotRestoreOverrides verifies the single-attribute contract:
// once a worker has a snapshot, restore unconditionally overrides config, so a
// config-only program is dropped in favour of the snapshot's list.
// TestSnapshotCarriesNoProgramState: the program set is configuration now. A
// snapshot must not carry it, and a restore must leave the declaration's set in
// place instead of overriding it.
func TestSnapshotCarriesNoProgramState(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs = programState{Applied: []program.Program{
		{Meta: program.Meta{Name: "cfg-only", ContentType: "instruction"}, EntryContent: program.ProgramContent{Content: "c"}},
	}}
	if _, err := w.AttachProgram(program.Program{Meta: program.Meta{Name: "runtime", ContentType: "playbook"}}); err != nil {
		t.Fatal(err)
	}
	snap, err := w.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"program_state"`, `"programs"`} {
		if strings.Contains(string(snap), key) {
			t.Fatalf("snapshot carries %s: %s", key, snap)
		}
	}

	w2 := newTestWorker(&staticProvider{}, nil)
	w2.programs = programState{Applied: []program.Program{
		{Meta: program.Meta{Name: "other-cfg", ContentType: "instruction"}, EntryContent: program.ProgramContent{Content: "o"}},
	}}
	if err := w2.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if got := programNames(w2.Programs()); len(got) != 1 || got[0] != "other-cfg" {
		t.Fatalf("restore changed the configured programs: %v", got)
	}
}
func instrProgram(name, content string) program.Program {
	return program.Program{
		Meta:         program.Meta{Name: name, ContentType: program.ContentTypeInstruction},
		Path:         name,
		EntryContent: program.ProgramContent{Name: name, FormType: program.FormTypePrompt, Path: name, Content: content},
	}
}

func playbookProgram(name, desc string) program.Program {
	return program.Program{
		Meta: program.Meta{Name: name, ContentType: program.ContentTypePlaybook, Description: desc},
		Path: name,
	}
}

// mustAttachProgram records an attach through the handler-side entry point
// (which requires w.mu held).
func mustAttachProgram(t *testing.T, w *BaseReasonWorker, p program.Program) ProgramOp {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	op, err := w.AttachProgramLocked(p)
	if err != nil {
		t.Fatalf("attach %q: %v", p.Name, err)
	}
	return op
}

func mustDetachProgram(t *testing.T, w *BaseReasonWorker, name string) ProgramOp {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	op, err := w.DetachProgramLocked(name)
	if err != nil {
		t.Fatalf("detach %q: %v", name, err)
	}
	return op
}

func programNames(list []program.Program) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Name)
	}
	return out
}

// TestFoldTranscriptArmsOnlyOnRewrite pins the boundary criterion: it is read
// from the fold itself (a head is the transcript's new front), not declared by
// the caller. A compression that folds nothing must therefore be harmless —
// were the caller's own "rewrote" verdict trusted instead, one wrong boolean
// would re-render the prompt and throw away a warm prefix cache.
func TestFoldTranscriptArmsOnlyOnRewrite(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true
	w.tailTokens = 1 // a tiny tail budget so a two-message transcript really folds
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}},
	}}})
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	// No-op fold: the whole transcript fits the tail budget, so nothing is
	// folded and the ledger is not armed.
	res := w.foldTranscript(w.transcript.Fork(-1), digestForTest("older history"))
	if res.Applied {
		t.Fatalf("expected a no-op fold, got %+v", res)
	}
	if w.programs.ApplyPending {
		t.Fatal("a fold with no head must not arm the ledger")
	}
	if got := w.buildInstruction(); strings.Contains(got, "EXTRA RULE") {
		t.Fatalf("prompt must stay unchanged after a no-op fold:\n%s", got)
	}

	// Real compression: the digest replaces the front, so the fold arms it.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "more"}},
	}}})
	res = w.foldTranscript(w.transcript.Fork(-1), digestForTest("older history"))
	if !res.Applied {
		t.Fatalf("expected the fold to apply, got %+v", res)
	}
	if !w.programs.ApplyPending {
		t.Fatal("a fold that installs a new head must arm the ledger")
	}
	_, req := w.prepareReasoning()
	if !strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
		t.Fatalf("the round after a rewrite should render the ledger:\n%s", req.Context.SystemPrompt)
	}
}

// digestForTest builds a digest head the way the compactor does.
func digestForTest(text string) []llm.Message {
	return []llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "[context digest] " + text}}}}
}

// TestProgramLedgerDefersApply is the core contract: an operation is recorded,
// becomes effective immediately (the effective view and its checks see it), but
// the applied set — the only input of the system prompt — does not change.
func TestProgramLedgerDefersApply(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs.Applied = []program.Program{instrProgram("base", "BASE RULE")}

	before := w.buildInstruction()
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))
	mustAttachProgram(t, w, playbookProgram("book", "a procedure"))

	if got := w.buildInstruction(); got != before {
		t.Fatalf("system prompt changed with a pending ledger:\n%s", got)
	}
	if got := programNames(w.Programs()); len(got) != 3 || got[0] != "base" || got[1] != "extra" || got[2] != "book" {
		t.Fatalf("effective view should carry pending operations, got %v", got)
	}
	if len(w.programs.Delta) != 2 {
		t.Fatalf("ledger should hold 2 operations, got %d", len(w.programs.Delta))
	}
	if len(w.programs.Applied) != 1 {
		t.Fatalf("applied set must not change before an boundary, got %v", programNames(w.programs.Applied))
	}
}

// TestProgramLedgerFoldOrder pins the replay semantics: apply folds in issue
// order, so detach-then-attach is a replacement and attach-then-detach cancels.
func TestProgramLedgerFoldOrder(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs.Applied = []program.Program{instrProgram("base", "BASE RULE")}

	// Cancel a pending attach: attach then detach before any apply.
	mustAttachProgram(t, w, instrProgram("temp", "TEMP RULE"))
	mustDetachProgram(t, w, "temp")
	if ops := w.programs.Apply(); len(ops) != 2 {
		t.Fatalf("apply should report the 2 settled operations, got %d", len(ops))
	}
	if got := programNames(w.programs.Applied); len(got) != 1 || got[0] != "base" {
		t.Fatalf("attach+detach should cancel out, got %v", got)
	}

	// Replace an applied entry: detach then attach again.
	mustDetachProgram(t, w, "base")
	mustAttachProgram(t, w, instrProgram("base", "REPLACED RULE"))
	w.programs.Apply()
	if len(w.programs.Applied) != 1 || w.programs.Applied[0].EntryContent.Content != "REPLACED RULE" {
		t.Fatalf("detach+attach should replace in place, got %+v", w.programs.Applied)
	}
}

// TestProgramLedgerChecksRunOnEffectiveView keeps attach/detach's safety rules
// unchanged even while the operation is still pending.
func TestProgramLedgerChecksRunOnEffectiveView(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)

	mustAttachProgram(t, w, instrProgram("p1", "x"))
	// A pending attach already counts as present: attach stays purely additive.
	if _, err := w.AttachProgram(instrProgram("p1", "y")); err == nil {
		t.Fatal("duplicate attach should fail against the pending ledger")
	}
	// A locked program is protected from the moment it is recorded.
	locked := instrProgram("locked", "y")
	locked.Locked = true
	mustAttachProgram(t, w, locked)
	if _, err := w.DetachProgram("locked"); err == nil {
		t.Fatal("a pending locked program should not be detachable")
	}
}

// TestPromptFoldsLedgerAtResetBoundary covers the settlement: after a compaction
// arms it, the very next round renders the new applied set and consumes both the
// ledger and the arm.
func TestPromptFoldsLedgerAtResetBoundary(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true // a prompt is already cached at the provider
	w.programs.Applied = []program.Program{instrProgram("base", "BASE RULE")}
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	if got := w.buildInstruction(); strings.Contains(got, "EXTRA RULE") {
		t.Fatalf("pending program must not be in the prompt yet:\n%s", got)
	}

	w.ApplyProgramsAtNextRound()
	_, req := w.prepareReasoning()
	if !strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
		t.Fatalf("boundary should fold the ledger into the prompt:\n%s", req.Context.SystemPrompt)
	}
	if w.programs.ApplyPending {
		t.Fatal("the arm should be consumed by the fold")
	}
	if len(w.programs.Delta) != 0 {
		t.Fatalf("ledger should be settled, got %d operations", len(w.programs.Delta))
	}
	// The prompt is byte-stable for later rounds.
	_, req2 := w.prepareReasoning()
	if req2.Context.SystemPrompt != req.Context.SystemPrompt {
		t.Fatal("system prompt must stay byte-identical between rounds")
	}
}

// TestPromptKeepsLedgerWithoutBoundary is the negative half: rounds alone never
// fold a pending operation, because that would change the head of the request.
func TestPromptKeepsLedgerWithoutBoundary(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	for i := 0; i < 3; i++ {
		_, req := w.prepareReasoning()
		if strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
			t.Fatalf("round %d folded the ledger without a reset boundary", i)
		}
	}
	if len(w.programs.Delta) != 1 {
		t.Fatal("the ledger should still be pending")
	}
}

// TestPromptFoldsBeforeFirstRequest: with no cached prefix there is nothing to
// protect, so the first request simply renders everything.
func TestPromptFoldsBeforeFirstRequest(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	_, req := w.prepareReasoning()
	if !strings.Contains(req.Context.SystemPrompt, "EXTRA RULE") {
		t.Fatalf("the first request should render the ledger:\n%s", req.Context.SystemPrompt)
	}
	if len(w.programs.Delta) != 0 {
		t.Fatal("the first request should settle the ledger")
	}
}

// TestProgramLedgerAppliesOnProviderSwitch: a switch starts on a cold cache, so
// the ledger is settled immediately rather than waiting for a compaction.
func TestProgramLedgerAppliesOnProviderSwitch(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.promptSent = true
	mustAttachProgram(t, w, instrProgram("extra", "EXTRA RULE"))

	w.mu.Lock()
	w.applyProgramsLocked()
	w.mu.Unlock()

	if got := programNames(w.programs.Applied); len(got) != 1 || got[0] != "extra" {
		t.Fatalf("provider switch should settle the ledger, applied = %v", got)
	}
}

// TestProgramLedgerSurvivesSnapshot: the debt is persisted with the worker, so a
// restart still folds at the boundary rather than losing the change.
// TestAttachWritesProgramsToConfig: attach persists the effective set to the
// declaration; the prompt still lags behind it (the ledger defers the applied
// set to the next cache-reset boundary), but a restart reads the full set.
func TestAttachWritesProgramsToConfig(t *testing.T) {
	var patch map[string]any
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Events:   newTestChannel(),
		Provider: &staticProvider{},
		PatchConfig: func(p map[string]any) error {
			patch = p
			return nil
		},
	})
	w.programs = programState{Applied: []program.Program{instrProgram("base", "BASE RULE")}}

	evt := event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "extra", "content_type": "instruction", "content": "EXTRA RULE",
	})
	evt.RequestId = "a1"
	w.mu.Lock()
	handleProgramAttach(w, evt)
	w.mu.Unlock()

	got, _ := patch["programs"].([]any)
	if len(got) != 2 {
		t.Fatalf("persisted programs = %v, want base + extra", patch["programs"])
	}
	names := map[string]bool{}
	for _, raw := range got {
		names[raw.(map[string]any)["name"].(string)] = true
	}
	if !names["base"] || !names["extra"] {
		t.Fatalf("persisted programs = %v", got)
	}
	// The system prompt still renders the applied set; the effective set has both.
	if applied := programNames(w.programs.Applied); len(applied) != 1 || applied[0] != "base" {
		t.Fatalf("applied = %v, want the deferred one-entry set", applied)
	}
	if eff := programNames(w.Programs()); len(eff) != 2 {
		t.Fatalf("effective = %v, want base + extra", eff)
	}
}

// TestDetachLastWritesExplicitEmpty: detaching the final program writes an
// explicit empty list, which ParsePrograms reads as "no programs" rather than
// "seed the default".
func TestDetachLastWritesExplicitEmpty(t *testing.T) {
	var patch map[string]any
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Events:   newTestChannel(),
		Provider: &staticProvider{},
		PatchConfig: func(p map[string]any) error {
			patch = p
			return nil
		},
	})
	w.programs = programState{Applied: []program.Program{instrProgram("only", "ONLY")}}

	evt := event.New(TypeProgramDetach, "tester", map[string]any{"name": "only"})
	evt.RequestId = "d1"
	w.mu.Lock()
	handleProgramDetach(w, evt)
	w.mu.Unlock()

	progs, ok := patch["programs"].([]any)
	if !ok || progs == nil || len(progs) != 0 {
		t.Fatalf("persisted programs = %#v, want an explicit empty list", patch["programs"])
	}
}

// TestAttachPersistFailureChangesNothing: a failed declaration write leaves the
// in-memory set (and the ledger) untouched and reports the error.
func TestAttachPersistFailureChangesNothing(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Events:   newTestChannel(),
		Provider: &staticProvider{},
		PatchConfig: func(map[string]any) error {
			return errors.New("declaration is read-only")
		},
	})
	w.programs = programState{Applied: []program.Program{instrProgram("base", "BASE")}}

	evt := event.New(TypeProgramAttach, "tester", map[string]any{
		"name": "extra", "content_type": "instruction", "content": "EXTRA",
	})
	evt.RequestId = "a2"
	w.mu.Lock()
	handleProgramAttach(w, evt)
	w.mu.Unlock()

	if got := programNames(w.Programs()); len(got) != 1 || got[0] != "base" {
		t.Fatalf("programs changed after a failed write: %v", got)
	}
	if len(w.programs.Delta) != 0 {
		t.Fatalf("ledger changed after a failed write: %+v", w.programs.Delta)
	}
}

// ── provider_test.go ──

// fakeBinding is a canned llm.Binding used to exercise selection and status.
type fakeBinding struct {
	infos []llm.ProviderInfo
	provs map[string]llm.LLMProvider
	name  string
	model string
}

func (f *fakeBinding) List() []llm.ProviderInfo { return f.infos }

func (f *fakeBinding) Current() (string, string) { return f.name, f.model }

func (f *fakeBinding) Use(name, model string) error {
	if _, ok := f.provs[name]; !ok {
		return fmt.Errorf("unknown provider %q", name)
	}
	f.name, f.model = name, model
	return nil
}

func (f *fakeBinding) NewClient() (llm.LLMProvider, error) {
	p, ok := f.provs[f.name]
	if !ok {
		return nil, fmt.Errorf("no provider selected")
	}
	return p, nil
}

func newSwitchableWorker(ch *testChannel) (*BaseReasonWorker, *staticProvider, *staticProvider) {
	pa := &staticProvider{}
	pb := &staticProvider{}
	fake := &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "m1", Models: []string{"m1", "m2"}},
			{Name: "b", Default: "m3", Models: []string{"m3", "m4"}},
		},
		provs: map[string]llm.LLMProvider{"a": pa, "b": pb},
		name:  "a",
		model: "m1",
	}
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: fake,
		Events:    ch,
	})
	return w, pa, pb
}

// TestSetActiveProviderSwitches verifies setActiveProvider changes the binding's
// selection, records the current name/model, and rejects unknown providers.
func TestSetActiveProviderSwitches(t *testing.T) {
	w, _, _ := newSwitchableWorker(newTestChannel())

	w.mu.Lock()
	if err := w.setActiveProvider("b", "m3"); err != nil {
		t.Fatalf("switch to b: %v", err)
	}
	if w.providerName != "b" || w.providerModel != "m3" {
		t.Fatalf("current provider = %s/%s, want b/m3", w.providerName, w.providerModel)
	}
	if err := w.setActiveProvider("nope", ""); err == nil {
		t.Fatal("expected error for unknown provider")
	}
	if w.providerName != "b" || w.providerModel != "m3" {
		t.Fatal("selection changed after a failed switch")
	}
	w.mu.Unlock()
}

// TestProviderSwitchWritesParams: the selection is configuration now. A switch
// must persist provider/model through PatchConfig instead of a state snapshot.
func TestProviderSwitchWritesParams(t *testing.T) {
	ch := newTestChannel()
	var patch map[string]any
	base, _, _ := newSwitchableWorker(ch)
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: base.providers,
		Events:    ch,
		PatchConfig: func(p map[string]any) error {
			patch = p
			return nil
		},
	})

	evt := event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"provider": "b", "model": "m3",
	})
	w.process(context.Background(), evt)

	w.mu.Lock()
	name, model := w.providerName, w.providerModel
	w.mu.Unlock()
	if name != "b" || model != "m3" {
		t.Fatalf("selection = %s/%s, want b/m3", name, model)
	}
	if patch == nil || patch["provider"] != "b" || patch["model"] != "m3" {
		t.Fatalf("patch = %v, want provider/model", patch)
	}
}

// TestFailedProviderSwitchDoesNotWrite: a rejected switch changes nothing and
// writes nothing.
func TestFailedProviderSwitchDoesNotWrite(t *testing.T) {
	ch := newTestChannel()
	patches := 0
	base, _, _ := newSwitchableWorker(ch)
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: base.providers,
		Events:    ch,
		PatchConfig: func(map[string]any) error {
			patches++
			return nil
		},
	})

	evt := event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"provider": "b", // no model
	})
	w.process(context.Background(), evt)

	if patches != 0 {
		t.Fatalf("patches = %d after a rejected switch", patches)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) == 0 {
		t.Fatal("expected a request.failed reply")
	}
}

// TestSnapshotHasNoProviderSelection: the snapshot carries execution state, not
// configuration; a switch must not sneak a selection back into it.
func TestSnapshotHasNoProviderSelection(t *testing.T) {
	w, _, _ := newSwitchableWorker(newTestChannel())
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}},
	}})
	w.mu.Lock()
	_ = w.setActiveProvider("b", "m4")
	w.mu.Unlock()

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if strings.Contains(string(blob), `"provider"`) {
		t.Fatalf("snapshot carries a provider selection: %s", blob)
	}
	if !strings.Contains(string(blob), "hello") {
		t.Fatalf("transcript missing from the snapshot: %s", blob)
	}
}

// TestRestoreIgnoresLegacyProviderSelection: an older snapshot's selection is
// inert. The declaration (params) is the authority, and migrate.go moves old
// selections there.
func TestRestoreIgnoresLegacyProviderSelection(t *testing.T) {
	blob := []byte(`{"transcript":{"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]},` +
		`"provider":{"name":"gone","model":"m9"}}`)
	w, _, _ := newSwitchableWorker(newTestChannel())
	if err := w.Restore(blob); err != nil {
		t.Fatalf("Restore with a legacy selection: %v", err)
	}
	if w.providerName != "" || w.providerModel != "" {
		t.Fatalf("legacy selection was applied: %s/%s", w.providerName, w.providerModel)
	}
	msgs := w.transcript.Render()
	if len(msgs) != 1 || msgs[0].Content[0].Text != "hi" {
		t.Fatalf("transcript not restored: %+v", msgs)
	}
}

// TestStatusQueryProviders asserts provider.list returns the table and the
// current choice.
func TestStatusQueryProviders(t *testing.T) {
	ch := newTestChannel()
	w, _, _ := newSwitchableWorker(ch)

	evt := event.New(TypeProviderList, w.ID(), nil)
	evt.TraceID = "trace-status"
	w.process(context.Background(), evt)

	statuses := ch.eventsOf(event.TypeRequestCompleted)
	if len(statuses) == 0 {
		t.Fatal("expected a request.completed snapshot")
	}
	s := statuses[len(statuses)-1]
	var snapshot struct {
		Providers []map[string]any `json:"providers"`
		Current   map[string]any   `json:"current"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(s.Payload)), &snapshot); err != nil {
		t.Fatalf("status result is not valid JSON: %v", err)
	}
	b, _ := json.Marshal(snapshot.Providers)
	if !strings.Contains(string(b), `"name":"a"`) || !strings.Contains(string(b), `"name":"b"`) {
		t.Fatalf("status providers did not include both: %s", b)
	}
	if snapshot.Current["provider"] != "" {
		t.Fatalf("initial current provider = %v, want empty", snapshot.Current["provider"])
	}
}

// TestStatusQueryCurrent asserts provider.current reflects a prior switch.
func TestStatusQueryCurrent(t *testing.T) {
	ch := newTestChannel()
	w, _, _ := newSwitchableWorker(ch)

	w.mu.Lock()
	_ = w.setActiveProvider("b", "m3")
	w.mu.Unlock()

	evt := event.New(TypeProviderCurrent, w.ID(), nil)
	w.process(context.Background(), evt)

	statuses := ch.eventsOf(event.TypeRequestCompleted)
	if len(statuses) == 0 {
		t.Fatal("expected a request.completed snapshot")
	}
	s := statuses[len(statuses)-1]
	var current struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(s.Payload)), &current); err != nil {
		t.Fatalf("current result is not valid JSON: %v", err)
	}
	if current.Provider != "b" || current.Model != "m3" {
		t.Fatalf("current = %v/%v, want b/m3", current.Provider, current.Model)
	}
}

// TestSwitchRecomputesContextWindow verifies a switch re-derives the window from
// the newly selected model.
func TestSwitchRecomputesContextWindow(t *testing.T) {
	fake := &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "big", Models: []string{"big"},
				ModelDetails: []llm.ModelInfo{{ID: "big", ContextWindow: 1024000}}},
			{Name: "b", Default: "small", Models: []string{"small"},
				ModelDetails: []llm.ModelInfo{{ID: "small", ContextWindow: 262000}}},
		},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}, "b": &staticProvider{}},
		name:  "a",
		model: "big",
	}
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: fake, ProviderName: "a", ProviderModel: "big", Events: newTestChannel(),
	})
	if w.contextWindow != 1024000 {
		t.Fatalf("initial context window = %d", w.contextWindow)
	}
	w.mu.Lock()
	err := w.setActiveProvider("b", "small")
	w.mu.Unlock()
	if err != nil {
		t.Fatalf("setActiveProvider: %v", err)
	}
	if w.contextWindow != 262000 {
		t.Fatalf("context window after switch = %d, want 262000", w.contextWindow)
	}
}

// maxOutputBinding returns a binding whose two models declare different caps.
func maxOutputBinding() *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "big", ModelDetails: []llm.ModelInfo{{ID: "big", MaxOutput: 64000}}},
			{Name: "b", Default: "small", ModelDetails: []llm.ModelInfo{{ID: "small", MaxOutput: 8000}}},
		},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}, "b": &staticProvider{}},
		name:  "a",
		model: "big",
	}
}

// TestSwitchRecomputesMaxOutput verifies the output cap follows the selection.
func TestSwitchRecomputesMaxOutput(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: maxOutputBinding(), ProviderName: "a", ProviderModel: "big", Events: newTestChannel(),
	})
	if w.maxOutput != 64000 {
		t.Fatalf("initial max output = %d", w.maxOutput)
	}
	w.mu.Lock()
	err := w.setActiveProvider("b", "small")
	w.mu.Unlock()
	if err != nil {
		t.Fatalf("setActiveProvider: %v", err)
	}
	if w.maxOutput != 8000 {
		t.Fatalf("max output after switch = %d, want 8000", w.maxOutput)
	}
}

// TestPrepareReasoningAppliesMaxOutput verifies the resolved cap is handed to
// the provider as Context.MaxTokens, and an unknown cap leaves it nil.
func TestPrepareReasoningAppliesMaxOutput(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: maxOutputBinding(), ProviderName: "a", ProviderModel: "big", Events: newTestChannel(),
	})
	if _, req := w.prepareReasoning(); req.Context.MaxTokens == nil || *req.Context.MaxTokens != 64000 {
		t.Fatalf("MaxTokens = %v, want 64000", req.Context.MaxTokens)
	}
	plain := newTestWorker(nil, nil)
	if _, req := plain.prepareReasoning(); req.Context.MaxTokens != nil {
		t.Fatalf("unknown cap should leave MaxTokens nil")
	}
}

// TestProviderSwitchRollsBackOnPersistFailure: the declaration is authoritative,
// so a failed write restores the previous selection and reports the failure.
func TestProviderSwitchRollsBackOnPersistFailure(t *testing.T) {
	ch := newTestChannel()
	base, _, _ := newSwitchableWorker(ch)
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: base.providers,
		Events:    ch,
		PatchConfig: func(map[string]any) error {
			return errors.New("declaration is read-only")
		},
	})

	evt := event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"provider": "b", "model": "m3",
	})
	w.process(context.Background(), evt)

	if name, model := w.providers.Current(); name != "a" || model != "m1" {
		t.Fatalf("selection = %s/%s after a failed write, want a/m1", name, model)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) == 0 {
		t.Fatal("expected a request.failed reply")
	}
}

// contextWindowBinding returns a binding whose models declare different
// maximum context windows, for exercising the worker-side cap.
func contextWindowBinding() *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "big", Models: []string{"big"},
				ModelDetails: []llm.ModelInfo{{ID: "big", ContextWindow: 200000}}},
			{Name: "b", Default: "small", Models: []string{"small"},
				ModelDetails: []llm.ModelInfo{{ID: "small", ContextWindow: 49152}}},
		},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}, "b": &staticProvider{}},
		name:  "a",
		model: "big",
	}
}

// TestContextWindowCapEffective verifies the effective window is the minimum
// of the model maximum and the worker's selected cap, and that a cap alone can
// be set and cleared through provider.switch without touching provider/model.
func TestContextWindowCapEffective(t *testing.T) {
	ch := newTestChannel()
	var patches []map[string]any
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 65536, Events: ch,
		PatchConfig: func(p map[string]any) error {
			patches = append(patches, p)
			return nil
		},
	})
	if w.contextWindow != 65536 || w.modelContextWindow != 200000 || w.contextWindowCap != 65536 {
		t.Fatalf("initial windows = effective %d, model %d, cap %d; want 65536/200000/65536",
			w.contextWindow, w.modelContextWindow, w.contextWindowCap)
	}

	// Cap-only change: provider/model must not be sent in the patch.
	w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"context_window": 131072,
	}))
	if len(patches) != 1 {
		t.Fatalf("patches = %v, want one", patches)
	}
	if patches[0]["context_window"] != 131072 {
		t.Fatalf("patch = %v, want context_window=131072", patches[0])
	}
	if _, ok := patches[0]["provider"]; ok {
		t.Fatalf("cap-only patch must not carry provider: %v", patches[0])
	}
	if w.contextWindow != 131072 || w.contextWindowCap != 131072 {
		t.Fatalf("after cap = effective %d cap %d, want 131072", w.contextWindow, w.contextWindowCap)
	}

	// 0 clears the cap back to the model maximum; persistence uses nil so the
	// declaration key is deleted.
	w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"context_window": 0,
	}))
	if len(patches) != 2 {
		t.Fatalf("patches = %v, want two", patches)
	}
	if v, ok := patches[1]["context_window"]; !ok || v != nil {
		t.Fatalf("clear patch = %v, want context_window=nil", patches[1])
	}
	if w.contextWindow != 200000 || w.contextWindowCap != 0 {
		t.Fatalf("after clear = effective %d cap %d, want 200000/0", w.contextWindow, w.contextWindowCap)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) != 0 {
		t.Fatal("valid context-window switches failed")
	}
}

// TestContextWindowCapRetainedAcrossModelSwitch verifies switching models keeps
// the stored cap and recomputes min(new model max, cap), so switching back
// restores the original cap.
func TestContextWindowCapRetainedAcrossModelSwitch(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 65536, Events: newTestChannel(),
	})
	w.mu.Lock()
	if err := w.setActiveProvider("b", "small"); err != nil {
		w.mu.Unlock()
		t.Fatalf("switch to small: %v", err)
	}
	if w.contextWindow != 49152 || w.contextWindowCap != 65536 {
		w.mu.Unlock()
		t.Fatalf("small = effective %d cap %d, want 49152/65536", w.contextWindow, w.contextWindowCap)
	}
	if err := w.setActiveProvider("a", "big"); err != nil {
		w.mu.Unlock()
		t.Fatalf("switch to big: %v", err)
	}
	if w.contextWindow != 65536 || w.contextWindowCap != 65536 {
		w.mu.Unlock()
		t.Fatalf("big = effective %d cap %d, want 65536/65536", w.contextWindow, w.contextWindowCap)
	}
	w.mu.Unlock()
}

// TestContextWindowCapRejectsTooSmall verifies caps below the floor (and
// non-integers) fail without changing state or touching the declaration.
func TestContextWindowCapRejectsTooSmall(t *testing.T) {
	ch := newTestChannel()
	patches := 0
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		Events: ch,
		PatchConfig: func(map[string]any) error {
			patches++
			return nil
		},
	})
	for _, payload := range []map[string]any{
		{"context_window": 1000},
		{"context_window": -1},
		{"context_window": 65536.5},
		{"context_window": "65536"},
	} {
		w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), payload))
	}
	if patches != 0 {
		t.Fatalf("invalid caps persisted %d patch(es)", patches)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) != 4 {
		t.Fatalf("expected 4 request.failed replies, got %d", len(ch.eventsOf(event.TypeRequestFailed)))
	}
	if w.contextWindowCap != 0 || w.contextWindow != 200000 {
		t.Fatalf("invalid caps changed state: cap=%d effective=%d", w.contextWindowCap, w.contextWindow)
	}
}

// TestContextWindowCapDrivesPreflight verifies the configured cap, not just
// the model maximum, is the effective window used by the round preflight.
func TestContextWindowCapDrivesPreflight(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 32768, Events: ch,
	})
	seedTranscript(w, 12, 20000) // ~60k tokens: fits the 200k model, not the 32K cap
	if _, req := w.prepareReasoning(); req != nil {
		t.Fatal("capped window should preflight-compress instead of sending")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 1 {
		t.Fatalf("context.compress events = %d, want 1", got)
	}
}

// TestContextWindowCapRollsBackOnPersistFailure verifies a failed declaration
// write restores both the cap and the effective window.
func TestContextWindowCapRollsBackOnPersistFailure(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		Events: ch,
		PatchConfig: func(map[string]any) error {
			return errors.New("declaration is read-only")
		},
	})
	w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"context_window": 65536,
	}))
	if len(ch.eventsOf(event.TypeRequestFailed)) == 0 {
		t.Fatal("expected request.failed when persistence fails")
	}
	if w.contextWindowCap != 0 || w.contextWindow != 200000 {
		t.Fatalf("failed write left cap=%d effective=%d, want 0/200000", w.contextWindowCap, w.contextWindow)
	}
}

// TestCurrentSnapshotReportsContextWindow verifies provider.current/list expose
// the effective window, the worker cap, and the model maximum.
func TestCurrentSnapshotReportsContextWindow(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 65536, Events: newTestChannel(),
	})
	snap := w.currentSnapshot()
	if snap["context_window"] != 65536 || snap["context_window_cap"] != 65536 || snap["model_context_window"] != 200000 {
		t.Fatalf("snapshot = %+v, want effective/cap/model = 65536/65536/200000", snap)
	}
	ctxSnap := w.contextStatusSnapshot()
	if ctxSnap["context_window"] != 65536 || ctxSnap["context_window_cap"] != 65536 || ctxSnap["model_context_window"] != 200000 {
		t.Fatalf("context status = %+v, want effective/cap/model = 65536/65536/200000", ctxSnap)
	}
}

// ── effort_test.go ──

// effortSources builds a binding whose one provider/model declares a reasoning
// capability with an optional allowed subset.
func effortSources(reasoning bool, efforts []string) *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{{
			Name:    "a",
			Default: "m1",
			Models:  []string{"m1"},
			ModelDetails: []llm.ModelInfo{{
				ID:               "m1",
				Name:             "m1",
				Reasoning:        reasoning,
				ReasoningEfforts: efforts,
			}},
		}},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}},
		name:  "a",
		model: "m1",
	}
}

func ptrEffort(e llm.ReasoningEffort) *llm.ReasoningEffort { return &e }

// TestProviderSwitchSetsEffortOnly verifies an effort-only provider.switch
// changes the desired effort without touching the provider selection, and is a
// durable change.
func TestProviderSwitchSetsEffortOnly(t *testing.T) {
	var durable atomic.Int32
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, nil),
		ProviderName:    "a",
		ProviderModel:   "m1",
		Events:          ch,
		OnDurableChange: func() { durable.Add(1) },
	})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop(); cancel() })

	ch.in <- event.New(TypeProviderSwitch, w.ID(), map[string]any{"effort": "high"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(event.TypeRequestCompleted)) > 0
	}, "request.completed")

	w.mu.Lock()
	got := w.reasoningEffort
	w.mu.Unlock()
	if got == nil || *got != llm.ReasoningEffortHigh {
		t.Fatalf("effort = %v, want high", got)
	}
	if durable.Load() == 0 {
		t.Fatal("effort change must notify the durable-change callback")
	}
}

// TestProviderSwitchRejectsUnknownEffort verifies an out-of-vocabulary effort is
// rejected with request.failed and leaves the desired effort untouched.
func TestProviderSwitchRejectsUnknownEffort(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID:            "r1",
		Providers:     effortSources(true, nil),
		ProviderName:  "a",
		ProviderModel: "m1",
		Events:        ch,
	})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop(); cancel() })

	ch.in <- event.New(TypeProviderSwitch, w.ID(), map[string]any{"effort": "turbo"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(event.TypeRequestFailed)) > 0
	}, "request.failed")

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reasoningEffort == nil || *w.reasoningEffort != llm.DefaultReasoningEffort {
		t.Fatalf("rejected switch changed effort to %v", w.reasoningEffort)
	}
}

// TestEffortGatedByCapability verifies the effective effort sent on a round: nil
// when the model does not declare reasoning support, and the desired value when
// it does.
func TestEffortGatedByCapability(t *testing.T) {
	t.Run("no reasoning support sends nothing", func(t *testing.T) {
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       effortSources(false, nil),
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
			Events:          newTestChannel(),
		})
		if _, req := w.prepareReasoning(); req.Context.ReasoningEffort != nil {
			t.Fatalf("reasoning effort = %v, want nil for an explicitly-disabled model", req.Context.ReasoningEffort)
		}
	})

	t.Run("unknown capability still sends (default true)", func(t *testing.T) {
		// No ModelDetails: capability unknown — must default to sending so configs
		// written before the reasoning field existed keep working.
		src := &fakeBinding{
			infos: []llm.ProviderInfo{{Name: "a", Default: "m1", Models: []string{"m1"}}},
			provs: map[string]llm.LLMProvider{"a": &staticProvider{}},
			name:  "a",
			model: "m1",
		}
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       src,
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
			Events:          newTestChannel(),
		})
		_, req := w.prepareReasoning()
		if req.Context.ReasoningEffort == nil || *req.Context.ReasoningEffort != llm.ReasoningEffortHigh {
			t.Fatalf("reasoning effort = %v, want high (unknown defaults to supported)", req.Context.ReasoningEffort)
		}
	})

	t.Run("reasoning model sends desired effort", func(t *testing.T) {
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       effortSources(true, nil),
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
			Events:          newTestChannel(),
		})
		_, req := w.prepareReasoning()
		if req.Context.ReasoningEffort == nil || *req.Context.ReasoningEffort != llm.ReasoningEffortHigh {
			t.Fatalf("reasoning effort = %v, want high", req.Context.ReasoningEffort)
		}
	})

	t.Run("clamped to declared subset", func(t *testing.T) {
		w := NewBaseReasonWorker(Config{
			ID:              "r1",
			Providers:       effortSources(true, []string{"low", "high"}),
			ProviderName:    "a",
			ProviderModel:   "m1",
			ReasoningEffort: ptrEffort(llm.ReasoningEffortMedium),
			Events:          newTestChannel(),
		})
		_, req := w.prepareReasoning()
		e := req.Context.ReasoningEffort
		if e == nil {
			t.Fatal("expected a clamped effort, got nil")
		}
		if *e != llm.ReasoningEffortLow && *e != llm.ReasoningEffortHigh {
			t.Fatalf("clamped effort = %v, want one of [low high]", *e)
		}
	})
}

// TestEffortSurvivesSnapshot verifies the desired effort round-trips through a
// snapshot/restore, overriding the restored worker's config seed.
func TestEffortSurvivesSnapshot(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, nil),
		ProviderName:    "a",
		ProviderModel:   "m1",
		ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
		Events:          newTestChannel(),
	})
	snap, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	w2 := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, nil),
		ProviderName:    "a",
		ProviderModel:   "m1",
		ReasoningEffort: ptrEffort(llm.ReasoningEffortLow),
		Events:          newTestChannel(),
	})
	if err := w2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if w2.reasoningEffort == nil || *w2.reasoningEffort != llm.ReasoningEffortHigh {
		t.Fatalf("restored effort = %v, want high (snapshot overrides config)", w2.reasoningEffort)
	}
}

// TestCurrentSnapshotReportsEffortAndCapability verifies provider.current carries
// the effort and the selected model's capability detail.
func TestCurrentSnapshotReportsEffortAndCapability(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID:              "r1",
		Providers:       effortSources(true, []string{"low", "high"}),
		ProviderName:    "a",
		ProviderModel:   "m1",
		ReasoningEffort: ptrEffort(llm.ReasoningEffortHigh),
		Events:          newTestChannel(),
	})
	snap := w.currentSnapshot()
	if snap["effort"] != "high" {
		t.Fatalf("effort = %v, want high", snap["effort"])
	}
	detail, ok := snap["model_detail"].(llm.ModelInfo)
	if !ok {
		t.Fatalf("model_detail = %T, want llm.ModelInfo", snap["model_detail"])
	}
	if !detail.Reasoning || len(detail.ReasoningEfforts) != 2 {
		t.Fatalf("model_detail = %+v, want reasoning with two efforts", detail)
	}
}

// ── readme_test.go ──

// readmeReply dispatches one worker.readme request and returns the reply text.
func readmeReply(t *testing.T, w *BaseReasonWorker, ch *testChannel) string {
	t.Helper()
	evt := event.New(event.TypeWorkerReadme, "peer", nil)
	evt.RequestId = "req-read"
	if !w.DispatchExtension(evt) {
		t.Fatal("worker.readme is not registered")
	}
	replies := ch.eventsOf(event.TypeRequestCompleted)
	if len(replies) == 0 {
		t.Fatal("worker.readme produced no reply")
	}
	text, _ := replies[len(replies)-1].Payload["result"].(string)
	return text
}

func updateReply(t *testing.T, w *BaseReasonWorker, ch *testChannel, args map[string]any) event.Event {
	t.Helper()
	before := replyCount(ch)
	evt := event.New(TypeReadmeUpdate, "peer", args)
	evt.RequestId = "req-upd"
	if !w.DispatchExtension(evt) {
		t.Fatal("worker.readme.update is not registered")
	}
	// A changed identity also broadcasts worker.ready, so scan for the reply
	// rather than assuming it is the last event.
	ch.mu.Lock()
	defer ch.mu.Unlock()
	for i := before; i < len(ch.out); i++ {
		switch ch.out[i].Type {
		case event.TypeRequestCompleted, event.TypeRequestFailed, event.TypeRequestRejected:
			return ch.out[i]
		}
	}
	t.Fatal("worker.readme.update produced no reply")
	return event.Event{}
}

func replyCount(ch *testChannel) int {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return len(ch.out)
}

// TestReadmeRendersWhoamiAndFocus verifies the seed renders as a Markdown
// heading plus the focus, and presence uses the one-line identity.
func TestReadmeRendersWhoamiAndFocus(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Provider: &staticProvider{}, Events: ch,
		Whoami: "issue triager", Focus: "## Current\n\nwatching new bugs",
	})

	got := w.Readme()
	for _, want := range []string{"# issue triager", "watching new bugs"} {
		if !strings.Contains(got, want) {
			t.Fatalf("readme = %q, want %q", got, want)
		}
	}
	if got := w.PresenceInfo().Description; got != "issue triager" {
		t.Fatalf("presence description = %q, want whoami", got)
	}
	if got := readmeReply(t, w, ch); got != w.Readme() {
		t.Fatalf("worker.readme = %q, want %q", got, w.Readme())
	}
}

// TestReadmeUpdateIsPartial verifies whoami and focus update independently:
// changing one leaves the other alone.
func TestReadmeUpdateIsPartial(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Provider: &staticProvider{}, Events: ch,
		Whoami: "issue triager", Focus: "old focus",
	})

	reply := updateReply(t, w, ch, map[string]any{"focus": "  new focus  "})
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("update failed: %+v", reply.Payload)
	}
	if w.whoami != "issue triager" || w.focus != "new focus" {
		t.Fatalf("whoami/focus = %q/%q, want whoami kept and focus trimmed", w.whoami, w.focus)
	}

	reply = updateReply(t, w, ch, map[string]any{"whoami": "  bug triager  "})
	if reply.Type != event.TypeRequestCompleted {
		t.Fatalf("update failed: %+v", reply.Payload)
	}
	if w.whoami != "bug triager" || w.focus != "new focus" {
		t.Fatalf("whoami/focus = %q/%q", w.whoami, w.focus)
	}
	if got := w.PresenceInfo().Description; got != "bug triager" {
		t.Fatalf("presence description = %q, want the updated whoami", got)
	}
}

// TestReadmeRejectsBadWhoami pins the identity constraints: one line, bounded
// length, no Markdown heading/list prefix.
func TestReadmeRejectsBadWhoami(t *testing.T) {
	cases := map[string]string{
		"multiline": "first\nsecond",
		"too long":  strings.Repeat("x", whoamiMaxRunes+1),
		"markdown":  "# heading",
	}
	for name, whoami := range cases {
		t.Run(name, func(t *testing.T) {
			ch := newTestChannel()
			w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch, Whoami: "ok"})
			reply := updateReply(t, w, ch, map[string]any{"whoami": whoami})
			if reply.Type != event.TypeRequestFailed {
				t.Fatalf("reply = %s, want request.failed", reply.Type)
			}
			if w.whoami != "ok" {
				t.Fatalf("a rejected update must not change state: %q", w.whoami)
			}
		})
	}
}

// TestReadmeLabelToggle verifies label updates are refused unless the worker
// enables them, and go through the injected declaration writer when enabled.
func TestReadmeLabelToggle(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		ch := newTestChannel()
		w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})
		reply := updateReply(t, w, ch, map[string]any{"label": "task x"})
		if reply.Type != event.TypeRequestFailed {
			t.Fatalf("reply = %s, want request.failed", reply.Type)
		}
	})

	t.Run("enabled", func(t *testing.T) {
		ch := newTestChannel()
		var got string
		w := NewBaseReasonWorker(Config{
			ID: "r1", Provider: &staticProvider{}, Events: ch,
			AllowLabelUpdate: true,
			PatchConfig: func(p map[string]any) error {
				got, _ = p["label"].(string)
				return nil
			},
		})
		reply := updateReply(t, w, ch, map[string]any{"label": "  task x  "})
		if reply.Type != event.TypeRequestCompleted {
			t.Fatalf("reply = %s, want request.completed", reply.Type)
		}
		if got != "task x" {
			t.Fatalf("label patch got %q, want the trimmed label", got)
		}
	})
}

// TestReadmeFallsBackToType verifies an empty whoami uses the worker type in
// presence and as the readme heading.
func TestReadmeFallsBackToType(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})
	if got := w.PresenceInfo().Description; got != "reason worker" {
		t.Fatalf("description = %q, want the type fallback", got)
	}
	if got := w.Readme(); got != "# reason worker" {
		t.Fatalf("readme = %q, want the type fallback heading", got)
	}
}

// TestReadmeSurvivesSnapshot verifies whoami/focus restore over the config seed.
func TestReadmeSurvivesSnapshot(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch, Whoami: "seed", Focus: "old"})
	updateReply(t, w, ch, map[string]any{"whoami": "runtime", "focus": "new focus"})

	snap, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	w2 := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: newTestChannel(), Whoami: "seed", Focus: "old"})
	if err := w2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if w2.whoami != "runtime" || w2.focus != "new focus" {
		t.Fatalf("restored = %q/%q, want the runtime values", w2.whoami, w2.focus)
	}
	if got := w2.PresenceInfo().Description; got != "runtime" {
		t.Fatalf("restored description = %q", got)
	}
}

// TestReadmeBothHalvesAdvertised verifies the roster tells peers/HIW that the
// read and write capabilities exist.
func TestReadmeBothHalvesAdvertised(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: newTestChannel()})
	if !hasWatch(w.WatchEntries(false), TypeReadmeUpdate) {
		t.Fatal("worker.readme.update must be announced to peers")
	}
	if !hasWatch(w.WatchEntries(true), TypeReadmeUpdate) {
		t.Fatal("worker.readme.update must be in the worker's own view")
	}
	if !hasWatch(w.WatchEntries(false), event.TypeWorkerReadme) {
		t.Fatal("worker.readme must be peer-announced")
	}
}

// hasWatch reports whether a watch contract contains the event type.
func hasWatch(entries []map[string]any, typ event.EventType) bool {
	for _, e := range entries {
		if s, _ := e["event"].(string); s == string(typ) {
			return true
		}
	}
	return false
}

// TestReadmeThroughProcessDoesNotDeadlock guards the lock discipline of the
// readme extensions: process() holds w.mu for the whole dispatch, so a handler
// that takes it again self-deadlocks the event loop — the worker then stops
// processing events for good (it never logs the next event and never reasons
// again). Both halves must therefore use the *Locked accessors.
func TestReadmeThroughProcessDoesNotDeadlock(t *testing.T) {
	cases := []struct {
		name string
		evt  func() event.Event
	}{
		{"read", func() event.Event {
			e := event.New(event.TypeWorkerReadme, "r1", nil)
			e.RequestId = "req-read"
			return e
		}},
		{"update", func() event.Event {
			e := event.New(TypeReadmeUpdate, "r1", map[string]any{"whoami": " new role "})
			e.RequestId = "req-upd"
			return e
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := NewBaseReasonWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: newTestChannel(), Whoami: "seed", Focus: "text"})
			done := make(chan struct{})
			go func() {
				w.process(context.Background(), tc.evt())
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatalf("process(worker.readme %s) deadlocked: the handler re-locked w.mu, which process already holds", tc.name)
			}
		})
	}
}

// ── workspace_ledger_test.go ──

// TestWorkspaceAttachDetachHandlers covers the data-plane contract: attach
// patches params.workspaces, appends the guide at
// the tail immediately; detach patches the config and appends nothing.
func TestWorkspaceAttachDetachHandlers(t *testing.T) {
	var patches []map[string]any
	ch := newMockChannel()
	w := NewBaseReasonWorker(Config{
		ID:              "c1",
		Provider:        &staticProvider{},
		Events:          ch,
		WorkspaceGuides: []WorkspaceGuideSeed{{WorkerID: "ws1"}},
		PatchConfig: func(p map[string]any) error {
			cp := map[string]any{}
			for k, v := range p {
				cp[k] = v
			}
			patches = append(patches, cp)
			return nil
		},
	})
	if got := w.Workspaces(); len(got) != 1 || got[0].WorkerID != "ws1" {
		t.Fatalf("initial workspaces = %+v", got)
	}
	before := len(w.Messages())

	att := event.New(TypeWorkspaceAttach, "ui", map[string]any{"workspace": "ws2"})
	att.RequestId = "a1"
	handleWorkspaceAttach(w, att)

	if len(patches) != 1 {
		t.Fatalf("attach patches = %d, want 1", len(patches))
	}
	wsList, ok := patches[0]["workspaces"].([]any)
	if !ok || len(wsList) != 2 || wsList[0] != "ws1" || wsList[1] != "ws2" {
		t.Fatalf("attach workspaces patch = %#v", patches[0]["workspaces"])
	}
	for _, retired := range []string{"workspace", "workspace_cwds", "cwd"} {
		if _, ok := patches[0][retired]; ok {
			t.Fatalf("attach patch must not carry %q: %#v", retired, patches[0])
		}
	}
	got := w.Workspaces()
	if len(got) != 2 || got[1].WorkerID != "ws2" {
		t.Fatalf("effective workspaces after attach = %+v", got)
	}
	msgs := w.Messages()
	if len(msgs) != before+1 {
		t.Fatalf("attach messages = %d, want %d", len(msgs), before+1)
	}
	tail := firstText(msgs[len(msgs)-1])
	if !strings.Contains(tail, "[bound workspace: ws2]") {
		t.Fatalf("attach tail guide = %q", tail)
	}
	if strings.Contains(tail, "Work in ") {
		t.Fatalf("workspace guide must not carry a cwd: %q", tail)
	}
	if len(ch.eventsOf(event.TypeRequestCompleted)) == 0 {
		t.Fatal("attach produced no request.completed reply")
	}

	// Duplicate attach fails without touching config.
	dup := event.New(TypeWorkspaceAttach, "ui", map[string]any{"workspace": "ws2"})
	dup.RequestId = "a2"
	handleWorkspaceAttach(w, dup)
	if len(patches) != 1 {
		t.Fatal("failed duplicate attach must not patch config")
	}

	// Detach: config patched, effective set shrinks, NO transcript message.
	msgsBeforeDetach := len(w.Messages())
	det := event.New(TypeWorkspaceDetach, "ui", map[string]any{"workspace": "ws2"})
	det.RequestId = "d1"
	handleWorkspaceDetach(w, det)
	if len(patches) != 2 {
		t.Fatalf("detach patches = %d, want 2", len(patches))
	}
	wsList, ok = patches[1]["workspaces"].([]any)
	if !ok || len(wsList) != 1 || wsList[0] != "ws1" {
		t.Fatalf("detach workspaces patch = %#v", patches[1]["workspaces"])
	}
	for _, retired := range []string{"workspace", "workspace_cwds", "cwd"} {
		if _, ok := patches[1][retired]; ok {
			t.Fatalf("detach patch must not carry %q: %#v", retired, patches[1])
		}
	}
	if got := w.Workspaces(); len(got) != 1 || got[0].WorkerID != "ws1" {
		t.Fatalf("effective workspaces after detach = %+v", got)
	}
	if n := len(w.Messages()); n != msgsBeforeDetach {
		t.Fatalf("detach appended %d message(s), want none", n-msgsBeforeDetach)
	}

	// Missing detach fails without patching.
	miss := event.New(TypeWorkspaceDetach, "ui", map[string]any{"workspace": "nope"})
	miss.RequestId = "d2"
	handleWorkspaceDetach(w, miss)
	if len(patches) != 2 {
		t.Fatal("failed detach must not patch config")
	}
}

// TestCompactionRendersWorkspaceGuidesAtHead verifies both halves of the
// workspace head contract: a static (and dynamically attached) guide survives
// compaction at the very front before the digest, and a detach is reflected at
// the next compaction's head without appending any transcript message.
func TestCompactionRendersWorkspaceGuidesAtHead(t *testing.T) {
	prov := &compactionSummarizer{summarized: "ws",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	w := NewBaseReasonWorker(Config{
		ID:              "c1",
		Provider:        prov,
		Events:          newMockChannel(),
		TailTokens:      1,
		WorkspaceGuides: []WorkspaceGuideSeed{{WorkerID: "ws1"}},
		PatchConfig:     func(map[string]any) error { return nil },
	})
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "some history"}},
	}}})

	att := event.New(TypeWorkspaceAttach, "ui", map[string]any{"workspace": "ws2"})
	att.RequestId = "a1"
	handleWorkspaceAttach(w, att)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) >= 3 && strings.HasPrefix(firstText(msgs[2]), digestPrefix)
	}, "workspace guides + digest at transcript head")
	msgs := w.Messages()
	if !strings.Contains(firstText(msgs[0]), "[bound workspace: ws1]") {
		t.Fatalf("head[0] = %q, want ws1 guide", firstText(msgs[0]))
	}
	if !strings.Contains(firstText(msgs[1]), "[bound workspace: ws2]") {
		t.Fatalf("head[1] = %q, want ws2 guide", firstText(msgs[1]))
	}
	w.mu.Lock()
	applied, delta := len(w.workspaces.Applied), len(w.workspaces.Delta)
	w.mu.Unlock()
	if applied != 2 || delta != 0 {
		t.Fatalf("ledger after compaction: applied=%d delta=%d, want 2/0", applied, delta)
	}
	waitFlightDone(t, w)

	// Detach appends nothing; the next compaction drops it from the head.
	before := len(w.Messages())
	det := event.New(TypeWorkspaceDetach, "ui", map[string]any{"workspace": "ws2"})
	det.RequestId = "d1"
	handleWorkspaceDetach(w, det)
	if got := len(w.Messages()); got != before {
		t.Fatalf("detach appended %d message(s)", got-before)
	}

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) >= 2 &&
			strings.Contains(firstText(msgs[0]), "[bound workspace: ws1]") &&
			strings.HasPrefix(firstText(msgs[1]), digestPrefix)
	}, "head re-rendered without detached workspace")
	msgs = w.Messages()
	for i, m := range msgs {
		if isWorkspaceGuideMessage(m) && strings.Contains(firstText(m), "ws2") && i < 2 {
			t.Fatalf("detached workspace still in head index %d: %q", i, firstText(m))
		}
	}
}

func TestCurrentDigestSkipsWorkspaceGuides(t *testing.T) {
	guide := workspaceGuideMessages(WorkspaceGuideSeed{WorkerID: "ws"})[0]
	digest := digestMessage("previous summary")
	if got := currentDigest([]llm.Message{guide, digest}); got != "previous summary" {
		t.Fatalf("currentDigest after guide = %q", got)
	}
}
