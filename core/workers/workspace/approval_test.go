package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// testTimeout bounds waits on asynchronous tool dispatches in these tests.
const testTimeout = 2 * time.Second

// approvalHarness builds a worker over a single-mount backend with a stub
// channel, plus an out-of-mount directory containing a file. Declaration
// patches are recorded so a test can assert what the worker wrote to its own
// config (mounts, approver).
type approvalHarness struct {
	w           *WorkspaceWorker
	b           *backend.EmbeddedBackend
	ch          *stubChannel
	outsideFile string

	patchMu sync.Mutex
	patch   map[string]any
}

// patched returns the last declaration patch the worker wrote.
func (h *approvalHarness) patched() map[string]any {
	h.patchMu.Lock()
	defer h.patchMu.Unlock()
	out := make(map[string]any, len(h.patch))
	for k, v := range h.patch {
		out[k] = v
	}
	return out
}

func newApprovalHarness(t *testing.T, approver string) *approvalHarness {
	t.Helper()
	primary := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "f.txt")
	if err := os.WriteFile(outsideFile, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	h := &approvalHarness{b: b, ch: ch, outsideFile: outsideFile}
	w := New(Config{ID: "ws-approval", Events: ch, Backend: b, Approver: approver, PatchConfig: func(p map[string]any) error {
		// Merge like the real declaration writer: each patch is partial.
		h.patchMu.Lock()
		defer h.patchMu.Unlock()
		if h.patch == nil {
			h.patch = map[string]any{}
		}
		for k, v := range p {
			h.patch[k] = v
		}
		return nil
	}})
	w.buildHandlers() // no Start(): assemble the handler map directly
	h.w = w
	return h
}

func toolCall(name, caller string, args map[string]any) baseworker.ToolCall {
	return baseworker.ToolCall{CallID: caller + "-" + name, Name: name, CallerID: caller, Args: args, TraceID: "trace-1"}
}

func mountsContain(mounts []string, dir string) bool {
	for _, m := range mounts {
		if m == dir {
			return true
		}
	}
	return false
}

// lastTerminalReply returns the most recent request.completed/failed/rejected
// reply ("" when none), ignoring non-answer traffic like the approval.request.
func (s *stubChannel) lastTerminalReply() event.EventType {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sent) - 1; i >= 0; i-- {
		switch s.sent[i].Type {
		case event.TypeRequestCompleted, event.TypeRequestFailed, event.TypeRequestRejected:
			return s.sent[i].Type
		}
	}
	return ""
}

func TestRequestApprovalParksCall(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")

	h.w.dispatchHandler(context.Background(), toolCall("read", "caller-1", map[string]any{"path": h.outsideFile}))

	// No terminal reply for the call — it is parked.
	if h.ch.lastTerminalReply() != "" {
		t.Fatalf("parked call must not be answered yet, got %v", h.ch.lastTerminalReply())
	}
	// Exactly one directed approval.request to the approver.
	if len(h.ch.sent) != 1 || h.ch.sent[0].Type != event.TypeElicitationRequest {
		t.Fatalf("sent = %+v, want one approval.request", h.ch.sent)
	}
	req := h.ch.sent[0]
	if len(h.ch.targets[0]) != 1 || h.ch.targets[0][0] != "approver-w" {
		t.Fatalf("targets = %v, want [approver-w]", h.ch.targets[0])
	}
	if req.WorkerId != "ws-approval" || req.ParentRequestID != "caller-1-read" || req.OriginWorkerID != "caller-1" {
		t.Fatalf("approval attribution = worker %q parent %q origin %q, want ws-approval/caller-1-read/caller-1", req.WorkerId, req.ParentRequestID, req.OriginWorkerID)
	}
	if req.RequestId == "" || req.RequestId != req.ID {
		t.Fatalf("RequestId must be the event's own id, got %q", req.RequestId)
	}
	ctx, _ := req.Payload["context"].(map[string]any)
	if ctx["path"] != h.outsideFile || ctx["action"] != "mount.add" ||
		ctx["origin"] != "caller-1" {
		t.Fatalf("payload = %+v context=%+v", req.Payload, ctx)
	}
	if req.Payload["mode"] != "decision" || req.Payload["purpose"] == "" {
		t.Fatalf("elicitation envelope = %+v", req.Payload)
	}
	// The inbox carries the decision, not the tool call's internals: only the
	// trigger, the action and the target path (plus the reply contract).
	for _, noise := range []string{"requested_by", "tool", "args", "mounts", "exists"} {
		if _, ok := ctx[noise]; ok {
			t.Fatalf("context carries %q: %+v", noise, ctx)
		}
	}
	// The payload must be JSON-marshalable: the bus persists events via
	// json.Marshal, and a marshal failure silently stores an empty payload.
	if _, err := json.Marshal(req.Payload); err != nil {
		t.Fatalf("payload must marshal: %v", err)
	}
	if len(h.w.parkedApprovals()) != 1 {
		t.Fatalf("pending approvals = %d, want 1", len(h.w.parkedApprovals()))
	}
}

func TestApprovalDecisionApproved(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")

	h.w.dispatchHandler(context.Background(), toolCall("read", "caller-1", map[string]any{"path": h.outsideFile}))
	req := h.ch.sent[0]

	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{"action": "accept"})
	decision.RequestId = req.RequestId
	h.w.handleElicitationResponse(decision)

	// The escaped path's directory is now mounted and the call completed.
	// The re-dispatch runs on its own goroutine, so wait for its reply.
	if !mountsContain(h.b.Mounts(), filepath.Dir(h.outsideFile)) {
		t.Fatalf("mounts = %v, want %s", h.b.Mounts(), filepath.Dir(h.outsideFile))
	}
	if !h.ch.waitForReplyType(event.TypeRequestCompleted, testTimeout) {
		t.Fatalf("no request.completed after approval re-dispatch")
	}
	h.ch.mu.Lock()
	last := h.ch.sent[len(h.ch.sent)-1]
	h.ch.mu.Unlock()
	if last.Type != event.TypeRequestCompleted || last.RequestId != "caller-1-read" {
		t.Fatalf("reply = %v request %s, want completed for the parked call", last.Type, last.RequestId)
	}
	if len(h.w.parkedApprovals()) != 0 {
		t.Fatalf("pending approvals = %d, want 0", len(h.w.parkedApprovals()))
	}
}

func TestApprovalDecisionRejected(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")

	h.w.dispatchHandler(context.Background(), toolCall("read", "caller-1", map[string]any{"path": h.outsideFile}))
	req := h.ch.sent[0]
	mountsBefore := len(h.b.Mounts())

	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{"action": "decline", "note": "no"})
	decision.RequestId = req.RequestId
	h.w.handleElicitationResponse(decision)

	last := h.ch.sent[len(h.ch.sent)-1]
	if last.Type != event.TypeRequestFailed || last.RequestId != "caller-1-read" {
		t.Fatalf("reply = %v request %s, want failed for the parked call", last.Type, last.RequestId)
	}
	if len(h.b.Mounts()) != mountsBefore {
		t.Fatalf("mounts must be unchanged, got %v", h.b.Mounts())
	}
}

func TestNoApproverFailsImmediately(t *testing.T) {
	h := newApprovalHarness(t, "")

	h.w.dispatchHandler(context.Background(), toolCall("read", "caller-1", map[string]any{"path": h.outsideFile}))

	if len(h.ch.sent) != 1 || h.ch.sent[0].Type != event.TypeRequestFailed {
		t.Fatalf("sent = %+v, want a single request.failed", h.ch.sent)
	}
	if len(h.w.parkedApprovals()) != 0 {
		t.Fatalf("pending approvals = %d, want 0", len(h.w.parkedApprovals()))
	}
}

func TestModeSetRejectsWrites(t *testing.T) {
	primary := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-mode", Events: ch, Backend: b})
	w.buildHandlers()

	file := filepath.Join(primary, "f.txt")
	setMode := func(mode string) {
		w.handleModeSet(event.New(TypeModeSet, "caller", map[string]any{"mode": mode}))
	}
	setMode(ModeNameReadOnly)

	// Write is rejected with the read-only error; read-class tools still work.
	w.dispatchHandler(context.Background(), toolCall("write", "caller-1", map[string]any{"path": file, "content": "x"}))
	if last := ch.sent[len(ch.sent)-1]; last.Type != event.TypeRequestFailed {
		t.Fatalf("write in readonly = %v, want failed", last.Type)
	}

	w.dispatchHandler(context.Background(), toolCall("ls", "caller-2", map[string]any{"path": primary}))
	if last := ch.sent[len(ch.sent)-1]; last.Type != event.TypeRequestCompleted {
		t.Fatalf("ls in readonly = %v, want completed", last.Type)
	}

	// Tools stay declared: the mode extension plus all tool extensions remain
	// registered (readonly is a runtime flag, not an unregistration).
	declared := map[string]bool{}
	for _, ext := range w.Extensions() {
		declared[string(ext.Event)] = true
	}
	for _, tool := range []string{"read", "write", "edit", "bash"} {
		if !declared[tool] {
			t.Fatalf("tool %q must stay declared in readonly mode", tool)
		}
	}

	setMode(ModeNameReadWrite)
	w.dispatchHandler(context.Background(), toolCall("write", "caller-3", map[string]any{"path": file, "content": "x"}))
	if last := ch.sent[len(ch.sent)-1]; last.Type != event.TypeRequestCompleted {
		t.Fatalf("write after readwrite = %v, want completed", last.Type)
	}
}

func TestMountAddFromApproverAppliesDirectly(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")
	extra := t.TempDir()

	// The approver's own request is its own consent: applied immediately.
	h.w.handleMountAdd(event.New(TypeMountAdd, "approver-w", map[string]any{"path": extra}))

	if !mountsContain(h.b.Mounts(), extra) {
		t.Fatalf("mounts = %v, want %s", h.b.Mounts(), extra)
	}
	last := h.ch.sent[len(h.ch.sent)-1]
	if last.Type != event.TypeRequestCompleted {
		t.Fatalf("reply = %v, want completed", last.Type)
	}
	if len(h.w.parkedApprovals()) != 0 {
		t.Fatalf("pending approvals = %d, want 0", len(h.w.parkedApprovals()))
	}
}

func TestMountAddFromOtherWorkerWaitsForApproval(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")
	extra := t.TempDir()

	// A non-approver's request parks and asks the approver.
	mountCall := event.New(TypeMountAdd, "reason-1", map[string]any{"path": extra})
	mountCall.RequestId = "mount-call-1"
	h.w.handleMountAdd(mountCall)
	if h.ch.lastTerminalReply() != "" {
		t.Fatalf("parked request must not be answered yet, got %v", h.ch.lastTerminalReply())
	}
	if len(h.ch.sent) != 1 || h.ch.sent[0].Type != event.TypeElicitationRequest {
		t.Fatalf("sent = %+v, want one approval.request", h.ch.sent)
	}
	if len(h.ch.targets[0]) != 1 || h.ch.targets[0][0] != "approver-w" {
		t.Fatalf("targets = %v, want [approver-w]", h.ch.targets[0])
	}
	if payload := h.ch.sent[0].Payload; payload["mode"] != "decision" {
		t.Fatalf("payload = %+v", payload)
	} else if ctx, _ := payload["context"].(map[string]any); ctx["action"] != "mount.add" || ctx["path"] != extra || ctx["origin"] != "reason-1" {
		t.Fatalf("context = %+v", ctx)
	}
	mountReq := h.ch.sent[0]
	if mountReq.OriginWorkerID != "reason-1" || mountReq.ParentRequestID != "mount-call-1" {
		t.Fatalf("mount approval attribution = origin %q parent %q, want reason-1/mount-call-1", mountReq.OriginWorkerID, mountReq.ParentRequestID)
	}
	if len(h.w.parkedApprovals()) != 1 {
		t.Fatalf("pending approvals = %d, want 1", len(h.w.parkedApprovals()))
	}

	// Approval applies the mount and answers the requester.
	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{"action": "accept"})
	decision.RequestId = h.ch.sent[0].RequestId
	h.w.handleElicitationResponse(decision)
	if !mountsContain(h.b.Mounts(), extra) {
		t.Fatalf("mounts = %v, want %s", h.b.Mounts(), extra)
	}
	last := h.ch.sent[len(h.ch.sent)-1]
	if last.Type != event.TypeRequestCompleted {
		t.Fatalf("reply = %v, want completed", last.Type)
	}
	var result struct {
		Mounts []string `json:"mounts"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(last.Payload)), &result); err != nil || !mountsContain(result.Mounts, extra) {
		t.Fatalf("result = %v", last.Payload["result"])
	}
}

func TestMountAddFromOtherWorkerDenied(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")
	extra := t.TempDir()
	mountsBefore := len(h.b.Mounts())

	h.w.handleMountAdd(event.New(TypeMountAdd, "reason-1", map[string]any{"path": extra}))
	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{"action": "decline", "note": "no"})
	decision.RequestId = h.ch.sent[0].RequestId
	h.w.handleElicitationResponse(decision)

	last := h.ch.sent[len(h.ch.sent)-1]
	if last.Type != event.TypeRequestFailed {
		t.Fatalf("reply = %v, want failed", last.Type)
	}
	if len(h.b.Mounts()) != mountsBefore {
		t.Fatalf("mounts must be unchanged, got %v", h.b.Mounts())
	}
}

// TestUndeliveredApprovalFailsTheParkedCall: an approval request the bus could
// not deliver comes back as a failure for its request id. The parked call must
// fail with that diagnosis instead of waiting forever for a decision that can
// never arrive — the approver never saw the request, so no surface offers one.
func TestUndeliveredApprovalFailsTheParkedCall(t *testing.T) {
	h := newApprovalHarness(t, "gone-approver")

	// A tool call whose path escapes the boundary parks behind the approval.
	h.w.dispatchHandler(context.Background(), toolCall("read", "caller-1", map[string]any{"path": h.outsideFile}))
	req := h.ch.sent[0]
	if len(h.w.parkedApprovals()) != 1 {
		t.Fatalf("pending approvals = %d, want 1", len(h.w.parkedApprovals()))
	}

	// The bus answers the undeliverable send, echoing the request id.
	failed := event.New(event.TypeRequestFailed, "gone-approver", map[string]any{"error": "target is not online: gone-approver"})
	failed.RequestId = req.RequestId
	h.w.process(context.Background(), failed)

	reply := h.ch.sent[len(h.ch.sent)-1]
	if reply.Type != event.TypeRequestFailed || reply.RequestId != "caller-1-read" {
		t.Fatalf("reply = %v request %s, want a failure for the parked call", reply.Type, reply.RequestId)
	}
	if msg, _ := reply.Payload["error"].(string); !strings.Contains(msg, "gone-approver") || !strings.Contains(msg, "not online") {
		t.Fatalf("error = %q, want the approver and the bus's reason", msg)
	}
	if len(h.w.parkedApprovals()) != 0 {
		t.Fatalf("pending approvals = %d, want the request dropped", len(h.w.parkedApprovals()))
	}
}

// TestUndeliveredMountApprovalAnswersTheRequester covers the mount.add flow: a
// non-approver's request that never reached the approver answers the requester
// (who is waiting on that reply) rather than lingering.
func TestUndeliveredMountApprovalAnswersTheRequester(t *testing.T) {
	h := newApprovalHarness(t, "gone-approver")
	extra := t.TempDir()

	h.w.handleMountAdd(event.New(TypeMountAdd, "reason-1", map[string]any{"path": extra}))
	req := h.ch.sent[0]
	if len(h.w.parkedApprovals()) != 1 {
		t.Fatalf("pending approvals = %d, want 1", len(h.w.parkedApprovals()))
	}

	rejected := event.New(event.TypeRequestRejected, "gone-approver", map[string]any{"reason": "worker gone-approver does not accept calls from ws-approval"})
	rejected.RequestId = req.RequestId
	h.w.process(context.Background(), rejected)

	last := h.ch.sent[len(h.ch.sent)-1]
	if last.Type != event.TypeRequestFailed {
		t.Fatalf("reply = %v, want request.failed", last.Type)
	}
	if msg, _ := last.Payload["error"].(string); !strings.Contains(msg, "does not accept calls") {
		t.Fatalf("error = %q, want the bus's reason", msg)
	}
	if len(h.w.parkedApprovals()) != 0 {
		t.Fatalf("pending approvals = %d, want 0", len(h.w.parkedApprovals()))
	}
	if mountsContain(h.b.Mounts(), extra) {
		t.Fatalf("mounts = %v, want the path not mounted", h.b.Mounts())
	}
}

// TestUnrelatedRequestFailureIsLeftAlone: only a failure matching a parked
// approval is consumed; anything else still reaches the extension dispatch.
func TestUnrelatedRequestFailureIsLeftAlone(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")

	other := event.New(event.TypeRequestFailed, "someone", map[string]any{"error": "not mine"})
	other.RequestId = "someone-else"
	if h.w.failUndeliveredApproval(other) {
		t.Fatal("an unrelated failure resolved a parked approval")
	}
}

func TestSnapshotCarriesModeAndPendings(t *testing.T) {
	h := newApprovalHarness(t, "approver-w")

	h.w.dispatchHandler(context.Background(), toolCall("read", "caller-1", map[string]any{"path": h.outsideFile}))
	req := h.ch.sent[0]
	h.w.handleModeSet(event.New(TypeModeSet, "caller", map[string]any{"mode": ModeNameReadOnly}))

	state, err := h.w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	var s workspaceState
	if err := json.Unmarshal(state, &s); err != nil {
		t.Fatal(err)
	}
	if s.Mode != ModeNameReadOnly {
		t.Fatalf("snapshot mode = %q, want readonly", s.Mode)
	}
	if len(s.PendingApprovals) != 1 {
		t.Fatalf("snapshot pendings = %d, want 1", len(s.PendingApprovals))
	}

	// A fresh worker restores mode + parked approvals; the decision then
	// resolves across the "restart".
	b2 := backend.NewEmbeddedBackend([]string{h.b.Mounts()[0]})
	ch2 := &stubChannel{}
	w2 := New(Config{ID: "ws-approval", Events: ch2, Backend: b2, Approver: "approver-w"})
	w2.buildHandlers()
	if err := w2.Restore(state); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(w2.parkedApprovals()) != 1 {
		t.Fatalf("restored pendings = %d, want 1", len(w2.parkedApprovals()))
	}
	decision := event.New(event.TypeElicitationResponse, "approver-w", map[string]any{"action": "accept"})
	decision.RequestId = req.RequestId
	w2.handleElicitationResponse(decision)
	if !mountsContain(b2.Mounts(), filepath.Dir(h.outsideFile)) {
		t.Fatalf("restored worker did not mount %s: %v", filepath.Dir(h.outsideFile), b2.Mounts())
	}
	if !ch2.waitForReplyType(event.TypeRequestCompleted, testTimeout) {
		t.Fatalf("no request.completed after restore approval re-dispatch")
	}
	ch2.mu.Lock()
	last := ch2.sent[len(ch2.sent)-1]
	ch2.mu.Unlock()
	if last.Type != event.TypeRequestCompleted {
		t.Fatalf("reply after restore = %v, want completed", last.Type)
	}
}
