package knowledge

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	plog "pegasus/internal/log"
)

// IngestStats reports what an (incremental) BuildKB run changed.
type IngestStats struct {
	Files     int // documents (re)indexed this run (Added + Updated)
	Chunks    int // chunks written this run
	Added     int // new documents indexed
	Updated   int // changed documents re-indexed
	Unchanged int // documents skipped (hash matched)
	Removed   int // documents dropped (deleted from disk)
}

// kbManifest tracks, per source document, the content hash and the chunk record
// IDs it produced. It lets BuildKB rebuild incrementally: only changed/new docs
// are re-indexed, and chunks of deleted docs are removed.
type kbManifest struct {
	Files map[string]kbFileEntry `json:"files"`
}

type kbFileEntry struct {
	Hash     string   `json:"hash"`      // md5 hex of the file content
	ChunkIDs []string `json:"chunk_ids"` // KB record IDs produced from this file
}

const manifestName = "manifest.json"

// ingestExts are the text file types eligible for indexing.
var ingestExts = map[string]bool{
	".md": true, ".markdown": true, ".txt": true, ".rst": true, ".adoc": true,
	".go": true, ".py": true, ".js": true, ".ts": true, ".java": true,
	".c": true, ".h": true, ".cc": true, ".cpp": true, ".rs": true, ".rb": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true, ".sql": true, ".sh": true,
}

const (
	maxDocBytes  = 1 << 20 // skip files larger than 1 MiB
	chunkMaxRune = 1200    // target chunk size (runes)
)

// skipDirs are never descended into during ingestion.
var skipDirs = map[string]bool{".git": true, "node_modules": true, ".pegasus": true, ".pegasus-kb": true, "vendor": true}

// isBinary reports whether data looks non-textual (contains NUL bytes).
func isBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	for i := 0; i < n; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}

// BuildKB ingests a directory of documents into a hierarchical knowledge base
// at outDir, using the SAME on-disk structure as agent memory (per-block page
// index + detail pages). Each document is split into chunks; every chunk becomes
// a "reference" record with extracted keywords, pinned so it never decays.
//
// The build is INCREMENTAL: a manifest.json in outDir records each document's
// md5 content hash. On re-run, unchanged documents (hash match) are skipped,
// changed ones are re-indexed (old chunks removed first), and documents deleted
// from disk have their chunks removed. Pass a fresh outDir for a full rebuild.
//
// The resulting directory can be passed to the agent via `-kb` or the config
// file's `knowledge_bases`, and is queried by the RAG retriever like memory.
func BuildKB(ctx context.Context, docsDir, outDir string, logger *plog.Logger) (IngestStats, error) {
	log := logger.Component("ingest")
	absDocs, err := filepath.Abs(docsDir)
	if err != nil {
		return IngestStats{}, err
	}
	info, err := os.Stat(absDocs)
	if err != nil {
		return IngestStats{}, fmt.Errorf("docs dir: %w", err)
	}
	if !info.IsDir() {
		return IngestStats{}, fmt.Errorf("%s is not a directory", absDocs)
	}

	store, err := NewFileStore(outDir, logger)
	if err != nil {
		return IngestStats{}, err
	}
	man, err := loadManifest(outDir)
	if err != nil {
		return IngestStats{}, err
	}
	next := kbManifest{Files: map[string]kbFileEntry{}}

	var stats IngestStats
	walkErr := filepath.WalkDir(absDocs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !ingestExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil || len(content) == 0 || len(content) > maxDocBytes || isBinary(content) {
			return nil
		}
		rel, _ := filepath.Rel(absDocs, path)
		hash := hashBytes(content)

		// Unchanged since last build → keep its existing chunks, skip work.
		if prev, ok := man.Files[rel]; ok && prev.Hash == hash {
			next.Files[rel] = prev
			stats.Unchanged++
			return nil
		}

		// Changed document → drop its stale chunks before re-indexing.
		if prev, ok := man.Files[rel]; ok {
			removeChunks(ctx, store, prev.ChunkIDs)
			stats.Updated++
		} else {
			stats.Added++
		}

		var chunkIDs []string
		for i, chunk := range chunkText(string(content), chunkMaxRune) {
			rec := Record{
				Scope:       ScopeLongTerm,
				Category:    CategoryReference,
				Content:     chunk,
				Keywords:    topKeywords(chunk, 15),
				SourceTrace: fmt.Sprintf("doc:%s#%d", rel, i),
				Confidence:  0.8,
				Sensitivity: SensitivityInternal,
				DecayPolicy: DecayPinned, // curated KB knowledge never decays
			}
			saved, err := store.Save(ctx, rec)
			if err != nil {
				log.Warn("save chunk failed", "file", rel, "err", err)
				continue
			}
			chunkIDs = append(chunkIDs, saved.ID)
			stats.Chunks++
		}
		next.Files[rel] = kbFileEntry{Hash: hash, ChunkIDs: chunkIDs}
		stats.Files++
		return nil
	})
	if walkErr != nil {
		return stats, walkErr
	}

	// Documents present last time but gone now → remove their chunks.
	for rel, prev := range man.Files {
		if _, still := next.Files[rel]; !still {
			removeChunks(ctx, store, prev.ChunkIDs)
			stats.Removed++
		}
	}

	if err := saveManifest(outDir, next); err != nil {
		return stats, err
	}
	log.Info("knowledge base built", "out", outDir,
		"added", stats.Added, "updated", stats.Updated, "unchanged", stats.Unchanged, "removed", stats.Removed, "chunks", stats.Chunks)
	return stats, nil
}

// removeChunks deletes a set of KB record IDs, ignoring individual failures.
func removeChunks(ctx context.Context, store Store, ids []string) {
	for _, id := range ids {
		_ = store.Delete(ctx, id)
	}
}

func hashBytes(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func loadManifest(outDir string) (kbManifest, error) {
	b, err := os.ReadFile(filepath.Join(outDir, manifestName))
	if err != nil {
		if os.IsNotExist(err) {
			return kbManifest{Files: map[string]kbFileEntry{}}, nil
		}
		return kbManifest{}, err
	}
	var m kbManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return kbManifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	if m.Files == nil {
		m.Files = map[string]kbFileEntry{}
	}
	return m, nil
}

func saveManifest(outDir string, m kbManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(outDir, manifestName+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(outDir, manifestName))
}

// chunkText splits text into chunks of at most maxRune runes, preferring
// paragraph (blank-line) boundaries so chunks stay semantically coherent.
func chunkText(text string, maxRune int) []string {
	paras := strings.Split(text, "\n\n")
	var chunks []string
	var cur strings.Builder
	curLen := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
		curLen = 0
	}
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		pl := len([]rune(p))
		if pl >= maxRune {
			flush()
			// Hard-split an oversized paragraph.
			r := []rune(p)
			for start := 0; start < len(r); start += maxRune {
				end := start + maxRune
				if end > len(r) {
					end = len(r)
				}
				chunks = append(chunks, string(r[start:end]))
			}
			continue
		}
		if curLen+pl > maxRune {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(p)
		curLen += pl
	}
	flush()
	return chunks
}

// topKeywords returns the n most frequent meaningful tokens in text, so the
// keyword-based retriever can find the chunk by its salient terms.
func topKeywords(text string, n int) []string {
	freq := map[string]int{}
	for _, tok := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !isWordRune(r) }) {
		if len([]rune(tok)) < 3 || stopwords[tok] {
			continue
		}
		freq[tok]++
	}
	type kv struct {
		k string
		v int
	}
	var kvs []kv
	for k, v := range freq {
		kvs = append(kvs, kv{k, v})
	}
	sort.Slice(kvs, func(i, j int) bool {
		if kvs[i].v != kvs[j].v {
			return kvs[i].v > kvs[j].v
		}
		return kvs[i].k < kvs[j].k
	})
	if len(kvs) > n {
		kvs = kvs[:n]
	}
	out := make([]string, 0, len(kvs))
	for _, x := range kvs {
		out = append(out, x.k)
	}
	return out
}

// stopwords are common terms excluded from keyword extraction.
var stopwords = map[string]bool{
	"the": true, "and": true, "for": true, "are": true, "but": true, "not": true,
	"you": true, "all": true, "can": true, "her": true, "was": true, "one": true,
	"our": true, "out": true, "his": true, "has": true, "had": true, "how": true,
	"its": true, "who": true, "did": true, "yes": true, "get": true, "with": true,
	"this": true, "that": true, "from": true, "have": true, "will": true, "your": true,
	"they": true, "them": true, "then": true, "than": true, "were": true, "been": true,
	"when": true, "what": true, "which": true, "there": true, "their": true, "would": true,
	"about": true, "into": true, "also": true, "such": true, "only": true, "some": true,
	"func": true, "package": true, "import": true, "return": true, "type": true, "string": true,
}
