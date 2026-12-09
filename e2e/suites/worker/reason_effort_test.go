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

// providersView is the subset of GET .../providers the effort tests assert on.
type providersView struct {
	Providers []struct {
		Name         string   `json:"name"`
		Default      string   `json:"default"`
		Models       []string `json:"models"`
		ModelDetails []struct {
			ID               string   `json:"id"`
			Reasoning        bool     `json:"reasoning"`
			ReasoningEfforts []string `json:"reasoning_efforts"`
		} `json:"model_details"`
	} `json:"providers"`
	Current struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Effort   string `json:"effort"`
	} `json:"current"`
}

// runTurn sends one text input to a reason worker and waits for its answer,
// returning the stub request bodies captured since before the turn started.
func runTurn(t *testing.T, g *harness.Gateway, stub *harness.StubModel, project, target, text string) []map[string]any {
	t.Helper()
	before := len(stub.Requests())
	stream := g.Watch(t, project, "")
	if code, body := g.PostJSON(t, "/p/"+project+"/api/input", map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"targets": []string{target},
	}); code != http.StatusAccepted {
		t.Fatalf("input: %d %s", code, body)
	}
	stream.Await(t, "the model's answer", 45*time.Second, func(evt event.Event) bool {
		return evt.Type == "reason.response"
	})
	return stub.Requests()[before:]
}

func readProviders(t *testing.T, g *harness.Gateway, project, worker string) providersView {
	t.Helper()
	code, body := g.Get(t, "/p/"+project+"/api/workers/"+worker+"/providers")
	if code != http.StatusOK {
		t.Fatalf("GET providers: %d %s", code, body)
	}
	var v providersView
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("decode providers: %v (%s)", err, body)
	}
	return v
}

func effortOf(req map[string]any) string {
	s, _ := req["reasoning_effort"].(string)
	return s
}

// TestE2EReasonSendsDefaultEffortWhenUndeclared is the backward-compatibility
// guarantee: an old provider.json has no reasoning declaration, so the worker
// must still send a reasoning effort (medium) rather than go silent.
func TestE2EReasonSendsDefaultEffortWhenUndeclared(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "ok")
	s := harness.NewSandbox(t)
	harness.WriteProviderTo(t, s, stub.BaseURL()) // no reasoning field
	g := s.Start(t)
	const project = "effort-default"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	reqs := runTurn(t, g, stub, project, "niq", "hi")
	if len(reqs) == 0 {
		t.Fatal("the provider was never called")
	}
	if got := effortOf(reqs[0]); got != "medium" {
		t.Fatalf("reasoning_effort = %q, want medium (undeclared defaults to supported)", got)
	}
}

// TestE2EReasonSwitchEffortRoundTrip switches thinking effort at runtime, reads
// it back through the providers endpoint, and proves the next model request
// carries the new value.
func TestE2EReasonSwitchEffortRoundTrip(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "ok")
	s := harness.NewSandbox(t)
	harness.WriteProviderSpecs(t, s, stub.BaseURL(), []harness.StubModelSpec{
		{Name: "stub-model", Reasoning: harness.BoolPtr(true)},
	})
	g := s.Start(t)
	const project = "effort-switch"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	// The current effort is reported from the start (default medium).
	if v := readProviders(t, g, project, "niq"); v.Current.Effort != "medium" {
		t.Fatalf("initial effort = %q, want medium", v.Current.Effort)
	}

	// Switch effort only — no provider/model — and confirm it took.
	if code, body := g.PostJSON(t, "/p/"+project+"/api/workers/niq/provider", map[string]any{"effort": "high"}); code != http.StatusOK {
		t.Fatalf("set effort: %d %s", code, body)
	}
	if v := readProviders(t, g, project, "niq"); v.Current.Effort != "high" {
		t.Fatalf("effort after switch = %q, want high", v.Current.Effort)
	}

	reqs := runTurn(t, g, stub, project, "niq", "hi")
	if len(reqs) == 0 {
		t.Fatal("the provider was never called")
	}
	if got := effortOf(reqs[0]); got != "high" {
		t.Fatalf("reasoning_effort after switch = %q, want high", got)
	}
}

// TestE2EReasonEffortClampedToModelSupport verifies a model that declares a
// narrower allowed set clamps the requested effort onto that set before it
// reaches the provider.
func TestE2EReasonEffortClampedToModelSupport(t *testing.T) {
	t.Parallel()
	stub := harness.NewStubModel(t, "ok")
	s := harness.NewSandbox(t)
	harness.WriteProviderSpecs(t, s, stub.BaseURL(), []harness.StubModelSpec{
		{Name: "stub-model", Reasoning: harness.BoolPtr(true), ReasoningEfforts: []string{"low", "high"}},
	})
	g := s.Start(t)
	const project = "effort-clamp"
	g.CreateProject(t, project)
	g.WaitProject(t, project, true)

	// Default is medium, which is NOT in the declared set: the request must be
	// clamped to low or high, never sent as medium.
	reqs := runTurn(t, g, stub, project, "niq", "hi")
	if len(reqs) == 0 {
		t.Fatal("the provider was never called")
	}
	got := effortOf(reqs[0])
	if got != "low" && got != "high" {
		t.Fatalf("reasoning_effort = %q, want a clamped value in {low high}", got)
	}
}
