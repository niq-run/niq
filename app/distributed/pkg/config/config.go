// Package config loads the deployment settings shared by distributed services.
package config

import (
	"os"
	"strings"
	"time"
)

// Config is the deployment shape every distributed service receives. Defaults
// target a local development deployment; Helm injects the real values.
type Config struct {
	Addr             string
	ProviderKind     string
	RocketMQEndpoint string
	ParentTopic      string
	RedisAddr        string
	PostgresDSN      string
	ShutdownTimeout  time.Duration

	// Peer addresses for service-to-service calls.
	WorkerControlAddr   string
	WorkerRuntimeAddrs  []string
	WorkerDirectoryAddr string
	ManifestAddr        string
	BusIdentityAddr     string
	RuntimeID           string
	RuntimeEndpoint     string
	EventRouterAddr     string
	ReaperInterval      time.Duration
	HeartbeatInterval   time.Duration
}

// Load reads configuration from the environment.
func Load() Config {
	return Config{
		Addr:                env("NIQ_DISTRIBUTED_ADDR", ":8080"),
		ProviderKind:        env("NIQ_DISTRIBUTED_PROVIDER", "memory"),
		RocketMQEndpoint:    env("NIQ_DISTRIBUTED_ROCKETMQ_ENDPOINT", "127.0.0.1:8081"),
		ParentTopic:         env("NIQ_DISTRIBUTED_PARENT_TOPIC", "niq"),
		RedisAddr:           env("NIQ_DISTRIBUTED_REDIS_ADDR", "127.0.0.1:6379"),
		PostgresDSN:         env("NIQ_DISTRIBUTED_POSTGRES_DSN", ""),
		ShutdownTimeout:     5 * time.Second,
		WorkerControlAddr:   env("NIQ_DISTRIBUTED_WORKER_CONTROL_ADDR", "127.0.0.1:8080"),
		WorkerRuntimeAddrs:  splitEnv("NIQ_DISTRIBUTED_WORKER_RUNTIME_ADDRS", "127.0.0.1:8080"),
		WorkerDirectoryAddr: env("NIQ_DISTRIBUTED_WORKER_DIRECTORY_ADDR", "127.0.0.1:8080"),
		ManifestAddr:        env("NIQ_DISTRIBUTED_MANIFEST_ADDR", "127.0.0.1:8080"),
		BusIdentityAddr:     env("NIQ_DISTRIBUTED_BUS_IDENTITY_ADDR", "127.0.0.1:8080"),
		RuntimeID:           env("NIQ_DISTRIBUTED_RUNTIME_ID", "worker-runtime-1"),
		RuntimeEndpoint:     env("NIQ_DISTRIBUTED_RUNTIME_ENDPOINT", "127.0.0.1:8080"),
		EventRouterAddr:     env("NIQ_DISTRIBUTED_EVENT_ROUTER_ADDR", "127.0.0.1:8080"),
		ReaperInterval:      5 * time.Second,
		HeartbeatInterval:   5 * time.Second,
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func splitEnv(key, fallback string) []string {
	raw := env(key, fallback)
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
