package agent

import "pegasus/internal/policy"

// EventKind enumerates streamed events surfaced to the CLI/user.
type EventKind string

const (
	EventRoute      EventKind = "route"       // routing decision made
	EventAssistant  EventKind = "assistant"   // model natural-language output (full)
	EventToken      EventKind = "token"       // streamed content delta (live)
	EventReasoning  EventKind = "reasoning"   // streamed reasoning/thinking delta (live)
	EventPhase      EventKind = "phase"       // a long-running phase started (routing/planning/…)
	EventPlan       EventKind = "plan"        // a plan was produced
	EventPlanReview EventKind = "plan_review" // plan review verdict
	EventToolStart  EventKind = "tool_start"  // about to run a tool
	EventToolEnd    EventKind = "tool_end"    // tool finished
	EventPermission EventKind = "permission"  // permission decision (esp. denials)
	EventVerify     EventKind = "verify"      // verification verdict
	EventFinal      EventKind = "final"       // final answer/summary
	EventError      EventKind = "error"       // unrecoverable error
	EventInfo       EventKind = "info"        // misc progress note
)

// Event is a single item on the agent's output stream.
type Event struct {
	Kind    EventKind
	Text    string
	Tool    string
	Detail  map[string]any
	Policy  *policy.RuntimePolicy
}

// UserInput is a task submitted to the agent.
type UserInput struct {
	Task string
}
