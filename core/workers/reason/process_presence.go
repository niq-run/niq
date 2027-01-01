package reason

import (
	"log"

	"github.com/niq-run/niq/core/itfs/event"
)

// HandleWorkerReady records a peer's announced type for collaboration scope.
// worker.ready is presence only now; capabilities are no longer parsed from it.
// Called from process() with w.mu held.
func (w *BaseReasonWorker) HandleWorkerReady(evt event.Event) {
	workerID := evt.WorkerId
	if workerID == "" || workerID == w.ID() {
		return
	}
	sourceType, _ := evt.Payload["type"].(string)
	if isReasonFamilyWorkerType(sourceType) && w.reasonPeerOutOfScope(workerID) {
		// A reason peer outside the collaboration scope is kept out of this
		// worker's world entirely: no peer entry, and a later directed send is
		// refused by MayAddress.
		w.markOutOfScope(workerID)
		w.forgetPeer(workerID)
		return
	}
	if w.peers == nil {
		w.peers = make(map[string]string)
	}
	w.peers[workerID] = sourceType
}

// reasonPeerOutOfScope reports whether a reason-family peer is outside this
// worker's collaboration scope. A nil scope means every peer is inside it.
func (w *BaseReasonWorker) reasonPeerOutOfScope(peerID string) bool {
	w.scopeMu.RLock()
	defer w.scopeMu.RUnlock()
	if w.collaborators == nil {
		return false
	}
	return !w.collaborators[peerID]
}

// markOutOfScope remembers a reason peer that announced outside the scope, so a
// directed send to it can be refused even though it is not in any local table.
func (w *BaseReasonWorker) markOutOfScope(peerID string) {
	w.scopeMu.Lock()
	w.excludedPeers[peerID] = true
	w.scopeMu.Unlock()
}

// MayAddress reports whether this worker may send a directed event to target.
// The only restriction is the collaboration scope: a reason-family peer that
// announced outside the whitelist is refused. Capability workers, unknown ids
// and this worker itself are always allowed — the scope governs who thinks with
// you, not which capabilities you may call.
func (w *BaseReasonWorker) MayAddress(target string) bool {
	if target == "" || target == w.ID() {
		return true
	}
	w.scopeMu.RLock()
	defer w.scopeMu.RUnlock()
	return !w.excludedPeers[target]
}

// forgetPeer removes a peer from the local presence table. Called from
// process() with w.mu held.
func (w *BaseReasonWorker) forgetPeer(workerID string) {
	delete(w.peers, workerID)
}

// handleWorkerGone forgets a departed worker's presence entry.
func (w *BaseReasonWorker) handleWorkerGone(evt event.Event) {
	workerID, _ := evt.Payload["worker_id"].(string)
	if workerID == "" {
		return
	}
	w.forgetPeer(workerID)
	log.Printf("[reason %s] forgot %s", w.ID(), workerID)
}
