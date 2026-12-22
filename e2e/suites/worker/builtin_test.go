//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// workerView mirrors the read-only roster fields the project API returns.
type workerView struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Online    bool   `json:"online"`
	Managed   bool   `json:"managed"`
	Builtin   bool   `json:"builtin"`
	Protected bool   `json:"protected"`
	State     string `json:"state"`
}

// TestE2EDirectBuiltinsAreInjectedAndReadOnly walks the process boundary for
// the assembly-injected core workers: a new project's workers.json carries
// only its declarative workers, the API roster surfaces the direct builtins as
// builtin+protected+online, and every lifecycle/declaration/ACL write aimed at
// one is refused without taking it offline.
func TestE2EDirectBuiltinsAreInjectedAndReadOnly(t *testing.T) {
	t.Parallel()
	s, g, project := newProject(t)

	raw, ok := s.ReadFile(filepath.Join("projects", project, "workers.json"))
	if !ok {
		t.Fatal("workers.json is missing")
	}
	var set struct {
		Workers []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		t.Fatalf("decode workers.json: %v", err)
	}
	declared := map[string]string{}
	for _, w := range set.Workers {
		declared[w.ID] = w.Type
	}
	if declared["niq"] != "reason" || declared["ws"] != "workspace" {
		t.Fatalf("declarative workers = %+v, want niq/reason and ws/workspace", declared)
	}
	for _, typ := range []string{"host", "directory", "history", "timer", "program"} {
		for id, gotType := range declared {
			if id == typ || gotType == typ {
				t.Fatalf("direct builtin %q (type %q) leaked into workers.json: %s", id, gotType, raw)
			}
		}
	}

	roster := func() map[string]workerView {
		t.Helper()
		code, body := g.Get(t, "/p/"+project+"/api/workers")
		if code != http.StatusOK {
			t.Fatalf("GET workers: %d %s", code, body)
		}
		var views []workerView
		if err := json.Unmarshal([]byte(body), &views); err != nil {
			t.Fatalf("decode workers: %v\n%s", err, body)
		}
		out := map[string]workerView{}
		for _, v := range views {
			out[v.ID] = v
		}
		return out
	}

	wantBuiltins := []string{"host", "directory", "history", "timer", "program", "credential", "user"}
	before := roster()
	for _, id := range wantBuiltins {
		v, ok := before[id]
		if !ok {
			t.Errorf("builtin %s missing from roster: %+v", id, before)
			continue
		}
		if !v.Builtin || !v.Protected || !v.Online || !v.Managed || v.State != "running" {
			t.Errorf("builtin %s = %+v, want builtin+protected+managed online/running", id, v)
		}
	}

	// Declaring a builtin type is rejected before anything is persisted.
	code, body := g.PostJSON(t, "/p/"+project+"/api/workers/create", map[string]any{
		"id":        "timer2",
		"type":      "timer",
		"placement": "in-process",
	})
	if code == http.StatusOK || !(strings.Contains(body, "built-in") || strings.Contains(body, "cannot be declared")) {
		t.Fatalf("create type=timer = %d %s, want a built-in declaration rejection", code, body)
	}

	// Lifecycle, declaration edits and ACL edits are all refused.
	refusals := []struct {
		name string
		call func() (int, string)
	}{
		{"suspend", func() (int, string) { return g.PostJSON(t, "/p/"+project+"/api/workers/host/suspend", nil) }},
		{"restart", func() (int, string) { return g.PostJSON(t, "/p/"+project+"/api/workers/timer/restart", nil) }},
		{"destroy", func() (int, string) { return g.Delete(t, "/p/"+project+"/api/workers/history") }},
		{"meta", func() (int, string) {
			return g.PutJSON(t, "/p/"+project+"/api/workers/directory/meta", map[string]any{"label": "changed"})
		}},
		{"params", func() (int, string) {
			return g.PutJSON(t, "/p/"+project+"/api/workers/program/params", map[string]any{"params": map[string]any{"x": 1}})
		}},
		{"allow", func() (int, string) {
			return g.PutJSON(t, "/p/"+project+"/api/workers/host/allow", map[string]any{"publish_allow": []any{}})
		}},
	}
	for _, tc := range refusals {
		code, body := tc.call()
		if code >= 200 && code < 300 {
			t.Errorf("%s on builtin succeeded: %d %s", tc.name, code, body)
			continue
		}
		if tc.name == "allow" && (code != http.StatusForbidden || !strings.Contains(body, "read-only")) {
			t.Errorf("allow on builtin = %d %s, want 403 read-only", code, body)
		}
	}

	// None of the refused writes removed or stopped a builtin.
	after := roster()
	for _, id := range wantBuiltins {
		if v := after[id]; !v.Builtin || !v.Protected || !v.Online || v.State != "running" {
			t.Errorf("builtin %s changed after refused writes: %+v", id, v)
		}
	}
}
