package llm

import (
	"context"
	"fmt"
)

// ProviderInfo describes one selectable provider: its name, default model, and
// the model list with metadata. It is the wire shape the provider.list
// extension returns.
type ProviderInfo struct {
	Name         string      `json:"name"`
	Default      string      `json:"default"`
	Models       []string    `json:"models"`
	ModelDetails []ModelInfo `json:"model_details,omitempty"`
}

// Binding is one worker's view of the provider catalog: the global list, its
// own current selection, and a way to build a client for that selection.
//
// The binding holds metadata only. NewClient is called by the worker before
// every LLM request, so the client is built from the current configuration and
// credentials at request time instead of being cached for the worker's
// lifetime.
type Binding interface {
	// List enumerates the available providers and their models.
	List() []ProviderInfo
	// Current reports this worker's selected provider and model.
	Current() (name, model string)
	// Use changes the selection, rejecting an unknown provider/model.
	Use(name, model string) error
	// NewClient builds a client for the current selection.
	NewClient() (LLMProvider, error)
}

// LLMProvider is the core abstraction for calling language models.
type LLMProvider interface {
	// Complete performs a non-streaming completion.
	Complete(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error)

	// CompleteStream performs a streaming completion.
	// Consumer pulls events via EventStream.Next().
	CompleteStream(ctx context.Context, req *CompletionRequest) (*EventStream, error)

	// ListModels returns models known by this provider.
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

// CompletionRequest wraps all inputs for an LLM call.
type CompletionRequest struct {
	Model      string
	Context    *Context
	ToolChoice ToolChoice

	// Meta carries the caller identity and causal context for observability
	// headers. Optional; nil for calls without worker context (e.g. model
	// discovery).
	Meta *RequestMeta
}

// CompletionResponse wraps the result of a non-streaming call.
type CompletionResponse struct {
	Message Message
	Usage   Usage
	Cost    Cost
}

// ---------------------------------------------------------------------------

// ErrorType categorises an LLM error.
type ErrorType string

const (
	ErrorAuthFailed    ErrorType = "authentication"
	ErrorRateLimit     ErrorType = "rate_limit"
	ErrorContextLength ErrorType = "context_length"
	ErrorBadRequest    ErrorType = "bad_request"
	ErrorProvider      ErrorType = "provider"
	ErrorTimeout       ErrorType = "timeout"
	ErrorAborted       ErrorType = "aborted"
)

// LLMError is a structured error returned by an LLM provider.
type LLMError struct {
	Type    ErrorType
	Message string
	Cause   error
}

func (e *LLMError) Error() string {
	return fmt.Sprintf("llm error [%s]: %s", e.Type, e.Message)
}

func (e *LLMError) Unwrap() error {
	return e.Cause
}
