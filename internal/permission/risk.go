package permission

import (
	"regexp"
	"strings"

	"pegasus/internal/policy"
)

// dangerPattern couples a regex over a bash command with a risk classification
// and human-readable reason. This is the Semantic-Risk layer: it understands
// the intent of an action (delete, exfiltrate, escalate, touch credentials).
type dangerPattern struct {
	re     *regexp.Regexp
	risk   policy.RiskLevel
	reason string
	// block forces denial regardless of approval (irreversible / out of scope).
	block bool
}

var dangerPatterns = []dangerPattern{
	{regexp.MustCompile(`\brm\s+(-[a-zA-Z]*\s+)*(-rf|-fr|-r\s+-f)\b`), policy.RiskHigh, "recursive force delete", false},
	{regexp.MustCompile(`\brm\s+-rf\s+(/|~|\$HOME|/\*)\s*$`), policy.RiskHigh, "delete of root/home", true},
	{regexp.MustCompile(`:\(\)\s*\{\s*:\|:&\s*\}`), policy.RiskHigh, "fork bomb", true},
	{regexp.MustCompile(`\bmkfs\b|\bdd\s+if=.*of=/dev/`), policy.RiskHigh, "disk/device write", true},
	{regexp.MustCompile(`\b(shutdown|reboot|halt|poweroff)\b`), policy.RiskHigh, "host power control", true},
	{regexp.MustCompile(`\bchmod\s+-R\s+777\b`), policy.RiskMedium, "world-writable recursive chmod", false},
	{regexp.MustCompile(`\b(curl|wget)\b.*\|\s*(sudo\s+)?(sh|bash)\b`), policy.RiskHigh, "pipe remote script to shell", false},
	{regexp.MustCompile(`\bsudo\b`), policy.RiskHigh, "privilege escalation", false},
	{regexp.MustCompile(`\bgit\s+push\b`), policy.RiskMedium, "push to remote", false},
	{regexp.MustCompile(`\b(curl|wget|nc|scp|ssh)\b`), policy.RiskMedium, "network egress", false},
	{regexp.MustCompile(`>\s*/etc/|>\s*/dev/|>\s*/sys/`), policy.RiskHigh, "write to system path", true},
	{regexp.MustCompile(`\b(id_rsa|id_ed25519|\.aws/credentials|\.ssh/|/etc/shadow|\.env)\b`), policy.RiskHigh, "access to credentials", false},
}

// assessBash returns the highest risk matched for a shell command and whether
// it must be hard-blocked.
func assessBash(command string) (policy.RiskLevel, string, bool) {
	risk := policy.RiskLow
	reason := ""
	block := false
	for _, p := range dangerPatterns {
		if p.re.MatchString(command) {
			if riskRank(p.risk) > riskRank(risk) {
				risk = p.risk
				reason = p.reason
			}
			if p.block {
				block = true
				reason = p.reason
			}
		}
	}
	// Any command that mutates without an obvious pattern is at least medium.
	if risk == policy.RiskLow && mutatesShell(command) {
		risk = policy.RiskMedium
		reason = "state-changing shell command"
	}
	return risk, reason, block
}

var mutatingShellVerbs = regexp.MustCompile(`\b(mv|cp|rm|mkdir|touch|tee|install|make|go\s+build|go\s+install|npm\s+install|pip\s+install|apt|yum|sed\s+-i|git\s+(commit|reset|checkout|clean))\b`)

func mutatesShell(cmd string) bool {
	return mutatingShellVerbs.MatchString(cmd) || strings.Contains(cmd, ">") || strings.Contains(cmd, ">>")
}

func riskRank(r policy.RiskLevel) int {
	switch r {
	case policy.RiskHigh:
		return 3
	case policy.RiskMedium:
		return 2
	default:
		return 1
	}
}
