package permission

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// ApprovalRequest is presented to a human (or auto-approver) for a decision.
type ApprovalRequest struct {
	Tool    string
	Summary string // one-line description of what will happen
	Risk    string
	Reason  string
}

// Approver decides whether a risky action may proceed. It is the Approval layer.
type Approver interface {
	Approve(ctx context.Context, req ApprovalRequest) (bool, error)
}

// AutoApprover approves everything. Used with --yes / non-interactive runs.
type AutoApprover struct{}

func (AutoApprover) Approve(context.Context, ApprovalRequest) (bool, error) { return true, nil }

// CLIApprover prompts on a terminal. It serializes prompts so concurrent tasks
// don't interleave, and supports "a" to approve all subsequent actions.
type CLIApprover struct {
	mu       sync.Mutex
	in       *bufio.Reader
	out      io.Writer
	allowAll bool
}

// NewCLIApprover builds a terminal approver over the given streams.
func NewCLIApprover(in io.Reader, out io.Writer) *CLIApprover {
	return &CLIApprover{in: bufio.NewReader(in), out: out}
}

func (c *CLIApprover) Approve(_ context.Context, req ApprovalRequest) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.allowAll {
		return true, nil
	}
	fmt.Fprintf(c.out, "\n⚠️  Approval required [%s risk] tool=%s\n", req.Risk, req.Tool)
	if req.Reason != "" {
		fmt.Fprintf(c.out, "    reason: %s\n", req.Reason)
	}
	fmt.Fprintf(c.out, "    action: %s\n", req.Summary)
	fmt.Fprintf(c.out, "    approve? [y]es / [n]o / [a]ll: ")

	line, err := c.in.ReadString('\n')
	if err != nil {
		return false, nil // EOF or error → treat as decline (safe default)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "a", "all":
		c.allowAll = true
		return true, nil
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}
