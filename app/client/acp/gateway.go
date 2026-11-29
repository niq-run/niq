package acp

import (
	"context"
	"fmt"
	"time"

	"github.com/niq-run/niq/app/standalone/contract"
)

// client builds the gateway client for this config. The control-plane calls
// (list/start/create) get a longer timeout than contract.New's default: a
// cold project start can take a while.
func (c config) client() *contract.Client {
	cl := contract.New(c.Gateway.URL)
	cl.User = c.Gateway.Auth.User
	cl.Pass = c.Gateway.Auth.Pass
	cl.Token = c.Gateway.Auth.Token
	cl.HTTP.Timeout = 60 * time.Second
	return cl
}

// resolveProject picks the project a session belongs to. An explicit value
// (config or env) wins; otherwise the only project is used, and several is an
// error rather than a guess.
func (s *server) resolveProject(ctx context.Context, want string) (string, error) {
	if want != "" {
		return want, nil
	}
	views, err := s.client.List()
	if err != nil {
		return "", fmt.Errorf("list projects on %s: %w", s.cfg.Gateway.URL, err)
	}
	switch len(views) {
	case 0:
		return "", fmt.Errorf("no projects on %s: create one first (niq w)", s.cfg.Gateway.URL)
	case 1:
		return views[0].ID, nil
	default:
		return "", fmt.Errorf("several projects on %s: set \"project\" in %s or NIQ_ACP_PROJECT", s.cfg.Gateway.URL, configPath())
	}
}

// ensureProject makes sure the project exists and is running, starting it when
// needed and waiting for the instance to answer.
func (s *server) ensureProject(ctx context.Context, id string) error {
	started := false
	deadline := time.Now().Add(40 * time.Second)
	for {
		views, err := s.client.List()
		if err != nil {
			return fmt.Errorf("list projects: %w", err)
		}
		var running, found bool
		for i := range views {
			if views[i].ID == id {
				found, running = true, views[i].Running
				break
			}
		}
		if !found {
			return fmt.Errorf("project %q not found on %s", id, s.cfg.Gateway.URL)
		}
		if running {
			return nil
		}
		if !started {
			if _, err := s.client.Start(id); err != nil {
				return fmt.Errorf("start project %q: %w", id, err)
			}
			started = true
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("project %q did not start within 40s", id)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
