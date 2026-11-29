package frontend

import (
	"bytes"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestSlateFrontendSplitSidebarAndTranscriptGrouping(t *testing.T) {
	var buf bytes.Buffer
	f := Frontend()
	sess, err := f.Open(fe.Env{
		Out:     &buf,
		Columns: 120,
		Getenv:  func(string) string { return "" },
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

	s := &session{
		env: fe.Env{
			Getenv: func(k string) string {
				if k == "PIG_CODING_AGENT_DIR" {
					return "/tmp/agent-dir"
				}
				return ""
			},
		},
	}
	if got := s.resolveConfigPath(); got != "/tmp/agent-dir/pi-slate.json" {
		t.Errorf("resolveConfigPath = %q, want /tmp/agent-dir/pi-slate.json", got)
	}
}
