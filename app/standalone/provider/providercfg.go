// Package provider owns LLM provider configuration: the entry shape, model
// resolution, and turning an entry into an llm.LLMProvider. Reading and writing
// provider.json belongs to store; this package only handles values.
//
// The file is optional. When present, the first provider is the default unless
// the active field names a provider explicitly:
//
//	{
//	  "active": "deepseek-responses",
//	  "providers": [
//	    {"name": "deepseek-responses", "type": "openai-responses", "base_url": "https://api.deepseek.com", "model": "deepseek-flash"},
//	    {"name": "deepseek-claude", "type": "claude", "base_url": "https://api.deepseek.com/anthropic", "model": "deepseek-flash"}
//	  ]
//	}
//
// Each provider may also carry custom authentication headers:
//
//	{"name": "acme", "type": "openai-compatible", "base_url": "https://llm.acme.dev/v1",
//	 "api_key": "vault://acme/key",
//	 "headers": {"X-Tenant": "team-a", "Authorization": "Bearer ${env://ACME_KEY}"}}
//
// api_key and header values are CREDENTIAL REFERENCES, resolved by the same
// shared rule worker params and MCP headers use: a whole-string `vault://` /
// `env://` / `file://` reference, an inline `${env://NAME}` / `${vault://NAME}` /
// `${file://///path}` placeholder, or the legacy `${env://VAR}` / `$VAR` environment form.
// Custom headers are applied after the built-in auth headers and may therefore
// override them.
//
// Inference requests also carry automatic observability headers derived from the
// worker's llm.RequestMeta: User-Agent, W3C traceparent (niq trace id), x-niq-trace-id,
// x-session-id, x-niq-session-id (project-scoped worker session), x-request-id and
// x-niq-request-kind. Set "auto_headers": false on an entry to disable them; custom
// headers still apply and can override any automatic value. Header values may also
// reference request-scoped templates: ${worker.id}, ${session.id}, ${trace.id},
// ${request.id}, ${request.kind}.
//
// A provider with a non-empty models list is authoritative: the list is
// served as-is and the provider's model-list API is never queried, letting a
// user override discovery (some providers report unwieldy lists) with a
// hand-picked selection. Without models, the list is discovered from the
// provider's API at query time.
package provider

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/kit/provider/anthropic"
	"github.com/niq-run/niq/core/kit/provider/openai"
	"github.com/niq-run/niq/core/kit/provider/openairesponses"
)

// Entry describes one named LLM provider.
//
// Model is the default model used when none is selected explicitly; Models is
// the full list of models the provider offers, each with optional per-model
// metadata such as ContextWindow. When Models is non-empty it is served
// verbatim and the provider's model-list API is never queried; when empty,
// models are discovered from the provider's API. When Model is empty and
// Models is non-empty, Model falls back to Models[0] (see ResolveDefaultModel).
type Entry struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	APIKey  string `json:"api_key,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
	Model   string `json:"model,omitempty"`
	Models  Models `json:"models,omitempty"`
	// ContextWindow is the default context-window size (in tokens) applied to
	// models that do not declare their own (see ModelSpec.ContextWindow) and
	// when the model API does not report one. It backs the reason worker's
	// context-budget thresholds.
	ContextWindow int `json:"context_window,omitempty"`
	// MaxOutput is the default cap on generated tokens, applied to models that
	// do not declare their own and when the model API does not report one.
	MaxOutput int `json:"max_output,omitempty"`
	// InputTypes is the provider-wide default input modalities (text / image /
	// audio / video), applied to models that do not declare their own.
	InputTypes []string `json:"input_types,omitempty"`
	// Reasoning declares provider-wide reasoning behavior. It is a tri-state so
	// old configs (which never carried the field) keep working: nil = "undeclared"
	// and therefore treated as SUPPORTED (the pre-existing behavior of always
	// sending an effort); explicit false disables it; explicit true enables it.
	// Per-model ModelSpec.Reasoning overrides this.
	Reasoning *bool `json:"reasoning,omitempty"`
	// ReasoningEfforts is the provider-wide default subset of canonical effort
	// levels offered for its models. A non-empty per-model list overrides it; an
	// empty per-model list inherits it; both empty means unrestricted.
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	// Headers are extra HTTP headers sent on every provider request, applied
	// after the built-in auth headers so they may override them. Values (and
	// api_key) are credential references: whole-string `vault://` / `env://` /
	// `file://`, or an inline `${env://NAME}` placeholder.
	Headers map[string]string `json:"headers,omitempty"`
	// AutoHeaders controls the automatic per-request observability headers
	// (User-Agent, traceparent, session/request ids). Nil (the default) keeps
	// them enabled; false disables them while configured Headers still apply.
	// Header values may also use request-scoped templates: ${worker.id},
	// ${session.id}, ${trace.id}, ${request.id}, ${request.kind}.
	AutoHeaders *bool `json:"auto_headers,omitempty"`
	// EchoReasoningContent forces reasoning_content onto every assistant
	// message, including when empty. DeepSeek's thinking mode requires it when
	// tools are present; other OpenAI-compatible endpoints ignore it (or reject
	// an unknown field), so it is a tri-state: nil = automatic (on for DeepSeek
	// endpoints, off elsewhere), explicit true/false overrides that.
	EchoReasoningContent *bool `json:"echo_reasoning_content,omitempty"`
}

// ModelSpec describes one model offered by a provider, with optional per-model
// metadata. ContextWindow is the model's context-window size in tokens; a zero
// value means "unspecified" and defers to the provider's ContextWindow or the
// model API.
type ModelSpec struct {
	Name          string `json:"name"`
	ContextWindow int    `json:"context_window,omitempty"`
	// MaxOutput is the model's cap on generated tokens. Zero means
	// "unspecified" and defers to the provider's MaxOutput, then the model API.
	MaxOutput int `json:"max_output,omitempty"`
	// InputTypes declares the model's accepted input modalities: "text",
	// "image", "audio", "video" (aliases such as "vision" and "multimodal" are
	// recognized). An empty list means "unknown" — the reader then defaults to
	// accepting every modality and lets the provider reject what it cannot eat.
	InputTypes []string `json:"input_types,omitempty"`
	// Reasoning declares this model's reasoning support. Tri-state: nil =
	// undeclared and treated as SUPPORTED (backward compatible with configs that
	// predate the field); explicit false disables; explicit true enables.
	Reasoning *bool `json:"reasoning,omitempty"`
	// ReasoningEfforts overrides the provider-level allowed subset for this
	// model. Empty inherits Entry.ReasoningEfforts; both empty means all
	// canonical levels are offered.
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
}

// Models is the provider's model list. It accepts both a JSON array of strings
// (model names, the legacy form) and an array of objects
// {"name", "context_window"} for per-model metadata, so existing string-array
// configs keep working.
type Models []ModelSpec

// UnmarshalJSON accepts either ["a", "b"] or [{"name": "a", "context_window": 8}].
func (m *Models) UnmarshalJSON(data []byte) error {
	var names []string
	if err := json.Unmarshal(data, &names); err == nil {
		*m = make(Models, len(names))
		for i, n := range names {
			(*m)[i] = ModelSpec{Name: n}
		}
		return nil
	}
	var specs []ModelSpec
	if err := json.Unmarshal(data, &specs); err != nil {
		return err
	}
	*m = specs
	return nil
}

// MarshalJSON emits a plain string array when no model carries metadata, keeping
// configs compact and backward compatible on write; otherwise emits objects.
func (m Models) MarshalJSON() ([]byte, error) {
	hasMeta := false
	for _, s := range m {
		if s.ContextWindow != 0 || s.MaxOutput != 0 || len(s.InputTypes) > 0 || s.Reasoning != nil || len(s.ReasoningEfforts) > 0 {
			hasMeta = true
			break
		}
	}
	if !hasMeta {
		names := make([]string, 0, len(m))
		for _, s := range m {
			names = append(names, s.Name)
		}
		return json.Marshal(names)
	}
	type spec ModelSpec // alias to avoid infinite recursion
	specs := make([]spec, 0, len(m))
	for _, s := range m {
		specs = append(specs, spec(s))
	}
	return json.Marshal(specs)
}

// ListModels returns the provider's full model list. When Models is empty it
// transparently falls back to a single-element list [Model].
func (p Entry) ListModels() []string {
	if len(p.Models) > 0 {
		names := make([]string, 0, len(p.Models))
		for _, m := range p.Models {
			names = append(names, m.Name)
		}
		return names
	}
	if p.Model != "" {
		return []string{p.Model}
	}
	return nil
}

// ResolveDefaultModel returns the effective default model for the provider,
// falling back to the first entry of Models when Model is unset.
func (p Entry) ResolveDefaultModel() string {
	if p.Model != "" {
		return p.Model
	}
	if len(p.Models) > 0 {
		return p.Models[0].Name
	}
	return ""
}

// Config is the top-level provider.json shape.
type Config struct {
	Active    string  `json:"active,omitempty"`
	Providers []Entry `json:"providers"`
}

// Loader reads the provider configuration. It is injected so this package
// never decides where the file lives; the standalone form supplies its store.
type Loader func() (*Config, error)

// exampleJSON is the built-in skeleton provider config: the default template a
// user starts from, both as the file store.EnsureProviderExample seeds and as
// the config the control plane's providers panel shows when no provider.json
// exists yet. The api_key is intentionally empty: the user fills it in before
// the project starts.
const exampleJSON = `{
  "active": "deepseek",
  "providers": [
    {
      "name": "deepseek",
      "type": "deepseek",
      "api_key": "",
      "base_url": "https://api.deepseek.com/v1",
      "model": "deepseek-flash",
      "models": [
        {
          "name": "deepseek-flash",
          "context_window": 1024000
        }
      ]
    }
  ]
}
`

// ExampleJSON returns the built-in skeleton exactly as seeded on disk. It
// keeps api_key present but empty, so the file shows where to fill it in.
func ExampleJSON() string { return exampleJSON }

// Example returns the built-in skeleton config (see exampleJSON). It is the
// default template offered to a user with no provider.json yet. The caller owns
// the returned value and may edit it freely.
func Example() *Config {
	var cfg Config
	if err := json.Unmarshal([]byte(exampleJSON), &cfg); err != nil {
		// exampleJSON is a compile-time constant; a parse failure is a bug.
		panic("provider: bad example config: " + err.Error())
	}
	return &cfg
}

// Configured reports whether a usable provider is configured: at least one
// provider with a non-empty api_key. The example skeleton (empty api_key) does
// not count.
func Configured(cfg *Config) bool {
	for _, p := range cfg.Providers {
		if p.APIKey != "" {
			return true
		}
	}
	return false
}

// Default returns the active provider, or the first configured provider when
// active is empty or stale.
func Default(cfg *Config) (Entry, bool) {
	if cfg == nil || len(cfg.Providers) == 0 {
		return Entry{}, false
	}
	if cfg.Active != "" {
		if p, ok := findByName(cfg, cfg.Active); ok {
			return p, true
		}
	}
	return cfg.Providers[0], true
}

// Find returns a provider by name.
func Find(cfg *Config, name string) (Entry, bool) {
	return findByName(cfg, name)
}

// Build constructs an llm.LLMProvider from a provider Entry. The model used is
// the entry's default model (see ResolveDefaultModel); a caller that wants
// another model from Models sets Entry.Model before calling.
func Build(p Entry) llm.LLMProvider { return BuildWithRefs(p, nil) }

// resolveValue expands one configured credential value through the shared
// vault rule: a whole-string reference (`vault://` / `env://` / `file://`) is resolved
// by the host's provider; otherwise inline `${...}` placeholders (which may
// themselves carry a scheme) and the legacy `${env://VAR}` / `$VAR` forms are
// substituted. A resolved token is never re-expanded, so a key containing `$`
// stays intact.
func resolveValue(v string, resolve func(string) string) string {
	return credentials.Expand(resolve, v)
}

// reasoningEnabled reports whether the selected model accepts a thinking effort,
// so the Anthropic adapter knows whether to emit a thinking block. It honors a
// per-model declaration first, then the provider-wide default. Models list is
// matched by p.Model (BuildWithRefs sets it to the selected model).
// thinkingEnabled is the Anthropic thinking-block switch. Thinking blocks are
// riskier than a bare effort parameter: a compatible endpoint that does not
// understand them rejects the request outright, so this is OPT-IN — only an
// explicit reasoning:true turns it on, unlike the default-true reasoning gate.
func (p Entry) thinkingEnabled() bool {
	if len(p.Models) > 0 {
		for _, ms := range p.Models {
			if ms.Name == p.Model {
				if ms.Reasoning != nil {
					return *ms.Reasoning
				}
				break
			}
		}
	}
	return p.Reasoning != nil && *p.Reasoning
}

// resolveReasoning folds a model-level and a provider-level declaration into an
// effective bool. Undeclared (nil) defaults to true: configs written before the
// field existed must keep their prior behavior (effort always sent).
func resolveReasoning(model, provider *bool) bool {
	if model != nil {
		return *model
	}
	if provider != nil {
		return *provider
	}
	return true
}

// BuildWithRefs is Build for a host that owns a credential store: api_key and
// header values go through credentials.Expand, so a whole-string reference, an inline
// ${...} placeholder (with or without a scheme), and the legacy ${env://VAR} form all
// resolve the same way here as they do for worker params and MCP headers.
//
// resolve may be nil, in which case the env/file fallback is used.
func BuildWithRefs(p Entry, resolve func(string) string) llm.LLMProvider {
	if resolved := p.ResolveDefaultModel(); resolved != "" {
		p.Model = resolved
	}
	// Secrets can live outside provider.json: a vault entry, an environment
	// variable, or a file. ${env://VAR} stays supported for compatibility.
	p.APIKey = resolveValue(p.APIKey, resolve)
	headers := make(map[string]string, len(p.Headers))
	for k, v := range p.Headers {
		headers[k] = resolveValue(v, resolve)
	}
	disableAutoHeaders := p.AutoHeaders != nil && !*p.AutoHeaders
	switch p.Type {
	case "claude", "anthropic":
		if p.APIKey == "" {
			p.APIKey = os.Getenv("ANTHROPIC_API_KEY")
		}
		if p.BaseURL == "" {
			p.BaseURL = "https://api.deepseek.com/anthropic"
		}
		if p.Model == "" {
			p.Model = "claude-sonnet-4-20250514"
		}
		return anthropic.New(anthropic.Config{
			APIKey:             p.APIKey,
			BaseURL:            p.BaseURL,
			Model:              p.Model,
			Headers:            headers,
			Thinking:           p.thinkingEnabled(),
			DisableAutoHeaders: disableAutoHeaders,
		})
	case "openai-responses", "responses", "deepseek-responses":
		if p.APIKey == "" {
			p.APIKey = os.Getenv("OPENAI_API_KEY")
		}
		if p.BaseURL == "" {
			p.BaseURL = "https://api.deepseek.com"
		}
		if p.Model == "" {
			p.Model = "deepseek-flash"
		}
		return openairesponses.New(openairesponses.Config{
			APIKey:             p.APIKey,
			BaseURL:            p.BaseURL,
			Model:              p.Model,
			Headers:            headers,
			DisableAutoHeaders: disableAutoHeaders,
		})
	case "deepseek":
		// Legacy alias, no longer offered in the UI: DeepSeek speaks the OpenAI
		// protocol, so this is the same branch as openai-compatible with the
		// vendor's own defaults. Configs written before the type was dropped
		// keep working.
		if p.APIKey == "" {
			p.APIKey = os.Getenv("OPENAI_API_KEY")
		}
		if p.BaseURL == "" {
			p.BaseURL = "https://api.deepseek.com/v1"
		}
		if p.Model == "" {
			p.Model = "deepseek-flash"
		}
		return openai.New(openai.Config{
			APIKey:               p.APIKey,
			BaseURL:              p.BaseURL,
			Model:                p.Model,
			Headers:              headers,
			EchoReasoningContent: echoReasoning(p),
			DisableAutoHeaders:   disableAutoHeaders,
		})
	default:
		if p.APIKey == "" {
			p.APIKey = os.Getenv("OPENAI_API_KEY")
		}
		if p.BaseURL == "" {
			if p.Type == "openai-compatible" {
				p.BaseURL = "https://api.deepseek.com/v1"
			} else {
				p.BaseURL = "https://api.openai.com/v1"
			}
		}
		if p.Model == "" {
			p.Model = "gpt-4o"
		}
		return openai.New(openai.Config{
			APIKey:               p.APIKey,
			BaseURL:              p.BaseURL,
			Model:                p.Model,
			Headers:              headers,
			EchoReasoningContent: echoReasoning(p),
			DisableAutoHeaders:   disableAutoHeaders,
		})
	}
}

// echoReasoning decides whether reasoning_content must be echoed on every
// assistant message. Only DeepSeek's thinking mode requires it (and rejects the
// next request without it); other OpenAI-compatible endpoints either ignore an
// unknown field or reject it, so they default to off. An explicit value in the
// config always wins.
func echoReasoning(p Entry) bool {
	if p.EchoReasoningContent != nil {
		return *p.EchoReasoningContent
	}
	// The legacy type predates the endpoint check: a config carrying it always
	// meant DeepSeek, even with no base_url written down.
	if p.Type == "deepseek" {
		return true
	}
	return strings.Contains(strings.ToLower(p.BaseURL), "deepseek.com")
}

func findByName(cfg *Config, name string) (Entry, bool) {
	for _, p := range cfg.Providers {
		if p.Name == name {
			return p, true
		}
	}
	return Entry{}, false
}
