package guardrails

import (
	"errors"
	"testing"
)

const checkFile = "src/core/check"

type testMeta struct {
	Pattern string `json:"pattern"`
	Source  string `json:"source"`
}

func commandAction() Action { return Action{Kind: "command", Command: "rm -rf /tmp/test"} }

func matchRule(key, reason string, metadata any) Rule {
	return Rule{Key: key, Check: func(Action) RuleResult {
		return RuleResult{Kind: "match", Reason: reason, Metadata: metadata}
	}}
}

func passRule(key string) Rule {
	return Rule{Key: key, Check: func(Action) RuleResult { return RuleResult{Kind: "pass"} }}
}

func TestCheckAction(t *testing.T) {
	tw(t, checkFile, "returns safe when no rules match", func(t *testing.T) {
		safety := CheckAction(commandAction(), []Rule{passRule("sudo")})
		if safety.Kind != "safe" {
			t.Fatalf("safety = %+v, want safe", safety)
		}
	})

	tw(t, checkFile, "returns dangerous for the first matching rule", func(t *testing.T) {
		secondCalled := false
		rules := []Rule{
			matchRule("first", "first match", testMeta{Pattern: "rm -rf", Source: "test"}),
			{Key: "second", Check: func(Action) RuleResult {
				secondCalled = true
				return RuleResult{Kind: "match", Reason: "second match"}
			}},
		}
		safety := CheckAction(commandAction(), rules)
		if safety.Kind != "dangerous" || safety.Key != "first" || safety.Reason != "first match" {
			t.Fatalf("safety = %+v", safety)
		}
		if safety.Action.Command != "rm -rf /tmp/test" {
			t.Fatalf("action = %+v", safety.Action)
		}
		if secondCalled {
			t.Fatal("second rule ran after the first matched")
		}
	})

	tw(t, checkFile, "supports async rules", func(t *testing.T) {
		rules := []Rule{{Key: "async", Check: func(action Action) RuleResult {
			if action.Kind == "command" {
				return RuleResult{Kind: "match", Reason: "async match"}
			}
			return RuleResult{Kind: "pass"}
		}}}
		safety := CheckAction(commandAction(), rules)
		if safety.Kind != "dangerous" || safety.Key != "async" || safety.Reason != "async match" {
			t.Fatalf("safety = %+v", safety)
		}
	})

	tw(t, checkFile, "propagates rule errors", func(t *testing.T) {
		rules := []Rule{{Key: "broken", Check: func(Action) RuleResult { panic("rule failed") }}}
		_, err := CheckActionErr(commandAction(), rules)
		if err == nil || err.Error() != "rule failed" {
			t.Fatalf("err = %v, want rule failed", err)
		}
	})

	tw(t, checkFile, "propagates async rule rejections", func(t *testing.T) {
		rules := []Rule{{Key: "broken-async", Check: func(Action) RuleResult {
			panic(errors.New("async rule failed"))
		}}}
		_, err := CheckActionErr(commandAction(), rules)
		if err == nil || err.Error() != "async rule failed" {
			t.Fatalf("err = %v, want async rule failed", err)
		}
	})

	tw(t, checkFile, "preserves typed match metadata", func(t *testing.T) {
		metadata := testMeta{Pattern: "rm -rf", Source: "test"}
		safety := CheckAction(commandAction(), []Rule{matchRule("typed", "typed match", metadata)})
		if safety.Kind != "dangerous" {
			t.Fatalf("safety = %+v", safety)
		}
		got, ok := safety.Metadata.(testMeta)
		if !ok || got.Pattern != "rm -rf" {
			t.Fatalf("metadata = %#v", safety.Metadata)
		}
		decision := ResolveDecision(safety, "prompt")
		if decision.Kind != "prompt" {
			t.Fatalf("decision = %+v", decision)
		}
		if risk, ok := decision.Risk.Metadata.(testMeta); !ok || risk.Pattern != "rm -rf" {
			t.Fatalf("risk metadata = %#v", decision.Risk.Metadata)
		}
	})
}

func TestResolveDecision(t *testing.T) {
	dangerous := Safety{
		Kind:   "dangerous",
		Action: commandAction(),
		Key:    "rm-rf",
		Reason: "recursive force delete",
	}

	tw(t, checkFile, "allows safe actions", func(t *testing.T) {
		if got := ResolveDecision(Safety{Kind: "safe"}, "denied"); got.Kind != "allow" {
			t.Fatalf("decision = %+v", got)
		}
	})

	tw(t, checkFile, "allows dangerous actions when permission is granted", func(t *testing.T) {
		if got := ResolveDecision(dangerous, "granted"); got.Kind != "allow" {
			t.Fatalf("decision = %+v", got)
		}
	})

	tw(t, checkFile, "denies dangerous actions when permission is denied", func(t *testing.T) {
		got := ResolveDecision(dangerous, "denied")
		if got.Kind != "deny" || got.Reason != "recursive force delete" {
			t.Fatalf("decision = %+v", got)
		}
	})

	tw(t, checkFile, "prompts for dangerous actions when permission is prompt", func(t *testing.T) {
		got := ResolveDecision(dangerous, "prompt")
		if got.Kind != "prompt" || got.Risk.Key != "rm-rf" {
			t.Fatalf("decision = %+v", got)
		}
	})
}
