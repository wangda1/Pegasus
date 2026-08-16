// Package sandbox is the Execution Boundary layer: it runs shell commands under
// resource and location constraints. Executor is an interface so a Docker or
// remote executor can be swapped in without touching callers.
package sandbox

import (
	"context"
	"time"
)

// Command describes a shell invocation to execute.
type Command struct {
	// Line is the full command line, run via `sh -c`.
	Line string
	// Dir is the working directory (relative to workspace or absolute inside it).
	Dir string
	// Timeout bounds execution; zero means the executor default.
	Timeout time.Duration
}

// Result is the outcome of running a Command.
type Result struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	Duration  time.Duration
	TimedOut  bool
	Truncated bool
}

// Executor runs commands under a sandbox policy.
type Executor interface {
	// Execute runs cmd and returns its result. A non-nil error indicates the
	// sandbox failed to run the command at all (as opposed to the command
	// exiting non-zero, which is reported via Result.ExitCode).
	Execute(ctx context.Context, cmd Command) (*Result, error)
	// Workspace returns the absolute root the executor is confined to.
	Workspace() string
}
