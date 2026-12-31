//go:build e2e

package worker_e2e

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/e2e/harness"
)

type rosterView struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Online       bool   `json:"online"`
	LastActiveAt string `json:"last_active_at"`
	Activity     *struct {
		Reasoning    bool `json:"reasoning"`
		PendingTools int  `json:"pending_tools"`
		Compacting   bool `json:"compacting"`
	} `json:"activity"`
}

func fetchRoster(t *testing.T, g *harness.Gateway, project string) map[string]rosterView {
	t.Helper()
	code, body := g.Get(t, "/p/"+project+"/api/workers")
	if code != http.StatusOK {
		t.Fatalf("GET workers: %d %s", code, body)
	}
	var views []rosterView
	if err := json.Unmarshal([]byte(body), &views); err != nil {
		t.Fatalf("decode workers: %v\n%s", err, body)
	}
	out := make(map[string]rosterView, len(views))
	for _, v := range views {
		out[v.ID] = v
	}
	return out
}

// TestE2EWorkerRosterActivity verifies the full roster read model wiring: the
// API roster lazily asks an online reason worker for activity facts, shows the
// typed activity on the worker list, updates the event-fed cache through a real
// reasoning round, and refreshes last_active_at through the event bus.
func TestE2EWorkerRosterActivity(t *testing.T) {
	t.Parallel()
	stub := harness.NewSlowStubModel(t, "roster ok", 1*time.Second)
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL())
	g := s.Start(t)
	const project = "roster"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	var initial rosterView
	harness.WaitFor(t, "the roster to lazily expose niq activity", 30*time.Second, func() bool {
		views := fetchRoster(t, g, project)
		v, ok := views["niq"]
		if !ok || !v.Online || v.Activity == nil {
			return false
		}
		initial = v
		return true
	})
	if initial.Type != "reason" || initial.Activity.Compacting || initial.Activity.PendingTools != 0 {
		t.Fatalf("initial niq roster view = %+v", initial)
	}

	stream := g.Watch(t, project, "")
	g.SendTextInput(t, project, "niq", "ping roster")
	// The transient activity.changed broadcast must update the roster cache
	// while the slow model call is in flight (the initial lazy query was idle).
	harness.WaitFor(t, "niq activity to show reasoning=true during the turn", 30*time.Second, func() bool {
		views := fetchRoster(t, g, project)
		v, ok := views["niq"]
		return ok && v.Activity != nil && v.Activity.Reasoning
	})
	stream.Await(t, "reason response", 45*time.Second, func(evt event.Event) bool {
		return evt.Type == "reason.response"
	})

	var after rosterView
	harness.WaitFor(t, "niq last_active_at and idle activity", 30*time.Second, func() bool {
		views := fetchRoster(t, g, project)
		v, ok := views["niq"]
		if !ok || v.LastActiveAt == "" || v.Activity == nil {
			return false
		}
		if v.Activity.Reasoning || v.Activity.Compacting {
			return false
		}
		after = v
		return true
	})
	if after.Type != "reason" || after.LastActiveAt == "" {
		t.Fatalf("post-turn niq roster view = %+v", after)
	}
}
