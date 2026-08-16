package agent

import (
	"pegasus/internal/llm"
	"pegasus/internal/policy"
)

// State is the agent's short-term memory for a single task: the goal, the
// running message history, and the governing policy. It can be compressed but
// must retain the goal and key decisions.
type State struct {
	Goal     string
	Policy   policy.RuntimePolicy
	Messages []llm.Message
	// Steps counts completed ReAct iterations.
	Steps int
}

// NewState seeds a conversation with a system prompt and the user goal.
func NewState(goal, systemPrompt string, pol policy.RuntimePolicy) *State {
	return &State{
		Goal:   goal,
		Policy: pol,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: systemPrompt},
			{Role: llm.RoleUser, Content: goal},
		},
	}
}

// Append adds a message to the history.
func (s *State) Append(m llm.Message) { s.Messages = append(s.Messages, m) }
