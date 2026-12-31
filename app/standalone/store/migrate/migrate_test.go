package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/niq-run/niq/app/standalone/credentials"
	"github.com/niq-run/niq/app/standalone/helper"
	"github.com/niq-run/niq/core/kit/secret"
)

func requireCompatible(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(compatibilityPath(dir))
	if err != nil {
		t.Fatalf("read compatibility marker: %v", err)
	}
	if got, want := strings.TrimSpace(string(raw)), strconv.Itoa(CompatibilityVersion); got != want {
		t.Fatalf("compatibility marker = %q, want %q", got, want)
	}
}

func dropCompatibility(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(compatibilityPath(dir)); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove compatibility marker: %v", err)
	}
}

func write(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
}

// identityOf returns one identity record from the bus store at dir, or nil.
func identityOf(t *testing.T, dir, id string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "identities.json"))
	if err != nil {
		t.Fatalf("read identities.json: %v", err)
	}
	var file struct {
		Identities []map[string]any `json:"identities"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("parse identities.json: %v", err)
	}
	for _, idt := range file.Identities {
		if idt["worker_id"] == id {
			return idt
		}
	}
	return nil
}

func readMap(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEnsureProjectLegacy(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{
		"id": "sep5", "created_at": "2026-01-01T00:00:00Z", "ports": map[string]any{"bus": 123, "webui": 456},
		"archived": map[string]any{"retired": true},
		"workers": []any{
			map[string]any{"type": "reason", "id": "niq", "managed": true, "instruction": "do x", "provider": "volc",
				"params": map[string]any{"goal": "g"}, "subscriptions": []any{"worker.ready"}},
			map[string]any{"type": "mcp", "id": "proc", "managed": false, "command": []any{"x"}, "env": map[string]any{"K": "V"},
				"params": map[string]any{"TOKEN": "t"}, "token_ttl_seconds": 10},
			map[string]any{"type": "mcp", "id": "remote", "managed": false, "remote": true, "publish": []any{"*"}},
			map[string]any{"type": "timer", "id": "old", "archived": true},
			map[string]any{"type": "timer", "id": "retired"},
		},
	})
	write(t, filepath.Join(dir, "id", "identities.json"), map[string]any{
		"niq": map[string]any{
			"WorkerID": "niq", "Type": "reason", "Credential": "",
			"SubscribeAllow": []any{map[string]any{"type": "worker.input", "source": "timer"}},
		},
		"remote": map[string]any{
			"WorkerID": "remote", "Type": "mcp", "Credential": "tok-secret", "Remote": true,
			"PublishAllow": []any{map[string]any{"type": "*", "target": "*"}},
		},
		"ghost": map[string]any{"WorkerID": "ghost", "Type": "timer", "Credential": "x"},
	})
	if err := os.WriteFile(filepath.Join(dir, "id", "root_secret"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	meta := readMap(t, filepath.Join(dir, "project.json"))
	if meta["schema_version"] != float64(2) || meta["id"] != "sep5" {
		t.Fatalf("project.json = %+v", meta)
	}
	if _, ok := meta["workers"]; ok {
		t.Fatal("workers leaked into project.json")
	}

	active := readMap(t, filepath.Join(dir, "workers.json"))
	activeWorkers := active["workers"].([]any)
	if len(activeWorkers) != 3 { // niq, proc, remote
		t.Fatalf("active workers = %d", len(activeWorkers))
	}
	byID := map[string]map[string]any{}
	for _, w := range activeWorkers {
		m := w.(map[string]any)
		byID[m["id"].(string)] = m
	}
	niq := byID["niq"]
	if niq["placement"] != "in-process" {
		t.Fatalf("niq placement = %v", niq["placement"])
	}
	// The retired spawn params (instruction/goal) are dropped on migration; only
	// the live provider param survives.
	niqParams := niq["params"].(map[string]any)
	if len(niqParams) != 1 || niqParams["provider"] != "volc" {
		t.Fatalf("niq params = %+v", niq["params"])
	}
	if _, ok := niqParams["instruction"]; ok {
		t.Fatalf("retired instruction param survived: %+v", niqParams)
	}
	if _, ok := niqParams["goal"]; ok {
		t.Fatalf("retired goal param survived: %+v", niqParams)
	}
	if _, ok := niq["subscriptions"]; ok {
		t.Fatalf("subscriptions still inline in workers.json: %+v", niq)
	}
	if got := identityOf(t, dir, "niq"); len(got["subscribe_allow"].([]any)) != 1 {
		t.Fatalf("niq identity = %+v, want the inline subscription moved to identities.json", got)
	}

	proc := byID["proc"]
	if proc["placement"] != "managed-process" || proc["params"].(map[string]any)["K"] != "V" {
		t.Fatalf("proc = %+v", proc)
	}
	if _, ok := proc["credential"]; ok {
		t.Fatalf("managed-process credential persisted: %+v", proc)
	}
	if _, ok := proc["token_ttl_seconds"]; ok {
		t.Fatalf("managed-process ttl persisted: %+v", proc)
	}

	remote := byID["remote"]
	if remote["placement"] != "unmanaged-process" {
		t.Fatalf("remote = %+v", remote)
	}
	if _, ok := remote["credential"]; ok {
		t.Fatalf("credential still inline in workers.json: %+v", remote)
	}
	remoteIDT := identityOf(t, dir, "remote")
	if remoteIDT["remote"] != true {
		t.Fatalf("remote identity = %+v, want remote identity without a credential", remoteIDT)
	}
	if _, ok := remoteIDT["credential"]; ok {
		t.Fatalf("identity file still stores a credential: %+v", remoteIDT)
	}

	// The legacy timer declarations are retired by direct injection rather than
	// migrated: timer is now an assembly-injected builtin.
	arch := readMap(t, filepath.Join(dir, "workers.archived.json"))
	archWorkers := arch["workers"].([]any)
	if len(archWorkers) != 0 { // old and retired were both direct-builtin types
		t.Fatalf("archived = %d, want 0 after stripping direct builtins", len(archWorkers))
	}

	if _, err := os.Stat(filepath.Join(dir, "root_secret")); err != nil {
		t.Fatalf("root_secret not at project root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "id", "identities.json")); err == nil {
		t.Fatal("id/identities.json still present")
	}
	if _, err := os.Stat(filepath.Join(dir, "identities.json")); err != nil {
		t.Fatal("bus identity store was not written")
	}
	if _, err := os.Stat(filepath.Join(dir, "id")); err == nil {
		t.Fatal("empty id dir not removed")
	}
	report := readMap(t, filepath.Join(dir, "migration-report.json"))
	orphans := report["orphan_identities"].([]any)
	if len(orphans) != 1 || orphans[0] != "ghost" {
		t.Fatalf("orphans = %+v", orphans)
	}
	requireCompatible(t, dir)

	// Idempotent. Drop the marker so the migration steps actually run again.
	dropCompatibility(t, dir)
	if err := EnsureProject(dir); err != nil {
		t.Fatalf("second EnsureProject: %v", err)
	}
	requireCompatible(t, dir)
}

func TestEnsureSecretsMigratesLegacyOnce(t *testing.T) {
	root := t.TempDir()
	vaultDir := filepath.Join(root, "common", "vault")
	if err := os.MkdirAll(filepath.Join(vaultDir, "group"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "token-a"), []byte("sk-a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "group", "json-ish"), []byte(`{"api_key":"abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// An already-structured entry must keep its kind/data through the migration.
	store := credentials.New(vaultDir)
	if err := store.PutEntry("oauth/keep", &secret.Secret{
		Kind: secret.KindOAuth,
		Data: map[string]any{
			"provider": "demo",
			"tokens":   map[string]any{"access_token": "a1", "refresh_token": "r1"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if err := EnsureSecrets(vaultDir); err != nil {
		t.Fatalf("EnsureSecrets: %v", err)
	}
	marker := filepath.Join(root, "common", ".vault.compatibility")
	raw, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(raw)) != strconv.Itoa(SecretsCompatibilityVersion) {
		t.Fatalf("secrets marker = %q, %v", raw, err)
	}
	// Marker is outside the vault and never appears in the credential list.
	if _, err := os.Stat(filepath.Join(vaultDir, ".vault.compatibility")); !os.IsNotExist(err) {
		t.Fatalf("marker leaked into vault dir: %v", err)
	}

	envA, err := store.GetEntry("token-a")
	if err != nil || envA.Kind != secret.KindToken || envA.Data["value"] != "sk-a" {
		t.Fatalf("token-a = %#v, %v", envA, err)
	}
	envJSON, err := store.GetEntry("group/json-ish")
	if err != nil || envJSON.Kind != secret.KindToken || envJSON.Data["value"] != `{"api_key":"abc"}` {
		t.Fatalf("json-ish = %#v, %v", envJSON, err)
	}
	envOAuth, err := store.GetEntry("oauth/keep")
	if err != nil || envOAuth.Kind != secret.KindOAuth {
		t.Fatalf("oauth/keep = %#v, %v", envOAuth, err)
	}
	tokens, _ := secret.OAuthTokens(envOAuth)
	if tokens["access_token"] != "a1" || tokens["refresh_token"] != "r1" {
		t.Fatalf("oauth/keep tokens = %#v", tokens)
	}
	// File is now a structured envelope and keeps 0600.
	fileRaw, err := os.ReadFile(filepath.Join(vaultDir, "token-a"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fileRaw), `"schema": "niq.secret.v1"`) {
		t.Fatalf("token-a file = %s, want structured envelope", fileRaw)
	}
	info, err := os.Stat(filepath.Join(vaultDir, "token-a"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token-a mode = %v, %v", info, err)
	}

	// Fast path: touching a file after the marker is written is not migrated.
	if err := os.WriteFile(filepath.Join(vaultDir, "late-raw"), []byte("late"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSecrets(vaultDir); err != nil {
		t.Fatalf("second EnsureSecrets: %v", err)
	}
	lateRaw, _ := os.ReadFile(filepath.Join(vaultDir, "late-raw"))
	if string(lateRaw) != "late" {
		t.Fatalf("marker fast path rewrote late-raw: %q", lateRaw)
	}

	// Removing the marker forces an idempotent pass that still preserves data.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSecrets(vaultDir); err != nil {
		t.Fatalf("EnsureSecrets after marker drop: %v", err)
	}
	again, err := store.GetEntry("token-a")
	if err != nil || again.Data["value"] != "sk-a" {
		t.Fatalf("token-a after re-run = %#v, %v", again, err)
	}
	// late-raw was a legacy raw string on this forced pass and became a token.
	lateEntry, err := store.GetEntry("late-raw")
	if err != nil || lateEntry.Kind != secret.KindToken || lateEntry.Data["value"] != "late" {
		t.Fatalf("late-raw after forced pass = %#v, %v", lateEntry, err)
	}
}

func TestEnsureTemplates(t *testing.T) {
	dir := t.TempDir()
	tmplDir := filepath.Join(dir, "legacy")
	write(t, filepath.Join(tmplDir, "template.json"), map[string]any{
		"workers": []any{
			map[string]any{"type": "reason", "id": "r", "instruction": "do x", "mounts": []any{"/tmp/x"}},
			map[string]any{"type": "mcp", "id": "p", "managed": false, "command": []any{"x"}, "env": map[string]any{"K": "V"}},
		},
	})
	if err := EnsureTemplates(dir); err != nil {
		t.Fatalf("EnsureTemplates: %v", err)
	}
	m := readMap(t, filepath.Join(tmplDir, "template.json"))
	if m["schema_version"] != float64(2) {
		t.Fatalf("template = %+v", m)
	}
	workers := m["workers"].([]any)
	r := workers[0].(map[string]any)
	rParams := r["params"].(map[string]any)
	// instruction is a retired spawn param: converted away, mounts kept.
	if _, ok := rParams["instruction"]; ok {
		t.Fatalf("retired instruction param survived: %+v", rParams)
	}
	if mounts, _ := rParams["mounts"].([]any); len(mounts) != 1 || mounts[0] != "/tmp/x" {
		t.Fatalf("reason params = %+v", rParams)
	}
	p := workers[1].(map[string]any)
	if p["placement"] != "managed-process" || p["params"].(map[string]any)["K"] != "V" {
		t.Fatalf("process worker = %+v", p)
	}
	requireCompatible(t, dir)

	// Drop the marker so a second pass really walks the template again.
	dropCompatibility(t, dir)
	if err := EnsureTemplates(dir); err != nil {
		t.Fatalf("second EnsureTemplates: %v", err)
	}
	if got := readMap(t, filepath.Join(tmplDir, "template.json")); got["schema_version"] != float64(2) {
		t.Fatalf("template after second pass = %+v", got)
	}
	requireCompatible(t, dir)
}

// TestNormalizeNamesRewritesRetiredVocabulary verifies the in-place name
// normalization: retired types and ids are rewritten in the declaration files,
// ACL references follow their worker, and a second pass is a no-op.
func TestNormalizeNamesRewritesRetiredVocabulary(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("project.json", `{"schema_version":2,"id":"p"}`)
	write("workers.json", `{"schema_version":2,"workers":[
		{"id":"webui-hiw","type":"hiw","placement":"in-process"},
		{"id":"niw-niqa","type":"niw","params":{"remote_url":"http://b","remote_worker_id":"far"}},
		{"id":"far","type":"remote-niw","placement":"unmanaged-process"},
		{"id":"ws","type":"workspace","params":{"approver":"webui-hiw"},
		 "publish":[{"type":"request.*","target":"webui-hiw"}],
		 "subscriptions":[{"type":"worker.input","source":"webui-hiw"}]}
	]}`)

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "workers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Workers []struct {
			ID     string `json:"id"`
			Type   string `json:"type"`
			Params struct {
				Approver string `json:"approver"`
			} `json:"params"`
			Publish       []struct{ Target string } `json:"publish"`
			Subscriptions []struct{ Source string } `json:"subscriptions"`
		} `json:"workers"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatalf("parse: %v", err)
	}
	got := map[string]string{}
	for _, w := range set.Workers {
		got[w.ID] = w.Type
	}
	// The WebUI's declaration is DROPPED, not renamed: it is app-hosted now, and a
	// leftover declaration would show a phantom stopped worker that can never start
	// (type interface has no builder).
	want := map[string]string{"niw-niqa": "niq", "far": "niq", "ws": "workspace"}
	for id, typ := range want {
		if got[id] != typ {
			t.Errorf("worker %s: type = %q, want %q (all: %v)", id, got[id], typ, got)
		}
	}
	if _, ok := got["user"]; ok {
		t.Errorf("the webui declaration survived: %v", got)
	}
	if _, ok := got["webui-hiw"]; ok {
		t.Errorf("the webui-hiw declaration survived: %v", got)
	}
	for _, w := range set.Workers {
		if w.ID != "ws" {
			continue
		}
		if w.Params.Approver != "user" {
			t.Errorf("approver = %q, want webui", w.Params.Approver)
		}
		if len(w.Publish) != 0 || len(w.Subscriptions) != 0 {
			t.Errorf("inline ACL survived: publish=%+v subscriptions=%+v", w.Publish, w.Subscriptions)
		}
	}

	if idt := identityOf(t, dir, "ws"); idt != nil {
		if pub := idt["publish_allow"].([]any); len(pub) != 1 {
			t.Errorf("ws publish_allow = %+v, want 1 entry", pub)
		}
		if sub := idt["subscribe_allow"].([]any); len(sub) != 1 {
			t.Errorf("ws subscribe_allow = %+v, want 1 entry", sub)
		}
	}

	// Idempotent: a second pass leaves the bytes untouched. Drop the marker so
	// the rename pass really runs again instead of taking the marker fast path.
	first, _ := os.ReadFile(filepath.Join(dir, "workers.json"))
	dropCompatibility(t, dir)
	if err := EnsureProject(dir); err != nil {
		t.Fatalf("second EnsureProject: %v", err)
	}
	second, _ := os.ReadFile(filepath.Join(dir, "workers.json"))
	if string(first) != string(second) {
		t.Fatal("normalization is not idempotent")
	}
	requireCompatible(t, dir)
}

// presenceFixture writes a schema-2 project whose identity file carries the
// pre-health grants: worker.discover where worker.health belongs now.
func presenceFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"id": "p", "schema_version": 2})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{"schema_version": 2, "workers": []any{}})
	write(t, filepath.Join(dir, "identities.json"), map[string]any{
		"schema_version": 1,
		"identities": []any{
			map[string]any{"worker_id": "directory", "type": "directory",
				"publish_allow":   []any{map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "worker.ready", "target": "*"}, map[string]any{"type": "worker.discover", "target": "*"}},
				"subscribe_allow": []any{map[string]any{"type": "worker.discover", "source": "*"}, map[string]any{"type": "worker.ready", "source": "*"}, map[string]any{"type": "worker.gone", "source": "*"}}},
			map[string]any{"worker_id": "host", "type": "host",
				"publish_allow":   []any{map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "worker.ready", "target": "*"}, map[string]any{"type": "worker.discover", "target": "*"}},
				"subscribe_allow": []any{map[string]any{"type": "worker.discover", "source": "*"}}},
			map[string]any{"worker_id": "timer", "type": "timer",
				"publish_allow":   []any{map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "timer.timeout", "target": "*"}, map[string]any{"type": "worker.input", "target": "*"}, map[string]any{"type": "worker.ready", "target": "*"}},
				"subscribe_allow": []any{map[string]any{"type": "worker.discover", "source": "*"}}},
			// A customized host: the extra grant is outside the legacy universe,
			// so its ACL is authoritative and must not be touched.
			map[string]any{"worker_id": "host2", "type": "host",
				"publish_allow":   []any{map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "worker.discover", "target": "*"}},
				"subscribe_allow": []any{map[string]any{"type": "worker.discover", "source": "*"}}},
			// A worker of another type keeps its discover grant: the repair is
			// scoped to the presence workers.
			map[string]any{"worker_id": "niq", "type": "reason",
				"subscribe_allow": []any{map[string]any{"type": "worker.discover", "source": "*"}}},
		},
	})
	return dir
}

// grantKeys flattens an identity record's grant lists to "type|target" strings.
func grantKeys(t *testing.T, idt map[string]any, field, targetKey string) []string {
	t.Helper()
	raw, _ := idt[field].([]any)
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		m := e.(map[string]any)
		target, _ := m[targetKey].(string)
		if target == "" {
			target = "*"
		}
		out = append(out, m["type"].(string)+"|"+target)
	}
	return out
}

func TestRepairMCPCredentialGrant(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "identities.json"), map[string]any{
		"schema_version": 1,
		"identities": []any{
			map[string]any{"worker_id": "mcp", "type": "mcp",
				"publish_allow": []any{map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "worker.ready", "target": "*"}}},
			map[string]any{"worker_id": "mcp2", "type": "mcp",
				"publish_allow": []any{map[string]any{"type": "request.*", "target": "*"}}},
			map[string]any{"worker_id": "mcp-v4", "type": "mcp",
				"publish_allow": []any{
					map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "worker.ready", "target": "*"},
					map[string]any{"type": "approval.request", "target": "*"}, map[string]any{"type": "mcp.event", "target": "*"},
					map[string]any{"type": "credential.ensure", "target": "*"},
				}},
			map[string]any{"worker_id": "ws", "type": "workspace",
				"publish_allow": []any{
					map[string]any{"type": "request.*", "target": "*"}, map[string]any{"type": "worker.ready", "target": "*"},
					map[string]any{"type": "approval.request", "target": "*"},
				}},
		},
	})
	for run := 0; run < 2; run++ {
		if err := repairMCPCredentialGrant(dir); err != nil {
			t.Fatalf("repairMCPCredentialGrant run %d: %v", run, err)
		}
	}
	for _, id := range []string{"mcp", "mcp-v4"} {
		idt := identityOf(t, dir, id)
		if got := strings.Join(grantKeys(t, idt, "publish_allow", "target"), ","); got != "request.*|*,worker.ready|*,elicitation.request|*,mcp.event|*,credential.ensure|*" {
			t.Fatalf("%s publish = %v, want unified elicitation grant", id, got)
		}
	}
	if got := strings.Join(grantKeys(t, identityOf(t, dir, "ws"), "publish_allow", "target"), ","); got != "request.*|*,worker.ready|*,elicitation.request|*" {
		t.Fatalf("workspace publish = %v, want elicitation.request", got)
	}
	custom := identityOf(t, dir, "mcp2")
	if got := strings.Join(grantKeys(t, custom, "publish_allow", "target"), ","); got != "request.*|*" {
		t.Fatalf("customized mcp grant changed: %v", got)
	}
}

// TestPresenceGrantRepair pins the upgrade path for projects whose presence
// workers were identified before worker.health existed: on the health probe's
// path the stale discover grant is replaced by health, and only when the stored
// list is exactly the legacy default. Off that path, and for customized ACLs,
// nothing changes.
func TestPresenceGrantRepair(t *testing.T) {
	dir := presenceFixture(t)
	for run := 0; run < 2; run++ { // idempotent
		dropCompatibility(t, dir) // force the steps to run on both passes
		if err := EnsureProject(dir); err != nil {
			t.Fatalf("EnsureProject (run %d): %v", run, err)
		}
		requireCompatible(t, dir)
	}

	dirID := identityOf(t, dir, "directory")
	if got := grantKeys(t, dirID, "publish_allow", "target"); strings.Join(got, ",") != "request.*|*,worker.ready|*,worker.health|*" {
		t.Fatalf("directory publish = %v, want health in place of discover", got)
	}
	// Off the probe path: the directory's subscription is not repaired (a
	// stale discover entry there is harmless).
	if got := grantKeys(t, dirID, "subscribe_allow", "source"); strings.Join(got, ",") != "worker.discover|*,worker.ready|*,worker.gone|*" {
		t.Fatalf("directory subscribe = %v", got)
	}
	for _, id := range []string{"host", "timer"} {
		idt := identityOf(t, dir, id)
		if got := grantKeys(t, idt, "subscribe_allow", "source"); strings.Join(got, ",") != "worker.health|*" {
			t.Fatalf("%s subscribe = %v, want [worker.health]", id, got)
		}
	}
	// The host's publish list is off the probe path and stays as stored.
	if got := grantKeys(t, identityOf(t, dir, "host"), "publish_allow", "target"); strings.Join(got, ",") != "request.*|*,worker.ready|*,worker.discover|*" {
		t.Fatalf("host publish = %v", got)
	}

	// Custom and unrelated workers are untouched.
	if got := grantKeys(t, identityOf(t, dir, "host2"), "publish_allow", "target"); strings.Join(got, ",") != "request.*|*,worker.discover|*" {
		t.Fatalf("custom host ACL changed: %v", got)
	}
	if got := grantKeys(t, identityOf(t, dir, "niq"), "subscribe_allow", "source"); strings.Join(got, ",") != "worker.discover|*" {
		t.Fatalf("reason worker ACL changed: %v", got)
	}
}

// TestMigrateProviderSelectionMovesSnapshotToParams: a reason worker's runtime
// provider choice used to live in its state snapshot. The declaration is
// authoritative now, so the migration moves it into params and drops it from
// the snapshot, leaving one authority.
func TestMigrateProviderSelectionMovesSnapshotToParams(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "r1", "type": "reason", "params": map[string]any{"whoami": "x"}},
			map[string]any{"id": "r2", "type": "reason", "params": map[string]any{"provider": "declared", "model": "m0"}},
		},
	})
	write(t, filepath.Join(dir, "workers", "r1", "state.json"), map[string]any{
		"state": "running",
		"snapshot": map[string]any{
			"transcript": map[string]any{"messages": []any{}},
			"provider":   map[string]any{"name": "deepseek", "model": "m1"},
		},
	})
	write(t, filepath.Join(dir, "workers", "r2", "state.json"), map[string]any{
		"snapshot": map[string]any{"provider": map[string]any{"name": "old", "model": "m9"}},
	})

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "workers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Workers []map[string]any `json:"workers"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, w := range set.Workers {
		byID[w["id"].(string)] = w
	}
	p1 := byID["r1"]["params"].(map[string]any)
	if p1["provider"] != "deepseek" || p1["model"] != "m1" {
		t.Fatalf("r1 params = %v, want deepseek/m1", p1)
	}
	// A declared selection wins; the snapshot does not overwrite it.
	p2 := byID["r2"]["params"].(map[string]any)
	if p2["provider"] != "declared" || p2["model"] != "m0" {
		t.Fatalf("r2 params = %v, want the declaration untouched", p2)
	}

	// The moved snapshot no longer carries a provider; the rest is preserved.
	stateRaw, err := os.ReadFile(filepath.Join(dir, "workers", "r1", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(stateRaw, &state); err != nil {
		t.Fatal(err)
	}
	snap := state["snapshot"].(map[string]any)
	if _, ok := snap["provider"]; ok {
		t.Fatalf("snapshot still carries a provider: %v", snap)
	}
	if _, ok := snap["transcript"]; !ok {
		t.Fatalf("snapshot lost unrelated state: %v", snap)
	}
}

// TestMigrateApproverMovesStateToParams: the approval role is configuration, so
// a snapshot's approver moves into params.approver — renamed through the retired
// ids on the way, or the old `webui` would come straight back and address a
// worker that no longer exists. Pending requests keep their approver (renamed),
// because that is who holds the request.
func TestMigrateApproverMovesStateToParams(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "w1", "type": "workspace", "params": map[string]any{"mounts": []any{"/m"}}},
			map[string]any{"id": "w2", "type": "workspace", "params": map[string]any{"mounts": []any{"/m"}}},
			map[string]any{"id": "w3", "type": "workspace", "params": map[string]any{"mounts": []any{"/m"}, "approver": "auto-approver"}},
		},
	})
	write(t, filepath.Join(dir, "workers", "w1", "state.json"), map[string]any{
		"state": "running",
		"snapshot": map[string]any{
			"approver": "webui",
			"mode":     "readwrite",
			"pending_approvals": []any{
				map[string]any{"approval_id": "a1", "approver": "webui-hiw", "path": "/x"},
			},
		},
	})
	// A worker that already disabled the flow keeps that decision.
	write(t, filepath.Join(dir, "workers", "w2", "state.json"), map[string]any{
		"snapshot": map[string]any{"approver": ""},
	})
	// No approver in the snapshot at all: the declaration stands.
	write(t, filepath.Join(dir, "workers", "w3", "state.json"), map[string]any{
		"snapshot": map[string]any{"mode": "readonly"},
	})

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "workers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Workers []map[string]any `json:"workers"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	params := map[string]map[string]any{}
	for _, w := range set.Workers {
		params[w["id"].(string)], _ = w["params"].(map[string]any)
	}
	if got := params["w1"]["approver"]; got != "user" {
		t.Fatalf("w1 approver = %v, want user (renamed)", got)
	}
	if got, ok := params["w2"]["approver"]; !ok || got != "" {
		t.Fatalf("w2 approver = %v (present=%v), want an explicit empty value", got, ok)
	}
	if got := params["w3"]["approver"]; got != "auto-approver" {
		t.Fatalf("w3 approver = %v, want the declaration untouched", got)
	}

	read := func(id string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "workers", id, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var file map[string]any
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		snap, _ := file["snapshot"].(map[string]any)
		return snap
	}
	w1 := read("w1")
	if _, ok := w1["approver"]; ok {
		t.Fatalf("w1 snapshot still carries the approver: %v", w1)
	}
	if w1["mode"] != "readwrite" {
		t.Fatalf("w1 snapshot lost unrelated state: %v", w1)
	}
	pendings, _ := w1["pending_approvals"].([]any)
	if len(pendings) != 1 {
		t.Fatalf("w1 pendings = %v", w1["pending_approvals"])
	}
	if got := pendings[0].(map[string]any)["approver"]; got != "user" {
		t.Fatalf("w1 pending approver = %v, want user", got)
	}
}

// TestMigrateWorkspaceMountsMovesStateToParams: a workspace's runtime mount set
// used to ride the state snapshot. The declaration is its home now, so the
// migration replaces params.mounts with the snapshot's set and strips the
// field, leaving one authority.
func TestMigrateWorkspaceMountsMovesStateToParams(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "w1", "type": "workspace", "params": map[string]any{
				"mounts": []any{"/seed"}, "approver": "auto",
			}},
			map[string]any{"id": "w2", "type": "workspace"},
		},
	})
	write(t, filepath.Join(dir, "workers", "w1", "state.json"), map[string]any{
		"state": "running",
		"snapshot": map[string]any{
			"mounts":   []any{"/seed", "/added"},
			"mode":     "readonly",
			"approver": "user",
		},
	})
	write(t, filepath.Join(dir, "workers", "w2", "state.json"), map[string]any{
		"snapshot": map[string]any{"mounts": []any{"/only"}},
	})

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "workers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Workers []map[string]any `json:"workers"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, w := range set.Workers {
		byID[w["id"].(string)] = w
	}
	p1 := byID["w1"]["params"].(map[string]any)
	if mounts := p1["mounts"].([]any); len(mounts) != 2 || mounts[1] != "/added" {
		t.Fatalf("w1 mounts = %v, want the runtime set", p1["mounts"])
	}
	// The snapshot's approval role moved into the declaration too.
	if p1["approver"] != "user" {
		t.Fatalf("w1 params = %v, want the snapshot's approver moved in", p1)
	}
	p2 := byID["w2"]["params"].(map[string]any)
	if mounts := p2["mounts"].([]any); len(mounts) != 1 || mounts[0] != "/only" {
		t.Fatalf("w2 mounts = %v", p2["mounts"])
	}

	for _, id := range []string{"w1", "w2"} {
		stateRaw, err := os.ReadFile(filepath.Join(dir, "workers", id, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var state map[string]any
		if err := json.Unmarshal(stateRaw, &state); err != nil {
			t.Fatal(err)
		}
		snap := state["snapshot"].(map[string]any)
		if _, ok := snap["mounts"]; ok {
			t.Fatalf("%s snapshot still carries mounts", id)
		}
		if id == "w1" {
			if snap["mode"] != "readonly" {
				t.Fatalf("w1 snapshot lost unrelated state: %v", snap)
			}
			if _, ok := snap["approver"]; ok {
				t.Fatalf("w1 snapshot still carries the approver: %v", snap)
			}
		}
	}
}

// TestMigrateProgramsMovesStateToParams: a reason worker's mounted programs used
// to ride the state snapshot. The runtime set (applied + ledger) becomes
// params.programs, and the snapshot is stripped so there is one authority.
func TestMigrateProgramsMovesStateToParams(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "r1", "type": "reason", "params": map[string]any{
				"programs": []any{map[string]any{"name": "seed", "content_type": "instruction"}},
			}},
			map[string]any{"id": "r2", "type": "reason"},
		},
	})
	write(t, filepath.Join(dir, "workers", "r1", "state.json"), map[string]any{
		"state": "running",
		"snapshot": map[string]any{
			"transcript": map[string]any{"messages": []any{}},
			"program_state": map[string]any{
				"applied": []any{map[string]any{
					"name": "base", "content_type": "instruction", "locked": true,
					"entry_content": map[string]any{"form_type": "prompt", "content": "BASE RULE"},
				}},
				"delta": []any{
					map[string]any{"op": "attach", "program": map[string]any{
						"name": "extra", "content_type": "playbook", "tags": []any{"t1"},
					}},
					map[string]any{"op": "detach", "name": "base"},
				},
			},
		},
	})
	// A worker whose snapshot predates the ledger carries a bare list.
	write(t, filepath.Join(dir, "workers", "r2", "state.json"), map[string]any{
		"snapshot": map[string]any{
			"programs": []any{map[string]any{
				"name": "legacy", "content_type": "instruction",
				"entry_content": map[string]any{"content": "LEGACY RULE"},
			}},
		},
	})

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "workers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Workers []map[string]any `json:"workers"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, w := range set.Workers {
		byID[w["id"].(string)] = w
	}
	// r1: the runtime effective set (base attached then detached, extra attached)
	// replaces the config seed, and the entry keeps its lock flag.
	progs := byID["r1"]["params"].(map[string]any)["programs"].([]any)
	if len(progs) != 1 || progs[0].(map[string]any)["name"] != "extra" {
		t.Fatalf("r1 programs = %v, want [extra]", progs)
	}
	// r2: the legacy bare list is carried over verbatim as the set.
	legacy := byID["r2"]["params"].(map[string]any)["programs"].([]any)
	if len(legacy) != 1 || legacy[0].(map[string]any)["name"] != "legacy" {
		t.Fatalf("r2 programs = %v, want [legacy]", legacy)
	}

	for _, id := range []string{"r1", "r2"} {
		stateRaw, err := os.ReadFile(filepath.Join(dir, "workers", id, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var state map[string]any
		if err := json.Unmarshal(stateRaw, &state); err != nil {
			t.Fatal(err)
		}
		snap, _ := state["snapshot"].(map[string]any)
		if snap == nil {
			continue
		}
		if _, ok := snap["program_state"]; ok {
			t.Fatalf("%s snapshot still carries program_state", id)
		}
		if _, ok := snap["programs"]; ok {
			t.Fatalf("%s snapshot still carries programs", id)
		}
	}
}

// TestEnsureProjectSerializesConcurrentCallers pins the cross-process contract:
// the gateway proxy and the project's own process both migrate the same
// directory at startup. Interleaved read-modify-write of workers.json /
// identities.json used to surface as a transient read error (a 404 "project
// not found" from the proxy) and could drop an identity. Every caller must
// succeed and the files must be intact.
func TestEnsureProjectSerializesConcurrentCallers(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{
		"id": "race", "schema_version": 2, "created_at": "2026-01-01T00:00:00Z",
	})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		// Inline grants are the part that seeds identities.json; keeping them
		// makes the concurrent callers genuinely write the same files.
		"workers": []any{
			map[string]any{"id": "a", "type": "reason", "placement": "in-process",
				"publish": []any{map[string]any{"type": "*", "target": "*"}}},
			map[string]any{"id": "b", "type": "mcp", "placement": "in-process",
				"subscriptions": []any{map[string]any{"type": "worker.input", "source": "*"}}},
		},
	})

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- EnsureProject(dir)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent EnsureProject: %v", err)
		}
	}

	// The declarations survived, both workers got an identity, and the lock is
	// not left behind.
	active := readMap(t, filepath.Join(dir, "workers.json"))
	if got := len(active["workers"].([]any)); got != 2 {
		t.Fatalf("workers.json has %d workers, want 2", got)
	}
	for _, id := range []string{"a", "b"} {
		if identityOf(t, dir, id) == nil {
			t.Fatalf("identity for %q was lost", id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, migrateLockName)); !os.IsNotExist(err) {
		t.Fatalf("migration lock left behind (stat err = %v)", err)
	}
	requireCompatible(t, dir)
}

// TestEnsureProjectToleratesUnreadableState pins the robustness rule for
// derivative files: a reason worker's state.json may be mid-write by the running
// project when a read triggers migration. An unreadable snapshot is skipped and
// retried on a later run; it must never turn the project's own reads into a
// 404.
func TestEnsureProjectToleratesUnreadableState(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{
		"id": "state-race", "schema_version": 2, "created_at": "2026-01-01T00:00:00Z",
	})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "r1", "type": "reason", "placement": "in-process"},
		},
	})
	statePath := filepath.Join(dir, "workers", helper.DirName("r1"), "state.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0755); err != nil {
		t.Fatal(err)
	}
	// A truncated snapshot, as a reader could once observe.
	if err := os.WriteFile(statePath, []byte(`{"state":"running","snapshot":{"provider":`), 0644); err != nil {
		t.Fatal(err)
	}

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject must tolerate an unreadable state file: %v", err)
	}
	// The declaration was not half-migrated, and the bad state is still there for
	// a later run.
	active := readMap(t, filepath.Join(dir, "workers.json"))
	params, _ := active["workers"].([]any)[0].(map[string]any)["params"].(map[string]any)
	if params != nil {
		if _, ok := params["provider"]; ok {
			t.Fatalf("provider was written from an unreadable snapshot: %v", params)
		}
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file was removed instead of left for a later run: %v", err)
	}
	// The marker must not advance while a step was skipped: the next startup
	// has to retry the state move.
	if _, err := os.Stat(compatibilityPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("compatibility marker written despite skipped state (stat err = %v)", err)
	}

	// Once the state file is readable, the next startup retries and advances.
	if err := os.WriteFile(statePath, []byte(`{"state":"running","snapshot":{"provider":{"name":"deepseek","model":"m1"}}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject after state repaired: %v", err)
	}
	requireCompatible(t, dir)
	active = readMap(t, filepath.Join(dir, "workers.json"))
	params, _ = active["workers"].([]any)[0].(map[string]any)["params"].(map[string]any)
	if params["provider"] != "deepseek" || params["model"] != "m1" {
		t.Fatalf("params after retry = %+v, want deepseek/m1", params)
	}
}

// TestEnsureProjectMarkerSkipsWork pins the hot-path contract: a directory
// already at the current compatibility version is left completely alone — even
// a broken project.json is not read — while an older marker triggers the
// migration again.
func TestEnsureProjectMarkerSkipsWork(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers":        []any{map[string]any{"id": "w1", "type": "niw"}},
	})
	write(t, compatibilityPath(dir), "0\n")

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject from older marker: %v", err)
	}
	requireCompatible(t, dir)
	workers := readMap(t, filepath.Join(dir, "workers.json"))["workers"].([]any)
	if got := workers[0].(map[string]any)["type"]; got != "niq" {
		t.Fatalf("type = %v, want the migration to have run from an older marker", got)
	}

	// Current marker: no project file is opened at all.
	if err := os.WriteFile(filepath.Join(dir, "project.json"), []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject on current marker touched project files: %v", err)
	}
}

// TestEnsureProjectsMigratesEachDirectory pins the gateway startup scan: every
// project directory under the root is ensured, non-directories are ignored,
// and one broken project is reported without stopping the others.
func TestEnsureProjectsMigratesEachDirectory(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"a", "b"} {
		dir := filepath.Join(root, id)
		write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": id})
		write(t, filepath.Join(dir, "workers.json"), map[string]any{
			"schema_version": 2,
			"workers":        []any{map[string]any{"id": "w1", "type": "niw"}},
		})
	}
	bad := filepath.Join(root, "broken")
	write(t, filepath.Join(bad, "project.json"), map[string]any{"id": "broken"})
	if err := os.WriteFile(filepath.Join(bad, "project.json"), []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "stray-file"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := EnsureProjects(root); err == nil {
		t.Fatal("EnsureProjects should report the broken project")
	}
	for _, id := range []string{"a", "b"} {
		dir := filepath.Join(root, id)
		requireCompatible(t, dir)
		workers := readMap(t, filepath.Join(dir, "workers.json"))["workers"].([]any)
		if got := workers[0].(map[string]any)["type"]; got != "niq" {
			t.Fatalf("%s type = %v, want niq", id, got)
		}
	}
}

// TestEnsureTemplatesMarkerSkipsWork: a templates directory at the current
// marker is not read at all; an older marker is migrated and updated.
func TestEnsureTemplatesMarkerSkipsWork(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy", "template.json")
	write(t, legacy, map[string]any{
		"schema_version": 2,
		"workers":        []any{map[string]any{"id": "w1", "type": "mcp", "params": map[string]any{"expose": true}}},
	})
	write(t, compatibilityPath(dir), "0\n")
	if err := EnsureTemplates(dir); err != nil {
		t.Fatalf("EnsureTemplates from older marker: %v", err)
	}
	requireCompatible(t, dir)
	params := readMap(t, legacy)["workers"].([]any)[0].(map[string]any)["params"].(map[string]any)
	if _, ok := params["expose"]; ok {
		t.Fatalf("expose survived migration: %v", params)
	}

	if err := os.WriteFile(legacy, []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureTemplates(dir); err != nil {
		t.Fatalf("EnsureTemplates on current marker touched template files: %v", err)
	}
}

// TestMigrateCodingWorkers: the retired coding type becomes reason, the
// legacy single params.workspace folds into the ordered params.workspaces
// list, the retired cwd / workspace_cwds fields are dropped (mounts/cwd belong
// to the workspace workers), and allow_label_update is carried over true.
func TestMigrateCodingWorkers(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "c1", "type": "coding", "params": map[string]any{
				"workspace": "ws-a", "cwd": "/a", "provider": "openai",
			}},
			map[string]any{"id": "c2", "type": "coding", "params": map[string]any{
				"workspace": "ws-b", "workspaces": []any{"ws-b", "ws-c"},
				"workspace_cwds": map[string]any{"ws-b": "/b"}, "cwd": "/b",
			}},
			map[string]any{"id": "c3", "type": "coding", "params": map[string]any{
				"workspaces": []any{"ws-x"},
			}},
			map[string]any{"id": "c4", "type": "coding"},
			map[string]any{"id": "r1", "type": "reason", "params": map[string]any{
				"cwd": "/keep", "whoami": "x",
			}},
		},
	})
	write(t, filepath.Join(dir, "workers.archived.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "old-c", "type": "coding", "params": map[string]any{
				"workspace": "ws-old",
			}},
		},
	})
	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	workersByID := func(path string) map[string]map[string]any {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var set struct {
			Workers []map[string]any `json:"workers"`
		}
		if err := json.Unmarshal(raw, &set); err != nil {
			t.Fatal(err)
		}
		out := map[string]map[string]any{}
		for _, w := range set.Workers {
			out[w["id"].(string)] = w
		}
		return out
	}
	active := workersByID(filepath.Join(dir, "workers.json"))
	for _, id := range []string{"c1", "c2", "c3", "c4"} {
		if got := active[id]["type"]; got != "reason" {
			t.Fatalf("%s type = %v, want reason", id, got)
		}
	}
	params := map[string]map[string]any{}
	for id, w := range active {
		params[id], _ = w["params"].(map[string]any)
	}
	c1 := params["c1"]
	if ws, _ := c1["workspaces"].([]any); len(ws) != 1 || ws[0] != "ws-a" {
		t.Fatalf("c1 workspaces = %#v, want [ws-a]", c1["workspaces"])
	}
	for _, retired := range []string{"workspace", "cwd", "workspace_cwds"} {
		if _, ok := c1[retired]; ok {
			t.Fatalf("c1 still carries %q: %#v", retired, c1)
		}
	}
	if c1["provider"] != "openai" {
		t.Fatalf("c1 lost unrelated params: %#v", c1)
	}
	if c1["allow_label_update"] != true {
		t.Fatalf("c1 allow_label_update = %v, want true", c1["allow_label_update"])
	}
	c2 := params["c2"]
	if ws, _ := c2["workspaces"].([]any); len(ws) != 2 || ws[0] != "ws-b" || ws[1] != "ws-c" {
		t.Fatalf("c2 workspaces = %#v, want [ws-b ws-c]", c2["workspaces"])
	}
	for _, retired := range []string{"workspace", "cwd", "workspace_cwds"} {
		if _, ok := c2[retired]; ok {
			t.Fatalf("c2 still carries %q: %#v", retired, c2)
		}
	}
	if c2["allow_label_update"] != true {
		t.Fatalf("c2 allow_label_update = %v, want true", c2["allow_label_update"])
	}
	c3 := params["c3"]
	if ws, _ := c3["workspaces"].([]any); len(ws) != 1 || ws[0] != "ws-x" {
		t.Fatalf("c3 workspaces = %#v, want [ws-x]", c3["workspaces"])
	}
	if c3["allow_label_update"] != true || len(c3) != 2 {
		t.Fatalf("c3 params = %#v, want workspaces + allow_label_update", c3)
	}
	if c4 := params["c4"]; c4["allow_label_update"] != true {
		t.Fatalf("c4 params = %#v, want allow_label_update true", c4)
	}
	r1 := params["r1"]
	if r1["cwd"] != "/keep" || r1["whoami"] != "x" || len(r1) != 2 {
		t.Fatalf("reason worker must stay untouched: %#v", r1)
	}

	archived := workersByID(filepath.Join(dir, "workers.archived.json"))
	oldC := archived["old-c"]
	if oldC["type"] != "reason" {
		t.Fatalf("archived type = %v, want reason", oldC["type"])
	}
	oldParams, _ := oldC["params"].(map[string]any)
	if ws, _ := oldParams["workspaces"].([]any); len(ws) != 1 || ws[0] != "ws-old" {
		t.Fatalf("archived workspaces = %#v, want [ws-old]", oldParams["workspaces"])
	}
	if oldParams["allow_label_update"] != true {
		t.Fatalf("archived allow_label_update = %v, want true", oldParams["allow_label_update"])
	}
}

// TestMigrateCodingWorkersTemplate verifies template.json declarations get
// the same coding → reason rewrite as project workers.
func TestMigrateCodingWorkersTemplate(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "t1", "template.json")
	write(t, tmplPath, map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "c1", "type": "coding", "params": map[string]any{
				"workspaces": []any{"ws-a"},
			}},
			map[string]any{"id": "r1", "type": "reason"},
		},
	})
	if err := EnsureTemplates(dir); err != nil {
		t.Fatalf("EnsureTemplates: %v", err)
	}
	tmpl := readMap(t, tmplPath)
	workers := tmpl["workers"].([]any)
	c1 := workers[0].(map[string]any)
	if c1["type"] != "reason" {
		t.Fatalf("template coding type = %v, want reason", c1["type"])
	}
	params, _ := c1["params"].(map[string]any)
	if params["allow_label_update"] != true {
		t.Fatalf("template allow_label_update = %v, want true", params["allow_label_update"])
	}
	if ws, _ := params["workspaces"].([]any); len(ws) != 1 || ws[0] != "ws-a" {
		t.Fatalf("template workspaces = %#v, want [ws-a]", params["workspaces"])
	}
	r1 := workers[1].(map[string]any)
	if r1["type"] != "reason" || r1["params"] != nil {
		t.Fatalf("template reason worker changed: %#v", r1)
	}
}

// TestEnsureProjectStripsDirectBuiltinDeclarations verifies the migration to
// the assembly-injected builtins: active and archived declarations of
// host/directory/history/timer/program disappear, custom builtin identities
// are retired while fixed ids survive for code-owned ACL refresh, and state
// directories (armed timers) are deliberately kept.
func TestEnsureProjectStripsDirectBuiltinDeclarations(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "project.json"), map[string]any{"schema_version": 2, "id": "p"})
	write(t, filepath.Join(dir, "workers.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "r1", "type": "reason"},
			map[string]any{"id": "host", "type": "host"},
			map[string]any{"id": "timer2", "type": "timer"},
			map[string]any{"id": "ws", "type": "workspace"},
		},
	})
	write(t, filepath.Join(dir, "workers.archived.json"), map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "dir2", "type": "directory"},
			map[string]any{"id": "old-reason", "type": "reason"},
		},
	})
	write(t, filepath.Join(dir, "identities.json"), map[string]any{
		"schema_version": 1,
		"identities": []any{
			map[string]any{"worker_id": "host", "type": "host", "publish_allow": []any{map[string]any{"type": "request.*", "target": "*"}}},
			map[string]any{"worker_id": "timer2", "type": "timer",
				"publish_allow": []any{map[string]any{"type": "request.*", "target": "*"}}},
			map[string]any{"worker_id": "dir2", "type": "directory",
				"publish_allow": []any{map[string]any{"type": "request.*", "target": "*"}}},
			map[string]any{"worker_id": "r1", "type": "reason"},
		},
	})
	statePath := filepath.Join(dir, "workers", "timer", "state.json")
	write(t, statePath, map[string]any{"snapshot": map[string]any{"timer": "armed"}})

	if err := EnsureProject(dir); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	ids := func(path string) []string {
		t.Helper()
		m := readMap(t, path)
		var out []string
		for _, raw := range m["workers"].([]any) {
			out = append(out, raw.(map[string]any)["id"].(string))
		}
		return out
	}
	if got := strings.Join(ids(filepath.Join(dir, "workers.json")), ","); got != "r1,ws" {
		t.Fatalf("active workers = %q, want r1,ws (direct builtins stripped)", got)
	}
	if got := strings.Join(ids(filepath.Join(dir, "workers.archived.json")), ","); got != "old-reason" {
		t.Fatalf("archived workers = %q, want old-reason only", got)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("timer state removed by declaration cleanup: %v", err)
	}
	if identityOf(t, dir, "timer2") != nil || identityOf(t, dir, "dir2") != nil {
		t.Fatal("custom direct-builtin identities survived migration")
	}
	if identityOf(t, dir, "host") == nil || identityOf(t, dir, "r1") == nil {
		t.Fatal("fixed builtin or declarative identity was removed")
	}
	requireCompatible(t, dir)

	// Idempotent second pass with the marker removed.
	first, _ := os.ReadFile(filepath.Join(dir, "workers.json"))
	dropCompatibility(t, dir)
	if err := EnsureProject(dir); err != nil {
		t.Fatalf("second EnsureProject: %v", err)
	}
	second, _ := os.ReadFile(filepath.Join(dir, "workers.json"))
	if string(first) != string(second) {
		t.Fatal("direct-builtin migration is not idempotent")
	}
}

// TestEnsureTemplatesStripsDirectBuiltins verifies upgraded on-disk templates
// stop seeding infrastructure declarations into new projects, for both schema-2
// and legacy template bodies.
func TestEnsureTemplatesStripsDirectBuiltins(t *testing.T) {
	dir := t.TempDir()
	schema2 := filepath.Join(dir, "a", "template.json")
	write(t, schema2, map[string]any{
		"schema_version": 2,
		"workers": []any{
			map[string]any{"id": "r1", "type": "reason"},
			map[string]any{"id": "timer", "type": "timer"},
			map[string]any{"id": "program", "type": "program"},
			map[string]any{"id": "ws", "type": "workspace"},
		},
	})
	legacy := filepath.Join(dir, "b", "template.json")
	write(t, legacy, map[string]any{
		"workers": []any{
			map[string]any{"id": "r1", "type": "reason"},
			map[string]any{"id": "host", "type": "host"},
		},
	})
	if err := EnsureTemplates(dir); err != nil {
		t.Fatalf("EnsureTemplates: %v", err)
	}
	idsOf := func(path string) string {
		t.Helper()
		m := readMap(t, path)
		var ids []string
		for _, raw := range m["workers"].([]any) {
			ids = append(ids, raw.(map[string]any)["id"].(string))
		}
		return strings.Join(ids, ",")
	}
	if got := idsOf(schema2); got != "r1,ws" {
		t.Fatalf("schema-2 template workers = %q, want r1,ws", got)
	}
	if got := idsOf(legacy); got != "r1" {
		t.Fatalf("legacy template workers = %q, want r1", got)
	}
	if _, err := os.Stat(compatibilityPath(dir)); err != nil {
		t.Fatalf("templates marker missing: %v", err)
	}
}
