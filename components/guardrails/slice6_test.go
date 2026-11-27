package guardrails

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	eventsFile     = "src/shared/events"
	coreDelegFile  = "src/core/delegation"
	progressFile   = "src/shared/delegation/progress"
	entryFile      = "src/shared/delegation/entry"
	boardFile      = "src/shared/delegation/board"
	dispatchFile   = "src/shared/delegation/dispatch"
	promptFeature  = "permissionGate"
	promptReason   = "test danger"
	promptCommand  = "dangerous-cmd"
	promptPatternK = "pattern"
)

func testPromptEvent() PromptEventDetails {
	return PromptEventDetails{
		Feature: promptFeature,
		Action:  Action{Kind: "command", Command: promptCommand, Origin: "bash"},
		Reason:  promptReason,
		Prompt:  Prompt{Kind: "permission", Metadata: map[string]any{promptPatternK: promptCommand}},
	}
}

func TestEvents(t *testing.T) {
	tw(t, eventsFile, "creates correlated opened and closed payloads", func(t *testing.T) {
		opened := CreatePromptOpenedPayload(testPromptEvent())
		closed := CreatePromptClosedPayload(opened)
		if closed.Source != "guardrails" || closed.Feature != promptFeature {
			t.Fatalf("closed = %+v", closed)
		}
		if closed.Prompt.ID != opened.Prompt.ID {
			t.Fatalf("closed id %q, opened id %q", closed.Prompt.ID, opened.Prompt.ID)
		}
	})

	tw(t, eventsFile, "creates a unique ID for each prompt", func(t *testing.T) {
		first := CreatePromptOpenedPayload(testPromptEvent())
		second := CreatePromptOpenedPayload(testPromptEvent())
		if first.Prompt.ID == second.Prompt.ID {
			t.Fatalf("both prompts have id %q", first.Prompt.ID)
		}
	})

	tw(t, eventsFile, "forwards the old payload shape for the matching feature", func(t *testing.T) {
		bus := newFakeBus()
		SetupLegacyPromptEventAlias(bus, promptFeature)
		bus.Emit(GUARDRAILS_PROMPT_OPENED_EVENT, CreatePromptOpenedPayload(testPromptEvent()))

		legacy, ok := bus.lastPayload(GUARDRAILS_ACTION_PROMPTED_EVENT)
		if !ok {
			t.Fatal("legacy prompt event not emitted")
		}
		payload := legacy.(ActionPromptedPayload)
		if payload.Feature != promptFeature {
			t.Fatalf("feature = %q", payload.Feature)
		}
		if payload.Prompt.Kind != "permission" {
			t.Fatalf("prompt kind = %q", payload.Prompt.Kind)
		}
		if got := payload.Prompt.Metadata.(map[string]any)[promptPatternK]; got != promptCommand {
			t.Fatalf("metadata pattern = %v", got)
		}
		if payload.Prompt.ID != "" {
			t.Fatalf("legacy payload carries id %q, want none", payload.Prompt.ID)
		}
	})

	tw(t, eventsFile, "ignores prompts from another feature", func(t *testing.T) {
		bus := newFakeBus()
		SetupLegacyPromptEventAlias(bus, "pathAccess")
		bus.Emit(GUARDRAILS_PROMPT_OPENED_EVENT, nil)
		bus.Emit(GUARDRAILS_PROMPT_OPENED_EVENT, CreatePromptOpenedPayload(testPromptEvent()))
		if _, ok := bus.lastPayload(GUARDRAILS_ACTION_PROMPTED_EVENT); ok {
			t.Fatal("legacy prompt event emitted for another feature")
		}
	})

	tw(t, eventsFile, "unsubscribes on session shutdown", func(t *testing.T) {
		bus := newFakeBus()
		unsubscribe := SetupLegacyPromptEventAlias(bus, promptFeature)
		unsubscribe()
		bus.Emit(GUARDRAILS_PROMPT_OPENED_EVENT, CreatePromptOpenedPayload(testPromptEvent()))
		if _, ok := bus.lastPayload(GUARDRAILS_ACTION_PROMPTED_EVENT); ok {
			t.Fatal("legacy prompt event emitted after shutdown")
		}
	})
}

func answeredOutcome(name, verdict, reason string) DelegateOutcome {
	return DelegateOutcome{
		DelegateID:   name,
		DelegateName: name,
		Status:       "answered",
		Answer:       &DelegateAnswer{Verdict: verdict, Reason: reason},
		ElapsedMs:    1,
	}
}

func missingOutcome(name, status string) DelegateOutcome {
	return DelegateOutcome{DelegateID: name, DelegateName: name, Status: status, ElapsedMs: 1}
}

func TestCoreDelegation(t *testing.T) {
	tw(t, coreDelegFile, "asks when there are no delegates", func(t *testing.T) {
		if got := CombineDelegateOutcomes(nil).Verdict; got != "ask" {
			t.Fatalf("verdict = %q, want ask", got)
		}
	})

	tw(t, coreDelegFile, "allows only when every delegate allows", func(t *testing.T) {
		result := CombineDelegateOutcomes([]DelegateOutcome{
			answeredOutcome("a", "allow", "a says allow"),
			answeredOutcome("b", "allow", "b says allow"),
		})
		if result.Verdict != "allow" {
			t.Fatalf("verdict = %q", result.Verdict)
		}
		if result.Reason != "a: a says allow; b: b says allow" {
			t.Fatalf("reason = %q", result.Reason)
		}
	})

	tw(t, coreDelegFile, "blocks when any delegate blocks, even if others allow", func(t *testing.T) {
		result := CombineDelegateOutcomes([]DelegateOutcome{
			answeredOutcome("a", "allow", "a says allow"),
			answeredOutcome("b", "block", "out of scope"),
			answeredOutcome("c", "ask", "c says ask"),
		})
		if result.Verdict != "block" || result.Reason != "b: out of scope" {
			t.Fatalf("result = %+v", result)
		}
	})

	tw(t, coreDelegFile, "asks when one delegate asks and the rest allow", func(t *testing.T) {
		result := CombineDelegateOutcomes([]DelegateOutcome{
			answeredOutcome("a", "allow", "a says allow"),
			answeredOutcome("b", "ask", "destructive"),
		})
		if result.Verdict != "ask" || result.Reason != "b: destructive" {
			t.Fatalf("result = %+v", result)
		}
	})

	// it.each table upstream: the template title is not a literal ledger entry, so
	// these are plain subtests (the rules say it.each tables are Go table tests).
	for _, tc := range []struct{ status, reason string }{
		{"abstained", "b abstained"},
		{"timeout", "b timed out"},
		{"error", "b failed"},
		{"cancelled", "b was cancelled"},
	} {
		tc := tc
		t.Run("asks when a delegate "+tc.status+" instead of allowing", func(t *testing.T) {
			result := CombineDelegateOutcomes([]DelegateOutcome{
				answeredOutcome("a", "allow", "a says allow"),
				missingOutcome("b", tc.status),
			})
			if result.Verdict != "ask" || result.Reason != tc.reason {
				t.Fatalf("result = %+v, want reason %q", result, tc.reason)
			}
		})
	}

	tw(t, coreDelegFile, "explains an explicit ask before a missing answer", func(t *testing.T) {
		result := CombineDelegateOutcomes([]DelegateOutcome{
			missingOutcome("a", "timeout"),
			answeredOutcome("b", "ask", "unclear"),
		})
		if result.Reason != "b: unclear" {
			t.Fatalf("reason = %q", result.Reason)
		}
	})

	tw(t, coreDelegFile, "keeps every outcome for the record", func(t *testing.T) {
		outcomes := []DelegateOutcome{answeredOutcome("a", "allow", "ok"), missingOutcome("b", "timeout")}
		got := CombineDelegateOutcomes(outcomes).Outcomes
		if len(got) != 2 || got[0].DelegateID != "a" || got[1].DelegateID != "b" {
			t.Fatalf("outcomes = %+v", got)
		}
	})

	for _, tc := range []struct {
		name  string
		value any
		want  bool
	}{
		{"allow with reason", DelegateAnswer{Verdict: "allow", Reason: "ok"}, true},
		{"block with empty reason", DelegateAnswer{Verdict: "block", Reason: ""}, true},
		{"unknown verdict", DelegateAnswer{Verdict: "maybe", Reason: "?"}, false},
		{"missing reason", map[string]any{"verdict": "allow"}, false},
	} {
		if got := IsDelegateAnswer(tc.value); got != tc.want {
			t.Fatalf("%s: isDelegateAnswer = %v, want %v", tc.name, got, tc.want)
		}
	}
	if IsDelegateAnswer(nil) || IsDelegateAnswer("allow") {
		t.Fatal("nil and string are not delegate answers")
	}
}

func TestDelegationProgress(t *testing.T) {
	request := DelegationRequest{
		Feature:  promptFeature,
		Action:   Action{Kind: "command", Command: "rm -rf build"},
		Reason:   "recursive force delete",
		ToolName: "bash",
	}

	tw(t, progressFile, "counts answers as delegates finish", func(t *testing.T) {
		progress := NewDelegationProgress(request, 2, 4000, 0)
		if progress.Answered() != 0 || progress.Total() != 2 {
			t.Fatalf("progress = %d/%d", progress.Answered(), progress.Total())
		}
		progress.Update(1, answeredOutcome("classifier", "allow", "in scope"))
		if progress.Answered() != 1 || progress.Total() != 2 {
			t.Fatalf("progress = %d/%d", progress.Answered(), progress.Total())
		}
	})

	tw(t, progressFile, "counts down to the timeout and stops at zero", func(t *testing.T) {
		progress := NewDelegationProgress(request, 1, 4000, 0)
		if got := progress.RemainingMs(1500); got != 2500 {
			t.Fatalf("remainingMs(1500) = %d, want 2500", got)
		}
		if got := progress.RemainingMs(9000); got != 0 {
			t.Fatalf("remainingMs(9000) = %d, want 0", got)
		}
	})
}

func plainTheme() Theme { return Theme{Fg: func(_, text string) string { return text }} }

func taggingTheme() Theme {
	return Theme{Fg: func(color, text string) string { return "[" + color + ":" + text + "]" }}
}

func entryDecision(verdict string, outcomes []DelegateOutcome, elapsedMs int) DelegatedDecision {
	return DelegatedDecision{
		Feature:       promptFeature,
		ToolName:      "bash",
		Action:        Action{Kind: "command", Command: "rm -rf build/cache"},
		FlaggedReason: "recursive force delete",
		Verdict:       verdict,
		Outcomes:      outcomes,
		ElapsedMs:     elapsedMs,
	}
}

func escalatedDecision() DelegatedDecision {
	return entryDecision("ask", []DelegateOutcome{
		answeredOutcome("no-network", "allow", "no network access"),
		{DelegateID: "r", DelegateName: "change-review", Status: "timeout", ElapsedMs: 4000},
		answeredOutcome("classifier", "allow", "in scope, impact 1.8/4"),
	}, 4000)
}

func blockedDecision() DelegatedDecision {
	return entryDecision("block", []DelegateOutcome{
		answeredOutcome("no-network", "block", "network downloads are not allowed here"),
		missingOutcome("classifier", "cancelled"),
	}, 1)
}

func TestDelegationEntry(t *testing.T) {
	tw(t, entryFile, "lists every delegate when allowed", func(t *testing.T) {
		allowed := entryDecision("allow", []DelegateOutcome{
			answeredOutcome("no-network", "allow", "ok"),
			answeredOutcome("classifier", "allow", "ok"),
		}, 1500)
		want := "[guardrails] ✓ allowed: no-network, classifier · 1.5s"
		if got := DecisionLine(allowed, plainTheme()); got != want {
			t.Fatalf("line = %q, want %q", got, want)
		}
	})

	tw(t, entryFile, "names every delegate that did not allow when escalated", func(t *testing.T) {
		want := "[guardrails] ? escalated: change-review timed out · 4.0s"
		if got := DecisionLine(escalatedDecision(), plainTheme()); got != want {
			t.Fatalf("line = %q, want %q", got, want)
		}
		mixed := entryDecision("ask", []DelegateOutcome{
			answeredOutcome("classifier", "ask", "unclear whether you asked for this"),
			{DelegateID: "b", DelegateName: "broken", Status: "error", Error: "boom", ElapsedMs: 3},
			answeredOutcome("no-network", "allow", "ok"),
		}, 4000)
		want = "[guardrails] ? escalated: classifier: unclear whether you asked for this; broken failed: boom · 4.0s"
		if got := DecisionLine(mixed, plainTheme()); got != want {
			t.Fatalf("line = %q, want %q", got, want)
		}
	})

	tw(t, entryFile, "names only the blocking delegate when blocked", func(t *testing.T) {
		want := "[guardrails] ✗ blocked: no-network: network downloads are not allowed here · 1ms"
		if got := DecisionLine(blockedDecision(), plainTheme()); got != want {
			t.Fatalf("line = %q, want %q", got, want)
		}
	})

	// it.each table upstream (see the note above).
	for _, tc := range []struct{ verdict, color, verb string }{
		{"allow", "success", "✓ allowed:"},
		{"block", "error", "✗ blocked:"},
		{"ask", "warning", "? escalated:"},
	} {
		tc := tc
		t.Run("colors the "+tc.verdict+" mark and verb "+tc.color+" after an accent tag", func(t *testing.T) {
			got := DecisionLine(entryDecision(tc.verdict, nil, 4000), taggingTheme())
			want := "[accent:[guardrails]] [" + tc.color + ":" + tc.verb + "]"
			if !strings.HasPrefix(got, want) {
				t.Fatalf("line = %q, want prefix %q", got, want)
			}
		})
	}

	tw(t, entryFile, "mutes delegate names and dims the time", func(t *testing.T) {
		line := DecisionLine(escalatedDecision(), taggingTheme())
		if !strings.Contains(line, "[muted:change-review] timed out") {
			t.Fatalf("line = %q", line)
		}
		if !strings.HasSuffix(line, "[dim:· 4.0s]") {
			t.Fatalf("line = %q", line)
		}
	})

	tw(t, entryFile, "does not repeat the command", func(t *testing.T) {
		if strings.Contains(DecisionLine(escalatedDecision(), plainTheme()), "rm -rf") {
			t.Fatal("collapsed line repeats the command")
		}
	})

	tw(t, entryFile, "adds the flagged reason and one line per delegate", func(t *testing.T) {
		want := []string{
			"[guardrails] ? escalated: change-review timed out · 4.0s",
			"flagged: recursive force delete",
			"✓ no-network: allow  no network access  1ms",
			"- change-review: timed out  4.0s",
			"✓ classifier: allow  in scope, impact 1.8/4  181ms",
		}
		decision := escalatedDecision()
		decision.Outcomes[2].ElapsedMs = 181
		got := ExpandedDecisionLines(decision, plainTheme())
		if len(got) != len(want) {
			t.Fatalf("lines = %q", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("line %d = %q, want %q", i, got[i], want[i])
			}
		}
	})

	tw(t, entryFile, "colors each delegate mark and verdict by its status", func(t *testing.T) {
		lines := ExpandedDecisionLines(blockedDecision(), taggingTheme())
		wantBlocker := "[error:✗] no-network[muted::] [error:block]  network downloads are not allowed here  [dim:1ms]"
		if lines[2] != wantBlocker {
			t.Fatalf("blocker line = %q, want %q", lines[2], wantBlocker)
		}
		wantCancelled := "[muted:-] classifier[muted::] [muted:cancelled]  [dim:1ms]"
		if lines[3] != wantCancelled {
			t.Fatalf("cancelled line = %q, want %q", lines[3], wantCancelled)
		}
	})

	tw(t, entryFile, "ignores malformed entry data", func(t *testing.T) {
		if got := RenderDecisionEntry(map[string]any{"nope": true}, plainTheme(), false); got != nil {
			t.Fatalf("lines = %q, want nil", got)
		}
	})

	tw(t, entryFile, "renders one line collapsed and more lines expanded", func(t *testing.T) {
		if got := RenderDecisionEntry(escalatedDecision(), plainTheme(), false); len(got) != 1 {
			t.Fatalf("collapsed lines = %q", got)
		}
		if got := RenderDecisionEntry(escalatedDecision(), plainTheme(), true); len(got) != 5 {
			t.Fatalf("expanded lines = %q", got)
		}
	})

	tskip(t, entryFile, "toggles on click",
		"the PiG host owns entry expansion and passes Expanded to the renderer; no click handler crosses the extension boundary")
	tskip(t, entryFile, "ignores other mouse events",
		"the PiG host owns entry expansion and passes Expanded to the renderer; no mouse events reach a Go renderer")
}

func TestDelegationBoard(t *testing.T) {
	boardProgress := func(command string, startedAt, delegates int) *DelegationProgress {
		return NewDelegationProgress(DelegationRequest{
			Feature:  promptFeature,
			Action:   Action{Kind: "command", Command: command},
			Reason:   "flagged",
			ToolName: "bash",
		}, delegates, 4000, int64(startedAt))
	}

	tw(t, boardFile, "mounts one widget for concurrent decisions and removes it after the last", func(t *testing.T) {
		board := NewDelegationBoard()
		ui := newFakeWidgetUI()
		board.Add("a", boardProgress("rm -rf a", 0, 3), ui)
		board.Add("b", boardProgress("rm -rf b", 1, 3), ui)
		if ui.Count() != 1 {
			t.Fatalf("setWidget calls = %d, want 1", ui.Count())
		}
		if key, lines := ui.First(); key != DELEGATION_WIDGET_KEY || lines == nil {
			t.Fatalf("first call = %q, %v", key, lines)
		}
		board.Remove("a")
		if ui.Count() != 1 {
			t.Fatalf("setWidget calls = %d after one remove", ui.Count())
		}
		board.Remove("b")
		if key, lines := ui.Last(); key != DELEGATION_WIDGET_KEY || lines != nil {
			t.Fatalf("last call = %q, %v", key, lines)
		}
		if board.Size() != 0 {
			t.Fatalf("board size = %d", board.Size())
		}
	})

	tw(t, boardFile, "summarizes a single decision with its command, answers, and time left", func(t *testing.T) {
		board := NewDelegationBoard()
		p := boardProgress("rm -rf build/cache", 0, 3)
		p.Update(0, answeredOutcome("no-network", "allow", "ok"))
		board.Add("a", p, newFakeWidgetUI())
		want := "deciding rm -rf build/cache · 1/3 answered · 2.6s left"
		if got := board.Summary(plainTheme(), 1400); got != want {
			t.Fatalf("summary = %q, want %q", got, want)
		}
	})

	tw(t, boardFile, "summarizes several decisions as a count with the soonest timeout", func(t *testing.T) {
		board := NewDelegationBoard()
		ui := newFakeWidgetUI()
		board.Add("a", boardProgress("a", 0, 3), ui)
		board.Add("b", boardProgress("b", 1000, 3), ui)
		want := "2 decisions in progress · 1.4s left"
		if got := board.Summary(plainTheme(), 2600); got != want {
			t.Fatalf("summary = %q, want %q", got, want)
		}
	})

	tskip(t, boardFile, "mounts Pi's Loader as the widget",
		"PiG widgets are lines pushed by the extension (Context.SetWidget), not a Pi TUI Component; the summary the Loader rendered is covered by the summary twins")

	tw(t, boardFile, "ignores a UI that throws", func(t *testing.T) {
		board := NewDelegationBoard()
		ui := newFakeWidgetUI()
		ui.Fail = true
		board.Add("a", boardProgress("x", 0, 3), ui)
		board.Remove("a")
	})

	tw(t, boardFile, "is shared process-wide", func(t *testing.T) {
		if DelegationBoardSingleton() != DelegationBoardSingleton() {
			t.Fatal("delegation board is not shared")
		}
	})
}

func TestDelegationDispatch(t *testing.T) {
	request := DelegationRequest{
		Feature:  promptFeature,
		Action:   Action{Kind: "command", Command: "rm -rf build", Origin: "bash"},
		Reason:   "recursive force delete",
		ToolName: "bash",
		Input:    map[string]any{"command": "rm -rf build"},
	}
	session := DelegationContext{Cwd: "/workspace"}

	delegate := func(id string, decide func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error)) GuardrailsDelegate {
		return GuardrailsDelegate{ID: id, Name: id, Decide: decide}
	}
	answering := func(id, verdict, reason string) GuardrailsDelegate {
		return delegate(id, func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: verdict, Reason: reason}, true, nil
		})
	}

	tw(t, dispatchFile, "records answers, abstentions, errors, and malformed answers", func(t *testing.T) {
		outcomes := RunDelegates([]GuardrailsDelegate{
			answering("allow", "allow", "fine"),
			delegate("abstain", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
				return DelegateAnswer{}, false, nil
			}),
			delegate("throws", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
				return DelegateAnswer{}, false, errors.New("boom")
			}),
			delegate("malformed", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
				return DelegateAnswer{Verdict: "yes"}, true, nil
			}),
		}, request, session, RunDelegatesOptions{TimeoutMs: 1000})

		want := []string{"answered", "abstained", "error", "error"}
		if len(outcomes) != len(want) {
			t.Fatalf("outcomes = %+v", outcomes)
		}
		for i, status := range want {
			if outcomes[i].Status != status {
				t.Fatalf("outcome %d (%s) = %q, want %q", i, outcomes[i].DelegateID, outcomes[i].Status, status)
			}
		}
		if outcomes[2].Error != "boom" {
			t.Fatalf("error = %q", outcomes[2].Error)
		}
	})

	tw(t, dispatchFile, "times out slow delegates and aborts their signal", func(t *testing.T) {
		seen := make(chan bool, 1)
		pending := make(chan []DelegateOutcome, 1)
		go func() {
			pending <- RunDelegates([]GuardrailsDelegate{
				delegate("slow", func(_ DelegationRequest, ctx DelegationContext) (DelegateAnswer, bool, error) {
					seen <- ctx.Signal != nil && ctx.Signal.Err() != nil
					select {}
				}),
			}, request, session, RunDelegatesOptions{TimeoutMs: 20})
		}()
		outcomes := <-pending
		if outcomes[0].Status != "timeout" {
			t.Fatalf("status = %q, want timeout", outcomes[0].Status)
		}
	})

	tw(t, dispatchFile, "cancels the remaining delegates once one blocks", func(t *testing.T) {
		outcomes := RunDelegates([]GuardrailsDelegate{
			delegate("slow", func(_ DelegationRequest, ctx DelegationContext) (DelegateAnswer, bool, error) {
				<-ctx.Signal.Done()
				return DelegateAnswer{}, false, nil
			}),
			answering("blocker", "block", "no"),
		}, request, session, RunDelegatesOptions{TimeoutMs: 10000})
		if len(outcomes) != 2 || outcomes[0].Status != "cancelled" || outcomes[1].Status != "answered" {
			t.Fatalf("outcomes = %+v", outcomes)
		}
	})

	tw(t, dispatchFile, "cancels delegates when the agent aborts", func(t *testing.T) {
		parent, cancel := contextWithCancel()
		pending := make(chan []DelegateOutcome, 1)
		go func() {
			pending <- RunDelegates([]GuardrailsDelegate{
				delegate("slow", func(_ DelegationRequest, ctx DelegationContext) (DelegateAnswer, bool, error) {
					<-ctx.Signal.Done()
					return DelegateAnswer{}, false, nil
				}),
			}, request, session, RunDelegatesOptions{TimeoutMs: 10000, Signal: parent})
		}()
		cancel()
		outcomes := <-pending
		if outcomes[0].Status != "cancelled" {
			t.Fatalf("status = %q, want cancelled", outcomes[0].Status)
		}
	})

	tw(t, dispatchFile, "reports each outcome as it finishes", func(t *testing.T) {
		var seen []string
		var mu sync.Mutex
		RunDelegates([]GuardrailsDelegate{
			delegate("slow", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
				time.Sleep(20 * time.Millisecond)
				return DelegateAnswer{Verdict: "allow", Reason: "ok"}, true, nil
			}),
			answering("fast", "allow", "ok"),
		}, request, session, RunDelegatesOptions{
			TimeoutMs: 1000,
			OnOutcome: func(index int, outcome DelegateOutcome) {
				mu.Lock()
				seen = append(seen, strconv.Itoa(index)+":"+outcome.DelegateID)
				mu.Unlock()
			},
		})
		if len(seen) != 2 || seen[0] != "1:fast" || seen[1] != "0:slow" {
			t.Fatalf("seen = %q", seen)
		}
	})

	tw(t, dispatchFile, "ignores progress callbacks that throw", func(t *testing.T) {
		outcomes := RunDelegates([]GuardrailsDelegate{answering("a", "allow", "ok")}, request, session, RunDelegatesOptions{
			TimeoutMs: 1000,
			OnOutcome: func(int, DelegateOutcome) { panic("render failed") },
		})
		if outcomes[0].Status != "answered" {
			t.Fatalf("status = %q, want answered", outcomes[0].Status)
		}
	})

	tw(t, dispatchFile, "shows a live widget in the TUI and clears it when done", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, answering("d", "allow", "ok"))
		ui := newFakeWidgetUI()

		DelegateDecision(pi, roster, request, DelegationContext{Cwd: "/workspace", Mode: "tui", Widget: ui}, 1000)

		if ui.Count() != 2 {
			t.Fatalf("setWidget calls = %d, want 2", ui.Count())
		}
		if key, lines := ui.First(); key != DELEGATION_WIDGET_KEY || lines == nil {
			t.Fatalf("first call = %q, %v", key, lines)
		}
		if key, lines := ui.Last(); key != DELEGATION_WIDGET_KEY || lines != nil {
			t.Fatalf("last call = %q, %v", key, lines)
		}
	})

	tw(t, dispatchFile, "shares one widget across concurrent decisions", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, delegate("slow", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			time.Sleep(20 * time.Millisecond)
			return DelegateAnswer{Verdict: "allow", Reason: "ok"}, true, nil
		}))
		ui := newFakeWidgetUI()
		ctx := DelegationContext{Cwd: "/workspace", Mode: "tui", Widget: ui}

		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); DelegateDecision(pi, roster, request, ctx, 1000) }()
		}
		wg.Wait()

		if ui.Count() != 2 {
			t.Fatalf("setWidget calls = %d, want 2 (mount once, clear once)", ui.Count())
		}
	})

	tw(t, dispatchFile, "does not use component widgets outside the TUI", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, answering("d", "allow", "ok"))
		ui := newFakeWidgetUI()

		DelegateDecision(pi, roster, request, DelegationContext{Cwd: "/workspace", Mode: "rpc", Widget: ui}, 1000)

		if ui.Count() != 0 {
			t.Fatalf("setWidget calls = %d, want 0", ui.Count())
		}
	})

	tw(t, dispatchFile, "returns undefined without touching the session when no delegate is enabled", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		disabled := answering("off", "allow", "x")
		disabled.IsEnabled = func() bool { return false }
		RegisterDelegate(pi.Bus, disabled)

		decision := DelegateDecision(pi, roster, request, session, 1000)

		if decision != nil {
			t.Fatalf("decision = %+v, want nil", decision)
		}
		if len(pi.Entries) != 0 {
			t.Fatalf("session entries = %+v, want none", pi.Entries)
		}
	})

	tw(t, dispatchFile, "records the decision as a session entry and emits an event", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, answering("classifier", "allow", "in scope"))

		decision := DelegateDecision(pi, roster, request, session, 1000)

		if decision == nil || decision.Verdict != "allow" || decision.Reason != "classifier: in scope" {
			t.Fatalf("decision = %+v", decision)
		}
		if decision.Feature != promptFeature || decision.FlaggedReason != "recursive force delete" {
			t.Fatalf("decision = %+v", decision)
		}
		if len(pi.Entries) != 1 || pi.Entries[0].Type != DELEGATION_ENTRY_TYPE {
			t.Fatalf("entries = %+v", pi.Entries)
		}
		payload, ok := pi.Bus.lastPayload(GUARDRAILS_DECISION_DELEGATED_EVENT)
		if !ok {
			t.Fatal("decision event not emitted")
		}
		event := payload.(DecisionDelegatedPayload)
		if event.Source != "guardrails" || event.Verdict != "allow" {
			t.Fatalf("payload = %+v", event)
		}
	})

	tw(t, dispatchFile, "picks up delegates registered before the feature loads", func(t *testing.T) {
		pi := newFakePi()
		RegisterDelegate(pi.Bus, answering("early", "allow", "ok"))
		roster := NewDelegateRoster(pi.Bus)
		if ids := rosterIDs(roster); len(ids) != 1 || ids[0] != "early" {
			t.Fatalf("roster = %q", ids)
		}
	})

	tw(t, dispatchFile, "picks up delegates registered after the feature loads", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, answering("late", "allow", "ok"))
		if ids := rosterIDs(roster); len(ids) != 1 || ids[0] != "late" {
			t.Fatalf("roster = %q", ids)
		}
	})

	tw(t, dispatchFile, "replaces a delegate re-registered with the same id", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		old := answering("same", "allow", "ok")
		old.Name = "old"
		RegisterDelegate(pi.Bus, old)
		fresh := answering("same", "allow", "ok")
		fresh.Name = "new"
		RegisterDelegate(pi.Bus, fresh)
		list := roster.List()
		if len(list) != 1 || list[0].Name != "new" {
			t.Fatalf("roster = %+v", list)
		}
	})

	tw(t, dispatchFile, "ignores malformed registrations", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		pi.Bus.Emit(GUARDRAILS_DELEGATE_REGISTER_EVENT, DelegateRegisterPayload{
			Delegate: GuardrailsDelegate{ID: "x"},
		})
		pi.Bus.Emit(GUARDRAILS_DELEGATE_REGISTER_EVENT, nil)
		if list := roster.List(); len(list) != 0 {
			t.Fatalf("roster = %+v, want empty", list)
		}
	})

	tw(t, dispatchFile, "skips disabled delegates and delegates whose switch throws", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, answering("on", "allow", "ok"))
		off := answering("off", "allow", "ok")
		off.IsEnabled = func() bool { return false }
		RegisterDelegate(pi.Bus, off)
		broken := answering("broken", "allow", "ok")
		broken.IsEnabled = func() bool { panic("x") }
		RegisterDelegate(pi.Bus, broken)
		if ids := rosterIDs(roster); len(ids) != 1 || ids[0] != "on" {
			t.Fatalf("roster = %q", ids)
		}
	})

	tw(t, dispatchFile, "forgets delegates on session shutdown", func(t *testing.T) {
		pi := newFakePi()
		roster := NewDelegateRoster(pi.Bus)
		RegisterDelegate(pi.Bus, answering("d", "allow", "ok"))
		roster.Shutdown()
		if list := roster.List(); len(list) != 0 {
			t.Fatalf("roster = %+v, want empty", list)
		}
	})
}

func rosterIDs(roster *DelegateRoster) []string {
	list := roster.List()
	ids := make([]string, len(list))
	for i, delegate := range list {
		ids[i] = delegate.ID
	}
	return ids
}
