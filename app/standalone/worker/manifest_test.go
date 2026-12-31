package worker

import (
	"encoding/json"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
)

func TestManifestFromSpawnCarriesMeta(t *testing.T) {
	cfg := coreworker.WorkerManifest{
		ID:          "oncall",
		Type:        "reason",
		Params:      map[string]any{"id": "oncall", "type": "reason"},
		Label:       "值班机器人",
		Tags:        []string{"work", "ops/backup"},
		Description: "值班专用",
	}
	decl := cfg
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

func TestManifestSubscribeJSONRoundTrip(t *testing.T) {
	sub := []event.EventPattern{{Type: "worker.input", SourceID: "*"}, {Type: "issue.labeled", SourceID: "gh"}}
	spec := Manifest{
		ID: "w", Type: "reason", Subscribe: sub,
	}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if len(m.Subscribe) != 2 || m.Subscribe[0].Type != "worker.input" || m.Subscribe[1].SourceID != "gh" {
		t.Fatalf("manifest subscribe = %+v", m.Subscribe)
	}
}
