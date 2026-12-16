// Runtime workspace management for coding workers: workspace.attach /
// workspace.detach are data-plane meta-extensions, the counterpart of
// program.attach / program.detach for the workspace guide.
//
// The system prompt is untouched (workspaces are transcript messages, not
// programs). The transcript head is the prompt-cache-sensitive part here:
//
//	Applied — workspaces rendered at the very front of the transcript. This,
//	          and only this, is what the compaction head re-renders.
//	Delta   — operations issued since the last compaction, in issue order.
//	          Replayed onto Applied at the next real fold.
//
// An attach takes effect immediately by appending the workspace guide to the
// END of the transcript (so the model learns it without rewriting the cached
// prefix); a detach appends nothing. At the next compaction the whole effective
// set is rendered together at the FRONT (before the digest), and the old head
// is folded away. The set itself is configuration: handlers write
// params.workspaces first, so a restart reads the full set
// from the declaration; the ledger is scheduling state and is not persisted.
//
// Locking contract matches programs_ledger.go: handlers run inside process()
// with w.mu held and call the *Locked variants; plain methods take w.mu.
package reason

import (
	"errors"
	"fmt"
	"strings"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

const (
	// TypeWorkspaceAttach mounts a workspace worker on this coding worker.
	TypeWorkspaceAttach event.EventType = "workspace.attach"
	// TypeWorkspaceDetach unmounts a workspace worker from this coding worker.
	TypeWorkspaceDetach event.EventType = "workspace.detach"
)

type workspaceOpKind string

const (
	workspaceOpAttach workspaceOpKind = "attach"
	workspaceOpDetach workspaceOpKind = "detach"
)

// workspaceOp is one entry in the workspace ledger: an operation not yet folded
// into the applied head.
type workspaceOp struct {
	Kind      workspaceOpKind
	Workspace WorkspaceGuideSeed
}

// workspaceState is the worker's workspace attribute: the workspaces rendered
// at the transcript head, plus operations waiting for the next compaction.
// The durable set lives in params.workspaces.
type workspaceState struct {
	Applied []WorkspaceGuideSeed
	Delta   []workspaceOp
}

func (s *workspaceState) copy() *workspaceState {
	cp := &workspaceState{
		Applied: append([]WorkspaceGuideSeed(nil), s.Applied...),
		Delta:   append([]workspaceOp(nil), s.Delta...),
	}
	return cp
}

// Effective returns Applied with the pending ledger folded in, without
// mutating the state: the workspace set this worker is actually holding.
func (s *workspaceState) Effective() []WorkspaceGuideSeed {
	out := append([]WorkspaceGuideSeed(nil), s.Applied...)
	for _, op := range s.Delta {
		out = applyWorkspaceOp(out, op)
	}
	return out
}

func applyWorkspaceOp(list []WorkspaceGuideSeed, op workspaceOp) []WorkspaceGuideSeed {
	switch op.Kind {
	case workspaceOpAttach:
		id := strings.TrimSpace(op.Workspace.WorkerID)
		for i := range list {
			if strings.TrimSpace(list[i].WorkerID) == id {
				list[i] = op.Workspace
				return list
			}
		}
		return append(list, op.Workspace)
	case workspaceOpDetach:
		id := strings.TrimSpace(op.Workspace.WorkerID)
		for i := range list {
			if strings.TrimSpace(list[i].WorkerID) == id {
				return append(list[:i], list[i+1:]...)
			}
		}
	}
	return list
}

func findWorkspace(list []WorkspaceGuideSeed, id string) (int, bool) {
	id = strings.TrimSpace(id)
	for i := range list {
		if strings.TrimSpace(list[i].WorkerID) == id {
			return i, true
		}
	}
	return -1, false
}

// Attach records a workspace attach. Attach is purely additive: mounting one
// that is already held is an error, detach first to replace it.
func (s *workspaceState) Attach(g WorkspaceGuideSeed) (workspaceOp, error) {
	g.WorkerID = strings.TrimSpace(g.WorkerID)
	if g.WorkerID == "" {
		return workspaceOp{}, fmt.Errorf("workspace is required")
	}
	if _, exists := findWorkspace(s.Effective(), g.WorkerID); exists {
		return workspaceOp{}, fmt.Errorf("workspace %q already mounted", g.WorkerID)
	}
	op := workspaceOp{Kind: workspaceOpAttach, Workspace: g}
	s.Delta = append(s.Delta, op)
	return op, nil
}

// Detach records a workspace detach. Errors when the workspace is not held.
func (s *workspaceState) Detach(id string) (workspaceOp, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return workspaceOp{}, fmt.Errorf("workspace is required")
	}
	if _, ok := findWorkspace(s.Effective(), id); !ok {
		return workspaceOp{}, fmt.Errorf("workspace %q is not mounted", id)
	}
	op := workspaceOp{Kind: workspaceOpDetach, Workspace: WorkspaceGuideSeed{WorkerID: id}}
	s.Delta = append(s.Delta, op)
	return op, nil
}

// Apply folds the ledger into Applied in issue order and clears it.
func (s *workspaceState) Apply() []workspaceOp {
	ops := s.Delta
	if len(ops) > 0 {
		s.Applied = s.Effective()
	}
	s.Delta = nil
	return ops
}

// Workspaces returns the effective workspace set (applied plus pending ledger),
// taking w.mu itself.
func (w *BaseReasonWorker) Workspaces() []WorkspaceGuideSeed {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.WorkspacesLocked()
}

// WorkspacesLocked is Workspaces without taking w.mu. Expects w.mu held.
func (w *BaseReasonWorker) WorkspacesLocked() []WorkspaceGuideSeed {
	return w.workspaces.Effective()
}

// RegisterWorkspaceExtensions registers workspace.attach / workspace.detach on
// a reason-family worker (coding uses this; the generic reason worker has no
// workspace binding). Deliberately advertised (not Internal), like
// program.attach/detach: the UI/control plane drives them over the bus, and
// they are not in the default model tool whitelist.
func RegisterWorkspaceExtensions(w *BaseReasonWorker) {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	w.Register(baseworker.Extension{
		Event:    TypeWorkspaceAttach,
		Response: baseworker.StringSchema("confirmation naming the attached workspace"),
		Description: "Mount a workspace worker on this coding worker. The workspace guide is appended to the " +
			"end of the conversation immediately; it is rendered at the front of the transcript together with the " +
			"other mounted workspaces at the next context compression. The declaration's workspace params are patched " +
			"so the mount survives a restart. Attaching an already mounted workspace fails — detach it first.",
		Parameters: obj(map[string]any{
			"workspace": map[string]any{"type": "string", "description": "workspace worker id to mount"},
		}),
	}, func(evt event.Event) {
		handleWorkspaceAttach(w, evt)
	})

	w.Register(baseworker.Extension{
		Event:    TypeWorkspaceDetach,
		Response: baseworker.StringSchema("confirmation naming the detached workspace"),
		Description: "Unmount a workspace worker from this coding worker. Nothing is appended to the conversation; " +
			"the declaration's workspace params are patched, and the workspace guide stops being rendered at the " +
			"front of the transcript at the next context compression.",
		Parameters: obj(map[string]any{
			"workspace": map[string]any{"type": "string", "description": "workspace worker id to unmount"},
		}),
	}, func(evt event.Event) {
		handleWorkspaceDetach(w, evt)
	})
}

// workspaceArg extracts the workspace id from a tool call's argument map.
func workspaceArg(args map[string]any) string {
	for _, key := range []string{"workspace", "worker_id", "name", "id"} {
		if s, _ := args[key].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// handleWorkspaceAttach serves workspace.attach. Runs inside process() with
// w.mu held.
func handleWorkspaceAttach(w *BaseReasonWorker, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	id := workspaceArg(tc.Args)
	if id == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "workspace is required", tc.TraceID)
		return
	}
	seed := WorkspaceGuideSeed{WorkerID: id}

	probe := w.workspaces.copy()
	op, err := probe.Attach(seed)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	if err := w.persistWorkspacesLocked(probe.Effective()); err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "persist workspaces: "+err.Error(), tc.TraceID)
		return
	}
	w.workspaces = *probe
	// In force immediately at the tail; the next compaction re-renders the
	// whole applied set at the front.
	if msgs := workspaceGuideMessages(op.Workspace); len(msgs) > 0 {
		w.transcript.Apply(transcript.InputPatch{Messages: msgs})
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, "attached workspace "+id, tc.TraceID)
}

// handleWorkspaceDetach serves workspace.detach. Runs inside process() with
// w.mu held. Deliberately appends no transcript message: the removal takes
// effect when the next compression re-renders the head.
func handleWorkspaceDetach(w *BaseReasonWorker, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	id := workspaceArg(tc.Args)
	if id == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "workspace is required", tc.TraceID)
		return
	}
	probe := w.workspaces.copy()
	if _, err := probe.Detach(id); err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	if err := w.persistWorkspacesLocked(probe.Effective()); err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "persist workspaces: "+err.Error(), tc.TraceID)
		return
	}
	w.workspaces = *probe
	w.ReplyCompleted(tc.CallerID, tc.CallID, "detached workspace "+id, tc.TraceID)
}

// persistWorkspacesLocked writes the intended workspace set into the
// declaration's single params.workspaces list. A host without a declaration
// store keeps the change in memory only.
func (w *BaseReasonWorker) persistWorkspacesLocked(list []WorkspaceGuideSeed) error {
	ids := make([]any, 0, len(list))
	for _, g := range list {
		id := strings.TrimSpace(g.WorkerID)
		if id != "" {
			ids = append(ids, id)
		}
	}
	err := w.PatchConfig(map[string]any{"workspaces": ids})
	if errors.Is(err, baseworker.ErrConfigUnavailable) {
		return nil
	}
	return err
}
