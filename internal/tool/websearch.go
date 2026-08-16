package tool

import (
	"context"
	"encoding/json"

	"pegasus/internal/knowledge"
)

// WebSearch exposes external knowledge search to the model. It is intentionally
// a STUB: external knowledge bases are not implemented yet. The tool is
// registered so the capability surface is stable; it returns a clear
// not-implemented message so the model routes around it.
type WebSearch struct{ src *knowledge.WebSearch }

func NewWebSearch(src *knowledge.WebSearch) *WebSearch { return &WebSearch{src: src} }

func (t *WebSearch) Name() string   { return "web_search" }
func (t *WebSearch) Mutating() bool { return false }
func (t *WebSearch) Description() string {
	return "Search external web/knowledge sources for information. " +
		"(Not implemented yet — reserved capability.)"
}
func (t *WebSearch) Schema() map[string]any {
	return objSchema(map[string]any{
		"query": strProp("The search query."),
	}, "query")
}

func (t *WebSearch) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Query string `json:"query"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	if _, err := t.src.Search(ctx, a.Query, 5); err != nil {
		return Result{
			IsError: true,
			Output:  "web_search is not implemented yet; rely on workspace tools and memory instead.",
		}, nil
	}
	return Result{Output: "web_search returned no results"}, nil
}
