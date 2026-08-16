package plan

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"pegasus/internal/agent"
	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/policy"
	"pegasus/internal/trajectory"
)

// Pipeline implements agent.PlanRunner: plan → review → schedule → verify →
// synthesize. It reuses the injected agent.TaskExecutor (the ReAct loop) to run
// each plan node, so tool execution, permissions and trajectory recording are
// shared with the Fast Path.
type Pipeline struct {
	planner  Planner
	reviewer Reviewer
	verifier Verifier
	model    llm.Model
	log      *plog.Logger
	rec      trajectory.Recorder
	maxRepan int
}

// NewPipeline assembles the default Plan-Act pipeline.
func NewPipeline(model llm.Model, logger *plog.Logger, rec trajectory.Recorder) *Pipeline {
	return &Pipeline{
		planner:  NewLLMPlanner(model, logger),
		reviewer: NewRuleReviewer(logger),
		verifier: NewLLMVerifier(model, logger),
		model:    model,
		log:      logger.Component("pipeline"),
		rec:      rec,
		maxRepan: 2,
	}
}

// Run executes the pipeline and returns the synthesized final summary. clues are
// the top-N RAG memory/KB clues retrieved up front; they feed both planning and
// each sub-task.
func (p *Pipeline) Run(ctx context.Context, goal, clues string, pol policy.RuntimePolicy, exec agent.TaskExecutor, span trajectory.Span, emit func(agent.Event)) (string, error) {
	plan, verdict, err := p.planAndReview(ctx, goal, clues, pol, span, emit)
	if err != nil {
		return "", err
	}
	if plan == nil {
		// Planning/review could not produce a runnable plan; fall back so the
		// task still gets attempted by a single ReAct agent.
		emit(agent.Event{Kind: agent.EventInfo, Text: "falling back to single-agent execution"})
		return exec.Execute(ctx, goal, pol, span, emit)
	}
	_ = verdict

	layers, err := topoLayers(plan.Tasks)
	if err != nil {
		return "", fmt.Errorf("schedule: %w", err)
	}

	results := make(map[string]string)
	for li, layer := range layers {
		for _, group := range parallelGroups(layer) {
			p.runGroup(ctx, li, group, plan, clues, results, pol, exec, span, emit)
		}
	}

	return p.synthesize(ctx, goal, plan, results, emit), nil
}

// withClues prepends the recalled clues to a planner/sub-goal input.
func withClues(clues, text string) string {
	if strings.TrimSpace(clues) == "" {
		return text
	}
	return clues + "\n---\n" + text
}

// planAndReview builds a plan and reviews it, re-planning on blocking issues.
// clues (RAG) are prepended to the planner input.
func (p *Pipeline) planAndReview(ctx context.Context, goal, clues string, pol policy.RuntimePolicy, span trajectory.Span, emit func(agent.Event)) (*Plan, ReviewVerdict, error) {
	var lastVerdict ReviewVerdict
	feedback := goal
	for attempt := 0; attempt <= p.maxRepan; attempt++ {
		emit(agent.Event{Kind: agent.EventPhase, Text: "planning (decomposing task into a DAG)…"})
		onDelta := func(c llm.StreamChunk) {
			if c.Reasoning != "" {
				emit(agent.Event{Kind: agent.EventReasoning, Text: c.Reasoning})
			}
		}
		planStart := time.Now()
		plan, err := p.planner.BuildPlan(ctx, withClues(clues, feedback), pol, onDelta)
		planDur := time.Since(planStart)
		if err != nil {
			return nil, lastVerdict, fmt.Errorf("planning: %w", err)
		}
		p.rec.EmitDur(trajectory.EventPlan, "planner", span, planDur, plan)
		emit(agent.Event{Kind: agent.EventPlan, Text: Render(plan)})

		reviewStart := time.Now()
		verdict := p.reviewer.Review(ctx, plan, pol)
		lastVerdict = verdict
		p.rec.EmitDur(trajectory.EventPlanReview, "reviewer", span, time.Since(reviewStart), verdict)
		emit(agent.Event{Kind: agent.EventPlanReview, Text: RenderVerdict(verdict)})

		if !verdict.Blocking() {
			return plan, verdict, nil
		}
		if attempt < p.maxRepan {
			emit(agent.Event{Kind: agent.EventInfo, Text: "plan has blocking issues; re-planning"})
			feedback = goal + "\n\nThe previous plan was rejected for: " + blockingList(verdict) +
				"\nProduce a corrected plan that resolves these."
		}
	}
	// Exhausted re-plans with blocking issues → signal fallback.
	return nil, lastVerdict, nil
}

// runGroup executes a group of tasks (concurrently if >1) and verifies each.
func (p *Pipeline) runGroup(ctx context.Context, layer int, group []Task, plan *Plan, clues string, results map[string]string, pol policy.RuntimePolicy, exec agent.TaskExecutor, span trajectory.Span, emit func(agent.Event)) {
	var mu sync.Mutex
	record := func(id, res string) {
		mu.Lock()
		results[id] = res
		mu.Unlock()
	}

	runOne := func(t Task) {
		subgoal := withClues(clues, p.buildSubgoal(t, plan, results))
		taskPol := taskPolicy(pol, t)
		taskSpan := trajectory.Span{TurnID: span.TurnID, StepID: t.ID, ParentID: span.SpanID, SpanID: trajectory.NewID(), TraceID: span.TraceID}

		emit(agent.Event{Kind: agent.EventInfo, Text: fmt.Sprintf("layer %d ▸ %s (%s)", layer, t.ID, t.Name)})
		out, err := exec.Execute(ctx, subgoal, taskPol, taskSpan, emit)
		if err != nil {
			out = "task error: " + err.Error()
		}
		t.Result = out
		record(t.ID, out)

		// Verification comparator + one bounded repair attempt.
		verifyStart := time.Now()
		v := p.verifier.Verify(ctx, t, pol)
		p.rec.EmitDur(trajectory.EventVerification, "verifier", taskSpan, time.Since(verifyStart), map[string]any{"task": t.ID, "passed": v.Passed, "reason": v.Reason})
		emit(agent.Event{Kind: agent.EventVerify, Text: fmt.Sprintf("%s: passed=%v — %s", t.ID, v.Passed, v.Reason)})
		if !v.Passed && pol.VerificationLevel == policy.VerifyStrict {
			repair := subgoal + "\n\nVerification failed: " + v.Reason + "\nFix the issue and verify again."
			if out2, err2 := exec.Execute(ctx, repair, taskPol, taskSpan, emit); err2 == nil {
				t.Result = out2
				record(t.ID, out2)
			}
		}
	}

	if len(group) == 1 {
		runOne(group[0])
		return
	}
	// Parallel group: the scheduler guarantees these are read-only, low-risk and
	// conflict-free, so concurrent execution is safe.
	emit(agent.Event{Kind: agent.EventInfo, Text: fmt.Sprintf("layer %d ▸ running %d tasks in parallel", layer, len(group))})
	var wg sync.WaitGroup
	for _, t := range group {
		wg.Add(1)
		go func(t Task) { defer wg.Done(); runOne(t) }(t)
	}
	wg.Wait()
}

// buildSubgoal composes the instruction for a task, including upstream results.
func (p *Pipeline) buildSubgoal(t Task, plan *Plan, results map[string]string) string {
	var b strings.Builder
	b.WriteString("Overall goal: " + plan.Goal + "\n\n")
	b.WriteString("Your sub-task: " + t.Objective + "\n")
	if t.ExpectedOutput != "" {
		b.WriteString("Expected output: " + t.ExpectedOutput + "\n")
	}
	if t.Verification != "" {
		b.WriteString("Verify by: " + t.Verification + "\n")
	}
	if len(t.DependsOn) > 0 {
		b.WriteString("\nContext from prior tasks:\n")
		for _, d := range t.DependsOn {
			if r, ok := results[d]; ok {
				b.WriteString(fmt.Sprintf("- %s: %s\n", d, truncate(r, 600)))
			}
		}
	}
	return b.String()
}

// synthesize composes the final answer from task results (keyed by task id, as
// filled in during scheduling — the plan's Task values are copies and are not
// mutated in place).
func (p *Pipeline) synthesize(ctx context.Context, goal string, plan *Plan, results map[string]string, emit func(agent.Event)) string {
	var b strings.Builder
	for _, t := range plan.Tasks {
		b.WriteString(fmt.Sprintf("### %s (%s)\n%s\n\n", t.ID, t.Name, truncate(results[t.ID], 800)))
	}
	emit(agent.Event{Kind: agent.EventPhase, Text: "synthesizing final report…"})
	var streamed bool
	resp, err := p.model.Complete(ctx, llm.Request{
		Temperature: 0.2,
		OnDelta: func(c llm.StreamChunk) {
			if c.Content != "" {
				streamed = true
				emit(agent.Event{Kind: agent.EventToken, Text: c.Content})
			}
		},
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: "Synthesize a concise final report for the user's goal from the sub-task results. State what was done and how it was verified. Be honest about anything unverified or failed."},
			{Role: llm.RoleUser, Content: "Goal: " + goal + "\n\nSub-task results:\n" + b.String()},
		},
	})
	_ = streamed
	if err != nil {
		return "Completed plan. Summary unavailable: " + err.Error()
	}
	return resp.Content
}

// taskPolicy derives a per-task policy: analysis tasks run read-only.
func taskPolicy(base policy.RuntimePolicy, t Task) policy.RuntimePolicy {
	p := base
	if t.Type == "read_analysis" && len(t.WriteSet) == 0 {
		p.ToolPolicy = policy.ToolReadOnly
	}
	// Bound each sub-agent's iterations to keep runs tractable.
	if p.MaxIterations > 12 {
		p.MaxIterations = 12
	}
	return p
}

func blockingList(v ReviewVerdict) string {
	var parts []string
	for _, i := range v.Issues {
		if i.Blocking {
			parts = append(parts, i.Message)
		}
	}
	return strings.Join(parts, "; ")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
