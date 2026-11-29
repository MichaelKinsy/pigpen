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
