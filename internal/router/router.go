// Package router implements the Task Router and Mode Controller: it classifies
// an incoming task by complexity/risk and produces a RuntimePolicy that bounds
// the rest of the run. It combines cheap heuristics with an optional LLM
// classifier for ambiguous cases.
package router

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/policy"
)

// Router is the extension point for task classification.
type Router interface {
	Classify(ctx context.Context, task string) (policy.RuntimePolicy, error)
}

// HeuristicRouter uses keyword/shape heuristics first and falls back to an LLM
// classifier when the signal is weak. If model is nil, only heuristics apply.
type HeuristicRouter struct {
	model   llm.Model
	log     *plog.Logger
	autoYes bool
	maxIter int
}

// New builds a router. autoYes toggles the approval policy to "never".
func New(model llm.Model, logger *plog.Logger, autoYes bool, maxIter int) *HeuristicRouter {
	return &HeuristicRouter{model: model, log: logger.Component("router"), autoYes: autoYes, maxIter: maxIter}
}

// NOTE: Go's regexp \b is an ASCII word boundary and never matches around CJK
// characters, so Chinese keywords must be matched WITHOUT \b. English keywords
// keep \b to avoid substring false positives (e.g. "add" in "address").
var (
	// actionVerbs suggest a task that needs to change state (→ Plan-Act).
	actionVerbs = regexp.MustCompile(`(创建|新建|修改|更改|实现|编写|写入|写一?个|写代码|保存|修复|重构|删除|移动|重命名|运行|执行|构建|编译|测试|部署|生成|添加|集成|安装|提交)|(?i)\b(create|implement|write|save|fix|refactor|delete|remove|move|rename|run|execute|build|compile|test|deploy|generate|add|install|edit|modify|commit)\b`)
	// questionMarkers suggest a pure Q&A (→ Fast Path).
	questionMarkers = regexp.MustCompile(`(什么是|为什么|解释|如何理解|是否|区别)|(?i)\b(what is|why|explain|how does|difference between)\b`)
	// preferenceMarkers signal a user-preference / personalized request. Such
	// tasks should recall memory/KB even on the Fast Path so answers reflect the
	// user's stored preferences and conventions. (CJK terms carry no \b.)
	preferenceMarkers = regexp.MustCompile(`(你的|我的|我们|咱们|偏好|习惯|喜欢|风格|个人)|(?i)\b(yours?|mine|my|our|prefer|preference|preferred|usually|habit)\b`)
)

// Classify returns a RuntimePolicy for the task.
func (r *HeuristicRouter) Classify(ctx context.Context, task string) (policy.RuntimePolicy, error) {
	mode := r.heuristicMode(task)

	// Ambiguous (no strong signal) and an LLM is available → ask the model.
	if mode == "" && r.model != nil {
		if m, ok := r.llmMode(ctx, task); ok {
			mode = m
		}
	}
	if mode == "" {
		mode = policy.ModePlanAct // safe default: prefer structure over speed
	}

	pol := r.policyFor(mode)
	// User-preference-flavored tasks recall knowledge even on the Fast Path.
	if preferenceMarkers.MatchString(task) {
		pol.RetrieveKnowledge = true
		if pol.Mode == policy.ModeFastPath {
			pol.Rationale += " + preference-aware knowledge recall"
		}
	}
	r.log.Info("routed", "mode", pol.Mode, "temperature", pol.Temperature,
		"retrieve_knowledge", pol.RetrieveKnowledge, "rationale", pol.Rationale)
	return pol, nil
}

func (r *HeuristicRouter) heuristicMode(task string) policy.AgentMode {
	t := strings.TrimSpace(task)
	hasAction := actionVerbs.MatchString(t)
	isQuestion := questionMarkers.MatchString(t)

	switch {
	case hasAction:
		return policy.ModePlanAct
	case isQuestion && !hasAction:
		return policy.ModeFastPath
	case len(t) < 60 && !hasAction:
		return policy.ModeFastPath
	default:
		return "" // ambiguous
	}
}

// llmMode asks the model to classify when heuristics are inconclusive.
func (r *HeuristicRouter) llmMode(ctx context.Context, task string) (policy.AgentMode, bool) {
	req := llm.Request{
		Temperature: 0,
		JSONObject:  true,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: "You are a task router. Classify the user's task as either \"fast_path\" (a simple question or trivial action, no multi-step changes) or \"plan_act\" (multi-step coding/engineering work that changes files or runs commands). Reply ONLY as JSON: {\"mode\":\"fast_path|plan_act\",\"reason\":\"...\"}."},
			{Role: llm.RoleUser, Content: task},
		},
	}
	resp, err := r.model.Complete(ctx, req)
	if err != nil {
		r.log.Warn("llm classify failed, using default", "err", err)
		return "", false
	}
	var out struct {
		Mode   string `json:"mode"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Content)), &out); err != nil {
		return "", false
	}
	switch out.Mode {
	case "fast_path":
		return policy.ModeFastPath, true
	case "plan_act":
		return policy.ModePlanAct, true
	default:
		return "", false
	}
}

// policyFor materializes a full RuntimePolicy for a mode.
func (r *HeuristicRouter) policyFor(mode policy.AgentMode) policy.RuntimePolicy {
	approval := policy.ApprovalOnRisk
	if r.autoYes {
		approval = policy.ApprovalNever
	}

	switch mode {
	case policy.ModeFastPath:
		return policy.RuntimePolicy{
			Mode:              policy.ModeFastPath,
			Temperature:       0.2,
			MaxIterations:     6,
			MaxBranches:       1,
			ToolPolicy:        policy.ToolReadOnly,
			ApprovalPolicy:    approval,
			VerificationLevel: policy.VerifyNone,
			RetrieveKnowledge: false, // Fast Path skips recall unless preference-flagged
			Rationale:         "low complexity / read-only Q&A → fast path",
		}
	default:
		return policy.RuntimePolicy{
			Mode:              policy.ModePlanAct,
			Temperature:       0.3,
			MaxIterations:     r.maxIter,
			MaxBranches:       3,
			ToolPolicy:        policy.ToolWorkspaceWrite,
			ApprovalPolicy:    approval,
			VerificationLevel: policy.VerifyBasic,
			RetrieveKnowledge: true, // Plan-Act always recalls top-N clues first
			Rationale:         "multi-step / state-changing task → plan-act with verification",
		}
	}
}
