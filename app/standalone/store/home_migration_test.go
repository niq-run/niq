package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureHomeLayoutMovesLegacyFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NIQ_HOME", root)
	// Overrides must not redirect the migration destination.
	t.Setenv("NIQ_AUTH_CONFIG", filepath.Join(t.TempDir(), "elsewhere.json"))
	for _, k := range []string{"NIQ_TOKENS_CONFIG", "NIQ_GATEWAYS_CONFIG", "NIQ_ACP_CONFIG", "NIQ_PROVIDER_CONFIG"} {
		t.Setenv(k, "")
	}

	legacy := map[string]string{
		filepath.Join("common", "auth.json"):       `{"user":"u","pass":"p"}`,
		filepath.Join("common", "tokens.json"):     `{"tokens":[]}`,
		filepath.Join("common", "gateways.json"):   `{"entries":[]}`,
		filepath.Join("common", "acp.json"):        `{"project":"demo"}`,
		filepath.Join("common", "config.json"):     `{"default_addr":":9527"}`,
		filepath.Join("common", "onboarding.json"): `{"done":true}`,
		"shell.json":        `{"pid":1}`,
		"niq.log":           "log line\n",
		"update-check.json": `{"checked":"now"}`,
	}
	for rel, body := range legacy {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A pre-existing destination wins and keeps the legacy file untouched.
	existing := filepath.Join(root, "gateway", "outbound", "gateways.json")
	if err := os.MkdirAll(filepath.Dir(existing), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte(`{"entries":[{"id":"keep"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := EnsureHomeLayout(); err != nil {
		t.Fatalf("EnsureHomeLayout: %v", err)
	}

	moved := map[string]string{
		filepath.Join("gateway", "inbound", "auth.json"):    `{"user":"u","pass":"p"}`,
		filepath.Join("gateway", "inbound", "tokens.json"):  `{"tokens":[]}`,
		filepath.Join("gateway", "inbound", "config.json"):  `{"default_addr":":9527"}`,
		filepath.Join("gateway", "inbound", "runtime.json"): `{"pid":1}`,
		filepath.Join("gateway", "outbound", "acp.json"):    `{"project":"demo"}`,
		filepath.Join("common", "webui", "onboarding.json"): `{"done":true}`,
		filepath.Join("logs", "niq.log"):                    "log line\n",
		filepath.Join("cache", "update-check.json"):         `{"checked":"now"}`,
	}
	for rel, want := range moved {
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
	// Existing destination must win; the legacy source stays in place.
	if got, _ := os.ReadFile(existing); string(got) != `{"entries":[{"id":"keep"}]}` {
		t.Fatalf("existing gateway list overwritten: %s", got)
	}
	if _, err := os.Stat(filepath.Join(root, "common", "gateways.json")); err != nil {
		t.Fatalf("legacy gateway list should remain when destination exists: %v", err)
	}
	// Moved credential files are owner-only.
	for _, rel := range []string{
		filepath.Join("gateway", "inbound", "auth.json"),
		filepath.Join("gateway", "inbound", "tokens.json"),
		filepath.Join("gateway", "outbound", "acp.json"),
	} {
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", rel, info.Mode().Perm())
		}
	}

	// Idempotent.
	if err := EnsureHomeLayout(); err != nil {
		t.Fatalf("second EnsureHomeLayout: %v", err)
	}
}

func TestDefaultPathsUseGatewayLayout(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NIQ_HOME", root)
	for _, k := range []string{"NIQ_AUTH_CONFIG", "NIQ_TOKENS_CONFIG", "NIQ_GATEWAYS_CONFIG", "NIQ_PROVIDER_CONFIG"} {
		t.Setenv(k, "")
	}
	cases := map[string]string{
		AuthConfigPath():     filepath.Join(root, "gateway", "inbound", "auth.json"),
		TokensPath():         filepath.Join(root, "gateway", "inbound", "tokens.json"),
		ConfigPath():         filepath.Join(root, "gateway", "inbound", "config.json"),
		GatewayRuntimePath(): filepath.Join(root, "gateway", "inbound", "runtime.json"),
		GatewaysPath():       filepath.Join(root, "gateway", "outbound", "gateways.json"),
		OnboardingPath():     filepath.Join(root, "common", "webui", "onboarding.json"),
		ProviderConfigPath(): filepath.Join(root, "common", "providers", "provider.json"),
		SecretsDir():         filepath.Join(root, "common", "vault"),
		WebUIStorageDir():    filepath.Join(root, "common", "webui"),
		GatewayLogPath():     filepath.Join(root, "logs", "niq.log"),
		UpdateCachePath():    filepath.Join(root, "cache", "update-check.json"),
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
	}
}
