package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// legacyMove is one old home-level file and where it now lives.
type legacyMove struct {
	old, new string
	mode     os.FileMode
}

// EnsureHomeLayout moves the pre-gateway/ layout into the current one:
//
//	common/auth.json       -> gateway/inbound/auth.json
//	common/tokens.json     -> gateway/inbound/tokens.json
//	common/config.json     -> gateway/inbound/config.json
//	shell.json             -> gateway/inbound/runtime.json
//	common/gateways.json   -> gateway/outbound/gateways.json
//	common/acp.json        -> gateway/outbound/acp.json
//	common/onboarding.json -> common/webui/onboarding.json
//	niq.log                -> logs/niq.log
//	update-check.json      -> cache/update-check.json
//
// It is a one-time move at startup: an existing destination always wins and
// the old file is left alone, so running two versions side by side never loses
// credentials. Missing old files are a no-op; once moved, the steady state is
// a pair of stat calls per legacy name (or none at all on a fresh install).
//
// It deliberately does not touch the standalone worker layouts: those live
// under their own program directory, not in this package's home layout.
func EnsureHomeLayout() error {
	root := Root()
	common := filepath.Join(root, "common")
	moves := []legacyMove{
		{old: filepath.Join(common, "auth.json"), new: filepath.Join(root, "gateway", "inbound", "auth.json"), mode: 0o600},
		{old: filepath.Join(common, "tokens.json"), new: filepath.Join(root, "gateway", "inbound", "tokens.json"), mode: 0o600},
		{old: filepath.Join(common, "config.json"), new: filepath.Join(root, "gateway", "inbound", "config.json"), mode: 0o600},
		{old: filepath.Join(root, "shell.json"), new: filepath.Join(root, "gateway", "inbound", "runtime.json"), mode: 0o600},
		{old: filepath.Join(common, "gateways.json"), new: filepath.Join(root, "gateway", "outbound", "gateways.json"), mode: 0o600},
		{old: filepath.Join(common, "acp.json"), new: filepath.Join(root, "gateway", "outbound", "acp.json"), mode: 0o600},
		{old: filepath.Join(common, "onboarding.json"), new: filepath.Join(root, "common", "webui", "onboarding.json"), mode: 0o600},
		{old: filepath.Join(root, "niq.log"), new: filepath.Join(root, "logs", "niq.log"), mode: 0o644},
		{old: filepath.Join(root, "update-check.json"), new: filepath.Join(root, "cache", "update-check.json"), mode: 0o600},
	}
	var errs []error
	for _, mv := range moves {
		if _, err := os.Stat(mv.new); err == nil {
			continue // destination already exists: never overwrite
		} else if !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("home layout: stat %s: %w", mv.new, err))
			continue
		}
		if _, err := os.Stat(mv.old); err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("home layout: stat %s: %w", mv.old, err))
			}
			continue
		}
		dirMode := os.FileMode(0o755)
		if base := filepath.Base(filepath.Dir(mv.new)); base == "outbound" || base == "inbound" {
			dirMode = 0o700
		}
		if err := os.MkdirAll(filepath.Dir(mv.new), dirMode); err != nil {
			errs = append(errs, fmt.Errorf("home layout: mkdir %s: %w", filepath.Dir(mv.new), err))
			continue
		}
		if err := os.Rename(mv.old, mv.new); err != nil {
			errs = append(errs, fmt.Errorf("home layout: move %s to %s: %w", mv.old, mv.new, err))
			continue
		}
		_ = os.Chmod(mv.new, mv.mode)
	}
	return errors.Join(errs...)
}
