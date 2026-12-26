package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestOnboardingStatePersists verifies the two flags round-trip through the
// common config root and that "show" means neither is set.
func TestOnboardingStatePersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NIQ_HOME", dir)

	if got := loadOnboarding(); got.Show() != true {
		t.Fatalf("fresh state = %+v, want the guide shown", got)
	}
	if err := saveOnboarding(OnboardingState{Done: true}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got := loadOnboarding()
	if !got.Done || got.Skipped || got.Show() {
		t.Fatalf("after done = %+v, want done and hidden", got)
	}
	path := filepath.Join(dir, "common", "webui", "onboarding.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var back OnboardingState
	if err := json.Unmarshal(raw, &back); err != nil || !back.Done {
		t.Fatalf("file = %s, err %v", raw, err)
	}
}
