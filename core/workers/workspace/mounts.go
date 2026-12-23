// Mount management: the runtime mount set of a workspace worker, exposed
// to the bus through the extension mechanism.
//
// Mounts follow the same pattern as the reason worker's provider events:
// dedicated event types (mount.add / mount.list) handled by extensions,
// validated payloads, and a durable-change notification on success so the
// expanded mount set survives a restart via Snapshot/Restore.
package workspace

import (
	"context"
	"errors"
	"log"

	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// The mount management extensions use their own event types rather than
// multiplexing inside worker.update/worker.query — these are
// workspace-worker specific, so they live here, not in core/event.
const (
	TypeMountAdd    event.EventType = "mount.add"
	TypeMountList   event.EventType = "mount.list"
	TypeMountRemove event.EventType = "mount.remove"
)

// MountManager probes the backend for mount listing and mutation (the
// backend is held as `any`). Implemented by wsbackend.EmbeddedBackend.
type MountManager interface {
	Mounts() []string
	AddMount(path string) (string, error)
	RemoveMount(path string) (bool, error)
	ReplaceMounts(paths []string) error
}

// registerMountExtensions declares the mount management extensions served
// by their own event types, announced to peers via AnnounceReady. They are
// registered unconditionally: without a MountManager backend the handlers
// reject requests with a clear error instead of silently disappearing.
func (w *WorkspaceWorker) registerMountExtensions() {
	w.Register(baseworker.Extension{
		Event:       TypeMountAdd,
		Response:    baseworker.ObjectSchema(map[string]any{"mounts": baseworker.ArraySchema(map[string]any{"type": "string"}), "primary": map[string]any{"type": "string", "description": "the first mount"}, "added": map[string]any{"type": "string", "description": "the mount just added"}}),
		Description: "Mount an additional directory into the workspace. The path must exist and be a directory. Requests from the workspace's approver apply directly; requests from any other worker wait for the approver's consent (elicitation.request/elicitation.response). Relative tool paths keep resolving against the primary (first) mount; absolute paths inside any mount are accepted.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"path": map[string]any{"type": "string", "description": "Absolute directory path to mount (~ expansion allowed). Must exist."},
		}, "required": []any{"path"}},
	}, w.handleMountAdd)

	w.Register(baseworker.Extension{
		Event:       TypeMountList,
		Response:    baseworker.ObjectSchema(map[string]any{"mounts": baseworker.ArraySchema(map[string]any{"type": "string"}), "primary": map[string]any{"type": "string", "description": "the first mount"}, "added": map[string]any{"type": "string", "description": "the mount just added"}}),
		Description: "List the workspace's mounted directories. The first one is the primary mount.",
	}, w.handleMountList)

	w.Register(baseworker.Extension{
		Event:       TypeMountRemove,
		Response:    baseworker.ObjectSchema(map[string]any{"mounts": baseworker.ArraySchema(map[string]any{"type": "string"}), "primary": map[string]any{"type": "string", "description": "the first mount"}, "added": map[string]any{"type": "string", "description": "the mount just added"}}),
		Description: "Unmount a mounted directory. Relative tool paths resolve against the primary (first) mount, so removing it promotes the next one. The last remaining mount cannot be removed.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"path": map[string]any{"type": "string", "description": "Mounted directory path to remove (~ expansion allowed)."},
		}, "required": []any{"path"}},
	}, w.handleMountRemove)
}

// handleMountAdd serves a mount.add request: it appends the directory to the
// backend's mount set. The approver itself may extend the boundary directly;
// a request from any other worker is parked behind an approval — the approver
// must consent before the boundary expands. Either way a successful add is a
// durable change (NotifyDurableChange). Without a configured approver every
// request applies directly.
func (w *WorkspaceWorker) handleMountAdd(evt event.Event) {
	path, _ := evt.Payload["path"].(string)
	mm, err := w.mountManager()
	if err == nil && path == "" {
		err = errors.New("path is required")
	}
	if err != nil {
		log.Printf("[workspace %s] mount.add %q failed: %v", w.ID(), path, err)
		w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
		return
	}

	// Approval gating: the approver's own request is the consent; any other
	// worker's request waits for it.
	approver := w.approverID()
	if approver != "" && evt.WorkerId != approver {
		w.requestMountApproval(evt, path, approver)
		return
	}

	added, err := mm.AddMount(path)
	if err != nil {
		log.Printf("[workspace %s] mount.add %q failed: %v", w.ID(), path, err)
		w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
		return
	}
	// Persist before reporting success: a failed declaration write rolls the
	// in-memory mount back, so the boundary and its config never disagree.
	if err := w.persistMounts(mm); err != nil {
		if _, rerr := mm.RemoveMount(added); rerr != nil {
			log.Printf("[workspace %s] mount.add rollback %s: %v", w.ID(), added, rerr)
		}
		w.ReplyFailed(evt.WorkerId, evt.RequestId, "persist mounts: "+err.Error(), evt.TraceID)
		return
	}
	log.Printf("[workspace %s] mounted %s", w.ID(), added)
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, mountSnapshot(added, mm), evt.TraceID)
}

// requestMountApproval parks a non-approver's mount.add behind the approver's
// decision. The request is NOT answered here — handleElicitationResponse applies
// the mount and replies to the requester when the verdict arrives. As with
// tool escapes, the approved object is the path itself (existence is not a
// precondition — the directory may be created later).
func (w *WorkspaceWorker) requestMountApproval(evt event.Event, path, approver string) {
	appr := event.New(event.TypeElicitationRequest, w.ID(), map[string]any{})
	appr.RequestId = appr.ID
	appr.TraceID = evt.TraceID
	appr.ParentRequestID = evt.RequestId
	appr.OriginWorkerID = evt.WorkerId
	req := elicitation.Request{
		Mode:    elicitation.ModeDecision,
		Purpose: elicitation.PurposeWorkspaceApproval,
		Message: "Allow mounting " + path + " for " + evt.WorkerId + "?",
		Context: map[string]any{
			"origin": evt.WorkerId, // who set this in motion (reason worker / human UI)
			"action": "mount.add",
			"path":   path,
			// Self-describing reply contract (see approvalReplyHint): the approver
			// may be an automated worker answering from the payload alone.
			"reply": approvalReplyHint(w.ID(), appr.ID,
				"the directory is mounted and the mount.add request completes with the new mount set",
				"the mount.add request fails with the denial note"),
		},
	}
	appr.Payload = req.Payload()
	if err := w.Channel.Send(context.Background(), appr, approver); err != nil {
		log.Printf("[workspace %s] approval request to %s: %v", w.ID(), approver, err)
		w.ReplyFailed(evt.WorkerId, evt.RequestId, "approval request failed: "+err.Error(), evt.TraceID)
		return
	}
	w.pendingMu.Lock()
	w.pendingApprovals[appr.ID] = &pendingApproval{
		ApprovalID: appr.ID,
		Path:       path,
		CallerID:   evt.WorkerId,
		CallID:     evt.RequestId,
		TraceID:    evt.TraceID,
		Approver:   approver,
	}
	w.pendingMu.Unlock()
	w.NotifyDurableChange()
	log.Printf("[workspace %s] approval requested from %s: mount %s (requested by %s, parked)",
		w.ID(), approver, path, evt.WorkerId)
}

// handleMountRemove serves a mount.remove request: it detaches the given
// directory from the mount set. Removal narrows the boundary, so it is not
// approval-gated. A successful remove is a durable change.
func (w *WorkspaceWorker) handleMountRemove(evt event.Event) {
	path, _ := evt.Payload["path"].(string)
	mm, err := w.mountManager()
	if err == nil && path == "" {
		err = errors.New("path is required")
	}
	if err == nil {
		var removed bool
		removed, err = mm.RemoveMount(path)
		if err == nil {
			if removed {
				if perr := w.persistMounts(mm); perr != nil {
					// Put the boundary back rather than leave it narrower than
					// the declaration says it is.
					if _, aerr := mm.AddMount(path); aerr != nil {
						log.Printf("[workspace %s] mount.remove rollback %s: %v", w.ID(), path, aerr)
					}
					w.ReplyFailed(evt.WorkerId, evt.RequestId, "persist mounts: "+perr.Error(), evt.TraceID)
					return
				}
				log.Printf("[workspace %s] unmounted %s", w.ID(), path)
			}
			w.ReplyCompleted(evt.WorkerId, evt.RequestId, mountSnapshot("", mm), evt.TraceID)
			return
		}
	}
	log.Printf("[workspace %s] mount.remove %q failed: %v", w.ID(), path, err)
	w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
}

// handleMountList serves a mount.list request: the reply's "result" carries
// the mounted directories as JSON — the same {"result"} shape every tool
// reply on the bus uses.
func (w *WorkspaceWorker) handleMountList(evt event.Event) {
	mm, err := w.mountManager()
	if err != nil {
		w.ReplyFailed(evt.WorkerId, evt.RequestId, err.Error(), evt.TraceID)
		return
	}
	// Read-only query: its result is transient, not durable history.
	w.ReplyCompleted(evt.WorkerId, evt.RequestId, mountSnapshot("", mm), evt.TraceID)
}

// mountManager probes the backend for the MountManager interface.
func (w *WorkspaceWorker) mountManager() (MountManager, error) {
	mm, ok := w.backend.(MountManager)
	if !ok {
		return nil, errors.New("backend does not support mounts")
	}
	return mm, nil
}

// persistMounts writes the live mount set into the worker's declaration
// (params.mounts). The declaration is the mount set's single durable home:
// keeping a second copy in the state snapshot is what made a params edit
// silently lose to an old snapshot on the next restore.
//
// A host that wired no declaration writer cannot persist the change; that is
// not an error for the running worker (the reason worker treats it the same
// way), so it is logged and the in-memory boundary stands.
func (w *WorkspaceWorker) persistMounts(mm MountManager) error {
	err := w.PatchConfig(map[string]any{"mounts": mm.Mounts()})
	if errors.Is(err, baseworker.ErrConfigUnavailable) {
		log.Printf("[workspace %s] mounts not persisted: %v", w.ID(), err)
		return nil
	}
	return err
}

// mountSnapshotJSON renders the mount list (plus the just-added path when
// non-empty) as the reply result. Only string values and []string travel in
// the snapshot, so marshalling cannot fail.
// mountSnapshot is the reply value of the mount tools: the full mount list plus
// the primary mount, and (for add) the directory just mounted.
func mountSnapshot(added string, mm MountManager) map[string]any {
	mounts := mm.Mounts()
	snapshot := map[string]any{"mounts": mounts}
	if added != "" {
		snapshot["added"] = added
	}
	if len(mounts) > 0 {
		snapshot["primary"] = mounts[0]
	}
	return snapshot
}
