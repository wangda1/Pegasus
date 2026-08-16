package plan

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/policy"
)

// Verifier judges whether a task's result satisfies its success criteria. It is
// the feedback comparator of the control loop.
type Verifier interface {
	Verify(ctx context.Context, task Task, pol policy.RuntimePolicy) Verdict
}

// LLMVerifier uses the model as a rubric judge over the task's declared
// expected_output/verification and the executor's reported result.
type LLMVerifier struct {
	model llm.Model
	log   *plog.Logger
}

func NewLLMVerifier(model llm.Model, logger *plog.Logger) *LLMVerifier {
	return &LLMVerifier{model: model, log: logger.Component("verifier")}
}

const verifierSystem = `You are a strict verification judge for a code agent. Given a sub-task's objective, its expected output / verification criteria, and the executor's reported result, decide whether the task was actually accomplished. Be skeptical: if the result does not clearly demonstrate success (e.g. no evidence of a passing build/test), fail it.

Reply ONLY as JSON: {"passed": true|false, "reason": "short justification"}.`

func (v *LLMVerifier) Verify(ctx context.Context, task Task, pol policy.RuntimePolicy) Verdict {
	if pol.VerificationLevel == policy.VerifyNone {
		return Verdict{Passed: true, Reason: "verification disabled"}
	}
	user := fmt.Sprintf("Objective:\n%s\n\nExpected output / verification:\n%s\n\nExecutor result:\n%s",
		task.Objective, join(task.ExpectedOutput, task.Verification), task.Result)

	resp, err := v.model.Complete(ctx, llm.Request{
		Temperature: 0,
		JSONObject:  true,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: verifierSystem},
			{Role: llm.RoleUser, Content: user},
		},
	})
	if err != nil {
		// Fail open to non-blocking: report as unverified rather than crash.
		v.log.Warn("verifier model call failed", "err", err)
		return Verdict{Passed: false, Reason: "verifier unavailable: " + err.Error()}
	}
	var out Verdict
	s := strings.TrimSpace(resp.Content)
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	if j := strings.LastIndex(s, "}"); j >= 0 {
		s = s[:j+1]
	}
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return Verdict{Passed: false, Reason: "unparseable verdict: " + resp.Content}
	}
	v.log.Info("verified", "task", task.ID, "passed", out.Passed)
	return out
}

func join(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "\n" + b
	}
}
