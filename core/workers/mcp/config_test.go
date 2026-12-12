package mcp

import "testing"

func TestParseConfigServersAndHeaders(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{
		"servers": []any{
			map[string]any{
				"name":    "files",
				"url":     "https://mcp.example/files",
				"headers": map[string]any{"Authorization": "Bearer ${MCP_TOKEN}"},
			},
		},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if len(cfg.Servers) != 1 {
		t.Fatalf("servers = %d, want 1", len(cfg.Servers))
	}
	s := cfg.Servers[0]
	if s.Name != "files" || s.URL != "https://mcp.example/files" {
		t.Fatalf("server = %+v", s)
	}
	// Parsing keeps the reference as declared: the secret is resolved per
	// request by the host, not baked into the config.
	if got := s.Headers["Authorization"]; got != "Bearer ${MCP_TOKEN}" {
		t.Fatalf("authorization header = %q, want the unresolved template", got)
	}
}

// TestParseConfigLegacyNested keeps existing params.mcp projects working, with
// the flat keys winning on a conflict.
func TestParseConfigLegacyNested(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{
		"mcp": map[string]any{
			"servers": []any{map[string]any{"name": "nested", "url": "https://nested"}},
		},
		"servers": []any{map[string]any{"name": "flat", "url": "https://flat"}},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if len(cfg.Servers) != 1 || cfg.Servers[0].Name != "flat" {
		t.Fatalf("flat servers should win, got %+v", cfg.Servers)
	}
}

func TestParseConfigAllowedTools(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{"allowed_tools": []any{"a", "b"}})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if len(cfg.AllowedTools) != 2 || cfg.AllowedTools[0] != "a" || cfg.AllowedTools[1] != "b" {
		t.Fatalf("allowed_tools = %v, want [a b]", cfg.AllowedTools)
	}
	def, err := ParseConfig(map[string]any{})
	if err != nil {
		t.Fatalf("ParseConfig default: %v", err)
	}
	if def.AllowedTools != nil {
		t.Fatalf("default allowed_tools = %v, want nil", def.AllowedTools)
	}
}

func TestParseConfigValidation(t *testing.T) {
	if _, err := ParseConfig(map[string]any{
		"servers": []any{map[string]any{"name": "no-url"}},
	}); err == nil {
		t.Fatal("expected error for server missing url")
	}
	if _, err := ParseConfig(map[string]any{"mcp": "nope"}); err == nil {
		t.Fatal("expected error for non-object params.mcp")
	}
}

// TestParseConfigServerAllowedTools: the allowlist is per server, with the
// worker-level list kept only as a fallback.
func TestParseConfigServerAllowedTools(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{
		"servers": []any{map[string]any{
			"name": "gh", "url": "https://gh",
			"allowed_tools": []any{"search", "create_issue"},
		}},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	got := cfg.Servers[0].AllowedTools
	if len(got) != 2 || got[0] != "search" || got[1] != "create_issue" {
		t.Fatalf("server allowed_tools = %v", got)
	}
}

// TestParseConfigIgnoresRetiredModes: an old declaration may still carry
// fixed/expose; parsing ignores them rather than failing.
func TestParseConfigIgnoresRetiredModes(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{
		"fixed":   true,
		"expose":  "ready",
		"servers": []any{map[string]any{"name": "a", "url": "https://a"}},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if len(cfg.Servers) != 1 {
		t.Fatalf("servers = %+v", cfg.Servers)
	}
}
