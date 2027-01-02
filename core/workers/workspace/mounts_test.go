package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// stubChannel satisfies corebus.WorkerSideChannel for handler tests; it
// collects sent events so tests can assert on the reply. Send may be called
// from tool-dispatch goroutines, so the accumulated slices are mutex-guarded
// and readers go through the locked helpers below.
type stubChannel struct {
	mu      sync.Mutex
	sent    []event.Event
	targets [][]string // per sent event: the directed targets
}

func (s *stubChannel) ID() string { return "stub" }
func (s *stubChannel) Send(ctx context.Context, evt event.Event, targets ...string) error {
	s.mu.Lock()
	s.sent = append(s.sent, evt)
	s.targets = append(s.targets, targets)
	s.mu.Unlock()
	return nil
}
func (s *stubChannel) Broadcast(ctx context.Context, evt event.Event) error { return nil }
func (s *stubChannel) Receive(ctx context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	return ch, nil
}
func (s *stubChannel) Close() error { return nil }

// lastReplyType returns the type of the most recent reply, or "".
func (s *stubChannel) lastReplyType() event.EventType {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sent) == 0 {
		return ""
	}
	return s.sent[len(s.sent)-1].Type
}

// waitForReplyType polls until a reply of the wanted type is recorded (or
// timeout elapses), for assertions on tool calls that dispatch asynchronously.
func (s *stubChannel) waitForReplyType(want event.EventType, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.lastReplyType() == want {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return s.lastReplyType() == want
}

// waitForReplyTo polls until an event of the wanted type carrying the given
// request id is recorded (or timeout elapses). Used when a call's own reply is
// not the last event on the channel (e.g. a re-dispatch replies separately).
func (s *stubChannel) waitForReplyTo(requestID string, want event.EventType, timeout time.Duration) (event.Event, bool) {
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		for _, e := range s.sent {
			if e.RequestId == requestID && e.Type == want {
				s.mu.Unlock()
				return e, true
			}
		}
		s.mu.Unlock()
		if time.Now().After(deadline) {
			return event.Event{}, false
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// reset drops the recorded events, for tests that assert on a fresh burst.
func (s *stubChannel) reset() {
	s.mu.Lock()
	s.sent = nil
	s.targets = nil
	s.mu.Unlock()
}

// TestMountAddPatchesDeclaration verifies that a runtime mount change lands in
// the worker's declaration (params.mounts), which is now the mount set's only
// durable home.
func TestMountAddPatchesDeclaration(t *testing.T) {
	primary := t.TempDir()
	extra := t.TempDir()

	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	var patched map[string]any
	w := New(Config{ID: "ws-test", Events: ch, Backend: b, PatchConfig: func(p map[string]any) error {
		patched = p
		return nil
	}})

	w.handleMountAdd(event.New(TypeMountAdd, "caller", map[string]any{"path": extra}))
	if ch.lastReplyType() != event.TypeRequestCompleted {
		t.Fatalf("reply = %v, want request.completed", ch.lastReplyType())
	}
	mounts, _ := patched["mounts"].([]string)
	if len(mounts) != 2 || mounts[0] != primary || mounts[1] != extra {
		t.Fatalf("patched mounts = %v", patched["mounts"])
	}
}

// TestMountAddRollsBackWhenDeclarationWriteFails: the live boundary must not
// keep a mount the declaration refused to record.
func TestMountAddRollsBackWhenDeclarationWriteFails(t *testing.T) {
	primary := t.TempDir()
	extra := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-test", Events: ch, Backend: b, PatchConfig: func(map[string]any) error {
		return errors.New("disk full")
	}})

	w.handleMountAdd(event.New(TypeMountAdd, "caller", map[string]any{"path": extra}))
	if ch.lastReplyType() != event.TypeRequestFailed {
		t.Fatalf("reply = %v, want request.failed", ch.lastReplyType())
	}
	if got := b.Mounts(); len(got) != 1 || got[0] != primary {
		t.Fatalf("mounts = %v, want the original mount only", got)
	}
}

// TestRestoreIgnoresLegacyMounts: an older snapshot's mount set is inert. The
// declaration owns mounts, and the store migration moves a legacy snapshot's
// set into it before the worker is built.
func TestRestoreIgnoresLegacyMounts(t *testing.T) {
	primary := t.TempDir()
	legacy := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	w := New(Config{ID: "ws-test", Backend: b})

	if err := w.Restore([]byte(`{"mounts":["` + legacy + `"]}`)); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := b.Mounts(); len(got) != 1 || got[0] != primary {
		t.Fatalf("mounts after legacy restore = %v, want the config mount", got)
	}
}

// TestRestoreEmptySnapshotKeepsConfig verifies that field-absent snapshots
// leave config standing.
func TestRestoreEmptySnapshotKeepsConfig(t *testing.T) {
	primary := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	w := New(Config{ID: "ws-test", Backend: b})

	if err := w.Restore([]byte(`{}`)); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := b.Mounts(); len(got) != 1 || got[0] != primary {
		t.Fatalf("mounts after empty restore = %v", got)
	}
}

// TestHandleMountAddRejectsEmpty verifies the handler's validation path: an
// empty path replies request.failed and changes nothing.
func TestHandleMountAddRejectsEmpty(t *testing.T) {
	primary := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-test", Events: ch, Backend: b})

	evt := event.New(TypeMountAdd, "caller", map[string]any{})
	w.handleMountAdd(evt)
	if ch.lastReplyType() != event.TypeRequestFailed {
		t.Fatalf("reply = %v, want request.failed", ch.lastReplyType())
	}
	if got := b.Mounts(); len(got) != 1 {
		t.Fatalf("mounts after failed add = %v", got)
	}
}

// TestHandleMountAddAcceptsNonexistent verifies the lenient semantics: a
// not-yet-existing path is mounted as a phantom entry — approval grants
// scope, not existence, and the directory may be created later.
func TestHandleMountAddAcceptsNonexistent(t *testing.T) {
	primary := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-test", Events: ch, Backend: b})

	missing := filepath.Join(primary, "future")
	w.handleMountAdd(event.New(TypeMountAdd, "caller", map[string]any{"path": missing}))
	if ch.lastReplyType() != event.TypeRequestCompleted {
		t.Fatalf("reply = %v, want completed", ch.lastReplyType())
	}
	if !mountsContain(b.Mounts(), missing) {
		t.Fatalf("mounts = %v, want %s", b.Mounts(), missing)
	}
}

// TestHandleMountAddAndList verifies the success path end to end: a valid
// mount.add appends the mount, replies request.completed, and mount.list
// reflects it.
func TestHandleMountAddAndList(t *testing.T) {
	primary := t.TempDir()
	extra := t.TempDir()
	b := backend.NewEmbeddedBackend([]string{primary})
	ch := &stubChannel{}
	w := New(Config{ID: "ws-test", Events: ch, Backend: b})

	evt := event.New(TypeMountAdd, "caller", map[string]any{"path": extra})
	w.handleMountAdd(evt)
	if ch.lastReplyType() != event.TypeRequestCompleted {
		t.Fatalf("reply = %v, want request.completed", ch.lastReplyType())
	}
	var addReply struct {
		Added  string   `json:"added"`
		Mounts []string `json:"mounts"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(ch.sent[len(ch.sent)-1].Payload)), &addReply); err != nil {
		t.Fatalf("parse add reply: %v", err)
	}
	if addReply.Added != extra || len(addReply.Mounts) != 2 {
		t.Fatalf("add reply = %+v", addReply)
	}

	w.handleMountList(event.New(TypeMountList, "caller", map[string]any{}))
	if ch.lastReplyType() != event.TypeRequestCompleted {
		t.Fatalf("list reply = %v, want request.completed", ch.lastReplyType())
	}
	var listReply struct {
		Mounts []string `json:"mounts"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(ch.sent[len(ch.sent)-1].Payload)), &listReply); err != nil {
		t.Fatalf("parse list reply: %v", err)
	}
	if len(listReply.Mounts) != 2 || listReply.Mounts[0] != primary || listReply.Mounts[1] != extra {
		t.Fatalf("list reply mounts = %v", listReply.Mounts)
	}
}
