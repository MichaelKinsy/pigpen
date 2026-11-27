package guardrails

import "testing"

// The permission gate's delegation twins: who gets asked, what gets recorded,
// and what the gate does with each verdict.

type delegationState struct {
	autoDeny            []PatternConfig
	requireConfirmation bool
}

func delegationGate(t *testing.T, state *delegationState, decide func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error)) (*PermissionGate, *fakePi, *fakeGateUI, *delegateSpy) {
	t.Helper()
	pi := newFakePi()
	spy := &delegateSpy{}
	if decide != nil {
		inner := decide
		RegisterDelegate(pi.Bus, GuardrailsDelegate{
			ID:   "test",
			Name: "test",
			Decide: func(request DelegationRequest, ctx DelegationContext) (DelegateAnswer, bool, error) {
				spy.calls++
				spy.request, spy.context = request, ctx
				return inner(request, ctx)
			},
		})
	}
	config := gateConfig(func(c *ResolvedConfig) {
		c.PermissionGate.AutoDenyPatterns = state.autoDeny
		c.PermissionGate.RequireConfirmation = state.requireConfirmation
	})
	gate := NewPermissionGate(PermissionGateOptions{
		Config:   func() ResolvedConfig { return config },
		Recorder: pi,
		Bus:      pi.Bus,
		Save:     func(string) error { return nil },
	})
	return gate, pi, newFakeGateUI(), spy
}

type delegateSpy struct {
	calls   int
	request DelegationRequest
	context DelegationContext
}

func newDelegationState() *delegationState {
	return &delegationState{requireConfirmation: true}
}

func decisionOf(t *testing.T, data any) DelegatedDecision {
	t.Helper()
	switch decision := data.(type) {
	case DelegatedDecision:
		return decision
	case *DelegatedDecision:
		return *decision
	}
	t.Fatalf("entry = %#v, want a DelegatedDecision", data)
	return DelegatedDecision{}
}

func entryTypes(pi *fakePi) []string {
	pi.mu.Lock()
	defer pi.mu.Unlock()
	out := make([]string, len(pi.Entries))
	for i, entry := range pi.Entries {
		out[i] = entry.Type
	}
	return out
}

func TestPermissionGateDelegation(t *testing.T) {
	tw(t, pgDelegFile, "prompts as before when no delegate is registered", func(t *testing.T) {
		gate, pi, ui, _ := delegationGate(t, newDelegationState(), nil)
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if ui.ConfirmCalls != 1 {
			t.Fatalf("confirm calls = %d, want 1", ui.ConfirmCalls)
		}
		if entries := entryTypes(pi); len(entries) != 0 {
			t.Fatalf("entries = %v, want none", entries)
		}
	})

	tw(t, pgDelegFile, "skips the prompt when delegates allow, and records the decision", func(t *testing.T) {
		gate, pi, ui, spy := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "allow", Reason: "in scope"}, true, nil
		})
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if ui.ConfirmCalls != 0 {
			t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
		}
		if spy.request.Feature != pgFeature || spy.request.Reason != testDanger || spy.request.Action.Command != dangerousCmd {
			t.Fatalf("request = %+v", spy.request)
		}
		if spy.context.Cwd != "/workspace" {
			t.Fatalf("cwd = %q, want /workspace", spy.context.Cwd)
		}
		if entries := entryTypes(pi); len(entries) != 1 || entries[0] != DELEGATION_ENTRY_TYPE {
			t.Fatalf("entries = %v", entries)
		}
		if decision := decisionOf(t, pi.Entries[0].Data); decision.Verdict != "allow" {
			t.Fatalf("entry = %#v", pi.Entries[0].Data)
		}
	})

	tw(t, pgDelegFile, "blocks without prompting when a delegate blocks", func(t *testing.T) {
		gate, pi, ui, _ := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "block", Reason: "out of scope"}, true, nil
		})
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || result.Reason != "Blocked by decision delegate: test: out of scope" {
			t.Fatalf("result = %+v", result)
		}
		if ui.ConfirmCalls != 0 {
			t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
		}
		payload, ok := pi.Bus.lastPayload(GUARDRAILS_ACTION_BLOCKED_EVENT)
		if !ok {
			t.Fatal("blocked event not emitted")
		}
		blocked := payload.(ActionBlockedPayload)
		if blocked.Feature != pgFeature || blocked.Block.Source != "delegate" {
			t.Fatalf("blocked = %+v", blocked)
		}
	})

	tw(t, pgDelegFile, "prompts when a delegate asks, after recording the decision", func(t *testing.T) {
		gate, pi, ui, _ := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "ask", Reason: "destructive"}, true, nil
		})
		if _, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui); err != nil {
			t.Fatalf("err = %v", err)
		}
		decision := decisionOf(t, pi.Entries[0].Data)
		if decision.Verdict != "ask" {
			t.Fatalf("entry = %#v", pi.Entries[0].Data)
		}
		if ui.ConfirmCalls != 1 {
			t.Fatalf("confirm calls = %d, want 1", ui.ConfirmCalls)
		}
	})

	tw(t, pgDelegFile, "never consults delegates for safe commands", func(t *testing.T) {
		gate, _, ui, spy := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "block", Reason: "x"}, true, nil
		})
		if result, err := gate.HandleToolCall(bashEvent("ls"), ui); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if spy.calls != 0 {
			t.Fatalf("delegate calls = %d, want 0", spy.calls)
		}
	})

	tw(t, pgDelegFile, "never consults delegates for auto-denied commands", func(t *testing.T) {
		state := newDelegationState()
		state.autoDeny = []PatternConfig{{Pattern: dangerousCmd}}
		gate, _, ui, spy := delegationGate(t, state, func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "allow", Reason: "x"}, true, nil
		})
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block {
			t.Fatalf("result = %+v, want a block", result)
		}
		if spy.calls != 0 {
			t.Fatalf("delegate calls = %d, want 0", spy.calls)
		}
	})

	tw(t, pgDelegFile, "never consults delegates when confirmation is off (nothing would prompt)", func(t *testing.T) {
		state := newDelegationState()
		state.requireConfirmation = false
		gate, _, ui, spy := delegationGate(t, state, func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "block", Reason: "x"}, true, nil
		})
		if result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if spy.calls != 0 {
			t.Fatalf("delegate calls = %d, want 0", spy.calls)
		}
	})

	tw(t, pgDelegFile, "delegates in RPC mode, then falls back to the select dialog on ask", func(t *testing.T) {
		gate, _, ui, spy := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "ask", Reason: "unclear"}, true, nil
		})
		ui.ModeValue = "rpc"
		ui.ConfirmResult = "" // the component gives no answer in RPC mode
		ui.SelectResult = "Allow once"
		if result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if spy.calls != 1 {
			t.Fatalf("delegate calls = %d, want 1", spy.calls)
		}
		if ui.SelectOptions == nil {
			t.Fatal("select dialog was not shown")
		}
	})

	tw(t, pgDelegFile, "allows in RPC mode without any dialog when delegates allow", func(t *testing.T) {
		gate, _, ui, _ := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "allow", Reason: "ok"}, true, nil
		})
		ui.ModeValue = "rpc"
		if result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if ui.ConfirmCalls != 0 {
			t.Fatalf("confirm calls = %d, want 0", ui.ConfirmCalls)
		}
		if ui.SelectOptions != nil {
			t.Fatalf("select options = %v, want none", ui.SelectOptions)
		}
	})

	tw(t, pgDelegFile, "never consults delegates in print/JSON mode (no UI: it blocks instead of prompting)", func(t *testing.T) {
		gate, _, ui, spy := delegationGate(t, newDelegationState(), func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "allow", Reason: "x"}, true, nil
		})
		ui.HasUIValue = false
		result, err := gate.HandleToolCall(bashEvent(dangerousCmd), ui)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block {
			t.Fatalf("result = %+v, want a block", result)
		}
		if spy.calls != 0 {
			t.Fatalf("delegate calls = %d, want 0", spy.calls)
		}
	})
}
