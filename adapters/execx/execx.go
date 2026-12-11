// Package execx runs allowlisted executables with validated argv arrays. It never invokes a shell.
package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// passEnv lists the only parent environment variables forwarded to child processes.
var passEnv = []string{"HOME", "DOCKER_HOST", "DOCKER_CONFIG", "ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_AVD_HOME", "ADB_VENDOR_KEYS", "TMPDIR", "SystemRoot", "TEMP", "TMP"}

// MaxOutput caps captured stdout/stderr to protect the worker from runaway output.
const MaxOutput = 32 << 20

// Runner executes commands. Tests substitute fake binaries through Paths.
type Runner struct {
	// Paths maps an allowlisted logical name ("docker", "adb") to an absolute executable path.
	Paths   map[string]string
	Timeout time.Duration
	// Env adds KEY=VALUE pairs to the child environment (for example ANDROID_AVD_HOME for one adapter).
	Env []string
}

// Result of a command.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// NewRunner resolves each allowlisted binary via PATH (or an override) once, at construction.
func NewRunner(allow []string, overrides map[string]string) *Runner {
	r := &Runner{Paths: map[string]string{}, Timeout: 2 * time.Minute}
	for _, name := range allow {
		if p, ok := overrides[name]; ok && p != "" {
			r.Paths[name] = p
			continue
		}
		if p, err := exec.LookPath(name); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				r.Paths[name] = abs
			}
		}
	}
	return r
}

// Has reports whether an allowlisted binary was found.
func (r *Runner) Has(name string) bool { _, ok := r.Paths[name]; return ok }

// ErrNotAllowed is returned for binaries outside the allowlist or not installed.
var ErrNotAllowed = errors.New("executable not allowlisted or not installed")

// forbidden characters never legitimately needed in our argv and typical of injection attempts.
const forbidden = "\x00\n\r"

// Run executes name with args. Arguments are passed as an array; no shell interpretation happens.
func (r *Runner) Run(ctx context.Context, name string, args ...string) (Result, error) {
	path, err := r.resolve(name, args)
	if err != nil {
		return Result{}, err
	}
	if _, has := ctx.Deadline(); !has && r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, path, args...)
	var so, se limitedBuffer
	so.limit, se.limit = MaxOutput, 1<<20
	cmd.Stdout, cmd.Stderr = &so, &se
	cmd.Env = r.env()
	err = cmd.Run()
	res := Result{Stdout: so.Bytes(), Stderr: se.Bytes()}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if err != nil {
		return res, fmt.Errorf("%s exited %d: %s", name, res.ExitCode, truncate(string(res.Stderr), 400))
	}
	return res, nil
}

// resolve checks the allowlist and every argument.
func (r *Runner) resolve(name string, args []string) (string, error) {
	path, ok := r.Paths[name]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrNotAllowed, name)
	}
	for _, a := range args {
		if strings.ContainsAny(a, forbidden) {
			return "", fmt.Errorf("execx: argument contains forbidden control characters")
		}
		if len(a) > 4096 {
			return "", fmt.Errorf("execx: argument too long")
		}
	}
	return path, nil
}

// env is the child environment: a fixed PATH, the passEnv allowlist and the runner's own Env.
func (r *Runner) env() []string {
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin:/opt/homebrew/bin", "LANG=C"}
	for _, k := range passEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for _, kv := range r.Env {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" && !strings.ContainsAny(kv, forbidden) {
			env = append(env, kv)
		}
	}
	return env
}

// Process is a long-running child started with Start.
type Process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

// Pid of the child.
func (p *Process) Pid() int { return p.cmd.Process.Pid }

// Done is closed when the child exits.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err is the exit error once Done is closed.
func (p *Process) Err() error { <-p.done; return p.err }

// Kill ends the child immediately.
func (p *Process) Kill() error { return p.cmd.Process.Kill() }

// Start launches an allowlisted executable that keeps running (for example an emulator). It applies the
// same allowlist, argument checks and environment as Run. Output goes to logPath (created 0600), capped
// only by the disk; the caller owns the process and must stop it.
func (r *Runner) Start(name, logPath string, args ...string) (*Process, error) {
	path, err := r.resolve(name, args)
	if err != nil {
		return nil, err
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("execx: log file: %w", err)
	}
	cmd := exec.Command(path, args...)
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.Env = r.env()
	if err := cmd.Start(); err != nil {
		lf.Close()
		return nil, fmt.Errorf("execx: start %s: %w", name, err)
	}
	p := &Process{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		lf.Close()
		close(p.done)
	}()
	return p, nil
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		room := b.limit - b.Len()
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
