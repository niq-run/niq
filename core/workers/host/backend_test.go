package host

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/worker"
)

// fakeBackend records the lifecycle calls the host makes, so a test can assert
// the host is a pure protocol front-end: it lifts control fields, forwards the
// rest, and never invents ids.
type fakeBackend struct {
	created     []worker.WorkerManifest
	createdOpts []worker.CreateOptions
	resolved    string
	activated   []string
	deactivated []string
	suspended   []string
	resumed     []string
	restarted   []string
	destroyed   []string
	deleted     []string
	patches     map[string]worker.WorkerPatch
	archived    map[string]bool
	createErr   error
	protected   map[string]bool
}

func (b *fakeBackend) Protected(id string) bool { return b.protected[id] }

func (b *fakeBackend) Create(_ context.Context, spec worker.WorkerManifest) (worker.WorkerInfo, error) {
	return worker.WorkerInfo{ID: spec.ID, Type: spec.Type, Placement: spec.Placement, State: "stopped"}, nil
}

func (b *fakeBackend) CreateWorker(_ context.Context, spec worker.WorkerManifest, opts worker.CreateOptions) (worker.WorkerInfo, error) {
	b.created = append(b.created, spec)
	b.createdOpts = append(b.createdOpts, opts)
	if b.createErr != nil {
		return worker.WorkerInfo{}, b.createErr
	}
	id := b.resolved
	if id == "" {
		id = spec.ID
	}
	return worker.WorkerInfo{ID: id, Type: spec.Type, Placement: spec.Placement, State: "running"}, nil
}

func (b *fakeBackend) EnsureActive(_ context.Context, id string, _ worker.WakeReason) (worker.Activation, error) {
	b.activated = append(b.activated, id)
	return worker.Activation{WorkerID: id}, nil
}

func (b *fakeBackend) Deactivate(_ context.Context, id string) error {
	b.deactivated = append(b.deactivated, id)
	return nil
}

func (b *fakeBackend) Checkpoint(_ context.Context, _ string) error { return nil }

func (b *fakeBackend) Delete(_ context.Context, id string) error {
	b.deleted = append(b.deleted, id)
	return nil
}

func (b *fakeBackend) Suspend(_ context.Context, id string) error {
	b.suspended = append(b.suspended, id)
	return nil
}

func (b *fakeBackend) Resume(_ context.Context, id string) error {
	b.resumed = append(b.resumed, id)
	return nil
}

func (b *fakeBackend) Restart(_ context.Context, id string) error {
	b.restarted = append(b.restarted, id)
	return nil
}

func (b *fakeBackend) Destroy(_ context.Context, id string) error {
	b.destroyed = append(b.destroyed, id)
	return nil
}

func (b *fakeBackend) Update(_ context.Context, id string, patch worker.WorkerPatch) (worker.WorkerInfo, error) {
	if b.patches == nil {
		b.patches = map[string]worker.WorkerPatch{}
	}
	b.patches[id] = patch
	return worker.WorkerInfo{ID: id, State: "running"}, nil
}

func (b *fakeBackend) Archive(_ context.Context, id string, archived bool) error {
	if b.archived == nil {
		b.archived = map[string]bool{}
	}
	b.archived[id] = archived
	return nil
}

func (b *fakeBackend) Get(string) (worker.WorkerInfo, bool, error) {
	return worker.WorkerInfo{}, false, nil
}
func (b *fakeBackend) List(bool) []worker.WorkerInfo { return nil }

// call dispatches one host tool and returns its completed payload, or the
// failure message.
func call(t *testing.T, w *HostWorker, ch *recordingChannel, typ event.EventType, args map[string]any) (event.Event, bool) {
	t.Helper()
	before := len(ch.sent)
	evt := event.New(typ, "reason", args)
	evt.RequestId = "req-1"
	if !w.DispatchExtension(evt) {
		t.Fatalf("%s is not served by host", typ)
	}
	// The reply is the last event a tool emits.
	if len(ch.sent) <= before {
		t.Fatalf("%s produced no events", typ)
	}
	last := ch.sent[len(ch.sent)-1]
	return last, last.Type == event.TypeRequestCompleted
}

// TestSpawnLiftsPlacementAndLaunchFields verifies the placement/launch arguments
// become typed spec fields and never reach the builder as construction params,
// exactly like the display metadata they sit next to.
func TestSpawnLiftsPlacementAndLaunchFields(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	reply, ok := call(t, w, ch, TypeSpawn, map[string]any{
		"type":      "mcp",
		"id":        "fs",
		"placement": "managed-process",
		"command":   []any{"npx", "-y", "server-filesystem"},
		"cwd":       "/tmp",
		"label":     "文件系统",
		"params":    map[string]any{"TOKEN": "env://TOKEN", "servers": []any{}},
	})
	if !ok {
		t.Fatalf("spawn failed: %+v", reply.Payload)
	}
	if len(be.created) != 1 {
		t.Fatalf("backend saw %d creates", len(be.created))
	}
	spec := be.created[0]
	if spec.Placement != worker.PlacementManagedProcess {
		t.Fatalf("placement = %q", spec.Placement)
	}
	if len(spec.Command) != 3 || spec.Command[0] != "npx" {
		t.Fatalf("command = %#v", spec.Command)
	}
	if spec.Params["TOKEN"] != "env://TOKEN" || spec.Cwd != "/tmp" {
		t.Fatalf("params/cwd = %#v %q", spec.Params, spec.Cwd)
	}
	if spec.Label != "文件系统" {
		t.Fatalf("label = %q, want the display name", spec.Label)
	}
	for _, k := range []string{"type", "id", "placement", "command", "cwd", "label"} {
		if _, ok := spec.Params[k]; ok {
			t.Fatalf("%q leaked into the construction params: %+v", k, spec.Params)
		}
	}
	if _, ok := spec.Params["servers"]; !ok {
		t.Fatalf("a type-specific param was dropped: %+v", spec.Params)
	}
	if reply.Payload["placement"] != string(worker.PlacementManagedProcess) {
		t.Fatalf("reply = %+v", reply.Payload)
	}
}

// TestSpawnRepliesWithResolvedID verifies the reply carries the id the backend
// resolved (a derived id), not the empty one the caller passed.
func TestSpawnRepliesWithResolvedID(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{resolved: "ws-derived"}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	reply, ok := call(t, w, ch, TypeSpawn, map[string]any{"type": "workspace", "params": map[string]any{"path": "/tmp/x"}})
	if !ok {
		t.Fatalf("spawn failed: %+v", reply.Payload)
	}
	if reply.Payload["worker_id"] != "ws-derived" {
		t.Fatalf("worker_id = %v, want the resolved id", reply.Payload["worker_id"])
	}
}

// TestSpawnFailureIsReported verifies a backend error becomes request.failed
// (the caller must not see a successful spawn that created nothing).
func TestSpawnFailureIsReported(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{createErr: errors.New("boom")}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	reply, ok := call(t, w, ch, TypeSpawn, map[string]any{"type": "reason", "id": "r"})
	if ok {
		t.Fatalf("spawn reported success: %+v", reply.Payload)
	}
	if msg, _ := reply.Payload["error"].(string); !strings.Contains(msg, "boom") {
		t.Fatalf("error = %q", msg)
	}
}

// TestLifecycleToolsForwardIDs verifies suspend/resume/restart/destroy reach the
// backend with the requested id and reply with their status.
func TestLifecycleToolsForwardIDs(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	if _, ok := call(t, w, ch, TypeSuspend, map[string]any{"worker_id": "w1"}); !ok {
		t.Fatal("suspend failed")
	}
	if _, ok := call(t, w, ch, TypeResume, map[string]any{"worker_id": "w1"}); !ok {
		t.Fatal("resume failed")
	}
	if _, ok := call(t, w, ch, TypeRestart, map[string]any{"worker_id": "w1"}); !ok {
		t.Fatal("restart failed")
	}
	reply, ok := call(t, w, ch, TypeDestroy, map[string]any{"worker_id": "w1"})
	if !ok {
		t.Fatal("destroy failed")
	}
	if reply.Payload["status"] != "destroyed" {
		t.Fatalf("destroy reply = %+v", reply.Payload)
	}
	for _, got := range [][]string{be.suspended, be.resumed, be.restarted, be.destroyed} {
		if len(got) != 1 || got[0] != "w1" {
			t.Fatalf("backend calls = %+v", got)
		}
	}
}

// TestDestroyRefusesProtected verifies a protected id is refused outright.
func TestDestroyRefusesProtected(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{protected: map[string]bool{"host": true}}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	reply, ok := call(t, w, ch, TypeDestroy, map[string]any{"worker_id": "host"})
	if ok {
		t.Fatalf("destroy of a protected worker reported success: %+v", reply.Payload)
	}
	if len(be.destroyed) != 0 {
		t.Fatal("backend was asked to destroy a protected worker")
	}
}

// TestUpdateSendsOnlyGivenFields verifies the host distinguishes "omitted" from
// "cleared": a missing key must leave that part of the declaration alone, while
// an empty list / object clears it.
func TestUpdateSendsOnlyGivenFields(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	if _, ok := call(t, w, ch, TypeUpdate, map[string]any{
		"worker_id": "r1",
		"label":     "值班",
		"tags":      []any{"ops"},
	}); !ok {
		t.Fatal("update failed")
	}
	patch := be.patches["r1"]
	if patch.Label == nil || *patch.Label != "值班" {
		t.Fatalf("label = %v", patch.Label)
	}
	if len(patch.Tags) != 1 || patch.Tags[0] != "ops" {
		t.Fatalf("tags = %+v", patch.Tags)
	}
	if patch.Description != nil || patch.Params != nil {
		t.Fatalf("omitted fields were sent: %+v", patch)
	}

	// Present-but-empty clears.
	if _, ok := call(t, w, ch, TypeUpdate, map[string]any{
		"worker_id": "r1",
		"tags":      []any{},
		"params":    map[string]any{},
	}); !ok {
		t.Fatal("update (clear) failed")
	}
	patch = be.patches["r1"]
	if patch.Tags == nil || len(patch.Tags) != 0 {
		t.Fatalf("tags = %+v, want an empty (non-nil) list", patch.Tags)
	}
	if patch.Params == nil || len(patch.Params) != 0 {
		t.Fatalf("params = %+v, want an empty (non-nil) map", patch.Params)
	}

	// update takes a worker id.
	if _, ok := call(t, w, ch, TypeUpdate, map[string]any{"label": "x"}); ok {
		t.Fatal("update without worker_id succeeded")
	}
}

// TestArchiveForwardsIntent verifies archive is one backend call carrying the
// direction, and that a protected worker is refused before the backend sees it.
func TestArchiveForwardsIntent(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{protected: map[string]bool{"host": true}}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	if _, ok := call(t, w, ch, TypeArchive, map[string]any{"worker_id": "r1", "archived": true}); !ok {
		t.Fatal("archive failed")
	}
	if !be.archived["r1"] {
		t.Fatalf("archived = %v, want true", be.archived)
	}
	if _, ok := call(t, w, ch, TypeArchive, map[string]any{"worker_id": "r1", "archived": false}); !ok {
		t.Fatal("unarchive failed")
	}
	if be.archived["r1"] {
		t.Fatal("unarchive did not forward archived=false")
	}

	if _, ok := call(t, w, ch, TypeArchive, map[string]any{"worker_id": "host", "archived": true}); ok {
		t.Fatal("archiving a protected worker succeeded")
	}
	if _, ok := be.archived["host"]; ok {
		t.Fatal("protected worker reached the backend")
	}
}

// TestSpawnTakesParamsObject verifies the type-specific arguments are read from
// one `params` object — the shape the declaration, the update tool and the
// create form already use — and that the wrapper is not re-nested into them.
func TestSpawnTakesParamsObject(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	if _, ok := call(t, w, ch, TypeSpawn, map[string]any{
		"type":   "reason",
		"id":     "r1",
		"params": map[string]any{"goal": "watch the queue", "model": "m"},
	}); !ok {
		t.Fatal("spawn with nested params failed")
	}
	spec := be.created[0]
	if spec.Params["goal"] != "watch the queue" || spec.Params["model"] != "m" {
		t.Fatalf("params = %+v, want the params object", spec.Params)
	}
	// Control fields must not survive inside params.
	if _, ok := spec.Params["params"]; ok {
		t.Fatalf("params kept the wrapper: %+v", spec.Params)
	}
}

// TestSpawnRejectsFlatArguments verifies a caller that puts type-specific
// arguments next to `type` is told where they belong, rather than spawning a
// worker that silently ignored them. A control-field name inside `params` is
// just a parameter there — it cannot shadow the real field.
func TestSpawnRejectsFlatArguments(t *testing.T) {
	ch := &recordingChannel{}
	be := &fakeBackend{}
	w := New(Config{ID: "host", Events: ch, Manifest: be, Lifecycle: be, Creator: be})

	reply, ok := call(t, w, ch, TypeSpawn, map[string]any{
		"type": "reason",
		"id":   "r1",
		"goal": "watch the queue",
	})
	if ok {
		t.Fatalf("a flat argument was accepted: %+v", reply.Payload)
	}
	msg, _ := reply.Payload["error"].(string)
	if !strings.Contains(msg, `"goal"`) || !strings.Contains(msg, `"params"`) {
		t.Fatalf("error does not name the field and where it belongs: %q", msg)
	}
	if len(be.created) != 0 {
		t.Fatalf("a rejected spawn reached the backend: %+v", be.created)
	}

	// A non-object params value is a mistake, not an empty bag.
	if _, ok := call(t, w, ch, TypeSpawn, map[string]any{"type": "reason", "params": "nope"}); ok {
		t.Fatal("a non-object params value was accepted")
	}

	// An `id` inside params is a parameter named id; it must not become the
	// worker's identity.
	if _, ok := call(t, w, ch, TypeSpawn, map[string]any{
		"type":   "reason",
		"id":     "r2",
		"params": map[string]any{"id": "other"},
	}); !ok {
		t.Fatal("spawn failed")
	}
	if got := be.created[len(be.created)-1].ID; got != "r2" {
		t.Fatalf("id = %q, want the top-level id", got)
	}
}
