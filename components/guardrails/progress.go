package guardrails

import "time"

// Delegation progress for the live widget
// (src/shared/delegation/progress.ts).

// DelegationRequest is what the delegates are asked to judge.
type DelegationRequest struct {
	Feature  string         `json:"feature"`
	Action   Action         `json:"action"`
	Reason   string         `json:"reason"`
	Metadata any            `json:"metadata,omitempty"`
	ToolName string         `json:"toolName"`
	Input    map[string]any `json:"input"`
}

// DelegationProgress tracks how many delegates have answered and how long is
// left. StartedAt is a monotonic millisecond value (performance.now()).
type DelegationProgress struct {
	Request   DelegationRequest
	StartedAt int64
	outcomes  []*DelegateOutcome
	timeoutMs int
}

// NewDelegationProgress seeds a run of delegateCount delegates.
func NewDelegationProgress(request DelegationRequest, delegateCount, timeoutMs int, now int64) *DelegationProgress {
	return &DelegationProgress{
		Request:   request,
		StartedAt: now,
		outcomes:  make([]*DelegateOutcome, delegateCount),
		timeoutMs: timeoutMs,
	}
}

func (p *DelegationProgress) Update(index int, outcome DelegateOutcome) {
	if index < 0 || index >= len(p.outcomes) {
		return
	}
	p.outcomes[index] = &outcome
}

func (p *DelegationProgress) Total() int { return len(p.outcomes) }

func (p *DelegationProgress) Answered() int {
	n := 0
	for _, outcome := range p.outcomes {
		if outcome != nil {
			n++
		}
	}
	return n
}

// RemainingMs counts down to the timeout and stops at zero.
func (p *DelegationProgress) RemainingMs(now int64) int {
	remaining := p.timeoutMs - int(now-p.StartedAt)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// monotonicNow is performance.now(): milliseconds from an arbitrary origin.
func monotonicNow() int64 { return time.Now().UnixMilli() }
