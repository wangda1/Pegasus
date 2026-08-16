package agent

import (
	"context"
	"encoding/json"
	"testing"

	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/permission"
	"pegasus/internal/policy"
	"pegasus/internal/router"
	"pegasus/internal/tool"
	"pegasus/internal/trajectory"
)

// scriptedModel is a mock llm.Model that returns queued responses in order,
// proving the Model interface is a real extension point (no network needed).
type scriptedModel struct {
	replies []llm.Response
	i       int
}

func (m *scriptedModel) Name() string { return "scripted" }
func (m *scriptedModel) Complete(context.Context, llm.Request) (*llm.Response, error) {
	r := m.replies[m.i]
	if m.i < len(m.replies)-1 {
		m.i++
	}
	return &r, nil
}

func TestFastPathLoopWithMockModel(t *testing.T) {
	doneArgs, _ := json.Marshal(map[string]string{"summary": "answered: a channel is a typed conduit"})
	model := &scriptedModel{replies: []llm.Response{
		{ // step 1: answer, then call task_done
			Content: "A channel is a typed conduit for goroutines.",
			ToolCalls: []llm.ToolCall{
				{ID: "c1", Name: tool.DoneToolName, Arguments: string(doneArgs)},
			},
			FinishReason: "tool_calls",
		},
	}}

	logger := plog.Discard()
	rec, err := trajectory.NewFileRecorder(t.TempDir(), logger)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()

	reg := tool.NewRegistry()
	reg.Register(tool.NewTaskDone())
	reg.Register(tool.NewReadFile(t.TempDir()))

	orch := New(Config{
		Model:    model,
		Registry: reg,
		Engine:   permission.NewLayered(permission.AutoApprover{}),
		Router:   router.New(nil, logger, true, 10), // nil model → heuristics
		Recorder: rec,
		Logger:   logger,
	})

	events, err := orch.Run(context.Background(), UserInput{Task: "what is a channel"})
	if err != nil {
		t.Fatal(err)
	}

	var routed, final string
	for e := range events {
		switch e.Kind {
		case EventRoute:
			routed = e.Text
		case EventFinal:
			final = e.Text
		}
	}
	if routed == "" {
		t.Error("expected a route event")
	}
	if final == "" {
		t.Fatal("expected a final event with the task_done summary")
	}
	if final != "answered: a channel is a typed conduit" {
		t.Errorf("unexpected final summary: %q", final)
	}
}

// ensure the router policy for fast path really is read-only (compile-time doc).
var _ = policy.ModeFastPath
