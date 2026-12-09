package llm

// Role represents a message participant.
type Role string

const (
	RoleSystem     Role = "system"
	RoleUser       Role = "user"
	RoleAssistant  Role = "assistant"
	RoleToolResult Role = "tool" // OpenAI-compatible role for tool result messages
)

// ContentBlockType describes the kind of content in a block.
type ContentBlockType string

const (
	ContentText     ContentBlockType = "text"
	ContentThinking ContentBlockType = "thinking"
	ContentToolCall ContentBlockType = "tool_call"
	ContentImage    ContentBlockType = "image"
)

// ContentBlock is a single piece of content within a Message.
// JSON tags define the wire format used by worker state snapshots.
type ContentBlock struct {
	Type ContentBlockType `json:"type"`

	// Text / thinking content
	Text      string `json:"text,omitempty"`
	Redacted  bool   `json:"redacted,omitempty"`  // thinking: whether the content was redacted
	Signature string `json:"signature,omitempty"` // thinking: verification signature (Anthropic)

	// Responses API reasoning item metadata. Reasoning items must be echoed
	// back verbatim (id + encrypted_content) on the next turn; keeping them on
	// the block preserves the round trip across compaction and replay.
	ReasoningID               string `json:"reasoning_id,omitempty"`
	ReasoningEncryptedContent string `json:"reasoning_encrypted_content,omitempty"`

	// Tool call fields
	ToolCallID    string `json:"tool_call_id,omitempty"`
	ToolName      string `json:"tool_name,omitempty"`
	ToolArguments string `json:"tool_arguments,omitempty"` // JSON string

	// Image fields
	Data     string `json:"data,omitempty"` // base64-encoded
	MIMEType string `json:"mime_type,omitempty"`
}

// Message is a unified message exchanged with the LLM.
// JSON tags define the wire format used by worker state snapshots.
type Message struct {
	Role       Role           `json:"role"`
	Content    []ContentBlock `json:"content,omitempty"`
	Usage      *Usage         `json:"usage,omitempty"`
	Cost       *Cost          `json:"cost,omitempty"`
	StopReason string         `json:"stop_reason,omitempty"` // stop / length / tool_calls / error

	// Model names the model that produced this assistant message. The reason
	// worker stamps it when it applies the round (the configured selection, not
	// whatever the provider echoes back), so a stored transcript keeps its
	// provenance across a later provider switch. Empty = unknown.
	Model string `json:"model,omitempty"`

	// For tool_result messages
	ToolCallID string `json:"tool_call_id,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	IsError    bool   `json:"is_error,omitempty"`
}

// ToolChoice controls whether and which tool the LLM must call.
type ToolChoice interface {
	toolChoiceMarker()
	// Code returns a provider-agnostic choice code: "auto", "required", "none", or "function".
	Code() string
}

var (
	ToolChoiceAuto     = toolChoiceAuto{}
	ToolChoiceRequired = toolChoiceRequired{}
	ToolChoiceNone     = toolChoiceNone{}
)

type toolChoiceAuto struct{}

func (toolChoiceAuto) toolChoiceMarker() {}
func (toolChoiceAuto) Code() string      { return "auto" }

type toolChoiceRequired struct{}

func (toolChoiceRequired) toolChoiceMarker() {}
func (toolChoiceRequired) Code() string      { return "required" }

type toolChoiceNone struct{}

func (toolChoiceNone) toolChoiceMarker() {}
func (toolChoiceNone) Code() string      { return "none" }

// ToolChoiceNamed forces the LLM to call a specific tool.
type ToolChoiceNamed struct{ Name string }

func (ToolChoiceNamed) toolChoiceMarker() {}
func (t ToolChoiceNamed) Code() string    { return "function" }

// Usage records token counts for a completion.
//
// InputTokens is the TOTAL prompt size and always INCLUDES cached tokens:
// adapters normalize providers that report cache read/write separately
// (Anthropic, where input_tokens is only the uncached part) into that shape.
// CacheReadTokens / CacheCreationTokens are a breakdown of that total, never an
// addition to it — so cacheRead/InputTokens is a provider-comparable hit rate.
type Usage struct {
	InputTokens         int
	OutputTokens        int
	TotalTokens         int
	CacheCreationTokens *int
	CacheReadTokens     *int
}

// Cost records the monetary cost of a completion (USD).
type Cost struct {
	Total  float64
	Input  float64
	Output float64
	Cache  float64
}

// ModelInfo describes an LLM model known by a provider.
type ModelInfo struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	ContextWindow int      `json:"context_window"`
	MaxOutput     int      `json:"max_output"`
	InputTypes    []string `json:"input_types"`
	OutputTypes   []string `json:"output_types"`
	Reasoning     bool     `json:"reasoning"`
	// ReasoningEfforts, when non-empty, is the subset of canonical efforts this
	// model actually accepts (e.g. ["low","high"]). Empty means "unrestricted /
	// unknown": a stored preference is used as-is. It complements Reasoning (a
	// coarse on/off) with the finer allowed set the UI can show.
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	ToolCalling      bool     `json:"tool_calling"`
	Pricing          Pricing  `json:"pricing"`
}

// Pricing for a model.
type Pricing struct {
	InputPerMillion  float64 `json:"input_per_million"`
	OutputPerMillion float64 `json:"output_per_million"`
}

// ToolDef describes a tool for the LLM API — just the schema, no worker
// routing metadata. A worker declares its own tool type instead
// (core/itfs/worker.Tool): the same schema plus a Provider field naming the
// worker that serves it.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}
