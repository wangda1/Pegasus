package plan

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/policy"
)

// Planner is the extension point for plan generation. onDelta, when non-nil,
// receives streaming deltas (e.g. reasoning tokens) so the UI can show progress
// during the potentially long planning call.
type Planner interface {
	BuildPlan(ctx context.Context, goal string, pol policy.RuntimePolicy, onDelta func(llm.StreamChunk)) (*Plan, error)
}

// LLMPlanner asks the model to decompose a goal into a structured Task DAG.
type LLMPlanner struct {
	model llm.Model
	log   *plog.Logger
}

func NewLLMPlanner(model llm.Model, logger *plog.Logger) *LLMPlanner {
	return &LLMPlanner{model: model, log: logger.Component("planner")}
}

const plannerSystem = `You are a senior engineering planner for a code agent. Decompose the user's task into a minimal Task DAG. Prefer few, well-scoped tasks. Read/analysis tasks should be parallelizable; tasks that write the same files must depend on each other (serial).

Reply ONLY with JSON of this exact shape:
{
  "goal": "<restated goal>",
  "tasks": [
    {
      "id": "T1",
      "name": "short name",
      "type": "read_analysis|code_change|verification",
      "depends_on": [],
      "read_set": ["glob/paths"],
      "write_set": ["glob/paths"],
      "side_effects": [],
      "risk_level": "low|medium|high",
      "objective": "concrete instruction the executor sub-agent should carry out",
      "expected_output": "what success looks like",
      "verification": "how to verify this task (command or check)",
      "rollback": "how to undo if needed, or not_required",
      "parallelizable": true
    }
  ]
}
Keep it to at most 6 tasks. Ensure ids are unique and depends_on only references existing ids.`

func (p *LLMPlanner) BuildPlan(ctx context.Context, goal string, pol policy.RuntimePolicy, onDelta func(llm.StreamChunk)) (*Plan, error) {
	req := llm.Request{
		Temperature: pol.Temperature,
		JSONObject:  true,
		OnDelta:     onDelta,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: plannerSystem},
			{Role: llm.RoleUser, Content: goal},
		},
	}
	resp, err := p.model.Complete(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("planner model call: %w", err)
	}
	plan, err := parsePlan(resp.Content)
	if err != nil {
		return nil, err
	}
	if plan.Goal == "" {
		plan.Goal = goal
	}
	if len(plan.Tasks) == 0 {
		return nil, fmt.Errorf("planner produced no tasks")
	}
	p.log.Info("plan built", "tasks", len(plan.Tasks))
	return plan, nil
}

// parsePlan tolerantly extracts the JSON object from a model response.
func parsePlan(content string) (*Plan, error) {
	s := strings.TrimSpace(content)
	// Strip markdown fences if present.
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	if j := strings.LastIndex(s, "}"); j >= 0 {
		s = s[:j+1]
	}
	var plan Plan
	if err := json.Unmarshal([]byte(s), &plan); err != nil {
		return nil, fmt.Errorf("parse plan json: %w", err)
	}
	return &plan, nil
}

// Render produces a human-readable outline of the plan for display.
func Render(p *Plan) string {
	var b strings.Builder
	for _, t := range p.Tasks {
		dep := ""
		if len(t.DependsOn) > 0 {
			dep = " ⟸ " + strings.Join(t.DependsOn, ",")
		}
		b.WriteString(fmt.Sprintf("  [%s] %s (%s, risk=%s, parallel=%v)%s\n", t.ID, t.Name, t.Type, t.RiskLevel, t.Parallelizable, dep))
		b.WriteString(fmt.Sprintf("       ↳ %s\n", t.Objective))
	}
	return strings.TrimRight(b.String(), "\n")
}
