// Package permission implements the layered security boundary that turns an
// unreliable model into a governable system. It composes Schema → Policy →
// Semantic-Risk → Approval checks; the Audit layer is provided by the caller
// recording the returned Decision into the trajectory.
package permission

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"pegasus/internal/policy"
)

// Action is a proposed tool invocation to be authorized.
type Action struct {
	Tool     string
	Args     json.RawMessage
	Mutating bool
}

// Decision is the authorization outcome, carrying enough detail for audit.
type Decision struct {
	Allow            bool
	Risk             policy.RiskLevel
	Reason           string
	MatchedRules     []string
	RequiresApproval bool
	Approved         bool
}

// Engine is the extension point for permission policies.
type Engine interface {
	Check(ctx context.Context, action Action, pol policy.RuntimePolicy) Decision
}

// LayeredEngine is the default multi-layer permission engine.
type LayeredEngine struct {
	approver Approver
}

// NewLayered builds an engine using the given approver for the Approval layer.
func NewLayered(approver Approver) *LayeredEngine {
	return &LayeredEngine{approver: approver}
}

// Check runs the layers in order and returns a Decision.
func (e *LayeredEngine) Check(ctx context.Context, action Action, pol policy.RuntimePolicy) Decision {
	d := Decision{Allow: true, Risk: policy.RiskLow}

	// Layer: Policy — read-only mode forbids any mutating tool.
	if pol.ReadOnly() && action.Mutating {
		return Decision{
			Allow:        false,
			Risk:         policy.RiskMedium,
			Reason:       "read-only policy forbids mutating tool " + action.Tool,
			MatchedRules: []string{"policy:read_only"},
		}
	}

	// Layer: Semantic Risk — inspect the concrete action.
	risk, reason, block := e.assess(action)
	d.Risk = risk
	if reason != "" {
		d.Reason = reason
		d.MatchedRules = append(d.MatchedRules, "risk:"+reason)
	}
	if block {
		d.Allow = false
		d.Reason = "hard-blocked: " + reason
		d.MatchedRules = append(d.MatchedRules, "block:"+reason)
		return d
	}

	// Layer: Approval — decide whether human sign-off is needed.
	d.RequiresApproval = needsApproval(pol.ApprovalPolicy, risk, action.Mutating)
	if !d.RequiresApproval {
		d.Approved = true
		return d
	}

	approved, err := e.approver.Approve(ctx, ApprovalRequest{
		Tool:    action.Tool,
		Summary: summarize(action),
		Risk:    string(risk),
		Reason:  reason,
	})
	if err != nil {
		d.Allow = false
		d.Reason = "approval error: " + err.Error()
		return d
	}
	d.Approved = approved
	if !approved {
		d.Allow = false
		d.Reason = "denied by approver"
		d.MatchedRules = append(d.MatchedRules, "approval:denied")
	}
	return d
}

// assess computes semantic risk from the tool and its arguments.
func (e *LayeredEngine) assess(action Action) (policy.RiskLevel, string, bool) {
	switch action.Tool {
	case "bash":
		var a struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(action.Args, &a)
		return assessBash(a.Command)
	case "write_file", "edit_file":
		return policy.RiskMedium, "workspace file write", false
	default:
		if action.Mutating {
			return policy.RiskMedium, "mutating tool", false
		}
		return policy.RiskLow, "", false
	}
}

// needsApproval maps the approval policy and risk to a boolean.
func needsApproval(ap policy.ApprovalPolicy, risk policy.RiskLevel, mutating bool) bool {
	switch ap {
	case policy.ApprovalNever:
		return false
	case policy.ApprovalAlways:
		return mutating
	default: // ApprovalOnRisk
		return risk == policy.RiskMedium || risk == policy.RiskHigh
	}
}

// summarize renders a short human description of the action for approval.
func summarize(action Action) string {
	var m map[string]any
	_ = json.Unmarshal(action.Args, &m)
	switch action.Tool {
	case "bash":
		return "$ " + str(m["command"])
	case "write_file":
		return "write file " + str(m["path"])
	case "edit_file":
		return "edit file " + str(m["path"])
	default:
		return fmt.Sprintf("%s %v", action.Tool, trimArgs(m))
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func trimArgs(m map[string]any) string {
	parts := make([]string, 0, len(m))
	for k, v := range m {
		vs := fmt.Sprintf("%v", v)
		if len(vs) > 60 {
			vs = vs[:60] + "…"
		}
		parts = append(parts, k+"="+vs)
	}
	return strings.Join(parts, " ")
}
