package llm

// RequestMeta carries the caller identity and causal context of one model
// invocation. It is transport-agnostic: providers translate it into their
// conventional observability headers (W3C trace context, session/request ids)
// and never interpret the identifiers beyond formatting.
//
// A nil RequestMeta means the call has no worker context (for example model
// discovery). Providers still apply their static headers, but emit no
// per-request identity headers.
type RequestMeta struct {
	// WorkerID is the niq worker identity that issued the request. It is the
	// raw bus identity and is not necessarily HTTP-header-safe; templates that
	// need it in a header receive a safely encoded form.
	WorkerID string

	// SessionID is the stable, header-safe identity of the conversation
	// subject. In niq this is derived from the project-scoped worker identity
	// (helper.SessionID). It stays constant across every round and compaction
	// of the worker, including restarts.
	SessionID string

	// TraceID is the causal trace the request belongs to: one originating
	// event (human input, timer, peer request) and all rounds/tool calls it
	// causes share it. It is the niq equivalent of a turn/request-group id.
	// Providers turn it into the W3C traceparent trace-id.
	TraceID string

	// RequestKind classifies the call: "reason" for a normal reasoning round,
	// "compaction" for a transcript summarization. Optional.
	RequestKind string
}
