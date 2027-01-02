package directory

import (
	"encoding/json"
	"testing"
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
