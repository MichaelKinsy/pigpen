package pigopencode

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// PermissionAction is the action for a permission rule: "allow", "deny", or "ask".
type PermissionAction string

const (
	ActionAllow PermissionAction = "allow"
	ActionDeny  PermissionAction = "deny"
	ActionAsk   PermissionAction = "ask"
)

// PermissionRule represents a single (permissionKey, pattern, action) rule.
// Rules are evaluated in order; the last matching rule wins.
type PermissionRule struct {
	Permission string
	Pattern    string
	Action     PermissionAction
}

// BuiltinAgentInfo describes a built-in OpenCode agent.
type BuiltinAgentInfo struct {
	Name        string
	Description string
	Mode        string // "primary" or "subagent"
	Hidden      bool
	Rules       []PermissionRule
}

// PlanDirectory returns the OpenCode v2.4.3 plan directory (~/.opencode/plan).
func PlanDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".opencode/plan"
	}
	return filepath.Join(home, ".opencode", "plan")
}

// normalizePermissionKey maps v1 and v2 tool permission keys onto canonical v2 names
// so both v1 (`bash`, `task`, `apply_patch`) and v2 (`shell`, `subagent`, `patch`)
// rules match identically in either direction.
func normalizePermissionKey(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "bash", "shell":
		return "shell"
	case "task", "subagent":
		return "subagent"
	case "apply_patch", "patch":
		return "patch"
	default:
		return strings.TrimSpace(key)
	}
}

// BuiltinAgents returns the built-in OpenCode v2.4.3 agents.
func BuiltinAgents() map[string]BuiltinAgentInfo {
	defaults := defaultBasePermissionRules()
	planDir := filepath.ToSlash(PlanDirectory())
	return map[string]BuiltinAgentInfo{
		"build": {
			Name:        "build",
			Description: "The default agent. Executes tools based on configured permissions.",
			Mode:        "primary",
			Rules: append(cloneRules(defaults),
				PermissionRule{Permission: "question", Pattern: "*", Action: ActionAllow},
			),
		},
		"plan": {
			Name:        "plan",
			Description: "Read-only agent for exploring the codebase and planning work before implementation.",
			Mode:        "primary",
			Rules: append(cloneRules(defaults),
				PermissionRule{Permission: "question", Pattern: "*", Action: ActionAllow},
				PermissionRule{Permission: "edit", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "edit", Pattern: planDir + "/*", Action: ActionAllow},
				PermissionRule{Permission: "edit", Pattern: ".opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "edit", Pattern: "**/.opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "write", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "write", Pattern: planDir + "/*", Action: ActionAllow},
				PermissionRule{Permission: "write", Pattern: ".opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "write", Pattern: "**/.opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "patch", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "patch", Pattern: planDir + "/*", Action: ActionAllow},
				PermissionRule{Permission: "patch", Pattern: ".opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "patch", Pattern: "**/.opencode/plans/*.md", Action: ActionAllow},
			),
		},
		"general": {
			Name:        "general",
			Description: "General-purpose agent for researching complex questions and executing multi-step tasks. Use this agent to execute multiple units of work in parallel.",
			Mode:        "subagent",
			Rules: append(cloneRules(defaults),
				PermissionRule{Permission: "question", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "subagent", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "todowrite", Pattern: "*", Action: ActionDeny},
			),
		},
		"explore": {
			Name:        "explore",
			Description: "Fast agent specialized for exploring codebases.",
			Mode:        "subagent",
			Rules: []PermissionRule{
				{Permission: "*", Pattern: "*", Action: ActionDeny},
				{Permission: "shell", Pattern: "*", Action: ActionAllow},
				{Permission: "grep", Pattern: "*", Action: ActionAllow},
				{Permission: "glob", Pattern: "*", Action: ActionAllow},
				{Permission: "webfetch", Pattern: "*", Action: ActionAllow},
				{Permission: "websearch", Pattern: "*", Action: ActionAllow},
				{Permission: "read", Pattern: "*", Action: ActionAllow},
				{Permission: "read", Pattern: "*.env", Action: ActionAsk},
				{Permission: "read", Pattern: "*.env.*", Action: ActionAsk},
				{Permission: "read", Pattern: "*.env.example", Action: ActionAllow},
				{Permission: "subagent", Pattern: "*", Action: ActionDeny},
				{Permission: "external_directory", Pattern: "*", Action: ActionAllow},
			},
		},
	}
}

func defaultBasePermissionRules() []PermissionRule {
	return []PermissionRule{
		{Permission: "*", Pattern: "*", Action: ActionAllow},
		{Permission: "doom_loop", Pattern: "*", Action: ActionAsk},
		{Permission: "external_directory", Pattern: "*", Action: ActionAsk},
		{Permission: "question", Pattern: "*", Action: ActionDeny},
		{Permission: "read", Pattern: "*", Action: ActionAllow},
		{Permission: "read", Pattern: "*.env", Action: ActionAsk},
		{Permission: "read", Pattern: "*.env.*", Action: ActionAsk},
		{Permission: "read", Pattern: "*.env.example", Action: ActionAllow},
	}
}

func cloneRules(in []PermissionRule) []PermissionRule {
	out := make([]PermissionRule, len(in))
	copy(out, in)
	return out
}

// parsePermissionConfig converts a JSON-decoded permission value (v1 string/map
// or v2 array of {action, resource, effect}) into an ordered list of PermissionRules.
func parsePermissionConfig(raw any) []PermissionRule {
	var rules []PermissionRule
	switch v := raw.(type) {
	case string:
		if act := normalizeAction(v); act != "" {
			rules = append(rules, PermissionRule{Permission: "*", Pattern: "*", Action: act})
		}
	case []any:
		// v2.4.3 array format: [{ "action": "shell", "resource": "*", "effect": "deny" }]
		for _, item := range v {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			permStr, _ := obj["action"].(string)
			if permStr == "" {
				permStr, _ = obj["permission"].(string)
			}
			if permStr == "" {
				permStr = "*"
			}
			resStr, _ := obj["resource"].(string)
			if resStr == "" {
				resStr, _ = obj["pattern"].(string)
			}
			if resStr == "" {
				resStr = "*"
			}
			effStr, _ := obj["effect"].(string)
			if act := normalizeAction(effStr); act != "" {
				rules = append(rules, PermissionRule{
					Permission: normalizePermissionKey(permStr),
					Pattern:    expandHomePath(resStr),
					Action:     act,
				})
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, perm := range keys {
			normPerm := normalizePermissionKey(perm)
			val := v[perm]
			switch pv := val.(type) {
			case string:
				if act := normalizeAction(pv); act != "" {
					rules = append(rules, PermissionRule{Permission: normPerm, Pattern: "*", Action: act})
				}
			case map[string]any:
				pkeys := make([]string, 0, len(pv))
				for pk := range pv {
					pkeys = append(pkeys, pk)
				}
				sort.Strings(pkeys)
				for _, pat := range pkeys {
					if s, ok := pv[pat].(string); ok {
						if act := normalizeAction(s); act != "" {
							rules = append(rules, PermissionRule{
								Permission: normPerm,
								Pattern:    expandHomePath(pat),
								Action:     act,
							})
						}
					}
				}
			}
		}
	}
	return rules
}

func normalizeAction(s string) PermissionAction {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow":
		return ActionAllow
	case "deny":
		return ActionDeny
	case "ask":
		return ActionAsk
	default:
		return ""
	}
}

// PermissionEngine evaluates OpenCode last-match-wins permission rules.
type PermissionEngine struct {
	rules []PermissionRule
}

// NewPermissionEngine constructs an engine for the active agent + user overrides.
func NewPermissionEngine(agentName string, cfg *OpenCodeConfig) *PermissionEngine {
	builtins := BuiltinAgents()
	var rules []PermissionRule
	if bi, ok := builtins[agentName]; ok {
		rules = append(rules, bi.Rules...)
	} else {
		rules = append(rules, defaultBasePermissionRules()...)
	}
	if cfg != nil {
		if len(cfg.PermissionRules) > 0 {
			rules = append(rules, cfg.PermissionRules...)
		}
		if custom, ok := cfg.CustomAgents[agentName]; ok {
			if custom.Permission != nil {
				rules = append(rules, parsePermissionConfig(custom.Permission)...)
			}
			if custom.Permissions != nil {
				rules = append(rules, parsePermissionConfig(custom.Permissions)...)
			}
		}
	}
	return &PermissionEngine{rules: rules}
}

// Evaluate returns the winning PermissionAction for (permission, pattern).
// Last matching rule wins; defaults to ActionAsk if no rule matches.
func (pe *PermissionEngine) Evaluate(permission, pattern string) PermissionAction {
	if pe == nil {
		return ActionAllow
	}
	normPerm := normalizePermissionKey(permission)
	normalizedPattern := filepath.ToSlash(expandHomePath(pattern))
	basePattern := filepath.Base(normalizedPattern)

	matched := PermissionAction("")
	for _, r := range pe.rules {
		rulePerm := normalizePermissionKey(r.Permission)
		if !globMatch(rulePerm, normPerm) {
			continue
		}
		rulePat := filepath.ToSlash(expandHomePath(r.Pattern))
		if globMatch(rulePat, normalizedPattern) || (basePattern != "" && globMatch(rulePat, basePattern)) {
			matched = r.Action
		}
	}
	if matched == "" {
		return ActionAsk
	}
	return matched
}

// Check enforces permission for a tool invocation. If action is "deny", returns
// an error. If action is "ask" and ctx has UI, prompts via ctx.Confirm.
func (pe *PermissionEngine) Check(ctx sdk.Context, permission, pattern, agentName string) error {
	normPerm := normalizePermissionKey(permission)

	// Plan mode additionally blocks mutating shell/bash commands.
	if agentName == "plan" && normPerm == "shell" && isMutatingBashCommand(pattern) {
		return fmt.Errorf("permission denied in plan mode: mutating shell command %q is disallowed; switch to /build to make changes", truncateSingleLine(pattern, 80))
	}

	action := pe.Evaluate(normPerm, pattern)
	switch action {
	case ActionAllow:
		return nil
	case ActionDeny:
		if agentName == "plan" && (normPerm == "edit" || normPerm == "write" || normPerm == "patch") {
			return fmt.Errorf("Cannot use %s to modify files outside the Plan directory: %s", permission, PlanDirectory())
		}
		return fmt.Errorf("permission denied: %s on %q (agent: %s)", permission, truncateSingleLine(pattern, 80), agentName)
	case ActionAsk:
		if ctx.HasUI() {
			resp, err := ctx.Confirm(
				fmt.Sprintf("Allow %s?", permission),
				fmt.Sprintf("Agent %q requests %s on %s", agentName, permission, truncateSingleLine(pattern, 120)),
			)
			if err != nil {
				return fmt.Errorf("permission prompt failed for %s: %w", permission, err)
			}
			if allowed, ok := resp.(bool); ok && allowed {
				return nil
			}
			return fmt.Errorf("permission denied by user: %s on %q", permission, truncateSingleLine(pattern, 80))
		}
		// Non-interactive mode: allow unless explicitly denied.
		return nil
	default:
		return nil
	}
}

// isMutatingBashCommand detects common mutating shell commands in plan mode.
func isMutatingBashCommand(cmd string) bool {
	lower := strings.ToLower(strings.TrimSpace(cmd))
	if lower == "" {
		return false
	}
	// Redirections that write files.
	if strings.Contains(lower, " > ") || strings.Contains(lower, ">>") || strings.Contains(lower, " | tee ") {
		return true
	}
	mutatingPrefixes := []string{
		"rm ", "rm\t", "mv ", "cp ", "mkdir ", "rmdir ", "touch ", "chmod ", "chown ",
		"git commit", "git push", "git reset", "git checkout", "git merge", "git rebase",
		"git cherry-pick", "git revert", "git clean", "git rm", "git add", "git apply",
		"sed -i", "perl -i", "npm install", "npm i ", "yarn add", "pnpm add", "go get",
		"pip install", "cargo add",
	}
	for _, p := range mutatingPrefixes {
		if strings.HasPrefix(lower, p) || strings.Contains(lower, "&& "+p) || strings.Contains(lower, "; "+p) {
			return true
		}
	}
	return false
}

// globMatch matches pattern against text supporting *, ?, and **.
func globMatch(pattern, text string) bool {
	if pattern == "*" || pattern == "**" {
		return true
	}
	return matchWildcard(pattern, text)
}

func matchWildcard(pat, str string) bool {
	pIdx, sIdx := 0, 0
	starIdx, matchIdx := -1, 0

	for sIdx < len(str) {
		if pIdx < len(pat) && (pat[pIdx] == '?' || pat[pIdx] == str[sIdx]) {
			pIdx++
			sIdx++
		} else if pIdx < len(pat) && pat[pIdx] == '*' {
			// Collapse consecutive '*' (including '**').
			for pIdx < len(pat) && pat[pIdx] == '*' {
				pIdx++
			}
			starIdx = pIdx - 1
			matchIdx = sIdx
		} else if starIdx != -1 {
			pIdx = starIdx + 1
			matchIdx++
			sIdx = matchIdx
		} else {
			return false
		}
	}
	for pIdx < len(pat) && pat[pIdx] == '*' {
		pIdx++
	}
	return pIdx == len(pat)
}

func truncateSingleLine(s string, maxLen int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}
