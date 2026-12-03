package guardrails

import "strings"

// Combining delegate answers (src/core/delegation.ts).

type DelegateAnswer struct {
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	Details any    `json:"details,omitempty"`
}

type DelegateOutcome struct {
	DelegateID   string         `json:"delegateId"`
	DelegateName string         `json:"delegateName"`
	Status       string         `json:"status"` // answered, abstained, timeout, error, cancelled
	Answer       *DelegateAnswer `json:"answer,omitempty"`
	Error        string         `json:"error,omitempty"`
	ElapsedMs    int            `json:"elapsedMs"`
}

type DelegationResult struct {
	Verdict  string            `json:"verdict"`
	Reason   string            `json:"reason"`
	Outcomes []DelegateOutcome `json:"outcomes"`
}

// IsDelegateAnswer validates an answer: a known verdict and a reason string.
// The reason may be empty; what it may not be is missing, which is why a raw
// map (a delegate answering over JSON) is checked for the key.
func IsDelegateAnswer(value any) bool {
	switch answer := value.(type) {
	case DelegateAnswer:
		return isDelegateVerdict(answer.Verdict)
	case *DelegateAnswer:
		return answer != nil && isDelegateVerdict(answer.Verdict)
	case map[string]any:
		verdict, _ := answer["verdict"].(string)
		_, hasReason := answer["reason"].(string)
		return isDelegateVerdict(verdict) && hasReason
	}
	return false
}

func isDelegateVerdict(verdict string) bool {
	return verdict == "allow" || verdict == "block" || verdict == "ask"
}

func describeNonAnswer(outcome DelegateOutcome) string {
	switch outcome.Status {
	case "abstained":
		return outcome.DelegateName + " abstained"
	case "timeout":
		return outcome.DelegateName + " timed out"
	case "error":
		if outcome.Error != "" {
			return outcome.DelegateName + " failed (" + outcome.Error + ")"
		}
		return outcome.DelegateName + " failed"
	case "cancelled":
		return outcome.DelegateName + " was cancelled"
	}
	return outcome.DelegateName + " did not answer"
}

func labeled(outcome DelegateOutcome, reason string) string {
	return outcome.DelegateName + ": " + reason
}

// CombineDelegateOutcomes reduces delegate outcomes: a block wins, then a
// unanimous allow, then an explicit ask, then the first non-answer.
func CombineDelegateOutcomes(outcomes []DelegateOutcome) DelegationResult {
	list := append([]DelegateOutcome{}, outcomes...)

	for _, outcome := range list {
		if outcome.Status == "answered" && outcome.Answer != nil && outcome.Answer.Verdict == "block" {
			return DelegationResult{Verdict: "block", Reason: labeled(outcome, outcome.Answer.Reason), Outcomes: list}
		}
	}

	if len(list) == 0 {
		return DelegationResult{Verdict: "ask", Reason: "no decision delegates are registered", Outcomes: list}
	}

	allAllow := true
	for _, outcome := range list {
		if outcome.Status != "answered" || outcome.Answer == nil || outcome.Answer.Verdict != "allow" {
			allAllow = false
			break
		}
	}
	if allAllow {
		parts := make([]string, len(list))
		for i, outcome := range list {
			reason := "allowed"
			if outcome.Answer != nil && outcome.Answer.Reason != "" {
				reason = outcome.Answer.Reason
			}
			parts[i] = labeled(outcome, reason)
		}
		return DelegationResult{Verdict: "allow", Reason: strings.Join(parts, "; "), Outcomes: list}
	}

	for _, outcome := range list {
		if outcome.Status == "answered" && outcome.Answer != nil && outcome.Answer.Verdict == "ask" {
			return DelegationResult{Verdict: "ask", Reason: labeled(outcome, outcome.Answer.Reason), Outcomes: list}
		}
	}

	for _, outcome := range list {
		if outcome.Status != "answered" {
			return DelegationResult{Verdict: "ask", Reason: describeNonAnswer(outcome), Outcomes: list}
		}
	}
	return DelegationResult{Verdict: "ask", Reason: "delegates did not agree", Outcomes: list}
}
