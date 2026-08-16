// Package policy defines the RuntimePolicy control-strategy object and its
// enums. The Task Router produces a RuntimePolicy; the PermissionEngine,
// agent loop, planner and verifier consume it. Keeping it dependency-free
// avoids import cycles between those packages.
package policy

// AgentMode selects the loop shape for a task (fast vs deliberate).
type AgentMode string

const (
	// ModeFastPath handles low-risk, low-complexity tasks with a light ReAct loop.
	ModeFastPath AgentMode = "fast_path"
	// ModePlanAct handles multi-step tasks with plan → act → verify.
	ModePlanAct AgentMode = "plan_act"
)

// ToolPolicy governs which tools are exposed and whether writes are allowed.
type ToolPolicy string

const (
	// ToolReadOnly hides mutating tools entirely.
	ToolReadOnly ToolPolicy = "read_only"
	// ToolWorkspaceWrite allows mutation confined to the workspace.
	ToolWorkspaceWrite ToolPolicy = "workspace_write"
)

// ApprovalPolicy governs when high-risk actions require human approval.
type ApprovalPolicy string

const (
	// ApprovalNever auto-approves everything (non-interactive / --yes).
	ApprovalNever ApprovalPolicy = "never"
	// ApprovalOnRisk prompts only for medium/high-risk actions.
	ApprovalOnRisk ApprovalPolicy = "on_risk"
	// ApprovalAlways prompts for every mutating action.
	ApprovalAlways ApprovalPolicy = "always"
)

// VerificationLevel controls how rigorously task results are checked.
type VerificationLevel string

const (
	VerifyNone     VerificationLevel = "none"
	VerifyBasic    VerificationLevel = "basic"
	VerifyStrict   VerificationLevel = "strict"
)

// RiskLevel classifies an action's blast radius.
type RiskLevel string

const (
	RiskLow    RiskLevel = "low"
	RiskMedium RiskLevel = "medium"
	RiskHigh   RiskLevel = "high"
)

// RuntimePolicy is the control strategy chosen for a task. It bounds the
// agent's execution freedom while leaving reasoning freedom to the model.
type RuntimePolicy struct {
	Mode              AgentMode
	Temperature       float64
	MaxIterations     int
	MaxBranches       int
	ToolPolicy        ToolPolicy
	ApprovalPolicy    ApprovalPolicy
	VerificationLevel VerificationLevel
	// RetrieveKnowledge asks the runtime to recall memory/KB clues before acting.
	// It is set for Plan-Act tasks and for user-preference-flavored tasks (even
	// on the Fast Path), so personalized answers can draw on stored knowledge.
	RetrieveKnowledge bool
	// Rationale explains why the router chose this policy (for trajectory).
	Rationale string
}

// ReadOnly reports whether the tool policy forbids mutation.
func (p RuntimePolicy) ReadOnly() bool { return p.ToolPolicy == ToolReadOnly }
