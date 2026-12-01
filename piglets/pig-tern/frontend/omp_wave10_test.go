package frontend

import (
	"reflect"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func samplePredictionView(choices ...string) *fe.View {
	children := make([]fe.ViewNode, 0, len(choices))
	for i, c := range choices {
		children = append(children, fe.ViewNode{
			Kind: fe.ViewKindText,
			ID:   "omp.composer.prediction.choice#" + string(rune('0'+i)),
			Text: c,
		})
	}
	return &fe.View{
		Root: fe.ViewNode{
			Kind:     fe.ViewKindContainer,
			ID:       "omp.composer.prediction",
			Rows:     0,
			Children: children,
		},
	}
}

func TestOmpWave10DefaultSessionComposerBarAndLayerInvariance(t *testing.T) {
	h := readyOmpRoles(t)
	ops := h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: sampleFooter()},
	)

	// Without predictions, omp.composer.bar must have exact baseline children only.
	bar := node(ops, "dock.editor.editor.bar")
	if bar == nil {
		t.Fatalf("missing composer bar: %#v", ops)
	}
	var barIDs []string
	for _, c := range bar["c"].([]any) {
		barIDs = append(barIDs, c.(map[string]any)["id"].(string))
	}
	want := []string{
		"dock.editor.editor.bar.model",
		"dock.editor.editor.bar.extras",
		"dock.editor.editor.bar.usage",
		"dock.editor.editor.bar.send",
	}
	if !reflect.DeepEqual(barIDs, want) {
		t.Fatalf("default composer bar children = %v, want %v", barIDs, want)
	}
	if node(ops, "dock.editor.editor.bar.accept") != nil || node(ops, "dock.editor.editor.bar.alternatives") != nil {
		t.Fatalf("unexpected prediction controls on default bar: %#v", ops)
	}
	if node(ops, "layer.prediction-alternatives") != nil || node(ops, "layer.agent-hub-card") != nil {
		t.Fatalf("unexpected wave10 layer overlays on default session: %#v", ops)
	}
}

func TestOmpWave10ComposerAcceptAndAlternativesControls(t *testing.T) {
	h := readyOmpRoles(t)
	_ = h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: sampleFooter()},
	)

	// Publishing predictions rebuilds composer bar to show Accept before Send.
	ops := h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 0, Node: fe.Lines{
			View: samplePredictionView("run the full test suite", "review the git diff", "commit the changes"),
		}},
	)
	accept := node(ops, "dock.editor.editor.bar.accept")
	if accept == nil || accept["k"] != "text" ||
		props(accept)["role"] != "omp.composer.accept" ||
		props(accept)["text"] != "Accept" ||
		props(accept)["title"] != "Accept suggestion ⇥" ||
		!reflect.DeepEqual(props(accept)["actions"], map[string]any{"click": "accept"}) {
		t.Fatalf("accept control = %#v (ops=%#v)", accept, ops)
	}
	if alt := node(ops, "dock.editor.editor.bar.alternatives"); alt != nil {
		t.Fatalf("alternatives must not appear while ghost is shown: %#v", alt)
	}

	// Clicking Accept inserts the suffix via Env.Edit without submitting.
	h.event(`{"ev":"action","sf":"pig","id":"dock.editor.editor.bar.accept","act":"accept"}`)
	h.synced()
	if want := []fe.Edit{{From: 0, To: 0, Text: "run the full test suite", Cursor: 23, Len: 0}}; !reflect.DeepEqual(h.edits, want) {
		t.Fatalf("click Accept edits = %#v, want %#v", h.edits, want)
	}
	if len(h.sends) != 0 {
		t.Fatalf("click Accept must not submit, got sends=%v", h.sends)
	}

	// Simulate PiG applying the edit: Accept disappears, "2 more" appears.
	ops = h.applyOps(fe.Op{
		Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1,
		Node: fe.Editor{Text: "run the full test suite", Cursor: 23, Sendable: true},
	})
	alt := node(ops, "dock.editor.editor.bar.alternatives")
	if alt == nil || alt["k"] != "text" ||
		props(alt)["role"] != "omp.composer.alternatives" ||
		props(alt)["text"] != "2 more" ||
		props(alt)["title"] != "Show other suggestions ⇥" ||
		!reflect.DeepEqual(props(alt)["actions"], map[string]any{"click": "alternatives"}) {
		t.Fatalf("alternatives control = %#v (ops=%#v)", alt, ops)
	}

	// Clicking "2 more" mounts the native prediction alternatives popup in layer.
	h.event(`{"ev":"action","sf":"pig","id":"dock.editor.editor.bar.alternatives","act":"alternatives"}`)
	h.synced()
	ops = takeOps(h)
	popup := node(ops, "layer.prediction-alternatives")
	if popup == nil || popup["k"] != "overlay" || props(popup)["role"] != "omp.prediction.alternatives" {
		t.Fatalf("prediction alternatives popup = %#v (ops=%#v)", popup, ops)
	}
	if !reflect.DeepEqual(props(popup)["anchor"], map[string]any{"caret": "dock.editor.editor.line.input"}) {
		t.Fatalf("popup anchor = %#v", props(popup)["anchor"])
	}
	list := node(ops, "layer.prediction-alternatives.select.list")
	if list == nil || list["k"] != "list" || props(list)["selected"] != "layer.prediction-alternatives.select.list.choice-0" {
		t.Fatalf("popup list = %#v", list)
	}

	// Tapping choice-2 replaces the draft via Env.Edit and closes the popup.
	h.event(`{"ev":"activate","sf":"pig","id":"layer.prediction-alternatives.select.list","item":"layer.prediction-alternatives.select.list.choice-2"}`)
	h.synced()
	ops = takeOps(h)
	if len(h.edits) != 2 || h.edits[1] != (fe.Edit{From: 0, To: 23, Text: "commit the changes", Cursor: 18, Len: 23}) {
		t.Fatalf("popup tap edits = %#v", h.edits)
	}
	if h.session.predictionListOpen {
		t.Fatal("popup should close after activating a choice")
	}
	sawDel := false
	for _, op := range ops {
		if arr, ok := op.([]any); ok && len(arr) >= 2 && arr[0] == "del" && arr[1] == "layer.prediction-alternatives" {
			sawDel = true
		}
	}
	if !sawDel {
		t.Fatalf("expected del layer.prediction-alternatives on close: %#v", ops)
	}

	// Working state hides Accept/N more while showing Stop.
	ops = h.applyOps(
		fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		workingOp(fe.Insert, fe.Working{Kind: fe.WorkingAgent, Message: "Working"}),
	)
	if node(ops, "dock.editor.editor.bar.accept") != nil || node(ops, "dock.editor.editor.bar.alternatives") != nil {
		t.Fatalf("prediction controls must not mount while running: %#v", ops)
	}
}

func TestOmpWave10PredictionPopupKeyFlowPR19152(t *testing.T) {
	h := readyOmpRoles(t)
	_ = h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 0, Node: fe.Lines{
			View: samplePredictionView("run tests", "check git status", "push branch"),
		}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{
			Text: "", Cursor: 0, Sendable: true,
		}},
	)
	takeOps(h)

	// 1. Right inserts ghost choice[0].
	if !h.session.HandleInput("\x1b[C") {
		t.Fatal("Right should accept ghost prediction")
	}
	_ = h.applyOps(fe.Op{
		Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1,
		Node: fe.Editor{Text: "run tests", Cursor: 9, Sendable: true},
	})
	h.edits = nil
	takeOps(h)

	// 2. Right again (single-line, cursor at end, buffer == choice[0]) opens popup at index 0.
	if !h.session.HandleInput("\x1b[C") {
		t.Fatal("Right on inserted prediction should open alternatives popup")
	}
	ops := takeOps(h)
	if !h.session.predictionListOpen || h.session.predictionListIdx != 0 {
		t.Fatalf("popup state = open:%v idx:%d, want true, 0", h.session.predictionListOpen, h.session.predictionListIdx)
	}
	if node(ops, "layer.prediction-alternatives") == nil {
		t.Fatalf("expected layer.prediction-alternatives mounted: %#v", ops)
	}

	// 3. Held Right repeat while selected item == editor.Text MUST keep popup open (exact PR #19152 behavior).
	if !h.session.HandleInput("\x1b[C") {
		t.Fatal("Right on unchanged selection should be consumed")
	}
	if !h.session.HandleInput("\x1b[1;1:2C") {
		t.Fatal("Kitty Right repeat on unchanged selection should be consumed")
	}
	if !h.session.predictionListOpen || len(h.edits) != 0 {
		t.Fatalf("held Right on unchanged selection must keep list open with no edit: open=%v edits=%#v", h.session.predictionListOpen, h.edits)
	}

	// 4. Up wraps to last item (idx=2); Down wraps back to 0 then to 1.
	if !h.session.HandleInput("\x1b[A") || h.session.predictionListIdx != 2 {
		t.Fatalf("Up should wrap to idx=2, got %d", h.session.predictionListIdx)
	}
	if !h.session.HandleInput("\x1b[B") || h.session.predictionListIdx != 0 {
		t.Fatalf("Down should wrap to idx=0, got %d", h.session.predictionListIdx)
	}
	if !h.session.HandleInput("\x1b[B") || h.session.predictionListIdx != 1 {
		t.Fatalf("Down should advance to idx=1, got %d", h.session.predictionListIdx)
	}

	// 5. Right when selected item differs replaces draft and closes popup.
	if !h.session.HandleInput("\x1b[C") {
		t.Fatal("Right on different choice should apply and close")
	}
	if h.session.predictionListOpen {
		t.Fatal("popup should close after Right applied different choice")
	}
	if want := []fe.Edit{{From: 0, To: 9, Text: "check git status", Cursor: 16, Len: 9}}; !reflect.DeepEqual(h.edits, want) {
		t.Fatalf("Right apply edits = %#v, want %#v", h.edits, want)
	}
	_ = h.applyOps(fe.Op{
		Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1,
		Node: fe.Editor{Text: "check git status", Cursor: 16, Sendable: true},
	})
	h.edits = nil

	// 6. Tab opens popup at index 1 ("check git status"); Tab again on unchanged closes without edit.
	if !h.session.HandleInput("\t") || !h.session.predictionListOpen || h.session.predictionListIdx != 1 {
		t.Fatalf("Tab should open popup at current idx=1, got open=%v idx=%d", h.session.predictionListOpen, h.session.predictionListIdx)
	}
	if !h.session.HandleInput("\t") || h.session.predictionListOpen || len(h.edits) != 0 {
		t.Fatalf("Tab on unchanged selection should close without edit: open=%v edits=%#v", h.session.predictionListOpen, h.edits)
	}

	// 7. Re-open with Tab, move Up to 0, Esc closes without changing draft.
	if !h.session.HandleInput("\t") || !h.session.HandleInput("\x1b[A") || h.session.predictionListIdx != 0 {
		t.Fatalf("re-open + Up failed: open=%v idx=%d", h.session.predictionListOpen, h.session.predictionListIdx)
	}
	if !h.session.HandleInput("\x1b") || h.session.predictionListOpen || len(h.edits) != 0 {
		t.Fatalf("Esc should close popup without edit: open=%v edits=%#v", h.session.predictionListOpen, h.edits)
	}

	// 8. Re-open with Tab, Down to 2 ("push branch"), Enter replaces draft, closes popup, and submits via Env.Send.
	if !h.session.HandleInput("\t") || !h.session.HandleInput("\x1b[B") || h.session.predictionListIdx != 2 {
		t.Fatalf("re-open + Down failed: open=%v idx=%d", h.session.predictionListOpen, h.session.predictionListIdx)
	}
	if !h.session.HandleInput("\r") {
		t.Fatal("Enter should submit selected prediction")
	}
	if h.session.predictionListOpen {
		t.Fatal("popup should close on Enter")
	}
	if want := []fe.Edit{{From: 0, To: 16, Text: "", Cursor: 0, Len: 16}}; !reflect.DeepEqual(h.edits, want) {
		t.Fatalf("Enter edits = %#v, want %#v", h.edits, want)
	}
	if want := []string{"push branch"}; !reflect.DeepEqual(h.sends, want) {
		t.Fatalf("Enter sends = %v, want %v", h.sends, want)
	}

	// 9. Popup auto-closes when predictions clear, draft diverges, or autocomplete opens.
	_ = h.applyOps(fe.Op{
		Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1,
		Node: fe.Editor{Text: "push branch", Cursor: 11, Sendable: true},
	})
	if !h.session.HandleInput("\t") || !h.session.predictionListOpen {
		t.Fatal("expected popup open")
	}
	_ = h.applyOps(fe.Op{
		Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1,
		Node: fe.Editor{Text: "push branch now", Cursor: 15, Sendable: true},
	})
	if h.session.predictionListOpen {
		t.Fatal("popup must close when draft diverges from predictions")
	}
	_ = h.applyOps(fe.Op{
		Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1,
		Node: fe.Editor{Text: "push branch", Cursor: 11, Sendable: true},
	})
	if !h.session.HandleInput("\t") || !h.session.predictionListOpen {
		t.Fatal("expected popup open before autocomplete")
	}
	_ = h.applyOps(
		fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "/he", Cursor: 3, Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 2, Node: fe.Lines{Lines: []string{"→ help  Show help"}}},
	)
	if h.session.predictionListOpen {
		t.Fatal("popup must close when autocomplete opens")
	}
}

func TestOmpWave10AgentHubTallPaneFloatingCardPR19246(t *testing.T) {
	h := readyOmpRoles(t)
	h.session.onAgentHubSnapshot(AgentHubSnapshot{
		RunningCount:     1,
		InspectableCount: 2,
		Agents: []AgentHubItem{
			{ID: "scout-1", DisplayName: "scout-1", AgentType: "scout", Status: "running", Task: "Inspect files"},
			{ID: "worker-1", DisplayName: "worker-1", AgentType: "task", Status: "idle", Task: "Apply edits"},
		},
	})
	// 1. Short pane (< 60 rows, e.g. 120x40): direct SizeLG picker in layer (baseline behavior).
	h.event(`{"ev":"resize","cols":120,"rows":40}`)
	takeOps(h)

	h.session.openAgentHub()
	ops := takeOps(h)
	hub := node(ops, "layer.agent-hub")
	if hub == nil || hub["k"] != "picker" || props(hub)["size"] != "lg" {
		t.Fatalf("short pane (40 rows) hub = %#v, want direct picker size=lg (ops=%#v)", hub, ops)
	}
	if card := node(ops, "layer.agent-hub-card"); card != nil {
		t.Fatalf("short pane must not wrap in agent-hub-card: %#v", card)
	}

	// 2. Resize across 60 rows (120x60) while open -> rebuilds into overlay[omp.overlay.agentHub]{size:"lg"} wrapping picker{size:"screen"}.
	h.event(`{"ev":"resize","cols":120,"rows":60}`)
	ops = takeOps(h)
	card := node(ops, "layer.agent-hub-card")
	if card == nil || card["k"] != "overlay" || props(card)["role"] != "omp.overlay.agentHub" ||
		props(card)["size"] != "lg" || props(card)["modal"] != true {
		t.Fatalf("tall wide pane (120x60) card = %#v (ops=%#v)", card, ops)
	}
	innerPicker := node(ops, "layer.agent-hub-card.agent-hub")
	if innerPicker == nil || innerPicker["k"] != "picker" || props(innerPicker)["size"] != "screen" {
		t.Fatalf("tall pane inner picker = %#v, want size=screen", innerPicker)
	}

	// Picker selection/actions still work inside the tall overlay card.
	h.event(`{"ev":"select","sf":"pig","id":"layer.agent-hub-card.agent-hub","item":"worker-1"}`)
	h.synced()
	takeOps(h)
	if h.session.agentHubUI.selectedID != "worker-1" {
		t.Fatalf("select inside tall card selectedID = %q, want worker-1", h.session.agentHubUI.selectedID)
	}

	// 3. Resize across narrow-sheet breakpoint (< 100 cols, e.g. 90x65) -> card size becomes "full".
	h.event(`{"ev":"resize","cols":90,"rows":65}`)
	ops = takeOps(h)
	cardProps := shownBy(ops)["layer.agent-hub-card"]
	if cardProps == nil || cardProps["size"] != "full" {
		t.Fatalf("tall narrow pane (90x65) card size = %#v, want full (ops=%#v)", cardProps, ops)
	}

	// 4. Resize back to wide (>= 100 cols, 120x65) -> card size returns to "lg".
	h.event(`{"ev":"resize","cols":120,"rows":65}`)
	ops = takeOps(h)
	cardProps = shownBy(ops)["layer.agent-hub-card"]
	if cardProps == nil || cardProps["size"] != "lg" {
		t.Fatalf("tall wide pane (120x65) card size = %#v, want lg (ops=%#v)", cardProps, ops)
	}

	// 5. Resize back below 60 rows (120x24) -> unwraps back to direct SizeLG picker.
	h.event(`{"ev":"resize","cols":120,"rows":24}`)
	ops = takeOps(h)
	hub = node(ops, "layer.agent-hub")
	if hub == nil || hub["k"] != "picker" || props(hub)["size"] != "lg" {
		t.Fatalf("resized back to 24 rows hub = %#v, want direct picker size=lg (ops=%#v)", hub, ops)
	}
	// 5. Close Agent Hub -> layer clears cleanly.
	h.session.closeAgentHub()
	ops = takeOps(h)
	if h.session.agentHubUI.open {
		t.Fatal("Agent Hub should be closed")
	}
	if len(ops) == 0 {
		t.Fatal("closing Agent Hub should emit delete op")
	}
}

func TestOmpWave10SlashCommandIconsBestOfAndSide(t *testing.T) {
	if got := ompAutocompleteIcon('/', "/best-of"); got == "" || got == "action" {
		t.Fatalf("best-of icon = %q, want dedicated icon", got)
	}
	if got := ompAutocompleteIcon('/', "/side"); got == "" || got == "action" {
		t.Fatalf("side icon = %q, want dedicated icon", got)
	}
	if got := ompSlashCommandIcons["best-of"]; got != "scale" {
		t.Fatalf("ompSlashCommandIcons[best-of] = %q, want scale", got)
	}
	if got := ompSlashCommandIcons["side"]; got != "message" {
		t.Fatalf("ompSlashCommandIcons[side] = %q, want message", got)
	}
	// Verify hello reply rows parsing as well.
	h := newHarnessEnv(t, map[string]string{"PIG_TERN_ROLES": "omp"})
	h.reply(`,"cols":120,"rows":64`)
	h.session.mu.Lock()
	gotRows := h.session.rows
	gotCols := h.session.cols
	h.session.mu.Unlock()
	if gotRows != 64 || gotCols != 120 {
		t.Fatalf("hello parsed cols=%d rows=%d, want 120, 64", gotCols, gotRows)
	}
	if !strings.Contains(string(ompSlashCommandIcons["best-of"]), "scale") {
		t.Fatal("unexpected best-of icon")
	}
}

func TestOmpWave10QueueEditorNoDoublePatchOnPredictionAccept(t *testing.T) {
	h := readyOmpRoles(t)
	_ = h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 1, Node: fe.Lines{
			View: samplePredictionView("run the full test suite", "check git status"),
		}},
	)

	// Type prefix "run" then accept full prediction -> must NOT panic and must emit a single text delta.
	_ = h.applyOps(fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "run", Cursor: 3, Sendable: true}})

	ops := h.applyOps(fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "run the full test suite", Cursor: 23, Sendable: true}})
	textOps := 0
	for _, raw := range ops {
		if arr, ok := raw.([]any); ok && len(arr) > 0 && arr[0] == "text" {
			textOps++
		}
	}
	if textOps != 1 {
		t.Fatalf("expected exactly 1 text delta op on prediction accept, got %d (ops=%#v)", textOps, ops)
	}

	// Typing "R" then "e" against "Run the tests" must produce "Re", not "RRe".
	_ = h.applyOps(
		fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "dock", Node: fe.Lines{
			View: samplePredictionView("Run the tests", "Review the diff"),
		}},
		fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
	)
	_ = h.applyOps(fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "R", Cursor: 1, Sendable: true}})
	ops = h.applyOps(fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "Re", Cursor: 2, Sendable: true}})
	textOps = 0
	var inserted string
	for _, raw := range ops {
		if arr, ok := raw.([]any); ok && len(arr) >= 4 && arr[0] == "text" {
			textOps++
			if s, ok := arr[3].(string); ok {
				inserted += s
			}
		}
	}
	if textOps != 1 || inserted != "e" {
		t.Fatalf("typing R->Re emitted textOps=%d inserted=%q, want 1 op inserting \"e\" (ops=%#v)", textOps, inserted, ops)
	}
}

func TestOmpWave10PredictionPopupIgnoresKittyKeyReleases(t *testing.T) {
	h := readyOmpRoles(t)
	_ = h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "run tests", Cursor: 9, Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 1, Node: fe.Lines{
			View: samplePredictionView("run tests", "check status"),
		}},
	)
	h.session.mu.Lock()
	h.session.insertedPrediction = "run tests"
	h.session.mu.Unlock()

	// Open popup with Right arrow.
	if !h.session.HandleInput("\x1b[C") {
		t.Fatal("Right should open prediction alternatives popup")
	}
	h.session.mu.Lock()
	open := h.session.predictionListOpen
	h.session.mu.Unlock()
	if !open {
		t.Fatal("predictionListOpen should be true after Right")
	}

	// Kitty Right release (\x1b[1;1:3C) and Down release (\x1b[1;1:3B) must NOT close popup.
	for _, seq := range []string{"\x1b[1;1:3C", "\x1b[1;1:3B"} {
		if h.session.HandleInput(seq) {
			t.Fatalf("release sequence %q should not be consumed as an action", seq)
		}
		h.session.mu.Lock()
		stillOpen := h.session.predictionListOpen
		h.session.mu.Unlock()
		if !stillOpen {
			t.Fatalf("release sequence %q closed predictionListOpen", seq)
		}
	}
}

func TestOmpWave10PredictionPopupEnterClearsDraftBeforeSend(t *testing.T) {
	h := readyOmpRoles(t)
	var edits []fe.Edit
	var sends []string
	h.session.env.Edit = func(ed fe.Edit) { edits = append(edits, ed) }
	h.session.env.Send = func(text string) { sends = append(sends, text) }

	_ = h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "run tests", Cursor: 9, Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 1, Node: fe.Lines{
			View: samplePredictionView("run tests", "check status"),
		}},
	)
	h.session.mu.Lock()
	h.session.insertedPrediction = "run tests"
	h.session.predictionListOpen = true
	h.session.predictionListIdx = 1
	h.session.mu.Unlock()

	if !h.session.HandleInput("\r") {
		t.Fatal("Enter should be handled when prediction popup is open")
	}
	if len(edits) != 1 || edits[0].Text != "" || edits[0].From != 0 || edits[0].To != 9 {
		t.Fatalf("Enter on sendable editor edits = %+v, want single clear Edit to \"\"", edits)
	}
	if len(sends) != 1 || sends[0] != "check status" {
		t.Fatalf("Enter sends = %+v, want [\"check status\"]", sends)
	}
}

func TestOmpWave10PredictionSuffixUnicodeCaseWidth(t *testing.T) {
	h := readyOmpRoles(t)
	h.session.mu.Lock()
	h.session.predictions = []string{"İstanbul'a git"}
	got := h.session.ompPredictionSuffix(fe.Editor{Text: "i", Cursor: 1, Sendable: true})
	h.session.mu.Unlock()
	if got != "stanbul'a git" {
		t.Fatalf("ompPredictionSuffix(\"i\" vs \"İstanbul'a git\") = %q, want %q", got, "stanbul'a git")
	}
}
