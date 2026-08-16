package knowledge

import (
	"math"
	"strings"
	"time"
)

// Forgetting parameters. These are deliberately simple and tunable; the goal is
// a defensible Ebbinghaus-style curve, not a psychometric model.
const (
	// baseStabilityHours is the memory "strength" S for a fresh, single-use
	// record. Retention halves roughly every 0.69*S hours.
	baseStabilityHours = 48.0
	// useStabilityGain multiplies stability per additional use (spaced
	// repetition strengthens memory).
	useStabilityGain = 0.75
	// forgetThreshold is the retention below which an un-pinned record is
	// eligible to be forgotten.
	forgetThreshold = 0.05
)

// Retention returns the Ebbinghaus retention R∈(0,1] for a record at time now:
//
//	R = exp(-Δt / S)
//
// where Δt is hours since last use and S is stability that grows with use count
// and confidence. Pinned records never decay (R=1).
func Retention(r Record, now time.Time) float64 {
	if r.DecayPolicy == DecayPinned {
		return 1.0
	}
	dtHours := now.Sub(r.LastUsedAt).Hours()
	if dtHours <= 0 {
		return 1.0
	}
	conf := r.Confidence
	if conf <= 0 {
		conf = 0.5
	}
	stability := baseStabilityHours * (1.0 + useStabilityGain*float64(r.UseCount)) * (0.5 + 0.5*conf)
	return math.Exp(-dtHours / stability)
}

// Forgotten reports whether a record should be discarded by the decay model.
func Forgotten(r Record, now time.Time) bool {
	return r.DecayPolicy != DecayPinned && Retention(r, now) < forgetThreshold
}

// relevance scores how well a record matches a free-text query using keyword
// overlap over content + declared keywords. This is the piece a vector store
// would replace with embedding similarity.
func relevance(r Record, query string) float64 {
	qTokens := tokenize(query)
	if len(qTokens) == 0 {
		return 0
	}
	hay := strings.ToLower(r.Content + " " + strings.Join(r.Keywords, " "))
	var hits int
	for tok := range qTokens {
		if strings.Contains(hay, tok) {
			hits++
		}
	}
	return float64(hits) / float64(len(qTokens))
}

// rankScore combines relevance, confidence and Ebbinghaus retention so recall
// prefers records that are on-topic, trusted and still "fresh".
func rankScore(r Record, query string, now time.Time) float64 {
	rel := relevance(r, query)
	if rel == 0 {
		return 0
	}
	ret := Retention(r, now)
	conf := r.Confidence
	if conf <= 0 {
		conf = 0.5
	}
	return rel * (0.5 + 0.5*ret) * (0.5 + 0.5*conf)
}

// tokenize splits text into a set of match tokens. ASCII words (≥3 chars) become
// whole tokens; CJK text — which has no word delimiters — is emitted as both
// unigrams and bigrams so a query phrase like "缩进用几个空格" still matches a
// stored "缩进" (bigram) rather than requiring the whole phrase to be identical.
func tokenize(s string) map[string]struct{} {
	out := map[string]struct{}{}
	runes := []rune(s)
	var ascii strings.Builder
	flushASCII := func() {
		if ascii.Len() >= 3 {
			out[strings.ToLower(ascii.String())] = struct{}{}
		}
		ascii.Reset()
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case isCJK(r):
			flushASCII()
			out[string(r)] = struct{}{} // unigram
			if i+1 < len(runes) && isCJK(runes[i+1]) {
				out[string(runes[i:i+2])] = struct{}{} // bigram
			}
		case isASCIIWord(r):
			ascii.WriteRune(r)
		default:
			flushASCII()
		}
	}
	flushASCII()
	return out
}

func isASCIIWord(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// isCJK reports whether r is a CJK ideograph (common + extension A ranges).
func isCJK(r rune) bool {
	return (r >= 0x4e00 && r <= 0x9fff) || (r >= 0x3400 && r <= 0x4dbf)
}

// isWordRune reports whether r is part of a word (ASCII alnum or CJK). Retained
// for keyword extraction in ingestion.
func isWordRune(r rune) bool { return isASCIIWord(r) || isCJK(r) }

// leastRetained returns the indices of records ordered from least- to
// most-retained (LRU/Ebbinghaus fusion), skipping pinned records. Used to pick
// eviction/compression victims when a capacity is exceeded.
func leastRetained(records []Record, now time.Time) []int {
	type ir struct {
		idx int
		ret float64
	}
	var xs []ir
	for i, r := range records {
		if r.DecayPolicy == DecayPinned {
			continue
		}
		xs = append(xs, ir{i, Retention(r, now)})
	}
	// simple insertion sort by retention ascending (small N)
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j].ret < xs[j-1].ret; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
	idxs := make([]int, len(xs))
	for i, x := range xs {
		idxs[i] = x.idx
	}
	return idxs
}
