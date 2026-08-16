// Package tool defines the Tool interface and Registry. Tools are the agent's
// actuators. Adding a new capability means implementing Tool and registering
// it — no changes to the agent loop. The Registry also implements the
// Tool-Exposure security layer by filtering which tools the model can see.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"pegasus/internal/llm"
)

// Result is the outcome of a tool invocation. Output is fed back to the model.
type Result struct {
	Output  string
	IsError bool
	// Meta carries structured details for the trajectory (e.g. exit code).
	Meta map[string]any
}

// Tool is the extension point for agent capabilities.
type Tool interface {
	// Name is the stable identifier exposed to the model.
	Name() string
	// Description tells the model when and how to use the tool.
	Description() string
	// Schema is a JSON Schema object describing the arguments.
	Schema() map[string]any
	// Mutating reports whether the tool can change state (write files, run
	// commands). Read-only tool policies hide mutating tools.
	Mutating() bool
	// Execute runs the tool with raw JSON arguments from the model.
	Execute(ctx context.Context, args json.RawMessage) (Result, error)
}

// Registry holds the available tools and exposes them under a policy.
type Registry struct {
	tools map[string]Tool
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register adds a tool, panicking on duplicate names (a programming error).
func (r *Registry) Register(t Tool) {
	if _, exists := r.tools[t.Name()]; exists {
		panic("tool already registered: " + t.Name())
	}
	r.tools[t.Name()] = t
}

// Get returns a tool by name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Specs returns model-facing tool specifications. When readOnly is true,
// mutating tools are hidden (Tool-Exposure layer).
func (r *Registry) Specs(readOnly bool) []llm.ToolSpec {
	names := make([]string, 0, len(r.tools))
	for name, t := range r.tools {
		if readOnly && t.Mutating() {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	specs := make([]llm.ToolSpec, 0, len(names))
	for _, name := range names {
		t := r.tools[name]
		specs = append(specs, llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.Schema(),
		})
	}
	return specs
}

// Names returns the sorted names of all registered tools.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.tools))
	for n := range r.tools {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// decodeArgs is a helper for tools to parse their JSON arguments.
func decodeArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}
