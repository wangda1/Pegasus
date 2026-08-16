package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	plog "pegasus/internal/log"
)

func TestHierarchicalLayout(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewFileStore(dir, plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.Save(ctx, Record{Category: CategoryConvention, Content: "use tabs for indentation"})
	if err != nil {
		t.Fatal(err)
	}
	// Block has a page index table...
	idx := filepath.Join(dir, string(CategoryConvention), "index.jsonl")
	if _, err := os.Stat(idx); err != nil {
		t.Fatalf("expected page index table at %s: %v", idx, err)
	}
	// ...and a separate detail page addressed by the index pointer.
	page := filepath.Join(dir, string(CategoryConvention), "pages", rec.ID+".json")
	if _, err := os.Stat(page); err != nil {
		t.Fatalf("expected detail page at %s: %v", page, err)
	}
	// The index row must carry a summary + last-used + pointer, but the heavy
	// content lives in the page.
	entries, err := s.loadIndex(CategoryConvention)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 index entry, got %d (err=%v)", len(entries), err)
	}
	e := entries[0]
	if e.Summary == "" || e.Page == "" || e.LastUsedAt.IsZero() {
		t.Fatalf("index entry missing summary/pointer/last-used: %+v", e)
	}
	// A full recall still returns the content from the page.
	got, _ := s.Recall(ctx, MemoryQuery{Text: "indentation tabs", Limit: 1})
	if len(got) != 1 || got[0].Content != "use tabs for indentation" {
		t.Fatalf("recall did not join page content: %+v", got)
	}
}

func newTestStore(t *testing.T) *FileStore {
	t.Helper()
	s, err := NewFileStore(t.TempDir(), plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSaveAndRecall(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, err := s.Save(ctx, Record{Category: CategoryConvention, Content: "always run gofmt before committing Go code", Keywords: []string{"gofmt", "format"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(ctx, Record{Category: CategoryFact, Content: "the sky is blue", Keywords: []string{"sky"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Recall(ctx, MemoryQuery{Text: "how should I format go code with gofmt", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("expected a recall hit")
	}
	if got[0].Category != CategoryConvention {
		t.Fatalf("expected convention to rank first, got %s: %q", got[0].Category, got[0].Content)
	}
	// Recall must bump usage stats so decay reflects access.
	all, _ := s.All(ctx)
	for _, r := range all {
		if r.Category == CategoryConvention && r.UseCount == 0 {
			t.Fatal("recall did not bump UseCount")
		}
	}
}

func TestSaveDedupReinforces(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	r1, _ := s.Save(ctx, Record{Category: CategoryConvention, Content: "Always run gofmt.", Confidence: 0.6})
	r2, _ := s.Save(ctx, Record{Category: CategoryConvention, Content: "always run gofmt.", Confidence: 0.9}) // same, higher conf
	if r1.ID != r2.ID {
		t.Fatal("identical content should reinforce the same record, not duplicate")
	}
	all, _ := s.All(ctx)
	if len(all) != 1 {
		t.Fatalf("expected 1 record after dedup, got %d", len(all))
	}
	if all[0].Confidence != 0.9 || all[0].UseCount != 1 {
		t.Fatalf("reinforcement should bump confidence/use, got conf=%.2f use=%d", all[0].Confidence, all[0].UseCount)
	}
}

func TestRetentionCurve(t *testing.T) {
	now := time.Now()
	fresh := Record{DecayPolicy: DecayEbbinghaus, Confidence: 0.6, LastUsedAt: now, UseCount: 0}
	if r := Retention(fresh, now); r < 0.99 {
		t.Fatalf("fresh record should retain ~1.0, got %.3f", r)
	}
	old := Record{DecayPolicy: DecayEbbinghaus, Confidence: 0.6, LastUsedAt: now.Add(-1000 * time.Hour), UseCount: 0}
	if r := Retention(old, now); r > 0.05 {
		t.Fatalf("very old record should have decayed, got %.3f", r)
	}
	if !Forgotten(old, now) {
		t.Fatal("very old record should be forgotten")
	}
	pinned := Record{DecayPolicy: DecayPinned, LastUsedAt: now.Add(-100000 * time.Hour)}
	if Retention(pinned, now) != 1.0 || Forgotten(pinned, now) {
		t.Fatal("pinned record must never decay or be forgotten")
	}
	// Repeated use strengthens retention (spaced repetition).
	used := Record{DecayPolicy: DecayEbbinghaus, Confidence: 0.6, LastUsedAt: now.Add(-200 * time.Hour), UseCount: 10}
	unused := Record{DecayPolicy: DecayEbbinghaus, Confidence: 0.6, LastUsedAt: now.Add(-200 * time.Hour), UseCount: 0}
	if Retention(used, now) <= Retention(unused, now) {
		t.Fatal("more-used record should retain better")
	}
}

func TestMaintainForgets(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	old := time.Now().Add(-2000 * time.Hour)
	// One decayed record (should be forgotten) and one pinned (should survive).
	if _, err := s.Save(ctx, Record{Category: CategoryFact, Content: "stale", LastUsedAt: old, CreatedAt: old, Confidence: 0.6, DecayPolicy: DecayEbbinghaus}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(ctx, Record{Category: CategoryConvention, Content: "hard rule", LastUsedAt: old, CreatedAt: old, DecayPolicy: DecayPinned}); err != nil {
		t.Fatal(err)
	}
	cons := NewConsolidator(s, nil, plog.Discard()) // nil model: forgetting only
	res, err := cons.Maintain(ctx, MaintainConfig{PerCategoryCap: 50})
	if err != nil {
		t.Fatal(err)
	}
	if res.Forgotten != 1 {
		t.Fatalf("expected 1 forgotten, got %d", res.Forgotten)
	}
	all, _ := s.All(ctx)
	if len(all) != 1 || all[0].Content != "hard rule" {
		t.Fatalf("only the pinned record should survive, got %+v", all)
	}
}

func TestMaintainCapsCategory(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	// 5 fresh (non-forgotten) records; cap at 2 → 3 dropped/compressed.
	for i := 0; i < 5; i++ {
		if _, err := s.Save(ctx, Record{Category: CategoryFact, Content: "fact", Confidence: 0.6, DecayPolicy: DecayEbbinghaus}); err != nil {
			t.Fatal(err)
		}
	}
	cons := NewConsolidator(s, nil, plog.Discard()) // nil model → compression falls back to drop
	if _, err := cons.Maintain(ctx, MaintainConfig{PerCategoryCap: 2}); err != nil {
		t.Fatal(err)
	}
	all, _ := s.All(ctx)
	if len(all) > 2 {
		t.Fatalf("category should be capped at 2, got %d", len(all))
	}
}

func TestBuildKBIncremental(t *testing.T) {
	ctx := context.Background()
	docs := t.TempDir()
	kb := filepath.Join(t.TempDir(), "kb")
	a := filepath.Join(docs, "a.md")
	b := filepath.Join(docs, "b.md")
	if err := os.WriteFile(a, []byte("alpha content about deployment"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("beta content about testing"), 0o644); err != nil {
		t.Fatal(err)
	}

	// First build: both files are new.
	s1, err := BuildKB(ctx, docs, kb, plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if s1.Added != 2 || s1.Unchanged != 0 {
		t.Fatalf("first build: added=%d unchanged=%d, want 2/0", s1.Added, s1.Unchanged)
	}

	// Second build, nothing changed: both skipped by hash.
	s2, err := BuildKB(ctx, docs, kb, plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if s2.Unchanged != 2 || s2.Added != 0 || s2.Updated != 0 || s2.Chunks != 0 {
		t.Fatalf("unchanged rebuild: %+v, want unchanged=2 and no writes", s2)
	}

	// Modify a.md → only it is re-indexed; delete b.md → its chunks removed.
	if err := os.WriteFile(a, []byte("alpha content REVISED with new steps"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	s3, err := BuildKB(ctx, docs, kb, plog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if s3.Updated != 1 || s3.Removed != 1 || s3.Unchanged != 0 {
		t.Fatalf("incremental rebuild: %+v, want updated=1 removed=1 unchanged=0", s3)
	}

	// The KB must now contain only a.md's (revised) chunks; querying "beta"
	// should no longer surface the removed doc.
	store, _ := NewFileStore(kb, plog.Discard())
	all, _ := store.All(ctx)
	for _, r := range all {
		if strings.Contains(r.Content, "beta") {
			t.Fatalf("deleted document's chunk still present: %q", r.Content)
		}
	}
}

func TestRetrieverSkipsStub(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	_, _ = s.Save(ctx, Record{Category: CategoryFact, Content: "go modules use go.mod", Keywords: []string{"module", "go.mod"}})
	r := NewRetriever(plog.Discard(), NewMemorySource(s, ScopeLongTerm, "memory"), NewWebSearch())
	snips, err := r.Retrieve(ctx, "what file defines a go module", 5)
	if err != nil {
		t.Fatal(err) // web stub must be skipped, not error out
	}
	if len(snips) == 0 {
		t.Fatal("expected a memory snippet")
	}
}
