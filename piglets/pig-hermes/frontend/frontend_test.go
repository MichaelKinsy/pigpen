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

	// Update line 0 (45+ rows above cursor): must emit \x1b[2J\x1b[H viewport redraw rather than clamping CSI 46A.
	buf.Reset()
	lines2 := append([]string(nil), lines...)
	lines2[0] = "changed top line"
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: lines2}},
		},
	}); err != nil {
		t.Fatalf("Apply tall top edit: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[2J\x1b[H") {
		t.Fatalf("expected viewport redraw on off-screen diff, got %q", buf.String())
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

	// Open autocomplete FloatBox, then close it: shrink must use \x1b[J (no extra blank newlines).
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
	if !strings.Contains(buf.String(), "\x1b[J") {
		t.Fatalf("expected \\x1b[J clear-to-end-of-screen when FloatBox closes, got %q", buf.String())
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
	if !strings.Contains(plain, "── go ─") || !strings.Contains(plain, `fmt.Println("hello")`) {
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
