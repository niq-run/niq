// Process launching for backend-owned subprocesses.
//
// The workspace worker uses this optional capability to run stdio MCP servers
// in the same environment as its files and shell: cwd is resolved inside the
// mount boundary by the backend, while the worker only speaks MCP over the
// returned pipes. A backend that cannot start processes simply does not
// implement CommandStarter; stdio MCP is then unavailable (the extension answers
// with a clear error) without affecting the file and bash tools.
package wsbackend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CommandSpec describes one local command to start.
type CommandSpec struct {
	Command string
	Args    []string
	// Cwd is resolved against the workspace mounts; empty means the primary
	// mount. A path outside every mount is rejected with EscapeError.
	Cwd string
	// Env is the complete process environment (KEY=VALUE entries). Nil inherits
	// the current process environment.
	Env []string
}

// CommandProcess is a running child process with connected stdio pipes.
type CommandProcess interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	// StderrText returns the bounded tail captured from stderr, for diagnostics.
	StderrText() string
	// PID is the child's process id, or 0 when not running.
	PID() int
	// Close closes stdin, waits briefly for a clean exit, then terminates the
	// process group and waits for it to be reaped. Safe to call more than once.
	Close() error
}

// CommandStarter is the optional backend capability for launching a local
// subprocess with pipes. EmbeddedBackend implements it over os/exec.
type CommandStarter interface {
	StartCommand(ctx context.Context, spec CommandSpec) (CommandProcess, error)
}

// StartCommand launches spec.Command with its input/output pipes connected and
// its cwd resolved inside the workspace mounts.
func (b *EmbeddedBackend) StartCommand(ctx context.Context, spec CommandSpec) (CommandProcess, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	command := strings.TrimSpace(spec.Command)
	if command == "" {
		return nil, errors.New("command is required")
	}

	cwd := spec.Cwd
	if cwd == "" {
		cwd = b.primary()
		if cwd == "" {
			return nil, errors.New("no mounts configured")
		}
	} else {
		resolved, err := b.resolve(cwd)
		if err != nil {
			return nil, err
		}
		cwd = resolved
	}
	if fi, err := os.Stat(cwd); err != nil {
		return nil, fmt.Errorf("cwd %q: %w", cwd, err)
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("cwd %q is not a directory", cwd)
	}

	// A relative command containing a path separator is relative to the
	// resolved cwd (exec.Cmd otherwise resolves it against the gateway process
	// cwd, which is unrelated to the workspace boundary).
	if !filepath.IsAbs(command) && strings.ContainsAny(command, `/\`) {
		command = filepath.Join(cwd, command)
	}

	cmd := exec.Command(command, spec.Args...)
	cmd.Dir = cwd
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	} else {
		cmd.Env = os.Environ()
	}
	setOwnProcessGroup(cmd)

	// Use explicit os.Pipe pairs rather than StdinPipe/StdoutPipe: our reader
	// stays open until Close, independent of cmd.Wait closing the child's end,
	// so a wait goroutine can reap the process immediately without racing the
	// MCP session's reads.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	stderr := &lockedTail{max: 16 * 1024}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("start %s: %w", spec.Command, err)
	}
	// The child owns its ends now; close the parent's copies.
	_ = stdinR.Close()
	_ = stdoutW.Close()
	if ctx != nil && ctx.Err() != nil {
		killGroup(cmd)
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = cmd.Wait()
		return nil, ctx.Err()
	}

	p := &EmbeddedProcess{
		cmd:    cmd,
		stdin:  stdinW,
		stdout: stdoutR,
		stderr: stderr,
		done:   make(chan struct{}),
	}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// EmbeddedProcess is one started child process owned by EmbeddedBackend.
type EmbeddedProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *lockedTail
	done    chan struct{}
	waitErr error

	closeOnce sync.Once
	closeErr  error
}

func (p *EmbeddedProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *EmbeddedProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *EmbeddedProcess) StderrText() string    { return p.stderr.String() }
func (p *EmbeddedProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Close initiates MCP's stdio shutdown (close stdin), waits a short grace
// period, then terminates the whole process group and reaps the child.
func (p *EmbeddedProcess) Close() error {
	p.closeOnce.Do(func() {
		_ = p.stdin.Close()
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			killGroup(p.cmd)
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
				if p.cmd.Process != nil {
					_ = p.cmd.Process.Kill()
				}
				<-p.done
			}
		}
		_ = p.stdout.Close()
		// A non-zero exit after we asked it to stop is normal shutdown, not a
		// Close failure; waitErr is kept only for diagnostics.
		_ = p.waitErr
		p.closeErr = nil
	})
	return p.closeErr
}

// lockedTail is a bounded, thread-safe byte tail buffer for stderr capture.
type lockedTail struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (t *lockedTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

func (t *lockedTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}
