package helper

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/llm"
)

func TestNormalizeToolName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", InvalidToolName},
		{"   ", InvalidToolName},
		{"\n\t", InvalidToolName},
		{"bash", "bash"},
		{" bash ", " bash "},
	}
	for _, c := range cases {
		if got := NormalizeToolName(c.in); got != c.want {
			t.Fatalf("NormalizeToolName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeToolArguments(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "{}"},
		{"whitespace", "  \n\t ", "{}"},
		{"truncated object", `{"cmd": "ls`, "{}"},
		{"trailing garbage", `{"cmd":"ls"}garbage`, "{}"},
		{"array", `[1,2]`, "{}"},
		{"string", `"not an object"`, "{}"},
		{"null", `null`, "{}"},
		{"number", `42`, "{}"},
		{"empty object", `{}`, `{}`},
		{"object preserved", `{"cmd": "ls", "n": 1}`, `{"cmd": "ls", "n": 1}`},
		{"object whitespace preserved", "  {\"cmd\":\"ls\"}\n", "  {\"cmd\":\"ls\"}\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := NormalizeToolArguments(c.in); got != c.want {
				t.Fatalf("NormalizeToolArguments(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestParseToolArguments(t *testing.T) {
	args, err := ParseToolArguments("")
	if err != nil || args == nil || len(args) != 0 {
		t.Fatalf("empty args = %v, %v; want an empty map", args, err)
	}

	args, err = ParseToolArguments(`{"cmd":"ls","n":1}`)
	if err != nil {
		t.Fatalf("valid object: %v", err)
	}
	if args["cmd"] != "ls" || args["n"] != float64(1) {
		t.Fatalf("decoded args = %v", args)
	}

	for _, bad := range []string{`{"cmd":`, `[]`, `"x"`, `null`} {
		if _, err := ParseToolArguments(bad); err == nil {
			t.Fatalf("ParseToolArguments(%q) accepted a non-object", bad)
		}
	}
}

// TestNormalizeToolCallsIsCopyOnWrite verifies the repaired copy fixes a legacy
// tool call without mutating the blocks the live transcript shares, and leaves
// a message that needs no repair on its original slice (a warm prompt prefix
// stays byte-identical).
func TestNormalizeToolCallsIsCopyOnWrite(t *testing.T) {
	valid := ` {"cmd":"ls"} `
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: `{"cmd":`},
		}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash", ToolArguments: valid},
		}},
	}
	legacy := msgs[0].Content
	untouched := msgs[1].Content

	got := NormalizeToolCallsCopy(msgs)
	if name, args := got[0].Content[0].ToolName, got[0].Content[0].ToolArguments; name != InvalidToolName || args != "{}" {
		t.Fatalf("repaired call = (%q, %q), want (%q, {})", name, args, InvalidToolName)
	}
	// The shared block behind the source must not be rewritten.
	if legacy[0].ToolName != "" || legacy[0].ToolArguments != `{"cmd":` {
		t.Fatalf("source message mutated: %+v", legacy[0])
	}
	// A message that needed no repair keeps its original slice.
	if &got[1].Content[0] != &untouched[0] {
		t.Fatal("valid message was copied instead of reused")
	}
	if got[1].Content[0].ToolArguments != valid {
		t.Fatalf("valid args changed: %q", got[1].Content[0].ToolArguments)
	}
}

// TestNormalizeToolCallsInPlace verifies the ingress form repairs the message
// the model produced, for both unusable fields.
func TestNormalizeToolCallsInPlace(t *testing.T) {
	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "", ToolArguments: `{"cmd":`},
		{Type: llm.ContentText, Text: "keep me"},
	}}
	NormalizeToolCalls(msg)
	if msg.Content[0].ToolName != InvalidToolName || msg.Content[0].ToolArguments != "{}" {
		t.Fatalf("call not repaired: %+v", msg.Content[0])
	}
	if msg.Content[1].Text != "keep me" {
		t.Fatalf("non-tool block changed: %+v", msg.Content[1])
	}
}
