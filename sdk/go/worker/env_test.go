package worker

import (
	"strings"
	"testing"
)

func TestReadBusEnv(t *testing.T) {
	t.Setenv(EnvBusURL, " http://localhost:8080/ ")
	t.Setenv(EnvWorkerID, " hello@me ")
	t.Setenv(EnvCredential, "secret")

	env, err := ReadBusEnv()
	if err != nil {
		t.Fatalf("ReadBusEnv: %v", err)
	}
	if env.BusURL != "http://localhost:8080/" || env.WorkerID != "hello@me" || env.Credential != "secret" {
		t.Fatalf("env = %+v", env)
	}
}

func TestReadBusEnvReportsMissing(t *testing.T) {
	t.Setenv(EnvBusURL, "   ")
	t.Setenv(EnvWorkerID, "hello@me")
	t.Setenv(EnvCredential, "")

	_, err := ReadBusEnv()
	if err == nil {
		t.Fatal("expected a missing-environment error")
	}
	for _, want := range []string{EnvBusURL, EnvCredential, "missing environment variable"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), EnvWorkerID) {
		t.Fatalf("error = %q, should not mention present %s", err, EnvWorkerID)
	}
}
