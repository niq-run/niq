package acp

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/contract"
)

func decodeUpdate(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var frame struct {
		Method string `json:"method"`
		Params struct {
			SessionID string         `json:"sessionId"`
			Update    map[string]any `json:"update"`
		} `json:"params"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &frame); err != nil {
		t.Fatalf("decode %s: %v", buf.String(), err)
	}
	if frame.Method != "session/update" || frame.Params.SessionID != "demo:r" {
		t.Fatalf("frame = %s", buf.String())
	}
	buf.Reset()
	return frame.Params.Update
}

func TestToolCallAndUpdateTranslation(t *testing.T) {
	var buf bytes.Buffer
	srv := &server{tr: newTransport(strings.NewReader(""), &buf), log: log.New(io.Discard, "", 0)}
	sess := &session{id: "demo:r", srv: srv, workerID: "r", turnStarted: true, trace: "t1"}

	sess.handleEvent(contract.Event{
		Type: "ide.read_text_file", WorkerID: "r", TargetWorkerID: "ide",
		RequestID: "call1", TraceID: "t1",
		Payload: map[string]any{"path": "/tmp/x"},
	})
	call := decodeUpdate(t, &buf)
	if call["sessionUpdate"] != "tool_call" || call["toolCallId"] != "t1:call1" {
		t.Fatalf("tool_call = %v", call)
	}
	if call["kind"] != "read" || call["status"] != "pending" {
		t.Fatalf("tool_call kind/status = %v", call)
	}
	if call["title"] != "ide.read_text_file → ide" {
		t.Fatalf("tool_call title = %v", call["title"])
	}
	locs, _ := call["locations"].([]any)
	if len(locs) != 1 || locs[0].(map[string]any)["path"] != "/tmp/x" {
		t.Fatalf("tool_call locations = %v", call["locations"])
	}

	sess.handleEvent(contract.Event{
		Type: "request.completed", WorkerID: "ide", TargetWorkerID: "r",
		RequestID: "call1", TraceID: "t1",
		Payload: map[string]any{"content": "file body"},
	})
	update := decodeUpdate(t, &buf)
	if update["sessionUpdate"] != "tool_call_update" || update["toolCallId"] != "t1:call1" {
		t.Fatalf("tool_call_update = %v", update)
	}
	if update["status"] != "completed" {
		t.Fatalf("tool_call_update status = %v", update["status"])
	}
	raw, _ := update["rawOutput"].(map[string]any)
	if raw["content"] != "file body" {
		t.Fatalf("rawOutput = %v", update["rawOutput"])
	}
	content, _ := update["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("content = %v", update["content"])
	}
	inner, _ := content[0].(map[string]any)["content"].(map[string]any)
	if inner["text"] != "file body" {
		t.Fatalf("content text = %v", inner)
	}
}

func TestToolKind(t *testing.T) {
	cases := map[string]string{
		"ide.read_text_file":  "read",
		"ide.write_text_file": "edit",
		"ide.exec":            "execute",
		"workspace.search":    "search",
		"workspace.delete":    "delete",
		"run_program":         "execute",
		"timer.set":           "other",
	}
	for name, want := range cases {
		if got := toolKind(name); got != want {
			t.Fatalf("toolKind(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestToolArgsSummary pins the tool card's visible content: the invocation's
// arguments must reach the editor as a content block (editors render content,
// not rawInput), with a run's script getting the friendlier raw form.
func TestToolArgsSummary(t *testing.T) {
	if got := toolArgsSummary(map[string]any{}); got != "" {
		t.Fatalf("empty payload summary = %q", got)
	}
	run := map[string]any{"source": "print(1+1)"}
	if got := toolArgsSummary(run); got != "print(1+1)" {
		t.Fatalf("run summary = %q", got)
	}
	req := map[string]any{"target": "directory", "query": ""}
	if got := toolArgsSummary(req); got == "" || !strings.Contains(got, `"target":"directory"`) {
		t.Fatalf("request summary = %q", got)
	}
	huge := map[string]any{"source": strings.Repeat("x", 3000)}
	got := toolArgsSummary(huge)
	if len(got) > 2100 || !strings.Contains(got, "truncated") {
		t.Fatalf("huge source not truncated: len=%d", len(got))
	}
}

// TestSendToolCallCarriesContent asserts the outgoing tool_call frame carries
// the args as a content block, so the editor shows what the tool was invoked
// with (editors render content, not rawInput).
func TestSendToolCallCarriesContent(t *testing.T) {
	var buf bytes.Buffer
	srv := &server{tr: newTransport(strings.NewReader(""), &buf), log: log.New(io.Discard, "", 0)}
	srv.sendToolCall("demo:r", contract.Event{
		Type: "run", WorkerID: "r", TargetWorkerID: "program",
		RequestID: "call9", TraceID: "t1",
		Payload: map[string]any{"source": "print(1+1)"},
	})
	update := decodeUpdate(t, &buf)
	if update["sessionUpdate"] != "tool_call" {
		t.Fatalf("update = %v", update["sessionUpdate"])
	}
	if update["rawInput"] == nil {
		t.Fatal("rawInput missing")
	}
	content, _ := update["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("content blocks = %d, want 1", len(content))
	}
	cb := content[0].(map[string]any)["content"].(map[string]any)
	if cb["text"] != "print(1+1)" {
		t.Fatalf("content text = %q", cb["text"])
	}
}

// TestToolUpdateCarriesCardMetadata pins the merge contract: editors reset
// every omitted field on tool_call_update, so the update must carry the
// recorded title/kind/rawInput back — otherwise the card collapses to a bare
// "Tool" showing only the result.
func TestToolUpdateCarriesCardMetadata(t *testing.T) {
	var buf bytes.Buffer
	srv := &server{tr: newTransport(strings.NewReader(""), &buf), log: log.New(io.Discard, "", 0), sessions: map[string]*session{}}
	sess := &session{id: "demo:r", srv: srv, workerID: "r", turnStarted: true, trace: "t1"}
	srv.sessions[sess.id] = sess

	srv.sendToolCall(sess.id, contract.Event{
		Type: "run", WorkerID: "r", TargetWorkerID: "program",
		RequestID: "call7", TraceID: "t1",
		Payload: map[string]any{"source": "print(2+2)"},
	})
	call := decodeUpdate(t, &buf)
	// A program run stays a plain tool call (kind "other" so Zed does not
	// render it as a Run Command shell) whose invocation parameter is the
	// script itself.
	if call["title"] != "run → program" || call["kind"] != "other" {
		t.Fatalf("tool_call title/kind = %v/%v", call["title"], call["kind"])
	}
	if call["rawInput"] != "print(2+2)" {
		t.Fatalf("rawInput = %v, want the script as the parameter", call["rawInput"])
	}

	srv.sendToolUpdate(sess.id, contract.Event{
		Type: "request.completed", WorkerID: "program", TargetWorkerID: "r",
		RequestID: "call7", TraceID: "t1",
		Payload: map[string]any{"result": "4"},
	})
	update := decodeUpdate(t, &buf)
	if update["sessionUpdate"] != "tool_call_update" {
		t.Fatalf("update = %v", update["sessionUpdate"])
	}
	if update["title"] != "run → program" || update["kind"] != "other" {
		t.Fatalf("update lost the card title/kind: %v/%v", update["title"], update["kind"])
	}
	if update["rawInput"] != "print(2+2)" {
		t.Fatalf("update lost rawInput: %v", update["rawInput"])
	}
	if ri, ok := update["rawInput"].(map[string]any); !ok || ri["source"] != "print(2+2)" {
		t.Fatalf("update lost rawInput: %v", update["rawInput"])
	}

	// The card metadata is dropped when the turn ends.
	sess.dropToolCards("t1")
	if _, known := sess.toolCardMeta("t1:call7"); known {
		t.Fatal("card metadata survived the turn")
	}
}
