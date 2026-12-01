package frontend

import (
	"encoding/base64"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func waitForPanelOpen(t *testing.T, h *harness) []any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.session.mu.Lock()
		open := h.session.panel != nil
		h.session.mu.Unlock()
		if open {
			if ops := takeOps(h); len(ops) > 0 {
				return ops
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for native panel to open")
	return nil
}

func waitPanelDone(t *testing.T, ch <-chan ompPanelOutcome) ompPanelOutcome {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for native panel to settle")
		return ompPanelOutcome{}
	}
}

func TestOmpPanelContextOverlay(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}})
	_ = takeOps(h)

	done := make(chan ompPanelOutcome, 1)
	go func() {
		res, handled := h.session.runPanel(PanelRequest{
			Kind: PanelContext,
			Context: &ContextPanelData{
				ModelName:       "claude-sonnet-4-5",
				ContextWindow:   200_000,
				UsedTokens:      20_000,
				FreeTokens:      150_000,
				AutoCompactBuf:  30_000,
				ThresholdTokens: 170_000,
				Categories: []ContextCategoryData{
					{ID: "system", Label: "System prompt", Tokens: 5_000, Color: "accent"},
					{ID: "tools", Label: "System tools", Tokens: 7_000, Color: "info"},
					{ID: "messages", Label: "Messages", Tokens: 8_000, Color: "success"},
				},
			},
		})
		done <- ompPanelOutcome{res: res, handled: handled}
	}()

	ops := waitForPanelOpen(t, h)
	ov := node(ops, "layer.omp-panel")
	if ov == nil || ov["k"] != "overlay" || props(ov)["role"] != "omp.overlay.report" {
		t.Fatalf("context overlay = %#v", ov)
	}
	ctxCol := node(ops, "layer.omp-panel.wrap.body.context")
	if ctxCol == nil || props(ctxCol)["role"] != "omp.context" {
		t.Fatalf("context col = %#v", ctxCol)
	}
	bar := node(ops, "layer.omp-panel.wrap.body.context.bar")
	if bar == nil || bar["k"] != "meter" {
		t.Fatalf("context bar = %#v", bar)
	}
	if row := node(ops, "layer.omp-panel.wrap.body.context.cats.buffer"); row == nil || props(row)["role"] != "omp.context.cat.buffer" {
		t.Fatalf("autocompact buffer row = %#v", row)
	}
	// Escape closes panel and restores composer focus.
	if !h.session.HandleInput("\x1b") {
		t.Fatal("expected Escape consumed by context panel")
	}
	out := waitPanelDone(t, done)
	if !out.handled || out.res.Action != "close" {
		t.Fatalf("context outcome = %+v", out)
	}
}

func TestOmpPanelUsageTabsAndClose(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}})
	_ = takeOps(h)

	done := make(chan ompPanelOutcome, 1)
	go func() {
		res, handled := h.session.runPanel(PanelRequest{
			Kind: PanelUsage,
			Usage: &UsagePanelData{
				ModelName:        "gpt-6.1-sol",
				Provider:         "github-copilot",
				InputTokens:      12_000,
				OutputTokens:     3_000,
				CacheReadTokens:  8_000,
				CacheWriteTokens: 1_000,
				TotalTokens:      24_000,
				Cost:             0.18,
				Turns:            4,
			},
		})
		done <- ompPanelOutcome{res: res, handled: handled}
	}()

	ops := waitForPanelOpen(t, h)
	ov := node(ops, "layer.omp-panel")
	if ov == nil || props(ov)["role"] != "omp.overlay.usage" {
		t.Fatalf("usage overlay = %#v", ov)
	}
	if stats := node(ops, "layer.omp-panel.body.stats"); stats == nil || props(stats)["role"] != "omp.usage.stats" {
		t.Fatalf("usage stats = %#v", stats)
	}
	// Tab switches to Details KV view.
	if !h.session.HandleInput("\t") {
		t.Fatal("expected Tab consumed by usage panel")
	}
	detailOps := takeOps(h)
	if kv := node(detailOps, "layer.omp-panel.body.kv"); kv == nil || kv["k"] != "kv" {
		t.Fatalf("usage details kv = %#v", detailOps)
	}
	// Click Close button.
	h.event(`{"ev":"action","sf":"pig","id":"layer.omp-panel.body.actions.close","act":"close"}`)
	h.synced()
	out := waitPanelDone(t, done)
	if !out.handled || out.res.Action != "close" {
		t.Fatalf("usage outcome = %+v", out)
	}
}

func TestOmpPanelJobsMasterDetailAndCancel(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}})
	_ = takeOps(h)

	var cancelled atomic.Bool
	done := make(chan ompPanelOutcome, 1)
	go func() {
		res, handled := h.session.runPanel(PanelRequest{
			Kind: PanelJobs,
			Jobs: &JobsPanelData{
				Load: func() []JobPanelItem {
					status := "running"
					if cancelled.Load() {
						status = "cancelled"
					}
					return []JobPanelItem{
						{ID: "bg_1", Kind: "bash", Label: "go test ./...", Status: status, StartedMs: time.Now().Add(-5 * time.Second).UnixMilli(), Output: "PASS"},
						{ID: "bg_2", Kind: "agent", Label: "Scout", Status: "completed", StartedMs: time.Now().Add(-20 * time.Second).UnixMilli(), Result: "done"},
					}
				},
				Cancel: func(id string) bool {
					if id == "bg_1" {
						cancelled.Store(true)
						return true
					}
					return false
				},
			},
		})
		done <- ompPanelOutcome{res: res, handled: handled}
	}()

	ops := waitForPanelOpen(t, h)
	if ov := node(ops, "layer.omp-panel"); ov == nil || props(ov)["role"] != "omp.overlay.jobs" {
		t.Fatalf("jobs overlay = %#v", ov)
	}
	if split := node(ops, "layer.omp-panel.root.split"); split == nil || props(split)["role"] != "omp.jobs.split" {
		t.Fatalf("jobs split = %#v", split)
	}
	// Press 'x' to cancel selected running job bg_1.
	if !h.session.HandleInput("x") {
		t.Fatal("expected x consumed by jobs panel")
	}
	if !cancelled.Load() {
		t.Fatal("expected bg_1 cancelled via x key")
	}
	// Close via Esc.
	h.session.HandleInput("\x1b")
	out := waitPanelDone(t, done)
	if !out.handled || out.res.Action != "close" {
		t.Fatalf("jobs outcome = %+v", out)
	}
}

func TestOmpPanelPauseOverlayAndOSC7501(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}})
	_ = takeOps(h)
	h.out.take()

	done := make(chan ompPanelOutcome, 1)
	go func() {
		res, handled := h.session.runPanel(PanelRequest{
			Kind: PanelPause,
			Pause: &PausePanelData{
				SessionName: "Sprint 4",
				StartedAtMs: time.Now().Add(-3 * time.Second).UnixMilli(),
				Summary:     "1 running jobs/agents",
			},
		})
		done <- ompPanelOutcome{res: res, handled: handled}
	}()

	ops := waitForPanelOpen(t, h)
	if ov := node(ops, "layer.omp-panel"); ov == nil || props(ov)["role"] != "omp.overlay.pause" {
		t.Fatalf("pause overlay = %#v", ov)
	}
	if clk := node(ops, "layer.omp-panel.root.hero.meta.clock"); clk == nil || clk["k"] != "elapsed" || props(clk)["role"] != "omp.pause.clock" {
		t.Fatalf("pause clock = %#v", clk)
	}
	// Space resumes and clears OSC 7501 blocked status.
	if !h.session.HandleInput(" ") {
		t.Fatal("expected space consumed by pause panel")
	}
	out := waitPanelDone(t, done)
	if !out.handled || out.res.Action != "resume" {
		t.Fatalf("pause outcome = %+v", out)
	}
	raw := h.out.take()
	if !strings.Contains(raw, "\x1b]7501;state=clear\x1b\\") {
		t.Fatalf("expected OSC 7501 clear on pause resume, got %q", raw)
	}
}

func TestOmpPanelBtwHistoryAndPlanReview(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}})
	_ = takeOps(h)

	// 1. BTW history: select item, press 'c' to copy OSC 52, Esc to close.
	doneBtw := make(chan ompPanelOutcome, 1)
	go func() {
		res, handled := h.session.runPanel(PanelRequest{
			Kind: PanelBtwHistory,
			BtwHistory: &BtwHistoryPanelData{
				Items: []BtwHistoryItem{
					{ID: "b1", Question: "How does dock work?", Answer: "It renders TSP slots.", CreatedAtMs: time.Now().UnixMilli()},
					{ID: "b2", Question: "What about focus?", Answer: "OpFocus moves the caret.", CreatedAtMs: time.Now().Add(-time.Minute).UnixMilli()},
				},
			},
		})
		doneBtw <- ompPanelOutcome{res: res, handled: handled}
	}()
	ops := waitForPanelOpen(t, h)
	if ov := node(ops, "layer.omp-panel"); ov == nil || props(ov)["role"] != "omp.overlay.btwHistory" {
		t.Fatalf("btw overlay = %#v", ov)
	}
	h.out.take()
	h.session.HandleInput("c")
	wantClip := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("It renders TSP slots.")) + "\x07"
	if raw := h.out.take(); !strings.Contains(raw, wantClip) {
		t.Fatalf("expected OSC 52 copy for btw answer, got %q", raw)
	}
	h.session.HandleInput("\x1b")
	outBtw := waitPanelDone(t, doneBtw)
	if !outBtw.handled || outBtw.res.Action != "close" {
		t.Fatalf("btw outcome = %+v", outBtw)
	}

	// 2. Plan review: renders TOC + Markdown sections + options; Down + Enter picks second option.
	donePlan := make(chan ompPanelOutcome, 1)
	go func() {
		res, handled := h.session.runPanel(PanelRequest{
			Kind: PanelPlanReview,
			PlanReview: &PlanReviewPanelData{
				Title:    "Refactor Auth",
				FilePath: "local://PLAN.md",
				Content:  "# Overview\nIntro text.\n\n## Steps\n- Step 1\n- Step 2\n",
				Options:  []string{"Approve and execute", "Refine plan", "Save"},
			},
		})
		donePlan <- ompPanelOutcome{res: res, handled: handled}
	}()
	planOps := waitForPanelOpen(t, h)
	if ov := node(planOps, "layer.omp-panel"); ov == nil || props(ov)["role"] != "omp.overlay.planReview" {
		t.Fatalf("plan overlay = %#v", ov)
	}
	if toc := node(planOps, "layer.omp-panel.root.split.sidebar.toc"); toc == nil || props(toc)["role"] != "omp.plan.toc" {
		t.Fatalf("plan toc = %#v", toc)
	}
	h.session.HandleInput("\x1b[B\r") // Down -> "Refine plan", Enter -> choose
	outPlan := waitPanelDone(t, donePlan)
	if !outPlan.handled || outPlan.res.Action != "choice" || outPlan.res.Choice != "Refine plan" {
		t.Fatalf("plan outcome = %+v", outPlan)
	}
}

func TestOmpComposerLoopAndVibeBadgesAndTextDialogOSC7501(t *testing.T) {
	// Composer LOOP + VIBE badges.
	for _, tc := range []struct {
		raw      string
		wantKey  string
		wantIcon string
		wantText string
		wantTone string
	}{
		{"LOOP", "loop", "repeat", "Loop", "accent"},
		{"LOOP (paused) · 2/5", "loop", "repeat", "Loop (paused) · 2/5", "warning"},
		{"VIBE", "vibe", "sparkles", "Vibe", "accent"},
	} {
		seg, ok := ompModeFactSeg(tc.raw)
		if !ok || seg.Key != tc.wantKey || string(seg.Icon) != tc.wantIcon || len(seg.Spans) != 1 || seg.Spans[0].T != tc.wantText || seg.Spans[0].S != tc.wantTone {
			t.Fatalf("ompModeFactSeg(%q) = (%+v, %v)", tc.raw, seg, ok)
		}
	}

	// Text dialog emits OSC 7501 blocked:question on open and restores on close.
	h := readyOmpRoles(t)
	h.applyOps(fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}})
	_ = takeOps(h)
	h.out.take()
	done := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{Kind: TextDialogEditor, Title: "Goal objective", PromptStyle: true})
		done <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()
	wantBlocked := "state=blocked:app=pig:kind=question:msg=" + base64.StdEncoding.EncodeToString([]byte("Goal objective"))
	deadline := time.Now().Add(2 * time.Second)
	var openRaw string
	for time.Now().Before(deadline) {
		openRaw += h.out.take()
		if strings.Contains(openRaw, wantBlocked) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(openRaw, wantBlocked) {
		t.Fatalf("expected OSC 7501 blocked status on dialog open, got %q", openRaw)
	}
	h.session.HandleInput("\x1b")
	_ = waitDialogDone(t, done)
	closeRaw := h.out.take()
	if !strings.Contains(closeRaw, "\x1b]7501;state=clear\x1b\\") {
		t.Fatalf("expected OSC 7501 clear on dialog close, got %q", closeRaw)
	}
}
