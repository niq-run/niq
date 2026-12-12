package openai

import "testing"

// TestModelMaxOutput verifies the output cap is taken from whichever field the
// /models endpoint populated (OpenRouter nests it under top_provider).
func TestModelMaxOutput(t *testing.T) {
	cases := []struct {
		name string
		m    modelEntry
		want int
	}{
		{"nothing reported", modelEntry{}, 0},
		{"max_output_tokens", modelEntry{MaxOutputTokens: 8192}, 8192},
		{"max_completion_tokens", modelEntry{MaxCompletionTokens: 4096}, 4096},
		{"openrouter top_provider", modelEntry{TopProvider: &topProviderInfo{MaxCompletionTokens: 16384}}, 16384},
		{"top level wins over nested", modelEntry{MaxOutputTokens: 2048, TopProvider: &topProviderInfo{MaxCompletionTokens: 16384}}, 2048},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := modelMaxOutput(tc.m); got != tc.want {
				t.Fatalf("modelMaxOutput(%+v) = %d, want %d", tc.m, got, tc.want)
			}
		})
	}
}
