package guardrails

import (
	"os"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The policies feature (extensions/guardrails): compiled file-protection rules
// and the bash target extraction that feeds them.

const policiesFeatureID = "policies"

// Protection is how hard a policy blocks.
const (
	ProtectionNoAccess = "noAccess"
	ProtectionReadOnly = "readOnly"
	ProtectionNone     = "none"
)

// PolicyMeta is the metadata a policy match carries.
type PolicyMeta struct {
	RuleID     string `json:"ruleId"`
	Protection string `json:"protection"`
	Path       string `json:"path"`
}

// CompiledPolicy is one policy with its patterns compiled.
type CompiledPolicy struct {
	ID              string
	Protection      string
	Patterns        []CompiledPattern
	AllowedPatterns []CompiledPattern
	OnlyIfExists    bool
	RespectCwd      bool
	BlockMessage    string
}

var defaultBlockMessages = map[string]string{
	ProtectionNoAccess: "Accessing {file} is not allowed. This file is protected. Ask the user if changes are needed.",
	ProtectionReadOnly: "Writing to {file} is not allowed. This file is read-only. Use the read tool to inspect it instead.",
	ProtectionNone:     "",
}

// BLOCKED_TOOLS is the tools each protection applies to.
var BLOCKED_TOOLS = map[string]map[string]bool{
	ProtectionNoAccess: {"read": true, "write": true, "edit": true, "bash": true, "grep": true, "find": true, "ls": true},
	ProtectionReadOnly: {"write": true, "edit": true, "bash": true},
	ProtectionNone:     {},
}

// CompilePolicies drops disabled and empty rules and compiles the rest.
func CompilePolicies(rules []PolicyRule) []CompiledPolicy {
	out := make([]CompiledPolicy, 0, len(rules))
	for _, rule := range rules {
		if rule.Enabled != nil && !*rule.Enabled {
			continue
		}
		if strings.TrimSpace(rule.ID) == "" || len(rule.Patterns) == 0 {
			continue
		}
		onlyIfExists, respectCwd := true, true
		if rule.OnlyIfExists != nil {
			onlyIfExists = *rule.OnlyIfExists
		}
		if rule.RespectCwd != nil {
			respectCwd = *rule.RespectCwd
		}
		blockMessage := rule.BlockMessage
		if blockMessage == "" {
			blockMessage = defaultBlockMessages[rule.Protection]
		}
		out = append(out, CompiledPolicy{
			ID:              rule.ID,
			Protection:      rule.Protection,
			Patterns:        compileFilePatterns(rule.Patterns),
			AllowedPatterns: compileFilePatterns(rule.AllowedPatterns),
			OnlyIfExists:    onlyIfExists,
			RespectCwd:      respectCwd,
			BlockMessage:    blockMessage,
		})
	}
	return out
}

// ProtectionRank orders protections: noAccess beats readOnly beats none.
func ProtectionRank(protection string) int {
	switch protection {
	case ProtectionNoAccess:
		return 2
	case ProtectionReadOnly:
		return 1
	}
	return 0
}

// NormalizeTarget is the path a policy is matched against: relative inside cwd,
// ~/ under home, absolute otherwise.
func NormalizeTarget(filePath, cwd string) string {
	if filePath == "~" || strings.HasPrefix(filePath, "~/") {
		return normalizeFilePath(filePath)
	}

	absolute := resolveFromCwd(expandHomePath(filePath), cwd)
	rel := relSlash(cwd, absolute)
	if rel == "" || (rel != ".." && !strings.HasPrefix(rel, "../")) {
		if rel == "" {
			return "."
		}
		return normalizeFilePath(rel)
	}

	normalizedHome := normalizeFilePath(expandHomePath("~"))
	normalizedAbsolute := normalizeFilePath(absolute)
	if strings.HasPrefix(normalizedAbsolute, normalizedHome+"/") {
		return normalizeFilePath("~/" + relSlash(expandHomePath("~"), absolute))
	}
	return normalizedAbsolute
}

// CandidateTargetForms is every spelling a policy may name the target by:
// cwd-relative, tilde, absolute.
func CandidateTargetForms(filePath, cwd string) []string {
	absolute := normalizeFilePath(resolveFromCwd(expandHomePath(filePath), cwd))
	forms := []string{}

	rel := normalizeFilePath(relSlash(cwd, absolute))
	if rel == "" || (rel != ".." && !strings.HasPrefix(rel, "../")) {
		if rel == "" {
			rel = "."
		}
		forms = append(forms, rel)
	}

	home := normalizeFilePath(expandHomePath("~"))
	if absolute == home {
		forms = append(forms, "~")
	} else if strings.HasPrefix(absolute, home+"/") {
		forms = append(forms, "~/"+absolute[len(home)+1:])
	}

	return append(forms, absolute)
}

// isLocationAnchored reports whether a glob pattern names an absolute location
// (`~` or `/`). A regex never is.
func isLocationAnchored(pattern CompiledPattern) bool {
	if pattern.Source.Regex {
		return false
	}
	value := normalizeFilePath(pattern.Source.Pattern)
	return value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, "/")
}

func isWithinCwdPath(filePath, cwd string) bool {
	absolute := resolveFromCwd(expandHomePath(filePath), cwd)
	rel := relSlash(cwd, absolute)
	return rel == "" || (rel != ".." && !strings.HasPrefix(rel, "../"))
}

func fileExistsAt(filePath, cwd string) bool {
	_, err := os.Stat(fromSlash(resolveFromCwd(expandHomePath(filePath), cwd)))
	return err == nil
}

// CreatePolicyRules is one rule per compiled policy.
func CreatePolicyRules(policies []CompiledPolicy, cwd string) []Rule {
	out := make([]Rule, len(policies))
	for i, policy := range policies {
		policy := policy
		out[i] = Rule{
			Key: "policies." + policy.ID,
			Check: func(action Action) RuleResult {
				return policyResult(policy, action, cwd)
			},
		}
	}
	return out
}

func policyResult(policy CompiledPolicy, action Action, cwd string) RuleResult {
	if action.Kind != "file" {
		return RuleResult{Kind: "pass"}
	}
	path := NormalizeTarget(action.Path, cwd)
	anchoredInPlay := !policy.RespectCwd || action.Unresolved || !isWithinCwdPath(action.Path, cwd)

	patterns := policy.Patterns
	if !anchoredInPlay {
		patterns = make([]CompiledPattern, 0, len(policy.Patterns))
		for _, pattern := range policy.Patterns {
			if !isLocationAnchored(pattern) {
				patterns = append(patterns, pattern)
			}
		}
	}

	forms := []string{path}
	if anchoredInPlay && !action.Unresolved {
		forms = CandidateTargetForms(action.Path, cwd)
	}

	anyMatch := func(compiled []CompiledPattern) bool {
		for _, pattern := range compiled {
			for _, form := range forms {
				if pattern.Test(form) {
					return true
				}
			}
		}
		return false
	}

	if !anyMatch(patterns) {
		return RuleResult{Kind: "pass"}
	}
	if anyMatch(policy.AllowedPatterns) {
		return RuleResult{Kind: "pass"}
	}
	if policy.OnlyIfExists && !action.Unresolved && !fileExistsAt(path, cwd) {
		return RuleResult{Kind: "pass"}
	}
	if policy.Protection == ProtectionNone {
		return RuleResult{Kind: "pass"}
	}
	return RuleResult{
		Kind:   "match",
		Reason: strings.ReplaceAll(policy.BlockMessage, "{file}", path),
		Metadata: PolicyMeta{
			RuleID:     policy.ID,
			Protection: policy.Protection,
			Path:       path,
		},
	}
}

// ExtractedTarget is a path a tool call touches, and whether it still holds an
// unexpanded shell expansion (so its real path is unknown).
type ExtractedTarget struct {
	Path       string
	Unresolved bool
}

// ExtractTargets is the paths a tool call touches that a policy could name.
func ExtractTargets(toolName string, input map[string]any, cwd string, policies []CompiledPolicy, options TargetsOptions) []ExtractedTarget {
	switch toolName {
	case "read", "write", "edit", "grep", "find", "ls":
		raw := strings.TrimSpace(inputString(input, "file_path"))
		if raw == "" {
			raw = strings.TrimSpace(inputString(input, "path"))
		}
		if raw == "" {
			return nil
		}
		return []ExtractedTarget{{Path: raw}}
	}
	if toolName != "bash" {
		return nil
	}

	command := inputString(input, "command")
	targets := map[string]bool{}
	order := []string{}

	matched := func(file string, unresolved bool) bool {
		var forms []string
		if unresolved {
			forms = []string{NormalizeTarget(file, cwd)}
		} else {
			forms = CandidateTargetForms(file, cwd)
		}
		for _, policy := range policies {
			for _, pattern := range policy.Patterns {
				for _, form := range forms {
					if pattern.Test(form) {
						return true
					}
				}
			}
		}
		return false
	}
	maybeAdd := func(candidate string, unresolved bool) {
		if candidate == "" || strings.HasPrefix(candidate, "-") {
			return
		}
		for _, file := range expandPolicyCandidate(candidate, cwd, options.Exec) {
			if !matched(file, unresolved) {
				continue
			}
			if _, seen := targets[file]; !seen {
				order = append(order, file)
			}
			// If the same path surfaces both resolved and unresolved, treat it
			// as unresolved — the safe direction for a guardrail.
			targets[file] = targets[file] || unresolved
		}
	}

	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		for _, token := range fallbackTokens(command) {
			if maybePathLike(token) {
				maybeAdd(token, false)
			}
		}
		return targetsOf(order, targets)
	}

	WalkCommands(file, func(cmd *syntax.CallExpr, redirects []*syntax.Redirect) bool {
		var words []*syntax.Word
		if cmd != nil {
			words = cmd.Args
		}
		commandName := ""
		if len(words) > 0 {
			commandName = wordToString(words[0])
		}
		if !takesNoFileOperands(commandName) {
			for _, word := range words[min(1, len(words)):] {
				maybeAdd(wordToString(word), wordHasExpansion(word))
			}
		}
		for _, redir := range redirects {
			if isFdDuplicationRedirect(redir) || isHeredocRedirect(redir) {
				continue
			}
			maybeAdd(wordToString(redir.Word), wordHasExpansion(redir.Word))
		}
		return false
	}, true)

	return targetsOf(order, targets)
}

func targetsOf(order []string, targets map[string]bool) []ExtractedTarget {
	out := make([]ExtractedTarget, len(order))
	for i, path := range order {
		out[i] = ExtractedTarget{Path: path, Unresolved: targets[path]}
	}
	return out
}

// expandCandidate expands a glob, keeping the candidate itself when nothing
// matches so an unmatched pattern is still checked.
func expandPolicyCandidate(candidate, cwd string, exec ExecFn) []string {
	if !hasGlobChars(candidate) {
		return []string{candidate}
	}
	if matches := expandGlob(candidate, cwd, exec); len(matches) > 0 {
		return matches
	}
	return []string{candidate}
}

// fallbackTokens tokenizes a command string when the AST parse fails.
func fallbackTokens(command string) []string {
	matches := fallbackTokenRegex.FindAllStringSubmatch(command, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		token := ""
		for _, group := range match[1:] {
			if group != "" {
				token = group
				break
			}
		}
		out = append(out, token)
	}
	return out
}

// GuardrailsOptions is what the policies hook needs from its host.
type GuardrailsOptions struct {
	Config   func() ResolvedConfig
	Bus      EventBus
	Targets  func(toolName string, input map[string]any, cwd string, policies []CompiledPolicy) []ExtractedTarget
	Loaded   func() map[string]bool
}

// GuardrailsPolicies is the policies extension's logic.
type GuardrailsPolicies struct{ options GuardrailsOptions }

// NewGuardrailsPolicies returns the policies hook.
func NewGuardrailsPolicies(options GuardrailsOptions) *GuardrailsPolicies {
	return &GuardrailsPolicies{options: options}
}

// HandleToolCall blocks a tool call that touches a protected file.
func (g *GuardrailsPolicies) HandleToolCall(event ToolCallEvent, cwd string) *ToolCallResult {
	config := g.options.Config()
	if !config.Enabled || !config.Features[policiesFeatureID] {
		return nil
	}

	policies := []CompiledPolicy{}
	for _, policy := range CompilePolicies(config.Policies.Rules) {
		if BLOCKED_TOOLS[policy.Protection][event.ToolName] {
			policies = append(policies, policy)
		}
	}
	if len(policies) == 0 {
		return nil
	}
	// Highest protection first, so a noAccess rule wins over a readOnly one.
	sortPoliciesByRank(policies)

	targets := g.targets(event.ToolName, event.Input, cwd, policies)
	rules := CreatePolicyRules(policies, cwd)

	for _, target := range targets {
		safety := CheckAction(Action{
			Kind:       "file",
			Path:       target.Path,
			Unresolved: target.Unresolved,
			Origin:     event.ToolName,
		}, rules)
		if safety.Kind == "safe" {
			continue
		}
		g.options.Bus.Emit(GUARDRAILS_ACTION_BLOCKED_EVENT, ActionBlockedPayload{
			EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()},
			Feature:   policiesFeatureID,
			Action:    safety.Action,
			Reason:    safety.Reason,
			Block:     BlockInfo{Source: "policy", Metadata: safety.Metadata},
			Context:   &EventContext{ToolName: event.ToolName, Input: event.Input},
		})
		return &ToolCallResult{Block: true, Reason: safety.Reason}
	}
	return nil
}

func (g *GuardrailsPolicies) targets(toolName string, input map[string]any, cwd string, policies []CompiledPolicy) []ExtractedTarget {
	if g.options.Targets != nil {
		return g.options.Targets(toolName, input, cwd, policies)
	}
	return ExtractTargets(toolName, input, cwd, policies, TargetsOptions{})
}

// sortPoliciesByRank is a stable sort by descending protection rank.
func sortPoliciesByRank(policies []CompiledPolicy) {
	for i := 1; i < len(policies); i++ {
		for j := i; j > 0 && ProtectionRank(policies[j].Protection) > ProtectionRank(policies[j-1].Protection); j-- {
			policies[j], policies[j-1] = policies[j-1], policies[j]
		}
	}
}
