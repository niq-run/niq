package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/client/gateways"
	"github.com/niq-run/niq/app/standalone/gateway"
)

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old; r.Close() }()
	callErr := fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), callErr
}

func gatewayHome(t *testing.T) {
	t.Helper()
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
}

func TestGatewayCLIAddUseAndListHidesSecrets(t *testing.T) {
	gatewayHome(t)
	if err := runGateway([]string{"add", "work", "--url", "https://gw.example:9527", "--token", "niq_secret", "--use"}); err != nil {
		t.Fatal(err)
	}
	f, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if f.Active != "work" || len(f.Entries) != 1 || f.Entries[0].Auth.Token != "niq_secret" {
		t.Fatalf("stored = %+v", f)
	}

	out, err := captureStdout(t, func() error { return runGateway([]string{"list"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "work") || !strings.Contains(out, "token") {
		t.Fatalf("list = %q, want id and auth method", out)
	}
	if strings.Contains(out, "niq_secret") {
		t.Fatalf("list leaked the token: %q", out)
	}
}

func TestGatewayCLIExportImport(t *testing.T) {
	gatewayHome(t)
	if err := runGateway([]string{"add", "home", "--url", "http://127.0.0.1:9527", "--auth", "alice:s3cret"}); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error { return runGateway([]string{"export", "home"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"pass": "s3cret"`) {
		t.Fatalf("export = %q, want plaintext basic-auth credentials", out)
	}

	// A fresh machine imports the exported block from stdin.
	t.Setenv("NIQ_HOME", t.TempDir())
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = r
	defer func() { os.Stdin = old; r.Close() }()
	if _, err := w.WriteString(out); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := runGateway([]string{"import", "-"}); err != nil {
		t.Fatal(err)
	}
	f, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Entries) != 1 || f.Entries[0].Auth.Pass != "s3cret" || f.Active != "home" {
		t.Fatalf("imported = %+v", f)
	}
	if err := runGateway([]string{"import", "-"}); err == nil {
		t.Fatal("duplicate import accepted")
	}
}

func TestGatewayCLIValidation(t *testing.T) {
	gatewayHome(t)
	if err := runGateway([]string{"add", "bad id"}); err == nil {
		t.Fatal("accepted an invalid id")
	}
	if err := runGateway([]string{"add", "x", "--token", "t", "--auth", "u:p"}); err == nil {
		t.Fatal("accepted both token and basic auth")
	}
	if err := runGateway([]string{"use", "missing"}); err == nil {
		t.Fatal("accepted an unknown id")
	}
}

func TestGatewayClientForUIActiveRemote(t *testing.T) {
	gatewayHome(t)
	f, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(gateways.Entry{ID: "work", URL: "https://gw.example:9527", Auth: gateways.Auth{User: "alice", Pass: "s3cret", Token: "niq_t"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.Use("work"); err != nil {
		t.Fatal(err)
	}
	cl, err := gatewayClientForUI()
	if err != nil {
		t.Fatal(err)
	}
	if cl.BaseURL != "https://gw.example:9527" || cl.Token != "niq_t" || cl.User != "alice" || cl.Pass != "s3cret" {
		t.Fatalf("client = %+v", cl)
	}
}

func TestSwitchGatewayPersistsActive(t *testing.T) {
	gatewayHome(t)
	f, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Add(gateways.Entry{ID: "a", URL: "https://a.example"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Add(gateways.Entry{ID: "b", URL: "https://b.example", Auth: gateways.Auth{Token: "niq_b"}}); err != nil {
		t.Fatal(err)
	}
	cl, err := switchGateway("b")
	if err != nil {
		t.Fatal(err)
	}
	if cl.BaseURL != "https://b.example" || cl.Token != "niq_b" {
		t.Fatalf("client = %+v", cl)
	}
	fresh, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Active != "b" {
		t.Fatalf("active = %q, want b", fresh.Active)
	}
	if _, err := switchGateway("missing"); err == nil {
		t.Fatal("unknown gateway accepted")
	}
}

func TestWriteRemoteGatewayConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("NIQ_HOME", home)
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
	t.Setenv("NIQ_AUTH_CONFIG", "")
	common := filepath.Join(home, "gateway", "auth")
	if err := os.MkdirAll(common, 0o755); err != nil {
		t.Fatal(err)
	}
	clientPath := filepath.Join(common, "client.json")
	t.Setenv("NIQ_CLIENT_CREDENTIALS_CONFIG", clientPath)
	out := filepath.Join(t.TempDir(), "niq-gateway.json")
	out2 := filepath.Join(t.TempDir(), "niq-gateway-2.json")
	path, err := writeRemoteGatewayConfig(out, "remote", "127.0.0.1:9527")
	if err != nil || path != out {
		t.Fatalf("generate: %q %v", path, err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, `"token": "niq_`) || !strings.Contains(text, ":9527") {
		t.Fatalf("generated config = %s", text)
	}
	// The export's token is a real, verifiable credential in the token store.
	tokens, err := gateway.LoadTokenStore(clientPath)
	if err != nil {
		t.Fatal(err)
	}
	exported := gateways.File{}
	if err := json.Unmarshal(b, &exported); err != nil {
		t.Fatal(err)
	}
	// The entry id names the gateway host, not the client token.
	if exported.Active != localGatewayID() || exported.Entries[0].ID != localGatewayID() {
		t.Fatalf("entry id/active = %q/%q, want host %q", exported.Entries[0].ID, exported.Active, localGatewayID())
	}
	plain := exported.Entries[0].Auth.Token
	if _, ok := tokens.Verify(plain); !ok {
		t.Fatal("the exported token does not verify against the token store")
	}
	// Generating again under the same name rotates the token: the new export
	// works, the old one stops.
	if _, err := writeRemoteGatewayConfig(out2, "remote", "127.0.0.1:9527"); err != nil {
		t.Fatal(err)
	}
	b2, err := os.ReadFile(out2)
	if err != nil {
		t.Fatal(err)
	}
	exported2 := gateways.File{}
	if err := json.Unmarshal(b2, &exported2); err != nil {
		t.Fatal(err)
	}
	plain2 := exported2.Entries[0].Auth.Token
	if plain2 == plain {
		t.Fatal("second generation reused the same token")
	}
	if _, ok := tokens.Verify(plain2); !ok {
		t.Fatal("rotated token does not verify")
	}
	if _, ok := tokens.Verify(plain); ok {
		t.Fatal("old token still verifies after rotation")
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}

}

func TestGatewayIDForHost(t *testing.T) {
	for _, tc := range []struct{ host, want string }{
		{"devbox", "devbox"},
		{"Pins-MacBook-Pro.local", "Pins-MacBook-Pro"},
		{"devbox.LOCAL", "devbox"},
		{"dev.local.example", "dev.local.example"},
		{"dev box", "dev_box"},
		{"a/b", "a_b"},
		{".local", "remote"},
		{"", "remote"},
	} {
		if got := gatewayIDForHost(tc.host); got != tc.want {
			t.Errorf("gatewayIDForHost(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestClientCredentialHelpers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("NIQ_HOME", home)
	clientPath := filepath.Join(home, "gateway", "auth", "client.json")
	t.Setenv("NIQ_CLIENT_CREDENTIALS_CONFIG", clientPath)
	tokens, err := gateway.LoadTokenStore(clientPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"laptop", "phone"} {
		if _, err := tokens.New(name); err != nil {
			t.Fatal(err)
		}
	}
	creds, err := clientCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 2 || creds[0].Name != "laptop" || creds[1].Name != "phone" {
		t.Fatalf("credentials = %+v", creds)
	}
	if err := revokeClientCredential("laptop"); err != nil {
		t.Fatal(err)
	}
	if err := revokeClientCredential("laptop"); err == nil {
		t.Fatal("revoking a missing credential succeeded")
	}
	creds, err = clientCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 1 || creds[0].Name != "phone" {
		t.Fatalf("after revoke: %+v", creds)
	}
}
