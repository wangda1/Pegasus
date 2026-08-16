package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	plog "pegasus/internal/log"
	"pegasus/internal/llm"
)

// SessionDigest is the input to consolidation: what happened in a task round,
// distilled enough for the model to extract durable memories from.
type SessionDigest struct {
	SessionID string
	Task      string
	Summary   string
	// Notes are salient observations captured during the run (optional).
	Notes []string
}

// Consolidator turns a finished task's trajectory into durable long-term
// memories (design doc §9: extraction, filtering, desensitization, attribution,
// confidence). It also drives maintenance (forgetting/compression).
type Consolidator struct {
	store Store
	model llm.Model
	log   *plog.Logger
	clock func() time.Time
}

// NewConsolidator builds a consolidator. model may be nil to disable LLM-based
// extraction (maintenance still works).
func NewConsolidator(store Store, model llm.Model, logger *plog.Logger) *Consolidator {
	return &Consolidator{store: store, model: model, log: logger.Component("consolidator"), clock: time.Now}
}

const consolidateSystem = `You extract DURABLE, REUSABLE memories from a finished coding task, for use in FUTURE tasks. Keep only knowledge that generalizes: project conventions, user preferences, reusable solutions/know-how, cautionary failure modes, or stable facts. Discard ephemeral task specifics (file contents, one-off values). Desensitize: never store secrets, tokens, credentials, or personal data.

Reply ONLY as JSON:
{"memories":[
  {"category":"preference|convention|solution|failure|fact",
   "content":"one concise, self-contained statement",
   "confidence":0.0-1.0,
   "sensitivity":"public|internal",
   "keywords":["..."]}
]}
Return an empty array if nothing is worth remembering. At most 5 memories.`

// Consolidate extracts memories from a session digest and persists them as
// long-term records. Returns the records it stored.
func (c *Consolidator) Consolidate(ctx context.Context, d SessionDigest) ([]Record, error) {
	if c.model == nil {
		return nil, nil
	}
	user := fmt.Sprintf("Task:\n%s\n\nOutcome summary:\n%s", d.Task, d.Summary)
	if len(d.Notes) > 0 {
		user += "\n\nNotes:\n- " + strings.Join(d.Notes, "\n- ")
	}

	resp, err := c.model.Complete(ctx, llm.Request{
		Temperature: 0,
		JSONObject:  true,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: consolidateSystem},
			{Role: llm.RoleUser, Content: user},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("consolidate model call: %w", err)
	}

	var parsed struct {
		Memories []struct {
			Category    string   `json:"category"`
			Content     string   `json:"content"`
			Confidence  float64  `json:"confidence"`
			Sensitivity string   `json:"sensitivity"`
			Keywords    []string `json:"keywords"`
		} `json:"memories"`
	}
	if err := json.Unmarshal([]byte(extractJSON(resp.Content)), &parsed); err != nil {
		return nil, fmt.Errorf("parse consolidation: %w", err)
	}

	var saved []Record
	for _, m := range parsed.Memories {
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		// Desensitization backstop: drop anything that smells like a secret.
		if looksSensitive(content) {
			c.log.Warn("dropped sensitive candidate memory")
			continue
		}
		rec := Record{
			Scope:       ScopeLongTerm,
			Category:    normalizeCategory(m.Category),
			Content:     content,
			Keywords:    m.Keywords,
			SourceTrace: d.SessionID,
			Confidence:  clamp01(m.Confidence, 0.6),
			Sensitivity: normalizeSensitivity(m.Sensitivity),
			DecayPolicy: DecayEbbinghaus,
		}
		out, err := c.store.Save(ctx, rec)
		if err != nil {
			c.log.Warn("save memory failed", "err", err)
			continue
		}
		saved = append(saved, out)
	}
	c.log.Info("consolidated", "session", d.SessionID, "stored", len(saved))
	return saved, nil
}

// --- maintenance (forgetting / compression) ---

// MaintainConfig bounds the memory store.
type MaintainConfig struct {
	// PerCategoryCap: when a category exceeds this, the least-retained records
	// are compressed/dropped down to the cap.
	PerCategoryCap int
}

// MaintainResult reports what maintenance changed.
type MaintainResult struct {
	Forgotten  int
	Compressed int
	Scanned    int
}

// Maintain applies the forgetting curve and capacity limits across all
// categories: records below the retention threshold are dropped, and categories
// over capacity have their weakest records compressed into a summary record.
func (c *Consolidator) Maintain(ctx context.Context, cfg MaintainConfig) (MaintainResult, error) {
	now := c.clock()
	var res MaintainResult

	for _, cat := range AllCategories() {
		records, err := c.store.All(ctx) // load-per-category would be nicer; filter below
		if err != nil {
			return res, err
		}
		// Filter to this category.
		var cur []Record
		for _, r := range records {
			if r.Category == cat {
				cur = append(cur, r)
			}
		}
		res.Scanned += len(cur)

		// 1) Forget: drop records whose retention has decayed below threshold.
		kept := cur[:0]
		for _, r := range cur {
			if Forgotten(r, now) {
				res.Forgotten++
				continue
			}
			kept = append(kept, r)
		}

		// 2) Compress: if still over capacity, fold the weakest into a summary.
		if cfg.PerCategoryCap > 0 && len(kept) > cfg.PerCategoryCap {
			kept = c.compressCategory(ctx, cat, kept, cfg.PerCategoryCap, now, &res)
		}

		if len(kept) != len(cur) {
			if err := c.store.Replace(ctx, cat, kept); err != nil {
				return res, err
			}
		}
	}
	if res.Forgotten > 0 || res.Compressed > 0 {
		c.log.Info("maintenance", "forgotten", res.Forgotten, "compressed", res.Compressed, "scanned", res.Scanned)
	}
	return res, nil
}

// compressCategory folds the least-retained records beyond the cap into a single
// summary record (LLM), keeping the strongest records intact.
func (c *Consolidator) compressCategory(ctx context.Context, cat Category, records []Record, cap int, now time.Time, res *MaintainResult) []Record {
	order := leastRetained(records, now) // ascending retention
	overflow := len(records) - cap
	if overflow <= 0 || overflow > len(order) {
		return records
	}
	victimIdx := map[int]bool{}
	var victims []Record
	for i := 0; i < overflow; i++ {
		victimIdx[order[i]] = true
		victims = append(victims, records[order[i]])
	}

	summary := c.summarize(ctx, cat, victims)
	kept := make([]Record, 0, len(records)-overflow+1)
	for i, r := range records {
		if !victimIdx[i] {
			kept = append(kept, r)
		}
	}
	if summary != "" {
		merged := Record{
			Scope:       ScopeLongTerm,
			Category:    cat,
			Content:     "[compressed] " + summary,
			SourceTrace: "maintenance",
			Confidence:  0.5,
			Sensitivity: SensitivityInternal,
			DecayPolicy: DecayEbbinghaus,
			CreatedAt:   now,
			LastUsedAt:  now,
		}
		merged.ID = newID()
		kept = append(kept, merged)
		res.Compressed += len(victims)
	} else {
		// No model available: fall back to plain dropping (still bounded).
		res.Forgotten += len(victims)
	}
	return kept
}

// summarize produces a compact merged statement of several records.
func (c *Consolidator) summarize(ctx context.Context, cat Category, records []Record) string {
	if c.model == nil || len(records) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range records {
		b.WriteString("- " + r.Content + "\n")
	}
	resp, err := c.model.Complete(ctx, llm.Request{
		Temperature: 0,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: "Compress these related " + string(cat) + " memories into ONE concise statement that preserves the reusable essence. Reply with the statement only."},
			{Role: llm.RoleUser, Content: b.String()},
		},
	})
	if err != nil {
		c.log.Warn("compress summarize failed", "err", err)
		return ""
	}
	return strings.TrimSpace(resp.Content)
}

// --- helpers ---

func normalizeCategory(s string) Category {
	switch Category(strings.ToLower(strings.TrimSpace(s))) {
	case CategoryPreference:
		return CategoryPreference
	case CategoryConvention:
		return CategoryConvention
	case CategorySolution:
		return CategorySolution
	case CategoryFailure:
		return CategoryFailure
	default:
		return CategoryFact
	}
}

func normalizeSensitivity(s string) Sensitivity {
	switch Sensitivity(strings.ToLower(strings.TrimSpace(s))) {
	case SensitivitySensitive:
		return SensitivitySensitive
	case SensitivityInternal:
		return SensitivityInternal
	default:
		return SensitivityPublic
	}
}

func clamp01(v, fallback float64) float64 {
	if v <= 0 || v > 1 {
		return fallback
	}
	return v
}

func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	if j := strings.LastIndex(s, "}"); j >= 0 {
		s = s[:j+1]
	}
	return s
}

var sensitiveMarkers = []string{"sk-", "api-key", "apikey", "password", "secret", "token", "-----begin", "id_rsa", "aws_secret"}

func looksSensitive(s string) bool {
	l := strings.ToLower(s)
	for _, m := range sensitiveMarkers {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}
