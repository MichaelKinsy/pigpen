package guardrails

import (
	"regexp"
	"strings"
)

// The permission gate (extensions/permission-gate): the dangerous-command rule,
// the auto-deny and allow pattern checks, the session grants, and the tool_call
// handler that turns a match into a block, a notification or a prompt.

const permissionGateFeatureID = "permissionGate"

// PermissionGateMeta is the metadata a match carries, so a block event, a
// delegate and the prompt all name the same pattern.
type PermissionGateMeta struct {
	Command     string `json:"command"`
	Description string `json:"description"`
	Pattern     string `json:"pattern"`
}

// PermissionGateRuleOptions is the rule's config slice.
type PermissionGateRuleOptions struct {
	Patterns           []PatternConfig
	UseBuiltinMatchers bool
}

// CreatePermissionGateRule is the rule that flags a dangerous command. File
// actions always pass: this gate only judges commands.
func CreatePermissionGateRule(options PermissionGateRuleOptions) Rule {
	compiled := compileCommandPatterns(options.Patterns)
	return Rule{
		Key: "permission-gate.dangerous-command",
		Check: func(action Action) RuleResult {
			if action.Kind != "command" {
				return RuleResult{Kind: "pass"}
			}
			match := checkDangerousCommand(DangerousCommandCheckOptions{
				Command:            action.Command,
				Patterns:           compiled,
				UseBuiltinMatchers: options.UseBuiltinMatchers,
				FallbackPatterns:   options.Patterns,
			})
			if match == nil {
				return RuleResult{Kind: "pass"}
			}
			return RuleResult{
				Kind:   "match",
				Reason: match.Description,
				Metadata: PermissionGateMeta{
					Command:     action.Command,
					Description: match.Description,
					Pattern:     match.Pattern,
				},
			}
		},
	}
}

// MatchCommandPattern returns the first configured pattern the command matches,
// or nil.
func MatchCommandPattern(command string, patterns []PatternConfig) *PatternConfig {
	compiled := compileCommandPatterns(patterns)
	for i, pattern := range compiled {
		if pattern.Test(command) {
			return &patterns[i]
		}
	}
	return nil
}

// MatchesAnyCommandPattern reports whether any configured pattern matches.
func MatchesAnyCommandPattern(command string, patterns []PatternConfig) bool {
	return MatchCommandPattern(command, patterns) != nil
}

// FormatAutoDenyReason is the block reason for an auto-denied command.
func FormatAutoDenyReason(pattern PatternConfig) string {
	if description := strings.TrimSpace(pattern.Description); description != "" {
		return "Command auto-denied: " + description
	}
	return "Command matched auto-deny pattern and was blocked automatically."
}

// IsCommandAllowed reports whether an allow pattern covers the command.
func IsCommandAllowed(command string, patterns []PatternConfig) bool {
	for _, pattern := range compileCommandPatterns(patterns) {
		if pattern.Test(command) {
			return true
		}
	}
	return false
}

var exactPatternEscaper = regexp.MustCompile(`[.*+?^${}()|[\]\\]`)

// ExactCommandPattern is a regex matching one command and nothing longer: a
// session grant must not widen to a prefix of another command.
func ExactCommandPattern(command string) string {
	escaped := exactPatternEscaper.ReplaceAllString(command, `\$0`)
	return `^(?:` + escaped + `)\z`
}

// SaveCommandSessionGrant appends the command's exact-match grant to the memory
// scope, so the next matching call passes without a prompt.
func SaveCommandSessionGrant(loader *ConfigLoader, command string) error {
	resolved := loader.Config()
	patterns := append([]PatternConfig{}, resolved.PermissionGate.AllowedPatterns...)
	patterns = append(patterns, PatternConfig{Pattern: ExactCommandPattern(command), Regex: true})
	list := make([]any, len(patterns))
	for i, pattern := range patterns {
		list[i] = map[string]any{"pattern": pattern.Pattern, "regex": true}
	}
	return loader.Save("memory", Config{"permissionGate": map[string]any{"allowedPatterns": list}})
}

// ToolCallEvent is the part of Pi's tool_call event the gate reads.
type ToolCallEvent struct {
	ToolName string
	Input    map[string]any
}

// ToolCallResult is a block reply; nil from the handler means the call proceeds.
type ToolCallResult struct {
	Block     bool   `json:"block"`
	Reason    string `json:"reason,omitempty"`
	Terminate bool   `json:"terminate,omitempty"`
}

// GateUI is the dialog and notice surface the gate drives. The extension
// implements it on the SDK Context.
type GateUI interface {
	HasUI() bool
	Confirm(command, reason string, inputGuardMs int) (string, error)
	Select(title string, options []string) (string, bool, error)
	Notify(message, level string)
	Abort()
	// Delegation is the session the delegates run in: cwd, mode and widget.
	Delegation() DelegationContext
}

// PermissionGateOptions is what the gate needs from its host.
type PermissionGateOptions struct {
	Config   func() ResolvedConfig
	Recorder DecisionRecorder
	Bus      EventBus
	Save     func(command string) error
}

// PermissionGate is the permission-gate extension's logic: the tool_call
// handler and the bus subscriptions it registers.
type PermissionGate struct {
	options PermissionGateOptions
	roster  *DelegateRoster
}

// NewPermissionGate returns the gate and starts listening for delegates.
func NewPermissionGate(options PermissionGateOptions) *PermissionGate {
	return &PermissionGate{options: options, roster: NewDelegateRoster(options.Bus)}
}

// Register subscribes the feature request and the deprecated prompt alias.
func (g *PermissionGate) Register() {
	g.options.Bus.On(GUARDRAILS_FEATURE_REQUEST_EVENT, func(any) {
		g.options.Bus.Emit(GUARDRAILS_FEATURE_REGISTER_EVENT, CreateFeatureRegisterPayload(permissionGateFeatureID))
	})
	SetupLegacyPromptEventAlias(g.options.Bus, permissionGateFeatureID)
}

func (g *PermissionGate) emitBlocked(action Action, reason, source string, metadata any, context *EventContext) {
	g.options.Bus.Emit(GUARDRAILS_ACTION_BLOCKED_EVENT, ActionBlockedPayload{
		EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()},
		Feature:   permissionGateFeatureID,
		Action:    action,
		Reason:    reason,
		Block:     BlockInfo{Source: source, Metadata: metadata},
		Context:   context,
	})
}

// HandleToolCall decides one tool call: nil lets it run, a result blocks it.
func (g *PermissionGate) HandleToolCall(event ToolCallEvent, ui GateUI) (*ToolCallResult, error) {
	config := g.options.Config()
	if !config.Enabled || !config.Features[permissionGateFeatureID] {
		return nil, nil
	}
	if event.ToolName != "bash" && event.ToolName != "powershell" {
		return nil, nil
	}

	command, _ := event.Input["command"].(string)
	action := Action{Kind: "command", Command: command, Origin: event.ToolName}
	eventContext := &EventContext{ToolName: event.ToolName, Input: event.Input}

	if IsCommandAllowed(command, config.PermissionGate.AllowedPatterns) {
		return nil, nil
	}

	if match := MatchCommandPattern(command, config.PermissionGate.AutoDenyPatterns); match != nil {
		reason := FormatAutoDenyReason(*match)
		g.emitBlocked(action, reason, "permission", *match, eventContext)
		return &ToolCallResult{Block: true, Reason: reason, Terminate: match.Terminate}, nil
	}

	safety, err := CheckActionErr(action, []Rule{CreatePermissionGateRule(PermissionGateRuleOptions{
		Patterns:           config.PermissionGate.Patterns,
		UseBuiltinMatchers: config.PermissionGate.UseBuiltinMatchers,
	})})
	if err != nil {
		return nil, err
	}
	if safety.Kind == "safe" {
		return nil, nil
	}

	g.options.Bus.Emit(GUARDRAILS_RISK_DETECTED_EVENT, RiskDetectedPayload{
		EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()},
		Feature:   permissionGateFeatureID,
		Risk:      safety,
		Context:   eventContext,
	})

	if !config.PermissionGate.RequireConfirmation {
		ui.Notify("Dangerous command detected: "+safety.Reason, "warning")
		return nil, nil
	}

	if !ui.HasUI() {
		reason := "Dangerous command blocked (no UI to confirm): " + safety.Reason
		g.emitBlocked(safety.Action, reason, "nonInteractive", safety.Metadata, eventContext)
		return &ToolCallResult{Block: true, Reason: reason}, nil
	}

	delegated := DelegateDecision(g.options.Recorder, g.roster, DelegationRequest{
		Feature:  permissionGateFeatureID,
		Action:   safety.Action,
		Reason:   safety.Reason,
		Metadata: safety.Metadata,
		ToolName: event.ToolName,
		Input:    event.Input,
	}, ui.Delegation(), config.Delegation.TimeoutMs)
	if delegated != nil {
		if delegated.Verdict == "allow" {
			return nil, nil
		}
		if delegated.Verdict == "block" {
			reason := "Blocked by decision delegate: " + delegated.Reason
			g.emitBlocked(safety.Action, reason, "delegate", map[string]any{"risk": safety.Metadata, "delegation": delegated}, eventContext)
			return &ToolCallResult{Block: true, Reason: reason}, nil
		}
	}

	promptOpened := CreatePromptOpenedPayload(PromptEventDetails{
		Feature: permissionGateFeatureID,
		Action:  safety.Action,
		Reason:  safety.Reason,
		Prompt:  Prompt{Kind: "permission", Metadata: safety.Metadata},
		Context: eventContext,
	})
	g.options.Bus.Emit(GUARDRAILS_PROMPT_OPENED_EVENT, promptOpened)

	var result string
	func() {
		defer func() {
			g.options.Bus.Emit(GUARDRAILS_PROMPT_CLOSED_EVENT, CreatePromptClosedPayload(promptOpened))
		}()
		result, err = confirmWithUI(ui, command, safety.Reason, config.Prompts.InputGuardMs)
	}()
	if err != nil {
		return nil, err
	}

	switch result {
	case "allow":
		return nil, nil
	case "allow-session":
		if g.options.Save != nil {
			if err := g.options.Save(command); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case "stop":
		reason := "User declined and stopped dangerous command"
		g.emitBlocked(safety.Action, reason, "user-stop", safety.Metadata, eventContext)
		ui.Abort()
		return &ToolCallResult{Block: true, Reason: reason}, nil
	}

	reason := "User denied dangerous command"
	g.emitBlocked(safety.Action, reason, "user", safety.Metadata, eventContext)
	return &ToolCallResult{Block: true, Reason: reason}, nil
}

// confirmWithUI asks through the component, then through the select dialog when
// the host's custom UI answered nothing (RPC mode does exactly that).
func confirmWithUI(ui GateUI, command, reason string, inputGuardMs int) (string, error) {
	answer, err := ui.Confirm(command, reason, inputGuardMs)
	if err != nil {
		return "", err
	}
	if answer != "" {
		return answer, nil
	}
	selection, ok, err := ui.Select("Dangerous command: "+reason+"\n\n"+indentLines(command), []string{
		"Allow once", "Allow for session", "Deny", "Decline and stop",
	})
	if err != nil {
		return "", err
	}
	if !ok {
		return "deny", nil
	}
	switch selection {
	case "Allow once":
		return "allow", nil
	case "Allow for session":
		return "allow-session", nil
	case "Decline and stop":
		return "stop", nil
	}
	return "deny", nil
}

// indentLines prefixes every line, as the RPC fallback title's four spaces do.
func indentLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = "    " + line
	}
	return strings.Join(lines, "\n")
}
