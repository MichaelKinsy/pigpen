package guardrails

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// Running delegates and recording their decision
// (src/shared/delegation/dispatch.ts + roster.ts).

// GuardrailsDelegate is a registered decision delegate. Decide returns
// (answer, answered, err): answered false is an abstention, an error is a
// failure, and an answer with an unknown verdict is malformed.
type GuardrailsDelegate struct {
	ID        string
	Name      string
	IsEnabled func() bool
	Decide    func(request DelegationRequest, ctx DelegationContext) (DelegateAnswer, bool, error)
}

// DelegationContext is what a delegate may read and use.
type DelegationContext struct {
	Cwd       string
	Signal    context.Context
	Mode      string
	Widget    WidgetUI
	SessionID string
}

// DelegatedDecision is what a delegation produced, recorded as a session entry
// and emitted as an event.
type DelegatedDecision struct {
	Feature       string            `json:"feature"`
	ToolName      string            `json:"toolName"`
	Action        Action            `json:"action"`
	FlaggedReason string            `json:"flaggedReason"`
	Verdict       string            `json:"verdict"`
	Reason        string            `json:"reason"`
	Outcomes      []DelegateOutcome `json:"outcomes"`
	ElapsedMs     int               `json:"elapsedMs"`
}

// DecisionDelegatedPayload is the emitted event.
type DecisionDelegatedPayload struct {
	EventBase
	DelegatedDecision
}

// RunDelegatesOptions is one delegation run's settings.
type RunDelegatesOptions struct {
	TimeoutMs int
	Signal    context.Context
	OnOutcome func(index int, outcome DelegateOutcome)
}

// RunDelegates asks every delegate in parallel and returns one outcome each, in
// delegate order. A block stops the rest, as do the timeout and the agent's
// abort; a delegate stopped that way is "timeout" or "cancelled".
func RunDelegates(delegates []GuardrailsDelegate, request DelegationRequest, session DelegationContext, options RunDelegatesOptions) []DelegateOutcome {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var stopMu sync.Mutex
	stopReason := ""
	stop := func(reason string) {
		stopMu.Lock()
		if stopReason == "" {
			stopReason = reason
		}
		stopMu.Unlock()
		cancel()
	}

	if options.Signal != nil {
		if options.Signal.Err() != nil {
			stop("abort")
		} else {
			go func() {
				select {
				case <-options.Signal.Done():
					stop("abort")
				case <-ctx.Done():
				}
			}()
		}
	}
	timer := time.AfterFunc(time.Duration(options.TimeoutMs)*time.Millisecond, func() { stop("timeout") })
	defer timer.Stop()

	outcomes := make([]DelegateOutcome, len(delegates))
	var wg sync.WaitGroup
	for i, delegate := range delegates {
		wg.Add(1)
		go func(i int, delegate GuardrailsDelegate) {
			defer wg.Done()
			outcome := runOne(delegate, request, session, ctx, stop, &stopReason, &stopMu)
			outcomes[i] = outcome
			if options.OnOutcome != nil {
				func() {
					defer func() { _ = recover() }()
					options.OnOutcome(i, outcome)
				}()
			}
		}(i, delegate)
	}
	wg.Wait()
	stop("abort")
	return outcomes
}

// runOne runs one delegate, racing its answer against the run's stop.
func runOne(delegate GuardrailsDelegate, request DelegationRequest, session DelegationContext, ctx context.Context, stop func(string), stopReason *string, stopMu *sync.Mutex) DelegateOutcome {
	startedAt := monotonicNow()
	base := DelegateOutcome{DelegateID: delegate.ID, DelegateName: delegate.Name}
	elapsed := func() int { return int(monotonicNow() - startedAt) }

	type result struct {
		answer   DelegateAnswer
		answered bool
		err      error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: panicError(r)}
			}
		}()
		answer, answered, err := delegate.Decide(request, DelegationContext{
			Cwd:       session.Cwd,
			Signal:    ctx,
			Mode:      session.Mode,
			Widget:    session.Widget,
			SessionID: session.SessionID,
		})
		done <- result{answer: answer, answered: answered, err: err}
	}()

	select {
	case <-ctx.Done():
		stopMu.Lock()
		reason := *stopReason
		stopMu.Unlock()
		base.ElapsedMs = elapsed()
		if reason == "timeout" {
			base.Status = "timeout"
		} else {
			base.Status = "cancelled"
		}
		return base
	case outcome := <-done:
		base.ElapsedMs = elapsed()
		switch {
		case outcome.err != nil:
			base.Status = "error"
			base.Error = errorText(outcome.err)
		case !outcome.answered:
			base.Status = "abstained"
		case !IsDelegateAnswer(outcome.answer):
			base.Status = "error"
			base.Error = "malformed answer"
		default:
			base.Status = "answered"
			answer := outcome.answer
			base.Answer = &answer
			if answer.Verdict == "block" {
				stop("block")
			}
		}
		return base
	}
}

// errorText is an error's message, truncated to 200 characters with an ellipsis
// (upstream's errorText).
func errorText(err error) string {
	runes := []rune(err.Error())
	if len(runes) > 200 {
		return string(runes[:199]) + "…"
	}
	return string(runes)
}

type delegatePanic struct{ value any }

func (p *delegatePanic) Error() string {
	switch value := p.value.(type) {
	case string:
		return value
	case error:
		return value.Error()
	}
	return "panic"
}

func panicError(value any) error { return &delegatePanic{value: value} }

// DecisionRecorder is what a delegation records into: the session entry and the
// event bus.
type DecisionRecorder interface {
	AppendEntry(customType string, data any) error
	Events() EventBus
}

// DelegateDecision runs the roster's delegates for one request, shows the live
// widget in the TUI, records the decision as a session entry, and emits the
// event. It returns nil when no delegate is enabled, so the caller falls back to
// the normal prompt.
func DelegateDecision(recorder DecisionRecorder, roster *DelegateRoster, request DelegationRequest, ctx DelegationContext, timeoutMs int) *DelegatedDecision {
	delegates := roster.List()
	if len(delegates) == 0 {
		return nil
	}

	startedAt := monotonicNow()
	var progress *DelegationProgress
	if ctx.Mode == "tui" && ctx.Widget != nil {
		progress = NewDelegationProgress(request, len(delegates), timeoutMs, startedAt)
	}
	board := DelegationBoardSingleton()
	progressID := newUUID()
	if progress != nil {
		board.Add(progressID, progress, ctx.Widget)
	}

	var outcomes []DelegateOutcome
	func() {
		defer func() {
			if progress != nil {
				board.Remove(progressID)
			}
		}()
		outcomes = RunDelegates(delegates, request, ctx, RunDelegatesOptions{
			TimeoutMs: timeoutMs,
			Signal:    ctx.Signal,
			OnOutcome: func(index int, outcome DelegateOutcome) {
				if progress != nil {
					progress.Update(index, outcome)
				}
			},
		})
	}()
	result := CombineDelegateOutcomes(outcomes)

	decision := &DelegatedDecision{
		Feature:       request.Feature,
		ToolName:      request.ToolName,
		Action:        request.Action,
		FlaggedReason: request.Reason,
		Verdict:       result.Verdict,
		Reason:        result.Reason,
		Outcomes:      result.Outcomes,
		ElapsedMs:     int(monotonicNow() - startedAt),
	}

	_ = recorder.AppendEntry(DELEGATION_ENTRY_TYPE, decision)
	recorder.Events().Emit(GUARDRAILS_DECISION_DELEGATED_EVENT, DecisionDelegatedPayload{
		EventBase:         EventBase{Source: guardrailsSource, Timestamp: isoNow()},
		DelegatedDecision: *decision,
	})
	return decision
}

// DelegateRoster is the registered delegates, filtered by their enabled switch.
type DelegateRoster struct {
	mu        sync.Mutex
	delegates map[string]GuardrailsDelegate
	order     []string
	unsubscribe func()
}

// NewDelegateRoster listens for registrations and asks for existing delegates,
// so a feature that loads late still sees the ones registered early.
func NewDelegateRoster(bus EventBus) *DelegateRoster {
	roster := &DelegateRoster{delegates: map[string]GuardrailsDelegate{}}
	roster.unsubscribe = bus.On(GUARDRAILS_DELEGATE_REGISTER_EVENT, func(data any) {
		payload, ok := data.(DelegateRegisterPayload)
		if !ok || !isDelegate(payload.Delegate) {
			return
		}
		roster.put(payload.Delegate)
	})
	bus.Emit(GUARDRAILS_DELEGATE_REQUEST_EVENT, DelegateRequestPayload{
		EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()},
	})
	return roster
}

func (r *DelegateRoster) put(delegate GuardrailsDelegate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.delegates[delegate.ID]; !exists {
		r.order = append(r.order, delegate.ID)
	}
	r.delegates[delegate.ID] = delegate
}

// List is the enabled delegates, in registration order. A switch that throws
// disables the delegate, as upstream's does.
func (r *DelegateRoster) List() []GuardrailsDelegate {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]GuardrailsDelegate, 0, len(r.order))
	for _, id := range r.order {
		delegate, ok := r.delegates[id]
		if !ok || !delegateEnabled(delegate) {
			continue
		}
		out = append(out, delegate)
	}
	return out
}

// Shutdown forgets every delegate and stops listening, on session shutdown.
func (r *DelegateRoster) Shutdown() {
	if r.unsubscribe != nil {
		r.unsubscribe()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delegates = map[string]GuardrailsDelegate{}
	r.order = nil
}

func delegateEnabled(delegate GuardrailsDelegate) bool {
	if delegate.IsEnabled == nil {
		return true
	}
	enabled := false
	func() {
		defer func() { _ = recover() }()
		enabled = delegate.IsEnabled()
	}()
	return enabled
}

func isDelegate(delegate GuardrailsDelegate) bool {
	return strings.TrimSpace(delegate.ID) != "" && delegate.Name != "" && delegate.Decide != nil
}

// RegisterDelegate announces a delegate now and again whenever a feature asks
// for the roster. The returned function stops answering the request.
func RegisterDelegate(bus EventBus, delegate GuardrailsDelegate) func() {
	payload := DelegateRegisterPayload{Delegate: delegate}
	unsubscribe := bus.On(GUARDRAILS_DELEGATE_REQUEST_EVENT, func(any) {
		bus.Emit(GUARDRAILS_DELEGATE_REGISTER_EVENT, payload)
	})
	bus.Emit(GUARDRAILS_DELEGATE_REGISTER_EVENT, payload)
	return unsubscribe
}

// DelegateRequestPayload asks registered delegates to announce themselves.
type DelegateRequestPayload struct{ EventBase }

// DelegateRegisterPayload carries one delegate to the roster.
type DelegateRegisterPayload struct {
	Delegate GuardrailsDelegate `json:"delegate"`
}

// SortedIDs is a stable order for comparing delegates in tests.
func SortedIDs(delegates []GuardrailsDelegate) []string {
	ids := make([]string, len(delegates))
	for i, delegate := range delegates {
		ids[i] = delegate.ID
	}
	sort.Strings(ids)
	return ids
}
