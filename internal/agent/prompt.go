package agent

import (
	"fmt"

	"pegasus/internal/policy"
)

// basePrompt is shared guidance for the code agent persona.
const basePrompt = `You are Pegasus, a disciplined code agent operating inside a sandboxed workspace.

Principles:
- Bold hypotheses, careful verification: explore freely, but every change must be justified and verified.
- Prefer the smallest change that solves the task.
- Use tools to inspect the workspace before assuming its contents.
- After making changes, verify them (build, run, or test) using the bash tool.
- Never touch paths outside the workspace. Never run destructive or irreversible commands.
- When the task is complete, call the task_done tool with a concise summary AND the verification evidence.

You have access to tools. Think step by step, call one or more tools, observe results, then continue.`

// fastPrompt is used for the Fast Path (read-only Q&A / trivial tasks).
const fastPrompt = basePrompt + `

This task was routed to the FAST PATH: it should be answerable directly or with
a couple of read-only tool calls. Do not over-engineer. Answer concisely, then
call task_done.`

// planActPrompt is used for a single-agent Plan-Act ReAct run.
const planActPrompt = basePrompt + `

This task was routed to PLAN-ACT: it likely requires multiple steps that change
files and run commands. Work methodically: understand, change, verify, then
call task_done with the evidence that it works.`

// subTaskPrompt is used when executing one node of a structured plan.
const subTaskPrompt = basePrompt + `

You are executing ONE sub-task of a larger plan. Focus only on this sub-task's
objective. When it is achieved and verified, call task_done summarizing what you
did and how it was checked.`

// systemPromptFor returns the appropriate prompt and appends the active policy
// so the model knows its execution constraints.
func systemPromptFor(mode policy.AgentMode, pol policy.RuntimePolicy) string {
	var p string
	switch mode {
	case policy.ModeFastPath:
		p = fastPrompt
	default:
		p = planActPrompt
	}
	return p + policyFooter(pol)
}

func policyFooter(pol policy.RuntimePolicy) string {
	return fmt.Sprintf("\n\n[Runtime policy] tool_policy=%s approval=%s verification=%s max_iterations=%d.",
		pol.ToolPolicy, pol.ApprovalPolicy, pol.VerificationLevel, pol.MaxIterations)
}
