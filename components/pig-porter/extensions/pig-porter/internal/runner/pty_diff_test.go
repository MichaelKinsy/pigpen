package runner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/pty"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/vt100"
)

func TestRunPTYScenario_AdversarialSpatialFailureAndSkip(t *testing.T) {
	if !pty.Supported() {
		t.Skip("POSIX PTY not supported on this OS")
	}

	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			return newFakeSandbox(baseDir, name, nil)
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return &fakeMockLLM{}, nil
		},
		ReapTagged: func(_ string) []int { return nil },
	}

	// Script intentionally renders the FloatBox BELOW the composer prompt (inverted!)
	// so `above` MUST catch the visual layout regression.
	scriptPath := filepath.Join(t.TempDir(), "bad-tui.sh")
	script := `#!/bin/sh
printf '\033[2J\033[H'
printf '\033[38;2;200;100;50m❯ /mo\033[0m\r\n'
printf '╔══════════╗\r\n'
printf '║ /model   ║\r\n'
printf '╚══════════╝\r\n'
sleep 2
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	suite := &spec.Suite{
		Name:   "pty-adversarial",
		Agent:  "test-tui",
		Binary: scriptPath,
		PTYSuites: []spec.PTYScenario{
			{
				ID:   "inverted-floatbox-fails",
				Rows: 12,
				Cols: 40,
				Steps: []spec.PTYStep{
					{
						Name:             "check-above",
						Action:           "wait_settle",
						Ms:               2000,
						SettleQuietMs:    200,
						MinWaitMs:        100,
						WaitFor:          []string{"╚"},
						RequireTrueColor: true,
						Above: []spec.PTYRowOrderCheck{
							{Upper: "╚", Lower: "❯ /mo"},
						},
					},
				},
			},
		},
	}

	rep, err := RunSuite(context.Background(), suite, RunOptions{}, deps)
	if err != nil {
		t.Fatalf("RunSuite: %v", err)
	}
	if rep.OK() || rep.Failed != 1 {
		t.Fatalf("expected spatial order check to FAIL, got %+v", rep)
	}
	if !strings.Contains(strings.Join(rep.Cases[0].Failures, "\n"), "spatial check failed") {
		t.Fatalf("expected 'spatial check failed', got: %v", rep.Cases[0].Failures)
	}

	// Verify --skip-pty skips cleanly.
	skipRep, err := RunSuite(context.Background(), suite, RunOptions{SkipPTY: true}, deps)
	if err != nil {
		t.Fatalf("RunSuite SkipPTY: %v", err)
	}
	if !skipRep.OK() || skipRep.Skipped != 1 {
		t.Fatalf("expected SkipPTY pass with 1 skipped, got %+v", skipRep)
	}
}

func TestRunDiffScenario_SkipMissingAndDetectFileDrift(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test harness")
	}

	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			return newFakeSandbox(baseDir, name, func(sb *fakeSandbox, bin string, _ []string, _ []string) (CommandResult, error) {
				if strings.Contains(bin, "upstream") {
					_ = os.WriteFile(filepath.Join(sb.WorkDir(), "out.txt"), []byte("upstream-v1\n"), 0o644)
				} else {
					_ = os.WriteFile(filepath.Join(sb.WorkDir(), "out.txt"), []byte("port-MISMATCH\n"), 0o644)
				}
				return CommandResult{ExitCode: 0}, nil
			})
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return &fakeMockLLM{
				requests: []RecordedLLMRequest{
					{
						Role:      "parent",
						ToolNames: []string{"read"},
						RawBody:   `{"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object","required":["path"],"properties":{"path":{"type":"string"}}}}}],"messages":[{"role":"user","content":"go"}]}`,
					},
				},
			}, nil
		},
	}

	// 1. SkipIfUpstreamMissing skips cleanly when upstream binary does not exist.
	suiteSkip := &spec.Suite{
		Name:   "diff-skip",
		Agent:  "demo",
		Binary: "/fake/port",
		DiffSuites: []spec.DiffScenario{
			{
				ID:                    "missing-upstream",
				SkipIfUpstreamMissing: true,
				Upstream:              spec.DiffLaneSpec{Binary: "/nonexistent/upstream/bin"},
			},
		},
	}
	repSkip, err := RunSuite(context.Background(), suiteSkip, RunOptions{}, deps)
	if err != nil {
		t.Fatalf("RunSuite diff skip: %v", err)
	}
	if !repSkip.OK() || repSkip.Skipped != 1 {
		t.Fatalf("expected 1 skipped diff case, got %+v", repSkip)
	}

	// 2. Live file content drift between upstream and port MUST fail loudly.
	upBin := filepath.Join(t.TempDir(), "fake-upstream")
	if err := os.WriteFile(upBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	suiteDrift := &spec.Suite{
		Name:   "diff-drift",
		Agent:  "demo",
		Binary: "/fake/port",
		DiffSuites: []spec.DiffScenario{
			{
				ID:             "file-drift",
				Prompt:         "write out.txt",
				CompareSchemas: true,
				Upstream:       spec.DiffLaneSpec{Binary: upBin, Args: []string{"-p"}},
			},
		},
	}
	repDrift, err := RunSuite(context.Background(), suiteDrift, RunOptions{}, deps)
	if err != nil {
		t.Fatalf("RunSuite diff drift: %v", err)
	}
	if repDrift.OK() || repDrift.Failed != 1 {
		t.Fatalf("expected file drift failure, got %+v", repDrift)
	}
	if !strings.Contains(strings.Join(repDrift.Cases[0].Failures, "\n"), "out.txt") {
		t.Fatalf("expected out.txt mismatch in failures, got: %v", repDrift.Cases[0].Failures)
	}
}

func snapshotFromVT100(rows, cols int, raw string) pty.Snapshot {
	s := vt100.New(rows, cols)
	_, _ = s.Write([]byte(raw))
	r, c := s.Cursor()
	return pty.Snapshot{
		Rows:         s.Rows(),
		Cols:         s.Cols(),
		CursorRow:    r,
		CursorCol:    c,
		Lines:        s.Lines(),
		Text:         s.Text(),
		Metrics:      s.Metrics(),
		HasTrueColor: s.HasTrueColorCells(),
		HasColor:     s.HasColorCells(),
		AltScreen:    s.AltScreenActive(),
	}
}

func TestPTYStepInvariant_RequireNoColor(t *testing.T) {
	step := spec.PTYStep{RequireNoColor: true}

	// PASS: bold/underline/reset/default-color SGR only, zero color SGR.
	clean := snapshotFromVT100(6, 40, "\x1b[1mHeader\x1b[0m\r\n\x1b[4m\x1b[39;49mBody\x1b[0m\r\n")
	if fails := evaluatePTYStepChecks("no-color-pass", step, clean); len(fails) != 0 {
		t.Fatalf("expected PASS for non-color SGR, got: %v", fails)
	}

	// FAIL: ANSI 16-color FG, bright BG, 256-color, truecolor, and transient color cleared before snapshot.
	badStreams := []struct {
		name string
		raw  string
	}{
		{name: "ansi-fg-31", raw: "\x1b[31merror\x1b[0m"},
		{name: "ansi-bg-42", raw: "\x1b[42mok\x1b[0m"},
		{name: "bright-fg-93", raw: "\x1b[93mwarn\x1b[0m"},
		{name: "bright-bg-104", raw: "\x1b[104minfo\x1b[0m"},
		{name: "256-fg-38", raw: "\x1b[38;5;208morange\x1b[0m"},
		{name: "256-bg-48", raw: "\x1b[48;5;236mdark\x1b[0m"},
		{name: "truecolor-38", raw: "\x1b[38;2;255;0;128mpink\x1b[0m"},
		{name: "cleared-after-color", raw: "\x1b[31mleaked\x1b[0m\x1b[2J\x1b[Hplain"},
	}
	for _, tc := range badStreams {
		t.Run(tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(6, 40, tc.raw)
			fails := evaluatePTYStepChecks(tc.name, step, snap)
			if len(fails) == 0 {
				t.Fatalf("expected RequireNoColor FAIL for %s (metrics=%+v)", tc.name, snap.Metrics)
			}
		})
	}
}

func TestPTYStepInvariant_RequireBoxSymmetry(t *testing.T) {
	step := spec.PTYStep{RequireBoxSymmetry: true}

	// PASS: balanced rounded and square boxes, plus side-by-side boxes.
	passSnap := snapshotFromVT100(8, 50,
		"╭──────────╮  ┌────────┐\r\n"+
			"│  hello   │  │ world  │\r\n"+
			"╰──────────╯  └────────┘\r\n",
	)
	if fails := evaluatePTYStepChecks("sym-pass", step, passSnap); len(fails) != 0 {
		t.Fatalf("expected PASS for symmetric boxes, got: %v", fails)
	}

	// FAIL: clipped top/bottom right corners for both rounded and square boxes.
	badCases := []struct {
		name string
		raw  string
	}{
		{name: "clipped-rounded-top", raw: "╭───────────────\r\n│ overlay       \r\n╰──────────────╯\r\n"},
		{name: "clipped-rounded-bottom", raw: "╭──────────────╮\r\n│ overlay      │\r\n╰───────────────\r\n"},
		{name: "clipped-square-top", raw: "┌───────────────\r\n│ panel        │\r\n└──────────────┘\r\n"},
		{name: "clipped-square-bottom", raw: "┌──────────────┐\r\n│ panel        │\r\n└───────────────\r\n"},
		{name: "mismatched-corner", raw: "╭──────────────┐\r\n"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(6, 40, tc.raw)
			fails := evaluatePTYStepChecks(tc.name, step, snap)
			if len(fails) == 0 {
				t.Fatalf("expected RequireBoxSymmetry FAIL for %s", tc.name)
			}
		})
	}
}

func TestPTYStepInvariant_ForbidDoubleBox(t *testing.T) {
	step := spec.PTYStep{ForbidDoubleBox: true}

	// PASS: single box, or two separate stacked boxes with a closing row between them, or side-by-side boxes.
	passCases := []struct {
		name string
		raw  string
	}{
		{
			name: "single-box",
			raw: "╭──────────────╮\r\n" +
				"│ diagnostics  │\r\n" +
				"╰──────────────╯\r\n",
		},
		{
			name: "stacked-with-body",
			raw: "╭──────────────╮\r\n" +
				"│ top box      │\r\n" +
				"╰──────────────╯\r\n" +
				"┌──────────────┐\r\n" +
				"│ bottom box   │\r\n" +
				"└──────────────┘\r\n",
		},
		{
			name: "non-overlapping-columns",
			raw: "╭────────╮\r\n" +
				"          ┌────────┐\r\n",
		},
	}
	for _, tc := range passCases {
		t.Run(tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(10, 40, tc.raw)
			if fails := evaluatePTYStepChecks(tc.name, step, snap); len(fails) != 0 {
				t.Fatalf("expected ForbidDoubleBox PASS for %s, got: %v", tc.name, fails)
			}
		})
	}

	// FAIL: consecutive rows with nested ┌─ or ╭─ inside outer horizontal span.
	failCases := []struct {
		name string
		raw  string
	}{
		{
			name: "nested-rounded-in-rounded",
			raw: "╭──────────────────╮\r\n" +
				"│ ╭──────────────╮ │\r\n" +
				"│ │ diagnostics  │ │\r\n" +
				"│ ╰──────────────╯ │\r\n" +
				"╰──────────────────╯\r\n",
		},
		{
			name: "nested-square-in-rounded",
			raw: "╭──────────────────╮\r\n" +
				"│ ┌──────────────┐ │\r\n" +
				"│ │ inner panel  │ │\r\n" +
				"│ └──────────────┘ │\r\n" +
				"╰──────────────────╯\r\n",
		},
		{
			name: "nested-square-in-square",
			raw: "┌──────────────────┐\r\n" +
				"│ ┌──────────────┐ │\r\n" +
				"└──────────────────┘\r\n",
		},
	}
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(10, 40, tc.raw)
			if fails := evaluatePTYStepChecks(tc.name, step, snap); len(fails) == 0 {
				t.Fatalf("expected ForbidDoubleBox FAIL for %s", tc.name)
			}
		})
	}
}

func TestPTYStepInvariant_ForbidStockFooter(t *testing.T) {
	step := spec.PTYStep{ForbidStockFooter: true}

	// PASS: custom framed footer, or stock footer text appearing only above the bottom 4 rows.
	passSnap := snapshotFromVT100(10, 60,
		"0.0%/200k (auto) quoted in top transcript row\r\n"+
			"\r\n\r\n\r\n\r\n\r\n"+
			"╭──────────────────────────────────────────────────────╮\r\n"+
			"│ slate · gpt-5 · ready                                │\r\n"+
			"╰──────────────────────────────────────────────────────╯",
	)
	if fails := evaluatePTYStepChecks("footer-pass", step, passSnap); len(fails) != 0 {
		t.Fatalf("expected ForbidStockFooter PASS, got: %v", fails)
	}

	// FAIL: stock footer leaking into any of the bottom 4 rows.
	failCases := []struct {
		name string
		raw  string
	}{
		{
			name: "auto-signature-last-row",
			raw:  "\x1b[10;1H~/work  0.0%/200k (auto)   gpt-5",
		},
		{
			name: "pct-signature-bottom-4",
			raw:  "\x1b[7;1Hcontext 12.5%/200k tokens",
		},
	}
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(10, 60, tc.raw)
			if fails := evaluatePTYStepChecks(tc.name, step, snap); len(fails) == 0 {
				t.Fatalf("expected ForbidStockFooter FAIL for %s\nscreen:\n%s", tc.name, snap.Text)
			}
		})
	}
}

func TestPTYStepInvariant_RequireComposerVisible(t *testing.T) {
	step := spec.PTYStep{RequireComposerVisible: true}

	// PASS: each supported composer indicator in the bottom half of the grid.
	passIndicators := []struct {
		name string
		line string
	}{
		{name: "chevron", line: "❯ "},
		{name: "gt", line: "> "},
		{name: "ask-anything", line: "Ask anything..."},
		{name: "type-a-message", line: "Type a message"},
		{name: "rounded-frame", line: "╭──────────────────╮"},
		{name: "square-frame", line: "┌──────────────────┐"},
	}
	for _, tc := range passIndicators {
		t.Run("pass-"+tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(10, 40, "\x1b[8;1H"+tc.line)
			if fails := evaluatePTYStepChecks(tc.name, step, snap); len(fails) != 0 {
				t.Fatalf("expected RequireComposerVisible PASS for %s, got: %v", tc.name, fails)
			}
		})
	}

	// FAIL: blank bottom half or prompt only in top half.
	failCases := []struct {
		name string
		raw  string
	}{
		{name: "completely-blank", raw: ""},
		{name: "prompt-only-in-top-half", raw: "\x1b[2;1H❯ old prompt\x1b[8;1Hstatus bar only"},
		{name: "narrow-no-composer", raw: "\x1b[1;1HHermes\x1b[4;1Hready"},
	}
	for _, tc := range failCases {
		t.Run("fail-"+tc.name, func(t *testing.T) {
			snap := snapshotFromVT100(10, 40, tc.raw)
			if fails := evaluatePTYStepChecks(tc.name, step, snap); len(fails) == 0 {
				t.Fatalf("expected RequireComposerVisible FAIL for %s", tc.name)
			}
		})
	}
}
