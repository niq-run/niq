package gateway

// First-run guide state: whether the onboarding was completed or skipped. It is
// a user-level fact (one file under the WebUI state root at
// <root>/common/webui/onboarding.json), not a project one, so the control plane
// owns it and every shell reads the same answer.
//
// The WebUI shows the guide only while both flags are false. "Done" and
// "skipped" are kept apart on purpose: a later "show me the guide again" can
// clear one without pretending the other never happened.

import (
	"encoding/json"
	"io"
	stdhttp "net/http"
	"os"
	"path/filepath"

	"github.com/niq-run/niq/app/standalone/store"
)

// OnboardingState is the persisted shape and the JSON the API speaks.
type OnboardingState struct {
	// Done means the guide ran through to its last step.
	Done bool `json:"done"`
	// Skipped means the user dismissed it. Both false = show it.
	Skipped bool `json:"skipped"`
}

// Show reports whether a shell should still present the guide.
func (s OnboardingState) Show() bool { return !s.Done && !s.Skipped }

func loadOnboarding() OnboardingState {
	raw, err := os.ReadFile(store.OnboardingPath())
	if err != nil {
		return OnboardingState{}
	}
	var st OnboardingState
	if err := json.Unmarshal(raw, &st); err != nil {
		// A corrupt file must not wedge every launch: treat it as "not seen".
		return OnboardingState{}
	}
	return st
}

func saveOnboarding(st OnboardingState) error {
	path := store.OnboardingPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	// Write-then-rename: a crash mid-write leaves the previous state, never a
	// truncated file.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Gateway) handleGetOnboarding(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(loadOnboarding())
}

// handleUpdateOnboarding replaces the two flags. The WebUI sends the state it
// wants (done on finish, skipped on dismiss), so a field left out is false.
func (c *Gateway) handleUpdateOnboarding(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		stdhttp.Error(w, err.Error(), 400)
		return
	}
	var st OnboardingState
	if err := json.Unmarshal(body, &st); err != nil {
		stdhttp.Error(w, "bad onboarding state: "+err.Error(), 400)
		return
	}
	if err := saveOnboarding(st); err != nil {
		stdhttp.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}
