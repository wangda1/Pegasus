package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pegasus/internal/llm"
	"pegasus/internal/permission"
	"pegasus/internal/policy"
	"pegasus/internal/tool"
	"pegasus/internal/trajectory"
)

// react runs the core ReAct tool-calling loop over a State until the model
// calls task_done, answers without tools, or the iteration budget is exhausted.
// It records every ModelCall/ToolCall/Permission/Observation event. When stream
// is true, model content/reasoning is streamed live via Events; it must be
// false for concurrently-running agents (parallel plan groups) to avoid
// interleaved terminal output. It returns the final summary text.
func (o *Orchestrator) react(ctx context.Context, st *State, span trajectory.Span, emit func(Event), stream bool) (string, error) {
	readOnly := st.Policy.ReadOnly()
	specs := o.registry.Specs(readOnly)

	var lastAssistant string
	for st.Steps < st.Policy.MaxIterations {
		select {
		case <-ctx.Done():
			return lastAssistant, ctx.Err()
		default:
		}
		st.Steps++
		stepSpan := childSpan(span, fmt.Sprintf("step-%d", st.Steps))

		var streamed bool
		req := llm.Request{
			Messages:    st.Messages,
			Tools:       specs,
			Temperature: st.Policy.Temperature,
		}
		if stream {
			req.OnDelta = func(c llm.StreamChunk) {
				if c.Content != "" {
					streamed = true
					emit(Event{Kind: EventToken, Text: c.Content})
				}
				if c.Reasoning != "" {
					emit(Event{Kind: EventReasoning, Text: c.Reasoning})
				}
			}
		}
		modelStart := time.Now()
		resp, err := o.model.Complete(ctx, req)
		modelDur := time.Since(modelStart)
		if err != nil {
			o.rec.EmitDur(trajectory.EventError, "model", stepSpan, modelDur, map[string]any{"err": err.Error()})
			return lastAssistant, fmt.Errorf("model call: %w", err)
		}
		o.rec.EmitDur(trajectory.EventModelCall, "model", stepSpan, modelDur, map[string]any{
			"model":         resp.Model,
			"temperature":   st.Policy.Temperature,
			"finish_reason": resp.FinishReason,
			"tool_calls":    len(resp.ToolCalls),
			"usage":         resp.Usage,
		})

		if strings.TrimSpace(resp.Content) != "" {
			lastAssistant = resp.Content
			// Only emit the full text if it was NOT already streamed live, to
			// avoid duplicate output on the terminal.
			if !streamed {
				emit(Event{Kind: EventAssistant, Text: resp.Content})
			}
		}

		// No tool calls → the model has answered; treat as completion.
		if len(resp.ToolCalls) == 0 {
			return lastAssistant, nil
		}

		// Record the assistant turn (with its tool_calls) before tool results.
		st.Append(llm.Message{Role: llm.RoleAssistant, Content: resp.Content, ToolCalls: resp.ToolCalls})

		for _, tc := range resp.ToolCalls {
			summary, done := o.runToolCall(ctx, st, tc, stepSpan, emit)
			if done {
				return summary, nil
			}
		}
	}
	emit(Event{Kind: EventInfo, Text: fmt.Sprintf("reached max iterations (%d)", st.Policy.MaxIterations)})
	return lastAssistant, nil
}

// runToolCall authorizes and executes a single tool call, appends the result to
// the conversation, and reports whether it was the terminal task_done call.
func (o *Orchestrator) runToolCall(ctx context.Context, st *State, tc llm.ToolCall, span trajectory.Span, emit func(Event)) (summary string, done bool) {
	callSpan := childSpan(span, "tool-"+tc.Name)
	t, ok := o.registry.Get(tc.Name)
	if !ok {
		o.appendToolResult(st, tc, "error: unknown tool "+tc.Name)
		return "", false
	}

	args := json.RawMessage(tc.Arguments)

	// Permission layer (skip for the terminal done tool — it is inert). The
	// duration here includes any human approval wait, which is useful for
	// distinguishing engine cost from time-to-approve.
	if tc.Name != tool.DoneToolName {
		permStart := time.Now()
		decision := o.engine.Check(ctx, permission.Action{
			Tool: tc.Name, Args: args, Mutating: t.Mutating(),
		}, st.Policy)
		o.rec.EmitDur(trajectory.EventPermission, "permission", callSpan, time.Since(permStart), map[string]any{
			"tool":              tc.Name,
			"risk":              decision.Risk,
			"allow":             decision.Allow,
			"requires_approval": decision.RequiresApproval,
			"approved":          decision.Approved,
			"reason":            decision.Reason,
			"matched_rules":     decision.MatchedRules,
		})
		if !decision.Allow {
			emit(Event{Kind: EventPermission, Tool: tc.Name, Text: "blocked: " + decision.Reason,
				Detail: map[string]any{"risk": decision.Risk}})
			o.appendToolResult(st, tc, "permission denied: "+decision.Reason+
				". Do not retry this action; choose a safe alternative.")
			return "", false
		}
	}

	emit(Event{Kind: EventToolStart, Tool: tc.Name, Text: previewArgs(args)})
	o.rec.Emit(trajectory.EventToolCall, "tool", callSpan, map[string]any{
		"tool": tc.Name, "arguments": string(args),
	})

	execStart := time.Now()
	res, err := t.Execute(ctx, args)
	execDur := time.Since(execStart)
	if err != nil {
		res = tool.Result{IsError: true, Output: "tool error: " + err.Error()}
	}
	o.rec.EmitDur(trajectory.EventObservation, "tool", callSpan, execDur, map[string]any{
		"tool": tc.Name, "is_error": res.IsError, "meta": res.Meta,
		"output": truncate(res.Output, 2000),
	})
	emit(Event{Kind: EventToolEnd, Tool: tc.Name, Text: truncate(res.Output, 400),
		Detail: map[string]any{"is_error": res.IsError}})

	o.appendToolResult(st, tc, res.Output)

	if tc.Name == tool.DoneToolName {
		return res.Output, true
	}
	return "", false
}

func (o *Orchestrator) appendToolResult(st *State, tc llm.ToolCall, output string) {
	st.Append(llm.Message{
		Role:       llm.RoleTool,
		Content:    output,
		ToolCallID: tc.ID,
		Name:       tc.Name,
	})
}

// Execute implements the TaskExecutor interface used by the plan pipeline: it
// runs a single sub-goal to completion via the ReAct loop.
func (o *Orchestrator) Execute(ctx context.Context, subgoal string, pol policy.RuntimePolicy, span trajectory.Span, emit func(Event)) (string, error) {
	// Sub-agents do not stream inline: plan groups may run several concurrently,
	// and interleaved token output would be unreadable. Their tool events still
	// convey progress. RAG clues are recalled once up front (see recallClues) and
	// threaded into the sub-goal by the pipeline, so no per-sub-agent recall here.
	st := NewState(subgoal, subTaskPrompt+policyFooter(pol), pol)
	return o.react(ctx, st, span, emit, false)
}

func previewArgs(args json.RawMessage) string {
	s := string(args)
	return truncate(strings.ReplaceAll(s, "\n", " "), 200)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func childSpan(parent trajectory.Span, label string) trajectory.Span {
	return trajectory.Span{
		TurnID:   parent.TurnID,
		StepID:   label,
		ParentID: parent.SpanID,
		SpanID:   trajectory.NewID(),
		TraceID:  parent.TraceID,
	}
}
