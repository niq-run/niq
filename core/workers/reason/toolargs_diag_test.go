package reason

import (
	"strings"
	"testing"
)

func TestToolArgsKind(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", "empty"},
		{"  \n", "whitespace"},
		{"{}", "empty-object"},
		{`{"command":"ls"}`, "object"},
		{"[]", "non-object"},
		{"null", "non-object"},
		{"{bad", "malformed-json"},
		{`{"command":`, "malformed-json"},
	}
	for _, tc := range cases {
		if got := toolArgsKind(tc.raw); got != tc.want {
			t.Fatalf("toolArgsKind(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestPreviewToolArgs(t *testing.T) {
	if got := previewToolArgs(""); got != `""` {
		t.Fatalf("previewToolArgs(empty) = %s", got)
	}
	if got := previewToolArgs("bad"); got != `"bad"` {
		t.Fatalf("previewToolArgs(short) = %s", got)
	}
	long := strings.Repeat("x", toolArgsPreviewLimit+50)
	got := previewToolArgs(long)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) > toolArgsPreviewLimit+5 {
		t.Fatalf("previewToolArgs(long) = %q (runes=%d)", got, len([]rune(got)))
	}
}

func TestMissingRequiredArgs(t *testing.T) {
	params := map[string]any{"required": []any{"command", "timeout"}}
	if got := missingRequiredArgs(params, map[string]any{"command": "ls"}); len(got) != 1 || got[0] != "timeout" {
		t.Fatalf("missing required = %v, want [timeout]", got)
	}
	if got := missingRequiredArgs(params, map[string]any{"command": "  ", "timeout": 1}); len(got) != 1 || got[0] != "command" {
		t.Fatalf("empty required = %v, want [command]", got)
	}
	if got := missingRequiredArgs(map[string]any{"required": []string{"path"}}, map[string]any{"path": "/tmp/x"}); len(got) != 0 {
		t.Fatalf("satisfied required = %v, want none", got)
	}
	if got := missingRequiredArgs(nil, map[string]any{}); len(got) != 0 {
		t.Fatalf("no schema required = %v, want none", got)
	}
}
