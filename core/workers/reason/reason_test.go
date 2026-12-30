package reason

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/helper"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestPrepareReasoningBuildsRequest verifies prepareReasoning parks leftover
// tools, snapshots messages, and builds a completion request with the worker's
// ID instruction and tool set.
func TestPrepareReasoningBuildsRequest(t *testing.T) {
	w := newTestWorker(nil, nil)
	// Seed a trace and a pending tool call that should be parked at reasoning start.
	w.mu.Lock()
	w.currentTraceID = "trace1"
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}}}})
	w.mu.Unlock()

	traceID, req := w.prepareReasoning()
	if traceID != "trace1" {
		t.Fatalf("traceID = %q, want trace1", traceID)
	}
	if req == nil || req.Context == nil {
		t.Fatal("expected a completion request")
	}
	if len(req.Context.Messages) != 1 {
		t.Fatalf("expected 1 message in request, got %d", len(req.Context.Messages))
	}
	if req.Meta == nil {
		t.Fatal("expected request metadata on completion request")
	}
	if req.Meta.WorkerID != "r1" || req.Meta.TraceID != "trace1" || req.Meta.RequestKind != "reason" {
		t.Fatalf("request meta = %+v", req.Meta)
	}
	if want := helper.SessionID("", "r1"); req.Meta.SessionID != want {
		t.Fatalf("request meta session = %q, want %q", req.Meta.SessionID, want)
	}
	// Leftover tool should now be parked (not pending).
	if !w.requestTracker.Resolved() {
		t.Fatal("pending tool should be parked by prepareReasoning")
	}
}

// TestHandleToolCallsDispatches verifies tool calls are grouped by target and
// dispatched as the capability's own event type to the declaring worker.
func TestHandleToolCallsDispatches(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)

	w.Register(baseworker.Extension{Event: "bash", Internal: true, Description: "Run a command"}, func(event.Event) {})

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	}
	w.mu.Lock()
	w.handleToolCalls(context.Background(), calls, "trace1")
	// handleToolCalls unlocks internally.

	// The call is dispatched to workspace as its own event type "bash".
	found := false
	for _, e := range ch.eventsOf("bash") {
		if e.RequestId == "c1" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected a bash event to workspace with RequestId c1")
	}
}

// TestRequestToolForwards verifies the self "request" tool forwards a model-led
// (target, event, arguments) call as the peer capability event, reusing the
// request call's own id as the RequestId so the peer reply resolves it. The
// peer capability never enters the tool list.
func TestRequestToolForwards(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	args, _ := json.Marshal(map[string]any{
		"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": "ls"},
	})
	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "req-1", ToolName: "request", ToolArguments: string(args)},
	}
	w.mu.Lock()
	w.handleToolCalls(context.Background(), calls, "trace1")

	// Forwarded as a bash event to workspace with RequestId == the request id.
	found := false
	for _, e := range ch.eventsOf("bash") {
		if e.RequestId == "req-1" {
			found = true
			if e.Payload["cmd"] != "ls" {
				t.Fatalf("forwarded payload = %v, want cmd=ls", e.Payload)
			}
		}
	}
	if !found {
		t.Fatal("expected request to forward a bash event to workspace with RequestId req-1")
	}
	// No "request" dispatch to self (the forward path takes over).
	if n := len(ch.eventsOf("request")); n != 0 {
		t.Fatalf("expected no self dispatch of request, got %d", n)
	}
}

// TestRequestRouteDoesNotForceFollowupRound is a regression test for the bug
// where a call forwarded through the request escape hatch left the round's
// dispatched count at zero, so handleToolCalls forced a follow-up round that
// parked the just-sent request as "interrupted by new input" — making the model
// wrongly believe the user typed again. A request-routed call IS dispatched, so
// no follow-up round may be forced.
func TestRequestRouteDoesNotForceFollowupRound(t *testing.T) {
	ch := newTestChannel()
	// A blocking provider keeps any (wrongly) forced round alive so its
	// reason.start is observable instead of racing past us.
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})
	args, _ := json.Marshal(map[string]any{
		"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": "ls"},
	})
	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "req-1", ToolName: "request", ToolArguments: string(args)},
	}
	w.mu.Lock()
	w.handleToolCalls(context.Background(), calls, "trace1")

	// The request-routed call was dispatched, so no follow-up round may start
	// before the peer's result. Give a wrongly-forced round a generous window to
	// surface; it must not.
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if n := len(ch.eventsOf("reason.start")); n != 0 {
			t.Fatalf("request-routed dispatch forced a follow-up round (%d reason.start broadcasts)", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRequestAsyncParksImmediately verifies async=true dispatches the call but
// parks it at once instead of awaiting it: the invocation still goes out to the
// target (the work happens), the transcript placeholder is rewritten with the
// async reason so the call pairs immediately, the tracker holds it as parked
// (resolved, not awaited), and — because nothing is awaited — the round
// self-schedules a follow-up so the model proceeds with other work.
func TestRequestAsyncParksImmediately(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	ch := newTestChannel()
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	args, _ := json.Marshal(map[string]any{
		"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": "sleep 10"}, "async": true,
	})
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "req-1", ToolName: "request", ToolArguments: string(args)}

	// finishReasoning seeds the placeholder before dispatch; mirror that here.
	w.mu.Lock()
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
	w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

	// The invocation still goes out to the target: async only skips the wait.
	found := false
	for _, e := range ch.eventsOf("bash") {
		if e.RequestId == "req-1" {
			found = true
		}
	}
	if !found {
		t.Fatal("async request must still dispatch the peer call")
	}

	// The call pairs in the transcript with a parked tool_result (reason async).
	msgs := w.transcript.Render()
	if len(msgs) != 1 {
		t.Fatalf("expected one tool_result, got %d messages", len(msgs))
	}
	if !strings.Contains(msgs[0].Content[0].Text, "async") {
		t.Fatalf("parked reason = %q, want async wording", msgs[0].Content[0].Text)
	}

	// Parked, not awaited: the tracker has no Pending call left.
	if !w.requestTracker.Resolved() {
		t.Fatal("async call must be parked (not awaited)")
	}
	tracked := w.requestTracker.TrackedRequests()
	if len(tracked) != 1 || tracked[0].CallID != "req-1" || tracked[0].Name != "request" ||
		tracked[0].Event != "bash" || tracked[0].TargetID != "workspace" ||
		tracked[0].Status != requesttracker.RequestParked || tracked[0].ParkCause != requesttracker.PreemptCauseAsync {
		t.Fatalf("async tracked request = %+v, want parked req-1 request event=bash on workspace", tracked)
	}

	// Nothing is awaited, so a follow-up round must start (the model proceeds).
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "follow-up reasoning round starts after an async-only round")
	close(prov.release)
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return !w.isReasoning
	}, "follow-up round completes")
}

// TestPrepareReasoningNeutralParkCause verifies prepareReasoning's fallback: a
// round started with no recorded cause (i.e. not a user input) parks a leftover
// pending tool with the neutral "superseded" wording, never the input wording.
func TestPrepareReasoningNeutralParkCause(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.currentTraceID = "trace1"
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}
	w.requestTracker.Add("workspace", []llm.ContentBlock{call})
	// The placeholder must exist for parking to rewrite it in place.
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
	w.mu.Unlock()

	w.prepareReasoning()

	var parked string
	for _, m := range w.transcript.Render() {
		if m.ToolCallID == "c1" && len(m.Content) > 0 {
			parked = m.Content[0].Text
		}
	}
	if parked == "" {
		t.Fatal("expected the parked placeholder for c1")
	}
	if strings.Contains(parked, "new input") {
		t.Fatalf("leftover wait parked with input wording: %q", parked)
	}
	if !strings.Contains(parked, "superseded") {
		t.Fatalf("parked text = %q, want the neutral superseded wording", parked)
	}
}

// TestRequestTimeoutMSArmsRoundTimer verifies an optional request.timeout_ms
// arms a transient round timer for that many milliseconds and is consumed by
// the reason worker rather than forwarded in the target payload.
func TestRequestTimeoutMSArmsRoundTimer(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	raw, _ := json.Marshal(map[string]any{
		"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": "ls"}, "timeout_ms": 2500,
	})
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "req-t1", ToolName: "request", ToolArguments: string(raw)}
	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

	if w.activeTimeout.provider != "timer" {
		t.Fatalf("activeTimeout provider = %q, want timer", w.activeTimeout.provider)
	}
	if !strings.HasPrefix(w.activeTimeout.id, watchdogCallIDPrefix) {
		t.Fatalf("request timeout id = %q, want prefix %q", w.activeTimeout.id, watchdogCallIDPrefix)
	}
	timeouts := ch.eventsOf(event.EventType(timeoutTool))
	if len(timeouts) != 1 {
		t.Fatalf("timeout events = %d, want 1", len(timeouts))
	}
	if timeouts[0].RequestId != w.activeTimeout.id || !timeouts[0].Transient {
		t.Fatalf("timeout event = %+v, want transient with active id %q", timeouts[0], w.activeTimeout.id)
	}
	if got := baseworker.ArgInt(timeouts[0].Payload, "duration_ms", 0); got != 2500 {
		t.Fatalf("timeout duration_ms = %d, want 2500", got)
	}
	bash := ch.eventsOf("bash")
	if len(bash) != 1 {
		t.Fatalf("forwarded bash events = %d, want 1", len(bash))
	}
	if _, leaked := bash[0].Payload["timeout_ms"]; leaked {
		t.Fatalf("timeout_ms leaked into forwarded payload: %#v", bash[0].Payload)
	}
}

// TestRequestTimeoutMSUsesLongestSyncTimeout verifies one round with multiple
// tool calls arms a single timer with the longest synchronous timeout_ms;
// async calls are not awaited and do not participate.
func TestRequestTimeoutMSUsesLongestSyncTimeout(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	makeCall := func(id string, timeoutMS int, async bool) llm.ContentBlock {
		args := map[string]any{"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": id}, "timeout_ms": timeoutMS}
		if async {
			args["async"] = true
		}
		raw, _ := json.Marshal(args)
		return llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: id, ToolName: "request", ToolArguments: string(raw)}
	}
	calls := []llm.ContentBlock{
		makeCall("t1", 1000, false),
		makeCall("t2", 5000, false),
		makeCall("t3", 9000, true),
	}
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.mu.Lock()
	w.handleToolCalls(context.Background(), calls, "trace1")

	timeouts := ch.eventsOf(event.EventType(timeoutTool))
	if len(timeouts) != 1 {
		t.Fatalf("timeout events = %d, want 1", len(timeouts))
	}
	if got := baseworker.ArgInt(timeouts[0].Payload, "duration_ms", 0); got != 5000 {
		t.Fatalf("timeout duration_ms = %d, want longest sync 5000", got)
	}
}

// TestRequestTimeoutMSValidationFails verifies malformed timeout_ms values are
// rejected locally with an explanatory error and no dispatch or timer.
func TestRequestTimeoutMSValidationFails(t *testing.T) {
	cases := map[string]any{"zero": 0, "negative": -1, "fractional": 1.5, "string": "1000"}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			ch := newTestChannel()
			prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
			w := newTestWorker(prov, ch)
			w.timerWorkerID = "timer"
			w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

			raw, _ := json.Marshal(map[string]any{"target": "workspace", "event": "bash", "payload": map[string]any{}, "timeout_ms": bad})
			call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "bad-t", ToolName: "request", ToolArguments: string(raw)}
			w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
			w.mu.Lock()
			w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

			if len(ch.eventsOf("bash")) != 0 || len(ch.eventsOf(event.EventType(timeoutTool))) != 0 {
				t.Fatalf("malformed timeout_ms dispatched or armed a timer")
			}
			found := false
			for _, m := range w.transcript.Render() {
				if m.ToolCallID == "bad-t" && m.IsError && strings.Contains(m.Content[0].Text, "timeout_ms") {
					found = true
				}
			}
			if !found {
				t.Fatal("expected an error tool_result mentioning timeout_ms")
			}
		})
	}
}

// TestRequestTimeoutMSWithMissingPayloadAllowed verifies timeout_ms is accepted
// even when payload is omitted for a zero-argument capability.
func TestRequestTimeoutMSWithMissingPayloadAllowed(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	raw, _ := json.Marshal(map[string]any{"target": "workspace", "event": "bash", "timeout_ms": 1500})
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "mt", ToolName: "request", ToolArguments: string(raw)}
	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

	if len(ch.eventsOf("bash")) != 1 || len(ch.eventsOf(event.EventType(timeoutTool))) != 1 {
		t.Fatalf("missing-payload request with timeout_ms did not dispatch and arm timer")
	}
}

// TestRequestToolMissingTargetFails verifies a malformed generalized call — one
// without a target or without an event — resolves as an error in place and is
// not dispatched. (An undiscovered but well-formed target is dispatched: see
// TestRequestForwardsUndiscoveredCapability.)
func TestRequestToolMissingTargetFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"no target", map[string]any{"event": "bash"}},
		{"no event", map[string]any{"target": "workspace"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := newTestChannel()
			prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
			w := newTestWorker(prov, ch)
			w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

			args, _ := json.Marshal(tc.args)
			calls := []llm.ContentBlock{
				{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "request", ToolArguments: string(args)},
			}
			w.mu.Lock()
			w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
			w.handleToolCalls(context.Background(), calls, "trace1")

			if n := len(ch.eventsOf("bash")); n != 0 {
				t.Fatalf("expected no dispatch for a malformed request, got %d", n)
			}
			foundErr := false
			for _, m := range w.transcript.Render() {
				if m.ToolCallID == "c1" && m.IsError {
					foundErr = true
				}
			}
			if !foundErr {
				t.Fatal("transcript should carry an error result for the malformed request")
			}
		})
	}
}

// TestRequestToolInvalidArgumentsStructureFails verifies the generalized
// request tool rejects malformed argument shapes before dispatching: a
// non-object arguments value, or a wrong wrapper key with no arguments field,
// fails locally with an explanatory error containing the raw model output.
func TestRequestToolInvalidArgumentsStructureFails(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"payload string", map[string]any{"target": "workspace", "event": "bash", "payload": `{"command":"ls"}`}, "payload must be a JSON object, got string"},
		{"payload array", map[string]any{"target": "workspace", "event": "bash", "payload": []any{"ls"}}, "payload must be a JSON object, got array"},
		{"payload null", map[string]any{"target": "workspace", "event": "bash", "payload": nil}, "payload must be a JSON object, got null"},
		{"wrong wrapper request", map[string]any{"target": "workspace", "event": "bash", "request": map[string]any{"command": "ls"}}, `missing "payload" (unexpected key(s): request)`},
		{"wrong wrapper params async", map[string]any{"target": "workspace", "event": "bash", "params": map[string]any{"command": "ls"}, "async": true}, `missing "payload" (unexpected key(s): params)`},
		{"legacy arguments key", map[string]any{"target": "workspace", "event": "bash", "arguments": map[string]any{"command": "ls"}}, `missing "payload" (unexpected key(s): arguments)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ch := newTestChannel()
			prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
				Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}}}
			w := newTestWorker(prov, ch)
			w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

			raw, _ := json.Marshal(tc.args)
			call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "request", ToolArguments: string(raw)}
			w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
			w.mu.Lock()
			w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

			if n := len(ch.eventsOf("bash")); n != 0 {
				t.Fatalf("malformed request was dispatched: %d bash event(s)", n)
			}
			var result llm.Message
			for _, m := range w.transcript.Render() {
				if m.Role == llm.RoleToolResult && m.ToolCallID == "c1" {
					result = m
				}
			}
			if !result.IsError {
				t.Fatalf("malformed request did not produce an error tool_result: %+v", result)
			}
			text := result.Content[0].Text
			if !strings.Contains(text, tc.want) || !strings.Contains(text, "Raw arguments:") {
				t.Fatalf("error tool_result = %q, want substring %q + raw arguments", text, tc.want)
			}
			invalid := ch.eventsOf(TypeReasonInvalidToolCall)
			if len(invalid) != 1 || invalid[0].RequestId != "c1" || invalid[0].Payload["name"] != "request" {
				t.Fatalf("invalid tool-call events = %+v, want one for c1/request", invalid)
			}
			if rawEvent, _ := invalid[0].Payload["raw_arguments"].(string); rawEvent != string(raw) {
				t.Fatalf("invalid event raw_arguments = %q, want %q", rawEvent, raw)
			}
			waitCond(t, 2*time.Second, func() bool { return len(ch.eventsOf(TypeReasonEnd)) > 0 }, "follow-up round")
		})
	}
}

// TestRequestToolMissingPayloadObjectAllowed verifies a request with no
// payload key and only the normal target/event keys still dispatches an
// empty argument object (needed for zero-argument capabilities).
func TestRequestToolMissingPayloadObjectAllowed(t *testing.T) {
	ch := newTestChannel()
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	raw, _ := json.Marshal(map[string]any{"target": "workspace", "event": "bash"})
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "request", ToolArguments: string(raw)}
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

	events := ch.eventsOf("bash")
	if len(events) != 1 || events[0].RequestId != "c1" {
		t.Fatalf("zero-argument request dispatch = %+v, want one bash event", events)
	}
	if len(events[0].Payload) != 0 {
		t.Fatalf("zero-argument request payload = %v, want empty", events[0].Payload)
	}
}

// TestHandleToolCallsUnknownFails verifies an unknown tool (not discovered) is
// NOT dispatched and is failed in place: the placeholder is replaced by an
// error tool_result (the same shape as any tool that returns an error), with no
// separate assistant-visible notice.
func TestHandleToolCallsUnknownFails(t *testing.T) {
	ch := newTestChannel()
	// No worker announces "bash", so it is unknown. The all-unavailable round
	// now schedules a follow-up round; give it a provider so that round
	// terminates cleanly (text-only) instead of panicking on a nil provider.
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	w := newTestWorker(prov, ch)

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "workspace__bash"},
	}
	w.mu.Lock()
	// finishReasoning inserts the placeholders before dispatching; mirror it so
	// the error ToolResultPatch has a placeholder to replace in place.
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.handleToolCalls(context.Background(), calls, "trace1")

	// Nothing dispatched.
	if n := len(ch.eventsOf("bash")); n != 0 {
		t.Fatalf("expected no dispatch (tool unknown), got %d", n)
	}

	// The failure is carried only by the paired error tool_result; there must be
	// no extra reason.response notice rendered as a separate assistant message.
	for _, e := range ch.eventsOf(event.EventType("reason.response")) {
		if sr, _ := e.Payload["stop_reason"].(string); sr == "tool_unavailable" {
			t.Fatal("unavailable tool call must not broadcast a separate tool_unavailable notice")
		}
	}

	// An error tool_result is recorded in the transcript.
	foundErr := false
	for _, m := range w.transcript.Render() {
		if m.ToolCallID == "c1" && m.IsError {
			foundErr = true
		}
	}
	if !foundErr {
		t.Fatal("transcript should carry an error tool_result for the unknown tool")
	}
}

// TestHandleToolCallsUnavailable verifies an unknown tool is failed in place
// (placeholder replaced) and NOT dispatched.
func TestHandleToolCallsUnavailable(t *testing.T) {
	ch := newTestChannel()
	// The all-unavailable round now schedules a follow-up round; give it a
	// provider so that round terminates cleanly (text-only).
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	w := newTestWorker(prov, ch)
	// No workerTools registered — every call is unavailable.

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "ghost.tool"},
	}
	w.mu.Lock()
	// finishReasoning inserts the placeholders before dispatching; mirror it so
	// the error ToolResultPatch has a placeholder to replace in place.
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.handleToolCalls(context.Background(), calls, "trace1")

	if len(ch.eventsOf("bash")) != 0 {
		t.Fatal("unavailable tool must not be dispatched")
	}
	// The transcript should contain the unavailable-tool tool_result.
	noDispatch := false
	for _, m := range w.transcript.Render() {
		if m.ToolCallID == "c1" && m.IsError {
			noDispatch = true
		}
	}
	if !noDispatch {
		t.Fatal("transcript should carry an error tool_result for the unavailable tool")
	}
}

// TestUnavailableToolSchedulesFollowUp verifies that a round whose tool calls
// are ALL unavailable does not stall: the error tool_result is queued as
// unhandled work, and because nothing was dispatched Resolved() is true, so the
// gate opens a follow-up round — the LLM gets to react to the failure. The round is observed via blockingProvider's
// started signal (fired when the follow-up's CompleteStream is called).
//
//  1. round ends with only unavailable call(s) -> follow-up round launches.
func TestUnavailableToolSchedulesFollowUp(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	ch := newTestChannel()
	w := newTestWorker(prov, ch)

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "ghost.tool"},
	}
	w.mu.Lock()
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.handleToolCalls(context.Background(), calls, "trace1")
	// handleToolCalls unlocks internally; the queued failure and tryReason
	// spawn the follow-up round on a goroutine, which calls the provider.

	// The follow-up round must start despite nothing having been dispatched.
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "follow-up reasoning round starts after an all-unavailable round")

	// Release the blocked round so it finishes cleanly (text-only); the worker
	// then goes idle with no further rounds scheduled.
	close(prov.release)
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return !w.isReasoning
	}, "follow-up round completes")
}

// TestConsumeStreamSummarizesText verifies consumeStream accumulates text
// deltas and returns normally when the stream ends.
func TestConsumeStreamSummarizesText(t *testing.T) {
	w := newTestWorker(nil, nil)
	es := llm.NewEventStream()
	go func() {
		es.Push(llm.EventTextStart{})
		es.Push(llm.EventTextDelta{Delta: "hello "})
		es.Push(llm.EventTextDelta{Delta: "world"})
		es.Push(llm.EventTextEnd{})
		es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop"})
	}()
	out := w.consumeStream(context.Background(), es, "trace1", time.Now())
	if out.interrupted || out.streamErr != nil {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if out.ttft <= 0 {
		t.Fatalf("ttft = %v, want > 0 after text deltas", out.ttft)
	}
}

// TestRetryStopsOnNonRetriable verifies retry returns immediately for a
// non-retriable error.
func TestRetryStopsOnNonRetriable(t *testing.T) {
	called := 0
	err := retry(context.Background(), 3, func() (bool, error) {
		called++
		return false, context.Canceled // not retriable
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if called != 1 {
		t.Fatalf("fn called %d times, want 1", called)
	}
}

// TestRetrySucceeds verifies retry succeeds and returns nil.
func TestRetrySucceeds(t *testing.T) {
	called := 0
	err := retry(context.Background(), 3, func() (bool, error) {
		called++
		return true, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 1 {
		t.Fatalf("fn called %d times, want 1", called)
	}
}

// TestFinalMessageReturns verifies finalMessage returns the stream's final
// message promptly (the 5s hang-guard is not exercised in the happy path).
func TestFinalMessageReturns(t *testing.T) {
	w := newTestWorker(nil, nil)
	es := llm.NewEventStream()
	go func() {
		es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop"})
	}()
	msg, err := w.finalMessage(es)
	if err != nil {
		t.Fatalf("finalMessage: %v", err)
	}
	if msg.StopReason != "stop" {
		t.Fatalf("stop_reason = %q, want stop", msg.StopReason)
	}
}

// mixedRoundProvider returns a message that carries BOTH text and a tool call
// in one round, so the leading text must be published as a durable
// reason.response before the tool call is dispatched.
type mixedRoundProvider struct {
	msg llm.Message
}

func (p *mixedRoundProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return &llm.CompletionResponse{Message: p.msg}, nil
}

func (p *mixedRoundProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextEnd{})
	es.End(p.msg)
	return es, nil
}

func (p *mixedRoundProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// TestUsageMeta verifies the reason.response meta payload renders the round's
// context usage (and stays nil when the provider reported none).
func TestUsageMeta(t *testing.T) {
	cacheRead := 42
	cacheCreate := 7

	// Full usage including cache fields and the context window.
	m := usageMeta(llm.Message{Usage: &llm.Usage{
		InputTokens:         100,
		OutputTokens:        25,
		TotalTokens:         125,
		CacheReadTokens:     &cacheRead,
		CacheCreationTokens: &cacheCreate,
	}, Model: "m1"}, 1000, nil)
	if m == nil {
		t.Fatal("usageMeta returned nil for a message with usage")
	}
	if m["input_tokens"] != 100 || m["output_tokens"] != 25 || m["total_tokens"] != 125 {
		t.Fatalf("unexpected token counts: %+v", m)
	}
	if m["context_window"] != 1000 {
		t.Fatalf("unexpected context_window: %+v", m)
	}
	if m["cache_read_tokens"] != 42 || m["cache_creation_tokens"] != 7 {
		t.Fatalf("unexpected cache tokens: %+v", m)
	}
	if m["model"] != "m1" {
		t.Fatalf("meta should carry the producing model, got %+v", m["model"])
	}

	// No model stamped → the field is omitted rather than reported empty.
	if m := usageMeta(llm.Message{Usage: &llm.Usage{InputTokens: 1}}, 1000, nil); m["model"] != nil {
		t.Fatalf("model should be omitted when unknown, got %+v", m["model"])
	}
	if pct, ok := m["cache_hit_percent"].(float64); !ok || pct != 42 {
		t.Fatalf("unexpected cache hit percent (42/100): %+v", m["cache_hit_percent"])
	}

	// A provider reporting more cached than total prompt tokens is clamped.
	bigCached := 500
	if m := usageMeta(llm.Message{Usage: &llm.Usage{InputTokens: 100, CacheReadTokens: &bigCached}}, 1000, nil); m["cache_hit_percent"] != float64(100) {
		t.Fatalf("cache hit percent should clamp to 100, got %+v", m["cache_hit_percent"])
	}

	// A provider that reports cache accounting but nothing hit still yields a
	// 0% rate, so the UI can distinguish it from a provider with no accounting.
	zeroCached := 0
	if m := usageMeta(llm.Message{Usage: &llm.Usage{InputTokens: 100, CacheReadTokens: &zeroCached}}, 1000, nil); m["cache_hit_percent"] != float64(0) || m["cache_read_tokens"] != 0 {
		t.Fatalf("reported zero cached should yield 0%%, got %+v", m)
	}

	// No cache fields → no hit rate.
	if m := usageMeta(llm.Message{Usage: &llm.Usage{InputTokens: 100}}, 1000, nil); m["cache_hit_percent"] != nil {
		t.Fatalf("cache hit percent should be omitted without a cached count, got %+v", m["cache_hit_percent"])
	}

	// Zero/unknown context window → field omitted.
	if m := usageMeta(llm.Message{Usage: &llm.Usage{InputTokens: 1}}, 0, nil); m["context_window"] != nil {
		t.Fatalf("context_window should be omitted when unknown, got %+v", m["context_window"])
	}

	// No usage → nil meta (field omitted).
	if m := usageMeta(llm.Message{}, 1000, nil); m != nil {
		t.Fatalf("usageMeta should be nil without usage, got %+v", m)
	}
}

// TestMixedRoundPublishesLeadingText verifies that when a single reasoning round
// contains both text and a tool call, the leading text is published as a durable
// reason.response (so it survives replay) rather than only existing as transient
// text_delta events that are never persisted.
func TestMixedRoundPublishesLeadingText(t *testing.T) {
	const lead = "leading note that must be persisted"
	prov := &mixedRoundProvider{msg: llm.Message{
		Role: llm.RoleAssistant, StopReason: "tool_calls",
		Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: lead},
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "context_compress", ToolArguments: "{}"},
		},
	}}
	_, ch, _ := startBaseWorker(t, prov)

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "go", "input_mode": "default"})

	waitCond(t, 2*time.Second, func() bool {
		for _, evt := range ch.eventsOf("reason.response") {
			payload := evt.Payload["content"]
			arr, ok := payload.([]any)
			if !ok || len(arr) == 0 {
				continue
			}
			if s, ok := arr[0].(string); ok && s == lead {
				return true
			}
		}
		return false
	}, "mixed round to publish its leading text as reason.response")

	// Each completed LLM call ends one reasoning round; with the worker parked on
	// the pending tool result there will be exactly one reason.end so far.
	waitCond(t, 2*time.Second, func() bool {
		return len(ch.eventsOf("reason.end")) >= 1
	}, "tool-call round to emit reason.end")
}

// summarizeProvider routes Complete (summarizer) and CompleteStream (reasoning)
// to different fixed messages, recording the summarizer's system prompt.
type summarizeProvider struct {
	mu          sync.Mutex
	seenPrompt  string
	summarized  string
	chatMessage llm.Message
}

func (p *summarizeProvider) Complete(_ context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seenPrompt = req.Context.SystemPrompt
	return &llm.CompletionResponse{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "DIGEST(" + p.summarized + ")"}},
	}}, nil
}

func (p *summarizeProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextEnd{})
	es.End(p.chatMessage)
	return es, nil
}

func (p *summarizeProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func (p *summarizeProvider) prompt() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenPrompt
}

// windowSources reports one provider whose model declares the given context
// window. A test needs a window the way production gets one: derived from the
// selected model's metadata (a worker has no window knob of its own).
func windowSources(prov llm.LLMProvider, window int) *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{{Name: "p", Default: "m",
			ModelDetails: []llm.ModelInfo{{ID: "m", ContextWindow: window}}}},
		provs: map[string]llm.LLMProvider{"p": prov},
		name:  "p",
		model: "m",
	}
}

// TestSoftBudgetInjectsReminder verifies crossing the soft threshold appends
// exactly one system reminder per crossing, and no compression event is emitted.
func TestSoftBudgetInjectsReminder(t *testing.T) {
	prov := &summarizeProvider{summarized: "unused",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
			Usage:   &llm.Usage{InputTokens: 900, OutputTokens: 10},
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}}}
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Bus: newTestChannel(),
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97})

	w.handleContextBudget(context.Background(), llm.Message{Usage: &llm.Usage{InputTokens: 900, OutputTokens: 10}})

	msgs := w.transcript.Render()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Content[0].Text, "91%") {
		t.Fatalf("expected one budget reminder, got %+v", msgs)
	}
	reminder := msgs[0].Content[0].Text
	for _, want := range []string{
		"soft compaction threshold",
		"Recommended: compact older history before continuing by calling the context_compress tool",
		"call context_compress with {}",
		"A plain-text acknowledgement does not reduce context",
	} {
		if !strings.Contains(reminder, want) {
			t.Fatalf("soft-budget reminder missing %q: %q", want, reminder)
		}
	}
	if strings.Contains(reminder, "MUST") {
		t.Fatalf("soft-budget reminder must remain advisory: %q", reminder)
	}

	// Same side of the threshold: no duplicate reminder.
	w.handleContextBudget(context.Background(), llm.Message{Usage: &llm.Usage{InputTokens: 950, OutputTokens: 5}})
	if got := len(w.transcript.Render()); got != 1 {
		t.Fatalf("reminder should fire once per crossing, got %d messages", got)
	}
}

// TestStaleRoundUsageIgnoredAfterTranscriptRewrite verifies a round whose
// request predates a compaction fold does not act on its now-stale usage: the
// usage is recorded with its old compaction generation, but it must not queue
// another context.compress event (which would start a redundant compaction).
func TestStaleRoundUsageIgnoredAfterTranscriptRewrite(t *testing.T) {
	prov := &summarizeProvider{summarized: "unused",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
			Usage:   &llm.Usage{InputTokens: 900, OutputTokens: 10},
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}}}
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Bus: ch,
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97})
	w.tailTokens = 1
	seedHistory(w, 2)

	w.prepareReasoning()
	_, before := w.transcript.Mark()
	res := w.foldTranscript(w.transcript.Fork(-1), digestForTest("digest"))
	if !res.Applied {
		t.Fatal("expected the fold to rewrite the transcript")
	}
	if _, after := w.transcript.Mark(); after == before {
		t.Fatal("the fold must advance the transcript generation")
	}

	w.mu.Lock()
	w.compactionGen++ // simulate the applied compaction that rewrote the transcript
	w.handleContextBudget(context.Background(), llm.Message{
		Usage: &llm.Usage{InputTokens: 990, OutputTokens: 10}})
	ledger, usageCompGen, currentCompGen := w.lastUsageTokens, w.lastUsageCompactionGen, w.compactionGen
	w.mu.Unlock()

	if ledger != 1000 {
		t.Fatalf("lastUsageTokens = %d, want the recorded 1000", ledger)
	}
	if usageCompGen != 0 || currentCompGen != 1 {
		t.Fatalf("usage compaction gen = %d, current = %d; want 0 and 1", usageCompGen, currentCompGen)
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 0 {
		t.Fatalf("stale round usage queued %d context.compress event(s), want 0", got)
	}
	if noteIn(w, "Context usage is at") {
		t.Fatal("stale round usage must not inject a soft-budget reminder")
	}
}

// TestHardBudgetSkipsDuplicateRequestWhileCompactionRunning verifies repeated
// hard-budget rounds do not emit duplicate context.compress requests while a
// compaction flight is already active; its completion note wakes the worker.
func TestHardBudgetSkipsDuplicateRequestWhileCompactionRunning(t *testing.T) {
	prov := &summarizeProvider{summarized: "unused"}
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Bus: ch,
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97})

	w.mu.Lock()
	w.compaction = &compaction{}
	w.handleContextBudget(context.Background(), llm.Message{
		Usage: &llm.Usage{InputTokens: 990, OutputTokens: 10}})
	w.compaction = nil
	w.mu.Unlock()

	if got := len(ch.eventsOf(TypeContextCompress)); got != 0 {
		t.Fatalf("hard-budget round emitted %d context.compress event(s) during a flight, want 0", got)
	}
}

// TestSoftBudgetReminderStaysAfterToolResult verifies that for a round ending
// in a tool call, the inline soft-budget reminder lands AFTER the assistant
// tool_call and its (pending→resolved) tool result — it is the round's last
// transcript write because finishReasoning inserts the tool placeholders before
// handleContextBudget. The assistant→tool pairing is never broken.
func TestSoftBudgetReminderStaysAfterToolResult(t *testing.T) {
	prov := &summarizeProvider{summarized: "unused"}
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Bus: newTestChannel(),
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97})

	// Mirror finishReasoning's order: assistant tool_call, then the placeholders
	// (inserted before the budget check), then handleContextBudget appends the
	// reminder as the round's LAST transcript write.
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}}})
	w.handleContextBudget(context.Background(), llm.Message{
		Usage:   &llm.Usage{InputTokens: 900, OutputTokens: 10},
		Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}},
	})

	// Before the tool result resolves, the transcript must be assistant→tool→user
	// (the reminder is the trailing user message, after the placeholder).
	msgs := w.transcript.Render()
	if len(msgs) != 3 {
		t.Fatalf("expected assistant→tool→user, got %d messages", len(msgs))
	}
	if msgs[0].Role != llm.RoleAssistant || msgs[1].Role != llm.RoleToolResult {
		t.Fatalf("unexpected leading roles: %s, %s", msgs[0].Role, msgs[1].Role)
	}
	if last := msgs[2]; last.Role != llm.RoleUser || !strings.Contains(last.Content[0].Text, "91%") {
		t.Fatalf("reminder must be the trailing user message, got %+v", last)
	}

	// Once the real tool result replaces the placeholder (in place), the order
	// assistant→tool(result)→user still holds — the pairing is intact.
	w.transcript.Apply(transcript.ToolResultPatch{CallID: "c1", Name: "bash",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	msgs = w.transcript.Render()
	if len(msgs) != 3 {
		t.Fatalf("after result, expected assistant→tool→user, got %d messages", len(msgs))
	}
	if msgs[1].Role != llm.RoleToolResult || !strings.Contains(msgs[1].Content[0].Text, "ok") {
		t.Fatalf("tool result should have replaced the placeholder, got %+v", msgs[1])
	}
	if msgs[2].Role != llm.RoleUser {
		t.Fatalf("reminder should still trail the tool result, got %s", msgs[2].Role)
	}
}

// TestHardBudgetEmitsMetaRequest verifies crossing the hard threshold routes
// a compression request through the context.compress convention event to itself
// (single audit path), not a direct mechanism edit — the worker shrinks its own
// transcript.
func TestHardBudgetEmitsMetaRequest(t *testing.T) {
	prov := &summarizeProvider{summarized: "hard-budget",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Bus: ch,
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97, TailTokens: 2})

	seed := func(n int) {
		for i := 0; i < n; i++ {
			w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
				{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: string(rune('a' + i))}}},
			}})
		}
	}
	seed(6)

	w.handleContextBudget(context.Background(), llm.Message{Usage: &llm.Usage{InputTokens: 990, OutputTokens: 5}})

	var found bool
	for _, e := range ch.eventsOf(TypeContextCompress) {
		if e.Type == TypeContextCompress {
			found = true
		}
	}
	if !found {
		t.Fatalf("hard budget should emit a context.compress event, got %+v", ch.eventsOf(TypeContextCompress))
	}
}

// TestEnsureToolCallIDsSynthesizesMissing verifies the transcript invariant:
// every tool call entering the transcript carries a non-empty id, even when the
// model omitted it — otherwise the OpenAI-format pair (assistant tool_call +
// tool_result) is invalid and, because the transcript is persisted,
// unrecoverable.
func TestEnsureToolCallIDsSynthesizesMissing(t *testing.T) {
	w := newTestWorker(nil, nil)
	msg := llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolName: "bash", ToolArguments: "{}"},
			{Type: llm.ContentToolCall, ToolCallID: "model-id", ToolName: "ls", ToolArguments: "{}"},
			{Type: llm.ContentToolCall, ToolName: "read", ToolArguments: "{}"},
		},
	}
	w.ensureToolCallIDs(msg)

	// The model-supplied id is preserved.
	if msg.Content[1].ToolCallID != "model-id" {
		t.Fatalf("expected model id preserved, got %q", msg.Content[1].ToolCallID)
	}
	if msg.Content[0].ToolCallID == "" || msg.Content[2].ToolCallID == "" {
		t.Fatalf("expected synthesized ids, got %q and %q", msg.Content[0].ToolCallID, msg.Content[2].ToolCallID)
	}
	if msg.Content[0].ToolCallID == msg.Content[2].ToolCallID {
		t.Fatalf("expected distinct ids, both %q", msg.Content[0].ToolCallID)
	}
}

// TestEnsureToolCallIDsUniqueAcrossRounds verifies ids do not repeat between
// calls: the tracker keeps pending calls across rounds, so a repeated id would
// mispair a result against the wrong call.
func TestEnsureToolCallIDsUniqueAcrossRounds(t *testing.T) {
	w := newTestWorker(nil, nil)
	var ids []string
	for i := 0; i < 3; i++ {
		msg := llm.Message{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "bash"}},
		}
		w.ensureToolCallIDs(msg)
		ids = append(ids, msg.Content[0].ToolCallID)
	}
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			if ids[i] == ids[j] {
				t.Fatalf("id %q repeated across rounds %d and %d", ids[i], i, j)
			}
		}
	}
}

// TestHandleToolCallsFailsInvalidArguments verifies a model tool call with
// malformed JSON is not dispatched with silently empty arguments: it gets an
// error tool_result so the model can correct itself, and no capability event
// leaves the worker.
func TestHandleToolCallsFailsInvalidArguments(t *testing.T) {
	ch := newTestChannel()
	prov := &staticProvider{msg: llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "stop",
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}},
	}}
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: "bash", Internal: true, Description: "Run a command"}, func(event.Event) {})

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":`},
	}
	// finishReasoning inserts placeholders before dispatch; mirror that order.
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.mu.Lock()
	w.handleToolCalls(context.Background(), calls, "trace1")

	if n := len(ch.eventsOf("bash")); n != 0 {
		t.Fatalf("invalid call was dispatched: %d bash event(s)", n)
	}
	var result llm.Message
	for _, m := range w.transcript.Render() {
		if m.Role == llm.RoleToolResult && m.ToolCallID == "c1" {
			result = m
		}
	}
	if !result.IsError {
		t.Fatalf("invalid call did not produce an error tool_result: %+v", result)
	}
	if !strings.Contains(result.Content[0].Text, "Invalid arguments for tool 'bash'") {
		t.Fatalf("error tool_result does not explain the bad arguments: %q", result.Content[0].Text)
	}
	if !strings.Contains(result.Content[0].Text, "Raw arguments:") || !strings.Contains(result.Content[0].Text, "cmd") {
		t.Fatalf("error tool_result does not include raw model arguments: %q", result.Content[0].Text)
	}
	invalid := ch.eventsOf(TypeReasonInvalidToolCall)
	if len(invalid) != 1 {
		t.Fatalf("invalid tool-call events = %d, want 1", len(invalid))
	}
	if invalid[0].RequestId != "c1" || invalid[0].Payload["call_id"] != "c1" || invalid[0].Payload["name"] != "bash" ||
		invalid[0].Payload["status"] != "invalid" {
		t.Fatalf("invalid tool-call event = %+v", invalid[0])
	}
	if raw, _ := invalid[0].Payload["raw_arguments"].(string); !strings.Contains(raw, `{"cmd":`) {
		t.Fatalf("invalid event raw_arguments = %q, want raw model args", raw)
	}
	if errText, _ := invalid[0].Payload["error"].(string); !strings.Contains(errText, "Invalid arguments for tool 'bash'") {
		t.Fatalf("invalid event error = %q", errText)
	}

	// Let the follow-up round (queued by failToolCall) finish before the test
	// ends; it is driven by a static provider and does not affect the result.
	waitCond(t, 2*time.Second, func() bool { return len(ch.eventsOf(TypeReasonEnd)) > 0 }, "follow-up round")
}

// TestHandleToolCallsFailsMissingRequiredArgumentWithRaw verifies a direct
// capability missing a schema-required key fails locally with the model's raw
// argument text in the tool_result (instead of dispatching an empty payload),
// while preserving the raw preview even when the assistant entry stores "{}".
func TestHandleToolCallsFailsMissingRequiredArgumentWithRaw(t *testing.T) {
	for _, raw := range []string{"", "{}"} {
		t.Run("raw="+raw, func(t *testing.T) {
			ch := newTestChannel()
			prov := &staticProvider{msg: llm.Message{
				Role: llm.RoleAssistant, StopReason: "stop",
				Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}},
			}}
			w := newTestWorker(prov, ch)
			w.Register(baseworker.Extension{
				Event: "bash", Internal: true, Description: "Run a command",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"command": map[string]any{"type": "string"}},
					"required":   []any{"command"},
				},
			}, func(event.Event) {})

			call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: raw}
			w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
			w.mu.Lock()
			w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

			if n := len(ch.eventsOf("bash")); n != 0 {
				t.Fatalf("call missing required argument was dispatched: %d event(s)", n)
			}
			var result llm.Message
			for _, m := range w.transcript.Render() {
				if m.Role == llm.RoleToolResult && m.ToolCallID == "c1" {
					result = m
				}
			}
			if !result.IsError || !strings.Contains(result.Content[0].Text, "missing required argument(s) command") {
				t.Fatalf("result does not name missing required argument: %+v", result)
			}
			if !strings.Contains(result.Content[0].Text, "Raw arguments:") {
				t.Fatalf("result does not include raw arguments: %q", result.Content[0].Text)
			}
			if raw == "" && !strings.Contains(result.Content[0].Text, `Raw arguments: "" (empty)`) {
				t.Fatalf("empty raw arguments not rendered clearly: %q", result.Content[0].Text)
			}
			if raw == "{}" && !strings.Contains(result.Content[0].Text, `Raw arguments: "{}"`) {
				t.Fatalf("empty-object raw arguments not rendered clearly: %q", result.Content[0].Text)
			}

			waitCond(t, 2*time.Second, func() bool { return len(ch.eventsOf(TypeReasonEnd)) > 0 }, "follow-up round")
		})
	}
}

// TestFinishReasoningRepairsArgumentsAndFailsCall exercises the full round
// ingress: the malformed call in the model's message is stored with "{}" (so
// the persisted transcript stays sendable), while dispatch still sees the raw
// block, fails it, and queues a follow-up for the model to correct itself.
func TestFinishReasoningRepairsArgumentsAndFailsCall(t *testing.T) {
	ch := newTestChannel()
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: "bash", Internal: true, Description: "Run a command"}, func(event.Event) {})

	msg := llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "tool_calls",
		Content: []llm.ContentBlock{{
			Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":`,
		}},
	}
	w.mu.Lock()
	w.finishReasoning(context.Background(), "trace1", msg, roundTiming{})

	if n := len(ch.eventsOf("bash")); n != 0 {
		t.Fatalf("invalid call was dispatched: %d bash event(s)", n)
	}
	msgs := w.transcript.Render()
	if len(msgs) != 2 {
		t.Fatalf("transcript = %d messages, want assistant + tool_result: %+v", len(msgs), msgs)
	}
	if got := msgs[0].Content[0].ToolArguments; got != "{}" {
		t.Fatalf("stored tool arguments = %q, want {}", got)
	}
	if !msgs[1].IsError || !strings.Contains(msgs[1].Content[0].Text, "Invalid arguments for tool 'bash'") ||
		!strings.Contains(msgs[1].Content[0].Text, "Raw arguments:") {
		t.Fatalf("invalid call did not produce an explanatory + raw error tool_result: %+v", msgs[1])
	}

	waitCond(t, 2*time.Second, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "follow-up round")
	close(prov.release)
	waitCond(t, 2*time.Second, func() bool { return len(ch.eventsOf(TypeReasonEnd)) > 0 }, "follow-up round end")
}

// TestFinishReasoningRepairsMissingNameAndFailsCall covers the other unusable
// field: a call the model emitted without a name is stored under the wire-safe
// placeholder (so replay does not 400) while dispatch still sees the empty name,
// fails it with an explanation, and lets the model retry.
func TestFinishReasoningRepairsMissingNameAndFailsCall(t *testing.T) {
	ch := newTestChannel()
	prov := &staticProvider{msg: llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "stop",
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}},
	}}
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: "bash", Internal: true, Description: "Run a command"}, func(event.Event) {})

	msg := llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "tool_calls",
		Content: []llm.ContentBlock{{
			Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: `{"cmd":"ls"}`,
		}},
	}
	w.mu.Lock()
	w.finishReasoning(context.Background(), "trace1", msg, roundTiming{})

	if n := len(ch.eventsOf("bash")); n != 0 {
		t.Fatalf("nameless call was dispatched: %d bash event(s)", n)
	}
	msgs := w.transcript.Render()
	if len(msgs) != 2 {
		t.Fatalf("transcript = %d messages, want assistant + tool_result: %+v", len(msgs), msgs)
	}
	if got := msgs[0].Content[0].ToolName; got != helper.InvalidToolName {
		t.Fatalf("stored tool name = %q, want %q", got, helper.InvalidToolName)
	}
	if !msgs[1].IsError || !strings.Contains(msgs[1].Content[0].Text, "has no name") {
		t.Fatalf("nameless call did not produce an explanatory error tool_result: %+v", msgs[1])
	}

	waitCond(t, 2*time.Second, func() bool { return len(ch.eventsOf(TypeReasonEnd)) > 0 }, "follow-up round")
}

// TestFinishReasoningFailsTruncatedCall covers the stop_reason=length case: the
// budget ran out mid-call, so the arguments are unreplayable. The failure names
// the truncation (not "invalid JSON") so the model retries with a smaller
// payload instead of resending the same oversized one.
func TestFinishReasoningFailsTruncatedCall(t *testing.T) {
	ch := newTestChannel()
	prov := &staticProvider{msg: llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "stop",
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}},
	}}
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: "bash", Internal: true, Description: "Run a command"}, func(event.Event) {})

	msg := llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "length",
		Content: []llm.ContentBlock{{
			Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":"echo hi`,
		}},
	}
	w.mu.Lock()
	w.finishReasoning(context.Background(), "trace1", msg, roundTiming{})

	if n := len(ch.eventsOf("bash")); n != 0 {
		t.Fatalf("truncated call was dispatched: %d bash event(s)", n)
	}
	msgs := w.transcript.Render()
	if len(msgs) != 2 {
		t.Fatalf("transcript = %d messages, want assistant + tool_result: %+v", len(msgs), msgs)
	}
	if got := msgs[0].Content[0].ToolArguments; got != "{}" {
		t.Fatalf("stored tool arguments = %q, want {}", got)
	}
	if !msgs[1].IsError || !strings.Contains(msgs[1].Content[0].Text, "truncated") {
		t.Fatalf("truncated call did not produce a truncation error tool_result: %+v", msgs[1])
	}

	waitCond(t, 2*time.Second, func() bool { return len(ch.eventsOf(TypeReasonEnd)) > 0 }, "follow-up round")
}

// TestFinishReasoningDispatchesCompletedCallInTruncatedRound guards the other
// half of the truncation rule: only the calls whose arguments were cut are
// failed. A call that finished before the budget ran out still dispatches, so
// truncation never throws away work that was already complete.
func TestFinishReasoningDispatchesCompletedCallInTruncatedRound(t *testing.T) {
	ch := newTestChannel()
	prov := &staticProvider{msg: llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "stop",
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}},
	}}
	w := newTestWorker(prov, ch)
	w.Register(baseworker.Extension{Event: "bash", Internal: true, Description: "Run a command"}, func(event.Event) {})

	msg := llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "max_tokens",
		Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":"ls"}`},
			{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash", ToolArguments: `{"cmd":"ec`},
		},
	}
	w.mu.Lock()
	w.finishReasoning(context.Background(), "trace1", msg, roundTiming{})

	if n := len(ch.eventsOf("bash")); n != 1 {
		t.Fatalf("dispatched %d bash event(s), want only the completed call: 1", n)
	}
	msgs := w.transcript.Render()
	if len(msgs) != 3 {
		t.Fatalf("transcript = %d messages, want assistant + 2 tool_results: %+v", len(msgs), msgs)
	}
	if msgs[1].IsError {
		t.Fatalf("completed call was failed: %+v", msgs[1])
	}
	if !msgs[2].IsError || !strings.Contains(msgs[2].Content[0].Text, "truncated") {
		t.Fatalf("cut call did not produce a truncation error tool_result: %+v", msgs[2])
	}
}

// m with a single content block.
func msgImage(role llm.Role, text string) llm.Message {
	return llm.Message{Role: role, Content: imageBlock()}
}

func imageBlock() []llm.ContentBlock {
	return []llm.ContentBlock{{Type: llm.ContentImage, Data: "aGVsbG8=", MIMEType: "image/png"}}
}

func TestSanitizeImagesReplacesImageWithHint(t *testing.T) {
	in := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: "看图"},
			{Type: llm.ContentImage, Data: "aGVsbG8=", MIMEType: "image/png"},
		}},
		msgImage(llm.RoleToolResult, ""),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
	}
	out := sanitizeImages(in)
	if len(out) != 3 {
		t.Fatalf("out len = %d, want 3", len(out))
	}
	// User message: image becomes a hint, text kept.
	user := out[0]
	if user.Content[0].Type != llm.ContentText || user.Content[0].Text != "看图" {
		t.Errorf("user[0] = %+v", user.Content[0])
	}
	if user.Content[1].Type != llm.ContentText || user.Content[1].Text != "[image omitted: the active model does not support image inputs]" {
		t.Errorf("user[1] = %+v", user.Content[1])
	}
	// Tool-result message: image replaced.
	if tr := out[1]; tr.Content[0].Type != llm.ContentText {
		t.Errorf("tool-result[0] = %+v", tr.Content[0])
	}
	// Assistant text untouched.
	if as := out[2]; as.Content[0].Type != llm.ContentText || as.Content[0].Text != "ok" {
		t.Errorf("assistant = %+v", as.Content[0])
	}
	// The input slice must be left untouched.
	if in[0].Content[1].Type != llm.ContentImage {
		t.Error("sanitizeImages mutated its input")
	}
}

func TestSanitizeImagesPassesThroughNoImage(t *testing.T) {
	out := sanitizeImages([]llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}},
	})
	if len(out) != 1 || out[0].Content[0].Type != llm.ContentText || len(out[0].Content) != 1 {
		t.Fatalf("out = %+v", out)
	}
}

func TestIsImageInputType(t *testing.T) {
	for _, ok := range []string{"image", "image_input", "image_url", "vision", "multimodal"} {
		if !isImageInputType(ok) {
			t.Errorf("isImageInputType(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"text", "audio", "video"} {
		if isImageInputType(no) {
			t.Errorf("isImageInputType(%q) = true, want false", no)
		}
	}
}

func TestModelSupportsImages(t *testing.T) {
	cases := []struct {
		name   string
		infos  []llm.ProviderInfo
		model  string
		expect bool
	}{
		{
			name: "unknown modalities assume supports",
			infos: []llm.ProviderInfo{{Name: "a", Default: "m1", Models: []string{"m1"},
				ModelDetails: []llm.ModelInfo{{ID: "m1", Name: "m1"}}}},
			model:  "m1",
			expect: true,
		},
		{
			name: "explicit image modality supports",
			infos: []llm.ProviderInfo{{Name: "a", Default: "m1", Models: []string{"m1"},
				ModelDetails: []llm.ModelInfo{{ID: "m1", Name: "m1", InputTypes: []string{"text", "image"}}}}},
			model:  "m1",
			expect: true,
		},
		{
			name: "explicit text-only does not support",
			infos: []llm.ProviderInfo{{Name: "a", Default: "m1", Models: []string{"m1"},
				ModelDetails: []llm.ModelInfo{{ID: "m1", Name: "m1", InputTypes: []string{"text"}}}}},
			model:  "m1",
			expect: false,
		},
		{
			name:   "no provider sources supports",
			infos:  nil,
			model:  "",
			expect: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Declare the sources as the interface type so the "no provider
			// sources" case is a genuine nil interface, not a typed-nil pointer
			// (which the worker's != nil checks would treat as present).
			var sources llm.Binding
			if tc.infos != nil {
				sources = &fakeBinding{infos: tc.infos, provs: map[string]llm.LLMProvider{}, name: "a", model: "m1"}
			}
			w := NewBaseReasonWorker(Config{ID: "r1", Providers: sources, Bus: newTestChannel()})
			if w.providerName == "" {
				w.providerName = "a"
			}
			if tc.model != "" {
				w.providerModel = tc.model
			}
			if got := w.modelSupportsImages(); got != tc.expect {
				t.Errorf("modelSupportsImages() = %v, want %v", got, tc.expect)
			}
		})
	}
}

// TestRoundStampsModel verifies a completed round records the producing model:
// on the assistant message that enters the transcript (provenance survives a
// later provider switch) and in the reason.response meta the UI reads.
func TestRoundStampsModel(t *testing.T) {
	prov := &staticProvider{msg: llm.Message{
		Role: llm.RoleAssistant, StopReason: "stop",
		Usage:   &llm.Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12},
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}},
	}}
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID:            "r1",
		Provider:      prov,
		Bus:           ch,
		Providers:     windowSources(prov, 100000),
		ProviderName:  "p",
		ProviderModel: "m",
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(); cancel() })

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "go", "input_mode": "default"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) > 0
	}, "a completed round")

	var stamped string
	for _, m := range w.Messages() {
		if m.Role == llm.RoleAssistant {
			stamped = m.Model
		}
	}
	if stamped != "m" {
		t.Fatalf("assistant message model = %q, want %q", stamped, "m")
	}

	evb := ch.eventsOf(TypeReasonResponse)
	meta, _ := evb[len(evb)-1].Payload["meta"].(map[string]any)
	usage, _ := meta["usage"].(map[string]any)
	if usage["model"] != "m" {
		t.Fatalf("reason.response meta.usage model = %v, want %q", usage["model"], "m")
	}
	// The response always carries the round's observability numbers: a
	// text-only round dispatched no tool calls, so tool_calls is 0 (the app
	// layer reads that as a terminal round), and duration_ms is present.
	if _, ok := meta["duration_ms"]; !ok {
		t.Fatalf("reason.response meta missing duration_ms: %v", meta)
	}
	if meta["tool_calls"] != 0 {
		t.Fatalf("reason.response meta.tool_calls = %v, want 0 for a text-only round", meta["tool_calls"])
	}

	// reason.end carries the same accounting: the tool calls a round dispatches
	// follow it on the same trace, so this is what lets their cards show the
	// round they came from.
	ends := ch.eventsOf(TypeReasonEnd)
	if len(ends) == 0 {
		t.Fatal("expected a reason.end for the round")
	}
	endMeta, _ := ends[len(ends)-1].Payload["meta"].(map[string]any)
	endUsage, _ := endMeta["usage"].(map[string]any)
	if endUsage["model"] != "m" || endUsage["input_tokens"] != 10 {
		t.Fatalf("reason.end usage = %v, want the round's (model m, input 10)", endMeta["usage"])
	}
}

// TestLateResultDuringReasoningHonoredWhenIdle verifies the deferred-wake fix:
// a late tool result that arrives while a round is in flight is remembered, and
// once that round ends with nothing to wait on (text-only), a follow-up round is
// started so the late result is not silently skipped.
func TestLateResultDuringReasoningHonoredWhenIdle(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	ch := newTestChannel()
	w := newTestWorker(prov, ch)

	// A parked call whose real result comes back late.
	w.requestTracker.Add("workspace", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}})
	w.requestTracker.Park("c1", requesttracker.PreemptCauseInput)

	// The result lands while a round is in flight: it cannot schedule a round
	// then, so it must be queued (not dropped like the old wakeIfIdle did).
	evt := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "done"})
	evt.RequestId = "c1"
	w.mu.Lock()
	w.isReasoning = true
	w.handleToolResult(evt)
	w.isReasoning = false // the in-flight round ends text-only here
	w.mu.Unlock()

	// The round-terminal gate must turn the remembered result into a fresh round.
	w.tryReason(context.Background())
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "follow-up round after a late result deferred mid-round")
}

// TestLateResultWhileToolAwaitedDoesNotPark verifies the other half of the fix:
// if the late result arrives while another tool is still awaited, the mark is
// dropped rather than forced — no round is started, so the awaited tool is not
// parked (no cascade). The tool's own resolution will carry the late result in.
func TestLateResultWhileToolAwaitedDoesNotPark(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	ch := newTestChannel()
	w := newTestWorker(prov, ch)

	// c1 is parked and returns late; c2 is still being awaited.
	w.requestTracker.Add("workspace", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}})
	w.requestTracker.Park("c1", requesttracker.PreemptCauseInput)
	w.requestTracker.Add("workspace", []llm.ContentBlock{{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash"}})

	evt := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "done"})
	evt.RequestId = "c1"
	w.mu.Lock()
	w.handleToolResult(evt)
	w.mu.Unlock()

	w.tryReason(context.Background())

	// c2 is still Pending, so the mark must be dropped: no round, no park.
	w.mu.Lock()
	started := w.isReasoning
	w.mu.Unlock()
	if started {
		t.Fatal("no round should start while another tool is still awaited")
	}
	select {
	case <-prov.started:
		t.Fatal("a round started (would park the awaited tool) — cascade not prevented")
	default:
	}
}
