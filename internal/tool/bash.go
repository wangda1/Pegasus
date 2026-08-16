package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pegasus/internal/sandbox"
)

// Bash executes shell commands inside the sandbox. Modeled after Trae Agent's
// bash tool: it validates arguments, bounds execution time and returns combined
// stdout/stderr with the exit code. Actual danger-command interception happens
// in the PermissionEngine so the policy is centralized and auditable.
type Bash struct {
	exec sandbox.Executor
}

// NewBash builds a bash tool over the given executor.
func NewBash(exec sandbox.Executor) *Bash { return &Bash{exec: exec} }

func (b *Bash) Name() string { return "bash" }

func (b *Bash) Description() string {
	return "Run a shell command inside the sandboxed workspace and return its " +
		"stdout, stderr and exit code. Use for building, running tests, and " +
		"inspecting the environment. Commands run via `sh -c`."
}

func (b *Bash) Mutating() bool { return true }

func (b *Bash) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "The shell command line to execute.",
			},
			"dir": map[string]any{
				"type":        "string",
				"description": "Optional working directory relative to the workspace.",
			},
			"timeout_sec": map[string]any{
				"type":        "integer",
				"description": "Optional timeout in seconds (default 120).",
			},
		},
		"required": []string{"command"},
	}
}

type bashArgs struct {
	Command    string `json:"command"`
	Dir        string `json:"dir"`
	TimeoutSec int    `json:"timeout_sec"`
}

func (b *Bash) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args bashArgs
	if err := decodeArgs(raw, &args); err != nil {
		return Result{IsError: true, Output: err.Error()}, nil
	}
	if strings.TrimSpace(args.Command) == "" {
		return Result{IsError: true, Output: "command must not be empty"}, nil
	}

	cmd := sandbox.Command{Line: args.Command, Dir: args.Dir}
	if args.TimeoutSec > 0 {
		cmd.Timeout = time.Duration(args.TimeoutSec) * time.Second
	}

	res, err := b.exec.Execute(ctx, cmd)
	if err != nil {
		return Result{IsError: true, Output: "sandbox error: " + err.Error()}, nil
	}

	var sb strings.Builder
	if res.Stdout != "" {
		sb.WriteString(res.Stdout)
	}
	if res.Stderr != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString("[stderr]\n")
		sb.WriteString(res.Stderr)
	}
	if res.TimedOut {
		sb.WriteString(fmt.Sprintf("\n[timed out after %s]", cmd.Timeout))
	}
	sb.WriteString(fmt.Sprintf("\n[exit code: %d]", res.ExitCode))

	return Result{
		Output:  sb.String(),
		IsError: res.ExitCode != 0 || res.TimedOut,
		Meta: map[string]any{
			"exit_code": res.ExitCode,
			"duration":  res.Duration.String(),
			"timed_out": res.TimedOut,
		},
	}, nil
}
