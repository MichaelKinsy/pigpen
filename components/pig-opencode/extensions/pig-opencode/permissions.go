package pigopencode

import (
	"fmt"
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

// BuiltinAgents returns the built-in OpenCode v1.19.6 agents in canonical order.
func BuiltinAgents() map[string]BuiltinAgentInfo {
	defaults := defaultBasePermissionRules()
	return map[string]BuiltinAgentInfo{
		"build": {
			Name:        "build",
			Description: "The default agent. Executes tools based on configured permissions.",
			Mode:        "primary",
			Rules:       append(cloneRules(defaults), PermissionRule{Permission: "question", Pattern: "*", Action: ActionAllow}),
		},
		"plan": {
			Name:        "plan",
			Description: "Plan mode. Disallows all edit tools.",
			Mode:        "primary",
			Rules: append(cloneRules(defaults),
				PermissionRule{Permission: "question", Pattern: "*", Action: ActionAllow},
				PermissionRule{Permission: "edit", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "edit", Pattern: ".opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "edit", Pattern: "**/.opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "write", Pattern: "*", Action: ActionDeny},
				PermissionRule{Permission: "write", Pattern: ".opencode/plans/*.md", Action: ActionAllow},
				PermissionRule{Permission: "write", Pattern: "**/.opencode/plans/*.md", Action: ActionAllow},
			),
		},
		"general": {
			Name:        "general",
			Description: "General-purpose agent for researching complex questions and executing multi-step tasks.",
			Mode:        "subagent",
			Rules: append(cloneRules(defaults),
				PermissionRule{Permission: "todowrite", Pattern: "*", Action: ActionDeny},
			),
		},
		"explore": {
			Name:        "explore",
			Description: "Fast agent specialized for exploring codebases.",
			Mode:        "subagent",
			Rules: []PermissionRule{
				{Permission: "*", Pattern: "*", Action: ActionDeny},
				{Permission: "grep", Pattern: "*", Action: ActionAllow},
				{Permission: "glob", Pattern: "*", Action: ActionAllow},
				{Permission: "read", Pattern: "*", Action: ActionAllow},
				{Permission: "bash", Pattern: "*", Action: ActionAllow},
				{Permission: "webfetch", Pattern: "*", Action: ActionAllow},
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

// parsePermissionConfig converts a JSON-decoded permission value (string or map)
// into an ordered list of PermissionRules.
func parsePermissionConfig(raw any) []PermissionRule {
	var rules []PermissionRule
	switch v := raw.(type) {
	case string:
		if act := normalizeAction(v); act != "" {
			rules = append(rules, PermissionRule{Permission: "*", Pattern: "*", Action: act})
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, perm := range keys {
			val := v[perm]
			switch pv := val.(type) {
			case string:
				if act := normalizeAction(pv); act != "" {
					rules = append(rules, PermissionRule{Permission: perm, Pattern: "*", Action: act})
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
								Permission: perm,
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
		if custom, ok := cfg.CustomAgents[agentName]; ok && custom.Permission != nil {
			rules = append(rules, parsePermissionConfig(custom.Permission)...)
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
	normalizedPattern := filepath.ToSlash(expandHomePath(pattern))
	basePattern := filepath.Base(normalizedPattern)

	matched := PermissionAction("")
	for _, r := range pe.rules {
		if !globMatch(r.Permission, permission) {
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
	// Plan mode additionally blocks mutating bash commands.
	if agentName == "plan" && permission == "bash" && isMutatingBashCommand(pattern) {
		return fmt.Errorf("permission denied in plan mode: mutating bash command %q is disallowed; switch to /build to make changes", truncateSingleLine(pattern, 80))
	}

	action := pe.Evaluate(permission, pattern)
	switch action {
	case ActionAllow:
		return nil
	case ActionDeny:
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
