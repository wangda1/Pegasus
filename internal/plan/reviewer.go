package plan

import (
	"context"
	"fmt"

	plog "pegasus/internal/log"
	"pegasus/internal/policy"
)

// Reviewer is the Plan Review Gate: it inspects a plan before any action along
// the goal/dependency/resource/safety/verification/rollback dimensions.
type Reviewer interface {
	Review(ctx context.Context, plan *Plan, pol policy.RuntimePolicy) ReviewVerdict
}

// RuleReviewer applies deterministic structural checks. It is fast, explainable
// and needs no model call, matching the design's preference for rule-based
// gates over trusting the model.
type RuleReviewer struct {
	log *plog.Logger
}

func NewRuleReviewer(logger *plog.Logger) *RuleReviewer {
	return &RuleReviewer{log: logger.Component("plan-review")}
}

func (r *RuleReviewer) Review(_ context.Context, plan *Plan, _ policy.RuntimePolicy) ReviewVerdict {
	var v ReviewVerdict
	ids := map[string]bool{}
	for _, t := range plan.Tasks {
		if t.ID == "" {
			v.Issues = append(v.Issues, Issue{"dependency", "task with empty id", true})
			continue
		}
		if ids[t.ID] {
			v.Issues = append(v.Issues, Issue{"dependency", "duplicate task id " + t.ID, true})
		}
		ids[t.ID] = true
	}

	for _, t := range plan.Tasks {
		// Dependency: references must exist.
		for _, d := range t.DependsOn {
			if !ids[d] {
				v.Issues = append(v.Issues, Issue{"dependency", fmt.Sprintf("%s depends on missing %s", t.ID, d), true})
			}
		}
		// Goal alignment: every task needs an objective.
		if t.Objective == "" {
			v.Issues = append(v.Issues, Issue{"goal", t.ID + " has no objective", true})
		}
		// Verification: non-analysis tasks should declare how to verify.
		if t.Type != "read_analysis" && t.Verification == "" {
			v.Issues = append(v.Issues, Issue{"verification", t.ID + " lacks a verification method", false})
		}
		// Safety/rollback: high-risk writes must declare a rollback.
		if t.RiskLevel == "high" && len(t.WriteSet) > 0 && (t.Rollback == "" || t.Rollback == "not_required") {
			v.Issues = append(v.Issues, Issue{"rollback", t.ID + " is high-risk write without rollback", true})
		}
	}

	// Dependency: cycle detection.
	if _, err := topoLayers(plan.Tasks); err != nil {
		v.Issues = append(v.Issues, Issue{"dependency", err.Error(), true})
	}

	v.Approved = !v.Blocking()
	r.log.Info("plan reviewed", "approved", v.Approved, "issues", len(v.Issues))
	return v
}

// RenderVerdict formats a verdict for display.
func RenderVerdict(v ReviewVerdict) string {
	if len(v.Issues) == 0 {
		return "approved (no issues)"
	}
	s := fmt.Sprintf("approved=%v, %d issue(s):", v.Approved, len(v.Issues))
	for _, i := range v.Issues {
		block := ""
		if i.Blocking {
			block = " [BLOCKING]"
		}
		s += fmt.Sprintf("\n    - (%s) %s%s", i.Dimension, i.Message, block)
	}
	return s
}
