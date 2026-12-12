package workers

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/worker/builtin"
)

// TestCheckSpawnParamsAcceptsDocumentedPayloads walks the payloads the WebUI and
// the preset actually produce. Each carries the type's own keys plus the
// universal ones (publish/subscriptions are sent for every managed type).
func TestCheckSpawnParamsAcceptsDocumentedPayloads(t *testing.T) {
	cases := map[string]map[string]any{
		"reason": {
			"whoami": "issue triager", "focus": "watching new bugs",
			"allow_label_update": true,
			"programs":           []any{map[string]any{"name": "p", "content_type": "playbook"}},
			"events":             []any{"github.issue.new"},
			"provider":           "openai", "model": "gpt-4o",
			"collaborators": []any{"reviewer"},
			"budget_soft":   0.85, "budget_hard": 0.97,
			"tail_tokens":       10_000,
			"compact_directive": "summarize tersely",
		},
		"coding": {
			"workspace": "ws", "cwd": "/tmp/project",
			"provider": "openai",
		},
		"workspace": {
			"mounts": []any{"/tmp/a", "/tmp/b"}, "approver": "webui",
		},
		"program":   {"mounts": []any{"/tmp/programs"}},
		"timer":     {"readme": "custom", "readme_append": "more"},
		"host":      {},
		"directory": {},
		"history":   {"max_list_events": 10, "max_list_item_bytes": 1024},
		"mcp": {
			"expose": "agentic", "fixed": true,
			"servers":       []any{map[string]any{"name": "gh", "url": "https://x"}},
			"allowed_tools": []any{"search"},
		},
		"niq": {
			"remote_url": "http://b", "remote_worker_id": "far",
			"remote_credential": "env://TOKEN", "recipient": "reason.local",
		},
	}
	for typ, payload := range cases {
		if err := builtin.CheckSpawnParams(typ, contractOf(t, typ))(payload); err != nil {
			t.Errorf("%s: documented payload rejected: %v", typ, err)
		}
	}
}

// TestCheckSpawnParamsRejectsUnreadParameters is the point of the change: a
// parameter the type does not read must fail the call, not be dropped.
func TestCheckSpawnParamsRejectsUnreadParameters(t *testing.T) {
	check := builtin.CheckSpawnParams("reason", contractOf(t, "reason"))
	err := check(map[string]any{"prompt": "Triage issues."})
	if err == nil {
		t.Fatal("reason accepted \"prompt\": it would look like a successful spawn that initialised nothing")
	}
	msg := err.Error()
	if !strings.Contains(msg, `"prompt"`) {
		t.Fatalf("error does not name the offending key: %q", msg)
	}
	if !strings.Contains(msg, "unknown spawn parameter") {
		t.Fatalf("error is not the plain unknown-parameter report: %q", msg)
	}
	if !strings.Contains(msg, "programs") || !strings.Contains(msg, "whoami") {
		t.Fatalf("error does not list what the type accepts: %q", msg)
	}
}

// TestCheckSpawnParamsRejectsCrossTypeKeys covers the same mistake between two
// known types: a reason-only key on a workspace.
func TestCheckSpawnParamsRejectsCrossTypeKeys(t *testing.T) {
	check := builtin.CheckSpawnParams("workspace", contractOf(t, "workspace"))
	err := check(map[string]any{"goal": "Do things."})
	if err == nil || !strings.Contains(err.Error(), `"goal"`) {
		t.Fatalf("workspace err = %v, want it to reject \"goal\"", err)
	}
	// The contract is what the error says the type accepts.
	if !strings.Contains(err.Error(), "mounts") || !strings.Contains(err.Error(), "path") {
		t.Fatalf("error does not list the workspace contract: %q", err)
	}
}

// TestCheckSpawnParamsRejectsIdentityKeys verifies identity, display and ACL
// fields are NOT params: they live on the declaration, so a caller that puts
// them inside params gets a clear error rather than a silently duplicated value.
func TestCheckSpawnParamsRejectsIdentityKeys(t *testing.T) {
	bad := map[string]any{
		"type": "x", "id": "y", "label": "L", "tags": []any{"t"},
		"description": "d", "publish": []any{"*"}, "subscriptions": []any{"worker.input"},
	}
	for typ, params := range allContracts(t) {
		for k, v := range bad {
			if err := builtin.CheckSpawnParams(typ, params)(map[string]any{k: v}); err == nil {
				t.Errorf("%s accepted identity/ACL key %q in params", typ, k)
			}
		}
	}
}

// TestValidateProcessParams verifies managed-process params are env-shaped.
func TestValidateProcessParams(t *testing.T) {
	if err := builtin.ValidateProcessParams(map[string]any{"TOKEN": "env://TOKEN", "ROOT": "/data"}); err != nil {
		t.Fatalf("valid env rejected: %v", err)
	}
	for _, bad := range []map[string]any{
		{"K": 1},
		{"K": []any{"x"}},
		{"NIQ_WORKER_ID": "x"},
		{"A=B": "x"},
	} {
		if err := builtin.ValidateProcessParams(bad); err == nil {
			t.Fatalf("invalid env accepted: %+v", bad)
		}
	}
}

// TestParseProgramsRoundTripsDeclarationFields verifies the params shape keeps
// everything a runtime attach persists: content, tags, lock and path.
func TestParseProgramsRoundTripsDeclarationFields(t *testing.T) {
	got := ParsePrograms(map[string]any{"programs": []any{
		map[string]any{
			"name": "rules", "content_type": "instruction", "content": "do this",
			"description": "guardrails", "tags": []any{"ops", "safety"},
			"locked": true, "path": "rules",
		},
		map[string]any{"name": "runbook", "content_type": "playbook", "form_type": "script"},
	}}, "r1")
	if len(got) != 2 {
		t.Fatalf("programs = %d, want 2", len(got))
	}
	if got[0].Name != "rules" || got[0].EntryContent.Content != "do this" ||
		!got[0].Locked || len(got[0].Tags) != 2 || got[0].Path != "rules" {
		t.Fatalf("instruction = %+v", got[0])
	}
	if got[1].Path != "runbook" || got[1].EntryContent.FormType != "script" {
		t.Fatalf("playbook = %+v", got[1])
	}
}

// TestParseProgramsEmptyVsAbsent: an explicit empty list means "no programs"
// (a runtime detach of the last one), while an absent key seeds the type
// default.
func TestParseProgramsEmptyVsAbsent(t *testing.T) {
	if got := ParsePrograms(map[string]any{"programs": []any{}}, "r1"); len(got) != 0 {
		t.Fatalf("explicit empty list = %+v, want none", got)
	}
	got := ParsePrograms(map[string]any{}, "r1")
	if len(got) != 1 || got[0].Name != "r1-instruction" {
		t.Fatalf("absent key = %+v, want the seeded default", got)
	}
}
