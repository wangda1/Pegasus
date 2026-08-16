package knowledge

import "context"

// memorySource adapts a Store into a knowledge Source so the Retriever can pull
// from memory (or an ingested knowledge base) alongside external sources under
// one RAG abstraction.
type memorySource struct {
	store Store
	scope Scope  // restrict recall to this scope (empty = all)
	label string // origin label, e.g. "memory" or "kb:docs"
}

// NewMemorySource wraps a Store as a Source. scope may be empty to search all;
// label names the origin in retrieved snippets (e.g. "memory", "kb:docs").
func NewMemorySource(store Store, scope Scope, label string) Source {
	if label == "" {
		label = "memory"
	}
	return &memorySource{store: store, scope: scope, label: label}
}

func (m *memorySource) Name() string { return m.label }

func (m *memorySource) Retrieve(ctx context.Context, query string, limit int) ([]Snippet, error) {
	records, err := m.store.Recall(ctx, MemoryQuery{Text: query, Scope: m.scope, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Snippet, 0, len(records))
	for _, r := range records {
		out = append(out, Snippet{
			Content: r.Content,
			Origin:  m.label + ":" + string(r.Category),
			Score:   r.Confidence,
		})
	}
	return out, nil
}
