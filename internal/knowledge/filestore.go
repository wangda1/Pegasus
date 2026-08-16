package knowledge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	plog "pegasus/internal/log"
)

// FileStore is a file-backed Store laid out like a filesystem. Memory is
// partitioned into blocks (one per Category). Each block has:
//
//	<baseDir>/<category>/index.jsonl   -- the PAGE INDEX TABLE (lightweight)
//	<baseDir>/<category>/pages/<id>.json -- the DETAIL PAGE for one record
//
// Each index entry (an "inode") holds the record's summary, last-used time,
// usage stats and a pointer (Page) to its detail page, but NOT the full content.
// Retrieval scans the index tables first — cheap, no page loads — and only reads
// the detail pages for the top-ranked matches. This keeps recall fast as memory
// grows and mirrors an inode-table / data-block filesystem.
//
// It is the default, dependency-free implementation. A VectorStore satisfying
// the same Store interface can replace it for semantic retrieval.
type FileStore struct {
	mu      sync.Mutex
	baseDir string
	log     *plog.Logger
	clock   func() time.Time
}

// IndexEntry is one row of a block's page index table: record metadata plus a
// pointer to the detail page. Content lives in the page, not here.
type IndexEntry struct {
	ID          string      `json:"id"`
	Summary     string      `json:"summary"`      // short digest for scanning
	Category    Category    `json:"category"`
	Scope       Scope       `json:"scope"`
	Keywords    []string    `json:"keywords,omitempty"`
	SourceTrace string      `json:"source_trace"`
	Confidence  float64     `json:"confidence"`
	Sensitivity Sensitivity `json:"sensitivity"`
	DecayPolicy string      `json:"decay_policy"`
	CreatedAt   time.Time   `json:"created_at"`
	LastUsedAt  time.Time   `json:"last_used_at"`
	UseCount    int         `json:"use_count"`
	Fingerprint string      `json:"fingerprint"` // normalized-content hash (dedup)
	Page        string      `json:"page"`        // pointer to detail page, relative to block dir
}

// pageFile is the on-disk detail page: the heavy content, addressed by the
// index entry's Page pointer.
type pageFile struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// NewFileStore opens (creating as needed) a memory directory.
func NewFileStore(baseDir string, logger *plog.Logger) (*FileStore, error) {
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, fmt.Errorf("create memory dir: %w", err)
	}
	return &FileStore{baseDir: baseDir, log: logger.Component("memory"), clock: time.Now}, nil
}

// --- path helpers ---

func (s *FileStore) blockDir(cat Category) string  { return filepath.Join(s.baseDir, string(cat)) }
func (s *FileStore) indexPath(cat Category) string { return filepath.Join(s.blockDir(cat), "index.jsonl") }
func (s *FileStore) pagesDir(cat Category) string  { return filepath.Join(s.blockDir(cat), "pages") }
func (s *FileStore) pageRel(id string) string      { return filepath.Join("pages", id+".json") }

// Save persists a record: writes its detail page and appends an index entry.
// Identical content (by fingerprint) reinforces the existing entry instead of
// duplicating it.
func (s *FileStore) Save(_ context.Context, r Record) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock()
	if r.ID == "" {
		r.ID = newID()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.LastUsedAt.IsZero() {
		r.LastUsedAt = now
	}
	if r.Scope == "" {
		r.Scope = ScopeLongTerm
	}
	if r.Category == "" {
		r.Category = CategoryFact
	}
	if r.DecayPolicy == "" {
		r.DecayPolicy = DecayEbbinghaus
	}
	if r.Confidence == 0 {
		r.Confidence = 0.6
	}

	entries, err := s.loadIndex(r.Category)
	if err != nil {
		return Record{}, err
	}

	// Dedup: reinforce an existing entry with identical content (check the index
	// only — no page load needed, like comparing inode checksums).
	fp := normalizeContent(r.Content)
	for i := range entries {
		if entries[i].Fingerprint == fp {
			entries[i].LastUsedAt = now
			entries[i].UseCount++
			if r.Confidence > entries[i].Confidence {
				entries[i].Confidence = r.Confidence
			}
			if err := s.writeIndex(r.Category, entries); err != nil {
				return Record{}, err
			}
			s.log.Debug("memory reinforced", "id", entries[i].ID, "category", r.Category)
			return recordFrom(entries[i], r.Content), nil
		}
	}

	// New record: write the detail page, then append the index row.
	if err := s.writePage(r.Category, r.ID, r.Content); err != nil {
		return Record{}, err
	}
	entries = append(entries, entryFrom(r, s.pageRel(r.ID)))
	if err := s.writeIndex(r.Category, entries); err != nil {
		return Record{}, err
	}
	s.log.Debug("memory saved", "id", r.ID, "category", r.Category, "scope", r.Scope)
	return r, nil
}

// Recall scans the page index tables, ranks entries, then loads the detail pages
// only for the top matches — bumping their usage stats in the index.
func (s *FileStore) Recall(_ context.Context, q MemoryQuery) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock()
	cats := q.Categories
	if len(cats) == 0 {
		cats = AllCategories()
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 5
	}

	type scored struct {
		entry IndexEntry
		score float64
		cat   Category
	}
	var all []scored
	for _, cat := range cats {
		entries, err := s.loadIndex(cat)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if q.Scope != "" && e.Scope != q.Scope {
				continue
			}
			// Score against the lightweight index row (summary + keywords + decay).
			if sc := rankScore(e.asRecordView(), q.Text, now); sc > 0 {
				all = append(all, scored{e, sc, cat})
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	if len(all) > limit {
		all = all[:limit]
	}

	// Load detail pages for the winners and bump their index stats.
	bump := map[Category][]string{}
	out := make([]Record, 0, len(all))
	for _, sc := range all {
		content, err := s.readPage(sc.cat, sc.entry)
		if err != nil {
			content = sc.entry.Summary // page missing: fall back to the summary
		}
		out = append(out, recordFrom(sc.entry, content))
		bump[sc.cat] = append(bump[sc.cat], sc.entry.ID)
	}
	for cat, ids := range bump {
		s.touch(cat, ids, now)
	}
	return out, nil
}

// All returns every record (index metadata joined with its detail page).
func (s *FileStore) All(_ context.Context) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Record
	for _, cat := range AllCategories() {
		entries, err := s.loadIndex(cat)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			content, err := s.readPage(cat, e)
			if err != nil {
				content = e.Summary
			}
			out = append(out, recordFrom(e, content))
		}
	}
	return out, nil
}

// Replace atomically rewrites a whole block (index table + detail pages).
func (s *FileStore) Replace(_ context.Context, cat Category, records []Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Rebuild the block directory from scratch so removed records' pages go away.
	if err := os.RemoveAll(s.blockDir(cat)); err != nil {
		return err
	}
	if err := os.MkdirAll(s.pagesDir(cat), 0o755); err != nil {
		return err
	}
	entries := make([]IndexEntry, 0, len(records))
	for _, r := range records {
		if r.ID == "" {
			r.ID = newID()
		}
		if err := s.writePage(cat, r.ID, r.Content); err != nil {
			return err
		}
		entries = append(entries, entryFrom(r, s.pageRel(r.ID)))
	}
	return s.writeIndex(cat, entries)
}

// Delete removes a record (index row + detail page) across all blocks.
func (s *FileStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cat := range AllCategories() {
		entries, err := s.loadIndex(cat)
		if err != nil {
			return err
		}
		kept := entries[:0]
		changed := false
		for _, e := range entries {
			if e.ID == id {
				changed = true
				_ = os.Remove(filepath.Join(s.blockDir(cat), e.Page))
				continue
			}
			kept = append(kept, e)
		}
		if changed {
			return s.writeIndex(cat, kept)
		}
	}
	return nil
}

// --- internal helpers (assume lock held) ---

// touch bumps LastUsedAt/UseCount for the given ids in a block's index table.
func (s *FileStore) touch(cat Category, ids []string, now time.Time) {
	entries, err := s.loadIndex(cat)
	if err != nil {
		return
	}
	idset := map[string]bool{}
	for _, id := range ids {
		idset[id] = true
	}
	for i := range entries {
		if idset[entries[i].ID] {
			entries[i].LastUsedAt = now
			entries[i].UseCount++
		}
	}
	_ = s.writeIndex(cat, entries)
}

func (s *FileStore) loadIndex(cat Category) ([]IndexEntry, error) {
	f, err := os.Open(s.indexPath(cat))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []IndexEntry
	dec := json.NewDecoder(f)
	for dec.More() {
		var e IndexEntry
		if err := dec.Decode(&e); err != nil {
			return nil, fmt.Errorf("decode index %s: %w", cat, err)
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *FileStore) writeIndex(cat Category, entries []IndexEntry) error {
	if err := os.MkdirAll(s.blockDir(cat), 0o755); err != nil {
		return err
	}
	tmp := s.indexPath(cat) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.indexPath(cat)) // atomic replace
}

func (s *FileStore) writePage(cat Category, id, content string) error {
	if err := os.MkdirAll(s.pagesDir(cat), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(pageFile{ID: id, Content: content})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.blockDir(cat), s.pageRel(id)), b, 0o644)
}

func (s *FileStore) readPage(cat Category, e IndexEntry) (string, error) {
	b, err := os.ReadFile(filepath.Join(s.blockDir(cat), e.Page))
	if err != nil {
		return "", err
	}
	var p pageFile
	if err := json.Unmarshal(b, &p); err != nil {
		return "", err
	}
	return p.Content, nil
}

// --- conversions ---

// entryFrom builds an index row from a full record and a page pointer.
func entryFrom(r Record, page string) IndexEntry {
	return IndexEntry{
		ID:          r.ID,
		Summary:     makeSummary(r.Content),
		Category:    r.Category,
		Scope:       r.Scope,
		Keywords:    r.Keywords,
		SourceTrace: r.SourceTrace,
		Confidence:  r.Confidence,
		Sensitivity: r.Sensitivity,
		DecayPolicy: r.DecayPolicy,
		CreatedAt:   r.CreatedAt,
		LastUsedAt:  r.LastUsedAt,
		UseCount:    r.UseCount,
		Fingerprint: normalizeContent(r.Content),
		Page:        page,
	}
}

// recordFrom reconstitutes a full record from an index row and its page content.
func recordFrom(e IndexEntry, content string) Record {
	return Record{
		ID:          e.ID,
		Scope:       e.Scope,
		Category:    e.Category,
		Content:     content,
		Keywords:    e.Keywords,
		SourceTrace: e.SourceTrace,
		Confidence:  e.Confidence,
		Sensitivity: e.Sensitivity,
		DecayPolicy: e.DecayPolicy,
		CreatedAt:   e.CreatedAt,
		LastUsedAt:  e.LastUsedAt,
		UseCount:    e.UseCount,
	}
}

// asRecordView adapts an index row to a Record for scoring, using the summary as
// the searchable content (avoids loading the detail page during ranking).
func (e IndexEntry) asRecordView() Record {
	return Record{
		Content:     e.Summary,
		Keywords:    e.Keywords,
		Confidence:  e.Confidence,
		DecayPolicy: e.DecayPolicy,
		LastUsedAt:  e.LastUsedAt,
		UseCount:    e.UseCount,
	}
}

// makeSummary derives a short, scannable digest from a record's content: its
// first line, truncated. For the typical one-line memory this equals the
// content; for larger detail pages it stays compact.
func makeSummary(content string) string {
	c := strings.TrimSpace(content)
	if i := strings.IndexByte(c, '\n'); i >= 0 {
		c = strings.TrimSpace(c[:i])
	}
	r := []rune(c)
	if len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return c
}

// normalizeContent canonicalizes a memory statement for duplicate detection.
func normalizeContent(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(b[:])
}
