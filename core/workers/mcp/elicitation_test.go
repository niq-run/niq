package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/niq-run/niq/core/itfs/event"
)

func TestElicitationApprovalFlow(t *testing.T) {
	ch := &captureChannel{}
	w := New(WorkerConfig{ID: "mcp", Events: ch, Approver: "approver-w"})

	ctx := withElicitMeta(context.Background(), elicitMeta{
		Server: "github", Tool: "deploy", Origin: "reason", CallID: "mcp-call-1", Trace: "trace-1",
	})
	req := &mcp.ElicitRequest{Params: &mcp.ElicitParams{
		Mode:    "form",
		Message: "Approve deploy?",
		RequestedSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ticket": map[string]any{"type": "string"},
			},
			"required": []any{"ticket"},
		},
	}}
	type outcome struct {
		res *mcp.ElicitResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := w.handleElicit(ctx, req)
		done <- outcome{res, err}
	}()

	var approvalReq sentEvent
	waitFor(t, "approval.request", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.Type == event.TypeElicitationRequest {
				approvalReq = s
				return true
			}
		}
		return false
	})
	if approvalReq.Event.OriginWorkerID != "reason" || approvalReq.Event.ParentRequestID != "mcp-call-1" {
		t.Fatalf("mcp approval attribution = origin %q parent %q, want reason/mcp-call-1", approvalReq.Event.OriginWorkerID, approvalReq.Event.ParentRequestID)
	}
	if len(approvalReq.Targets) != 1 || approvalReq.Targets[0] != "approver-w" {
		t.Fatalf("approval target = %v, want configured approver", approvalReq.Targets)
	}
	p := approvalReq.Event.Payload
	ctxMap, _ := p["context"].(map[string]any)
	if p["mode"] != "form" || p["purpose"] != "mcp.elicitation" || p["message"] != "Approve deploy?" ||
		ctxMap["action"] != "mcp.elicitation" || ctxMap["server"] != "github" || ctxMap["tool"] != "deploy" || ctxMap["origin"] != "reason" {
		t.Fatalf("elicitation payload = %#v", p)
	}
	if _, ok := p["requested_schema"].(map[string]any); !ok {
		t.Fatalf("requested_schema missing: %#v", p["requested_schema"])
	}
	requestID, _ := ctxMap["request_id"].(string)
	if requestID == "" || requestID != approvalReq.Event.RequestId {
		t.Fatalf("request_id = %q, event RequestId = %q", requestID, approvalReq.Event.RequestId)
	}
	reply, _ := ctxMap["reply"].(map[string]any)
	if reply["event"] != string(event.TypeElicitationResponse) || reply["target"] != "mcp" {
		t.Fatalf("reply hint = %#v", reply)
	}

	// A non-approver cannot resolve the pending elicitation.
	intruder := event.New(event.TypeElicitationResponse, "intruder", map[string]any{"action": "accept"})
	intruder.RequestId = approvalReq.Event.RequestId
	w.handleElicitationResponse(context.Background(), intruder)
	select {
	case o := <-done:
		t.Fatalf("intruder resolved elicitation: %+v", o)
	case <-time.After(50 * time.Millisecond):
	}

	// The configured approver's plain directed reply resolves it.
	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{
		"action":  "accept",
		"content": map[string]any{"ticket": "INC-42"},
	})
	decision.RequestId = approvalReq.Event.RequestId
	w.handleElicitationResponse(context.Background(), decision)
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("handleElicit error: %v", o.err)
		}
		if o.res == nil || o.res.Action != "accept" || o.res.Content["ticket"] != "INC-42" {
			t.Fatalf("ElicitResult = %+v, want accept + content", o.res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for elicitation result")
	}

	// Decline maps to ElicitResult action=decline.
	done2 := make(chan outcome, 1)
	go func() {
		res, err := w.handleElicit(ctx, &mcp.ElicitRequest{Params: &mcp.ElicitParams{Mode: "url", Message: "Open URL?", URL: "https://example.com/connect"}})
		done2 <- outcome{res, err}
	}()
	var approval2 sentEvent
	waitFor(t, "second approval.request", func() bool {
		all := ch.snapshot()
		for i := len(all) - 1; i >= 0; i-- {
			if all[i].Event.Type == event.TypeElicitationRequest && all[i].Event.ID != approvalReq.Event.ID {
				approval2 = all[i]
				return true
			}
		}
		return false
	})
	if approval2.Event.Payload["url"] != "https://example.com/connect" {
		t.Fatalf("url mode payload = %#v", approval2.Event.Payload)
	}
	// Capability-call decision form carries request_id and gets an ack reply.
	capDecision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{
		"request_id": approval2.Event.RequestId,
		"action":     "decline",
	})
	capDecision.RequestId = "cap-call-1"
	w.handleElicitationResponse(context.Background(), capDecision)
	select {
	case o := <-done2:
		if o.err != nil || o.res == nil || o.res.Action != "decline" {
			t.Fatalf("declined elicitation = %+v, %+v", o.res, o.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for declined elicitation")
	}
	waitFor(t, "capability decision ack", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "cap-call-1" && s.Event.Type == event.TypeRequestCompleted {
				return true
			}
		}
		return false
	})

	// No approver: the flow is disabled and immediately declines.
	noApprover := New(WorkerConfig{ID: "mcp", Events: &captureChannel{}})
	res, err := noApprover.handleElicit(context.Background(), req)
	if err != nil || res == nil || res.Action != "decline" {
		t.Fatalf("no-approver elicitation = %+v, %v; want decline", res, err)
	}
}

func TestApproverGoneDeclinesPendingElicitation(t *testing.T) {
	ch := &captureChannel{}
	w := New(WorkerConfig{ID: "mcp", Events: ch, Approver: "approver-w"})
	done := make(chan *mcp.ElicitResult, 1)
	go func() {
		res, _ := w.handleElicit(context.Background(), &mcp.ElicitRequest{
			Params: &mcp.ElicitParams{Mode: "form", Message: "Approve?"},
		})
		done <- res
	}()
	waitFor(t, "approval.request", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.Type == event.TypeElicitationRequest {
				return true
			}
		}
		return false
	})
	w.onWorkerGone("approver-w")
	select {
	case res := <-done:
		if res == nil || res.Action != "decline" {
			t.Fatalf("result after approver gone = %+v, want decline", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending elicitation hung after approver gone")
	}
}

func TestApproverSet(t *testing.T) {
	var patches []map[string]any
	ch := &captureChannel{}
	w := New(WorkerConfig{
		ID: "mcp", Events: ch, Approver: "user",
		PatchConfig: func(patch map[string]any) error {
			patches = append(patches, patch)
			return nil
		},
	})
	call := func(caller, target string, callID string) {
		evt := event.New(evtApproverSet, caller, map[string]any{"approver": target})
		evt.RequestId = callID
		w.handleApproverSet(context.Background(), evt)
	}
	findReply := func(callID string) (event.EventType, map[string]any) {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == callID {
				if s.Event.Type == event.TypeRequestCompleted || s.Event.Type == event.TypeRequestFailed {
					return s.Event.Type, s.Event.Payload
				}
			}
		}
		return "", nil
	}

	call("other", "auto", "set-1")
	typ, payload := findReply("set-1")
	if typ != event.TypeRequestFailed || !strings.Contains(payload["error"].(string), "only the current approver") {
		t.Fatalf("non-approver set reply = %v %v", typ, payload)
	}
	call("user", "mcp", "set-2")
	typ, payload = findReply("set-2")
	if typ != event.TypeRequestFailed || !strings.Contains(payload["error"].(string), "own approver") {
		t.Fatalf("self approver set reply = %v %v", typ, payload)
	}
	call("user", "auto", "set-3")
	typ, payload = findReply("set-3")
	if typ != event.TypeRequestCompleted || payload["approver"] != "auto" {
		t.Fatalf("approver set reply = %v %v", typ, payload)
	}
	if len(patches) != 1 || patches[0]["approver"] != "auto" {
		t.Fatalf("patches = %#v", patches)
	}
	if got := w.approverID(); got != "auto" {
		t.Fatalf("approver = %q, want auto", got)
	}
	// Explicit empty disables and is persisted verbatim.
	call("auto", "", "set-4")
	typ, payload = findReply("set-4")
	if typ != event.TypeRequestCompleted || payload["approver"] != "" {
		t.Fatalf("disable reply = %v %v", typ, payload)
	}
	if len(patches) != 2 || patches[1]["approver"] != "" || w.approverID() != "" {
		t.Fatalf("disable patches = %#v approver=%q", patches, w.approverID())
	}

	// A failed declaration write rolls the in-memory role back.
	fail := New(WorkerConfig{
		ID: "mcp", Events: &captureChannel{}, Approver: "user",
		PatchConfig: func(map[string]any) error { return errors.New("store down") },
	})
	evt := event.New(evtApproverSet, "user", map[string]any{"approver": "auto"})
	evt.RequestId = "set-fail"
	fail.handleApproverSet(context.Background(), evt)
	if got := fail.approverID(); got != "user" {
		t.Fatalf("approver after failed write = %q, want user", got)
	}
}

func TestToolCallElicitationRoundTrip(t *testing.T) {
	var mu sync.Mutex
	var retried string
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "deploy",
		Description: "deploy something",
		InputSchema: map[string]any{"type": "object"},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if len(req.Params.InputResponses) == 0 {
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{
					"confirm": &mcp.ElicitParams{
						Mode:    "form",
						Message: "Approve deploy?",
						RequestedSchema: map[string]any{
							"type": "object",
							"properties": map[string]any{
								"ticket": map[string]any{"type": "string"},
							},
							"required": []any{"ticket"},
						},
					},
				},
				RequestState: "awaiting-approval",
			}, nil
		}
		raw, _ := json.Marshal(req.Params.InputResponses)
		mu.Lock()
		retried = string(raw)
		mu.Unlock()
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "deployed"}},
		}, nil
	})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer ts.Close()

	ch := &captureChannel{}
	w := New(WorkerConfig{
		ID: "mcp", Events: ch, Approver: "approver-w",
		Servers: []ServerConfig{{Name: "test", URL: ts.URL}},
	})
	defer func() {
		w.mu.Lock()
		for _, cl := range w.clients {
			cl.Close()
		}
		w.mu.Unlock()
	}()
	callEvt := event.New(EvtToolCall, "caller", map[string]any{
		"server": "test", "tool": "deploy", "arguments": map[string]any{},
	})
	callEvt.RequestId = "call-1"
	go w.handleToolCall(context.Background(), callEvt)

	var approval sentEvent
	waitFor(t, "approval.request from tool call", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.Type == event.TypeElicitationRequest {
				approval = s
				return true
			}
		}
		return false
	})
	p := approval.Event.Payload
	ctxMap, _ := p["context"].(map[string]any)
	if p["mode"] != "form" || ctxMap["server"] != "test" || ctxMap["tool"] != "deploy" || ctxMap["origin"] != "caller" {
		t.Fatalf("elicitation payload = %#v", p)
	}
	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{
		"action":  "accept",
		"content": map[string]any{"ticket": "INC-42"},
	})
	decision.RequestId = approval.Event.RequestId
	w.handleElicitationResponse(context.Background(), decision)

	var completed sentEvent
	waitFor(t, "tool call completion", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "call-1" && s.Event.Type == event.TypeRequestCompleted {
				completed = s
				return true
			}
		}
		return false
	})
	result, _ := completed.Event.Payload["result"].(string)
	if result != "deployed" {
		t.Fatalf("tool call result = %#v", completed.Event.Payload)
	}
	mu.Lock()
	gotRetry := retried
	mu.Unlock()
	if !strings.Contains(gotRetry, "INC-42") || !strings.Contains(gotRetry, "accept") {
		t.Fatalf("retried request input responses = %q, want accepted content", gotRetry)
	}
}
