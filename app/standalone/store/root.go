package store

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/niq-run/niq/app/standalone/helper"
)

// Root resolution and path layout for the standalone form.
//
// Everything under the root (projects, shared templates, providers, auth, logs,
// programs) derives from this single point, so a portable install can point
// NIQ_HOME at any directory. Some files predate NIQ_HOME and keep their own
// absolute-file override (NIQ_AUTH_CONFIG, NIQ_PROVIDER_CONFIG); those win over
// NIQ_HOME.
//
// This file is the only place that knows the host layout. Read/write functions
// in this package take a path or a project directory, never a project id.

// Env relocates the niq configuration root.
const Env = "NIQ_HOME"

// Root returns the niq configuration/state root: NIQ_HOME when set (with ~
// expansion), otherwise <home>/.niq.
func Root() string {
	if p := os.Getenv(Env); p != "" {
		return filepath.Clean(expandHome(p))
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".niq")
}

func expandHome(s string) string {
	switch {
	case s == "~":
		home, _ := os.UserHomeDir()
		return home
	case strings.HasPrefix(s, "~/"):
		home, _ := os.UserHomeDir()
		return filepath.Join(home, s[2:])
	default:
		return s
	}
}

// ProjectsRoot returns <root>/projects.
func ProjectsRoot() string { return filepath.Join(Root(), "projects") }

// ProjectDir returns the directory for a project id.
func ProjectDir(id string) string { return filepath.Join(ProjectsRoot(), SanitizeID(id)) }

// ProjectPath returns the project.json path for a project id.
func ProjectPath(id string) string { return filepath.Join(ProjectDir(id), "project.json") }

// ProgramsDir is the project's default program mount: <project>/programs.
func ProgramsDir(projectDir string) string { return filepath.Join(projectDir, "programs") }

// RootSecretPath returns the project's token-signing secret path.
func RootSecretPath(id string) string { return filepath.Join(ProjectDir(id), "root_secret") }

// LogPath is where a project process writes its log. The date in the filename
// gives free daily rotation: a new day starts a new file, same-day restarts
// append.
func LogPath(id string) string {
	return filepath.Join(ProjectDir(id), "logs", "niq-"+time.Now().Format("2006-01-02")+".log")
}

// AuthConfigPath returns the WebUI basic-auth file: <root>/common/auth.json, or
// the NIQ_AUTH_CONFIG override. Its content belongs to the shell; this function
// only says where it lives.
func AuthConfigPath() string {
	if p := os.Getenv("NIQ_AUTH_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(Root(), "common", "auth.json")
}

// TokensPath returns the gateway API-token file: <root>/common/tokens.json, or
// the NIQ_TOKENS_CONFIG override. Entries hold only token digests; the file
// itself is still owner-only.
func TokensPath() string {
	if p := os.Getenv("NIQ_TOKENS_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(Root(), "common", "tokens.json")
}

// GatewaysPath returns the shared gateway list: <root>/common/gateways.json,
// or the NIQ_GATEWAYS_CONFIG override. Entries carry credentials, so the file
// is owner-only. The client-side gateways package owns the schema.
func GatewaysPath() string {
	if p := os.Getenv("NIQ_GATEWAYS_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(Root(), "common", "gateways.json")
}

// ProviderConfigPath returns provider.json: <root>/common/providers/provider.json,
// or the NIQ_PROVIDER_CONFIG override.
func ProviderConfigPath() string {
	if p := os.Getenv("NIQ_PROVIDER_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(Root(), "common", "providers", "provider.json")
}

// ConfigPath returns the shell's start preference: <root>/common/config.json.
// Only the CLI front-end reads it (see cli/startpref.go); by the time the
// gateway runs, its address has already been decided and passed as --addr.
func ConfigPath() string { return filepath.Join(Root(), "common", "config.json") }

// OnboardingPath returns the first-run guide's state: <root>/common/onboarding.json.
// The gateway owns it (the guide is served by the control plane) and the WebUI
// only reads the two flags back.
func OnboardingPath() string { return filepath.Join(Root(), "common", "onboarding.json") }

// SecretsDir returns the shared credential store: <root>/common/vault. The
// on-disk directory keeps its historical name; it is the file-backed backend of
// the secret abstraction, not the abstraction itself.
//
// It sits next to providers/ on purpose: credentials are a user-level resource,
// shared by every project, not a per-project file. One entry per name.
func SecretsDir() string { return filepath.Join(Root(), "common", "vault") }

// ThemeDir returns the local theme directory: <root>/common/theme, or the
// NIQ_THEME_DIR override. Every theme configuration (theme.json) and uploaded
// background image (backgrounds/) lives here so themes are portable files on
// the user's machine rather than browser-local storage.
func ThemeDir() string {
	if p := os.Getenv("NIQ_THEME_DIR"); p != "" {
		return filepath.Clean(expandHome(p))
	}
	return filepath.Join(Root(), "common", "theme")
}

// SanitizeID keeps ids path-safe; an id is a directory name, not a path. The
// rule itself lives in helper.SafeName, the one implementation every id that
// becomes a directory name shares.
func SanitizeID(id string) string { return helper.SafeName(id) }

// LocalhostURL turns a resolved listen address (e.g. "[::]:19763") into a
// clickable localhost URL. Used wherever an address is shown or opened: the
// CLI's status report, the launcher's picker, the gateway's startup line and
// the project runtime's log.
func LocalhostURL(resolved string) string {
	if resolved == "" {
		return ""
	}
	if _, port, err := net.SplitHostPort(resolved); err == nil {
		return "http://localhost:" + port
	}
	return "http://" + resolved
}

// PortOf parses the numeric port from a host:port address (a bare "port" too),
// 0 on failure. The parsing itself lives in helper so the CLI, the launcher and
// the project runtime read addresses the same way.
func PortOf(addr string) int { return helper.Port(addr) }
