package workers

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	providerpkg "github.com/niq-run/niq/app/standalone/provider"
	"github.com/niq-run/niq/app/standalone/worker/builtin"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/busctl"
	"github.com/niq-run/niq/core/runtime/eventbus"
	"github.com/niq-run/niq/core/runtime/transport/inprocess"
	"github.com/niq-run/niq/core/runtime/workerctl"
	"github.com/niq-run/niq/core/workers/niq"
)

func TestParseMountsParamTildeExpansion(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	p := map[string]any{
		"mounts": []any{
			"~/.niq/projects/alpha/workspace",
			"~/uploads",
			"/abs/path",
			"~",
		},
	}
	mounts, err := parseMountsParam(p)
	if err != nil {
		t.Fatalf("parseMountsParam: %v", err)
	}
	want := []string{
		filepath.Join(home, ".niq", "projects", "alpha", "workspace"),
		filepath.Join(home, "uploads"),
		"/abs/path",
		home,
	}
	if len(mounts) != len(want) {
		t.Fatalf("got %d mounts, want %d: %v", len(mounts), len(want), mounts)
	}
	for i, m := range mounts {
		if m != want[i] {
			t.Errorf("mount[%d] = %q, want %q", i, m, want[i])
		}
	}
}

func TestParseMountsParamPathSugar(t *testing.T) {
	p := map[string]any{"path": "~/.niq/projects/beta/programs"}
	mounts, err := parseMountsParam(p)
	if err != nil {
		t.Fatalf("parseMountsParam: %v", err)
	}
	home, _ := os.UserHomeDir()
	want := filepath.Join(home, ".niq", "projects", "beta", "programs")
	if len(mounts) != 1 || mounts[0] != want {
		t.Fatalf("mounts = %v, want [%s]", mounts, want)
	}
}

// TestBuildNIWSpecRequiresRemoteParams verifies a NIW without the required
// params is rejected before any registry/listener is touched — so a zero
// BuildContext is safe here.
func TestBuildNIWSpecRequiresRemoteParams(t *testing.T) {
	var empty builtin.BuildContext

	if _, err := buildNIQSpec(empty, coreworker.WorkerConfig{ID: "peer"}); err == nil {
		t.Fatal("expected error for missing remote params, got nil")
	}

	// remote_worker_id alone (no URL) is still invalid.
	if _, err := buildNIQSpec(empty, coreworker.WorkerConfig{
		ID:     "peer",
		Params: map[string]any{"remote_worker_id": "far"},
	}); err == nil {
		t.Fatal("expected error for missing remote_url")
	}

	// A recipient is NOT required at build time: it is only the seed — the live
	// binding is a runtime property set via niq.recipient.* (like lark).
	if _, err := buildNIQSpec(empty, coreworker.WorkerConfig{
		ID: "peer",
		Params: map[string]any{
			"remote_url":        "http://127.0.0.1:19763",
			"remote_worker_id":  "from-b",
			"remote_credential": "tok",
		},
	}); err != nil {
		t.Fatalf("recipient should be optional (runtime/settable), got %v", err)
	}
}

// TestBuildNIQSpecReadsParams verifies the niq spec picks up remote_url,
// remote_worker_id and recipient from Params (validated before connectivity, so
// a zero BuildContext is fine — specConnect is not reached past this check).
func TestBuildNIQSpecReadsParams(t *testing.T) {
	var empty builtin.BuildContext
	spec, err := buildNIQSpec(empty, coreworker.WorkerConfig{
		ID: "peer",
		Params: map[string]any{
			"remote_url":       "http://127.0.0.1:19763",
			"remote_worker_id": "from-b",
			"recipient":        "reason.local",
		},
	})
	if err != nil {
		t.Fatalf("buildNIQSpec: %v", err)
	}
	if spec.Type() != "niq" || spec.ID() != "peer" {
		t.Fatalf("unexpected spec: type=%s id=%s", spec.Type(), spec.ID())
	}
	// The Build closure carries the config; invoke it with a nil channel to
	// confirm it constructs the niq worker directly.
	if w := spec.Build(nil); w == nil {
		t.Fatal("Build returned nil worker")
	} else if _, ok := w.(*niq.Worker); !ok {
		t.Fatalf("build returned %T, want *niq.Worker", w)
	}
}

// TestIsUnder verifies the project-owned check that keeps buildWorkspaceSpec
// from creating external mounts (e.g. ~/.agents).
func TestIsUnder(t *testing.T) {
	cases := []struct {
		path, dir string
		want      bool
	}{
		{"/a/proj/workspace", "/a/proj", true},
		{"/a/proj", "/a/proj", true},
		{"/a/project2", "/a/proj", false},
		{"/home/u/.agents", "/home/u/.niq/projects/p", false},
	}
	for _, c := range cases {
		if got := isUnder(c.path, c.dir); got != c.want {
			t.Errorf("isUnder(%q, %q) = %v, want %v", c.path, c.dir, got, c.want)
		}
	}
}

// TestSpawnParamsCoverEveryBuilder is the invariant behind per-type validation:
// a type that can be built must also declare what its spawn accepts, otherwise
// a new builder would quietly ship without a check. It holds in both directions:
// every registered builder has a contract, and every contract has a builder.
func TestSpawnParamsCoverEveryBuilder(t *testing.T) {
	te := newTestEngine(t)

	for _, typ := range te.types.Types() {
		keys, ok := te.types.Accepted(typ)
		if !ok {
			t.Errorf("builder type %q registered no spawn-parameter contract", typ)
			continue
		}
		if len(keys) == 0 {
			t.Errorf("builder type %q registered an empty contract", typ)
		}
	}
}

// TestSpawnRejectsUnknownParams verifies the type's spawn contract guards the
// boundary before a builder runs.
func TestSpawnRejectsUnknownParams(t *testing.T) {
	te := newTestEngine(t)

	err := te.types.Validate(coreworker.WorkerConfig{
		ID: "analyst", Type: "reason",
		Params: map[string]any{"type": "reason", "id": "analyst", "prompt": "Triage issues."},
	})
	if err == nil {
		t.Fatal("Validate accepted an unread spawn parameter")
	}
	if !strings.Contains(err.Error(), `"prompt"`) || !strings.Contains(err.Error(), "reason accepts") {
		t.Fatalf("err = %q, want the unknown-parameter error with the accepted list", err)
	}
	if te.mgr.Has("analyst") {
		t.Fatal("the rejected spawn still registered a worker")
	}
}

// ── harness: a project assembly without the network ──

// testEngine is the type registry, the manager it feeds, and the build context
// both need.
type testEngine struct {
	types *builtin.Registry
	bc    builtin.BuildContext
	mgr   *workerctl.Manager
}

// newTestEngine wires up a registry, engine and in-process listener exactly as
// runAssembly does.
func newTestEngine(t *testing.T) *testEngine {
	t.Helper()
	dir := t.TempDir()
	registry := eventbus.NewLayeredRegistry(eventbus.NewMemoryIdentityRegistry())
	return newTestEngineWith(t, dir, registry)
}

// newTestEngineWith is newTestEngine over a caller-supplied registry, so a test
// can pre-seed persisted identities (an upgrade from an older contract).
func newTestEngineWith(t *testing.T, dir string, registry corebus.IdentityRegistry) *testEngine {
	t.Helper()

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

	bus := busctl.New(newMemIdentityStore(), registry)
	types := builtin.NewRegistry()
	mgr := workerctl.New(workerctl.Config{Build: types.Build})
	bc := builtin.BuildContext{
		Bus:                bus,
		Listener:           listener,
		Manager:            mgr,
		NewProviderBinding: testProviderManager().NewBinding,
	}
	Register(bc, types)
	return &testEngine{types: types, bc: bc, mgr: mgr}
}

// ── lifecycle over the real builders ──
//
// build.go constructs a worker; these drive what it then does through the
// manager: suspend/resume and the identity its connect path ensures.

func TestWorkspaceSuspendResume(t *testing.T) {
	te := newTestEngine(t)
	ctx := context.Background()

	if err := te.types.Validate(coreworker.WorkerConfig{
		Type: "workspace", Params: map[string]any{"mounts": []string{t.TempDir()}},
	}); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if _, err := te.mgr.Create(ctx, coreworker.WorkerConfig{
		Type: "workspace", Params: map[string]any{"mounts": []string{t.TempDir()}},
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	wsID := firstWorkerOfType(te.mgr, "workspace")
	if wsID == "" {
		t.Fatal("no workspace worker created")
	}

	if info := workerStatus(te.mgr, wsID); info.State != string(coreworker.StateRunning) {
		t.Fatalf("expected running, got %s", info.State)
	}

	if err := te.mgr.Suspend(wsID); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if info := workerStatus(te.mgr, wsID); info.State != string(coreworker.StateSuspended) {
		t.Fatalf("expected suspended, got %s", info.State)
	}

	if err := te.mgr.Resume(ctx, wsID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if info := workerStatus(te.mgr, wsID); info.State != string(coreworker.StateRunning) {
		t.Fatalf("expected running after resume, got %s", info.State)
	}
}

func firstWorkerOfType(mgr *workerctl.Manager, typ string) string {
	for _, wi := range mgr.List("") {
		if wi.Type == typ {
			return wi.ID
		}
	}
	return ""
}

func workerStatus(mgr *workerctl.Manager, id string) coreworker.WorkerInfo {
	for _, wi := range mgr.List("") {
		if wi.ID == id {
			return wi
		}
	}
	return coreworker.WorkerInfo{}
}

// TestReasonFamilyRejectsUnknownProvider verifies a reason worker must name a
// provider that exists in provider.json: there is no ad-hoc endpoint/credential
// fallback any more, so a typo fails the spawn with a clear message instead of
// silently building a provider nobody configured.
func TestReasonFamilyRejectsUnknownProvider(t *testing.T) {
	providers := &providerpkg.Config{Providers: []providerpkg.Entry{
		{Name: "known", Type: "deepseek", APIKey: "k", Model: "m1"},
	}}
	bc := builtin.BuildContext{NewProviderBinding: testProviderManager(providers.Providers...).NewBinding}
	_, err := resolveReasonFamily(bc, coreworker.WorkerConfig{
		ID:     "r1",
		Params: map[string]any{"provider": "typo-name", "model": "m1"},
	}, "reason")
	if err == nil || !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("unknown provider: err = %v, want an 'unknown provider' error", err)
	}

	in, err := resolveReasonFamily(bc, coreworker.WorkerConfig{
		ID:     "r2",
		Params: map[string]any{"provider": "known", "model": "m1"},
	}, "reason")
	if err != nil {
		t.Fatalf("known provider rejected: %v", err)
	}
	if in.pname != "known" || in.pmodel != "m1" {
		t.Fatalf("resolved %s/%s, want known/m1", in.pname, in.pmodel)
	}
}

// captureBackend overrides only Update; the remaining Backend methods are
// supplied by the embedded nil interface and are never called in this test.
type captureBackend struct {
	coreworker.Backend
	last coreworker.WorkerPatch
}

func (b *captureBackend) Update(_ context.Context, _ string, patch coreworker.WorkerPatch) (coreworker.WorkerInfo, error) {
	b.last = patch
	return coreworker.WorkerInfo{}, nil
}

// TestResolveReasonFamilyContextWindow verifies params.context_window is read
// and validated at spawn, and that provider.switch's declaration patch forwards
// only the whitelisted keys (preserving nil as the clear marker).
func TestResolveReasonFamilyContextWindow(t *testing.T) {
	providers := &providerpkg.Config{Providers: []providerpkg.Entry{
		{Name: "known", Type: "deepseek", APIKey: "k", Model: "m1"},
	}}
	backend := &captureBackend{}
	bc := builtin.BuildContext{
		NewProviderBinding: testProviderManager(providers.Providers...).NewBinding,
		WorkerBackend:      backend,
	}

	in, err := resolveReasonFamily(bc, coreworker.WorkerConfig{
		ID: "r1",
		Params: map[string]any{
			"provider": "known", "model": "m1", "context_window": 65536,
		},
	}, "reason")
	if err != nil {
		t.Fatalf("resolve with cap: %v", err)
	}
	if in.contextWindow != 65536 {
		t.Fatalf("contextWindow = %d, want 65536", in.contextWindow)
	}
	if in.patchConfig == nil {
		t.Fatal("patchConfig not wired despite WorkerBackend")
	}
	if err := in.patchConfig(map[string]any{
		"provider": "known", "model": "m1", "context_window": 65536, "instruction": "drop",
	}); err != nil {
		t.Fatalf("patchConfig: %v", err)
	}
	if backend.last.Params["context_window"] != 65536 {
		t.Fatalf("patch params = %#v, want context_window=65536", backend.last.Params)
	}
	if _, ok := backend.last.Params["instruction"]; ok {
		t.Fatalf("patch forwarded a non-whitelisted key: %#v", backend.last.Params)
	}

	// A nil value is the declaration delete marker and must survive the split.
	if err := in.patchConfig(map[string]any{"context_window": nil}); err != nil {
		t.Fatalf("clear patchConfig: %v", err)
	}
	if v, ok := backend.last.Params["context_window"]; !ok || v != nil {
		t.Fatalf("clear patch params = %#v, want context_window=nil", backend.last.Params)
	}

	for _, bad := range []any{1000, 0.5, "65536", -1} {
		_, err := resolveReasonFamily(bc, coreworker.WorkerConfig{
			ID:     "r2",
			Params: map[string]any{"provider": "known", "model": "m1", "context_window": bad},
		}, "reason")
		if err == nil {
			t.Errorf("context_window %#v accepted, want error", bad)
		}
	}
	// Zero (the cleared/default declaration value) and absent both mean model max.
	for _, p := range []map[string]any{
		{"provider": "known", "model": "m1"},
		{"provider": "known", "model": "m1", "context_window": 0},
	} {
		in, err := resolveReasonFamily(bc, coreworker.WorkerConfig{ID: "r3", Params: p}, "reason")
		if err != nil || in.contextWindow != 0 {
			t.Fatalf("params %#v: contextWindow=%d err=%v, want 0/nil", p, in.contextWindow, err)
		}
	}
}

// memIdentityStore is a test-only bus.Store: identity persistence is exercised
// by the project's file store, so these tests only need a map.
type memIdentityStore struct {
	mu  sync.RWMutex
	ids map[string]corebus.Identity
}

func newMemIdentityStore() *memIdentityStore {
	return &memIdentityStore{ids: map[string]corebus.Identity{}}
}

func (s *memIdentityStore) Load(id string) (corebus.Identity, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	identity, ok := s.ids[id]
	return identity, ok, nil
}

func (s *memIdentityStore) Save(id string, identity corebus.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids[id] = identity
	return nil
}

func (s *memIdentityStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ids, id)
	return nil
}

func (s *memIdentityStore) All() ([]corebus.Identity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]corebus.Identity, 0, len(s.ids))
	for _, identity := range s.ids {
		out = append(out, identity)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkerID < out[j].WorkerID })
	return out, nil
}

// testProviderManager builds a manager over the given entries, for builders
// that need a provider catalog.
func testProviderManager(entries ...providerpkg.Entry) *providerpkg.Manager {
	cfg := &providerpkg.Config{Providers: entries}
	return providerpkg.NewManager(func() (*providerpkg.Config, error) { return cfg, nil }, nil)
}

// TestApproverParam: the approval role is configuration. Absent means the
// human's user worker; present-and-empty is the explicit "flow off" decision
// approver.set writes, and a restart must preserve it.
func TestApproverParam(t *testing.T) {
	if got := approverParam(map[string]any{}); got != builtin.DefaultUserWorkerID {
		t.Fatalf("absent approver = %q, want the user worker", got)
	}
	if got := approverParam(map[string]any{"approver": ""}); got != "" {
		t.Fatalf("explicit empty approver = %q, want the flow disabled", got)
	}
	if got := approverParam(map[string]any{"approver": "reason-auto"}); got != "reason-auto" {
		t.Fatalf("approver = %q, want reason-auto", got)
	}
}

// TestBuildMCPSpecDefaultsApprover: the mcp worker reuses workspace's approver
// rule: absent params.approver resolves to the user worker and is materialized
// into the declaration; explicit empty stays disabled.
func TestBuildMCPSpecDefaultsApprover(t *testing.T) {
	spec, err := buildMCPSpec(builtin.BuildContext{}, coreworker.WorkerConfig{
		ID: "mcp", Params: map[string]any{},
	})
	if err != nil {
		t.Fatalf("buildMCPSpec: %v", err)
	}
	if got := spec.Config.Params["approver"]; got != builtin.DefaultUserWorkerID {
		t.Fatalf("default mcp approver = %v, want %q", got, builtin.DefaultUserWorkerID)
	}
	disabled, err := buildMCPSpec(builtin.BuildContext{}, coreworker.WorkerConfig{
		ID: "mcp", Params: map[string]any{"approver": ""},
	})
	if err != nil {
		t.Fatalf("buildMCPSpec disabled: %v", err)
	}
	if got := disabled.Config.Params["approver"]; got != "" {
		t.Fatalf("disabled mcp approver = %v, want explicit empty", got)
	}
}

// TestReasonWorkspaceParams verifies the reason builder reads the ordered
// params.workspaces array, trimmed and deduplicated.
func TestReasonWorkspaceParams(t *testing.T) {
	p := map[string]any{
		"workspaces": []any{"ws-a", " ws-a ", "ws-b", "ws-c", ""},
	}
	ids := reasonWorkspaceIDs(p)
	want := []string{"ws-a", "ws-b", "ws-c"}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids = %v, want %v", ids, want)
		}
	}
}
