package guardrails

// The rule pipeline (src/core/check.ts): the first rule that matches decides
// the action, and a permission state turns that verdict into a decision.

// RuleResult is one rule's answer: pass, or match with a reason and metadata.
type RuleResult struct {
	Kind     string // "pass" or "match"
	Reason   string
	Metadata any
}

// Rule is one named check.
type Rule struct {
	Key   string
	Check func(Action) RuleResult
}

// Decision is what the gate does with a safety verdict.
type Decision struct {
	Kind   string // "allow", "deny" or "prompt"
	Reason string
	Risk   Safety
}

// CheckAction runs the rules in order and returns the first match as a
// dangerous safety verdict, or a safe one when nothing matched. A rule that
// panics propagates as an error (CheckActionErr).
func CheckAction(action Action, rules []Rule) Safety {
	safety, _ := CheckActionErr(action, rules)
	return safety
}

// CheckActionErr is CheckAction with the rule's panic as an error: the gate must
// never silently treat a broken rule as safe.
func CheckActionErr(action Action, rules []Rule) (safety Safety, err error) {
	for _, rule := range rules {
		result, ruleErr := runRule(rule, action)
		if ruleErr != nil {
			return Safety{}, ruleErr
		}
		if result.Kind == "match" {
			return Safety{
				Kind:     "dangerous",
				Action:   action,
				Key:      rule.Key,
				Reason:   result.Reason,
				Metadata: result.Metadata,
			}, nil
		}
	}
	return Safety{Kind: "safe"}, nil
}

func runRule(rule Rule, action Action) (result RuleResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError(r)
		}
	}()
	return rule.Check(action), nil
}

// ResolveDecision turns a safety verdict into a decision: a safe action always
// passes, a granted permission passes a dangerous one, a denied permission
// refuses it with the rule's reason, and a prompt asks.
func ResolveDecision(safety Safety, permissionState string) Decision {
	if safety.Kind == "safe" {
		return Decision{Kind: "allow"}
	}
	switch permissionState {
	case "granted":
		return Decision{Kind: "allow"}
	case "denied":
		return Decision{Kind: "deny", Reason: safety.Reason}
	}
	return Decision{Kind: "prompt", Risk: safety}
}
