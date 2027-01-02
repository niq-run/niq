package reason

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/itfs/program"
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

// TestRequestTimeoutArmsRoundTimer verifies an optional request.timeout
// (seconds) arms a transient round timer for that duration and is consumed by
// the reason worker rather than forwarded in the target payload.
func TestRequestTimeoutArmsRoundTimer(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	raw, _ := json.Marshal(map[string]any{
		"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": "ls"}, "timeout": 3,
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
	if got := baseworker.ArgInt(timeouts[0].Payload, "duration_ms", 0); got != 3000 {
		t.Fatalf("timeout duration_ms = %d, want 3000", got)
	}
	bash := ch.eventsOf("bash")
	if len(bash) != 1 {
		t.Fatalf("forwarded bash events = %d, want 1", len(bash))
	}
	if _, leaked := bash[0].Payload["timeout"]; leaked {
		t.Fatalf("timeout leaked into forwarded payload: %#v", bash[0].Payload)
	}
}

// TestRequestTimeoutUsesLongestSyncTimeout verifies one round with multiple
// tool calls arms a single timer with the longest synchronous timeout (seconds);
// async calls are not awaited and do not participate.
func TestRequestTimeoutUsesLongestSyncTimeout(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	makeCall := func(id string, timeoutSec int, async bool) llm.ContentBlock {
		args := map[string]any{"target": "workspace", "event": "bash", "payload": map[string]any{"cmd": id}, "timeout": timeoutSec}
		if async {
			args["async"] = true
		}
		raw, _ := json.Marshal(args)
		return llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: id, ToolName: "request", ToolArguments: string(raw)}
	}
	calls := []llm.ContentBlock{
		makeCall("t1", 1, false),
		makeCall("t2", 5, false),
		makeCall("t3", 9, true),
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

// TestRequestTimeoutValidationFails verifies malformed timeout values are
// rejected locally with an explanatory error and no dispatch or timer.
func TestRequestTimeoutValidationFails(t *testing.T) {
	cases := map[string]any{"zero": 0, "negative": -1, "fractional": 1.5, "string": "1000"}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			ch := newTestChannel()
			prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
			w := newTestWorker(prov, ch)
			w.timerWorkerID = "timer"
			w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

			raw, _ := json.Marshal(map[string]any{"target": "workspace", "event": "bash", "payload": map[string]any{}, "timeout": bad})
			call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "bad-t", ToolName: "request", ToolArguments: string(raw)}
			w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
			w.mu.Lock()
			w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

			if len(ch.eventsOf("bash")) != 0 || len(ch.eventsOf(event.EventType(timeoutTool))) != 0 {
				t.Fatalf("malformed timeout dispatched or armed a timer")
			}
			found := false
			for _, m := range w.transcript.Render() {
				if m.ToolCallID == "bad-t" && m.IsError && strings.Contains(m.Content[0].Text, "timeout") {
					found = true
				}
			}
			if !found {
				t.Fatal("expected an error tool_result mentioning timeout")
			}
		})
	}
}

// TestRequestTimeoutWithMissingPayloadAllowed verifies timeout is accepted
// even when payload is omitted for a zero-argument capability.
func TestRequestTimeoutWithMissingPayloadAllowed(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "forward a call"}, func(event.Event) {})

	raw, _ := json.Marshal(map[string]any{"target": "workspace", "event": "bash", "timeout": 2})
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "mt", ToolName: "request", ToolArguments: string(raw)}
	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{call}, "trace1")

	if len(ch.eventsOf("bash")) != 1 || len(ch.eventsOf(event.EventType(timeoutTool))) != 1 {
		t.Fatalf("missing-payload request with timeout did not dispatch and arm timer")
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
		{"payload non-object string", map[string]any{"target": "workspace", "event": "bash", "payload": `not json`}, "payload must be a JSON object, got string"},
		{"payload array", map[string]any{"target": "workspace", "event": "bash", "payload": []any{"ls"}}, "payload must be a JSON object, got array"},
		{"payload null", map[string]any{"target": "workspace", "event": "bash", "payload": nil}, "payload must be a JSON object, got null"},
		{"multiple wrappers", map[string]any{"target": "workspace", "event": "bash", "params": map[string]any{"command": "ls"}, "arguments": map[string]any{"command": "pwd"}}, `missing "payload" (unexpected key(s): arguments, params)`},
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
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Events: newTestChannel(),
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
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Events: ch,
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
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Events: ch,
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
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Events: newTestChannel(),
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
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Events: ch,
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
			w := NewBaseReasonWorker(Config{ID: "r1", Providers: sources, Events: newTestChannel()})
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
		Events:        ch,
		Providers:     windowSources(prov, 100000),
		ProviderName:  "p",
		ProviderModel: "m",
	})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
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

// ── context_preflight_test.go ──

// seedTranscript appends n messages of roughly size bytes each. The transcript
// caps a single payload (DefaultMaxPayloadBytes), so a large context has to be
// built from several messages.
func seedTranscript(w *BaseReasonWorker, n, size int) {
	for i := 0; i < n; i++ {
		w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("x", size)}},
		}}})
	}
}

// estimatedPrompt totalizes the exact request a worker would send right now:
// the same system prompt, tool definitions and transcript rendering that
// prepareReasoning hands to contextBreakdown.
func estimatedPrompt(t *testing.T, w *BaseReasonWorker) (prompt, transcriptTokens int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	c := &llm.Context{
		SystemPrompt: w.buildInstruction(),
		Messages:     w.transcript.Render(),
		Tools:        w.LLMToolDefs(),
	}
	return sumPromptTokens(w.contextBreakdown(c)), w.transcript.EstimatedTokens()
}

// TestContextPreflightDecisions pins the outcomes of the pre-send check: a
// request that fits is left alone, one whose prompt fits but leaves little for
// the reply is clamped instead of refused, one whose prompt does not fit is
// compressed first, and one that could not fit even after shrinking the
// transcript is reported instead of looped.
func TestContextPreflightDecisions(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Events: newTestChannel()})

	w.mu.Lock()
	// Fits comfortably.
	w.contextWindow = 100000 // hard line = 97000
	over, shrink, cap := w.contextPreflightLocked(80000)
	w.mu.Unlock()
	if over || shrink || cap != 0 {
		t.Fatalf("80000 in a 100000 window: over=%v shrink=%v cap=%d, want false,false,0", over, shrink, cap)
	}

	// The prompt fits, the output reserve does not: clamp, do not compress.
	w.mu.Lock()
	w.contextWindow = 85000 // hard line = 82450
	over, shrink, cap = w.contextPreflightLocked(80000)
	w.mu.Unlock()
	if over || shrink || cap != 2450 {
		t.Fatalf("80000 in a 85000 window: over=%v shrink=%v cap=%d, want false,false,2450", over, shrink, cap)
	}

	// The prompt itself is over the line, and the transcript can still be
	// folded into its tail.
	seedTranscript(w, 12, 20000) // ~60000 tokens
	prompt, transcriptTokens := estimatedPrompt(t, w)
	w.mu.Lock()
	w.contextWindow = prompt // hard line is below the prompt
	over, shrink, cap = w.contextPreflightLocked(prompt)
	w.mu.Unlock()
	if !over || !shrink || cap != 0 {
		t.Fatalf("%d in a %d window with a %d-token transcript: over=%v shrink=%v cap=%d, want true,true,0",
			prompt, prompt, transcriptTokens, over, shrink, cap)
	}

	// Over the line, and the non-transcript part alone (system prompt, tools,
	// minimal output) already exceeds it: compression would be a no-op.
	fresh := NewBaseReasonWorker(Config{ID: "r2", Events: newTestChannel()})
	seedTranscript(fresh, 1, 100)
	fresh.mu.Lock()
	defer fresh.mu.Unlock()
	fresh.contextWindow = 20000 // hard line = 19400
	// 100 tokens left is below the minimal output, and the system prompt + tools
	// + that minimum already exceed the line, so folding the transcript cannot help.
	if over, shrink, cap := fresh.contextPreflightLocked(19300); !over || shrink || cap != 0 {
		t.Fatalf("19300 in a 20000 window with a tiny transcript: over=%v shrink=%v cap=%d, want true,false,0", over, shrink, cap)
	}
}

// TestPreflightClampsOutputCap: a prompt that fits but leaves less than the
// preferred output reserve is sent with a clamped cap, not compressed or
// refused. This is the small-window case (a big system prompt in an 8k window)
// where refusing used to break a perfectly sendable request.
func TestPreflightClampsOutputCap(t *testing.T) {
	w := NewBaseReasonWorker(Config{ID: "r1", Events: newTestChannel(), Provider: &staticProvider{}})
	prompt, _ := estimatedPrompt(t, w)
	w.mu.Lock()
	// The line leaves ~1500 tokens after the prompt: no room for the full
	// reserve, plenty for a reply.
	w.contextWindow = int(float64(prompt+1500) / w.budgetHard)
	limit := int(float64(w.contextWindow) * w.budgetHard)
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req == nil {
		t.Fatal("a fitting prompt must still produce a request")
	}
	if req.Context.MaxTokens == nil {
		t.Fatal("expected the output cap to be clamped")
	}
	cap := *req.Context.MaxTokens
	if cap < preflightMinOutput || cap >= preflightOutputReserve {
		t.Fatalf("clamped cap = %d, want between %d and the %d reserve", cap, preflightMinOutput, preflightOutputReserve)
	}
	if prompt+cap > limit {
		t.Fatalf("prompt %d + cap %d exceeds the line %d", prompt, cap, limit)
	}
}

// TestPreflightCompressesBeforeSending verifies the first request after a
// switch to an undersized model is not shipped to the provider: prepareReasoning
// measures it against the window now in force and requests compression first.
func TestPreflightCompressesBeforeSending(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Events: ch, Provider: &staticProvider{}})
	seedTranscript(w, 12, 20000) // ~60000 tokens, well over the small tail

	prompt, transcriptTokens := estimatedPrompt(t, w)
	nonTranscript := prompt - transcriptTokens
	w.mu.Lock()
	w.tailTokens = 100
	// The window fits the best-case compacted request (non-transcript parts +
	// tail + output reserve) but not the current prompt.
	w.contextWindow = nonTranscript + w.tailTokens + preflightOutputReserve + 10000
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req != nil {
		t.Fatal("an undersized window must not produce a request")
	}
	if w.isReasoning {
		t.Fatal("the aborted round must release the reasoning gate")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 1 {
		t.Fatalf("context.compress events = %d, want 1", got)
	}
}

// TestPreflightHardBudgetYieldsBeforeSending verifies the pre-flight hard
// budget check yields before building/sending a request when the last round's
// actual usage is already over the hard line, even though the local prompt
// estimate would fit.
func TestPreflightHardBudgetYieldsBeforeSending(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Events: ch, Provider: &staticProvider{},
		BudgetSoft: 0.85, BudgetHard: 0.97})
	w.mu.Lock()
	w.contextWindow = 1_000_000
	w.lastUsageTokens = 980_000 // 98% >= hard 97%
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req != nil {
		t.Fatal("hard-budget pre-flight must not produce a request")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 1 {
		t.Fatalf("context.compress events = %d, want 1", got)
	}
	ev := ch.eventsOf(TypeContextCompress)[0]
	if reason, _ := ev.Payload["reason"].(string); reason != string(ReasonPreflight) {
		t.Fatalf("context.compress reason = %q, want %q", reason, ReasonPreflight)
	}
	w.mu.Lock()
	outcome := w.lastAttempt.outcome
	w.mu.Unlock()
	if outcome != attemptCompacting {
		t.Fatalf("lastAttempt = %q, want %q", outcome, attemptCompacting)
	}
}

// TestPreflightIgnoresUsageFromOldCompactionGen verifies an applied compaction
// advances the compaction generation, so usage tagged with the previous
// generation no longer blocks pre-flight (the recorded value is preserved).
func TestPreflightIgnoresUsageFromOldCompactionGen(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Events: ch, Provider: &staticProvider{},
		BudgetSoft: 0.85, BudgetHard: 0.97})
	seedHistory(w, 2)
	w.tailTokens = 1
	w.mu.Lock()
	w.contextWindow = 1_000_000
	w.lastUsageTokens = 980_000
	w.lastUsageCompactionGen = 0
	w.mu.Unlock()

	res := w.foldTranscript(w.transcript.Fork(-1), digestForTest("digest"))
	if !res.Applied {
		t.Fatal("expected the fold to rewrite the transcript")
	}
	w.mu.Lock()
	w.compactionGen = 1 // an applied fold advanced the compaction generation
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req == nil {
		t.Fatal("usage from a previous compaction generation must not block the request")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 0 {
		t.Fatalf("context.compress events = %d, want 0", got)
	}
	w.mu.Lock()
	gotUsage, gotCompGen, current := w.lastUsageTokens, w.lastUsageCompactionGen, w.compactionGen
	w.mu.Unlock()
	if gotUsage != 980_000 || gotCompGen != 0 || current != 1 {
		t.Fatalf("usage state = (%d, compgen %d, current %d), want preserved (980000, 0, 1)",
			gotUsage, gotCompGen, current)
	}
}

// TestPreflightRejectsHopelessWindow verifies a window that cannot fit even a
// fully compacted transcript ends the round with an actionable error instead of
// compressing forever or sending a request that must fail.
func TestPreflightRejectsHopelessWindow(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{ID: "r1", Events: ch, Provider: &staticProvider{}})
	w.mu.Lock()
	w.contextWindow = 500
	w.mu.Unlock()

	_, req := w.prepareReasoning()
	if req != nil {
		t.Fatal("a hopeless window must not produce a request")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 0 {
		t.Fatalf("context.compress events = %d, want 0 (nothing to shrink)", got)
	}
	responses := ch.eventsOf(TypeReasonResponse)
	if len(responses) != 1 {
		t.Fatalf("reason.response events = %d, want 1", len(responses))
	}
	if stop, _ := responses[0].Payload["stop_reason"].(string); stop != string(StopReasonError) {
		t.Fatalf("stop_reason = %q, want error", stop)
	}
	content, _ := responses[0].Payload["content"].([]any)
	if len(content) == 0 || !strings.Contains(content[0].(string), "context window") {
		t.Fatalf("error content = %#v, want it to explain the window", content)
	}
}

// ── prepare_toolargs_test.go ──

// TestPrepareReasoningRepairsLegacyToolCalls verifies a transcript persisted
// before the ingress guard existed cannot wedge the first round after a
// restore: the request carries repaired arguments while the stored transcript
// is left as it was.
func TestPrepareReasoningRepairsLegacyToolCalls(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: `{"cmd":`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "bad"}}},
	}})

	_, req := w.prepareReasoning()
	if req == nil || req.Context == nil || len(req.Context.Messages) != 3 {
		t.Fatalf("request = %+v", req)
	}
	sent := req.Context.Messages[1].Content[0]
	if sent.ToolName != helper.InvalidToolName || sent.ToolArguments != "{}" {
		t.Fatalf("sent call = (%q, %q), want (%q, {})", sent.ToolName, sent.ToolArguments, helper.InvalidToolName)
	}
	stored := w.transcript.Render()[1].Content[0]
	if stored.ToolName != "" || stored.ToolArguments != `{"cmd":` {
		t.Fatalf("stored transcript was rewritten: %+v", stored)
	}
}

// TestPrepareReasoningKeepsValidToolCalls verifies the send-time repair is a
// no-op for a transcript the ingress guard already normalized.
func TestPrepareReasoningKeepsValidToolCalls(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash", ToolArguments: `{"cmd":"ls"}`},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
	}})

	_, req := w.prepareReasoning()
	got := req.Context.Messages[0].Content[0]
	if got.ToolName != "bash" || got.ToolArguments != `{"cmd":"ls"}` {
		t.Fatalf("valid call changed: %+v", got)
	}
}

// ── thinking_broadcast_test.go ──

// TestMetadataOnlyThinkingNotBroadcast verifies a provider thinking block with
// no readable text (only Responses ReasoningID/encrypted metadata or an
// Anthropic signature) stays in the transcript for replay but is not published
// as reason.thinking — otherwise the UI renders an empty thinking card.
func TestMetadataOnlyThinkingNotBroadcast(t *testing.T) {
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop", Content: []llm.ContentBlock{
		{Type: llm.ContentThinking, Text: "", ReasoningID: "rs_1", ReasoningEncryptedContent: "enc"},
		{Type: llm.ContentText, Text: "answer"},
	}}}
	w, ch, _ := startBaseWorker(t, prov)
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hi"})
	waitCond(t, testTimeout, func() bool {
		return ch.hasStopReason("stop")
	}, "round to finish")

	if n := len(ch.eventsOf(TypeReasonThinking)); n != 0 {
		t.Fatalf("metadata-only thinking was broadcast %d time(s); want none", n)
	}
	msgs := w.transcript.Render()
	found := false
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.ContentThinking && b.ReasoningID == "rs_1" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("metadata-only thinking must stay in the transcript for replay: %+v", msgs)
	}
}

// TestVisibleThinkingBroadcast verifies a thinking block with text is still
// published.
func TestVisibleThinkingBroadcast(t *testing.T) {
	prov := &staticProvider{msg: llm.Message{Role: llm.RoleAssistant, StopReason: "stop", Content: []llm.ContentBlock{
		{Type: llm.ContentThinking, Text: "plan"},
		{Type: llm.ContentText, Text: "answer"},
	}}}
	_, ch, _ := startBaseWorker(t, prov)
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hi"})
	waitCond(t, testTimeout, func() bool {
		return ch.hasStopReason("stop")
	}, "round to finish")

	evs := ch.eventsOf(TypeReasonThinking)
	if len(evs) != 1 {
		t.Fatalf("visible thinking events = %d, want 1", len(evs))
	}
	content, _ := evs[0].Payload["content"].([]any)
	if len(content) != 1 || content[0] != "plan" {
		t.Fatalf("thinking content = %#v, want [plan]", content)
	}
}

// ── toolcall_repair_test.go ──

// TestEnsureToolCallIDsAvoidsTranscriptIDsAndDuplicates verifies the worker is
// the single owner of tool-call ids: a model-supplied id that collides with an
// id already in the transcript (or repeats inside the same message) is
// rewritten to a fresh call_<seq>, and the fresh sequence skips taken ids.
func TestEnsureToolCallIDsAvoidsTranscriptIDsAndDuplicates(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	existing := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "call_1", ToolName: "bash"}
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.ContentBlock{existing},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{existing}})

	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "call_1", ToolName: "bash"}, // collides with transcript
		{Type: llm.ContentToolCall, ToolName: "read"},                       // missing
		{Type: llm.ContentToolCall, ToolCallID: "call_1", ToolName: "read"}, // duplicate in message
	}}
	w.ensureToolCallIDs(msg)

	seen := map[string]bool{"call_1": true} // transcript's id is off-limits
	for i, b := range msg.Content {
		if b.Type != llm.ContentToolCall {
			continue
		}
		if b.ToolCallID == "" {
			t.Fatalf("call %d still has an empty id", i)
		}
		if seen[b.ToolCallID] {
			t.Fatalf("call %d id %q collides with an existing/earlier id", i, b.ToolCallID)
		}
		seen[b.ToolCallID] = true
	}
}

// TestPrepareReasoningRepairsSendCopy verifies a structurally damaged live
// transcript (duplicate call ids + results) is repaired in the request copy
// before sending, while the live transcript itself is left untouched.
func TestPrepareReasoningRepairsSendCopy(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "dup", ToolName: "bash", ToolArguments: `{}`}
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.ContentBlock{call, call},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call, call}})

	_, req := w.prepareReasoning()
	if req == nil || req.Context == nil {
		t.Fatal("prepareReasoning returned no request")
	}
	msgs := req.Context.Messages
	if len(msgs) != 3 {
		t.Fatalf("request messages = %d, want 3 (assistant + 2 results)", len(msgs))
	}
	var callIDs []string
	for _, b := range msgs[0].Content {
		if b.Type == llm.ContentToolCall {
			callIDs = append(callIDs, b.ToolCallID)
		}
	}
	if len(callIDs) != 2 || callIDs[0] == "" || callIDs[0] == callIDs[1] {
		t.Fatalf("request call ids = %v, want two distinct non-empty ids", callIDs)
	}
	if msgs[1].ToolCallID != callIDs[0] || msgs[2].ToolCallID != callIDs[1] {
		t.Fatalf("request results = %q,%q, want paired with %v", msgs[1].ToolCallID, msgs[2].ToolCallID, callIDs)
	}

	// The live transcript was not rewritten by the send-time copy repair.
	live := w.transcript.Render()
	if len(live) != 3 || live[0].Content[0].ToolCallID != "dup" {
		t.Fatalf("send-time repair mutated the live transcript: %+v", live)
	}
}

// ── unhandled_test.go ──

// TestUnhandledQueueCounts verifies the queue counts arrivals (not a single
// boolean), urgency is a subset, and consuming it clears both.
func TestUnhandledQueueCounts(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.enqueue()
	w.enqueueUrgent()
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.clearUnhandled()
	cleared := w.hasUnhandled() || w.hasUrgent()
	w.mu.Unlock()

	if !queued || !urgent {
		t.Fatalf("queued=%v urgent=%v, want both true", queued, urgent)
	}
	if cleared {
		t.Fatal("clearUnhandled must empty the queue and its urgency")
	}
}

// TestPrepareReasoningConsumesQueue verifies the request snapshot is the
// consumption point: queued work is gone after it, while work enqueued after
// the snapshot stays for the next round.
func TestPrepareReasoningConsumesQueue(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.enqueue()
	w.enqueueUrgent()
	w.mu.Unlock()

	w.prepareReasoning()

	w.mu.Lock()
	left := w.hasUnhandled() || w.hasUrgent()
	w.enqueue()
	after := w.hasUnhandled()
	w.mu.Unlock()

	if left {
		t.Fatal("the rendered request should have consumed the queued work and its urgency")
	}
	if !after {
		t.Fatal("work arriving after the snapshot must stay queued")
	}
}

// TestRoundOutputAnchoredBeforeMidRoundInput verifies a round's output is
// inserted at the cursor its request was built from, so an input that arrived
// while the round was in flight stays after it. The model must not read the
// output as having been based on content it never saw.
func TestRoundOutputAnchoredBeforeMidRoundInput(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})

	w.prepareReasoning() // cursor = 1 (the request was built from "first")

	w.mu.Lock()
	w.scheduleInput([]llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "mid"}},
	}})
	at := w.roundInsertAt()
	w.mu.Unlock()
	if at == nil {
		t.Fatal("the round should have a valid insertion anchor")
	}

	// Mirror finishReasoning: the assistant output is placed at the anchor.
	w.transcript.Apply(transcript.AssistantOutputPatch{
		Message: llm.Message{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}},
		},
		Before: at,
	})

	got := w.transcript.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3: %+v", len(got), got)
	}
	if got[1].Content[0].Text != "answer" || got[2].Content[0].Text != "mid" {
		t.Fatalf("order = %q, %q, %q; want first, answer, mid",
			got[0].Content[0].Text, got[1].Content[0].Text, got[2].Content[0].Text)
	}
}

// TestFinishReasoningInsertsBeforeMidRoundInput verifies the round's assistant
// message is actually placed at the anchor by finishReasoning, not appended
// after the input that arrived mid-round.
func TestFinishReasoningInsertsBeforeMidRoundInput(t *testing.T) {
	w := newTestWorker(&staticProvider{}, newTestChannel())
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})
	w.prepareReasoning()

	// Simulate a transcript write from an event that arrived mid-round. It is
	// applied directly (not through scheduleInput) so no follow-up round is
	// queued: this test is about ordering, not scheduling.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "mid"}},
	}}})

	w.mu.Lock()
	w.finishReasoning(context.Background(), "trace1", llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "stop",
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}},
	}, roundTiming{})
	// finishReasoning unlocks w.mu internally.

	got := w.transcript.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3: %+v", len(got), got)
	}
	if got[1].Content[0].Text != "answer" || got[2].Content[0].Text != "mid" {
		t.Fatalf("order = %q, %q, %q; want first, answer, mid",
			got[0].Content[0].Text, got[1].Content[0].Text, got[2].Content[0].Text)
	}
}

// TestRoundAnchorInvalidatedByRewrite verifies a compaction rewrite during a
// round invalidates the cursor: the output falls back to append instead of
// being inserted at a position that now means something else.
func TestRoundAnchorInvalidatedByRewrite(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})
	w.prepareReasoning()

	w.tailTokens = 1
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "second"}},
	}}})
	w.foldTranscript(w.transcript.Fork(-1), digestForTest("digest"))

	w.mu.Lock()
	at := w.roundInsertAt()
	w.mu.Unlock()
	if at != nil {
		t.Fatal("a rewritten transcript must invalidate the round anchor")
	}
}

// TestRoundAnchorHonoredDuringCompaction verifies a round built before a
// compaction started keeps its anchor: its output is inserted at the cursor it
// was built from, and the compaction's fence keeps that region intact.
func TestRoundAnchorHonoredDuringCompaction(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})
	w.prepareReasoning() // cursor 1

	// A new input lands after the request was built; the in-flight round will
	// insert its output at cursor 1, so a compaction must not fold past it.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "second"}},
	}}})
	w.mu.Lock()
	w.compaction = &compaction{fork: w.transcript.Fork(w.roundCursor)}
	at := w.roundInsertAt()
	fork := w.compaction.fork
	w.compaction = nil
	w.mu.Unlock()

	if at == nil || *at != 1 {
		t.Fatalf("the round's anchor must be honored during a compaction, got %v", at)
	}
	if fork.Safe() != 1 {
		t.Fatalf("the fence must stop at the round cursor, got %d", fork.Safe())
	}
}

// TestScheduleInputDuringReasoningSchedulesFollowup verifies the gentle sibling
// of the late-result case: a schedule-mode input that arrives while a round is
// streaming is queued, and when that round ends text-only the gate opens a
// follow-up for it. It must not be urgent (no pending tool is parked).
func TestScheduleInputDuringReasoningSchedulesFollowup(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, _ := startBaseWorker(t, prov)

	// Start a round and hold it in flight.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{
		"text": "hello", "input_mode": "append",
	})
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "the first round to start")

	// A schedule input arrives mid-round: queued, not urgent.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{
		"text": "later", "input_mode": "schedule",
	})
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.hasUnhandled() && !w.hasUrgent()
	}, "the schedule input to queue without urgency")

	// End the first round text-only. The gate must open a follow-up for the
	// queued input.
	close(prov.release)
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonStart)) >= 2
	}, "a follow-up round after the text-only end")
}

// TestToolResultsOpenRoundOnlyAfterLastPending verifies a tool result is queued
// immediately but the gate waits for the last Pending call, then opens.
func TestToolResultsOpenRoundOnlyAfterLastPending(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, newTestChannel())

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
		{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash"},
	}
	w.mu.Lock()
	w.requestTracker.Add("workspace", calls)
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.mu.Unlock()

	result := func(id string) event.Event {
		evt := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "ok"})
		evt.RequestId = id
		return evt
	}

	w.mu.Lock()
	w.handleToolResult(result("c1"))
	w.mu.Unlock()
	w.tryReason(context.Background())
	w.mu.Lock()
	started := w.isReasoning
	w.mu.Unlock()
	if started {
		t.Fatal("a round must not open while another call is still Pending")
	}

	w.mu.Lock()
	w.handleToolResult(result("c2"))
	w.mu.Unlock()
	w.tryReason(context.Background())
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "round after the last pending tool result")
}

// TestRestartLateResultQueuesFollowup verifies the original park cause is
// authoritative: restart-parked late results are handled (unlike abort), so a
// restarted worker no longer silently ignores them.
func TestRestartLateResultQueuesFollowup(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, newTestChannel())

	w.mu.Lock()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.requestTracker.ParkAll(requesttracker.PreemptCauseRestart)
	w.mu.Unlock()

	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "out"})
	late.RequestId = "c1"
	w.mu.Lock()
	w.handleToolResult(late)
	queued := w.hasUnhandled()
	w.mu.Unlock()
	if !queued {
		t.Fatal("a restart late result must be queued")
	}

	w.tryReason(context.Background())
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "round after a restart late result")
}

// TestAbortDropsUnhandledQueue verifies abort clears the queued intent while
// still recording the abort note in the transcript (the note is not work).
func TestAbortDropsUnhandledQueue(t *testing.T) {
	w := newTestWorker(&staticProvider{}, newTestChannel())
	w.mu.Lock()
	w.enqueueUrgent()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.mu.Unlock()

	w.mu.Lock()
	w.handleAbort(event.New(event.TypeWorkerAbort, "swarm", map[string]any{}))
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.mu.Unlock()

	if queued || urgent {
		t.Fatalf("abort must drop queued work: queued=%v urgent=%v", queued, urgent)
	}
	found := false
	for _, m := range w.transcript.Render() {
		for _, b := range m.Content {
			if b.Type == llm.ContentText && strings.Contains(b.Text, "reasoning was aborted") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("abort note missing from the transcript")
	}
}

// TestScheduleInputQueuesWithoutUrgent verifies the gentle input mode queues
// work but does not open a round while a tool is still awaited.
func TestScheduleInputQueuesWithoutUrgent(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.scheduleInput([]llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "later"}},
	}})
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.mu.Unlock()

	if !queued || urgent {
		t.Fatalf("schedule input: queued=%v urgent=%v, want queued and not urgent", queued, urgent)
	}
}

// TestTryReasonQueuesContextEdit verifies a completed context edit is treated
// as unhandled work and opens a round.
func TestTryReasonQueuesContextEdit(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, newTestChannel())

	w.TryReason(context.Background())

	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "round after a context edit")
}

// TestBudgetReminderQueuesFollowup verifies the inline soft-budget reminder is
// queued (so a text-only round does not end with it unseen).
func TestBudgetReminderQueuesFollowup(t *testing.T) {
	prov := &summarizeProvider{summarized: "unused"}
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Events: newTestChannel(),
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97})

	w.mu.Lock()
	w.handleContextBudget(context.Background(), llm.Message{
		Usage: &llm.Usage{InputTokens: 900, OutputTokens: 10},
	})
	queued := w.hasUnhandled()
	w.mu.Unlock()

	if !queued {
		t.Fatal("a soft-budget reminder should queue a follow-up round")
	}
}

func TestPreviewToolArgs(t *testing.T) {
	if got := previewToolArgs(""); got != `""` {
		t.Fatalf("previewToolArgs(empty) = %s", got)
	}
	if got := previewToolArgs("bad"); got != `"bad"` {
		t.Fatalf("previewToolArgs(short) = %s", got)
	}
	long := strings.Repeat("x", toolArgsPreviewLimit+50)
	got := previewToolArgs(long)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) > toolArgsPreviewLimit+5 {
		t.Fatalf("previewToolArgs(long) = %q (runes=%d)", got, len([]rune(got)))
	}
}

// TestContextBreakdownParts verifies the round's prompt is attributed to the
// system prompt, the applied programs, the tool definitions (by provider) and
// the transcript's message kinds, and that the wire form is rescaled so the
// parts add up to the reported token counts.
func TestContextBreakdownParts(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.programs.Applied = []program.Program{
		instrProgram("rule", strings.Repeat("rule ", 50)),
		playbookProgram("pb", "a procedure"),
	}
	w.Register(baseworker.Extension{Event: TypeMessage, Internal: true, Description: "send a note"}, func(event.Event) {})
	w.Register(baseworker.Extension{Event: TypeRequest, Internal: true, Description: "request"}, func(event.Event) {})
	w.Register(baseworker.Extension{Event: TypeRunProgram, Internal: true, Description: "run a script"}, func(event.Event) {})
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("u", 400)}}},
	}})
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: strings.Repeat("t", 400)},
			{Type: llm.ContentText, Text: strings.Repeat("a", 400)},
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "message", ToolArguments: `{"code":"x"}`},
		},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "message"},
	}})
	w.transcript.Apply(transcript.ToolResultPatch{CallID: "c1", Name: "message",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("r", 400)}}})

	_, _ = w.prepareReasoning()

	got := make(map[string]int, len(w.roundBreakdown))
	for _, s := range w.roundBreakdown {
		got[s.Key] = s.Tokens
	}
	// Every part of the prompt must be attributed.
	for _, key := range []string{
		breakdownSystem,
		breakdownProgramInstructions,
		breakdownProgramPlaybooks,
		breakdownToolsBuiltin,
		breakdownMessagesUser,
		breakdownMessagesAssistant,
		breakdownMessagesToolCalls,
		breakdownMessagesToolResults,
		breakdownMessagesThinking,
	} {
		if got[key] <= 0 {
			t.Errorf("section %q missing from breakdown: %+v", key, got)
		}
	}

	// The wire form is rescaled to the reported usage and sums exactly to it.
	meta := usageMeta(llm.Message{Usage: &llm.Usage{
		InputTokens: 1000, OutputTokens: 100, TotalTokens: 1100,
	}}, 100000, w.roundBreakdown)
	raw, ok := meta["breakdown"].([]map[string]any)
	if !ok || len(raw) == 0 {
		t.Fatalf("breakdown missing from usage meta: %+v", meta)
	}
	sum := 0
	var sawOutput bool
	for _, s := range raw {
		n, _ := s["tokens"].(int)
		sum += n
		if s["key"] == "output" {
			sawOutput = true
		}
	}
	if !sawOutput {
		t.Error("breakdown should carry the round's generated tokens as its output segment")
	}
	if sum != 1100 {
		t.Errorf("breakdown sums to %d, want the reported total 1100: %+v", sum, raw)
	}
}

// TestContextBreakdownSchemaSources verifies capability schemas delivered as
// messages are split by how they arrived: preloaded before the first round vs
// discovered by an agentic worker.discover call later. Neither belongs to the
// user-input bucket.
func TestContextBreakdownSchemaSources(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	entries := []map[string]any{{"event": "search", "desc": "find peers"}}
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		preloadMessage("program", entries),
		preloadMessage("directory", entries),
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("u", 400)}}},
	}})
	// An agentic discover call: the request tool forwards worker.discover, and
	// its reply lands as the call's tool result.
	call := llm.ContentBlock{
		Type: llm.ContentToolCall, ToolCallID: "d1", ToolName: string(TypeRequest),
		ToolArguments: `{"target":"directory","event":"worker.discover","payload":{}}`,
	}
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.ContentBlock{call},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
	w.transcript.Apply(transcript.ToolResultPatch{CallID: "d1", Name: string(TypeRequest),
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("s", 400)}}})

	_, _ = w.prepareReasoning()

	got := make(map[string]int, len(w.roundBreakdown))
	for _, s := range w.roundBreakdown {
		got[s.Key] = s.Tokens
	}
	for _, key := range []string{breakdownToolsPreloaded, breakdownToolsDiscovered} {
		if got[key] <= 0 {
			t.Errorf("section %q missing from breakdown: %+v", key, got)
		}
	}
	// Only the 400-byte user message belongs here; the schemas must not inflate
	// it.
	if got[breakdownMessagesUser] > 150 {
		t.Errorf("schemas leaked into %s: %+v", breakdownMessagesUser, got)
	}
}

// TestRequestToolArgumentNormalization verifies common generalized-request
// shape drift is repaired before validation: flat args, wrapper aliases, the
// request-as-event spelling, and JSON-object string payloads all dispatch.
func TestRequestToolArgumentNormalization(t *testing.T) {
	cases := []struct {
		name  string
		args  map[string]any
		want  map[string]any
		async bool
	}{
		{
			name: "flat args",
			args: map[string]any{"target": "workspace", "event": "bash", "command": "ls"},
			want: map[string]any{"command": "ls"},
		},
		{
			name: "request object wrapper",
			args: map[string]any{"target": "workspace", "event": "bash", "request": map[string]any{"command": "ls"}},
			want: map[string]any{"command": "ls"},
		},
		{
			name: "params wrapper",
			args: map[string]any{"target": "workspace", "event": "bash", "params": map[string]any{"command": "ls"}},
			want: map[string]any{"command": "ls"},
		},
		{
			name: "arguments wrapper",
			args: map[string]any{"target": "workspace", "event": "bash", "arguments": map[string]any{"command": "ls"}},
			want: map[string]any{"command": "ls"},
		},
		{
			name: "request string as event",
			args: map[string]any{"target": "workspace", "request": "bash", "payload": map[string]any{"command": "ls"}},
			want: map[string]any{"command": "ls"},
		},
		{
			name: "payload JSON string",
			args: map[string]any{"target": "workspace", "event": "bash", "payload": `{"command":"ls"}`},
			want: map[string]any{"command": "ls"},
		},
		{
			name: "wrapper plus flat key",
			args: map[string]any{"target": "workspace", "event": "bash", "params": map[string]any{"command": "ls"}, "cwd": "/tmp"},
			want: map[string]any{"command": "ls", "cwd": "/tmp"},
		},
		{
			name: "request event plus flat args",
			args: map[string]any{"target": "workspace", "request": "bash", "command": "ls"},
			want: map[string]any{"command": "ls"},
		},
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

			events := ch.eventsOf("bash")
			if len(events) != 1 {
				t.Fatalf("bash events = %d, want 1 (args=%s)", len(events), raw)
			}
			if events[0].Payload == nil {
				t.Fatalf("bash payload = nil, want %v", tc.want)
			}
			for k, want := range tc.want {
				if got := events[0].Payload[k]; got != want {
					t.Fatalf("payload[%q] = %v, want %v (full=%+v)", k, got, want, events[0].Payload)
				}
			}
			if len(events[0].Payload) != len(tc.want) {
				t.Fatalf("payload = %+v, want exactly %+v", events[0].Payload, tc.want)
			}
			if invalid := ch.eventsOf(TypeReasonInvalidToolCall); len(invalid) != 0 {
				t.Fatalf("normalized request emitted invalid_tool_call: %+v", invalid)
			}
		})
	}
}
