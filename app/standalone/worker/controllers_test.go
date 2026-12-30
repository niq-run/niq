package worker

import (
	"context"
	"fmt"
	"github.com/niq-run/niq/app/standalone/busidentity"
	"github.com/niq-run/niq/app/standalone/store/identity"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	projprocess "github.com/niq-run/niq/app/standalone/worker/process"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/runtime/lifecycle"
	"github.com/niq-run/niq/core/runtime/transport/inprocess"
)

// memManifests is an in-memory ManifestStore: the control plane is tested
// without a project file, which is the point of the interface.
type memManifests struct {
	mu       sync.Mutex
	list     []*Manifest
	archived []Manifest
}

func (m *memManifests) Get(id string) (*Manifest, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.list {
		if d.ID == id {
			c := *d
			return &c, true, nil
		}
	}
	return nil, false, nil
}

func (m *memManifests) List(archived bool) ([]*Manifest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if archived {
		out := make([]*Manifest, 0, len(m.archived))
		for i := range m.archived {
			c := m.archived[i]
			out = append(out, &c)
		}
		return out, nil
	}
	out := make([]*Manifest, 0, len(m.list))
	for _, d := range m.list {
		c := *d
		out = append(out, &c)
	}
	return out, nil
}

func (m *memManifests) Add(d *Manifest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.list {
		if x.ID == d.ID {
			return fmt.Errorf("worker %s already exists", d.ID)
		}
	}
	c := *d
	m.list = append(m.list, &c)
	return nil
}

func (m *memManifests) Update(d *Manifest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.list {
		if x.ID == d.ID {
			c := *d
			m.list[i] = &c
			return nil
		}
	}
	return fmt.Errorf("worker %s is not declared", d.ID)
}

func (m *memManifests) Archive(id string, archived bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if archived {
		for i := range m.list {
			if m.list[i].ID == id {
				m.archived = append(m.archived, *m.list[i])
				m.list = append(m.list[:i], m.list[i+1:]...)
				return nil
			}
		}
		return nil
	}
	for i := range m.archived {
		if m.archived[i].ID == id {
			d := m.archived[i]
			m.list = append(m.list, &d)
			m.archived = append(m.archived[:i], m.archived[i+1:]...)
			return nil
		}
	}
	return nil
}

func (m *memManifests) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.list {
		if x.ID == id {
			m.list = append(m.list[:i], m.list[i+1:]...)
			return nil
		}
	}
	for i := range m.archived {
		if m.archived[i].ID == id {
			m.archived = append(m.archived[:i], m.archived[i+1:]...)
			return nil
		}
	}
	return nil
}

// fakeWorker is the minimal managed worker a test builder produces.
type fakeWorker struct {
	baseworker.BaseWorker
	started bool
}

func (w *fakeWorker) Start(context.Context) error { w.started = true; return nil }
func (w *fakeWorker) Stop() error                 { w.started = false; return nil }
func (w *fakeWorker) Snapshot() ([]byte, error)   { return []byte(`{"started":true}`), nil }
func (w *fakeWorker) Restore([]byte) error        { return nil }

type testRig struct {
	cp         *ControlPlane
	manifest   *manifestController
	lifecycle  *lifecycleController
	local      *localState
	manager    *lifecycle.Controller
	supervisor *projprocess.Supervisor
	manifests  *memManifests
	registry   eventbus.IdentityTable
	bus        *busidentity.Controller
	listener   *inprocess.InProcListener
}

// newTestRig wires the control plane exactly as the assembly does, over a real
// bus (in-process listener), a real identity registry and the bus control
// plane, with a fake worker type whose builder derives its id — which is what
// makes the "declared id is the resolved id" invariant testable.
func newTestRig(t *testing.T, protect ...string) *testRig {
	t.Helper()
	dir := t.TempDir()

	registry := eventbus.NewLayeredRegistry(eventbus.NewMemoryIdentityRegistry())
	engine := eventbus.NewEngine(registry, eventbus.NewMemoryEventStore())
	listener := inprocess.NewInProcListener()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for {
			ch, err := listener.Accept(ctx)
			if err != nil {
				return
			}
			eventbus.Attach(ctx, engine, ch.WorkerID(), ch)
		}
	}()

	signer := eventbus.NewTokenSigner([]byte("test-secret"))
	idst, err := identity.New(filepath.Join(dir, "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	bus := busidentity.New(idst, registry, signer)
	manifests := &memManifests{}
	sup := projprocess.NewSupervisor("http://127.0.0.1:1", filepath.Join(dir, "workers"), func(string, ...any) {})
	t.Cleanup(sup.Shutdown)

	cp := New(Config{
		ProjectID:  "test",
		Manifests:  manifests,
		Registry:   registry,
		Bus:        bus,
		Signer:     signer,
		Engine:     engine,
		Supervisor: sup,
		Protect:    protect,
		Logf:       func(string, ...any) {},
	})

	// A worker type whose builder derives the id from params.name, mirroring
	// how workspace derives an id from its path.
	cp.RegisterBuilder("fake", func(cfg coreworker.WorkerManifest) (coreworker.SpawnSpec, error) {
		if cfg.ID == "" {
			name, _ := cfg.Params["name"].(string)
			cfg.ID = "derived-" + name
		}
		id := cfg.ID
		connect := func() (corebus.WorkerSideChannel, error) {
			if err := builtin.EnsureIdentity(bus, corebus.Identity{WorkerID: id, Type: "fake"}); err != nil {
				return nil, err
			}
			ch := inprocess.NewWorkerSide(id, listener)
			if err := ch.Connect(context.Background(), "inproc://test"); err != nil {
				return nil, err
			}
			return ch, nil
		}
		build := func(ch corebus.WorkerSideChannel) coreworker.ManagedWorker {
			return &fakeWorker{BaseWorker: baseworker.NewBaseWorker(id, ch)}
		}
		return coreworker.SpawnSpec{Manifest: cfg, Connect: connect, Build: build}, nil
	}, builtin.CheckSpawnParams("fake", []builtin.ParamSpec{{Name: "name"}, {Name: "note"}}))

	return &testRig{cp: cp, manifest: cp.manifestCtl, lifecycle: cp.lifecycleCtl, local: cp.local, manager: cp.Manager(), supervisor: sup, manifests: manifests, registry: registry, bus: bus, listener: listener}
}

// create declares and activates in one step, matching the old combined spawn
// used by these tests.
func (r *testRig) create(ctx context.Context, spec coreworker.WorkerManifest) (coreworker.WorkerInfo, error) {
	info, err := r.cp.ManifestController().Create(ctx, spec, coreworker.CreateOptions{})
	if err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if _, err := r.cp.LifecycleController().EnsureActive(ctx, info.ID, coreworker.WakeReason{Kind: coreworker.WakeControl, Note: "test"}); err != nil {
		return coreworker.WorkerInfo{}, err
	}
	if got, ok, _ := r.cp.ManifestController().Get(info.ID); ok {
		return got, nil
	}
	return info, nil
}

func (r *testRig) archive(ctx context.Context, id string, archived bool) error {
	if r.local.isProtected(id) {
		return fmt.Errorf("worker %s is protected and cannot be archived", id)
	}
	if archived {
		if err := r.cp.LifecycleController().Deactivate(ctx, id); err != nil {
			return err
		}
	}
	if err := r.cp.ManifestController().Archive(ctx, id, archived); err != nil {
		return err
	}
	if !archived {
		if _, err := r.cp.LifecycleController().EnsureActive(ctx, id, coreworker.WakeReason{Kind: coreworker.WakeRestore, Note: "unarchive"}); err != nil {
			return err
		}
	}
	return nil
}

func (r *testRig) destroy(ctx context.Context, id string) error {
	if err := r.cp.LifecycleController().Destroy(ctx, id); err != nil {
		return err
	}
	return r.cp.ManifestController().Delete(ctx, id)
}

// TestCreateInProcessDeclaresResolvedID is the regression behind the old
// derived-id bug: the declaration and the reply must carry the id the BUILDER
// produced, not the empty id the caller passed.
func TestCreateInProcessDeclaresResolvedID(t *testing.T) {
	rig := newTestRig(t)
	info, err := rig.create(context.Background(), coreworker.WorkerManifest{
		Type: "fake", Params: map[string]any{"name": "alpha"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.ID != "derived-alpha" {
		t.Fatalf("info.ID = %q, want the id the builder derived", info.ID)
	}
	if info.Placement != coreworker.PlacementInProcess || info.State != "running" {
		t.Fatalf("info = %+v", info)
	}
	d, ok, err := rig.manifests.Get("derived-alpha")
	if err != nil || !ok {
		t.Fatalf("declaration missing: %v %v", ok, err)
	}
	if d.ID != "derived-alpha" || d.Type != "fake" || !IsInProcess(*d) {
		t.Fatalf("declaration = %+v", d)
	}
}

// TestCreateRejectsUnreadParams verifies the type's spawn contract still guards
// the boundary through the controllers.
func TestCreateRejectsUnreadParams(t *testing.T) {
	rig := newTestRig(t)
	_, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: "w1", Type: "fake", Params: map[string]any{"prompt": "x"},
	})
	if err == nil {
		t.Fatal("Create accepted a parameter the type does not read")
	}
	if rig.manager.Has("w1") {
		t.Fatal("the rejected create still registered a worker")
	}
	if _, ok, _ := rig.manifests.Get("w1"); ok {
		t.Fatal("the rejected create still persisted a declaration")
	}
}

// TestLifecycleInProcess walks create → suspend → resume → restart → destroy
// through the controllers, asserting the declaration and the live state stay in
// step.
func TestLifecycleInProcess(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := rig.lifecycle.Suspend(ctx, "w1"); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if info, ok, _ := rig.manifest.Get("w1"); !ok || info.State != "suspended" {
		t.Fatalf("after suspend: %+v (ok=%v)", info, ok)
	}

	if err := rig.lifecycle.Resume(ctx, "w1"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if info, _, _ := rig.manifest.Get("w1"); info.State != "running" {
		t.Fatalf("after resume: %+v", info)
	}

	if err := rig.lifecycle.Restart(ctx, "w1"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if info, _, _ := rig.manifest.Get("w1"); info.State != "running" {
		t.Fatalf("after restart: %+v", info)
	}

	if err := rig.destroy(ctx, "w1"); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if _, ok, _ := rig.manifest.Get("w1"); ok {
		t.Fatal("destroyed worker is still in the catalog")
	}
	if _, ok := rig.registry.Lookup("w1"); ok {
		t.Fatal("destroy did not revoke the bus identity")
	}
}

// TestDestroyRefusesProtected verifies the host itself cannot be removed.
func TestDestroyRefusesProtected(t *testing.T) {
	rig := newTestRig(t, "host")
	if err := rig.cp.Recover(context.Background()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if err := rig.destroy(context.Background(), "host"); err == nil {
		t.Fatal("protected worker was destroyed")
	}
	if err := rig.lifecycle.Suspend(context.Background(), "host"); err == nil {
		t.Fatal("protected worker was suspended")
	}
}

// TestCreateManagedProcess launches a real child process, then stops and
// re-launches it through the lifecycle.
func TestCreateManagedProcess(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	marker := filepath.Join(t.TempDir(), "runs.log")

	info, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "proc", Type: "mcp",
		Placement: coreworker.PlacementManagedProcess,
		Command:   []string{"/bin/sh", "-c", "echo run >> " + marker + "; sleep 60"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.Placement != coreworker.PlacementManagedProcess || info.State != "running" {
		t.Fatalf("info = %+v", info)
	}

	d, ok, _ := rig.manifests.Get("proc")
	if !ok || PlacementOf(*d) != coreworker.PlacementManagedProcess || len(d.Command) == 0 {
		t.Fatalf("declaration = %+v", d)
	}
	// A launched child carries a TEMP credential: the durable identity keeps
	// the grants but no persisted credential; the runtime temp identity is live.
	durable, ok := rig.bus.Lookup("proc")
	if !ok || !durable.Remote {
		t.Fatalf("durable identity = %+v (ok=%v)", durable, ok)
	}
	if cred, ok := rig.bus.Credential("proc"); ok {
		t.Fatalf("managed process persisted a credential: %q", cred)
	}
	if id, ok := rig.registry.Lookup("proc"); !ok || !id.Remote {
		t.Fatalf("runtime identity = %+v (ok=%v): the child needs its temp identity", id, ok)
	}

	waitForFile(t, marker)

	if err := rig.lifecycle.Suspend(ctx, "proc"); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if info, _, _ := rig.manifest.Get("proc"); info.State != "stopped" {
		t.Fatalf("after suspend: %+v", info)
	}
	if err := rig.lifecycle.Resume(ctx, "proc"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := rig.destroy(ctx, "proc"); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if _, ok, _ := rig.manifests.Get("proc"); ok {
		t.Fatal("declaration survived destroy")
	}
	if _, ok := rig.registry.Lookup("proc"); ok {
		t.Fatal("identity survived destroy")
	}
}

// TestCreateUnmanagedProcess verifies a dial-in worker is declared and
// provisioned with a PERSISTED credential, and that nothing is launched.
func TestCreateUnmanagedProcess(t *testing.T) {
	rig := newTestRig(t)
	info, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: "remote", Type: "mcp",
		Placement: coreworker.PlacementUnmanagedProcess,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.Placement != coreworker.PlacementUnmanagedProcess {
		t.Fatalf("info = %+v", info)
	}
	d, ok, _ := rig.manifests.Get("remote")
	if !ok || PlacementOf(*d) != coreworker.PlacementUnmanagedProcess {
		t.Fatalf("declaration = %+v", d)
	}
	durable, ok := rig.bus.Lookup("remote")
	if !ok || !durable.Remote {
		t.Fatalf("durable identity = %+v (ok=%v)", durable, ok)
	}
	cred, ok := rig.bus.Credential("remote")
	if !ok || cred == "" {
		t.Fatal("unmanaged process did not persist a credential")
	}
	id, ok := rig.registry.Lookup("remote")
	if !ok || !id.Remote {
		t.Fatalf("registry identity = %+v (ok=%v)", id, ok)
	}
	if sts := rig.supervisor.List(); len(sts) != 0 {
		t.Fatalf("an unmanaged-process worker must not be supervised: %v", sts)
	}
	// It has no local lifecycle.
	if err := rig.lifecycle.Suspend(context.Background(), "remote"); err == nil {
		t.Fatal("unmanaged-process worker was suspended")
	}
	if err := rig.lifecycle.Restart(context.Background(), "remote"); err == nil {
		t.Fatal("unmanaged-process worker was restarted")
	}
}

// TestCreateSeedsIdentityFromOptions verifies creation-only identity data is
// written before the declaration and stays authoritative across activation.
func TestCreateSeedsIdentityFromOptions(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	pub := []event.PublishPattern{event.NewPublishPattern("custom.*")}
	sub := []event.EventPattern{event.NewPattern("worker.discover")}
	if _, err := rig.manifest.Create(ctx, coreworker.WorkerManifest{ID: "w1", Type: "fake"}, coreworker.CreateOptions{
		Identity: coreworker.IdentitySeed{
			PublishAllow:   pub,
			SubscribeAllow: sub,
			AcceptFrom:     []string{"host"},
		},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	idt, ok := rig.bus.Lookup("w1")
	if !ok || len(idt.PublishAllow) != 1 || idt.PublishAllow[0].Type != "custom.*" || idt.AcceptFrom[0] != "host" {
		t.Fatalf("seeded identity = %+v (ok=%v)", idt, ok)
	}
	if _, err := rig.lifecycle.EnsureActive(ctx, "w1", coreworker.WakeReason{Kind: coreworker.WakeControl}); err != nil {
		t.Fatalf("EnsureActive: %v", err)
	}
	runtime, ok := rig.registry.Lookup("w1")
	if !ok || len(runtime.PublishAllow) != 1 || runtime.PublishAllow[0].Type != "custom.*" {
		t.Fatalf("runtime identity overwrote the seed: %+v (ok=%v)", runtime, ok)
	}
}

// TestCreateEphemeralUsesOptionsIdentity verifies an ephemeral worker writes no
// manifest and keeps its identity and credential only in memory.
func TestCreateEphemeralUsesOptionsIdentity(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	pub := []event.PublishPattern{event.NewPublishPattern("custom.*")}
	info, err := rig.manifest.Create(ctx, coreworker.WorkerManifest{
		ID: "eph", Type: "mcp", Placement: coreworker.PlacementUnmanagedProcess,
	}, coreworker.CreateOptions{
		Identity:  coreworker.IdentitySeed{PublishAllow: pub},
		Ephemeral: true,
	})
	if err != nil {
		t.Fatalf("Create ephemeral: %v", err)
	}
	if info.State != "running" || info.Placement != coreworker.PlacementUnmanagedProcess {
		t.Fatalf("ephemeral info = %+v", info)
	}
	if _, ok, _ := rig.manifests.Get("eph"); ok {
		t.Fatal("ephemeral worker persisted a manifest")
	}
	if _, ok := rig.bus.Lookup("eph"); ok {
		t.Fatal("ephemeral worker persisted a durable identity")
	}
	if tok, ok := rig.bus.Credential("eph"); !ok || tok == "" {
		t.Fatal("ephemeral worker has no in-memory credential")
	}
	runtime, ok := rig.registry.Lookup("eph")
	if !ok || !runtime.Remote || len(runtime.PublishAllow) != 1 || runtime.PublishAllow[0].Type != "custom.*" {
		t.Fatalf("ephemeral runtime identity = %+v (ok=%v)", runtime, ok)
	}
}

// TestCreateRequiresCommandForProcess verifies the launch spec is checked before
// anything is persisted.
func TestCreateRequiresCommandForProcess(t *testing.T) {
	rig := newTestRig(t)
	_, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: "p", Type: "mcp",
		Placement: coreworker.PlacementManagedProcess,
	})
	if err == nil {
		t.Fatal("managed-process create accepted an empty command")
	}
	if _, ok, _ := rig.manifests.Get("p"); ok {
		t.Fatal("rejected create still persisted a declaration")
	}
}

// TestListReportsStoppedAndRunning verifies List() covers declared-but-idle
// workers, which is what the start button is rendered from.
func TestListReportsStoppedAndRunning(t *testing.T) {
	rig := newTestRig(t)
	if err := rig.manifests.Add(&Manifest{ID: "idle", Type: "fake"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: "live", Type: "fake",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	states := map[string]string{}
	for _, info := range rig.manifest.List(false) {
		states[info.ID] = info.State
	}
	if states["idle"] != "stopped" {
		t.Fatalf("idle state = %q, want stopped", states["idle"])
	}
	if states["live"] != "running" {
		t.Fatalf("live state = %q, want running", states["live"])
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.ReadFile(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was never written", path)
}

// TestCreateUnmanagedProcessRejectsParams verifies params are not silently
// ignored: there is no channel to pass them to a self-started worker.
func TestCreateUnmanagedProcessRejectsParams(t *testing.T) {
	rig := newTestRig(t)
	_, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: "remote", Type: "mcp", Params: map[string]any{"K": "V"},
		Placement: coreworker.PlacementUnmanagedProcess,
	})
	if err == nil {
		t.Fatal("unmanaged-process create accepted params")
	}
	if _, ok, _ := rig.manifests.Get("remote"); ok {
		t.Fatal("rejected create persisted a declaration")
	}
}

// TestManagedProcessParamsBecomeEnv verifies a managed-process spec's params are
// lowered into the child environment (and secret references are resolved).
func TestManagedProcessParamsBecomeEnv(t *testing.T) {
	rig := newTestRig(t)
	d := Manifest{
		ID: "p", Type: "probe", Params: map[string]any{"TOKEN": "env://SEP5_TOKEN", "ROOT": "/data"},
		Placement: coreworker.PlacementManagedProcess,
		Command:   []string{"x"},
	}
	t.Setenv("SEP5_TOKEN", "resolved")
	env := rig.lifecycle.launchSpec(d, "cred").Env
	if env["TOKEN"] != "resolved" || env["ROOT"] != "/data" {
		t.Fatalf("env = %+v", env)
	}
}

// TestCreateValidatesIdentityAndMeta verifies the checks that used to live in the
// WebUI's declaration creator: an explicit id must be path/identity safe for
// every placement, and display metadata is validated for every placement too.
func TestCreateValidatesIdentityAndMeta(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	long := strings.Repeat("x", 65)
	for _, tt := range []struct {
		name string
		spec coreworker.WorkerManifest
		want string
	}{
		{"missing type", coreworker.WorkerManifest{}, "type is required"},
		{"id with whitespace", coreworker.WorkerManifest{
			ID: "a b", Type: "fake",
		}, "must not contain"},
		{"id with a slash", coreworker.WorkerManifest{
			ID: "a/b", Type: "mcp",
			Placement: coreworker.PlacementUnmanagedProcess,
		}, "must not contain"},
		{"missing process id", coreworker.WorkerManifest{
			Type:      "mcp",
			Placement: coreworker.PlacementUnmanagedProcess,
		}, "id is required"},
		{"bad label", coreworker.WorkerManifest{
			ID: "r1", Type: "fake", Label: long,
		}, "label"},
	} {
		if _, err := rig.create(ctx, tt.spec); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
}

// TestCreateAcceptsUnicodeID pins the relaxed id rule: the id is a bus identity
// and an event key, not a path, so a non-ASCII name is legal — its state and
// log directories are encoded by helper.DirName instead.
func TestCreateAcceptsUnicodeID(t *testing.T) {
	rig := newTestRig(t)
	const id = "泥鳅"
	if _, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: id, Type: "fake",
	}); err != nil {
		t.Fatalf("Create(%q): %v", id, err)
	}
	if _, ok, err := rig.manifests.Get(id); err != nil || !ok {
		t.Fatalf("manifest %q: ok=%v err=%v", id, ok, err)
	}
}

// TestUpdateEditsDeclarationOnly verifies Update rewrites the declaration (meta +
// params), validates the RESULT, and leaves the live worker untouched.
func TestUpdateEditsDeclarationOnly(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake", Params: map[string]any{"name": "a"},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	before, _, _ := rig.manifest.Get("w1")

	label := "值班"
	info, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{
		Label:  &label,
		Tags:   []string{"ops"},
		Params: map[string]any{"name": "b"},
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if info.State != before.State {
		t.Fatalf("state changed by an edit: %s → %s", before.State, info.State)
	}
	d, ok, _ := rig.manifests.Get("w1")
	if !ok || d.Label != "值班" || len(d.Tags) != 1 || d.Params["name"] != "b" {
		t.Fatalf("declaration = %+v", d)
	}

	// An omitted field is unchanged; an empty params object clears it.
	desc := "note"
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Description: &desc}); err != nil {
		t.Fatalf("Update description: %v", err)
	}
	d, _, _ = rig.manifests.Get("w1")
	if d.Label != "值班" || d.Description != "note" || d.Params["name"] != "b" {
		t.Fatalf("partial edit lost a field: %+v", d)
	}
	// A params patch MERGES: an unrelated key survives, an empty patch is a no-op
	// (omission must not delete), and a nil value clears exactly that key.
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Params: map[string]any{"note": "keep"}}); err != nil {
		t.Fatalf("Update add param: %v", err)
	}
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Params: map[string]any{}}); err != nil {
		t.Fatalf("Update empty params: %v", err)
	}
	if d, _, _ = rig.manifests.Get("w1"); d.Params["name"] != "b" || d.Params["note"] != "keep" {
		t.Fatalf("empty patch cleared params: %+v", d.Params)
	}
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Params: map[string]any{"name": nil}}); err != nil {
		t.Fatalf("Update clear key: %v", err)
	}
	if d, _, _ = rig.manifests.Get("w1"); d.Params["note"] != "keep" {
		t.Fatalf("null cleared more than its key: %+v", d.Params)
	}
	if _, ok := d.Params["name"]; ok {
		t.Fatalf("null did not clear the key: %+v", d.Params)
	}

	// Validation runs on the result: an invalid label is refused and nothing is
	// written.
	bad := " padded"
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Label: &bad}); err == nil {
		t.Fatal("invalid label accepted")
	}
	if d, _, _ = rig.manifests.Get("w1"); d.Label != "值班" {
		t.Fatalf("rejected edit changed the declaration: %+v", d)
	}

	// An unknown id is an error, not a silent create.
	if _, err := rig.manifest.Update(ctx, "nope", coreworker.WorkerPatch{}); err == nil {
		t.Fatal("updating an undeclared worker succeeded")
	}
}

// TestUpdateRejectsUnreadParams verifies the type's param contract still applies
// to an edit: a key the type does not read cannot be written into its declaration.
func TestUpdateRejectsUnreadParams(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	_, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Params: map[string]any{"typo": 1}})
	if err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("err = %v, want the param contract to reject %q", err, "typo")
	}
}

// TestArchiveRoundTrip verifies archive stops a live worker, moves the
// manifest, drops the RUNTIME identity but keeps the durable grants, and that
// unarchive restores and starts it with those grants.
func TestArchiveRoundTrip(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, ok := rig.registry.Lookup("w1"); !ok {
		t.Fatal("a live worker should hold a bus identity")
	}

	if err := rig.archive(ctx, "w1", true); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if _, ok, _ := rig.manifests.Get("w1"); ok {
		t.Fatal("declaration still active after archive")
	}
	if got, _ := rig.manifests.List(true); len(got) != 1 || got[0].ID != "w1" {
		t.Fatalf("archived = %v", got)
	}
	if got := rig.manifest.List(true); len(got) != 1 || got[0].ID != "w1" {
		t.Fatalf("catalog archived = %v", got)
	}
	if _, ok := rig.registry.Lookup("w1"); ok {
		t.Fatal("runtime identity survived archive")
	}
	if _, ok := rig.bus.Lookup("w1"); !ok {
		t.Fatal("durable identity must survive archive so a restore keeps its grants")
	}
	if info, ok, _ := rig.manifest.Get("w1"); ok {
		t.Fatalf("archived worker still in the active catalog: %+v", info)
	}
	// Catalog.List must not leak it either: archiving keeps a suspended entry (so a
	// restore can resume its snapshot), and that entry must stay invisible.
	for _, info := range rig.manifest.List(false) {
		if info.ID == "w1" {
			t.Fatalf("archived worker still listed: %+v", info)
		}
	}

	if err := rig.archive(ctx, "w1", false); err != nil {
		t.Fatalf("Unarchive: %v", err)
	}
	if _, ok, _ := rig.manifests.Get("w1"); !ok {
		t.Fatal("declaration not restored")
	}
	if info, ok, _ := rig.manifest.Get("w1"); !ok || info.State != "running" {
		t.Fatalf("restored worker = %+v, ok=%v; want running", info, ok)
	}
	if _, ok := rig.registry.Lookup("w1"); !ok {
		t.Fatal("unarchive did not re-project the runtime identity")
	}
}

// TestArchiveRefusesProtected verifies the protection that stops the host or the
// WebUI's HIW from being hidden.
func TestArchiveRefusesProtected(t *testing.T) {
	rig := newTestRig(t, "w1")
	if err := rig.cp.Recover(context.Background()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if err := rig.archive(context.Background(), "w1", true); err == nil {
		t.Fatal("archiving a protected worker succeeded")
	}
}

// TestArchiveIsIdempotent verifies a repeated archive/restore is a no-op instead
// of an error (or, worse, a relaunch of a worker that is already running).
func TestArchiveIsIdempotent(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := rig.archive(ctx, "w1", false); err != nil {
		t.Fatalf("archive=false on an active worker: %v", err)
	}
	if err := rig.archive(ctx, "w1", true); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if err := rig.archive(ctx, "w1", true); err != nil {
		t.Fatalf("repeat Archive: %v", err)
	}
	if err := rig.archive(ctx, "w1", false); err != nil {
		t.Fatalf("Unarchive: %v", err)
	}
	if err := rig.archive(ctx, "w1", false); err != nil {
		t.Fatalf("repeat Unarchive: %v", err)
	}
	if err := rig.archive(ctx, "ghost", false); err == nil {
		t.Fatal("restoring an unknown worker succeeded")
	}
}

// TestCreateResolvesProjectPlaceholder verifies the declaration layer resolves
// "{project}" for every create path, so a worker made from a UI form ends up with
// the same fully-resolved params a template-seeded worker has.
func TestCreateResolvesProjectPlaceholder(t *testing.T) {
	rig := newTestRig(t)
	if _, err := rig.create(context.Background(), coreworker.WorkerManifest{
		ID: "w1", Type: "fake", Params: map[string]any{"name": "{project}-ws"},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	d, _, _ := rig.manifests.Get("w1")
	if d.Params["name"] != "test-ws" {
		t.Fatalf("params = %+v, want the project id substituted", d.Params)
	}
}

// TestListSplitsActiveAndArchived verifies the single read view carries the
// display metadata for the active set, and that the archived set is a separate
// List(true) with Archived=true — no second declaration view.
func TestListSplitsActiveAndArchived(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake", Params: map[string]any{"name": "a"}, Label: "值班",
	}); err != nil {
		t.Fatalf("Create w1: %v", err)
	}
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w2", Type: "fake",
	}); err != nil {
		t.Fatalf("Create w2: %v", err)
	}
	active := rig.manifest.List(false)
	if len(active) != 2 {
		t.Fatalf("active = %+v", active)
	}
	for _, info := range active {
		if info.Archived {
			t.Fatalf("active entry marked archived: %+v", info)
		}
		if info.ID == "w1" && (info.Label != "值班" || info.Params["name"] != "a") {
			t.Fatalf("w1 view = %+v", info)
		}
	}

	if err := rig.archive(ctx, "w2", true); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if got := rig.manifest.List(false); len(got) != 1 || got[0].ID != "w1" {
		t.Fatalf("active after archive = %+v", got)
	}
	archived := rig.manifest.List(true)
	if len(archived) != 1 || archived[0].ID != "w2" || !archived[0].Archived {
		t.Fatalf("archived = %+v", archived)
	}
	if _, ok, _ := rig.manifest.Get("w2"); ok {
		t.Fatal("an archived worker must not appear in the active Get")
	}
}

// pointStore implements lifecycle.WorkerStore plus the LoadState extension;
// LoadAll fails the test so a call proves the assembly took the whole-store
// fallback instead of the point read.
type pointStore struct {
	rec lifecycle.StateRecord
	ok  bool
}

func (p *pointStore) SaveState(string, coreworker.WorkerState, []byte) error { return nil }
func (p *pointStore) LoadAll() ([]lifecycle.StateRecord, error) {
	panic("LoadAll must not be called when the store supports LoadState")
}
func (p *pointStore) Delete(string) error { return nil }
func (p *pointStore) LoadState(id string) (lifecycle.StateRecord, bool, error) {
	return p.rec, p.ok && p.rec.ID == id, nil
}

// scanStore is a plain WorkerStore without the point-read extension.
type scanStore struct {
	recs []lifecycle.StateRecord
}

func (s *scanStore) SaveState(string, coreworker.WorkerState, []byte) error { return nil }
func (s *scanStore) LoadAll() ([]lifecycle.StateRecord, error)              { return s.recs, nil }
func (s *scanStore) Delete(string) error                                    { return nil }

func TestControlPlaneStateUsesPointRead(t *testing.T) {
	cp := &ControlPlane{state: &pointStore{
		rec: lifecycle.StateRecord{ID: "user", Snapshot: []byte(`{"inbox":[]}`)},
		ok:  true,
	}}
	snap, ok, err := cp.State("user")
	if err != nil || !ok || string(snap) != `{"inbox":[]}` {
		t.Fatalf("State(user) = %q, ok %v, err %v", snap, ok, err)
	}
	if snap, ok, err := cp.State("other"); err != nil || ok || snap != nil {
		t.Fatalf("State(other) = %q, ok %v, err %v; want missing", snap, ok, err)
	}
}

func TestControlPlaneStateFallsBackToLoadAll(t *testing.T) {
	cp := &ControlPlane{state: &scanStore{recs: []lifecycle.StateRecord{
		{ID: "user", Snapshot: []byte(`{"inbox":[]}`)},
	}}}
	snap, ok, err := cp.State("user")
	if err != nil || !ok || string(snap) != `{"inbox":[]}` {
		t.Fatalf("State(user) = %q, ok %v, err %v", snap, ok, err)
	}
}

// TestUpdateSubscribeReplacesAndNilKeeps pins the WorkerPatch.Subscribe rule:
// nil leaves the runtime subscription alone, a non-nil slice replaces it, and
// an empty non-nil slice clears it (back to no extra narrowing).
func TestUpdateSubscribeReplacesAndNilKeeps(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	sub := []event.EventPattern{{Type: "worker.input", SourceID: "*"}, {Type: "issue.labeled", SourceID: "gh"}}
	if err := rig.bus.UpdateACL("w1", nil, []event.EventPattern{{Type: "*"}}); err != nil {
		t.Fatalf("seed SubscribeAllow: %v", err)
	}
	info, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Subscribe: sub})
	if err != nil {
		t.Fatalf("Update subscribe: %v", err)
	}
	if len(info.Subscribe) != 2 || info.Subscribe[0].Type != "worker.input" {
		t.Fatalf("info subscribe = %+v", info.Subscribe)
	}
	d, _, _ := rig.manifests.Get("w1")
	if len(d.Subscribe) != 2 || d.Subscribe[1].SourceID != "gh" {
		t.Fatalf("manifest subscribe = %+v", d.Subscribe)
	}
	// An omitted Subscribe (nil) leaves the declaration unchanged.
	label := "x"
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Label: &label}); err != nil {
		t.Fatalf("Update label: %v", err)
	}
	if d, _, _ = rig.manifests.Get("w1"); len(d.Subscribe) != 2 {
		t.Fatalf("nil subscribe cleared it: %+v", d.Subscribe)
	}
	// A non-nil empty slice clears it.
	if _, err := rig.manifest.Update(ctx, "w1", coreworker.WorkerPatch{Subscribe: []event.EventPattern{}}); err != nil {
		t.Fatalf("Update clear subscribe: %v", err)
	}
	if d, _, _ = rig.manifests.Get("w1"); len(d.Subscribe) != 0 {
		t.Fatalf("empty subscribe did not clear: %+v", d.Subscribe)
	}
}

func TestConfigPatcherMapsFieldsAndEnforcesSubscribeAllow(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	if _, err := rig.create(ctx, coreworker.WorkerManifest{
		ID: "w1", Type: "fake", Params: map[string]any{"name": "one"},
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := rig.bus.UpdateACL("w1", nil, []event.EventPattern{{Type: "*"}}); err != nil {
		t.Fatalf("seed SubscribeAllow: %v", err)
	}
	patcher := rig.cp.ConfigPatcher("w1")
	if patcher == nil {
		t.Fatal("ConfigPatcher returned nil")
	}
	err := patcher.PatchConfig(ctx, map[string]any{
		"label":       "Renamed",
		"description": "desc",
		"tags":        []string{"ops/backup"},
		"subscribe":   []event.EventPattern{event.NewPattern("worker.health")},
		"note":        "kept as param",
	})
	if err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}
	info, ok, err := rig.manifest.Get("w1")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if info.Label != "Renamed" || info.Description != "desc" || len(info.Tags) != 1 || info.Tags[0] != "ops/backup" {
		t.Fatalf("metadata not patched: %+v", info)
	}
	if len(info.Subscribe) != 1 || info.Subscribe[0].Type != "worker.health" {
		t.Fatalf("Subscribe = %+v, want worker.health", info.Subscribe)
	}
	if info.Params["note"] != "kept as param" {
		t.Fatalf("params = %+v, want note param", info.Params)
	}

	if err := rig.bus.UpdateACL("w1", nil, []event.EventPattern{event.NewPattern("worker.health")}); err != nil {
		t.Fatalf("narrow SubscribeAllow: %v", err)
	}
	if err := patcher.PatchConfig(ctx, map[string]any{
		"subscribe": []event.EventPattern{event.NewPattern("worker.input")},
	}); err == nil {
		t.Fatal("patch with uncovered subscribe succeeded")
	}
	info, _, _ = rig.manifest.Get("w1")
	if len(info.Subscribe) != 1 || info.Subscribe[0].Type != "worker.health" {
		t.Fatalf("failed patch changed Subscribe: %+v", info.Subscribe)
	}
}
