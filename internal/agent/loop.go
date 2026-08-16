// Package agent wires the runtime together: it routes a task to a RuntimePolicy,
// then drives either a Fast-Path ReAct loop or a Plan-Act pipeline, emitting a
// stream of Events and recording a full trajectory.
package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pegasus/internal/knowledge"
	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/permission"
	"pegasus/internal/policy"
	"pegasus/internal/router"
	"pegasus/internal/tool"
	"pegasus/internal/trajectory"
)

// Loop is the top-level agent entry point (design doc: AgentLoop).
type Loop interface {
	Run(ctx context.Context, input UserInput) (<-chan Event, error)
}

// TaskExecutor runs a single sub-goal to completion via the ReAct loop. The
// Plan-Act pipeline uses it to execute individual plan nodes.
type TaskExecutor interface {
	Execute(ctx context.Context, subgoal string, pol policy.RuntimePolicy, span trajectory.Span, emit func(Event)) (string, error)
}

// PlanRunner is the Plan-Act pipeline (planner → review → schedule → verify).
// It is optional; when nil, Plan-Act falls back to a single ReAct agent. clues
// carries the top-N RAG memory/KB clues retrieved at task start (may be empty).
type PlanRunner interface {
	Run(ctx context.Context, goal, clues string, pol policy.RuntimePolicy, exec TaskExecutor, span trajectory.Span, emit func(Event)) (string, error)
}

// Orchestrator is the default Loop implementation.
type Orchestrator struct {
	model     llm.Model
	registry  *tool.Registry
	engine    permission.Engine
	router    router.Router
	rec       trajectory.Recorder
	log       *plog.Logger
	plan      PlanRunner // optional
	retriever knowledge.Retriever    // optional: RAG recall for context injection
	consol    *knowledge.Consolidator // optional: post-task memory consolidation
	maint     *knowledge.Maintainer   // optional: background memory maintenance
	topN      int                     // number of RAG clues to retrieve for Plan-Act
	tempOverride float64              // when >0, overrides per-mode temperature
}

// Config bundles the orchestrator dependencies.
type Config struct {
	Model      llm.Model
	Registry   *tool.Registry
	Engine     permission.Engine
	Router     router.Router
	Recorder   trajectory.Recorder
	Logger     *plog.Logger
	Plan       PlanRunner
	Retriever  knowledge.Retriever
	Consolidator *knowledge.Consolidator
	Maintainer   *knowledge.Maintainer
	TopN         int
	Temperature  float64
}

// New constructs an Orchestrator.
func New(c Config) *Orchestrator {
	topN := c.TopN
	if topN <= 0 {
		topN = 5
	}
	return &Orchestrator{
		model:        c.Model,
		registry:     c.Registry,
		engine:       c.Engine,
		router:       c.Router,
		rec:          c.Recorder,
		log:          c.Logger.Component("agent"),
		plan:         c.Plan,
		retriever:    c.Retriever,
		consol:       c.Consolidator,
		maint:        c.Maintainer,
		topN:         topN,
		tempOverride: c.Temperature,
	}
}

// Run implements Loop. It returns a channel of Events closed when the task ends.
func (o *Orchestrator) Run(ctx context.Context, input UserInput) (<-chan Event, error) {
	ch := make(chan Event, 32)
	go func() {
		defer close(ch)
		emit := func(e Event) {
			select {
			case ch <- e:
			case <-ctx.Done():
			}
		}
		o.runTask(ctx, input.Task, emit)
	}()
	return ch, nil
}

// runTask performs routing then dispatches to the chosen mode.
func (o *Orchestrator) runTask(ctx context.Context, task string, emit func(Event)) {
	turnSpan := trajectory.Span{
		TurnID:  trajectory.NewID(),
		SpanID:  trajectory.NewID(),
		TraceID: o.rec.SessionID(),
	}
	turnStart := time.Now()
	o.rec.Emit(trajectory.EventTurn, "runtime", turnSpan, map[string]any{"task": task})

	emit(Event{Kind: EventPhase, Text: "routing (classifying task)…"})
	routeStart := time.Now()
	pol, err := o.router.Classify(ctx, task)
	routeDur := time.Since(routeStart)
	if err != nil {
		emit(Event{Kind: EventError, Text: "routing failed: " + err.Error()})
		return
	}
	// Apply a configured temperature override (e.g. from the config file).
	if o.tempOverride > 0 {
		pol.Temperature = o.tempOverride
	}
	o.rec.EmitDur(trajectory.EventRoute, "router", turnSpan, routeDur, map[string]any{
		"mode": pol.Mode, "temperature": pol.Temperature, "tool_policy": pol.ToolPolicy,
		"approval": pol.ApprovalPolicy, "verification": pol.VerificationLevel, "rationale": pol.Rationale,
	})
	p := pol
	emit(Event{Kind: EventRoute, Text: fmt.Sprintf("mode=%s — %s", pol.Mode, pol.Rationale), Policy: &p})

	// Retrieve top-N memory/KB clues when the policy asks for it: always for
	// Plan-Act, and for preference-flavored Fast-Path tasks (e.g. "你的"/"yours").
	var clues string
	if pol.RetrieveKnowledge {
		clues = o.recallClues(ctx, task, turnSpan, emit)
	}

	var summary string
	switch pol.Mode {
	case policy.ModeFastPath:
		st := NewState(task, systemPromptFor(policy.ModeFastPath, pol), pol)
		o.prependClues(st, clues) // no-op when clues empty
		summary, err = o.react(ctx, st, turnSpan, emit, true)
	default:
		summary, err = o.runPlanAct(ctx, task, clues, pol, turnSpan, emit)
	}

	if err != nil {
		o.rec.EmitDur(trajectory.EventError, "agent", turnSpan, time.Since(turnStart), map[string]any{"err": err.Error()})
		emit(Event{Kind: EventError, Text: err.Error()})
		return
	}
	// DurationMS on the final Artifact is the total wall-clock for the turn.
	o.rec.EmitDur(trajectory.EventArtifact, "agent", turnSpan, time.Since(turnStart), map[string]any{"summary": summary})
	emit(Event{Kind: EventFinal, Text: summary})

	// After each round, distill durable knowledge into long-term memory.
	o.consolidate(ctx, task, summary, turnSpan, emit)
}

// recallClues retrieves the top-N relevant memory/KB clues for a Plan-Act goal,
// records a MemoryRecall event, and returns them formatted as a context block
// (empty string if none / no retriever). This is the "首先检索 memory 页表, 找出
// top-n 相关线索作为输入" step — done once, at the start of a Plan-Act task.
func (o *Orchestrator) recallClues(ctx context.Context, query string, span trajectory.Span, emit func(Event)) string {
	if o.retriever == nil {
		return ""
	}
	snips, err := o.retriever.Retrieve(ctx, query, o.topN)
	if err != nil || len(snips) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Relevant clues recalled from memory / knowledge base (use if helpful, otherwise ignore):\n")
	for i, s := range snips {
		b.WriteString(fmt.Sprintf("%d. (%s) %s\n", i+1, s.Origin, s.Content))
	}
	o.rec.Emit(trajectory.EventMemoryRecall, "memory", span, map[string]any{"count": len(snips), "topn": o.topN, "query": truncate(query, 200)})
	emit(Event{Kind: EventInfo, Text: fmt.Sprintf("recalled %d clue(s) from memory/KB (top-%d)", len(snips), o.topN)})
	return b.String()
}

// consolidate distills the finished round into long-term memory and nudges the
// background maintainer. No-op without a consolidator.
func (o *Orchestrator) consolidate(ctx context.Context, task, summary string, span trajectory.Span, emit func(Event)) {
	if o.consol == nil || strings.TrimSpace(summary) == "" {
		return
	}
	emit(Event{Kind: EventPhase, Text: "consolidating memory…"})
	start := time.Now()
	saved, err := o.consol.Consolidate(ctx, knowledge.SessionDigest{
		SessionID: o.rec.SessionID(), Task: task, Summary: summary,
	})
	if err != nil {
		o.rec.Emit(trajectory.EventError, "memory", span, map[string]any{"err": err.Error()})
		emit(Event{Kind: EventInfo, Text: "memory consolidation skipped: " + err.Error()})
		return
	}
	o.rec.EmitDur(trajectory.EventMemoryConsolidate, "memory", span, time.Since(start), map[string]any{"stored": len(saved)})
	if len(saved) > 0 {
		emit(Event{Kind: EventInfo, Text: fmt.Sprintf("memory: stored %d knowledge item(s)", len(saved))})
	}
	if o.maint != nil {
		o.maint.Notify()
	}
}

// runPlanAct uses the structured Plan-Act pipeline when available, otherwise a
// single ReAct agent primed with a plan-oriented prompt.
func (o *Orchestrator) runPlanAct(ctx context.Context, task, clues string, pol policy.RuntimePolicy, span trajectory.Span, emit func(Event)) (string, error) {
	if o.plan != nil {
		return o.plan.Run(ctx, task, clues, pol, o, span, emit)
	}
	// Fallback single-agent ReAct: prepend the clues as a system message.
	st := NewState(task, systemPromptFor(policy.ModePlanAct, pol), pol)
	o.prependClues(st, clues)
	return o.react(ctx, st, span, emit, true)
}

// prependClues inserts recalled RAG clues as a system message right after the
// base system prompt. No-op when clues is empty.
func (o *Orchestrator) prependClues(st *State, clues string) {
	if strings.TrimSpace(clues) == "" {
		return
	}
	kmsg := llm.Message{Role: llm.RoleSystem, Content: clues}
	rest := append([]llm.Message{}, st.Messages[1:]...)
	st.Messages = append([]llm.Message{st.Messages[0], kmsg}, rest...)
}
