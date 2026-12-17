package openai

import (
	"encoding/json"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestOpenAIReasoningEffortCanonicalValues(t *testing.T) {
	p := &Provider{model: "m"}
	for _, e := range llm.ReasoningEffortLevels {
		body, err := p.buildRequestBody(&llm.CompletionRequest{Context: &llm.Context{ReasoningEffort: &e}}, false)
		if err != nil {
			t.Fatalf("buildRequestBody(%q): %v", e, err)
		}
		var cr chatRequest
		if err := json.Unmarshal(body, &cr); err != nil {
			t.Fatalf("unmarshal(%q): %v", e, err)
		}
		if cr.ReasoningEffort == nil || *cr.ReasoningEffort != string(e) {
			t.Fatalf("reasoning_effort = %v, want %q", cr.ReasoningEffort, e)
		}
	}
	bad := llm.ReasoningEffort("turbo")
	body, err := p.buildRequestBody(&llm.CompletionRequest{Context: &llm.Context{ReasoningEffort: &bad}}, false)
	if err != nil {
		t.Fatalf("buildRequestBody(invalid): %v", err)
	}
	var cr chatRequest
	if err := json.Unmarshal(body, &cr); err != nil {
		t.Fatalf("unmarshal(invalid): %v", err)
	}
	if cr.ReasoningEffort != nil {
		t.Fatalf("invalid effort was forwarded: %q", *cr.ReasoningEffort)
	}
}
