package knowledge

import (
	"context"
	"errors"
	"sort"

	plog "pegasus/internal/log"
)

// Retriever is the RAG entry point: it fans out a query across knowledge Sources
// and merges the results. It is itself an interface so the whole retrieval
// strategy can be swapped (e.g. for a reranking or vector pipeline).
type Retriever interface {
	Retrieve(ctx context.Context, query string, limit int) ([]Snippet, error)
}

// FanOutRetriever queries every configured Source and merges snippets by score.
// Sources returning ErrNotImplemented (e.g. the web-search stub) are skipped.
type FanOutRetriever struct {
	sources []Source
	log     *plog.Logger
}

// NewRetriever builds a retriever over the given sources.
func NewRetriever(logger *plog.Logger, sources ...Source) *FanOutRetriever {
	return &FanOutRetriever{sources: sources, log: logger.Component("rag")}
}

// Retrieve gathers up to limit snippets across all sources, best-scored first.
func (r *FanOutRetriever) Retrieve(ctx context.Context, query string, limit int) ([]Snippet, error) {
	if limit <= 0 {
		limit = 5
	}
	var merged []Snippet
	for _, src := range r.sources {
		snips, err := src.Retrieve(ctx, query, limit)
		if err != nil {
			if errors.Is(err, ErrNotImplemented) {
				continue // stubbed source; skip silently
			}
			r.log.Warn("source retrieve failed", "source", src.Name(), "err", err)
			continue
		}
		merged = append(merged, snips...)
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].Score > merged[j].Score })
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged, nil
}
