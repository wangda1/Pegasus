package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// LocalExecutor runs commands as child processes confined to a workspace
// directory. It enforces a timeout and truncates oversized output. It does NOT
// provide kernel-level isolation — that is the job of a future DockerExecutor —
// but combined with the PermissionEngine it bounds the blast radius.
type LocalExecutor struct {
	workspace      string
	defaultTimeout time.Duration
	maxOutputBytes int
}

// NewLocal creates a LocalExecutor rooted at an absolute workspace path.
func NewLocal(workspace string) *LocalExecutor {
	return &LocalExecutor{
		workspace:      workspace,
		defaultTimeout: 120 * time.Second,
		maxOutputBytes: 30_000,
	}
}

// Workspace implements Executor.
func (e *LocalExecutor) Workspace() string { return e.workspace }

// Execute implements Executor.
func (e *LocalExecutor) Execute(ctx context.Context, cmd Command) (*Result, error) {
	dir, err := e.resolveDir(cmd.Dir)
	if err != nil {
		return nil, err
	}

	timeout := cmd.Timeout
	if timeout <= 0 {
		timeout = e.defaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := exec.CommandContext(runCtx, "sh", "-c", cmd.Line)
	c.Dir = dir
	// Minimal, sanitized environment: keep PATH/HOME/tooling but drop secrets
	// that might live in the parent environment (e.g. the API key).
	c.Env = sanitizedEnv()

	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr

	start := time.Now()
	runErr := c.Run()
	dur := time.Since(start)

	res := &Result{
		Duration: dur,
		ExitCode: 0,
	}
	res.Stdout, res.Truncated = e.cap(stdout.String())
	if s, t := e.cap(stderr.String()); s != "" {
		res.Stderr = s
		res.Truncated = res.Truncated || t
	}

	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = -1
		return res, nil
	}
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			return res, fmt.Errorf("run command: %w", runErr)
		}
	}
	return res, nil
}

// resolveDir maps a caller-supplied dir into the workspace and rejects escapes.
func (e *LocalExecutor) resolveDir(dir string) (string, error) {
	if dir == "" {
		return e.workspace, nil
	}
	target := dir
	if !filepath.IsAbs(target) {
		target = filepath.Join(e.workspace, dir)
	}
	target = filepath.Clean(target)
	if !withinRoot(e.workspace, target) {
		return "", fmt.Errorf("working dir %q escapes workspace", dir)
	}
	return target, nil
}

func (e *LocalExecutor) cap(s string) (string, bool) {
	if len(s) <= e.maxOutputBytes {
		return s, false
	}
	return s[:e.maxOutputBytes] + "\n…[output truncated]…", true
}

// withinRoot reports whether target is inside root (inclusive).
func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || !strings.HasPrefix(rel, "..")
}

func sanitizedEnv() []string {
	keep := map[string]bool{
		"PATH": true, "HOME": true, "USER": true, "SHELL": true,
		"LANG": true, "LC_ALL": true, "TERM": true, "TMPDIR": true,
		"GOPATH": true, "GOROOT": true, "GOCACHE": true, "GOMODCACHE": true,
	}
	var out []string
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 && keep[kv[:i]] {
			out = append(out, kv)
		}
	}
	return out
}
