package frontend

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestSlateFrontendSplitSidebarAndTranscriptGrouping(t *testing.T) {
	var buf bytes.Buffer
	f := Frontend()
	tmpAgent := t.TempDir()
	sess, err := f.Open(fe.Env{
		Out:     &buf,
		Columns: 120,
		Getenv: func(k string) string {
			if k == "PIG_CODING_AGENT_DIR" {
				return tmpAgent
			}
			return ""
		},
	})
	if err != nil || sess == nil {
		t.Fatalf("Open failed: sess=%v err=%v", sess, err)
	}
	defer func() { _ = sess.Close() }()

	// Force viewport rows >= 30 so sidebar renders deterministically regardless of test PTY.
	s := sess.(*session)
	s.mu.Lock()
	s.cols = 120
	s.rows = 36
	s.prefs.Focused = false
	s.prefs.OwnsSidebar = true
	s.mu.Unlock()

	mainCols, dockCols := sess.Columns()
	if mainCols >= 120 || mainCols != dockCols {
		t.Fatalf("expected split columns < 120, got main=%d dock=%d", mainCols, dockCols)
	}

	err = sess.Apply(fe.Frame{
		Theme: &fe.Theme{Name: "tokyo-night", Dark: true, Colors: map[string]string{"accent": "#7aa2f7"}},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 0, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "inspect repo"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t1", Index: 1, Node: fe.ToolCard{Name: "read", Header: "read main.go", Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t2", Index: 2, Node: fe.ToolCard{Name: "grep", Header: "grep foo", Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "th1", Index: 3, Node: fe.Thinking{Hidden: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "hello slate", Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{
				Cwd: "~/demo", GitBranch: "main", Model: "claude-sonnet-4", ThinkingLevel: "high",
				ContextUsage: fe.ContextUsage{Percent: 42, Tokens: 42000, ContextWindow: 100000},
				UsageTotals:  fe.UsageTotals{Input: 1000, Output: 500, CacheRead: 800, Cost: 0.12},
			}},
		},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	plain := tui.StripTerminalSequences(buf.String())
	for _, want := range []string{"2 tool calls", "CONTEXT", "42%", "42.0k / 100.0k", "CACHE", "demo", "hello slate", "$0.120"} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered frame missing %q:\n%s", want, plain)
		}
	}

	// Opening a capturing overlay must composite on screen and preserve live sidebar telemetry.
	buf.Reset()
	err = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Remove, Region: fe.RegionDock, ID: "footer"},
			{Kind: fe.Insert, Region: fe.RegionOverlay, ID: "overlay.1", Index: 0, Node: fe.Overlay{
				Lines:  []string{"┌─ Theme · Mocha ─┐", "│ › Lavender      │", "└─────────────────┘"},
				Width:  19,
				Anchor: "center",
			}},
		},
	})
	if err != nil {
		t.Fatalf("Apply overlay failed: %v", err)
	}
	fullOverlay := tui.StripTerminalSequences(strings.Join(s.buildFrameLinesLocked(), "\n"))
	for _, want := range []string{"Theme · Mocha", "Lavender", "claude-sonnet-4", "42%"} {
		if !strings.Contains(fullOverlay, want) {
			t.Errorf("overlay frame missing %q:\n%s", want, fullOverlay)
		}
	}
	// Autocomplete dock.below rows must render right below the composer.
	buf.Reset()
	err = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Remove, Region: fe.RegionOverlay, ID: "overlay.1"},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{
				Lines: []string{"  → /slate   Open Slate settings", "    /theme   Choose a theme"},
			}},
		},
	})
	if err != nil {
		t.Fatalf("Apply dock.below failed: %v", err)
	}
	acFull := tui.StripTerminalSequences(strings.Join(s.buildFrameLinesLocked(), "\n"))
	if !strings.Contains(acFull, "/slate") || !strings.Contains(acFull, "/theme") {
		t.Errorf("autocomplete hints missing from frame:\n%s", acFull)
	}
}

func TestSlateFrontendStockFallbackEnv(t *testing.T) {
	sess, err := Frontend().Open(fe.Env{
		Getenv: func(k string) string {
			if k == "PIG_SLATE_STOCK_TUI" {
				return "1"
			}
			return ""
		},
	})
	if err != nil || sess != nil {
		t.Fatalf("expected nil session fallback under PIG_SLATE_STOCK_TUI=1, got sess=%v err=%v", sess, err)
	}
}

func TestSlateFrontendAllProgressStylesAndConfigPath(t *testing.T) {
	for _, style := range []string{"waves", "dna-helix", "snake", "cylon-scanner"} {
		f := waveProgress(style, 3, 20)
		if strings.TrimSpace(f) == "" {
			t.Errorf("waveProgress(%q) returned empty", style)
		}
	}
	if got := waveProgress("cylon-scanner", 0, 12); got != "[==        ]" {
		t.Errorf("cylon-scanner frame 0 = %q, want [==        ]", got)
	}
	if got := waveProgress("dna-helix", 0, 7); tui.VisibleWidth(got) != 7 {
		t.Errorf("dna-helix width = %d, want 7 (%q)", tui.VisibleWidth(got), got)
	}
	if got := waveProgress("snake", 0, 20); !strings.Contains(got, "@") || !strings.Contains(got, ">") {
		t.Errorf("snake frame 0 = %q, missing @>", got)
	}

	tmpDir := t.TempDir()
	t.Setenv("PIG_EXT_HOST_INFO", fmt.Sprintf(`{"agentDir":%q}`, tmpDir))
	s := &session{}
	got, err := s.resolveConfigPath()
	if err != nil || got != filepath.Join(tmpDir, "pi-slate.json") {
		t.Errorf("resolveConfigPath = (%q, %v), want (%q, nil)", got, err, filepath.Join(tmpDir, "pi-slate.json"))
	}
}

func TestSlateFrontendAltScreenFullBgAndContracts(t *testing.T) {
	var buf bytes.Buffer
	tmpAgent := t.TempDir()
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 100,
		Getenv: func(k string) string {
			if k == "PIG_CODING_AGENT_DIR" {
				return tmpAgent
			}
			return ""
		},
	})
	if err != nil || sess == nil {
		t.Fatalf("Open failed: sess=%v err=%v", sess, err)
	}

	// Must NOT mutate process-global env.
	if os.Getenv("PIG_SLATE_NATIVE_FRONTEND") != "" {
		t.Fatalf("Open must not set PIG_SLATE_NATIVE_FRONTEND env var")
	}

	// Must enter alt-screen on Open.
	if !strings.Contains(buf.String(), "\x1b[?1049h") {
		t.Fatalf("expected alt-screen enter sequence on Open")
	}

	// ScreenSession and StructuredTranscriptSession contracts.
	scrSess, ok := sess.(fe.ScreenSession)
	if !ok {
		t.Fatalf("session does not implement fe.ScreenSession")
	}
	scr, ok := scrSess.Screen()
	if !ok || scr.Columns <= 0 || scr.Rows <= 0 {
		t.Fatalf("Screen() = (%+v, %v), want positive dims and true", scr, ok)
	}
	stSess, ok := sess.(fe.StructuredTranscriptSession)
	if !ok {
		t.Fatalf("session does not implement fe.StructuredTranscriptSession")
	}
	opts := stSess.StructuredTranscript()
	if !opts.Toasts || !opts.AssistantTurns || opts.FormCards {
		t.Fatalf("StructuredTranscript() = %+v, want Toasts=true, AssistantTurns=true, FormCards=false", opts)
	}

	s := sess.(*session)
	s.mu.Lock()
	s.cols = 90
	s.rows = 20
	s.mu.Unlock()

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Theme: &fe.Theme{Name: "tokyo-night", Dark: true, Colors: map[string]string{"pageBg": "#1a1b26", "accent": "#7aa2f7"}},
		Ops: []fe.Op{
			// Startup banner & noise toast should be suppressed.
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "ctx", Index: 0, Node: fe.Lines{Lines: []string{"[Context]", "AGENTS.md"}}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "noise", Index: 1, Node: fe.Toast{Level: fe.ToastInfo, Text: "Piglet pig-slate hid 3 tools from the registry"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 2, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "hi"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "ed", Index: 0, Node: fe.Editor{Text: ""}},
		},
	}); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	raw := buf.String()
	// Background RGB for #1a1b26 = 26;27;38 must be painted across the viewport.
	if !strings.Contains(raw, "\x1b[48;2;26;27;38m") {
		t.Fatalf("expected full-viewport bg RGB paint sequence in output")
	}
	plain := tui.StripTerminalSequences(raw)
	if strings.Contains(plain, "[Context]") || strings.Contains(plain, "hid 3 tools") {
		t.Fatalf("expected PiG startup noise to be suppressed, got:\n%s", plain)
	}

	// Suspend must leave alt-screen and report Screen() == false; Resume re-enters.
	buf.Reset()
	sess.Suspend()
	if !strings.Contains(buf.String(), "\x1b[?1049l") {
		t.Fatalf("expected alt-screen leave sequence on Suspend")
	}
	if _, ok := scrSess.Screen(); ok {
		t.Fatalf("expected Screen() false while suspended")
	}
	buf.Reset()
	sess.Resume()
	if !strings.Contains(buf.String(), "\x1b[?1049h") {
		t.Fatalf("expected alt-screen re-enter sequence on Resume")
	}

	// Close must leave alt-screen.
	buf.Reset()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[?1049l") {
		t.Fatalf("expected alt-screen leave sequence on Close")
	}
}

func TestSlateFrontendTranscriptScrollingAndJumpIndicator(t *testing.T) {
	var buf bytes.Buffer
	tmpAgent := t.TempDir()
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 80,
		Getenv: func(k string) string {
			if k == "PIG_CODING_AGENT_DIR" {
				return tmpAgent
			}
			return ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	s := sess.(*session)
	s.mu.Lock()
	s.cols = 80
	s.rows = 16
	s.prefs.Focused = true
	s.mu.Unlock()

	var ops []fe.Op
	for i := range 30 {
		ops = append(ops, fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     fmt.Sprintf("m%d", i),
			Index:  i,
			Node:   fe.MarkdownText{Role: fe.RoleUser, Text: fmt.Sprintf("message-%02d", i)},
		})
	}
	ops = append(ops, fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "ed", Index: 0, Node: fe.Editor{Text: ""}})
	if err := sess.Apply(fe.Frame{Ops: ops}); err != nil {
		t.Fatal(err)
	}
	if s.maxScroll <= 0 {
		t.Fatalf("expected positive maxScroll for 30 messages in 16-row viewport, got %d", s.maxScroll)
	}

	// PgUp scrolls into history and shows "Jump to latest ↓".
	if !sess.HandleInput("\x1b[5~") {
		t.Fatalf("expected PgUp to be handled")
	}
	if s.scrollOffset <= 0 {
		t.Fatalf("expected scrollOffset > 0 after PgUp, got %d", s.scrollOffset)
	}
	scrolledFrame := tui.StripTerminalSequences(strings.Join(s.buildFrameLinesLocked(), "\n"))
	if !strings.Contains(scrolledFrame, "Jump to latest ↓") {
		t.Fatalf("expected Jump to latest indicator when scrolled up:\n%s", scrolledFrame)
	}

	// SGR mouse wheel up/down.
	prevOff := s.scrollOffset
	if !sess.HandleInput("\x1b[<64;10;10M") {
		t.Fatalf("expected SGR wheel up to be handled")
	}
	if s.scrollOffset < prevOff {
		t.Fatalf("expected wheel up to increase or clamp scrollOffset")
	}
	if !sess.HandleInput("\x1b[<65;10;10M") {
		t.Fatalf("expected SGR wheel down to be handled")
	}

	// End jumps back to bottom when editor is empty.
	if !sess.HandleInput("\x1b[F") {
		t.Fatalf("expected End to jump to bottom when scrolled up")
	}
	if s.scrollOffset != 0 {
		t.Fatalf("expected scrollOffset == 0 after End, got %d", s.scrollOffset)
	}

	// Scroll up again, then insert a new user message -> must auto-reset scrollOffset to 0.
	_ = sess.HandleInput("\x1b[5~")
	if s.scrollOffset == 0 {
		t.Fatalf("expected scrollOffset > 0 before new user message")
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{{Kind: fe.Insert, Region: fe.RegionMain, ID: "m30", Index: 30, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "fresh prompt"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if s.scrollOffset != 0 {
		t.Fatalf("expected scrollOffset auto-reset to 0 on new user message, got %d", s.scrollOffset)
	}
}

func TestSlateFrontendMarkdownCodeBlocksDiffsAndToolGroupToggle(t *testing.T) {
	var buf bytes.Buffer
	tmpAgent := t.TempDir()
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 90,
		Getenv: func(k string) string {
			if k == "PIG_CODING_AGENT_DIR" {
				return tmpAgent
			}
			return ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	s := sess.(*session)
	s.mu.Lock()
	s.cols = 90
	s.rows = 40
	s.prefs.Focused = true
	s.mu.Unlock()

	md := strings.Join([]string{
		"## Architecture",
		"Use **bold**, *italic*, `inlineCode`, and [docs](https://example.com).",
		"- bullet item",
		"> [!TIP]",
		"> Keep it clean",
		"```go",
		"func hello() string {",
		`    return "world"`,
		"}",
		"```",
	}, "\n")

	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "at1", Index: 0, Node: fe.AssistantTurn{
				Parts: []fe.AssistantPart{
					{ID: "p1", Markdown: &fe.MarkdownText{Role: fe.RoleAssistant, Text: md}},
				},
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "tc1", Index: 1, Node: fe.ToolCard{
				Name:   "edit",
				Header: "edit app.go",
				Status: fe.ToolDone,
				Diff: &fe.Diff{
					Path: "app.go",
					Text: "@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()",
				},
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "g1", Index: 2, Node: fe.ToolCard{
				Name: "read", Header: "read a.go", Status: fe.ToolDone, Output: "alpha output line",
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "g2", Index: 3, Node: fe.ToolCard{
				Name: "read", Header: "read b.go", Status: fe.ToolDone, Output: "beta output line",
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "toast1", Index: 4, Node: fe.Toast{
				Level: fe.ToastWarning, Text: "Heads up toast",
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "form1", Index: 5, Node: fe.FormCard{
				FormID: "f1",
				Title:  "Pick mode",
				Sections: []fe.FormSection{{
					ID: "s1",
					Fields: []fe.FormField{{
						ID: "mode", Kind: "radio", Label: "Mode",
						Options: []fe.FormOption{{Value: "fast", Label: "Fast"}},
					}},
				}},
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "ed", Index: 0, Node: fe.Editor{Text: ""}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	frameStr := strings.Join(s.buildFrameLinesLocked(), "\n")
	plain := tui.StripTerminalSequences(frameStr)
	for _, want := range []string{
		"Architecture", "bold", "italic", "inlineCode", "docs (https://example.com)",
		"• bullet item", "Tip", "Keep it clean", "go", "func hello() string {",
		"app.go", "-oldLine()", "+newLine()",
		"Heads up toast", "Pick mode", "Fast",
		"▸ 2 tool calls",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("frame missing %q:\n%s", want, plain)
		}
	}
	// Diff add/del colors must be present in ANSI output.
	if !strings.Contains(frameStr, fgHex(s.pal.diffAdd)) || !strings.Contains(frameStr, fgHex(s.pal.diffDel)) {
		t.Errorf("expected diff add/del ANSI colors in ToolCard.Diff output")
	}
	// Collapsed tool group should not show tool output yet.
	if strings.Contains(plain, "alpha output line") {
		t.Errorf("expected collapsed tool group to hide output initially")
	}

	// Ctrl+E toggles tool groups expanded -> reveals output.
	if !sess.HandleInput("\x05") {
		t.Fatalf("expected Ctrl+E to toggle tool groups when editor empty")
	}
	expandedPlain := tui.StripTerminalSequences(strings.Join(s.buildFrameLinesLocked(), "\n"))
	if !strings.Contains(expandedPlain, "▾ 2 tool calls") || !strings.Contains(expandedPlain, "alpha output line") {
		t.Fatalf("expected Ctrl+E to expand grouped tool output:\n%s", expandedPlain)
	}
}

func TestSlateFrontendSoftWrappedComposer(t *testing.T) {
	var buf bytes.Buffer
	tmpAgent := t.TempDir()
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 40,
		Getenv: func(k string) string {
			if k == "PIG_CODING_AGENT_DIR" {
				return tmpAgent
			}
			return ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	s := sess.(*session)
	s.mu.Lock()
	s.cols = 40
	s.rows = 20
	s.prefs.Focused = true
	s.mu.Unlock()

	longPrompt := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZtailEND"
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "ed", Index: 0, Node: fe.Editor{
				Text:   longPrompt,
				Cursor: len(longPrompt),
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	lines := s.renderEditorLocked(fe.Editor{Text: longPrompt, Cursor: len(longPrompt)}, 40)
	joined := tui.StripTerminalSequences(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "tailEND") {
		t.Fatalf("expected soft-wrapped composer to preserve tail text without truncating:\n%s", joined)
	}
	// Top + >= 2 wrapped content rows + bottom -> >= 4 rows, and every row fits width 40.
	if len(lines) < 4 {
		t.Fatalf("expected wrapped composer rows >= 4, got %d", len(lines))
	}
	for i, ln := range lines {
		if w := tui.VisibleWidth(ln); w > 40 {
			t.Errorf("composer row %d width %d exceeds 40: %q", i, w, tui.StripTerminalSequences(ln))
		}
	}
}

func TestSlateFrontendReloadPrefsMtimeCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PIG_EXT_HOST_INFO", fmt.Sprintf(`{"agentDir":%q}`, dir))
	cfgPath := filepath.Join(dir, "pi-slate.json")
	if err := os.WriteFile(cfgPath, []byte(`{"focused":true,"progress":"snake"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &session{}
	s.reloadPrefs()
	if s.prefReads != 1 || !s.prefs.Focused || s.prefs.Progress != "snake" {
		t.Fatalf("first load mismatch: reads=%d prefs=%+v", s.prefReads, s.prefs)
	}
	// Repeated calls without file modification must hit the mtime/size cache.
	for range 20 {
		s.reloadPrefs()
	}
	if s.prefReads != 1 {
		t.Fatalf("expected cached reloadPrefs to stay at 1 read, got %d", s.prefReads)
	}
	// Updating the file (new size + future mtime) must invalidate the cache.
	if err := os.WriteFile(cfgPath, []byte(`{"focused":false,"progress":"dna-helix"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)
	s.reloadPrefs()
	if s.prefReads != 2 || s.prefs.Focused || s.prefs.Progress != "dna-helix" {
		t.Fatalf("reloaded prefs mismatch: reads=%d prefs=%+v", s.prefReads, s.prefs)
	}
}

func TestSlateFrontendSanitizesTabsAndEscapesAcrossAllSurfaces(t *testing.T) {
	var buf bytes.Buffer
	t.Setenv("PIG_EXT_HOST_INFO", fmt.Sprintf(`{"agentDir":%q}`, t.TempDir()))
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 60,
		Getenv:  func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	s := sess.(*session)
	s.mu.Lock()
	s.cols = 60
	s.rows = 30
	s.prefs.Focused = true
	s.mu.Unlock()

	err = sess.Apply(fe.Frame{
		Theme: &fe.Theme{Name: "tokyo-night", Dark: true, Colors: map[string]string{"pageBg": "#1a1b26", "accent": "#7aa2f7"}},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t1", Index: 0, Node: fe.ToolCard{
				Name: "bash", Header: "bash", Status: fe.ToolDone, Expanded: true,
				Output: "\tindented\t\x1b[31mINJECTED\x1b[0m\r\n",
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t2", Index: 1, Node: fe.ToolCard{
				Name: "edit", Header: "edit a.go", Status: fe.ToolDone,
				Diff: &fe.Diff{Path: "a.go", Text: "+\treturn\t\x1b[2Jbad\r\n"},
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 2, Node: fe.MarkdownText{
				Role: fe.RoleAssistant,
				Text: "```go\n\tfunc f() { _ = \"\x1b[31mred\" }\n```",
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "ed", Index: 0, Node: fe.Editor{
				Text: "hello\t\x1bworld", Cursor: 5,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	lines := s.buildFrameLinesLocked()
	s.mu.Unlock()

	for i, ln := range lines {
		if strings.ContainsRune(ln, '\t') {
			t.Fatalf("row %d contains raw tab byte: %q", i, ln)
		}
		if w := tui.VisibleWidth(ln); w > 60 {
			t.Fatalf("row %d width = %d > 60: %q", i, w, tui.StripTerminalSequences(ln))
		}
	}
	joined := tui.StripTerminalSequences(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "\\x1b") {
		t.Fatalf("expected escaped \\x1b control byte in rendered frame:\n%s", joined)
	}
}
