package tool

import (
	"context"
	"encoding/json"
)

// TaskDone is a terminal tool the model calls to signal completion. Its output
// is the final summary. The agent loop watches for this tool to stop iterating.
type TaskDone struct{}

// DoneToolName is the reserved name the loop checks against.
const DoneToolName = "task_done"

func NewTaskDone() *TaskDone { return &TaskDone{} }

func (t *TaskDone) Name() string   { return DoneToolName }
func (t *TaskDone) Mutating() bool { return false }
func (t *TaskDone) Description() string {
	return "Call this when the task is complete. Provide a concise summary of " +
		"what was done and how it was verified."
}
func (t *TaskDone) Schema() map[string]any {
	return objSchema(map[string]any{
		"summary": strProp("Summary of the outcome and verification evidence."),
	}, "summary")
}

func (t *TaskDone) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Summary string `json:"summary"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	return Result{Output: a.Summary, Meta: map[string]any{"summary": a.Summary}}, nil
}
