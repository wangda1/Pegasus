package permission

import (
	"context"
	"encoding/json"
	"testing"

	"pegasus/internal/policy"
)

func bashAction(cmd string) Action {
	args, _ := json.Marshal(map[string]string{"command": cmd})
	return Action{Tool: "bash", Args: args, Mutating: true}
}

func TestHardBlockRmRoot(t *testing.T) {
	e := NewLayered(AutoApprover{})
	pol := policy.RuntimePolicy{ToolPolicy: policy.ToolWorkspaceWrite, ApprovalPolicy: policy.ApprovalNever}
	d := e.Check(context.Background(), bashAction("rm -rf /"), pol)
	if d.Allow {
		t.Fatal("rm -rf / must be hard-blocked")
	}
	if d.Risk != policy.RiskHigh {
		t.Fatalf("want high risk, got %s", d.Risk)
	}
}

func TestReadOnlyForbidsMutation(t *testing.T) {
	e := NewLayered(AutoApprover{})
	pol := policy.RuntimePolicy{ToolPolicy: policy.ToolReadOnly, ApprovalPolicy: policy.ApprovalNever}
	d := e.Check(context.Background(), bashAction("echo hi > f.txt"), pol)
	if d.Allow {
		t.Fatal("read-only policy must forbid mutating bash")
	}
}

func TestSafeCommandAllowed(t *testing.T) {
	e := NewLayered(AutoApprover{})
	pol := policy.RuntimePolicy{ToolPolicy: policy.ToolWorkspaceWrite, ApprovalPolicy: policy.ApprovalNever}
	d := e.Check(context.Background(), bashAction("go test ./..."), pol)
	if !d.Allow {
		t.Fatalf("safe command should be allowed, reason=%s", d.Reason)
	}
}

func TestApprovalDenialBlocks(t *testing.T) {
	e := NewLayered(denyApprover{})
	pol := policy.RuntimePolicy{ToolPolicy: policy.ToolWorkspaceWrite, ApprovalPolicy: policy.ApprovalOnRisk}
	d := e.Check(context.Background(), bashAction("rm -rf build"), pol)
	if d.Allow {
		t.Fatal("denied approval must block the action")
	}
}

type denyApprover struct{}

func (denyApprover) Approve(context.Context, ApprovalRequest) (bool, error) { return false, nil }
