package directory

import (
	"encoding/json"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

type stubRoster []Record

func (s stubRoster) Roster() []Record { return s }

func TestDirectoryUsesRosterBackend(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{
		ID:     "directory",
		Events: ch,
		Roster: stubRoster{
			{WorkerID: "workspace", Type: "workspace", Description: "files and commands", State: "active"},
			{WorkerID: "sleepy", Type: "reason", Description: "sleeping thinker", State: "inactive"},
		},
	})
	invoke(w, TypeSearch, map[string]any{})
	var resp struct {
		Total   int `json:"total"`
		Workers []struct {
			WorkerID string `json:"worker_id"`
			Type     string `json:"type"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(ch.result()), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Total != 1 || len(resp.Workers) != 1 || resp.Workers[0].WorkerID != "workspace" {
		t.Fatalf("roster = %+v, want only active workspace", resp)
	}
	invoke(w, TypeSearch, map[string]any{"query": "files"})
	if err := json.Unmarshal([]byte(ch.result()), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Total != 1 || len(resp.Workers) != 1 || resp.Workers[0].WorkerID != "workspace" {
		t.Fatalf("query roster = %+v, want workspace", resp)
	}
}

func TestDirectoryRosterBackendFallsBackToBusForLegacyWorkers(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{
		ID:     "directory",
		Events: ch,
		Roster: stubRoster{
			{WorkerID: "internal", Type: "reason", Description: "registry worker", State: "active"},
			{WorkerID: "sleepy", Type: "reason", Description: "sleeping", State: "inactive"},
		},
	})
	recall(w, event.TypeWorkerReady, "external", map[string]any{"type": "mcp", "description": "legacy dial-in"})
	recall(w, event.TypeWorkerReady, "sleepy", map[string]any{"type": "reason", "description": "stale ready"})
	invoke(w, TypeSearch, map[string]any{})
	var resp struct {
		Total   int `json:"total"`
		Workers []struct {
			WorkerID string `json:"worker_id"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(ch.result()), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Total != 2 {
		t.Fatalf("roster total = %d (%+v), want internal + external", resp.Total, resp.Workers)
	}
	byID := map[string]bool{}
	for _, x := range resp.Workers {
		byID[x.WorkerID] = true
	}
	if !byID["internal"] || !byID["external"] || byID["sleepy"] {
		t.Fatalf("roster = %+v, want internal+external and no inactive sleepy", resp.Workers)
	}
}
