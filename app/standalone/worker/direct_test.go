package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
	projworkers "github.com/niq-run/niq/app/standalone/worker/builtin/workers"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/runtime/eventbus"
)

// TestDirectBuiltinsStartWithoutDeclarations exercises the real direct table:
// host, directory, history, timer and program are injected through
// RegisterBuiltins, recover through the manager with no workers.json entries,
// and show up as read-only builtin roster entries. The stale timer grant is
// overwritten by the code-owned ACL on boot.
func TestDirectBuiltinsStartWithoutDeclarations(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()

	// A legacy/user-edited ACL on a direct builtin must be replaced by code.
	if err := rig.bus.Register(corebus.Identity{
		WorkerID:     "timer",
		Type:         "timer",
		PublishAllow: []event.PublishPattern{event.NewPublishPattern("stale.event")},
	}); err != nil {
		t.Fatalf("seed stale timer identity: %v", err)
	}

	bc := builtin.BuildContext{
		ProjectID:    "test",
		Bus:          rig.bus,
		Listener:     rig.listener,
		Manager:      rig.manager,
		Manifest:     rig.cp.Manifest(),
		Lifecycle:    rig.cp.LifecycleController(),
		EventStore:   eventbus.NewMemoryEventStore(),
		ProgramsRoot: t.TempDir(),
		TypeNames:    rig.cp.TypeNames,
		TypeSpecs:    rig.cp.TypeSpecs,
	}
	direct, err := projworkers.Direct(bc)
	if err != nil {
		t.Fatalf("Direct: %v", err)
	}
	if len(direct) != 5 {
		t.Fatalf("direct builtins = %d, want 5 (host, directory, history, timer, program)", len(direct))
	}
	if err := rig.cp.RegisterBuiltins(direct); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	if err := rig.cp.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	t.Cleanup(func() { _ = rig.cp.Stop(context.Background()) })

	wantIDs := []string{"host", "directory", "history", "timer", "program"}
	for _, id := range wantIDs {
		if !rig.manager.Has(id) {
			t.Errorf("builtin %s was not started by recovery", id)
		}
		info, ok, err := rig.manifest.Get(id)
		if err != nil || !ok {
			t.Fatalf("Get(%s) = ok=%v err=%v", id, ok, err)
		}
		if !info.Builtin || !info.Protected || info.Placement != coreworker.PlacementInProcess || info.State != "running" {
			t.Errorf("%s info = %+v, want builtin/protected/running in-process", id, info)
		}
		if _, ok, _ := rig.manifests.Get(id); ok {
			t.Errorf("builtin %s was written to the manifest store", id)
		}
	}

	// The timer's stale grant was replaced by the table's code-owned ACL.
	var timerSpec builtin.Direct
	for _, d := range direct {
		if d.ID == "timer" {
			timerSpec = d
		}
	}
	idt, ok := rig.bus.Lookup("timer")
	if !ok {
		t.Fatal("timer identity missing after recovery")
	}
	if len(idt.PublishAllow) != len(timerSpec.PublishAllow) {
		t.Fatalf("timer publish = %+v, want code-owned %+v", idt.PublishAllow, timerSpec.PublishAllow)
	}
	if idt.PublishAllow[0].Type == "stale.event" {
		t.Fatal("stale timer ACL survived recovery")
	}
	if len(idt.SubscribeAllow) != 1 || idt.SubscribeAllow[0].Type != "worker.health" {
		t.Fatalf("timer subscribe = %+v, want [worker.health]", idt.SubscribeAllow)
	}

	// The active roster contains all builtins; the archived view does not.
	active := map[string]coreworker.WorkerInfo{}
	for _, info := range rig.manifest.List(false) {
		active[info.ID] = info
	}
	for _, id := range wantIDs {
		if info, ok := active[id]; !ok || !info.Builtin {
			t.Errorf("active List missing builtin %s: %+v", id, info)
		}
	}
	for _, info := range rig.manifest.List(true) {
		if info.Builtin {
			t.Errorf("archived List exposed builtin %s", info.ID)
		}
	}

	// Builtins are read-only through every host lifecycle/edit path.
	for _, id := range wantIDs {
		if err := rig.lifecycle.Suspend(ctx, id); err == nil {
			t.Errorf("Suspend(%s) succeeded", id)
		}
		if err := rig.lifecycle.Restart(ctx, id); err == nil {
			t.Errorf("Restart(%s) succeeded", id)
		}
		if err := rig.manifest.Archive(ctx, id, true); err == nil {
			t.Errorf("Archive(%s) succeeded", id)
		}
		if err := rig.lifecycle.Destroy(ctx, id); err == nil {
			t.Errorf("Destroy(%s) succeeded", id)
		}
		if err := rig.lifecycle.Resume(ctx, id); err == nil {
			t.Errorf("Resume(%s) succeeded", id)
		}
		if _, err := rig.manifest.Update(ctx, id, coreworker.WorkerPatch{Label: strPtr("x")}); err == nil {
			t.Errorf("Update(%s) succeeded", id)
		}
	}
	// Declaring one in workers.json is rejected before anything is persisted.
	_, err = rig.manifest.Create(ctx, coreworker.WorkerSpec{
		WorkerConfig: coreworker.WorkerConfig{ID: "timer2", Type: "timer"},
	})
	if err == nil || !strings.Contains(err.Error(), "built-in infrastructure") {
		t.Fatalf("Create(type=timer) err = %v, want direct-builtin rejection", err)
	}
}

func strPtr(s string) *string { return &s }
