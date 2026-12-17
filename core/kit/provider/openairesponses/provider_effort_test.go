package openairesponses

import (
	"encoding/json"
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestResponsesReasoningEffortCanonicalValues(t *testing.T) {
	p := &Provider{model: "m"}
	for _, e := range llm.ReasoningEffortLevels {
		body, err := p.buildRequestBody(&llm.CompletionRequest{Context: &llm.Context{ReasoningEffort: &e}}, false)
		if err != nil {
			t.Fatalf("buildRequestBody(%q): %v", e, err)
		}
		var rr responsesRequest
		if err := json.Unmarshal(body, &rr); err != nil {
			t.Fatalf("unmarshal(%q): %v", e, err)
		}
		if rr.Reasoning == nil || rr.Reasoning.Effort != string(e) {
			t.Fatalf("reasoning.effort = %+v, want %q", rr.Reasoning, e)
		}
	}
	bad := llm.ReasoningEffort("turbo")
	body, err := p.buildRequestBody(&llm.CompletionRequest{Context: &llm.Context{ReasoningEffort: &bad}}, false)
	if err != nil {
		t.Fatalf("buildRequestBody(invalid): %v", err)
	}
	var rr responsesRequest
	if err := json.Unmarshal(body, &rr); err != nil {
		t.Fatalf("unmarshal(invalid): %v", err)
	}
	if rr.Reasoning != nil {
		t.Fatalf("invalid effort was forwarded: %+v", rr.Reasoning)
	}
}
