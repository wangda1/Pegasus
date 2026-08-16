// Package knowledge implements the RAG + Memory subsystem (design doc P3).
//
// Everything the agent can draw on is modeled as knowledge: durable Memory
// (short- and long-term, structured by category) plus external material (web
// search, not yet implemented). Retrieval fans out across pluggable Sources.
//
// The design is interface-first so a file-backed store today can be replaced by
// a vector database later without touching callers.
package knowledge

import (
	"context"
	"time"
)

// Scope separates within-task working memory from cross-task durable memory.
type Scope string

const (
	// ScopeShortTerm serves the current task; it lives in memory and is not
	// persisted unless consolidation promotes it.
	ScopeShortTerm Scope = "short_term"
	// ScopeLongTerm serves future tasks; it is persisted and subject to decay.
	ScopeLongTerm Scope = "long_term"
)

// Category is the structured classification a memory is stored under. Each maps
// to its own file in the FileStore.
type Category string

const (
	CategoryPreference Category = "preference" // user preferences
	CategoryConvention Category = "convention" // project/coding conventions
	CategorySolution   Category = "solution"   // effective solutions / know-how
	CategoryFailure    Category = "failure"    // failure modes / cautionary cases
	CategoryFact       Category = "fact"       // durable factual knowledge
	CategoryReference  Category = "reference"  // ingested external documents (knowledge base)
)

// AllCategories enumerates the known categories (used by the file store).
func AllCategories() []Category {
	return []Category{CategoryPreference, CategoryConvention, CategorySolution, CategoryFailure, CategoryFact, CategoryReference}
}

// Sensitivity marks how freely a memory may be surfaced/retained.
type Sensitivity string

const (
	SensitivityPublic    Sensitivity = "public"
	SensitivityInternal  Sensitivity = "internal"
	SensitivitySensitive Sensitivity = "sensitive"
)

// DecayPolicy governs a record's forgetting behavior.
const (
	DecayEbbinghaus = "ebbinghaus" // forget along the Ebbinghaus retention curve
	DecayPinned     = "pinned"     // never forget (e.g. hard project rules)
)

// Record is one unit of memory. Fields extend the design document's
// MemoryRecord with the metadata needed for retrieval and forgetting.
type Record struct {
	ID          string      `json:"id"`
	Scope       Scope       `json:"scope"`
	Category    Category    `json:"category"`
	Content     string      `json:"content"`
	Keywords    []string    `json:"keywords,omitempty"` // for keyword retrieval (vectors later)
	SourceTrace string      `json:"source_trace"`       // session/trace it was derived from
	Confidence  float64     `json:"confidence"`         // 0..1
	Sensitivity Sensitivity `json:"sensitivity"`
	DecayPolicy string      `json:"decay_policy"`
	CreatedAt   time.Time   `json:"created_at"`
	LastUsedAt  time.Time   `json:"last_used_at"`
	UseCount    int         `json:"use_count"`
}

// MemoryQuery describes a recall request.
type MemoryQuery struct {
	Text       string     // free-text query (task description or tool argument)
	Categories []Category // restrict to these categories (empty = all)
	Scope      Scope      // restrict to a scope (empty = all)
	Limit      int        // max records to return (0 = default)
}

// Store is the memory persistence + retrieval extension point. A vector-backed
// implementation can replace FileStore by satisfying this interface.
type Store interface {
	// Save persists a record (assigning an ID/timestamps if unset).
	Save(ctx context.Context, r Record) (Record, error)
	// Recall returns the most relevant records for a query, bumping their usage
	// stats (LastUsedAt/UseCount) so the decay model reflects access.
	Recall(ctx context.Context, q MemoryQuery) ([]Record, error)
	// All returns every stored record (used by maintenance).
	All(ctx context.Context) ([]Record, error)
	// Replace overwrites the entire set of records for a category (used by
	// maintenance to apply forgetting/compression atomically).
	Replace(ctx context.Context, cat Category, records []Record) error
	// Delete removes a record by ID.
	Delete(ctx context.Context, id string) error
}

// Snippet is a piece of retrieved knowledge, from any Source.
type Snippet struct {
	Content string
	Origin  string  // human label, e.g. "memory:convention" or "web:example.com"
	Score   float64 // relevance score assigned by the source/retriever
}

// Source is a queryable knowledge provider. Memory is one Source; external
// material (web search) is another. This unifies RAG over all knowledge.
type Source interface {
	// Name identifies the source (for trajectory/labels).
	Name() string
	// Retrieve returns knowledge snippets relevant to the query.
	Retrieve(ctx context.Context, query string, limit int) ([]Snippet, error)
}
