package credentials

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPutGetListDelete(t *testing.T) {
	v := New(t.TempDir())

	if err := v.Put("deepseek-main", "sk-123"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := v.Get("deepseek-main")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "sk-123" {
		t.Errorf("Get = %q", got)
	}
	if !v.Has("deepseek-main") {
		t.Error("Has = false")
	}

	info, err := os.Stat(filepath.Join(v.Dir(), "deepseek-main"))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 0600", mode)
	}

	list, err := v.List()
	if err != nil || len(list) != 1 || list[0].Name != "deepseek-main" {
		t.Fatalf("List = %+v, %v", list, err)
	}

	if err := v.Delete("deepseek-main"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := v.Get("deepseek-main"); err != ErrNotFound {
		t.Fatalf("Get after delete = %v, want ErrNotFound", err)
	}
}

func TestValidateNameRejectsTraversal(t *testing.T) {
	for _, name := range []string{"", "..", "a/../b", "/abs", "a/", "a//b", "a b"} {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q) = nil, want error", name)
		}
	}
	for _, name := range []string{"a", "a.b", "group/main", "a_b-c"} {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v", name, err)
		}
	}
}

func TestResolveSchemes(t *testing.T) {
	t.Setenv("SECRET_TEST_ENV", "from-env")
	dir := t.TempDir()
	file := filepath.Join(dir, "tok")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := New(filepath.Join(dir, "store"))
	if err := v.Put("mine", "from-vault"); err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"vault://mine":                    "from-vault",
		"env://SECRET_TEST_ENV":           "from-env",
		"file:////" + file:                "from-file",
		"Bearer ${vault://mine}":          "Bearer from-vault",
		"Bearer ${env://SECRET_TEST_ENV}": "Bearer from-env",
		"${file:////" + file + "}":        "from-file",
		"literal-token":                   "literal-token",
		"${NOT_A_REF}":                    "${NOT_A_REF}",
		"pa$$word":                        "pa$$word",
		"price $1":                        "price $1",
	}
	for in, want := range cases {
		if got := v.Resolve(in); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", in, got, want)
		}
	}

	// A resolved token is never re-scanned.
	if err := v.Put("dollar", "sk-a$b${env://SECRET_TEST_ENV}"); err != nil {
		t.Fatal(err)
	}
	if got := v.Resolve("vault://dollar"); got != "sk-a$b${env://SECRET_TEST_ENV}" {
		t.Errorf("resolved token was re-expanded: %q", got)
	}

	// A missing entry resolves to the reference itself.
	if got := v.Resolve("vault://missing"); got != "vault://missing" {
		t.Errorf("Resolve(missing) = %q", got)
	}
}

func TestCheck(t *testing.T) {
	t.Setenv("SECRET_TEST_ENV", "x")
	dir := t.TempDir()
	file := filepath.Join(dir, "tok")
	if err := os.WriteFile(file, []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := New(filepath.Join(dir, "store"))
	if err := v.Put("present", "v"); err != nil {
		t.Fatal(err)
	}

	ok := []string{
		"literal",
		"vault://present",
		"file:////" + file,
		"env://SECRET_TEST_ENV",
		"env://NOT_SET_ANYWHERE",
		"Bearer ${vault://present}",
		"${env://SECRET_TEST_ENV}",
	}
	for _, value := range ok {
		if err := v.Check(value); err != nil {
			t.Errorf("Check(%q) = %v, want nil", value, err)
		}
	}
	bad := []string{
		"vault://missing",
		"file:////" + filepath.Join(dir, "nope"),
		"Bearer ${vault://missing}",
	}
	for _, value := range bad {
		if err := v.Check(value); err == nil {
			t.Errorf("Check(%q) = nil, want an error", value)
		}
	}

	// A host with no vault reports the reference instead of passing it.
	if err := (Fallback{}).Check("vault://missing"); err == nil || !strings.Contains(err.Error(), "no credential store") {
		t.Errorf("Fallback.Check = %v", err)
	}
	if err := (Fallback{}).Check("env://SECRET_TEST_ENV"); err != nil {
		t.Errorf("Fallback.Check(env) = %v", err)
	}
}
