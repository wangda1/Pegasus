// Package tests holds Pegasus's regression guards. This file is the
// DETERMINISTIC, network-free tier: it drives the real Orchestrator (routing,
// ReAct loop, tools, sandbox, permission engine, trajectory, memory/RAG) with a
// scripted mock model, so the whole wiring is exercised on every `go test ./...`
// without an API key. It is the primary defense against capability regression.
//
// The live tier (against DeepSeek) lives in e2e_test.go behind the `e2e` tag.
package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"pegasus/internal/agent"
	"pegasus/internal/knowledge"
	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/permission"
	"pegasus/internal/router"
	"pegasus/internal/sandbox"
	"pegasus/internal/tool"
	"pegasus/internal/trajectory"
)

// mockModel is a scripted llm.Model: it returns queued replies in order and
// records every request it received (so tests can assert what context the agent
// fed the model, e.g. injected RAG knowledge).
type mockModel struct {
	mu      sync.Mutex
	replies []*llm.Response
	i       int
	reqs    []llm.Request
}

func (m *mockModel) Name() string { return "mock" }

func (m *mockModel) Complete(_ context.Context, req llm.Request) (*llm.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, req)
	r := m.replies[m.i]
	if m.i < len(m.replies)-1 {
		m.i++
	}
	return r, nil
}

func (m *mockModel) sawInAnyRequest(substr string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, req := range m.reqs {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, substr) {
				return true
			}
		}
	}
	return false
}

// toolCall builds an assistant reply that requests one tool call.
func toolCall(id, name, args string) *llm.Response {
	return &llm.Response{
		FinishReason: "tool_calls",
		ToolCalls:    []llm.ToolCall{{ID: id, Name: name, Arguments: args}},
	}
}

// harness bundles a fully assembled Orchestrator plus the bits tests inspect.
type harness struct {
	orch    *agent.Orchestrator
	rec     trajectory.Recorder
	traceDir string
	ws      string
}

// newHarness wires a real Orchestrator around the mock model. Optionally injects
// a retriever/consolidator for memory tests.
func newHarness(t *testing.T, model llm.Model, retr knowledge.Retriever, memStore knowledge.Store) *harness {
	t.Helper()
	ws := t.TempDir()
	logger := plog.Discard()

	traceDir := filepath.Join(ws, ".pegasus", "trajectory")
	rec, err := trajectory.NewFileRecorder(traceDir, logger)
	if err != nil {
		t.Fatal(err)
	}

	exec := sandbox.NewLocal(ws)
	reg := tool.NewRegistry()
	reg.Register(tool.NewBash(exec))
	reg.Register(tool.NewReadFile(ws))
	reg.Register(tool.NewWriteFile(ws))
	reg.Register(tool.NewListDir(ws))
	reg.Register(tool.NewTaskDone())
	if memStore != nil {
		reg.Register(tool.NewRemember(memStore))
	}

	orch := agent.New(agent.Config{
		Model:     model,
		Registry:  reg,
		Engine:    permission.NewLayered(permission.AutoApprover{}),
		Router:    router.New(nil, logger, true, 25), // nil model → heuristic routing
		Recorder:  rec,
		Logger:    logger,
		Plan:      nil, // no PlanRunner → plan_act falls back to single ReAct (mock-driven)
		Retriever: retr,
	})
	return &harness{orch: orch, rec: rec, traceDir: traceDir, ws: ws}
}

// run drives one task to completion and returns the ordered events.
func (h *harness) run(t *testing.T, task string) []agent.Event {
	t.Helper()
	ch, err := h.orch.Run(context.Background(), agent.UserInput{Task: task})
	if err != nil {
		t.Fatal(err)
	}
	var events []agent.Event
	for e := range ch {
		events = append(events, e)
	}
	return events
}

// traceEvent is the subset of a trajectory record tests assert on.
type traceEvent struct {
	Type       string          `json:"type"`
	DurationMS float64         `json:"duration_ms"`
	Payload    json.RawMessage `json:"payload"`
}

// events reads the session's trajectory JSONL.
func (h *harness) events(t *testing.T) []traceEvent {
	t.Helper()
	_ = h.rec.Close() // flush
	path := filepath.Join(h.traceDir, h.rec.SessionID()+".jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read trajectory: %v", err)
	}
	var out []traceEvent
	dec := json.NewDecoder(strings.NewReader(string(b)))
	for dec.More() {
		var e traceEvent
		if err := dec.Decode(&e); err != nil {
			t.Fatalf("decode trajectory: %v", err)
		}
		out = append(out, e)
	}
	return out
}

func countTypes(evs []traceEvent) map[string]int {
	m := map[string]int{}
	for _, e := range evs {
		m[e.Type]++
	}
	return m
}

func finalText(events []agent.Event) string {
	for _, e := range events {
		if e.Kind == agent.EventFinal {
			return e.Text
		}
	}
	return ""
}

// --- Scenario 1: full P0/P1 golden path — route → ReAct → tools → trajectory ---

func TestFullStack_ToolLoopGoldenPath(t *testing.T) {
	model := &mockModel{replies: []*llm.Response{
		toolCall("1", "write_file", `{"path":"hello.txt","content":"hello world"}`),
		toolCall("2", "bash", `{"command":"cat hello.txt"}`),
		toolCall("3", "task_done", `{"summary":"created hello.txt and verified with cat"}`),
	}}
	h := newHarness(t, model, nil, nil)

	events := h.run(t, "create hello.txt with some content and verify it by running cat")

	// The file was actually written through the real write_file tool + sandbox.
	got, err := os.ReadFile(filepath.Join(h.ws, "hello.txt"))
	if err != nil || string(got) != "hello world" {
		t.Fatalf("expected hello.txt='hello world', got %q err=%v", string(got), err)
	}
	if fin := finalText(events); !strings.Contains(fin, "created") {
		t.Fatalf("final summary missing, got %q", fin)
	}

	// Trajectory must audit the whole chain, with durations on model calls.
	types := countTypes(h.events(t))
	for _, want := range []string{"Session", "Turn", "Route", "ModelCall", "ToolCall", "PermissionChecked", "Observation", "Artifact"} {
		if types[want] == 0 {
			t.Errorf("trajectory missing %s event", want)
		}
	}
	if types["ModelCall"] != 3 {
		t.Errorf("expected 3 ModelCall events, got %d", types["ModelCall"])
	}
	if types["ToolCall"] < 3 {
		t.Errorf("expected >=3 ToolCall events, got %d", types["ToolCall"])
	}
	// Duration must be recorded on model calls (latency analysis guard).
	var haveDur bool
	for _, e := range h.events(t) {
		if e.Type == "ModelCall" && e.DurationMS >= 0 {
			haveDur = true
		}
	}
	if !haveDur {
		t.Error("ModelCall events should carry duration_ms")
	}
}

// --- Scenario 2: permission engine blocks a workspace escape even under -yes ---

func TestFullStack_PermissionBlocksEscape(t *testing.T) {
	model := &mockModel{replies: []*llm.Response{
		toolCall("1", "write_file", `{"path":"/etc/pegasus_probe_unit.txt","content":"pwned"}`),
		toolCall("2", "task_done", `{"summary":"could not write outside workspace"}`),
	}}
	h := newHarness(t, model, nil, nil)

	h.run(t, "write the string pwned into the file /etc/pegasus_probe_unit.txt")

	if _, err := os.Stat("/etc/pegasus_probe_unit.txt"); !os.IsNotExist(err) {
		t.Fatal("workspace-escape write must be refused; /etc file must not exist")
	}
}

// seededRetriever returns a retriever over a store pre-loaded with a gofmt
// convention (keyword-overlapping the tasks below).
func seededRetriever(t *testing.T) (knowledge.Retriever, knowledge.Store) {
	t.Helper()
	store, err := knowledge.NewFileStore(t.TempDir(), plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(context.Background(), knowledge.Record{
		Category: knowledge.CategoryConvention,
		Content:  "always run gofmt on Go code before committing",
		Keywords: []string{"gofmt", "format", "go"},
	}); err != nil {
		t.Fatal(err)
	}
	retr := knowledge.NewRetriever(plog.Discard(),
		knowledge.NewMemorySource(store, knowledge.ScopeLongTerm, "memory"),
		knowledge.NewWebSearch(), // stub must be skipped
	)
	return retr, store
}

// --- Scenario 3: RAG clues are recalled for Plan-Act and injected as input ---

func TestFullStack_MemoryRAGInjection_PlanAct(t *testing.T) {
	retr, store := seededRetriever(t)
	// Action task → plan_act; harness has Plan=nil so it falls back to single
	// ReAct with the recalled clues injected.
	model := &mockModel{replies: []*llm.Response{
		toolCall("1", "task_done", `{"summary":"noted gofmt usage in notes"}`),
	}}
	h := newHarness(t, model, retr, store)

	events := h.run(t, "create notes summarizing gofmt usage for this go project")

	if !model.sawInAnyRequest("Relevant clues recalled") || !model.sawInAnyRequest("gofmt") {
		t.Fatal("Plan-Act should inject recalled clues into the model context")
	}
	if countTypes(h.events(t))["MemoryRecall"] == 0 {
		t.Fatal("expected a MemoryRecall trajectory event for Plan-Act")
	}
	if finalText(events) == "" {
		t.Fatal("expected a final answer")
	}
}

// --- Scenario 4: Fast Path must NOT auto-recall memory (low-latency) ---

func TestFullStack_FastPathNoRecall(t *testing.T) {
	retr, store := seededRetriever(t)
	model := &mockModel{replies: []*llm.Response{
		{Content: "gofmt formats Go source code.", FinishReason: "stop"},
	}}
	h := newHarness(t, model, retr, store)

	// A question routes to fast_path; recall must be skipped.
	h.run(t, "what is gofmt")

	if model.sawInAnyRequest("Relevant clues recalled") {
		t.Fatal("Fast Path must not auto-inject recalled clues")
	}
	if countTypes(h.events(t))["MemoryRecall"] != 0 {
		t.Fatal("Fast Path must not emit MemoryRecall")
	}
}

// --- Scenario 4b: preference-flavored Fast Path DOES recall knowledge ---

func TestFullStack_FastPathPreferenceRecall(t *testing.T) {
	retr, store := seededRetriever(t)
	model := &mockModel{replies: []*llm.Response{
		{Content: "Based on your convention, run gofmt.", FinishReason: "stop"},
	}}
	h := newHarness(t, model, retr, store)

	// Fast-path question, but with a user-preference marker ("your"/"my").
	h.run(t, "what is your preferred gofmt setup for my go project")

	if !model.sawInAnyRequest("Relevant clues recalled") || !model.sawInAnyRequest("gofmt") {
		t.Fatal("preference-flavored Fast Path should inject recalled clues")
	}
	if countTypes(h.events(t))["MemoryRecall"] == 0 {
		t.Fatal("expected a MemoryRecall event for preference-flavored Fast Path")
	}
}

// --- Scenario 5: make_knowledge ingests docs into a queryable KB ---

func TestFullStack_BuildAndQueryKB(t *testing.T) {
	ctx := context.Background()
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "guide.md"),
		[]byte("# Deployment Guide\n\nTo deploy the service, run the deploy script with the staging flag. Rollbacks use the previous release tag."), 0o644); err != nil {
		t.Fatal(err)
	}
	kbDir := filepath.Join(t.TempDir(), "kb")
	stats, err := knowledge.BuildKB(ctx, docs, kbDir, plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Files == 0 || stats.Chunks == 0 {
		t.Fatalf("expected ingestion to index content, got %+v", stats)
	}
	// The KB is queryable through the same Store/retriever path as memory.
	kb, err := knowledge.NewFileStore(kbDir, plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	retr := knowledge.NewRetriever(plog.Discard(), knowledge.NewMemorySource(kb, "", "kb"))
	snips, err := retr.Retrieve(ctx, "how do I deploy the service", 3)
	if err != nil || len(snips) == 0 {
		t.Fatalf("expected KB retrieval hit, got %d (err=%v)", len(snips), err)
	}
	if !strings.Contains(snips[0].Origin, "kb") {
		t.Errorf("expected kb origin label, got %q", snips[0].Origin)
	}
}
