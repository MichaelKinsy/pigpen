package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/pty"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

func runPTYScenario(
	ctx context.Context,
	rootDir string,
	keep bool,
	binary string,
	suite *spec.Suite,
	ps spec.PTYScenario,
	deps RunnerDeps,
) CaseResult {
	start := time.Now()
	res := CaseResult{
		ID:          ps.ID,
		Kind:        "pty",
		Description: ps.Description,
		Status:      StatusPass,
	}

	fail := func(msg string) CaseResult {
		res.Status = StatusFail
		res.Failures = append(res.Failures, msg)
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	if !pty.Supported() {
		res.Status = StatusSkip
		res.SkipReason = "interactive POSIX PTY not supported on this OS"
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	if deps.NewSandbox == nil || deps.NewMockLLM == nil {
		return fail("runner deps incomplete: NewSandbox and NewMockLLM are required")
	}

	sb, err := deps.NewSandbox(rootDir, "pty-"+ps.ID)
	if err != nil {
		return fail(fmt.Sprintf("create sandbox: %v", err))
	}
	res.SandboxDir = sb.WorkDir()
	defer func() {
		_ = sb.Close()
		if !keep && rootDir == "" {
			_ = os.RemoveAll(sb.WorkDir())
		}
	}()

	protocol := "openai"
	model := spec.ModelSpec{}.Defaults()
	if suite != nil {
		if suite.Protocol != "" {
			protocol = suite.Protocol
		}
		model = suite.Model.Defaults()
	}

	llm, err := deps.NewMockLLM(MockLLMConfig{
		Protocol:   protocol,
		Model:      model,
		Turns:      ps.Turns,
		ChildTurns: ps.ChildTurns,
	})
	if err != nil {
		return fail(fmt.Sprintf("start mock LLM: %v", err))
	}
	defer func() { _ = llm.Close() }()

	if err := sb.WriteModelsAndConfig(llm.BaseURL(protocol), protocol, model, true); err != nil {
		return fail(fmt.Sprintf("write models/config: %v", err))
	}
	if len(ps.HomeFiles) > 0 {
		if err := sb.SeedFiles(sb.HomeDir(), expandTemplateMap(ps.HomeFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed homeFiles: %v", err))
		}
	}
	if len(ps.AgentFiles) > 0 {
		if err := sb.SeedFiles(sb.AgentDir(), expandTemplateMap(ps.AgentFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed agentFiles: %v", err))
		}
	}
	if len(ps.WorkspaceFiles) > 0 {
		if err := sb.SeedFiles(sb.WorkDir(), expandTemplateMap(ps.WorkspaceFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed workspaceFiles: %v", err))
		}
	}

	rows := ps.Rows
	if rows <= 0 {
		rows = 36
	}
	cols := ps.Cols
	if cols <= 0 {
		cols = 120
	}

	extraEnv := map[string]string{
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
	}
	for k, v := range ps.Env {
		extraEnv[k] = expandTemplateString(v, sb)
	}
	env := sb.CleanEnv(extraEnv)

	args := buildInteractivePTYArgs(model, ps.ExtraArgs)

	timeout := 45 * time.Second
	if ps.TimeoutSec > 0 {
		timeout = time.Duration(ps.TimeoutSec) * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sess, err := pty.Start(runCtx, pty.StartConfig{
		Binary:  binary,
		Args:    args,
		WorkDir: sb.WorkDir(),
		Env:     env,
		Rows:    rows,
		Cols:    cols,
	})
	if err != nil {
		return fail(fmt.Sprintf("start PTY session: %v", err))
	}

	var exitCode int
	var exitedCleanly bool

	for i, step := range ps.Steps {
		stepLabel := step.Name
		if stepLabel == "" {
			stepLabel = fmt.Sprintf("step-%d(%s)", i+1, step.Action)
		}

		switch step.Action {
		case "wait_settle":
			maxWait := time.Duration(step.Ms) * time.Millisecond
			if maxWait <= 0 {
				maxWait = 4 * time.Second
			}
			quiet := time.Duration(step.SettleQuietMs) * time.Millisecond
			if quiet <= 0 {
				quiet = 400 * time.Millisecond
			}
			minWait := time.Duration(step.MinWaitMs) * time.Millisecond
			waitFor := step.WaitFor
			if len(waitFor) == 0 && step.Text != "" {
				waitFor = []string{step.Text}
			}
			snap := sess.WaitUntilSettled(maxWait, quiet, minWait, waitFor)
			res.Failures = append(res.Failures, evaluatePTYStepChecks(stepLabel, step, snap)...)

		case "type":
			if err := sess.Write([]byte(step.Text)); err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: type %q: %v", stepLabel, step.Text, err))
			}

		case "key":
			kb, err := pty.KeyBytes(step.Text)
			if err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: %v", stepLabel, err))
				break
			}
			rep := step.Repeat
			if rep <= 0 {
				rep = 1
			}
			for r := 0; r < rep; r++ {
				if err := sess.Write(kb); err != nil {
					res.Failures = append(res.Failures, fmt.Sprintf("%s: key %q: %v", stepLabel, step.Text, err))
					break
				}
				if rep > 1 {
					time.Sleep(25 * time.Millisecond)
				}
			}

		case "sleep":
			d := time.Duration(step.Ms) * time.Millisecond
			if d <= 0 {
				d = 150 * time.Millisecond
			}
			select {
			case <-time.After(d):
			case <-runCtx.Done():
				res.Failures = append(res.Failures, fmt.Sprintf("%s: context cancelled during sleep", stepLabel))
			}

		case "resize":
			if err := sess.Resize(step.Rows, step.Cols); err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: resize %dx%d: %v", stepLabel, step.Rows, step.Cols, err))
			}

		case "assert_grid":
			snap := sess.Snapshot()
			res.Failures = append(res.Failures, evaluatePTYStepChecks(stepLabel, step, snap)...)

		case "wait_exit":
			waitD := time.Duration(step.Ms) * time.Millisecond
			if waitD <= 0 {
				waitD = 4 * time.Second
			}
			code, ok := sess.WaitExit(waitD)
			if !ok {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: process did not exit within %s", stepLabel, waitD))
			} else {
				exitCode = code
				exitedCleanly = true
			}

		default:
			res.Failures = append(res.Failures, fmt.Sprintf("%s: unknown PTY action %q", stepLabel, step.Action))
		}
	}

	_ = sess.Close()
	if !exitedCleanly {
		snap := sess.Snapshot()
		exitCode = snap.ExitCode
	}
	res.ExitCode = exitCode

	if ps.ExpectExitCode != nil {
		if !exitedCleanly {
			res.Failures = append(res.Failures, fmt.Sprintf("expected clean exit code %d, but process did not exit during steps", *ps.ExpectExitCode))
		} else if exitCode != *ps.ExpectExitCode {
			res.Failures = append(res.Failures, fmt.Sprintf("exit code %d, want %d", exitCode, *ps.ExpectExitCode))
		}
	}

	// Brief grace window for short-lived children, then reap any lingering tagged processes.
	if deps.ReapTagged != nil {
		time.Sleep(250 * time.Millisecond)
		res.LeakedPIDs = deps.ReapTagged(sb.RunTag())
	}
	requireZeroLeaks := true
	if ps.RequireZeroLeaks != nil {
		requireZeroLeaks = *ps.RequireZeroLeaks
	}
	if requireZeroLeaks && len(res.LeakedPIDs) > 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("expected 0 leaked PIDs, observed %v", res.LeakedPIDs))
	}

	res.NetAttempts = append([]NetAttempt(nil), sb.NetAttempts()...)
	requireZeroNet := true
	if ps.RequireZeroNet != nil {
		requireZeroNet = *ps.RequireZeroNet
	}
	if requireZeroNet && len(res.NetAttempts) > 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("expected 0 external network attempts, observed %d (%+v)", len(res.NetAttempts), res.NetAttempts))
	}

	if len(res.Failures) > 0 {
		res.Status = StatusFail
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res
}

func buildInteractivePTYArgs(model spec.ModelSpec, extraArgs []string) []string {
	args := []string{
		"--provider", model.Provider,
		"--model", model.ID,
		"--no-session",
		"--no-extensions",
	}
	args = append(args, extraArgs...)
	return args
}

func evaluatePTYStepChecks(label string, step spec.PTYStep, snap pty.Snapshot) []string {
	var failures []string

	if step.RequireAlive && snap.Exited {
		failures = append(failures, fmt.Sprintf("%s: process exited unexpectedly (rc=%d)", label, snap.ExitCode))
	}
	if step.RequireTrueColor && !snap.HasTrueColor && snap.Metrics.TrueColorHits == 0 {
		failures = append(failures, fmt.Sprintf("%s: expected 24-bit truecolor SGR on VT100 grid (metrics=%+v)", label, snap.Metrics))
	}
	if step.MinSGRCount > 0 && snap.Metrics.SGRCount < step.MinSGRCount {
		failures = append(failures, fmt.Sprintf("%s: SGRCount=%d < minSGRCount=%d", label, snap.Metrics.SGRCount, step.MinSGRCount))
	}

	hay := snap.Text
	if step.CaseInsensitive {
		hay = strings.ToLower(hay)
	}
	for _, needle := range step.Contains {
		n := needle
		if step.CaseInsensitive {
			n = strings.ToLower(n)
		}
		if !strings.Contains(hay, n) {
			failures = append(failures, fmt.Sprintf("%s: VT100 grid missing %q (screen tail=%q)", label, needle, truncateText(snap.Text, 260)))
		}
	}
	if len(step.ContainsAny) > 0 {
		matched := false
		for _, needle := range step.ContainsAny {
			n := needle
			if step.CaseInsensitive {
				n = strings.ToLower(n)
			}
			if strings.Contains(hay, n) {
				matched = true
				break
			}
		}
		if !matched {
			failures = append(failures, fmt.Sprintf("%s: VT100 grid missing any of %v (screen tail=%q)", label, step.ContainsAny, truncateText(snap.Text, 260)))
		}
	}
	for _, forbid := range step.NotContains {
		n := forbid
		if step.CaseInsensitive {
			n = strings.ToLower(n)
		}
		if n != "" && strings.Contains(hay, n) {
			failures = append(failures, fmt.Sprintf("%s: VT100 grid contains forbidden %q", label, forbid))
		}
	}
	for _, ord := range step.Above {
		ci := ord.CaseInsensitive || step.CaseInsensitive
		upRow := snap.FindRow(ord.Upper, ci)
		var loRow int
		if ord.UseLastLower {
			loRow = snap.FindLastRow(ord.Lower, ci)
		} else {
			loRow = snap.FindRow(ord.Lower, ci)
		}
		if upRow < 0 {
			failures = append(failures, fmt.Sprintf("%s: spatial check above: %q not found on VT100 grid", label, ord.Upper))
			continue
		}
		if loRow < 0 {
			failures = append(failures, fmt.Sprintf("%s: spatial check above: %q not found on VT100 grid", label, ord.Lower))
			continue
		}
		if !(upRow < loRow) {
			failures = append(failures, fmt.Sprintf("%s: spatial check failed: %q rendered on row %d, expected strictly above %q on row %d",
				label, ord.Upper, upRow, ord.Lower, loRow))
		}
	}

	return failures
}
