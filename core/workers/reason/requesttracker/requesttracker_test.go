package requesttracker

import (
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

func tcBlock(id, name string) llm.ContentBlock {
	return llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: id, ToolName: name}
}

func resultEvent(typ event.EventType, callID string) event.Event {
	evt := event.New(typ, "workspace", nil)
	evt.RequestId = callID
	return evt
}

// TestRequestTrackerAddPending verifies Add records calls as Pending and
// Resolved is false while any call is pending.
func TestRequestTrackerAddPending(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash"), tcBlock("b", "read")})
	if m.Resolved() {
		t.Fatal("tracker should not be resolved with pending calls")
	}
}

// TestRequestTrackerHandleResponse verifies a result event removes a Pending
// call, and Resolved becomes true once all are resolved.
func TestRequestTrackerHandleResponse(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash"), tcBlock("b", "read")})

	if tr := m.HandleResponse(resultEvent(event.TypeRequestCompleted, "a")); tr == nil {
		t.Fatal("handleResponse should match call a")
	} else if tr.Name != "bash" {
		t.Fatalf("matched request name = %q, want bash", tr.Name)
	}
	if m.Resolved() {
		t.Fatal("still pending call b")
	}
	if tr := m.HandleResponse(resultEvent(event.TypeRequestFailed, "b")); tr == nil {
		t.Fatal("handleResponse should match call b")
	} else if tr.Name != "read" {
		t.Fatalf("matched request name = %q, want read", tr.Name)
	}
	if !m.Resolved() {
		t.Fatal("all calls resolved")
	}
}

// TestRequestTrackerHandleResponseUnknown verifies a result event for an
// untracked call ID is ignored.
func TestRequestTrackerHandleResponseUnknown(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash")})
	if m.HandleResponse(resultEvent(event.TypeRequestCompleted, "nope")) != nil {
		t.Fatal("unknown call_id must not match")
	}
	if m.Resolved() {
		t.Fatal("call a still pending")
	}
}

// TestRequestTrackerParkAll verifies parkAll marks only still-Pending calls as
// Parked (already-resolved calls are gone), and returns the parked calls.
func TestRequestTrackerParkAll(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash"), tcBlock("b", "read")})
	m.HandleResponse(resultEvent(event.TypeRequestCompleted, "a")) // a resolved

	parked := m.ParkAll(PreemptCauseTimeout)
	if len(parked) != 1 || parked[0].CallID != "b" {
		t.Fatalf("parkAll should park only pending call b, got %+v", parked)
	}
	if parked[0].Status != RequestParked || parked[0].ParkCause != PreemptCauseTimeout {
		t.Fatalf("parked call should be Parked with timeout cause, got %+v", parked[0])
	}
	if !m.Resolved() {
		t.Fatal("after parkAll, no pending calls remain (Resolved should be true)")
	}
}

// TestRequestTrackerParkOne verifies Park parks a single still-Pending call
// (leaving the others Pending), that it is the async fire-and-forget path, and
// that an already-parked or unknown call does not park again.
func TestRequestTrackerParkOne(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash"), tcBlock("b", "read")})

	parked := m.Park("a", PreemptCauseAsync)
	if parked == nil || parked.CallID != "a" || parked.ParkCause != PreemptCauseAsync {
		t.Fatalf("Park should park call a with async cause, got %+v", parked)
	}
	if m.Resolved() {
		t.Fatal("call b is still Pending; Resolved should be false")
	}
	// A late result for the parked call still matches.
	if got := m.ResolveLate(resultEvent(event.TypeRequestCompleted, "a")); got == nil {
		t.Fatal("parked call a should match a late result")
	}
	// Parking an unknown or already-resolved call is a no-op.
	if m.Park("a", PreemptCauseAsync) != nil {
		t.Fatal("Park on an already-resolved call should return nil")
	}
}

// TestRequestTrackerResolveLate verifies a late result on a Parked call is
// matched and removed, and a late result on an untracked call is ignored.
func TestRequestTrackerResolveLate(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash")})
	m.ParkAll(PreemptCauseTimeout)

	if got := m.ResolveLate(resultEvent(event.TypeRequestCompleted, "a")); got == nil {
		t.Fatal("late result should match parked call a")
	}
	if m.ResolveLate(resultEvent(event.TypeRequestCompleted, "z")) != nil {
		t.Fatal("late result for untracked call should be ignored")
	}
}

// TestRequestTrackerTrackedRequests verifies the observer snapshot returns
// every tracked call (Pending and Parked, including async), in stable order,
// as copies, and drops calls as they resolve.
func TestRequestTrackerTrackedRequests(t *testing.T) {
	m := NewRequestTracker()
	if got := m.TrackedRequests(); len(got) != 0 {
		t.Fatalf("empty tracker snapshot = %+v, want empty", got)
	}
	m.AddEvent("workspace", "bash", []llm.ContentBlock{tcBlock("c1", "bash")})
	m.AddEvent("workspace", "worker.retry", []llm.ContentBlock{tcBlock("c2", "request")})
	m.Park("c2", PreemptCauseAsync)

	got := m.TrackedRequests()
	if len(got) != 2 {
		t.Fatalf("snapshot len = %d, want 2", len(got))
	}
	byID := map[string]TrackedRequest{}
	for _, r := range got {
		byID[r.CallID] = r
	}
	if byID["c1"].Status != RequestPending || byID["c1"].Name != "bash" || byID["c1"].Event != "bash" {
		t.Fatalf("c1 = %+v", byID["c1"])
	}
	if byID["c2"].Status != RequestParked || byID["c2"].ParkCause != PreemptCauseAsync ||
		byID["c2"].Name != "request" || byID["c2"].Event != "worker.retry" {
		t.Fatalf("c2 = %+v", byID["c2"])
	}
	for i := 1; i < len(got); i++ {
		if got[i].IssuedAt.Before(got[i-1].IssuedAt) ||
			(got[i].IssuedAt.Equal(got[i-1].IssuedAt) && got[i].CallID < got[i-1].CallID) {
			t.Fatalf("snapshot order is not stable: %+v", got)
		}
	}

	// Mutating returned values must not touch tracker state.
	got[0].Status = RequestParked
	got[0].Name = "mutated"
	again := m.TrackedRequests()
	for _, r := range again {
		if r.Name == "mutated" {
			t.Fatalf("snapshot mutation leaked into tracker: %+v", again)
		}
	}
	if m.PendingCount() != 1 {
		t.Fatalf("pending count after snapshot read = %d, want 1", m.PendingCount())
	}

	m.ResolveLate(resultEvent(event.TypeRequestCompleted, "c2"))
	if got := m.TrackedRequests(); len(got) != 1 || got[0].CallID != "c1" {
		t.Fatalf("snapshot after late result = %+v, want only c1", got)
	}
}

// TestRequestTrackerReclassifyParked verifies restore-time reclassification
// moves only matching parked causes (e.g. async -> restart), leaves pending
// and other parked causes alone, and returns stable copies for placeholder
// rewrites.
func TestRequestTrackerReclassifyParked(t *testing.T) {
	m := NewRequestTracker()
	m.AddEvent("ws", "bash", []llm.ContentBlock{tcBlock("async", "request")})
	m.AddEvent("ws", "bash", []llm.ContentBlock{tcBlock("timeout", "request")})
	m.AddEvent("ws", "bash", []llm.ContentBlock{tcBlock("pending", "request")})
	m.Park("async", PreemptCauseAsync)
	m.Park("timeout", PreemptCauseTimeout)

	changed := m.ReclassifyParked(PreemptCauseAsync, PreemptCauseRestart)
	if len(changed) != 1 || changed[0].CallID != "async" || changed[0].ParkCause != PreemptCauseRestart {
		t.Fatalf("reclassified = %+v, want async -> restart", changed)
	}
	byID := map[string]TrackedRequest{}
	for _, r := range m.TrackedRequests() {
		byID[r.CallID] = r
	}
	if byID["async"].ParkCause != PreemptCauseRestart {
		t.Fatalf("async cause = %q, want restart", byID["async"].ParkCause)
	}
	if byID["timeout"].ParkCause != PreemptCauseTimeout {
		t.Fatalf("timeout cause changed: %q", byID["timeout"].ParkCause)
	}
	if byID["pending"].Status != RequestPending {
		t.Fatalf("pending call changed: %+v", byID["pending"])
	}
	if again := m.ReclassifyParked(PreemptCauseAsync, PreemptCauseRestart); len(again) != 0 {
		t.Fatalf("second reclassify = %+v, want none", again)
	}
}

// TestRequestTrackerResolvedEmpty verifies a fresh tracker is considered
// resolved (no pending calls to await).
func TestRequestTrackerResolvedEmpty(t *testing.T) {
	m := NewRequestTracker()
	if !m.Resolved() {
		t.Fatal("empty tracker should be resolved")
	}
}

// TestRequestTrackerStateEmpty verifies an empty tracker persists nothing and
// an empty blob restores as a no-op.
func TestRequestTrackerStateEmpty(t *testing.T) {
	m := NewRequestTracker()
	blob, err := m.State()
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if blob != nil {
		t.Fatalf("empty tracker should persist nil, got %s", blob)
	}

	fresh := NewRequestTracker()
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore(nil): %v", err)
	}
	if !fresh.Resolved() {
		t.Fatal("restore of an empty blob should leave the tracker empty and resolved")
	}
}

// TestRequestTrackerStateRoundTrip verifies State/Restore carries every field
// of tracked requests across, and that restored requests still match results
// (Pending via HandleResponse, Parked via ResolveLate).
func TestRequestTrackerStateRoundTrip(t *testing.T) {
	m := NewRequestTracker()
	m.AddEvent("workspace", "bash", []llm.ContentBlock{tcBlock("a", "bash")})
	m.AddEvent("workspace", "read", []llm.ContentBlock{tcBlock("b", "read")})
	m.AddEvent("timer", "sleep", []llm.ContentBlock{tcBlock("c", "sleep")})
	m.HandleResponse(resultEvent(event.TypeRequestCompleted, "a")) // a resolved, gone
	m.ParkAll(PreemptCauseTimeout)                                 // b and c parked

	blob, err := m.State()
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	fresh := NewRequestTracker()
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// Both restored calls are Parked (ParkAll ran before the snapshot) and both
	// still match their results.
	if tr := fresh.ResolveLate(resultEvent(event.TypeRequestFailed, "c")); tr == nil {
		t.Fatal("restored parked call c should match a late result")
	} else if tr.Name != "sleep" || tr.Event != "sleep" || tr.TargetID != "timer" || tr.ParkCause != PreemptCauseTimeout {
		t.Fatalf("restored call c = %+v, want name/event sleep target timer cause timeout", tr)
	}
	if tr := fresh.ResolveLate(resultEvent(event.TypeRequestCompleted, "b")); tr == nil {
		t.Fatal("restored parked call b should match a late result")
	} else if tr.Name != "read" || tr.Event != "read" || tr.TargetID != "workspace" || tr.ParkCause != PreemptCauseTimeout {
		t.Fatalf("restored parked call b = %+v, want name/event read target workspace cause timeout", tr)
	}
	if !fresh.Resolved() {
		t.Fatal("all restored calls should be matched by now")
	}
}

// TestRequestTrackerStateRoundTripPending verifies a snapshot taken while a
// call is still Pending restores it as Pending, and it then resolves normally.
func TestRequestTrackerStateRoundTripPending(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash")})

	blob, err := m.State()
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	fresh := NewRequestTracker()
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if fresh.Resolved() {
		t.Fatal("restored pending call should not count as resolved")
	}
	if tr := fresh.HandleResponse(resultEvent(event.TypeRequestCompleted, "a")); tr == nil {
		t.Fatal("restored pending call a should match a result event")
	} else if tr.Name != "bash" || tr.TargetID != "workspace" {
		t.Fatalf("restored call a = %+v, want name bash target workspace", tr)
	}
	if !fresh.Resolved() {
		t.Fatal("call a should be resolved after matching")
	}
}

// TestRequestTrackerRestoreSkipsUnmatchable verifies entries without a call id
// are dropped on restore: no result can ever match them, and they would sit in
// the map unresolved forever.
func TestRequestTrackerRestoreSkipsUnmatchable(t *testing.T) {
	m := NewRequestTracker()
	blob := []byte(`[{"call_id":"","name":"bash"},{"call_id":"a","name":"read","status":"pending"},{"call_id":"z","name":"x","status":"weird"}]`)
	if err := m.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if tr := m.HandleResponse(resultEvent(event.TypeRequestCompleted, "a")); tr == nil {
		t.Fatal("call a should have been restored")
	}
	if !m.Resolved() {
		t.Fatal("the empty call_id entry should have been dropped")
	}
}

// TestRequestTrackerRestoreCorrupt verifies a corrupt blob reports an error
// instead of silently producing a half-built map.
func TestRequestTrackerRestoreCorrupt(t *testing.T) {
	m := NewRequestTracker()
	if err := m.Restore([]byte("not json")); err == nil {
		t.Fatal("corrupt blob should fail restore")
	}
}

// TestTrackedRequestIssuedAt verifies Add stamps the dispatch time, and
// Elapsed measures from it (zero when the stamp is absent).
func TestTrackedRequestIssuedAt(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash")})
	m.mu.Lock()
	issued := m.pending["a"].IssuedAt
	m.pending["a"].IssuedAt = issued.Add(-1500 * time.Millisecond)
	m.mu.Unlock()
	if issued.IsZero() {
		t.Fatal("Add should stamp IssuedAt")
	}

	tr := m.HandleResponse(resultEvent(event.TypeRequestCompleted, "a"))
	if tr == nil {
		t.Fatal("call a should match")
	}
	if el := tr.Elapsed(); el < 1500*time.Millisecond {
		t.Fatalf("Elapsed = %s, want >= 1.5s", el)
	}

	zero := &TrackedRequest{}
	if zero.Elapsed() != 0 {
		t.Fatal("unknown IssuedAt yields no duration")
	}
}

// TestRequestTrackerStateCarriesIssuedAt verifies the dispatch time survives a
// snapshot round trip: a call resolved after a restart still reports its full
// span (the interesting case is a slow tool whose late result outlives the
// process; a fast one's reply is unrecoverable anyway).
func TestRequestTrackerStateCarriesIssuedAt(t *testing.T) {
	m := NewRequestTracker()
	m.Add("workspace", []llm.ContentBlock{tcBlock("a", "bash")})
	issued := time.Now().Add(-2 * time.Minute).Truncate(time.Millisecond)
	m.mu.Lock()
	m.pending["a"].IssuedAt = issued
	m.mu.Unlock()

	blob, err := m.State()
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	fresh := NewRequestTracker()
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}

	tr := fresh.HandleResponse(resultEvent(event.TypeRequestCompleted, "a"))
	if tr == nil {
		t.Fatal("restored call should match")
	}
	if !tr.IssuedAt.Equal(issued) {
		t.Fatalf("IssuedAt = %v, want %v", tr.IssuedAt, issued)
	}
	if el := tr.Elapsed(); el < 2*time.Minute {
		t.Fatalf("Elapsed after restore = %s, want >= 2m", el)
	}
}

// TestRequestTrackerRestoreLegacyNoIssuedAt verifies a snapshot written before
// the field existed restores with an unknown dispatch time instead of a bogus
// zero-era duration.
func TestRequestTrackerRestoreLegacyNoIssuedAt(t *testing.T) {
	m := NewRequestTracker()
	if err := m.Restore([]byte(`[{"call_id":"a","name":"bash","status":"pending"}]`)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	tr := m.HandleResponse(resultEvent(event.TypeRequestCompleted, "a"))
	if tr == nil {
		t.Fatal("legacy call should match")
	}
	if !tr.IssuedAt.IsZero() || tr.Elapsed() != 0 {
		t.Fatalf("legacy call should have unknown IssuedAt, got %v (%s)", tr.IssuedAt, tr.Elapsed())
	}
}

// TestRequestTrackerLookupParkedAsync verifies non-terminal progress lookup:
// only async-parked calls match, the call remains tracked for its late result,
// and pending / non-async parked / unknown ids return nil.
func TestRequestTrackerLookupParkedAsync(t *testing.T) {
	m := NewRequestTracker()
	m.AddEvent("workspace", "bash", []llm.ContentBlock{
		tcBlock("async", "request"), tcBlock("pending", "bash"), tcBlock("timeout", "bash"),
	})
	m.Park("async", PreemptCauseAsync)
	m.Park("timeout", PreemptCauseTimeout)

	got := m.LookupParkedAsync("async")
	if got == nil || got.CallID != "async" || got.Event != "bash" || got.TargetID != "workspace" ||
		got.Status != RequestParked || got.ParkCause != PreemptCauseAsync {
		t.Fatalf("LookupParkedAsync(async) = %+v", got)
	}
	if m.LookupParkedAsync("pending") != nil {
		t.Fatal("pending call must not match async progress")
	}
	if m.LookupParkedAsync("timeout") != nil {
		t.Fatal("non-async parked call must not match async progress")
	}
	if m.LookupParkedAsync("unknown") != nil {
		t.Fatal("unknown call must not match async progress")
	}
	// Lookup is non-terminal: the late result still resolves the call.
	if m.ResolveLate(resultEvent(event.TypeRequestCompleted, "async")) == nil {
		t.Fatal("async call should still accept its late result after lookup")
	}
}
