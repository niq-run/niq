package builtin

// The control-plane workers every project ensures. They are named here because
// the builders default to them, and the assembly references them by these
// constants instead of repeating literals.
const (
	// DefaultUserWorkerID is the app-hosted user worker every surface drives
	// (the WebUI, the TUI over HTTP): the end user's identity on the bus. It has
	// no declaration and no builder: the assembly joins it directly.
	//
	// Retired ids: "webui" (until the worker stopped being WebUI-only) and
	// "webui-hiw" before that.
	DefaultUserWorkerID = "user"
	// TypeUser is the type label of the user worker: a worker that speaks as the
	// end user — input, arbitrary events, approval decisions — and serves the
	// human-in-the-loop inbox. It is not spawnable — no builder — the assembly
	// joins it directly.
	TypeUser = "user"
	// DefaultCredentialWorkerID is the app-hosted credential broker: it
	// completes token/OAuth acquisition flows on request and writes structured
	// secrets (kind=token|oauth) to the shared store. Like the user worker it
	// has no declaration and is joined directly by the assembly.
	DefaultCredentialWorkerID = "credential"
	// TypeCredential is the presence type label of the credential worker.
	TypeCredential = "credential"
	// DefaultHostWorkerID is the lifecycle control plane.
	DefaultHostWorkerID = "host"
	// DefaultDirectoryWorkerID is the read-only fleet roster.
	DefaultDirectoryWorkerID = "directory"
	// DefaultHistoryWorkerID is the project event-history service.
	DefaultHistoryWorkerID = "history"
	// DefaultTimerWorkerID is the singleton scheduling service.
	DefaultTimerWorkerID = "timer"
	// DefaultProgramWorkerID is the project programs service.
	DefaultProgramWorkerID = "program"
)

// directBuiltinTypes are the infrastructure workers the assembly injects
// directly instead of spawning them from a project manifest. They keep fixed
// ids, grants and construction. Migration uses this set to drop legacy
// declarations and templates use it to stay declarative-only.
var directBuiltinTypes = map[string]bool{
	"host":      true,
	"directory": true,
	"history":   true,
	"timer":     true,
	"program":   true,
}

// IsDirectBuiltinType reports whether typ is one of the assembly-injected
// infrastructure worker types.
func IsDirectBuiltinType(typ string) bool { return directBuiltinTypes[typ] }

// IsDirectBuiltinID reports whether id is one of the fixed assembly-injected
// infrastructure worker ids.
func IsDirectBuiltinID(id string) bool {
	switch id {
	case DefaultHostWorkerID, DefaultDirectoryWorkerID, DefaultHistoryWorkerID, DefaultTimerWorkerID, DefaultProgramWorkerID:
		return true
	}
	return false
}
