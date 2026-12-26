package reason

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// fakeBinding is a canned llm.Binding used to exercise selection and status.
type fakeBinding struct {
	infos []llm.ProviderInfo
	provs map[string]llm.LLMProvider
	name  string
	model string
}

func (f *fakeBinding) List() []llm.ProviderInfo { return f.infos }

func (f *fakeBinding) Current() (string, string) { return f.name, f.model }

func (f *fakeBinding) Use(name, model string) error {
	if _, ok := f.provs[name]; !ok {
		return fmt.Errorf("unknown provider %q", name)
	}
	f.name, f.model = name, model
	return nil
}

func (f *fakeBinding) NewClient() (llm.LLMProvider, error) {
	p, ok := f.provs[f.name]
	if !ok {
		return nil, fmt.Errorf("no provider selected")
	}
	return p, nil
}

func newSwitchableWorker(ch *testChannel) (*BaseReasonWorker, *staticProvider, *staticProvider) {
	pa := &staticProvider{}
	pb := &staticProvider{}
	fake := &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "m1", Models: []string{"m1", "m2"}},
			{Name: "b", Default: "m3", Models: []string{"m3", "m4"}},
		},
		provs: map[string]llm.LLMProvider{"a": pa, "b": pb},
		name:  "a",
		model: "m1",
	}
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: fake,
		Bus:       ch,
	})
	return w, pa, pb
}

// TestSetActiveProviderSwitches verifies setActiveProvider changes the binding's
// selection, records the current name/model, and rejects unknown providers.
func TestSetActiveProviderSwitches(t *testing.T) {
	w, _, _ := newSwitchableWorker(newTestChannel())

	w.mu.Lock()
	if err := w.setActiveProvider("b", "m3"); err != nil {
		t.Fatalf("switch to b: %v", err)
	}
	if w.providerName != "b" || w.providerModel != "m3" {
		t.Fatalf("current provider = %s/%s, want b/m3", w.providerName, w.providerModel)
	}
	if err := w.setActiveProvider("nope", ""); err == nil {
		t.Fatal("expected error for unknown provider")
	}
	if w.providerName != "b" || w.providerModel != "m3" {
		t.Fatal("selection changed after a failed switch")
	}
	w.mu.Unlock()
}

// TestProviderSwitchWritesParams: the selection is configuration now. A switch
// must persist provider/model through PatchConfig instead of a state snapshot.
func TestProviderSwitchWritesParams(t *testing.T) {
	ch := newTestChannel()
	var patch map[string]any
	base, _, _ := newSwitchableWorker(ch)
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: base.providers,
		Bus:       ch,
		PatchConfig: func(p map[string]any) error {
			patch = p
			return nil
		},
	})

	evt := event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"provider": "b", "model": "m3",
	})
	w.process(context.Background(), evt)

	w.mu.Lock()
	name, model := w.providerName, w.providerModel
	w.mu.Unlock()
	if name != "b" || model != "m3" {
		t.Fatalf("selection = %s/%s, want b/m3", name, model)
	}
	if patch == nil || patch["provider"] != "b" || patch["model"] != "m3" {
		t.Fatalf("patch = %v, want provider/model", patch)
	}
}

// TestFailedProviderSwitchDoesNotWrite: a rejected switch changes nothing and
// writes nothing.
func TestFailedProviderSwitchDoesNotWrite(t *testing.T) {
	ch := newTestChannel()
	patches := 0
	base, _, _ := newSwitchableWorker(ch)
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: base.providers,
		Bus:       ch,
		PatchConfig: func(map[string]any) error {
			patches++
			return nil
		},
	})

	evt := event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"provider": "b", // no model
	})
	w.process(context.Background(), evt)

	if patches != 0 {
		t.Fatalf("patches = %d after a rejected switch", patches)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) == 0 {
		t.Fatal("expected a request.failed reply")
	}
}

// TestSnapshotHasNoProviderSelection: the snapshot carries execution state, not
// configuration; a switch must not sneak a selection back into it.
func TestSnapshotHasNoProviderSelection(t *testing.T) {
	w, _, _ := newSwitchableWorker(newTestChannel())
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}},
	}})
	w.mu.Lock()
	_ = w.setActiveProvider("b", "m4")
	w.mu.Unlock()

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if strings.Contains(string(blob), `"provider"`) {
		t.Fatalf("snapshot carries a provider selection: %s", blob)
	}
	if !strings.Contains(string(blob), "hello") {
		t.Fatalf("transcript missing from the snapshot: %s", blob)
	}
}

// TestRestoreIgnoresLegacyProviderSelection: an older snapshot's selection is
// inert. The declaration (params) is the authority, and migrate.go moves old
// selections there.
func TestRestoreIgnoresLegacyProviderSelection(t *testing.T) {
	blob := []byte(`{"transcript":{"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]},` +
		`"provider":{"name":"gone","model":"m9"}}`)
	w, _, _ := newSwitchableWorker(newTestChannel())
	if err := w.Restore(blob); err != nil {
		t.Fatalf("Restore with a legacy selection: %v", err)
	}
	if w.providerName != "" || w.providerModel != "" {
		t.Fatalf("legacy selection was applied: %s/%s", w.providerName, w.providerModel)
	}
	msgs := w.transcript.Render()
	if len(msgs) != 1 || msgs[0].Content[0].Text != "hi" {
		t.Fatalf("transcript not restored: %+v", msgs)
	}
}

// TestStatusQueryProviders asserts provider.list returns the table and the
// current choice.
func TestStatusQueryProviders(t *testing.T) {
	ch := newTestChannel()
	w, _, _ := newSwitchableWorker(ch)

	evt := event.New(TypeProviderList, w.ID(), nil)
	evt.TraceID = "trace-status"
	w.process(context.Background(), evt)

	statuses := ch.eventsOf(event.TypeRequestCompleted)
	if len(statuses) == 0 {
		t.Fatal("expected a request.completed snapshot")
	}
	s := statuses[len(statuses)-1]
	var snapshot struct {
		Providers []map[string]any `json:"providers"`
		Current   map[string]any   `json:"current"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(s.Payload)), &snapshot); err != nil {
		t.Fatalf("status result is not valid JSON: %v", err)
	}
	b, _ := json.Marshal(snapshot.Providers)
	if !strings.Contains(string(b), `"name":"a"`) || !strings.Contains(string(b), `"name":"b"`) {
		t.Fatalf("status providers did not include both: %s", b)
	}
	if snapshot.Current["provider"] != "" {
		t.Fatalf("initial current provider = %v, want empty", snapshot.Current["provider"])
	}
}

// TestStatusQueryCurrent asserts provider.current reflects a prior switch.
func TestStatusQueryCurrent(t *testing.T) {
	ch := newTestChannel()
	w, _, _ := newSwitchableWorker(ch)

	w.mu.Lock()
	_ = w.setActiveProvider("b", "m3")
	w.mu.Unlock()

	evt := event.New(TypeProviderCurrent, w.ID(), nil)
	w.process(context.Background(), evt)

	statuses := ch.eventsOf(event.TypeRequestCompleted)
	if len(statuses) == 0 {
		t.Fatal("expected a request.completed snapshot")
	}
	s := statuses[len(statuses)-1]
	var current struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if err := json.Unmarshal([]byte(event.ReplyText(s.Payload)), &current); err != nil {
		t.Fatalf("current result is not valid JSON: %v", err)
	}
	if current.Provider != "b" || current.Model != "m3" {
		t.Fatalf("current = %v/%v, want b/m3", current.Provider, current.Model)
	}
}

// TestSwitchRecomputesContextWindow verifies a switch re-derives the window from
// the newly selected model.
func TestSwitchRecomputesContextWindow(t *testing.T) {
	fake := &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "big", Models: []string{"big"},
				ModelDetails: []llm.ModelInfo{{ID: "big", ContextWindow: 1024000}}},
			{Name: "b", Default: "small", Models: []string{"small"},
				ModelDetails: []llm.ModelInfo{{ID: "small", ContextWindow: 262000}}},
		},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}, "b": &staticProvider{}},
		name:  "a",
		model: "big",
	}
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: fake, ProviderName: "a", ProviderModel: "big", Bus: newTestChannel(),
	})
	if w.contextWindow != 1024000 {
		t.Fatalf("initial context window = %d", w.contextWindow)
	}
	w.mu.Lock()
	err := w.setActiveProvider("b", "small")
	w.mu.Unlock()
	if err != nil {
		t.Fatalf("setActiveProvider: %v", err)
	}
	if w.contextWindow != 262000 {
		t.Fatalf("context window after switch = %d, want 262000", w.contextWindow)
	}
}

// maxOutputBinding returns a binding whose two models declare different caps.
func maxOutputBinding() *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "big", ModelDetails: []llm.ModelInfo{{ID: "big", MaxOutput: 64000}}},
			{Name: "b", Default: "small", ModelDetails: []llm.ModelInfo{{ID: "small", MaxOutput: 8000}}},
		},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}, "b": &staticProvider{}},
		name:  "a",
		model: "big",
	}
}

// TestSwitchRecomputesMaxOutput verifies the output cap follows the selection.
func TestSwitchRecomputesMaxOutput(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: maxOutputBinding(), ProviderName: "a", ProviderModel: "big", Bus: newTestChannel(),
	})
	if w.maxOutput != 64000 {
		t.Fatalf("initial max output = %d", w.maxOutput)
	}
	w.mu.Lock()
	err := w.setActiveProvider("b", "small")
	w.mu.Unlock()
	if err != nil {
		t.Fatalf("setActiveProvider: %v", err)
	}
	if w.maxOutput != 8000 {
		t.Fatalf("max output after switch = %d, want 8000", w.maxOutput)
	}
}

// TestPrepareReasoningAppliesMaxOutput verifies the resolved cap is handed to
// the provider as Context.MaxTokens, and an unknown cap leaves it nil.
func TestPrepareReasoningAppliesMaxOutput(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: maxOutputBinding(), ProviderName: "a", ProviderModel: "big", Bus: newTestChannel(),
	})
	if _, req := w.prepareReasoning(); req.Context.MaxTokens == nil || *req.Context.MaxTokens != 64000 {
		t.Fatalf("MaxTokens = %v, want 64000", req.Context.MaxTokens)
	}
	plain := newTestWorker(nil, nil)
	if _, req := plain.prepareReasoning(); req.Context.MaxTokens != nil {
		t.Fatalf("unknown cap should leave MaxTokens nil")
	}
}

// TestProviderSwitchRollsBackOnPersistFailure: the declaration is authoritative,
// so a failed write restores the previous selection and reports the failure.
func TestProviderSwitchRollsBackOnPersistFailure(t *testing.T) {
	ch := newTestChannel()
	base, _, _ := newSwitchableWorker(ch)
	w := NewBaseReasonWorker(Config{
		ID:        "r1",
		Providers: base.providers,
		Bus:       ch,
		PatchConfig: func(map[string]any) error {
			return errors.New("declaration is read-only")
		},
	})

	evt := event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"provider": "b", "model": "m3",
	})
	w.process(context.Background(), evt)

	if name, model := w.providers.Current(); name != "a" || model != "m1" {
		t.Fatalf("selection = %s/%s after a failed write, want a/m1", name, model)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) == 0 {
		t.Fatal("expected a request.failed reply")
	}
}

// contextWindowBinding returns a binding whose models declare different
// maximum context windows, for exercising the worker-side cap.
func contextWindowBinding() *fakeBinding {
	return &fakeBinding{
		infos: []llm.ProviderInfo{
			{Name: "a", Default: "big", Models: []string{"big"},
				ModelDetails: []llm.ModelInfo{{ID: "big", ContextWindow: 200000}}},
			{Name: "b", Default: "small", Models: []string{"small"},
				ModelDetails: []llm.ModelInfo{{ID: "small", ContextWindow: 49152}}},
		},
		provs: map[string]llm.LLMProvider{"a": &staticProvider{}, "b": &staticProvider{}},
		name:  "a",
		model: "big",
	}
}

// TestContextWindowCapEffective verifies the effective window is the minimum
// of the model maximum and the worker's selected cap, and that a cap alone can
// be set and cleared through provider.switch without touching provider/model.
func TestContextWindowCapEffective(t *testing.T) {
	ch := newTestChannel()
	var patches []map[string]any
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 65536, Bus: ch,
		PatchConfig: func(p map[string]any) error {
			patches = append(patches, p)
			return nil
		},
	})
	if w.contextWindow != 65536 || w.modelContextWindow != 200000 || w.contextWindowCap != 65536 {
		t.Fatalf("initial windows = effective %d, model %d, cap %d; want 65536/200000/65536",
			w.contextWindow, w.modelContextWindow, w.contextWindowCap)
	}

	// Cap-only change: provider/model must not be sent in the patch.
	w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"context_window": 131072,
	}))
	if len(patches) != 1 {
		t.Fatalf("patches = %v, want one", patches)
	}
	if patches[0]["context_window"] != 131072 {
		t.Fatalf("patch = %v, want context_window=131072", patches[0])
	}
	if _, ok := patches[0]["provider"]; ok {
		t.Fatalf("cap-only patch must not carry provider: %v", patches[0])
	}
	if w.contextWindow != 131072 || w.contextWindowCap != 131072 {
		t.Fatalf("after cap = effective %d cap %d, want 131072", w.contextWindow, w.contextWindowCap)
	}

	// 0 clears the cap back to the model maximum; persistence uses nil so the
	// declaration key is deleted.
	w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"context_window": 0,
	}))
	if len(patches) != 2 {
		t.Fatalf("patches = %v, want two", patches)
	}
	if v, ok := patches[1]["context_window"]; !ok || v != nil {
		t.Fatalf("clear patch = %v, want context_window=nil", patches[1])
	}
	if w.contextWindow != 200000 || w.contextWindowCap != 0 {
		t.Fatalf("after clear = effective %d cap %d, want 200000/0", w.contextWindow, w.contextWindowCap)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) != 0 {
		t.Fatal("valid context-window switches failed")
	}
}

// TestContextWindowCapRetainedAcrossModelSwitch verifies switching models keeps
// the stored cap and recomputes min(new model max, cap), so switching back
// restores the original cap.
func TestContextWindowCapRetainedAcrossModelSwitch(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 65536, Bus: newTestChannel(),
	})
	w.mu.Lock()
	if err := w.setActiveProvider("b", "small"); err != nil {
		w.mu.Unlock()
		t.Fatalf("switch to small: %v", err)
	}
	if w.contextWindow != 49152 || w.contextWindowCap != 65536 {
		w.mu.Unlock()
		t.Fatalf("small = effective %d cap %d, want 49152/65536", w.contextWindow, w.contextWindowCap)
	}
	if err := w.setActiveProvider("a", "big"); err != nil {
		w.mu.Unlock()
		t.Fatalf("switch to big: %v", err)
	}
	if w.contextWindow != 65536 || w.contextWindowCap != 65536 {
		w.mu.Unlock()
		t.Fatalf("big = effective %d cap %d, want 65536/65536", w.contextWindow, w.contextWindowCap)
	}
	w.mu.Unlock()
}

// TestContextWindowCapRejectsTooSmall verifies caps below the floor (and
// non-integers) fail without changing state or touching the declaration.
func TestContextWindowCapRejectsTooSmall(t *testing.T) {
	ch := newTestChannel()
	patches := 0
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		Bus: ch,
		PatchConfig: func(map[string]any) error {
			patches++
			return nil
		},
	})
	for _, payload := range []map[string]any{
		{"context_window": 1000},
		{"context_window": -1},
		{"context_window": 65536.5},
		{"context_window": "65536"},
	} {
		w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), payload))
	}
	if patches != 0 {
		t.Fatalf("invalid caps persisted %d patch(es)", patches)
	}
	if len(ch.eventsOf(event.TypeRequestFailed)) != 4 {
		t.Fatalf("expected 4 request.failed replies, got %d", len(ch.eventsOf(event.TypeRequestFailed)))
	}
	if w.contextWindowCap != 0 || w.contextWindow != 200000 {
		t.Fatalf("invalid caps changed state: cap=%d effective=%d", w.contextWindowCap, w.contextWindow)
	}
}

// TestContextWindowCapDrivesPreflight verifies the configured cap, not just
// the model maximum, is the effective window used by the round preflight.
func TestContextWindowCapDrivesPreflight(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 32768, Bus: ch,
	})
	seedTranscript(w, 12, 20000) // ~60k tokens: fits the 200k model, not the 32K cap
	if _, req := w.prepareReasoning(); req != nil {
		t.Fatal("capped window should preflight-compress instead of sending")
	}
	if got := len(ch.eventsOf(TypeContextCompress)); got != 1 {
		t.Fatalf("context.compress events = %d, want 1", got)
	}
}

// TestContextWindowCapRollsBackOnPersistFailure verifies a failed declaration
// write restores both the cap and the effective window.
func TestContextWindowCapRollsBackOnPersistFailure(t *testing.T) {
	ch := newTestChannel()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		Bus: ch,
		PatchConfig: func(map[string]any) error {
			return errors.New("declaration is read-only")
		},
	})
	w.process(context.Background(), event.New(TypeProviderSwitch, w.ID(), map[string]any{
		"context_window": 65536,
	}))
	if len(ch.eventsOf(event.TypeRequestFailed)) == 0 {
		t.Fatal("expected request.failed when persistence fails")
	}
	if w.contextWindowCap != 0 || w.contextWindow != 200000 {
		t.Fatalf("failed write left cap=%d effective=%d, want 0/200000", w.contextWindowCap, w.contextWindow)
	}
}

// TestCurrentSnapshotReportsContextWindow verifies provider.current/list expose
// the effective window, the worker cap, and the model maximum.
func TestCurrentSnapshotReportsContextWindow(t *testing.T) {
	w := NewBaseReasonWorker(Config{
		ID: "r1", Providers: contextWindowBinding(), ProviderName: "a", ProviderModel: "big",
		ContextWindow: 65536, Bus: newTestChannel(),
	})
	snap := w.currentSnapshot()
	if snap["context_window"] != 65536 || snap["context_window_cap"] != 65536 || snap["model_context_window"] != 200000 {
		t.Fatalf("snapshot = %+v, want effective/cap/model = 65536/65536/200000", snap)
	}
	ctxSnap := w.contextStatusSnapshot()
	if ctxSnap["context_window"] != 65536 || ctxSnap["context_window_cap"] != 65536 || ctxSnap["model_context_window"] != 200000 {
		t.Fatalf("context status = %+v, want effective/cap/model = 65536/65536/200000", ctxSnap)
	}
}
