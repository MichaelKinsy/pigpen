package frontend

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func TestStockTUIOptOut(t *testing.T) {
	f := Frontend()
	s, err := f.Open(fe.Env{
		Out:     &syncBuffer{},
		Columns: 100,
		Getenv: func(key string) string {
			if key == "PIG_OPENCODE_STOCK_TUI" {
				return "1"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s != nil {
		t.Fatalf("expected nil session when PIG_OPENCODE_STOCK_TUI=1")
	}
}

func TestSplashLogoAndBuildPromptBox(t *testing.T) {
	out := &syncBuffer{}
	s, err := Frontend().Open(fe.Env{
		Out:     out,
		Columns: 100,
		Getenv:  func(string) string { return "" },
	})
	if err != nil || s == nil {
		t.Fatalf("Open failed: s=%v err=%v", s, err)
	}
	defer func() { _ = s.Close() }()

	err = s.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{
				Cwd:       "~/proj",
				GitBranch: "main",
				Model:     "claude-sonnet-4",
				Provider:  "anthropic",
			}},
		},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	raw := out.String()
	plain := stripANSI(raw)

	// Verify 4-row `open code` block logo glyphs appear.
	if !strings.Contains(plain, "█▀▀█") || !strings.Contains(plain, "▀▀▀▀") {
		t.Fatalf("expected open code block logo in splash output, got:\n%s", plain)
	}
	// Verify Build prompt box, left bar, bottom lip, and footer.
	if !strings.Contains(plain, "[Build]") {
		t.Fatalf("expected [Build] badge in prompt box, got:\n%s", plain)
	}
	if !strings.Contains(plain, "┃") || !strings.Contains(plain, "╹") {
		t.Fatalf("expected ┃ bar and ╹ lip in prompt box, got:\n%s", plain)
	}
	if !strings.Contains(plain, "~/proj:main") || !strings.Contains(plain, appDisplayVersion) {
		t.Fatalf("expected home footer with cwd:branch and version, got:\n%s", plain)
	}
	// Default Build accent is secondary (#5c9cf5 -> 92;156;245).
	if !strings.Contains(raw, "\x1b[38;2;92;156;245m") {
		t.Fatalf("expected Build secondary accent #5c9cf5 in ANSI output")
	}
}

func TestPlanModeSwitchesAccentColor(t *testing.T) {
	out := &syncBuffer{}
	s, err := Frontend().Open(fe.Env{
		Out:     out,
		Columns: 100,
		Getenv:  func(string) string { return "" },
	})
	if err != nil || s == nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = s.Close() }()

	err = s.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "plan this", Cursor: 4, Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{
				Model:             "claude-sonnet-4",
				ExtensionStatuses: []string{"opencode:agent=Plan"},
			}},
		},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	raw := out.String()
	plain := stripANSI(raw)
	if !strings.Contains(plain, "[Plan]") {
		t.Fatalf("expected [Plan] badge, got:\n%s", plain)
	}
	// Plan accent is #9d7cd8 -> 157;124;216.
	if !strings.Contains(raw, "\x1b[38;2;157;124;216m") {
		t.Fatalf("expected Plan accent color #9d7cd8 (157;124;216) in ANSI output")
	}
}

func TestTranscriptAndToolCards(t *testing.T) {
	out := &syncBuffer{}
	s, err := Frontend().Open(fe.Env{
		Out:     out,
		Columns: 100,
		Getenv:  func(string) string { return "" },
	})
	if err != nil || s == nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = s.Close() }()

	err = s.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 0, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "Fix bug"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t1", Index: 1, Node: fe.ToolCard{Name: "read", Arguments: map[string]any{"filePath": "main.go"}, Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t2", Index: 2, Node: fe.ToolCard{Name: "glob", Arguments: map[string]any{"pattern": "*.go"}, Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t3", Index: 3, Node: fe.ToolCard{Name: "grep", Arguments: map[string]any{"pattern": "TODO"}, Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t4", Index: 4, Node: fe.ToolCard{Name: "bash", Arguments: map[string]any{"command": "go test ./..."}, Output: "ok", Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t5", Index: 5, Node: fe.ToolCard{Name: "edit", Arguments: map[string]any{"filePath": "main.go"}, Diff: &fe.Diff{Path: "main.go", Text: "-old\n+new"}, Status: fe.ToolDone}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "a1", Index: 6, Node: fe.MarkdownText{Role: fe.RoleAssistant, Text: "Fixed it."}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{Model: "claude-sonnet-4"}},
		},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	plain := stripANSI(out.String())
	for _, want := range []string{
		"→ Read main.go",
		`✱ Glob "*.go"`,
		`✱ Grep "TODO"`,
		"$ go test ./...",
		"← Edit main.go",
		"▣ Build",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in transcript output, got:\n%s", want, plain)
		}
	}
}

func TestWideVsNarrowSidebar(t *testing.T) {
	// Wide terminal (cols=130) renders right sidebar with Context/Todo/Modified Files.
	wideOut := &syncBuffer{}
	ws, err := Frontend().Open(fe.Env{
		Out:     wideOut,
		Columns: 130,
		Getenv:  func(string) string { return "" },
	})
	if err != nil || ws == nil {
		t.Fatalf("Open wide failed: %v", err)
	}
	defer func() { _ = ws.Close() }()

	// Force cols=130 on session in case host TTY returned a different width.
	ws.(*session).cols = 130
	ws.(*session).rows = 40

	frame := fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 0, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "Hello"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{
				SessionName:  "Refactor Auth",
				Model:        "claude-sonnet-4",
				ContextUsage: fe.ContextUsage{Tokens: 4200, Percent: 12},
				UsageTotals:  fe.UsageTotals{Cost: 0.15},
				ExtensionStatuses: []string{
					"opencode:todos=[✓] Wire frontend|[•] Write tests",
					"opencode:modified=render.go +120/-10",
					"opencode:mcp=2 connected",
				},
			}},
		},
	}
	if err := ws.Apply(frame); err != nil {
		t.Fatalf("Apply wide failed: %v", err)
	}
	widePlain := stripANSI(wideOut.String())
	for _, want := range []string{"Refactor Auth", "Context", "4.2k tokens", "Todo", "Modified Files", "render.go +120/-10"} {
		if !strings.Contains(widePlain, want) {
			t.Fatalf("wide terminal missing sidebar content %q:\n%s", want, widePlain)
		}
	}

	// Narrow terminal (cols=80) omits sidebar.
	narrowOut := &syncBuffer{}
	ns, err := Frontend().Open(fe.Env{
		Out:     narrowOut,
		Columns: 80,
		Getenv:  func(string) string { return "" },
	})
	if err != nil || ns == nil {
		t.Fatalf("Open narrow failed: %v", err)
	}
	defer func() { _ = ns.Close() }()

	ns.(*session).cols = 80
	ns.(*session).rows = 40
	if err := ns.Apply(frame); err != nil {
		t.Fatalf("Apply narrow failed: %v", err)
	}
	narrowPlain := stripANSI(narrowOut.String())
	if strings.Contains(narrowPlain, "Modified Files") {
		t.Fatalf("narrow terminal should omit sidebar, got:\n%s", narrowPlain)
	}
}

func TestLifecycleSuspendResumeCloseRaceSafe(t *testing.T) {
	out := &syncBuffer{}
	s, err := Frontend().Open(fe.Env{
		Out:     out,
		Columns: 100,
		Getenv:  func(string) string { return "" },
	})
	if err != nil || s == nil {
		t.Fatalf("Open failed: %v", err)
	}

	if s.HandleInput("a") {
		t.Fatalf("HandleInput should return false")
	}
	s.InputReady()
	if m, d := s.Columns(); m != 0 || d != 0 {
		t.Fatalf("expected (0,0) from Columns(), got (%d,%d)", m, d)
	}

	// Start working spinner, suspend, resume, and close cleanly.
	_ = s.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "working", Index: 0, Node: fe.Working{Kind: fe.WorkingAgent, Message: "Thinking", Interval: 80 * time.Millisecond}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Sendable: true}},
		},
	})
	time.Sleep(100 * time.Millisecond)
	s.Suspend()
	s.Resume()
	if err := s.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	// Idempotent second Close.
	if err := s.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}
