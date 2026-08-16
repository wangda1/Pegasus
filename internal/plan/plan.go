// Package plan implements the Plan-Act pipeline: a structured Task DAG is
// generated, reviewed before any action, scheduled with safe parallelism, and
// its results verified. Plan is treated as a control strategy, not free text.
package plan

// Task is one node of the plan DAG. Fields mirror the design document so the
// plan is reviewable, schedulable, parallelizable and verifiable.
type Task struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Type           string   `json:"type"` // read_analysis | code_change | verification
	DependsOn      []string `json:"depends_on"`
	ReadSet        []string `json:"read_set"`
	WriteSet       []string `json:"write_set"`
	SideEffects    []string `json:"side_effects"`
	RiskLevel      string   `json:"risk_level"` // low | medium | high
	Objective      string   `json:"objective"`  // concrete instruction for the sub-agent
	ExpectedOutput string   `json:"expected_output"`
	Verification   string   `json:"verification"`
	Rollback       string   `json:"rollback"`
	Parallelizable bool     `json:"parallelizable"`

	// Result is filled after execution (not produced by the planner).
	Result string `json:"-"`
}

// Plan is the full control strategy for a task.
type Plan struct {
	Goal  string `json:"goal"`
	Tasks []Task `json:"tasks"`
}

// Issue is a single finding from plan review.
type Issue struct {
	Dimension string `json:"dimension"` // goal | dependency | resource | safety | verification | rollback
	Message   string `json:"message"`
	Blocking  bool   `json:"blocking"`
}

// ReviewVerdict is the outcome of reviewing a plan.
type ReviewVerdict struct {
	Approved bool    `json:"approved"`
	Issues   []Issue `json:"issues"`
}

// Blocking reports whether any issue must block execution.
func (v ReviewVerdict) Blocking() bool {
	for _, i := range v.Issues {
		if i.Blocking {
			return true
		}
	}
	return false
}

// Verdict is the outcome of verifying a task or the whole run.
type Verdict struct {
	Passed bool   `json:"passed"`
	Reason string `json:"reason"`
}

// writeConflict reports whether two tasks contend on writes or read-write, so
// the scheduler can decide whether they may run in parallel.
func writeConflict(a, b Task) bool {
	if hasSideEffect(a) || hasSideEffect(b) {
		return true
	}
	// write-write or read-write overlap on any path prefix.
	if overlaps(a.WriteSet, b.WriteSet) || overlaps(a.WriteSet, b.ReadSet) || overlaps(b.WriteSet, a.ReadSet) {
		return true
	}
	return false
}

func hasSideEffect(t Task) bool { return len(t.SideEffects) > 0 }

func overlaps(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y || pathPrefix(x, y) || pathPrefix(y, x) {
				return true
			}
		}
	}
	return false
}

// pathPrefix reports whether glob/path a covers b at a coarse level.
func pathPrefix(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	// Treat "**"/"*" as broad; conservatively conflict on shared roots.
	ra := rootOf(a)
	rb := rootOf(b)
	return ra != "" && ra == rb
}

func rootOf(p string) string {
	for i := 0; i < len(p); i++ {
		if p[i] == '/' || p[i] == '*' {
			return p[:i]
		}
	}
	return p
}
