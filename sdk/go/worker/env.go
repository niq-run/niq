package worker

import (
	"fmt"
	"os"
	"strings"
)

// Environment variables a niq project supervisor injects into an external
// worker process (managed-process / unmanaged-process).
const (
	EnvBusURL     = "NIQ_BUS_URL"
	EnvWorkerID   = "NIQ_WORKER_ID"
	EnvCredential = "NIQ_WORKER_CREDENTIAL"
)

// BusEnv is the bus connection configuration read from the supervisor-injected
// environment.
type BusEnv struct {
	BusURL     string
	WorkerID   string
	Credential string
}

// ReadBusEnv reads the connection parameters from the environment. All three
// are required; a missing or whitespace-only variable is reported by name,
// naming every missing one at once.
func ReadBusEnv() (BusEnv, error) {
	return readBusEnv(os.Getenv)
}

func readBusEnv(getenv func(string) string) (BusEnv, error) {
	env := BusEnv{
		BusURL:     strings.TrimSpace(getenv(EnvBusURL)),
		WorkerID:   strings.TrimSpace(getenv(EnvWorkerID)),
		Credential: strings.TrimSpace(getenv(EnvCredential)),
	}
	missing := make([]string, 0, 3)
	if env.BusURL == "" {
		missing = append(missing, EnvBusURL)
	}
	if env.WorkerID == "" {
		missing = append(missing, EnvWorkerID)
	}
	if env.Credential == "" {
		missing = append(missing, EnvCredential)
	}
	if len(missing) > 0 {
		return BusEnv{}, fmt.Errorf(
			"niq: missing environment variable(s): %s. These are injected automatically when the worker is launched by the niq project supervisor, or set them manually to connect to a bus",
			strings.Join(missing, ", "),
		)
	}
	return env, nil
}
