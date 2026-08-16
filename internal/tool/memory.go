package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"pegasus/internal/knowledge"
)

// Memory tools let the agent read and write its own knowledge store (RAG in
// loop). They are marked non-mutating on purpose: memory is the agent's internal
// knowledge, not a user-facing side effect, so it needs no approval and stays
// available even under a read-only tool policy.

// Remember stores a durable memory the agent has learned.
type Remember struct{ store knowledge.Store }

func NewRemember(store knowledge.Store) *Remember { return &Remember{store: store} }

func (t *Remember) Name() string   { return "remember" }
func (t *Remember) Mutating() bool { return false }
func (t *Remember) Description() string {
	return "Persist a durable, reusable memory (a project convention, user " +
		"preference, effective solution, failure mode, or stable fact) for use " +
		"in future tasks. Do NOT store secrets or ephemeral task details."
}
func (t *Remember) Schema() map[string]any {
	return objSchema(map[string]any{
		"content": strProp("A concise, self-contained statement to remember."),
		"category": map[string]any{
			"type":        "string",
			"enum":        []string{"preference", "convention", "solution", "failure", "fact"},
			"description": "Which knowledge category this belongs to.",
		},
		"keywords": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Optional keywords to aid future retrieval.",
		},
	}, "content", "category")
}

func (t *Remember) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Content  string   `json:"content"`
		Category string   `json:"category"`
		Keywords []string `json:"keywords"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	if strings.TrimSpace(a.Content) == "" {
		return Result{IsError: true, Output: "content must not be empty"}, nil
	}
	rec, err := t.store.Save(ctx, knowledge.Record{
		Scope:       knowledge.ScopeLongTerm,
		Category:    knowledge.Category(a.Category),
		Content:     a.Content,
		Keywords:    a.Keywords,
		SourceTrace: "tool:remember",
		Confidence:  0.7,
	})
	if err != nil {
		return errResult(err), nil
	}
	return Result{
		Output: fmt.Sprintf("remembered [%s]: %s", rec.Category, rec.Content),
		Meta:   map[string]any{"id": rec.ID, "category": string(rec.Category)},
	}, nil
}

// MemorySearch recalls relevant knowledge via the RAG retriever (memory now,
// external sources when implemented).
type MemorySearch struct{ retriever knowledge.Retriever }

func NewMemorySearch(r knowledge.Retriever) *MemorySearch { return &MemorySearch{retriever: r} }

func (t *MemorySearch) Name() string   { return "memory_search" }
func (t *MemorySearch) Mutating() bool { return false }
func (t *MemorySearch) Description() string {
	return "Search the agent's knowledge (past conventions, preferences, " +
		"solutions, facts) for information relevant to a query."
}
func (t *MemorySearch) Schema() map[string]any {
	return objSchema(map[string]any{
		"query": strProp("What to look for in memory."),
		"limit": map[string]any{"type": "integer", "description": "Max results (default 5)."},
	}, "query")
}

func (t *MemorySearch) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	snips, err := t.retriever.Retrieve(ctx, a.Query, a.Limit)
	if err != nil {
		return errResult(err), nil
	}
	if len(snips) == 0 {
		return Result{Output: "no relevant memory found"}, nil
	}
	var b strings.Builder
	for i, s := range snips {
		b.WriteString(fmt.Sprintf("%d. (%s) %s\n", i+1, s.Origin, s.Content))
	}
	return Result{Output: strings.TrimRight(b.String(), "\n"), Meta: map[string]any{"count": len(snips)}}, nil
}
