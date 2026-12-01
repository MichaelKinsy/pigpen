package frontend

import (
	"bytes"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func TestParseAutocompleteAndFloatBoxAboveComposer(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 100,
	})
	if err != nil || sess == nil {
		t.Fatalf("Open failed: sess=%v err=%v", sess, err)
	}
	defer func() { _ = sess.Close() }()

	// Simulate PiG TuiSurface frame when user has typed "/mo" and autocomplete is open.
	frame := fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "header", Index: 0, Node: fe.Lines{Lines: []string{"PIG-HERMES HEADER"}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 0, Node: fe.Lines{Lines: nil}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "/mo", Cursor: 3, Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 2, Node: fe.Lines{Lines: []string{
				"  → model          <provider/model> — Select model (opens selector UI)",
				"    scoped-models  Enable/disable models for Ctrl+P cycling",
				"    import         Import a JSONL session",
			}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 3, Node: fe.Footer{
				Cwd:           "~/work/pigpen",
				GitBranch:     "feat/pig-hermes",
				Model:         "claude-sonnet-5.5",
				ThinkingLevel: "high",
				ContextUsage:  fe.ContextUsage{Tokens: 12000, Percent: 12, ContextWindow: 100000},
			}},
		},
	}
	if err := sess.Apply(frame); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	plain := stripANSI(buf.String())
	// Verify double-bordered FloatBox characters exist
	if !strings.Contains(plain, "╔") || !strings.Contains(plain, "║") || !strings.Contains(plain, "╚") {
		t.Fatalf("expected double-bordered FloatBox for autocomplete, got:\n%s", plain)
	}
	// Verify slash-prefixed command name and description appear inside the FloatBox
	if !strings.Contains(plain, "/model") || !strings.Contains(plain, "Select model") {
		t.Fatalf("expected /model suggestion inside FloatBox, got:\n%s", plain)
	}
	// Verify FloatBox appears ABOVE the StatusRule and ❯ composer!
	boxEnd := strings.Index(plain, "╚")
	statusIdx := strings.Index(plain, "☤ Ready")
	promptIdx := strings.Index(plain, "❯ /mo")
	if boxEnd < 0 || statusIdx < 0 || promptIdx < 0 {
		t.Fatalf("missing expected regions: boxEnd=%d statusIdx=%d promptIdx=%d\n%s", boxEnd, statusIdx, promptIdx, plain)
	}
	if !(boxEnd < statusIdx && statusIdx < promptIdx) {
		t.Fatalf("expected order FloatBox (╚ at %d) < StatusRule (☤ Ready at %d) < Composer (❯ /mo at %d)", boxEnd, statusIdx, promptIdx)
	}
	// Verify StatusRule includes model, context %, and cwd (branch)
	if !strings.Contains(plain, "claude-sonnet-5.5 high") || !strings.Contains(plain, "12%") || !strings.Contains(plain, "~/work/pigpen (feat/pig-hermes)") {
		t.Fatalf("StatusRule missing expected segments:\n%s", plain)
	}
}

func TestSelectorAndSettingsRenderInFloatBox(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 90})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "selector.1", Index: 0, Node: fe.Selector{
				Title:      "Select Model",
				Searchable: true,
				Query:      "claude",
				Selected:   "m1",
				Items: []fe.SelectorItem{
					{ID: "m1", Label: "claude-sonnet-5.5", Detail: "github-copilot", Checked: true},
					{ID: "m2", Label: "claude-opus-5.5", Detail: "github-copilot"},
				},
			}},
		},
	}); err != nil {
		t.Fatalf("Apply selector: %v", err)
	}
	plain := stripANSI(buf.String())
	if !strings.Contains(plain, "╔") || !strings.Contains(plain, "Select Model") || !strings.Contains(plain, "claude-sonnet-5.5") {
		t.Fatalf("expected FloatBox selector, got:\n%s", plain)
	}
}

func TestStockTUIFallbackEnvVar(t *testing.T) {
	sess, err := Frontend().Open(fe.Env{
		Getenv: func(k string) string {
			if k == "PIG_HERMES_STOCK_TUI" {
				return "1"
			}
			return ""
		},
	})
	if err != nil || sess != nil {
		t.Fatalf("expected nil session fallback when PIG_HERMES_STOCK_TUI=1, got sess=%v err=%v", sess, err)
	}
}

func TestTallTranscriptAndResizeViewportSafety(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 20 // small viewport to exercise tall transcript clamping
	s.mu.Unlock()

	// Alt-screen must be entered on Open.
	if !strings.Contains(buf.String(), "\x1b[?1049h") {
		t.Fatalf("expected alt-screen enter sequence \\x1b[?1049h, got %q", buf.String())
	}

	// Insert 45 transcript lines (> 20 rows).
	lines := make([]string, 45)
	for i := range lines {
		lines[i] = "transcript line"
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: lines}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply initial tall frame: %v", err)
	}

	// Simulate terminal width change: must repaint cleanly at new width.
	buf.Reset()
	s.mu.Lock()
	s.cols = 100
	err = s.paintLocked()
	s.mu.Unlock()
	if err != nil {
		t.Fatalf("paintLocked after resize: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[2J\x1b[H") {
		t.Fatalf("expected clean redraw on width change, got %q", buf.String())
	}

	// Open autocomplete FloatBox, then close it: row-level diff repaints cleanly without leaking stale FloatBox rows.
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{Lines: []string{
				"  → model  Select model",
				"    memory Bounded memory",
			}}},
		},
	}); err != nil {
		t.Fatalf("Apply open autocomplete: %v", err)
	}
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{Lines: nil}},
		},
	}); err != nil {
		t.Fatalf("Apply close autocomplete: %v", err)
	}
	if strings.Contains(stripANSI(strings.Join(s.prevLines, "\n")), "╔") {
		t.Fatalf("expected FloatBox border to be cleared after autocomplete closes")
	}
}

func TestMarkdownWrappingFencesAndInlineStyling(t *testing.T) {
	p := defaultPalette()
	md := "# Heading One\n\nHere is a **bold** word, `inline_code`, *italic*, and a long sentence that must wrap cleanly across multiple lines without losing any trailing words.\n\n- bullet one\n- bullet two\n\n```go\nfmt.Println(\"hello\")\n```"
	lines := renderMarkdownNode(fe.MarkdownText{Role: fe.RoleAssistant, Text: md}, 48, p)
	if len(lines) < 9 {
		t.Fatalf("expected wrapped markdown output (>=9 lines), got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	joined := strings.Join(lines, "\n")
	plain := stripANSI(joined)
	if !strings.Contains(plain, "Heading One") || !strings.Contains(plain, "trailing words.") {
		t.Fatalf("wrapped markdown lost content:\n%s", plain)
	}
	if strings.Contains(plain, "**bold**") || strings.Contains(plain, "`inline_code`") {
		t.Fatalf("inline markdown delimiters were not rendered:\n%s", plain)
	}
	if !strings.Contains(plain, "╭─ go ─") || !strings.Contains(plain, `fmt.Println("hello")`) {
		t.Fatalf("fenced code block missing:\n%s", plain)
	}
	if !strings.Contains(plain, "• bullet one") {
		t.Fatalf("bullet list marker missing:\n%s", plain)
	}
}

func TestToolCardRendersColoredUnifiedDiff(t *testing.T) {
	p := defaultPalette()
	tc := fe.ToolCard{
		Name:   "patch",
		Header: "patch main.go",
		Status: fe.ToolDone,
		Diff: &fe.Diff{
			Path: "main.go",
			Text: "@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()\n",
		},
	}
	lines := renderToolCardNode(tc, 80, p)
	joined := strings.Join(lines, "\n")
	plain := stripANSI(joined)
	if !strings.Contains(plain, "diff main.go") || !strings.Contains(plain, "-oldLine()") || !strings.Contains(plain, "+newLine()") {
		t.Fatalf("expected unified diff in tool card, got:\n%s", plain)
	}
	// Green for + and red for - must be present in ANSI output.
	if !strings.Contains(joined, "\x1b[38;2;76;175;80m") || !strings.Contains(joined, "\x1b[38;2;239;83;80m") {
		t.Fatalf("expected truecolor green/red diff styling, got:\n%q", joined)
	}
}

func TestSoftWrappingComposerCursorTracking(t *testing.T) {
	p := defaultPalette()
	longText := "abcdefghijklmnopqrstuvwxyz0123456789"
	// Width 20 => contentW = 17 => wraps into 3 rows; place cursor at index 20 (second row).
	lines := renderComposer(fe.Editor{Text: longText, Cursor: 20, Sendable: true}, 20, p)
	if len(lines) != 3 {
		t.Fatalf("expected 3 wrapped composer rows, got %d: %q", len(lines), lines)
	}
	if !strings.Contains(stripANSI(lines[0]), "❯ ") {
		t.Fatalf("row 0 missing ❯ prompt: %q", stripANSI(lines[0]))
	}
	if !strings.Contains(lines[1], "\x1b[7mu\x1b[27m") {
		t.Fatalf("expected inverse cursor on 'u' (index 20) in row 1, got %q", lines[1])
	}
	// Full text must be preserved without truncation.
	var combined strings.Builder
	for _, l := range lines {
		plain := stripANSI(l)
		combined.WriteString(strings.TrimPrefix(strings.TrimPrefix(plain, " ❯ "), "   "))
	}
	if combined.String() != longText {
		t.Fatalf("wrapped composer lost text: got %q, want %q", combined.String(), longText)
	}
}

func TestHelpHintBoxAndStartupResourcePanel(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 90})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 40
	s.mu.Unlock()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "res", Index: 0, Node: fe.Lines{Lines: []string{
				"[Context]",
				"  AGENTS.md",
				"[Skills]",
				"  commit, code-review",
				"[Extensions]",
				"  builtin:piglet",
			}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "?", Cursor: 1, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	plain := stripANSI(buf.String())
	if !strings.Contains(plain, "╭── ☤ Session Context") || !strings.Contains(plain, "AGENTS.md") {
		t.Fatalf("expected rounded Session Context welcome panel, got:\n%s", plain)
	}
	if !strings.Contains(plain, "╭── ☤ Help") || !strings.Contains(plain, "Quick Help") || !strings.Contains(plain, "/skills") {
		t.Fatalf("expected rounded ? HelpHint box above composer, got:\n%s", plain)
	}
	if strings.LastIndex(plain, "╰") > strings.LastIndex(plain, "❯ ?") {
		t.Fatalf("expected HelpHint box above ❯ ? composer:\n%s", plain)
	}
}

func TestAltScreenFullBgPaintAndClose(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[?1049h") {
		t.Fatalf("expected Open to enter alt-screen (\\x1b[?1049h), got %q", buf.String())
	}

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Theme: &fe.Theme{
			Name: "hermes-default",
			Dark: true,
			Colors: map[string]string{
				"pageBg": "#16141A",
			},
		},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// Every painted row must carry truecolor background \x1b[48;2;22;20;26m (#16141A).
	if !strings.Contains(buf.String(), "\x1b[48;2;22;20;26m") {
		t.Fatalf("expected full-viewport truecolor background paint, got %q", buf.String())
	}

	buf.Reset()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[?1049l") {
		t.Fatalf("expected Close to leave alt-screen (\\x1b[?1049l), got %q", buf.String())
	}
}

func TestScreenSessionAndStructuredTranscript(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 96})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	ss, ok := sess.(fe.ScreenSession)
	if !ok {
		t.Fatalf("session must implement fe.ScreenSession")
	}
	scr, avail := ss.Screen()
	if !avail || scr.Columns != 96 || scr.Rows <= 0 {
		t.Fatalf("unexpected Screen(): %+v avail=%v", scr, avail)
	}
	sess.Suspend()
	if _, availAfterSuspend := ss.Screen(); availAfterSuspend {
		t.Fatalf("expected Screen() to report false while suspended")
	}
	sess.Resume()
	if _, availAfterResume := ss.Screen(); !availAfterResume {
		t.Fatalf("expected Screen() to report true after Resume")
	}

	sts, ok := sess.(fe.StructuredTranscriptSession)
	if !ok {
		t.Fatalf("session must implement fe.StructuredTranscriptSession")
	}
	opts := sts.StructuredTranscript()
	if !opts.Toasts || !opts.AssistantTurns || !opts.FormCards {
		t.Fatalf("expected all StructuredTranscriptOptions true, got %+v", opts)
	}

	// Verify AssistantTurn, Toast (with boot-noise suppression), and FormCard rendering + SubmitForm.
	var submitted *fe.FormSubmit
	s := sess.(*session)
	s.env.SubmitForm = func(sub fe.FormSubmit) { submitted = &sub }

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t-noise", Index: 0, Node: fe.Toast{Level: fe.ToastInfo, Text: "Piglet pig-hermes hid 8 built-in tools"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t-real", Index: 1, Node: fe.Toast{Level: fe.ToastWarning, Text: "Context nearing 85%"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "a-1", Index: 2, Node: fe.AssistantTurn{
				Parts: []fe.AssistantPart{
					{ID: "p1", Markdown: &fe.MarkdownText{Role: fe.RoleAssistant, Text: "Structured **reply**"}},
				},
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "f-1", Index: 3, Node: fe.FormCard{
				FormID: "form-42",
				Title:  "Choose mode",
				Sections: []fe.FormSection{{
					ID: "sec1",
					Fields: []fe.FormField{{
						ID:   "mode",
						Kind: "radio",
						Options: []fe.FormOption{
							{Value: "fast", Label: "Fast"},
							{Value: "deep", Label: "Deep"},
						},
					}},
				}},
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply structured nodes: %v", err)
	}
	plain := stripANSI(buf.String())
	if strings.Contains(plain, "hid 8 built-in tools") {
		t.Fatalf("expected PiG boot noise toast to be suppressed, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Context nearing 85%") {
		t.Fatalf("expected real warning toast to render, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Structured reply") {
		t.Fatalf("expected AssistantTurn markdown to render, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Choose mode") || !strings.Contains(plain, "Fast") {
		t.Fatalf("expected FormCard to render, got:\n%s", plain)
	}
	// Navigate down to "Deep" and press Enter to submit.
	if !sess.HandleInput("\x1b[B") || !sess.HandleInput("\r") {
		t.Fatalf("expected FormCard to handle Down and Enter")
	}
	if submitted == nil || !submitted.Submitted || submitted.FormID != "form-42" || submitted.Values["mode"] != "deep" {
		t.Fatalf("unexpected FormSubmit: %+v", submitted)
	}
}

func TestTranscriptScrollingPgUpPgDnMouseAndAutoReset(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 16
	s.mu.Unlock()

	lines := make([]string, 40)
	for i := range lines {
		lines[i] = "row-" + string(rune('A'+(i%26)))
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: lines}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// PgUp scrolls into history and shows "Jump to latest ↓".
	buf.Reset()
	if !sess.HandleInput("\x1b[5~") {
		t.Fatalf("expected PgUp to be handled")
	}
	if s.scrollOffset <= 0 {
		t.Fatalf("expected positive scrollOffset after PgUp, got %d", s.scrollOffset)
	}
	if !strings.Contains(stripANSI(buf.String()), "Jump to latest ↓") {
		t.Fatalf("expected Jump to latest ↓ indicator when scrolled, got:\n%s", stripANSI(buf.String()))
	}

	// SGR mouse wheel down scrolls back toward bottom.
	prevOff := s.scrollOffset
	if !sess.HandleInput("\x1b[<65;10;10M") {
		t.Fatalf("expected SGR wheel down to be handled")
	}
	if s.scrollOffset >= prevOff {
		t.Fatalf("expected scrollOffset to decrease on wheel down: prev=%d cur=%d", prevOff, s.scrollOffset)
	}

	// PgUp again, then End jumps straight to latest (scrollOffset == 0).
	sess.HandleInput("\x1b[5~")
	if !sess.HandleInput("\x1b[F") || s.scrollOffset != 0 {
		t.Fatalf("expected End to jump to latest (scrollOffset=0), got %d", s.scrollOffset)
	}

	// PgUp again, then a new user prompt auto-resets scrollOffset to 0.
	sess.HandleInput("\x1b[5~")
	if s.scrollOffset == 0 {
		t.Fatalf("expected scrolled state before new prompt")
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u2", Index: 1, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "next question"}},
		},
	}); err != nil {
		t.Fatalf("Apply new user prompt: %v", err)
	}
	if s.scrollOffset != 0 {
		t.Fatalf("expected new user prompt to auto-reset scrollOffset to 0, got %d", s.scrollOffset)
	}
}

func TestCollapsedToolCardPreviewAndExpandHint(t *testing.T) {
	p := defaultPalette()
	tc := fe.ToolCard{
		Name:     "read_file",
		Header:   "read_file main.go",
		Status:   fe.ToolDone,
		Expanded: false,
		Output:   "package main\nfunc main() {}\n",
	}
	plain := stripANSI(strings.Join(renderToolCardNode(tc, 90, p), "\n"))
	if !strings.Contains(plain, "package main") || !strings.Contains(plain, "Ctrl+O to expand") {
		t.Fatalf("expected collapsed tool preview and expand hint, got:\n%s", plain)
	}
}
