package provider

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/niq-run/niq/core/itfs/worker"
)

func TestEnsureLLMConfigured(t *testing.T) {
	const cfgPath = "/tmp/provider.json"
	empty := &Config{}

	// No declared workers → passes without any provider.
	if err := EnsureLLMConfigured(empty, nil, cfgPath); err != nil {
		t.Fatalf("empty worker set should pass: %v", err)
	}

	reason := []worker.WorkerConfig{{ID: "niq", Type: "reason"}}

	// Reason worker declared, no provider → error naming the config file.
	if err := EnsureLLMConfigured(empty, reason, cfgPath); err == nil {
		t.Fatal("expected error when reason worker exists without a provider")
	}
	if !strings.Contains(mustErrString(EnsureLLMConfigured(empty, reason, cfgPath)), cfgPath) {
		t.Fatalf("error should mention the provider config path")
	}

	// Provider configured → passes.
	configured := &Config{Providers: []Entry{
		{Name: "deepseek", Type: "deepseek", APIKey: "sk-x"},
	}}
	if err := EnsureLLMConfigured(configured, reason, cfgPath); err != nil {
		t.Fatalf("configured should pass: %v", err)
	}
}

func mustErrString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// modelsStubServer serves a minimal OpenAI-compatible /models response and
// counts the requests it receives.
func modelsStubServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data": [{"id": "api-model-a", "context_window": 4096}, {"id": "api-model-b"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// TestModelsForConfiguredListSkipsAPI verifies the override contract: a
// non-empty configured model list is served verbatim and the provider's API is
// never queried; with no configured models the API is consulted instead.
func TestModelsForConfiguredListSkipsAPI(t *testing.T) {
	srv, hits := modelsStubServer(t)
	s := &providerSources{}

	configured := Entry{
		Name: "acme", Type: "openai-compatible", BaseURL: srv.URL, APIKey: "sk-test",
		Model:         "m1",
		Models:        Models{{Name: "m1", ContextWindow: 8192}, {Name: "m2"}},
		ContextWindow: 1024,
	}
	details := s.modelsFor(configured)
	if got := hits.Load(); got != 0 {
		t.Fatalf("configured models: API hit %d times, want 0", got)
	}
	if len(details) != 2 {
		t.Fatalf("configured models: got %d details, want 2: %+v", len(details), details)
	}
	if details[0].ID != "m1" || details[0].ContextWindow != 8192 {
		t.Fatalf("configured models: details[0] = %+v, want m1/8192", details[0])
	}
	// m2 has no per-model window: falls back to the provider's configured one.
	if details[1].ID != "m2" || details[1].ContextWindow != 1024 {
		t.Fatalf("configured models: details[1] = %+v, want m2/1024", details[1])
	}

	// No configured models: the API is the only source.
	discovered := Entry{
		Name: "acme", Type: "openai-compatible", BaseURL: srv.URL, APIKey: "sk-test",
		Model: "m1", ContextWindow: 1024,
	}
	details = s.modelsFor(discovered)
	if got := hits.Load(); got != 1 {
		t.Fatalf("no configured models: API hit %d times, want 1", got)
	}
	if len(details) != 2 || details[0].ID != "api-model-a" || details[0].ContextWindow != 4096 {
		t.Fatalf("no configured models: details = %+v, want api-model-a/4096 first", details)
	}
	// api-model-b reports no window: falls back to the provider's configured one.
	if details[1].ID != "api-model-b" || details[1].ContextWindow != 1024 {
		t.Fatalf("no configured models: details[1] = %+v, want api-model-b/1024", details[1])
	}
}

// TestModelsForPropagatesInputTypes verifies per-model input_types from the
// configured model list flow into ModelInfo.InputTypes, the signal the reason
// worker's image-input gate reads.
func TestModelsForPropagatesInputTypes(t *testing.T) {
	s := &providerSources{}
	entry := Entry{
		Name:   "acme",
		Type:   "openai-compatible",
		APIKey: "sk-test",
		Model:  "texty",
		Models: Models{
			{Name: "texty", InputTypes: []string{"text"}},
			{Name: "visual", InputTypes: []string{"text", "image"}},
			{Name: "unknown"}, // no input_types -> empty (unknown)
		},
	}
	details := s.modelsFor(entry)
	if len(details) != 3 {
		t.Fatalf("details = %d, want 3: %+v", len(details), details)
	}
	if got := details[0].InputTypes; len(got) != 1 || got[0] != "text" {
		t.Errorf("details[0].InputTypes = %v, want [text]", got)
	}
	if got := details[1].InputTypes; len(got) != 2 || got[0] != "text" || got[1] != "image" {
		t.Errorf("details[1].InputTypes = %v, want [text image]", got)
	}
	if got := details[2].InputTypes; len(got) != 0 {
		t.Errorf("details[2].InputTypes = %v, want empty (unknown)", got)
	}
}

// TestInitialProviderInfoNamesOnly verifies a worker selects its provider by
// NAME and its model by name: no endpoint or credential is involved, an empty
// model falls back to the entry's default, and an unknown name resolves to
// nothing (the builder rejects it before a worker exists).
func TestInitialProviderInfoNamesOnly(t *testing.T) {
	cfg := &Config{Active: "a", Providers: []Entry{
		{Name: "a", Type: "deepseek", APIKey: "k1", Model: "m1"},
		{Name: "b", Type: "openai-compatible", BaseURL: "https://b.example", APIKey: "k2", Model: "m2"},
	}}

	cases := []struct{ provider, model, wantName, wantModel string }{
		{"b", "m2", "b", "m2"}, // explicit pair
		{"b", "", "b", "m2"},   // name only: the entry's default model
		{"", "m1", "a", "m1"},  // model only: config's active provider
		{"", "", "a", "m1"},    // nothing: config default
		{"gone", "m1", "", ""}, // unknown name resolves to nothing
	}
	for _, c := range cases {
		gotName, gotModel := InitialProviderInfo(cfg, c.provider, c.model)
		if gotName != c.wantName || gotModel != c.wantModel {
			t.Fatalf("InitialProviderInfo(%q,%q) = %q/%q, want %q/%q",
				c.provider, c.model, gotName, gotModel, c.wantName, c.wantModel)
		}
	}
}

// TestModelsForCarriesModelLimits verifies the per-model metadata a worker
// reads through provider.list: max output and input modalities come from the
// model entry, falling back to the provider-level defaults when the model does
// not declare its own.
func TestModelsForCarriesModelLimits(t *testing.T) {
	p := Entry{
		Name:       "p",
		Type:       "openai-compatible",
		MaxOutput:  4096,
		InputTypes: []string{"text"},
		Models: Models{
			{Name: "inherits"},
			{Name: "declared", MaxOutput: 16384, InputTypes: []string{"text", "image", "video"}},
		},
	}
	got := (&providerSources{}).modelsFor(p)
	if len(got) != 2 {
		t.Fatalf("models = %+v", got)
	}
	if got[0].MaxOutput != 4096 || len(got[0].InputTypes) != 1 || got[0].InputTypes[0] != "text" {
		t.Fatalf("inherited model limits = %+v", got[0])
	}
	if got[1].MaxOutput != 16384 || len(got[1].InputTypes) != 3 || got[1].InputTypes[2] != "video" {
		t.Fatalf("declared model limits = %+v", got[1])
	}
}

// TestModelsForPropagatesReasoning verifies per-model reasoning declarations
// flow into ModelInfo.Reasoning / ReasoningEfforts — the signal the reason
// worker's effort gate reads — and that an undeclared model inherits the
// provider-wide default.
func TestModelsForPropagatesReasoning(t *testing.T) {
	s := &providerSources{}
	p := Entry{
		Name: "acme",
		Type: "openai-compatible",
		Models: Models{
			{Name: "thinker", Reasoning: boolPtr(true), ReasoningEfforts: []string{"low", "high"}},
			{Name: "inherits"},
		},
		Reasoning:        boolPtr(true),
		ReasoningEfforts: []string{"medium"},
	}
	details := s.modelsFor(p)
	if len(details) != 2 {
		t.Fatalf("details = %d, want 2", len(details))
	}
	if !details[0].Reasoning || len(details[0].ReasoningEfforts) != 2 || details[0].ReasoningEfforts[0] != "low" {
		t.Fatalf("thinker reasoning = %+v, want true with [low high]", details[0])
	}
	// inherits: no per-model declaration, so the provider-wide default applies.
	if !details[1].Reasoning || len(details[1].ReasoningEfforts) != 1 || details[1].ReasoningEfforts[0] != "medium" {
		t.Fatalf("inherits reasoning = %+v, want true with [medium]", details[1])
	}
}

// TestModelsForReasoningDefaultsTrue verifies that, with no declaration at all,
// a model reports reasoning SUPPORTED — this is what keeps configs written
// before the field existed working (the reason worker keeps sending an effort).
// An explicit false is the only way to turn it off.
func TestModelsForReasoningDefaultsTrue(t *testing.T) {
	s := &providerSources{}
	p := Entry{Name: "acme", Type: "openai-compatible", Models: Models{
		{Name: "plain"},
		{Name: "off", Reasoning: boolPtr(false)},
	}}
	details := s.modelsFor(p)
	if len(details) != 2 {
		t.Fatalf("details = %d, want 2", len(details))
	}
	if !details[0].Reasoning {
		t.Fatalf("plain reasoning = false, want default true")
	}
	if details[1].Reasoning {
		t.Fatalf("off reasoning = true, want explicit false honored")
	}
}

func boolPtr(b bool) *bool { return &b }
