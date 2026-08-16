package knowledge

import (
	"context"
	"errors"
)

// ErrNotImplemented is returned by knowledge sources that are stubbed out.
var ErrNotImplemented = errors.New("not implemented")

// WebSearch is a placeholder external-knowledge Source. External knowledge
// bases are intentionally NOT implemented yet (design: "外部知识库暂时不实现,
// 保留 websearch 相关的函数未实现即可"). The interface and wiring exist so a
// real implementation can be dropped in without changing the Retriever.
type WebSearch struct {
	// Endpoint/APIKey would configure a real search backend.
	Endpoint string
	APIKey   string
}

// NewWebSearch constructs the stub source.
func NewWebSearch() *WebSearch { return &WebSearch{} }

func (w *WebSearch) Name() string { return "web" }

// Retrieve is intentionally unimplemented; it returns ErrNotImplemented so the
// Retriever can skip it gracefully.
func (w *WebSearch) Retrieve(ctx context.Context, query string, limit int) ([]Snippet, error) {
	return nil, ErrNotImplemented
}

// Search is the future entry point for web search. Unimplemented for now.
func (w *WebSearch) Search(ctx context.Context, query string, limit int) ([]Snippet, error) {
	// TODO: integrate a real web search / external knowledge base here.
	return nil, ErrNotImplemented
}
