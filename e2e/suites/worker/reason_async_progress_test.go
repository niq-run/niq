//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

// TestE2EAsyncBashProgressReachesTranscript exercises the async progress path
// end to end: a scripted model dispatches bash with async=true, the workspace
// publishes one request.progressed after its 3s aggregation window, and the
// reason worker converts that into a user message that reaches a later model
// request. The final request.completed still arrives as a late async result.
func TestE2EAsyncBashProgressReachesTranscript(t *testing.T) {
	t.Parallel()
	args := `{"target":"ws","event":"bash","payload":{"command":"echo tick-1; sleep 2; echo tick-2; sleep 2; echo tick-3","timeout":10},"async":true}`
	stub := harness.NewToolScriptStub(t, []harness.ToolScript{{
		ToolName: "request", ArgsJSON: args,
	}}, "ok")

	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "asyncprogress"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	stream := g.Watch(t, project, "")
	g.SendTextInput(t, project, "niq", "start background bash")

	inv := stream.Await(t, "async bash invocation", 30*time.Second, func(evt event.Event) bool {
		return evt.Type == "bash" && evt.RequestId == "call_1"
	})
	if !inv.Async {
		t.Fatalf("async invocation should carry Event.Async: %+v", inv)
	}

	// 3s window from first output: tick-1 (immediate) + tick-2 (after 2s).
	prog := stream.Await(t, "workspace bash progress", 30*time.Second, func(evt event.Event) bool {
		if evt.Type != event.TypeRequestProgressed || evt.RequestId != "call_1" {
			return false
		}
		text, _ := evt.Payload["text"].(string)
		return strings.Contains(text, "tick-1") && strings.Contains(text, "tick-2")
	})
	if prog.Transient {
		t.Fatalf("progress event should be durable process info, not transient: %+v", prog)
	}
	if prog.Async {
		t.Fatalf("progress reply must not echo async: %+v", prog)
	}
	for _, forbidden := range []string{"progress", "total", "partial"} {
		if _, ok := prog.Payload[forbidden]; ok {
			t.Fatalf("progress payload carries structured %q: %#v", forbidden, prog.Payload)
		}
	}

	completed := stream.Await(t, "async bash completion", 30*time.Second, func(evt event.Event) bool {
		return evt.Type == event.TypeRequestCompleted && evt.RequestId == "call_1"
	})
	if completed.Async {
		t.Fatalf("completion reply must not echo async: %+v", completed)
	}

	harness.WaitFor(t, "reason transcript to receive async progress", 30*time.Second, func() bool {
		for _, req := range stub.Requests() {
			raw, _ := json.Marshal(req)
			body := string(raw)
			if strings.Contains(body, "[async task progress]") && strings.Contains(body, "call_1") && strings.Contains(body, "tick-1") {
				return true
			}
		}
		return false
	})

	harness.WaitFor(t, "final late async result to reach a model request", 30*time.Second, func() bool {
		for _, req := range stub.Requests() {
			raw, _ := json.Marshal(req)
			if strings.Contains(string(raw), "Async tool call call_1 (request) returned late") {
				return true
			}
		}
		return false
	})
}
