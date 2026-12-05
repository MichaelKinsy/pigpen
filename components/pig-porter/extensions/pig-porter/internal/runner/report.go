package runner

import (
	"encoding/json"
	"fmt"
	"strings"
)

// CaseStatus enumerates the possible outcomes of one verification case.
type CaseStatus string

const (
	StatusPass CaseStatus = "pass"
	StatusFail CaseStatus = "fail"
	StatusSkip CaseStatus = "skip"
)

// CaseResult records the execution outcome and diagnostics for a single drop-in contract,
// E2E scenario, or Tern visual scenario.
type CaseResult struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"` // "dropin" | "e2e" | "tern" | "pty" | "diff" | "allowlist" | "portmap"
	Description string       `json:"description,omitempty"`
	Status      CaseStatus   `json:"status"`
	DurationMs  int64        `json:"durationMs"`
	ExitCode    int          `json:"exitCode,omitempty"`
	Failures    []string     `json:"failures,omitempty"`
	SkipReason  string       `json:"skipReason,omitempty"`
	NetAttempts []NetAttempt `json:"netAttempts,omitempty"`
	LeakedPIDs  []int        `json:"leakedPids,omitempty"`
	SandboxDir  string       `json:"sandboxDir,omitempty"`
	Shots       []string     `json:"shots,omitempty"`
	DiffSummary string       `json:"diffSummary,omitempty"`
}

// SuiteReport summarizes an entire RunSuite execution.
type SuiteReport struct {
	Suite             string       `json:"suite"`
	Agent             string       `json:"agent,omitempty"`
	Binary            string       `json:"binary,omitempty"`
	Passed            int          `json:"passed"`
	Failed            int          `json:"failed"`
	Skipped           int          `json:"skipped"`
	DurationMs        int64        `json:"durationMs"`
	NetAttempts       []NetAttempt `json:"netAttempts,omitempty"`
	LeakedPIDs        []int        `json:"leakedPids,omitempty"`
	LeakCheckNotAvail bool         `json:"leakCheckNotAvailable,omitempty"`
	AllowlistErrors   []string     `json:"allowlistErrors,omitempty"`
	PortMapSummary    string       `json:"portMapSummary,omitempty"`
	PartialRun        bool         `json:"partialRun,omitempty"`
	Cases             []CaseResult `json:"cases"`
}

// OK reports whether the suite passed with zero failed cases and zero allowlist errors.
func (r *SuiteReport) OK() bool {
	if r == nil {
		return false
	}
	return r.Failed == 0 && len(r.AllowlistErrors) == 0
}

// FormatJSON renders the SuiteReport as indented UTF-8 JSON.
func (r *SuiteReport) FormatJSON() (string, error) {
	if r == nil {
		return "{}", nil
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal suite report: %w", err)
	}
	return string(raw) + "\n", nil
}

// FormatMarkdown renders a human-readable Markdown summary table and failure breakdown.
func (r *SuiteReport) FormatMarkdown() string {
	if r == nil {
		return "# Porter Suite Report\n\nNo report data.\n"
	}
	var b strings.Builder
	title := r.Suite
	if title == "" {
		title = "unnamed"
	}
	fmt.Fprintf(&b, "# Porter Suite Report: %s\n\n", title)
	if r.Agent != "" {
		fmt.Fprintf(&b, "- **Agent:** `%s`\n", r.Agent)
	}
	if r.Binary != "" {
		fmt.Fprintf(&b, "- **Binary:** `%s`\n", r.Binary)
	}
	verdict := "PASS"
	if !r.OK() {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "- **Verdict:** **%s** (%d passed, %d failed, %d skipped in %dms)\n",
		verdict, r.Passed, r.Failed, r.Skipped, r.DurationMs)
	fmt.Fprintf(&b, "- **External Network Attempts:** %d\n", len(r.NetAttempts))
	if r.LeakCheckNotAvail {
		b.WriteString("- **Leaked PIDs:** leak check not available on Windows\n\n")
	} else {
		fmt.Fprintf(&b, "- **Leaked PIDs:** %d\n\n", len(r.LeakedPIDs))
	}
	if r.PortMapSummary != "" {
		fmt.Fprintf(&b, "- **PortMap:** %s\n\n", r.PortMapSummary)
	}

	if len(r.AllowlistErrors) > 0 {
		b.WriteString("## Allowlist Errors\n\n")
		for _, e := range r.AllowlistErrors {
			fmt.Fprintf(&b, "- %s\n", e)
		}
		b.WriteByte('\n')
	}

	b.WriteString("## Cases\n\n")
	b.WriteString("| Kind | ID | Status | Duration | Details |\n")
	b.WriteString("| --- | --- | --- | ---: | --- |\n")
	for _, c := range r.Cases {
		detail := ""
		switch c.Status {
		case StatusSkip:
			detail = c.SkipReason
		case StatusFail:
			if len(c.Failures) > 0 {
				detail = c.Failures[0]
				if len(c.Failures) > 1 {
					detail += fmt.Sprintf(" (+%d more)", len(c.Failures)-1)
				}
			}
		case StatusPass:
			if c.DiffSummary != "" {
				detail = c.DiffSummary
			} else if len(c.Shots) > 0 {
				detail = fmt.Sprintf("%d shot(s)", len(c.Shots))
			}
		}
		detail = strings.ReplaceAll(detail, "|", `\|`)
		detail = strings.ReplaceAll(detail, "\n", " ")
		fmt.Fprintf(&b, "| `%s` | `%s` | **%s** | %dms | %s |\n",
			c.Kind, c.ID, strings.ToUpper(string(c.Status)), c.DurationMs, detail)
	}

	var failedCases []CaseResult
	for _, c := range r.Cases {
		if c.Status == StatusFail {
			failedCases = append(failedCases, c)
		}
	}
	if len(failedCases) > 0 {
		b.WriteString("\n## Failure Details\n\n")
		for _, c := range failedCases {
			fmt.Fprintf(&b, "### `%s/%s`\n\n", c.Kind, c.ID)
			for _, f := range c.Failures {
				fmt.Fprintf(&b, "- %s\n", f)
			}
			b.WriteByte('\n')
		}
	}

	return b.String()
}
