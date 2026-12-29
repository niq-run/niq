package worker

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

func TestManifestFromSpawnCarriesMeta(t *testing.T) {
	cfg := coreworker.WorkerConfig{
		ID:          "oncall",
		Type:        "reason",
		Params:      map[string]any{"id": "oncall", "type": "reason"},
		Label:       "值班机器人",
		Tags:        []string{"work", "ops/backup"},
		Description: "值班专用",
	}
	decl := ManifestFromSpec(coreworker.WorkerSpec{WorkerConfig: cfg})
	if decl.ID != "oncall" || decl.Type != "reason" {
		t.Fatalf("decl base = %+v", decl)
	}
	if len(decl.Tags) != 2 || decl.Tags[0] != "work" || decl.Tags[1] != "ops/backup" {
		t.Fatalf("decl tags = %#v", decl.Tags)
	}
	if decl.Description != "值班专用" {
		t.Fatalf("decl description = %q", decl.Description)
	}
	if decl.Label != "值班机器人" {
		t.Fatalf("decl label = %q", decl.Label)
	}
	// Params stay verbatim (construction params only).
	if decl.Params["label"] != nil || decl.Params["tags"] != nil || decl.Params["description"] != nil {
		t.Fatalf("display metadata leaked into params: %+v", decl.Params)
	}
}

func TestManifestSubscribeRoundTrip(t *testing.T) {
	sub := []event.EventPattern{{Type: "worker.input", SourceID: "*"}, {Type: "issue.labeled", SourceID: "gh"}}
	spec := coreworker.WorkerSpec{WorkerConfig: coreworker.WorkerConfig{
		ID: "w", Type: "reason", Subscribe: sub,
	}}
	m := ManifestFromSpec(spec)
	if len(m.Subscribe) != 2 || m.Subscribe[0].Type != "worker.input" || m.Subscribe[1].SourceID != "gh" {
		t.Fatalf("manifest subscribe = %+v", m.Subscribe)
	}
	cfg := SpawnConfig(m)
	if len(cfg.Subscribe) != 2 || cfg.Subscribe[0].Type != "worker.input" {
		t.Fatalf("spawn config subscribe = %+v", cfg.Subscribe)
	}
	// Copies are independent: mutating the returned config must not change the manifest.
	cfg.Subscribe[0].Type = "other"
	if m.Subscribe[0].Type != "worker.input" {
		t.Fatalf("subscribe aliased: %+v", m.Subscribe)
	}
}
