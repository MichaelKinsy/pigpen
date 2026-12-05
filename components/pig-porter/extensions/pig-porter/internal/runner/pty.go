package runner

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/pty"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

var (
	stockFooterAutoRe = regexp.MustCompile(`0\.0%/[0-9.]+\s*\(auto\)`)
	stockFooterPctRe  = regexp.MustCompile(`\b\d+\.\d+%/\d`)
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

	extraEnv := make(map[string]string, len(ps.Env)+2)
	for k, v := range ps.Env {
		extraEnv[k] = expandTemplateString(v, sb)
	}
	env := sanitizePTYEnv(sb.CleanEnv(extraEnv), ps.Env)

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

	// Reap any lingering tagged child processes immediately (zero fixed sleep on clean exits).
	if deps.ReapTagged != nil {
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
	if step.RequireNoColor && (snap.HasColor || snap.HasTrueColor || snap.Metrics.TrueColorHits > 0 || snap.Metrics.ColorSGRHits > 0) {
		failures = append(failures, fmt.Sprintf("%s: expected no color SGR under NO_COLOR (hasColor=%v hasTrueColor=%v metrics=%+v)",
			label, snap.HasColor, snap.HasTrueColor, snap.Metrics))
	}
	if step.RequireBoxSymmetry {
		failures = append(failures, checkBoxSymmetry(label, snap.Lines)...)
	}
	if step.ForbidDoubleBox {
		failures = append(failures, checkForbidDoubleBox(label, snap.Lines)...)
	}
	if step.ForbidStockFooter {
		failures = append(failures, checkForbidStockFooter(label, snap.Lines)...)
	}
	if step.RequireComposerVisible {
		failures = append(failures, checkComposerVisible(label, snap.Lines)...)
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

// checkBoxSymmetry scans every non-empty row on the VT100 grid and asserts that
// any box-top opener (╭ or ┌) or box-bottom opener (╰ or └) has its matching
// closing corner (╮/┐ or ╯/┘) strictly to its right on the same row.
func checkBoxSymmetry(label string, lines []string) []string {
	var failures []string
	for r, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		runes := []rune(line)
		for i, ch := range runes {
			var want rune
			switch ch {
			case '╭':
				want = '╮'
			case '┌':
				want = '┐'
			case '╰':
				want = '╯'
			case '└':
				want = '┘'
			default:
				continue
			}
			matched := false
			for j := i + 1; j < len(runes); j++ {
				if runes[j] == want {
					matched = true
					break
				}
			}
			if !matched {
				failures = append(failures, fmt.Sprintf("%s: box symmetry violation on row %d: opener %q at col %d missing closing %q (row=%q)",
					label, r, string(ch), i, string(want), line))
			}
		}
	}
	return failures
}

type boxTopSpan struct {
	start int
	end   int
}

func findBoxTopSpans(line string) []boxTopSpan {
	runes := []rune(line)
	var spans []boxTopSpan
	for i := 0; i+1 < len(runes); i++ {
		var closer rune
		switch runes[i] {
		case '╭':
			closer = '╮'
		case '┌':
			closer = '┐'
		default:
			continue
		}
		if runes[i+1] != '─' {
			continue
		}
		end := len(runes) - 1
		for j := i + 2; j < len(runes); j++ {
			if runes[j] == closer {
				end = j
				break
			}
		}
		spans = append(spans, boxTopSpan{start: i, end: end})
	}
	return spans
}

// checkForbidDoubleBox scans consecutive grid rows r and r+1 and fails if both
// contain a nested box-top border (┌─ or ╭─ inside the horizontal span of the outer box).
func checkForbidDoubleBox(label string, lines []string) []string {
	var failures []string
	for r := 0; r+1 < len(lines); r++ {
		outerSpans := findBoxTopSpans(lines[r])
		if len(outerSpans) == 0 {
			continue
		}
		innerSpans := findBoxTopSpans(lines[r+1])
		if len(innerSpans) == 0 {
			continue
		}
		reported := false
		for _, outer := range outerSpans {
			for _, inner := range innerSpans {
				if inner.start >= outer.start && inner.start < outer.end && inner.end <= outer.end {
					failures = append(failures, fmt.Sprintf("%s: double-box detected on rows %d-%d: outer span [%d,%d] wraps inner span [%d,%d] (row %d=%q, row %d=%q)",
						label, r, r+1, outer.start, outer.end, inner.start, inner.end, r, lines[r], r+1, lines[r+1]))
					reported = true
					break
				}
			}
			if reported {
				break
			}
		}
	}
	return failures
}

// checkForbidStockFooter fails if any of the bottom 4 rows of the grid matches
// PiG's stock unframed footer signature.
func checkForbidStockFooter(label string, lines []string) []string {
	start := max(len(lines)-4, 0)
	for r := start; r < len(lines); r++ {
		line := lines[r]
		if stockFooterAutoRe.MatchString(line) || stockFooterPctRe.MatchString(line) {
			return []string{fmt.Sprintf("%s: forbidden stock footer signature detected on row %d: %q", label, r, line)}
		}
	}
	return nil
}

var composerIndicators = []string{
	"❯",
	"›",
	">",
	"Ask anything",
	"Type a message",
	"╭─",
	"┌─",
}

// checkComposerVisible fails if the bottom half of the grid has no visible
// prompt/composer indicator.
func checkComposerVisible(label string, lines []string) []string {
	if len(lines) == 0 {
		return []string{fmt.Sprintf("%s: composer not visible: empty VT100 grid", label)}
	}
	start := len(lines) / 2
	for r := start; r < len(lines); r++ {
		line := lines[r]
		for _, ind := range composerIndicators {
			if strings.Contains(line, ind) {
				return nil
			}
		}
	}
	return []string{fmt.Sprintf("%s: composer not visible in bottom half of grid (rows %d..%d)", label, start, len(lines)-1)}
}

// sanitizePTYEnv prepares the child PTY environment so non-color caller shells
// (e.g. CI or piped runners setting NO_COLOR=1 / TERM=dumb) do not cause false
// SGR/truecolor failures:
//   - Strips NO_COLOR unless explicitEnv explicitly sets "NO_COLOR".
//   - Defaults TERM=xterm-256color when missing, empty, or "dumb" (unless explicitEnv sets "TERM").
//   - Defaults COLORTERM=truecolor when missing or empty (unless explicitEnv sets "COLORTERM").
func sanitizePTYEnv(env []string, explicitEnv map[string]string) []string {
	_, explicitNoColor := explicitEnv["NO_COLOR"]
	_, explicitTerm := explicitEnv["TERM"]
	_, explicitColorTerm := explicitEnv["COLORTERM"]

	out := make([]string, 0, len(env)+2)
	hasTerm := false
	hasColorTerm := false
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		if k == "NO_COLOR" && !explicitNoColor {
			continue
		}
		if k == "TERM" {
			hasTerm = true
			if !explicitTerm && (strings.TrimSpace(v) == "" || strings.EqualFold(strings.TrimSpace(v), "dumb")) {
				out = append(out, "TERM=xterm-256color")
				continue
			}
		}
		if k == "COLORTERM" {
			hasColorTerm = true
			if !explicitColorTerm && strings.TrimSpace(v) == "" {
				out = append(out, "COLORTERM=truecolor")
				continue
			}
		}
		out = append(out, kv)
	}
	if !hasTerm && !explicitTerm {
		out = append(out, "TERM=xterm-256color")
	}
	if !hasColorTerm && !explicitColorTerm {
		out = append(out, "COLORTERM=truecolor")
	}
	return out
}
