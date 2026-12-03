package guardrails

import (
	"errors"
	"strings"
	"testing"
)

const (
	pgRulesFile   = "extensions/permission-gate/rules"
	pgGrantsFile  = "extensions/permission-gate/grants"
	pgPromptFile  = "extensions/permission-gate/prompt"
	pgIndexFile   = "extensions/permission-gate/index"
	pgDelegFile   = "extensions/permission-gate/delegation"
	pgFeature     = "permissionGate"
	testDanger    = "test danger"
	dangerousCmd  = "dangerous-cmd"
)

func TestPermissionGateRules(t *testing.T) {
	tw(t, pgRulesFile, "passes file actions", func(t *testing.T) {
		rule := CreatePermissionGateRule(PermissionGateRuleOptions{
			Patterns:           []PatternConfig{{Pattern: "rm -rf", Description: "recursive delete"}},
			UseBuiltinMatchers: false,
		})
		if got := rule.Check(Action{Kind: "file", Path: "package.json"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, pgRulesFile, "matches configured dangerous command patterns", func(t *testing.T) {
		rule := CreatePermissionGateRule(PermissionGateRuleOptions{
			Patterns:           []PatternConfig{{Pattern: "terraform destroy", Description: "Destroy infra"}},
			UseBuiltinMatchers: false,
		})
		got := rule.Check(Action{Kind: "command", Command: "terraform destroy -auto-approve"})
		if got.Kind != "match" || got.Reason != "Destroy infra" {
			t.Fatalf("result = %+v", got)
		}
		meta, ok := got.Metadata.(PermissionGateMeta)
		if !ok {
			t.Fatalf("metadata = %#v", got.Metadata)
		}
		if meta.Command != "terraform destroy -auto-approve" || meta.Description != "Destroy infra" || meta.Pattern != "terraform destroy" {
			t.Fatalf("metadata = %+v", meta)
		}
	})

	tw(t, pgRulesFile, "can use builtin dangerous command matchers", func(t *testing.T) {
		rule := CreatePermissionGateRule(PermissionGateRuleOptions{Patterns: nil, UseBuiltinMatchers: true})
		if got := rule.Check(Action{Kind: "command", Command: "rm -rf dist"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, pgRulesFile, "matches substring and regex command patterns", func(t *testing.T) {
		if !MatchesAnyCommandPattern("npm publish --dry-run", []PatternConfig{{Pattern: "npm publish"}}) {
			t.Fatal("substring pattern did not match")
		}
		if !MatchesAnyCommandPattern("DROP TABLE users", []PatternConfig{{Pattern: "^DROP TABLE", Regex: true}}) {
			t.Fatal("regex pattern did not match")
		}
		if MatchesAnyCommandPattern("npm test", []PatternConfig{{Pattern: "npm publish"}}) {
			t.Fatal("unrelated command matched")
		}
	})

	tw(t, pgRulesFile, "returns the matched PatternConfig", func(t *testing.T) {
		patterns := []PatternConfig{{Pattern: "npm publish"}, {Pattern: "rm -rf"}}
		got := MatchCommandPattern("npm publish --dry-run", patterns)
		if got == nil || got.Pattern != "npm publish" {
			t.Fatalf("match = %+v", got)
		}
	})

	tw(t, pgRulesFile, "returns the matching regex pattern", func(t *testing.T) {
		got := MatchCommandPattern("DROP TABLE users", []PatternConfig{{Pattern: "^DROP TABLE", Regex: true}})
		if got == nil || got.Pattern != "^DROP TABLE" {
			t.Fatalf("match = %+v", got)
		}
	})

	tw(t, pgRulesFile, "returns null when no pattern matches", func(t *testing.T) {
		if got := MatchCommandPattern("npm test", []PatternConfig{{Pattern: "npm publish"}}); got != nil {
			t.Fatalf("match = %+v, want nil", got)
		}
	})

	tw(t, pgRulesFile, "preserves description on the returned pattern", func(t *testing.T) {
		got := MatchCommandPattern("python -m venv .venv", []PatternConfig{
			{Pattern: "python -m venv", Description: "Use the project .venv instead"},
		})
		if got == nil || got.Description != "Use the project .venv instead" {
			t.Fatalf("match = %+v", got)
		}
	})

	tw(t, pgRulesFile, "uses description when present", func(t *testing.T) {
		got := FormatAutoDenyReason(PatternConfig{Pattern: "python -m venv", Description: "Use the project .venv instead"})
		if got != "Command auto-denied: Use the project .venv instead" {
			t.Fatalf("reason = %q", got)
		}
	})

	tw(t, pgRulesFile, "falls back to generic reason when description is missing", func(t *testing.T) {
		got := FormatAutoDenyReason(PatternConfig{Pattern: "python -m venv"})
		if got != "Command matched auto-deny pattern and was blocked automatically." {
			t.Fatalf("reason = %q", got)
		}
	})

	tw(t, pgRulesFile, "falls back when description is empty string", func(t *testing.T) {
		got := FormatAutoDenyReason(PatternConfig{Pattern: "python -m venv", Description: ""})
		if got != "Command matched auto-deny pattern and was blocked automatically." {
			t.Fatalf("reason = %q", got)
		}
	})

	tw(t, pgRulesFile, "falls back when description is whitespace-only", func(t *testing.T) {
		got := FormatAutoDenyReason(PatternConfig{Pattern: "python -m venv", Description: "  "})
		if got != "Command matched auto-deny pattern and was blocked automatically." {
			t.Fatalf("reason = %q", got)
		}
	})
}

func TestPermissionGateGrants(t *testing.T) {
	tw(t, pgGrantsFile, "stores an exact-match grant without changing configured pattern semantics", func(t *testing.T) {
		command := "rm -rf ./scratch (old) && printf '$HOME'\n"

		saved := ExactCommandPattern(command)
		if !strings.HasSuffix(saved, `\z`) {
			t.Fatalf("pattern = %q, want an end-of-text anchor", saved)
		}
		patterns := []PatternConfig{{Pattern: saved, Regex: true}}
		if !IsCommandAllowed(command, patterns) {
			t.Fatal("exact grant did not allow the command")
		}
		if IsCommandAllowed(command+"sudo --version", patterns) {
			t.Fatal("grant allowed a longer command")
		}
		if IsCommandAllowed(strings.Replace(command, "./scratch", "./scratch-backup", 1), patterns) {
			t.Fatal("grant allowed a different path")
		}
	})

	tw(t, pgGrantsFile, "keeps substring matching for configured allow patterns", func(t *testing.T) {
		patterns := []PatternConfig{{Pattern: "git status"}}
		if !IsCommandAllowed("cd /repo && git status", patterns) {
			t.Fatal("substring allow pattern did not match")
		}
	})
}

func TestPermissionGatePrompt(t *testing.T) {
	mount := func(command, description string, inputGuardMs int, now *int64) *PermissionPromptComponent {
		component := NewPermissionPromptComponent(command, description, inputGuardMs)
		component.Now = func() int64 { return *now }
		return component
	}
	fixed := func(v int64) *int64 { return &v }

	tw(t, pgPromptFile, "renders without throwing", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		if lines := component.Render(80); len(lines) == 0 {
			t.Fatal("rendered no lines")
		}
	})

	tw(t, pgPromptFile, "allows with y / enter keys", func(t *testing.T) {
		for _, key := range []string{"y", "Y", "\r"} {
			component := mount("rm -rf /", "recursive delete", 0, fixed(0))
			result, done := component.HandleInput(key)
			if !done || result != "allow" {
				t.Fatalf("key %q = %q/%v, want allow", key, result, done)
			}
		}
	})

	tw(t, pgPromptFile, "grants session with a", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		if result, _ := component.HandleInput("a"); result != "allow-session" {
			t.Fatalf("result = %q", result)
		}
	})

	tw(t, pgPromptFile, "denies with n / esc", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		if result, _ := component.HandleInput("n"); result != "deny" {
			t.Fatalf("result = %q", result)
		}
	})

	tw(t, pgPromptFile, "emits stop when s is pressed", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		if result, _ := component.HandleInput("s"); result != "stop" {
			t.Fatalf("result = %q", result)
		}
	})

	tw(t, pgPromptFile, "emits stop when S is pressed", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		if result, _ := component.HandleInput("S"); result != "stop" {
			t.Fatalf("result = %q", result)
		}
	})

	tw(t, pgPromptFile, "does nothing for unrelated keys", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		if result, done := component.HandleInput("x"); done || result != "" {
			t.Fatalf("result = %q/%v, want no answer", result, done)
		}
	})

	tw(t, pgPromptFile, "rendered footer contains the stop hint", func(t *testing.T) {
		component := mount("rm -rf /", "recursive delete", 0, fixed(0))
		output := strings.Join(component.Render(80), "\n")
		if !strings.Contains(output, "s: decline & stop") {
			t.Fatalf("footer = %q", output)
		}
		if !strings.Contains(output, "n/esc: deny") {
			t.Fatalf("footer = %q", output)
		}
	})

	tw(t, pgPromptFile, "ignores approvals until input has been quiet", func(t *testing.T) {
		now := int64(0)
		component := mount("rm -rf /", "recursive delete", 600, &now)
		if _, done := component.HandleInput("y"); done {
			t.Fatal("answered while not armed")
		}
		now = 600
		if result, done := component.HandleInput("y"); !done || result != "allow" {
			t.Fatalf("result = %q/%v, want allow", result, done)
		}
	})

	tw(t, pgPromptFile, "stays locked while keys keep arriving", func(t *testing.T) {
		now := int64(0)
		component := mount("rm -rf /", "recursive delete", 600, &now)
		for i := 0; i < 20; i++ {
			now += 300
			if _, done := component.HandleInput("y"); done {
				t.Fatal("answered while keys kept arriving")
			}
		}
	})

	tw(t, pgPromptFile, "ignores deny and stop until input has been quiet", func(t *testing.T) {
		for _, tc := range []struct{ key, expected string }{{"n", "deny"}, {"s", "stop"}} {
			now := int64(0)
			component := mount("rm -rf /", "recursive delete", 600, &now)
			if _, done := component.HandleInput(tc.key); done {
				t.Fatalf("key %q answered while not armed", tc.key)
			}
			now = 600
			if result, done := component.HandleInput(tc.key); !done || result != tc.expected {
				t.Fatalf("key %q = %q/%v, want %q", tc.key, result, done, tc.expected)
			}
		}
	})

	tw(t, pgPromptFile, "counts scroll keys as activity", func(t *testing.T) {
		now := int64(0)
		component := mount("rm -rf /", "recursive delete", 600, &now)
		now = 500
		component.HandleInput("j")
		now = 1000
		if _, done := component.HandleInput("y"); done {
			t.Fatal("scroll key did not restart the quiet period")
		}
	})
}

// ---- index: the tool_call gate ----

func gateConfig(overrides func(*ResolvedConfig)) ResolvedConfig {
	config := ResolvedConfig{
		Enabled:  true,
		Features: map[string]bool{pgFeature: true, "policies": true, "pathAccess": true},
		Delegation: DelegationConfig{TimeoutMs: 1000},
		Prompts:    PromptsConfig{InputGuardMs: 0},
		PermissionGate: ResolvedPermissionGate{
			Patterns:            []PatternConfig{{Pattern: dangerousCmd, Description: testDanger}},
			UseBuiltinMatchers:  false,
			RequireConfirmation: true,
		},
	}
	if overrides != nil {
		overrides(&config)
	}
	return config
}

func bashEvent(command string) ToolCallEvent {
	return ToolCallEvent{ToolName: "bash", Input: map[string]any{"command": command}}
}

func TestPermissionGateIndex(t *testing.T) {
	newGate := func(t *testing.T, config ResolvedConfig) (*PermissionGate, *fakePi, *fakeGateUI) {
		t.Helper()
		pi := newFakePi()
		gate := NewPermissionGate(PermissionGateOptions{
			Config:   func() ResolvedConfig { return config },
			Recorder: pi,
			Bus:      pi.Bus,
			Save:     func(string) error { return nil },
		})
		return gate, pi, newFakeGateUI()
	}

	tw(t, pgIndexFile, "registers the permissionGate feature on request", func(t *testing.T) {
		gate, pi, _ := newGate(t, gateConfig(nil))
		gate.Register()
		pi.Bus.Emit(GUARDRAILS_FEATURE_REQUEST_EVENT, nil)
		payload, ok := pi.Bus.lastPayload(GUARDRAILS_FEATURE_REGISTER_EVENT)
		if !ok {
			t.Fatal("feature register event not emitted")
		}
		registered := payload.(FeatureRegisterPayload)
		if registered.Feature.ID != pgFeature {
			t.Fatalf("feature = %q", registered.Feature.ID)
		}
	})

	tw(t, pgIndexFile, "returns undefined for safe commands", func(t *testing.T) {
		gate, _, ui := newGate(t, gateConfig(nil))
		result, err := gate.HandleToolCall(bashEvent("echo hello"), ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
	})

	tw(t, pgIndexFile, "returns undefined for non-bash tools", func(t *testing.T) {
		gate, _, ui := newGate(t, gateConfig(nil))
		result, err := gate.HandleToolCall(ToolCallEvent{ToolName: "read", Input: map[string]any{"path": dangerousCmd}}, ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
	})

	tw(t, pgIndexFile, "checks dangerous PowerShell tool commands", func(t *testing.T) {
		config := gateConfig(func(c *ResolvedConfig) {
			c.PermissionGate.Patterns = []PatternConfig{{Pattern: "Remove-Item", Description: "recursive delete"}}
		})
		gate, _, ui := newGate(t, config)
		ui.ConfirmResult = "deny"
		result, err := gate.HandleToolCall(ToolCallEvent{
			ToolName: "powershell",
			Input:    map[string]any{"command": `Remove-Item -Recurse -Force .\dir`},
		}, ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block || result.Reason != "User denied dangerous command" {
			t.Fatalf("result = %+v", result)
		}
		if ui.ConfirmCalls != 1 {
			t.Fatalf("confirm calls = %d, want 1", ui.ConfirmCalls)
		}
	})

	tw(t, pgIndexFile, "auto-deny returns terminate: true when the pattern opts in", func(t *testing.T) {
		config := gateConfig(func(c *ResolvedConfig) {
			c.PermissionGate.AutoDenyPatterns = []PatternConfig{{Pattern: "sleep-wait", Description: "do not sleep-wait", Terminate: true}}
		})
		gate, _, ui := newGate(t, config)
		result, err := gate.HandleToolCall(bashEvent("echo sleep-wait"), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block || !result.Terminate {
			t.Fatalf("result = %+v", result)
		}
		if result.Reason != "Command auto-denied: do not sleep-wait" {
			t.Fatalf("reason = %q", result.Reason)
		}
	})

	tw(t, pgIndexFile, "auto-deny without terminate keeps today's result shape", func(t *testing.T) {
		config := gateConfig(func(c *ResolvedConfig) {
			c.PermissionGate.AutoDenyPatterns = []PatternConfig{{Pattern: "sleep-wait", Description: "no"}}
		})
		gate, _, ui := newGate(t, config)
		result, err := gate.HandleToolCall(bashEvent("echo sleep-wait"), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || result.Terminate {
			t.Fatalf("result = %+v, want no terminate", result)
		}
		if result.Reason != "Command auto-denied: no" {
			t.Fatalf("reason = %q", result.Reason)
		}
	})

	tw(t, pgIndexFile, "deny returns { block: true } without aborting the turn", func(t *testing.T) {
		gate, pi, ui := newGate(t, gateConfig(nil))
		ui.ConfirmResult = "deny"
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block || result.Reason != "User denied dangerous command" {
			t.Fatalf("result = %+v", result)
		}
		if ui.AbortCalls != 0 {
			t.Fatalf("abort calls = %d, want 0", ui.AbortCalls)
		}
		payload, ok := pi.Bus.lastPayload(GUARDRAILS_ACTION_BLOCKED_EVENT)
		if !ok {
			t.Fatal("blocked event not emitted")
		}
		if blocked := payload.(ActionBlockedPayload); blocked.Block.Source != "user" {
			t.Fatalf("block source = %q", blocked.Block.Source)
		}
	})

	tw(t, pgIndexFile, "stop calls ctx.abort() and returns { block: true } with user-stop source", func(t *testing.T) {
		gate, pi, ui := newGate(t, gateConfig(nil))
		ui.ConfirmResult = "stop"
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block || result.Reason != "User declined and stopped dangerous command" {
			t.Fatalf("result = %+v", result)
		}
		if ui.AbortCalls != 1 {
			t.Fatalf("abort calls = %d, want 1", ui.AbortCalls)
		}
		payload, _ := pi.Bus.lastPayload(GUARDRAILS_ACTION_BLOCKED_EVENT)
		if blocked := payload.(ActionBlockedPayload); blocked.Block.Source != "user-stop" {
			t.Fatalf("block source = %q", blocked.Block.Source)
		}
	})

	tw(t, pgIndexFile, "allow once returns undefined and does not abort", func(t *testing.T) {
		gate, pi, ui := newGate(t, gateConfig(nil))
		ui.ConfirmResult = "allow"
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if ui.AbortCalls != 0 {
			t.Fatalf("abort calls = %d, want 0", ui.AbortCalls)
		}
		opened, ok := pi.Bus.lastPayload(GUARDRAILS_PROMPT_OPENED_EVENT)
		if !ok {
			t.Fatal("prompt opened event not emitted")
		}
		closed, ok := pi.Bus.lastPayload(GUARDRAILS_PROMPT_CLOSED_EVENT)
		if !ok {
			t.Fatal("prompt closed event not emitted")
		}
		if closed.(PromptClosedPayload).Prompt.ID != opened.(PromptOpenedPayload).Prompt.ID {
			t.Fatal("prompt close does not correlate with its open")
		}
	})

	tw(t, pgIndexFile, "closes the prompt when its UI throws", func(t *testing.T) {
		gate, pi, ui := newGate(t, gateConfig(nil))
		ui.ConfirmErr = errors.New("UI failed")
		if _, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui); err == nil || err.Error() != "UI failed" {
			t.Fatalf("err = %v, want UI failed", err)
		}
		opened, ok := pi.Bus.lastPayload(GUARDRAILS_PROMPT_OPENED_EVENT)
		if !ok {
			t.Fatal("prompt opened event not emitted")
		}
		closed, ok := pi.Bus.lastPayload(GUARDRAILS_PROMPT_CLOSED_EVENT)
		if !ok {
			t.Fatal("prompt closed event not emitted after the UI failed")
		}
		if closed.(PromptClosedPayload).Prompt.ID != opened.(PromptOpenedPayload).Prompt.ID {
			t.Fatal("prompt close does not correlate with its open")
		}
	})

	tw(t, pgIndexFile, "RPC fallback exposes 'Decline and stop' and maps it to stop", func(t *testing.T) {
		gate, _, ui := newGate(t, gateConfig(nil))
		ui.ConfirmResult = "" // the component gave no answer: fall back to select
		ui.SelectResult = "Decline and stop"
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(ui.SelectTitle, testDanger) {
			t.Fatalf("select title = %q", ui.SelectTitle)
		}
		for _, want := range []string{"Allow once", "Allow for session", "Deny", "Decline and stop"} {
			if !containsString(ui.SelectOptions, want) {
				t.Fatalf("options = %q, missing %q", ui.SelectOptions, want)
			}
		}
		if result == nil || !result.Block || result.Reason != "User declined and stopped dangerous command" {
			t.Fatalf("result = %+v", result)
		}
		if ui.AbortCalls != 1 {
			t.Fatalf("abort calls = %d, want 1", ui.AbortCalls)
		}
	})

	tw(t, pgIndexFile, "RPC fallback title shows the command, indented on every line", func(t *testing.T) {
		gate, _, ui := newGate(t, gateConfig(nil))
		ui.ConfirmResult = ""
		ui.SelectResult = "Deny"
		_, err := gate.HandleToolCall(bashEvent("dangerous-cmd \\\n  --force"), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		want := "Dangerous command: test danger\n\n    dangerous-cmd \\\n      --force"
		if ui.SelectTitle != want {
			t.Fatalf("title = %q, want %q", ui.SelectTitle, want)
		}
	})

	tw(t, pgIndexFile, "non-interactive (no UI) blocks with nonInteractive source and does not abort", func(t *testing.T) {
		gate, pi, ui := newGate(t, gateConfig(nil))
		ui.HasUIValue = false
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block || !strings.Contains(result.Reason, "no UI to confirm") {
			t.Fatalf("result = %+v", result)
		}
		if ui.AbortCalls != 0 {
			t.Fatalf("abort calls = %d, want 0", ui.AbortCalls)
		}
		payload, _ := pi.Bus.lastPayload(GUARDRAILS_ACTION_BLOCKED_EVENT)
		if blocked := payload.(ActionBlockedPayload); blocked.Block.Source != "nonInteractive" {
			t.Fatalf("block source = %q", blocked.Block.Source)
		}
	})

	// The four cases below cover branches upstream's suite leaves to other files:
	// a gate that is off, an allow-listed command, the no-confirmation notice, and
	// the order of the prompt's options. Each is a mutant that survived without them.

	t.Run("a disabled gate or a disabled feature passes every call through", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			override func(*ResolvedConfig)
		}{
			{"extension disabled", func(c *ResolvedConfig) { c.Enabled = false }},
			{"feature off", func(c *ResolvedConfig) { c.Features = map[string]bool{pgFeature: false} }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				gate, _, ui := newGate(t, gateConfig(tc.override))
				ui.ConfirmResult = "Deny"
				result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
				if err != nil || result != nil {
					t.Fatalf("result = %+v, err = %v, want nil", result, err)
				}
				if ui.ConfirmCalls != 0 {
					t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
				}
			})
		}
	})

	t.Run("an allow-listed command never prompts", func(t *testing.T) {
		config := gateConfig(func(c *ResolvedConfig) {
			c.PermissionGate.AllowedPatterns = []PatternConfig{{Pattern: dangerousCmd}}
		})
		gate, _, ui := newGate(t, config)
		ui.ConfirmResult = "Deny"
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v, want nil", result, err)
		}
		if ui.ConfirmCalls != 0 {
			t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
		}
	})

	t.Run("the gate ignores tools that are neither bash nor powershell", func(t *testing.T) {
		// gateConfig's pattern matches this exact command text, so only the
		// tool-name filter keeps the gate from prompting on a tool that does not
		// run a shell.
		for _, tool := range []string{"read", "write", "edit", "grep"} {
			t.Run(tool, func(t *testing.T) {
				gate, _, ui := newGate(t, gateConfig(nil))
				ui.ConfirmResult = "Deny"
				result, err := gate.HandleToolCall(ToolCallEvent{
					ToolName: tool,
					Input:    map[string]any{"command": dangerousCmd, "path": dangerousCmd},
				}, ui)
				if err != nil || result != nil {
					t.Fatalf("result = %+v, err = %v, want nil", result, err)
				}
				if ui.ConfirmCalls != 0 {
					t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
				}
			})
		}
	})

	t.Run("without requireConfirmation a dangerous command only notifies", func(t *testing.T) {
		config := gateConfig(func(c *ResolvedConfig) {
			c.PermissionGate.RequireConfirmation = false
		})
		gate, _, ui := newGate(t, config)
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v, want nil", result, err)
		}
		if ui.ConfirmCalls != 0 {
			t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
		}
		if ui.NotifyLevel != "warning" {
			t.Fatalf("notify level = %q, want warning", ui.NotifyLevel)
		}
		if !strings.HasPrefix(ui.NotifyMessage, "Dangerous command detected: ") {
			t.Fatalf("notify message = %q", ui.NotifyMessage)
		}
	})

	t.Run("the prompt lists its options in upstream's order", func(t *testing.T) {
		gate, _, ui := newGate(t, gateConfig(nil))
		// The host's custom prompt answering nothing is what RPC mode does; the
		// select dialog is the fallback that then lists the options.
		ui.ConfirmResult = ""
		ui.SelectResult = "Deny"
		if _, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui); err != nil {
			t.Fatalf("err = %v", err)
		}
		want := []string{"Allow once", "Allow for session", "Deny", "Decline and stop"}
		if !sameStrings(ui.SelectOptions, want) {
			t.Fatalf("options = %q, want %q", ui.SelectOptions, want)
		}
	})
}

// fakeGateUI is the dialog surface the gate drives.
type fakeGateUI struct {
	HasUIValue    bool
	ConfirmResult string
	ConfirmErr    error
	ConfirmCalls  int
	SelectResult  string
	SelectTitle   string
	SelectOptions []string
	NotifyMessage string
	NotifyLevel   string
	AbortCalls    int
	CwdValue      string
	ModeValue     string
	WidgetValue   WidgetUI
}

func newFakeGateUI() *fakeGateUI {
	return &fakeGateUI{HasUIValue: true, CwdValue: "/workspace", ModeValue: "tui", ConfirmResult: "allow"}
}

func (u *fakeGateUI) HasUI() bool { return u.HasUIValue }

func (u *fakeGateUI) Confirm(command, reason string, inputGuardMs int) (string, error) {
	u.ConfirmCalls++
	return u.ConfirmResult, u.ConfirmErr
}

func (u *fakeGateUI) Select(title string, options []string) (string, bool, error) {
	u.SelectTitle = title
	u.SelectOptions = options
	return u.SelectResult, true, nil
}

func (u *fakeGateUI) Notify(message, level string) { u.NotifyMessage, u.NotifyLevel = message, level }

func (u *fakeGateUI) Abort() { u.AbortCalls++ }

func (u *fakeGateUI) Delegation() DelegationContext {
	return DelegationContext{Cwd: u.CwdValue, Mode: u.ModeValue, Widget: u.WidgetValue}
}

