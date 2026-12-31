package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestStore(t *testing.T) (*Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	clientPath := filepath.Join(dir, "client.json")
	workerPath := filepath.Join(dir, "worker.json")
	st, err := Open(clientPath, workerPath)
	if err != nil {
		t.Fatal(err)
	}
	return st, clientPath, workerPath
}

func TestClientStoreMergesBasicAndTokensByKind(t *testing.T) {
	st, clientPath, _ := openTestStore(t)
	if err := st.SetBasic("alice", "s3cret"); err != nil {
		t.Fatal(err)
	}
	plain, err := st.IssueToken("ci")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "niq_") {
		t.Fatalf("token = %q, want niq_ prefix", plain)
	}

	b, err := os.ReadFile(clientPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, `"kind": "basic"`) || !strings.Contains(text, `"kind": "token"`) {
		t.Fatalf("client.json missing kinds: %s", text)
	}
	if strings.Contains(text, plain) {
		t.Fatal("client.json stored the plaintext token")
	}

	user, pass, ok, err := st.Basic()
	if err != nil || !ok || user != "alice" || pass != "s3cret" {
		t.Fatalf("Basic() = (%q,%q,%v,%v)", user, pass, ok, err)
	}
	if name, ok := st.VerifyToken(plain); !ok || name != "ci" {
		t.Fatalf("VerifyToken() = (%q,%v), want (ci,true)", name, ok)
	}

	rotated, err := st.IssueToken("ci")
	if err != nil {
		t.Fatal(err)
	}
	if rotated == plain {
		t.Fatal("rotation reused the same secret")
	}
	if _, ok := st.VerifyToken(plain); ok {
		t.Fatal("old token still verifies after rotation")
	}
	if _, ok := st.VerifyToken(rotated); !ok {
		t.Fatal("rotated token does not verify")
	}
	if ok, err := st.RevokeToken("ci"); err != nil || !ok {
		t.Fatalf("RevokeToken = (%v,%v), want (true,nil)", ok, err)
	}
	if _, ok := st.VerifyToken(rotated); ok {
		t.Fatal("revoked token still verifies")
	}
}

func TestWorkerCredentialsAreProjectScopedAndRevocable(t *testing.T) {
	st, _, workerPath := openTestStore(t)
	issued, err := st.IssueWorker("p-a", "w1", time.Hour, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if issued.Secret == "" || !strings.HasPrefix(issued.Secret, "niqw_") {
		t.Fatalf("secret = %q", issued.Secret)
	}
	b, err := os.ReadFile(workerPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), issued.Secret) {
		t.Fatal("worker.json stored the plaintext secret")
	}
	if _, ok := st.VerifyWorker("p-a", issued.Secret); !ok {
		t.Fatal("issued credential did not verify for its project")
	}
	if _, ok := st.VerifyWorker("p-b", issued.Secret); ok {
		t.Fatal("credential verified for a different project")
	}

	// Reopen from disk: the digest and project binding persist.
	reopened, err := Open(filepath.Join(filepath.Dir(workerPath), "client.json"), workerPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.VerifyWorker("p-a", issued.Secret); !ok {
		t.Fatal("persisted credential did not verify after reopen")
	}

	revoked, err := reopened.RevokeWorker("p-a", "w1")
	if err != nil || len(revoked) != 1 || revoked[0] != issued.ID {
		t.Fatalf("RevokeWorker = (%v,%v), want [%s]", revoked, err, issued.ID)
	}
	if _, ok := reopened.VerifyWorker("p-a", issued.Secret); ok {
		t.Fatal("revoked credential still verifies")
	}
}

func TestEphemeralWorkerCredentialIsMemoryOnly(t *testing.T) {
	st, _, workerPath := openTestStore(t)
	issued, err := st.IssueWorker("p-a", "eph", 0, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(workerPath); !os.IsNotExist(err) {
		t.Fatalf("ephemeral issue wrote worker.json (stat err=%v)", err)
	}
	if _, ok := st.VerifyWorker("p-a", issued.Secret); !ok {
		t.Fatal("ephemeral credential did not verify")
	}
	if ok, err := st.RevokeWorkerCredential("p-a", issued.ID); err != nil || !ok {
		t.Fatalf("revoke ephemeral = (%v,%v)", ok, err)
	}
	if _, ok := st.VerifyWorker("p-a", issued.Secret); ok {
		t.Fatal("revoked ephemeral credential still verifies")
	}
}
