package gateways

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("NIQ_HOME", home)
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
	return home
}

func TestLoadSavePermissionsAndOverride(t *testing.T) {
	home := setHome(t)
	f, err := Load()
	if err != nil || len(f.Entries) != 0 {
		t.Fatalf("fresh load: %v %v", f, err)
	}
	if err := f.Add(Entry{ID: "work", URL: "https://gw.example:9527", Auth: Auth{Token: "niq_secret"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.Use("work"); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(home, "gateway", "outbound", "gateways.json")
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".gateways-") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}

	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if again.Active != "work" || len(again.Entries) != 1 || again.Entries[0].Auth.Token != "niq_secret" {
		t.Fatalf("round trip = %+v", again)
	}
}

func TestEnvOverride(t *testing.T) {
	setHome(t)
	p := filepath.Join(t.TempDir(), "custom.json")
	t.Setenv("NIQ_GATEWAYS_CONFIG", p)
	if got := Path(); got != p {
		t.Fatalf("Path() = %q, want %q", got, p)
	}
}

func TestValidation(t *testing.T) {
	setHome(t)
	f := &File{}
	for _, e := range []Entry{
		{ID: "bad id", URL: "https://x"},
		{ID: "x", URL: "ftp://x"},
		{ID: "x", URL: "://"},
	} {
		if err := f.Add(e); err == nil {
			t.Fatalf("accepted invalid entry %+v", e)
		}
	}
	if err := f.Add(Entry{ID: "a", URL: "https://x"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Add(Entry{ID: "a", URL: "https://y"}); err != nil {
		t.Fatalf("Add should replace an existing id: %v", err)
	}
	if len(f.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(f.Entries))
	}
}

func TestResolveUnknownAndExportImport(t *testing.T) {
	setHome(t)
	f := &File{}
	if _, err := f.Resolve("nope"); err == nil {
		t.Fatal("unknown id accepted")
	}
	e := Entry{ID: "home", URL: "http://127.0.0.1:9527", Auth: Auth{Token: "niq_t"}}
	if err := f.Add(e); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Resolve("home"); err != nil || got.ID != "home" {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	out, err := f.Export("home")
	if err != nil || len(out.Entries) != 1 || out.Active != "home" {
		t.Fatalf("export: %+v %v", out, err)
	}

	// A fresh machine: the exported file is the seed.
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
	g, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Import(out); err != nil {
		t.Fatal(err)
	}
	if len(g.Entries) != 1 || g.Active != "home" || g.Entries[0].Auth.Token != "niq_t" {
		t.Fatalf("import: %+v", g)
	}
	if err := g.Import(out); err == nil {
		t.Fatal("duplicate import accepted")
	}
}

func TestLocalDetection(t *testing.T) {
	for url, want := range map[string]bool{
		"":                      true,
		"http://127.0.0.1:9527": true,
		"http://localhost:1":    true,
		"https://gw.example":    false,
	} {
		if got := (Entry{URL: url}).Local(); got != want {
			t.Errorf("Local(%q) = %v, want %v", url, got, want)
		}
	}
}

// TestEmptyActiveMeansLocal pins the three legal spellings of "no active
// choice": the key is absent, empty, or null. All of them mean the built-in
// local gateway, not a broken config.
func TestEmptyActiveMeansLocal(t *testing.T) {
	home := setHome(t)
	p := filepath.Join(home, "gateway", "outbound", "gateways.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"missing": `{"entries":[{"id":"work","url":"https://gw.example:9527"}]}`,
		"empty":   `{"active":"","entries":[{"id":"work","url":"https://gw.example:9527"}]}`,
		"null":    `{"active":null,"entries":[{"id":"work","url":"https://gw.example:9527"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if f.Active != "" {
				t.Fatalf("active = %q, want empty", f.Active)
			}
			if _, ok := f.ActiveEntry(); ok {
				t.Fatal("an empty active must not resolve to an entry")
			}
			if len(f.Entries) != 1 {
				t.Fatalf("entries = %d, want 1", len(f.Entries))
			}
		})
	}
}
