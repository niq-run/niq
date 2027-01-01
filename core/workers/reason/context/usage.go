package context

import llm "github.com/niq-run/niq/core/itfs/llm"

// PromptAndCompletion splits usage into prompt and generated tokens.
func PromptAndCompletion(u *llm.Usage) (prompt, completion int) {
	completion = u.OutputTokens
	if u.TotalTokens > u.InputTokens {
		completion = u.TotalTokens - u.InputTokens
	}
	return u.InputTokens, completion
}

// CacheHitPercent returns the prefix-cache hit share, clamped to 100%.
func CacheHitPercent(cacheRead *int, promptTokens int) (float64, bool) {
	if cacheRead == nil || promptTokens <= 0 {
		return 0, false
	}
	pct := float64(*cacheRead) / float64(promptTokens) * 100
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

// CopyIntPtr copies an optional counter.
func CopyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	n := *p
	return &n
}
