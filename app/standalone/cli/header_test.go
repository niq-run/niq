package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/standalone/store"
)

// TestControlHeaderShowsBasicInfo pins that the running control-plane header —
// which both bare `niq` and `niq status` lead with — carries the gateway state
// and the commands that act on it.
func TestControlHeaderShowsBasicInfo(t *testing.T) {
	t.Setenv(store.Env, t.TempDir())
	st := &shellState{PID: 4242, Bound: "127.0.0.1:9527", Started: "2024-01-02T03:04:05Z"}

	h := controlHeader(st)
	for _, want := range []string{"gateway", "running", "pid 4242", "webui", "stop", "restart"} {
		if !strings.Contains(h, want) {
			t.Fatalf("control header missing %q:\n%s", want, h)
		}
	}
}

// TestControlStoppedShowsHowToStart pins that a stopped gateway's status report
// starts nothing itself but names every way to start it.
func TestControlStoppedShowsHowToStart(t *testing.T) {
	t.Setenv(store.Env, t.TempDir())

	f, err := os.CreateTemp(t.TempDir(), "status")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()

	if err := printStatus(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"stopped", "niq", "interactive terminal shell", "niq w", "browser UI",
		"niq start", "gateway in the background", "niq -f", "gateway in this terminal",
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("stopped status missing %q:\n%s", want, out)
		}
	}
}
