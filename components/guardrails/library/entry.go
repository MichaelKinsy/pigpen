package guardrails

import (
	"strconv"
	"strings"
)

// Session-entry rendering for a delegated decision
// (src/shared/delegation/entry.ts). A PiG entry renderer returns lines, so the
// component, its click handling and the Pi TUI Text wrapper are not ported: the
// host owns expansion and passes it in.

const DELEGATION_ENTRY_TYPE = "guardrails:decision"

const entryTag = "[guardrails]"

// Theme is the subset of the host theme the renderers use.
type Theme struct {
	Fg func(token, text string) string
}

type verdictStyle struct {
	color string
	mark  string
}

var verdictStyles = map[string]verdictStyle{
	"allow": {color: "success", mark: "✓"},
	"block": {color: "error", mark: "✗"},
	"ask":   {color: "warning", mark: "?"},
}

type statusStyle struct {
	color string
	label string
}

var statusStyles = map[string]statusStyle{
	"abstained": {color: "warning", label: "abstained"},
	"timeout":   {color: "warning", label: "timed out"},
	"error":     {color: "warning", label: "failed"},
	"cancelled": {color: "muted", label: "cancelled"},
}

// ActionLabel is the action in the one-line form the board and the entry use.
func ActionLabel(action Action, toolName string) string {
	if action.Kind == "command" {
		return action.Command
	}
	return toolName + " " + action.Path
}

// FormatMs is "123ms" below a second and "1.5s" above it.
func FormatMs(ms int) string {
	if ms < 1000 {
		return strconv.Itoa(ms) + "ms"
	}
	return strconv.FormatFloat(float64(ms)/1000, 'f', 1, 64) + "s"
}

type outcomeParts struct {
	color   string
	mark    string
	verdict string
	reason  string
}

func partsOf(outcome DelegateOutcome) outcomeParts {
	if outcome.Status == "answered" && outcome.Answer != nil {
		style, ok := verdictStyles[outcome.Answer.Verdict]
		if !ok {
			style = verdictStyle{color: "warning", mark: "-"}
		}
		return outcomeParts{color: style.color, mark: style.mark, verdict: outcome.Answer.Verdict, reason: outcome.Answer.Reason}
	}
	style, ok := statusStyles[outcome.Status]
	if !ok {
		style = statusStyles["error"]
	}
	reason := ""
	if outcome.Status == "error" {
		reason = outcome.Error
	}
	return outcomeParts{color: style.color, mark: "-", verdict: style.label, reason: reason}
}

func allowedOutcome(outcome DelegateOutcome) bool {
	return outcome.Status == "answered" && outcome.Answer != nil && outcome.Answer.Verdict == "allow"
}

func culprit(outcome DelegateOutcome, theme Theme) string {
	parts := partsOf(outcome)
	name := theme.Fg("muted", outcome.DelegateName)
	if outcome.Status == "answered" {
		return name + ": " + parts.reason
	}
	if parts.reason != "" {
		return name + " " + parts.verdict + ": " + parts.reason
	}
	return name + " " + parts.verdict
}

// DecisionLine is the collapsed entry: what the decision was and how long it
// took. It never repeats the command, which the transcript already shows.
func DecisionLine(decision DelegatedDecision, theme Theme) string {
	style, ok := verdictStyles[decision.Verdict]
	if !ok {
		style = verdictStyle{color: "warning", mark: "?"}
	}
	var body string
	switch decision.Verdict {
	case "allow":
		names := make([]string, len(decision.Outcomes))
		for i, outcome := range decision.Outcomes {
			names[i] = theme.Fg("muted", outcome.DelegateName)
		}
		body = theme.Fg(style.color, style.mark+" allowed:") + " " + strings.Join(names, ", ")
	case "block":
		blocker := ""
		for _, outcome := range decision.Outcomes {
			if outcome.Status == "answered" && outcome.Answer != nil && outcome.Answer.Verdict == "block" {
				blocker = culprit(outcome, theme)
				break
			}
		}
		if blocker == "" {
			blocker = decision.Reason
		}
		body = theme.Fg(style.color, style.mark+" blocked:") + " " + blocker
	default:
		var culprits []string
		for _, outcome := range decision.Outcomes {
			if !allowedOutcome(outcome) {
				culprits = append(culprits, culprit(outcome, theme))
			}
		}
		why := decision.Reason
		if len(culprits) > 0 {
			why = strings.Join(culprits, "; ")
		}
		body = theme.Fg(style.color, style.mark+" escalated:") + " " + why
	}
	return theme.Fg("accent", entryTag) + " " + body + " " + theme.Fg("dim", "· "+FormatMs(decision.ElapsedMs))
}

func outcomeLine(outcome DelegateOutcome, theme Theme) string {
	parts := partsOf(outcome)
	fields := []string{
		theme.Fg(parts.color, parts.mark) + " " + outcome.DelegateName + theme.Fg("muted", ":") + " " + theme.Fg(parts.color, parts.verdict),
		parts.reason,
		theme.Fg("dim", FormatMs(outcome.ElapsedMs)),
	}
	kept := make([]string, 0, len(fields))
	for _, field := range fields {
		if field != "" {
			kept = append(kept, field)
		}
	}
	return strings.Join(kept, "  ")
}

// ExpandedDecisionLines is the entry when expanded: the collapsed line, the
// reason it was flagged, and one line per delegate.
func ExpandedDecisionLines(decision DelegatedDecision, theme Theme) []string {
	lines := []string{
		DecisionLine(decision, theme),
		theme.Fg("muted", "flagged:") + " " + decision.FlaggedReason,
	}
	for _, outcome := range decision.Outcomes {
		lines = append(lines, outcomeLine(outcome, theme))
	}
	return lines
}

// IsDelegatedDecision reports whether entry data is a decision this renderer
// can draw; malformed data renders nothing rather than a broken line.
func IsDelegatedDecision(value any) bool {
	decision, ok := value.(DelegatedDecision)
	if !ok {
		return false
	}
	if _, known := verdictStyles[decision.Verdict]; !known {
		return false
	}
	if decision.Action.Kind == "" || decision.Outcomes == nil {
		return false
	}
	return true
}

// RenderDecisionEntry is the entry renderer body: the collapsed or expanded
// lines for a decision, nil for data that is not one.
func RenderDecisionEntry(data any, theme Theme, expanded bool) []string {
	decision, ok := data.(DelegatedDecision)
	if !ok || !IsDelegatedDecision(data) {
		return nil
	}
	if expanded {
		return ExpandedDecisionLines(decision, theme)
	}
	return []string{DecisionLine(decision, theme)}
}
