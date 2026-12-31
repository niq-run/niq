package acp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/niq-run/niq/app/client/gateways"
)

// config is niq-acp's own file: which gateway to reach and which project the
// session belongs to. It lives beside the other niq user config, but this
// package deliberately does not import app/standalone/store — a client depends
// only on contract, so it resolves the root itself.
type config struct {
	// Gateway is resolved from the "gateway" id in acp.json against the shared
	// gateways.json; it is not stored in this file.
	Gateway     gatewayConfig `json:"-"`
	Project     string        `json:"project"`
	Instruction string        `json:"instruction,omitempty"`
	Goal        string        `json:"goal,omitempty"`
	Provider    string        `json:"provider,omitempty"`
	Model       string        `json:"model,omitempty"`
}

// configFile is the on-disk shape. "gateway" is an id string referring to an
// entry in gateways.json (empty = the built-in loopback gateway).
type configFile struct {
	Gateway     json.RawMessage `json:"gateway"`
	Project     string          `json:"project"`
	Instruction string          `json:"instruction,omitempty"`
	Goal        string          `json:"goal,omitempty"`
	Provider    string          `json:"provider,omitempty"`
	Model       string          `json:"model,omitempty"`
}

type gatewayConfig struct {
	Mode string     `json:"mode"` // "local" | "remote"
	URL  string     `json:"url"`
	Auth authConfig `json:"auth"`
}

type authConfig struct {
	User string `json:"user"`
	Pass string `json:"pass"`
	// Token is a gateway API token (`niq token new`): the programmatic
	// counterpart of the basic-auth pair, named and individually revocable.
	// Preferred over user/pass when both are set.
	Token string `json:"token,omitempty"`
}

// loadConfig reads <root>/gateway/outbound/acp.json (or $NIQ_ACP_CONFIG), then
// applies environment overrides. A missing file means local mode: the same
// machine's default gateway.
func loadConfig() (config, error) {
	var cfg config
	path := configPath()
	var file configFile
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &file); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", path, err)
		}
	case os.IsNotExist(err):
		// No file: local defaults below.
	default:
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	cfg.Project, cfg.Instruction = file.Project, file.Instruction
	cfg.Goal, cfg.Provider, cfg.Model = file.Goal, file.Provider, file.Model

	// The gateway field is an id, not an inline object. An inline object is
	// rejected with the migration path (no compat shim).
	id := ""
	if len(file.Gateway) > 0 && string(file.Gateway) != "null" {
		if err := json.Unmarshal(file.Gateway, &id); err != nil {
			return cfg, fmt.Errorf("%s: gateway must be a gateway id string — add the connection with `niq gateway add` and reference it", path)
		}
	}
	if v := strings.TrimSpace(os.Getenv("NIQ_ACP_GATEWAY")); v != "" {
		id = v
	}
	if id == "" {
		// Leave mode empty so the inference below still applies after env
		// overrides (NIQ_ACP_GATEWAY_URL alone means remote).
		cfg.Gateway = gatewayConfig{}
	} else {
		gws, err := gateways.Load()
		if err != nil {
			return cfg, fmt.Errorf("load gateways.json: %w", err)
		}
		entry, err := gws.Resolve(id)
		if err != nil {
			return cfg, err
		}
		cfg.Gateway = gatewayConfig{
			URL:  entry.URL,
			Auth: authConfig{User: entry.Auth.User, Pass: entry.Auth.Pass, Token: entry.Auth.Token},
		}
		if entry.Local() {
			cfg.Gateway.Mode = "local"
		} else {
			cfg.Gateway.Mode = "remote"
		}
	}

	if v := strings.TrimSpace(os.Getenv("NIQ_ACP_GATEWAY_URL")); v != "" {
		cfg.Gateway.URL = v
		if cfg.Gateway.Mode == "" {
			cfg.Gateway.Mode = "remote"
		}
	}
	if v := strings.TrimSpace(os.Getenv("NIQ_ACP_GATEWAY_AUTH")); v != "" {
		cfg.Gateway.Auth = parseAuthSpec(v)
	}
	if v := strings.TrimSpace(os.Getenv("NIQ_ACP_GATEWAY_TOKEN")); v != "" {
		cfg.Gateway.Auth.Token = v
	}
	if v := strings.TrimSpace(os.Getenv("NIQ_ACP_PROJECT")); v != "" {
		cfg.Project = v
	}

	if cfg.Gateway.Mode == "" {
		if cfg.Gateway.URL != "" {
			cfg.Gateway.Mode = "remote"
		} else {
			cfg.Gateway.Mode = "local"
		}
	}
	switch cfg.Gateway.Mode {
	case "local":
		if cfg.Gateway.URL == "" {
			cfg.Gateway.URL = "http://127.0.0.1:9527"
		}
	case "remote":
		if cfg.Gateway.URL == "" {
			return cfg, fmt.Errorf("remote gateway requires a url (set gateway.url or NIQ_ACP_GATEWAY_URL)")
		}
	default:
		return cfg, fmt.Errorf("gateway.mode must be \"local\" or \"remote\", got %q", cfg.Gateway.Mode)
	}
	cfg.Gateway.URL = strings.TrimRight(cfg.Gateway.URL, "/")
	return cfg, nil
}

// reasonParams is the type-specific construction bag for the session's reason
// worker. Only fields the user configured are sent, so the host's validation
// never sees an empty key it does not understand.
func (c config) reasonParams() map[string]any {
	p := map[string]any{}
	if c.Instruction != "" {
		p["instruction"] = c.Instruction
	}
	if c.Goal != "" {
		p["goal"] = c.Goal
	}
	if c.Provider != "" {
		p["provider"] = c.Provider
	}
	if c.Model != "" {
		p["model"] = c.Model
	}
	return p
}

// parseAuthSpec accepts "user:pass" or a bare password (user defaults to niq),
// matching the gateway's --auth convention.
func parseAuthSpec(spec string) authConfig {
	if user, pass, ok := strings.Cut(spec, ":"); ok {
		return authConfig{User: user, Pass: pass}
	}
	return authConfig{User: "niq", Pass: spec}
}

func configPath() string {
	if p := strings.TrimSpace(os.Getenv("NIQ_ACP_CONFIG")); p != "" {
		return p
	}
	return filepath.Join(niqRoot(), "gateway", "outbound", "acp.json")
}

// niqRoot mirrors store.Root() without importing the standalone layer: NIQ_HOME
// wins, then ~/.niq.
func niqRoot() string {
	if v := strings.TrimSpace(os.Getenv("NIQ_HOME")); v != "" {
		return expandHome(v)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".niq"
	}
	return filepath.Join(home, ".niq")
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
