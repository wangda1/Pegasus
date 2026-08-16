// Package llm defines a provider-agnostic chat model abstraction. New backends
// (OpenAI, Anthropic, a local mock, ...) only need to implement the Model
// interface; the rest of the agent depends solely on these types.
package llm

import "context"

// Role constants for chat messages.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Message is a single entry in a chat conversation.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`  // assistant → requested tool calls
	ToolCallID string     `json:"tool_call_id,omitempty"` // tool → which call this answers
	Name       string     `json:"name,omitempty"`         // tool name for tool messages
}

// ToolSpec advertises a callable tool to the model using JSON Schema params.
type ToolSpec struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object describing the tool arguments.
	Parameters map[string]any
}

// ToolCall is a model's request to invoke a tool.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // raw JSON string as emitted by the model
}

// StreamChunk is an incremental delta delivered during streaming.
type StreamChunk struct {
	Content   string // natural-language content delta
	Reasoning string // reasoning/thinking delta (DeepSeek reasoning_content)
}

// Request is a single chat-completion request.
type Request struct {
	Messages    []Message
	Tools       []ToolSpec
	Temperature float64
	// ReasoningEffort maps to DeepSeek's reasoning_effort (low|medium|high).
	// Empty means the provider default.
	ReasoningEffort string
	// JSONObject forces a JSON object response (response_format) when true.
	JSONObject bool
	// OnDelta, when non-nil, requests server-side streaming: the provider calls
	// it for each token delta as it arrives. The full assembled Response is
	// still returned when the stream completes. Providers that cannot stream may
	// ignore it and return the whole response at once.
	OnDelta func(StreamChunk)
}

// Usage reports token accounting for a completion.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Response is the model's reply to a Request.
type Response struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
	Model        string
}

// Model is the extension point for chat LLM providers.
type Model interface {
	// Name returns the concrete model identifier (for trajectory records).
	Name() string
	// Complete performs one chat completion.
	Complete(ctx context.Context, req Request) (*Response, error)
}
