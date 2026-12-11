package provider

// KnownModelWindow fills in the context window for models a provider lists but
// does not describe. The OpenAI-compatible /models endpoint usually returns ids
// only, so a fetched list would otherwise carry no window at all and the worker
// falls back to a provider-wide guess. This is a readable table of the families
// people actually point niq at, matched on the id, and it only ever fills a
// MISSING window — a number the API reports always wins.
//
// Keep it conservative: a wrong window is worse than none, because the reason
// worker's compaction thresholds are derived from it.
var knownModelWindows = []struct {
	prefix string
	window int
}{
	// DeepSeek
	{"deepseek-chat", 128000},
	{"deepseek-reasoner", 128000},
	{"deepseek-v3", 128000},
	{"deepseek-r1", 128000},
	{"deepseek-v4", 1024000},

	// OpenAI
	{"gpt-4.1", 1047576},
	{"gpt-4o", 128000},
	{"gpt-4-turbo", 128000},
	{"gpt-4", 128000},
	{"gpt-3.5", 16385},
	{"o1", 200000},
	{"o3", 200000},
	{"o4", 200000},

	// Anthropic
	{"claude-", 200000},

	// Google
	{"gemini-", 1048576},

	// Others commonly fronted by an OpenAI-compatible endpoint
	{"qwen", 131072},
	{"glm-4", 128000},
	{"doubao", 262144},
	{"kimi", 262144},
	{"moonshot", 131072},
	{"llama-3.1", 131072},
	{"llama-3.3", 131072},
	{"mistral-large", 131072},
}

// modelWindowFor returns a known context window for a model id, or 0 when the
// family is not recognized.
func modelWindowFor(id string) int {
	lower := lowerASCII(id)
	for _, k := range knownModelWindows {
		if len(lower) >= len(k.prefix) && lower[:len(k.prefix)] == k.prefix {
			return k.window
		}
	}
	return 0
}

// lowerASCII lowercases without allocating for the ASCII ids model names use.
func lowerASCII(s string) string {
	b := []byte(s)
	changed := false
	for i := 0; i < len(b); i++ {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
			changed = true
		}
	}
	if !changed {
		return s
	}
	return string(b)
}
