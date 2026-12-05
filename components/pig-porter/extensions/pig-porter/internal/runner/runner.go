package runner

import (
	"context"
	"errors"
	"fmt"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/tern"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// RunOptions controls suite filtering, artifact retention, and runtime overrides.
type RunOptions struct {
	// Binary overrides Suite.Binary (and PORTER_BIN).
	Binary string
	// Only filters cases to run (matches case ID, "kind/id", or substring; comma-separated allowed).
	Only []string
	// SkipTern skips all TernSuites (recording them as skipped).
	SkipTern bool
	// SkipPTY skips all PTYSuites (recording them as skipped).
	SkipPTY bool
	// SkipDiff skips all DiffSuites (recording them as skipped).
	SkipDiff bool
	// Keep preserves sandbox directories on disk after the run for debugging.
	Keep bool
	// Jobs controls parallel case concurrency (0 = auto min(NumCPU, 4); 1 = strictly sequential).
	Jobs int
	// WorkRoot optionally overrides the root directory under which per-case sandboxes are created.
	WorkRoot string
	// RepoRoot is used when verifying Suite.AllowlistFile references (defaults to Suite.BaseDir).
	RepoRoot string
	// Strict fails the suite when partial-run flags (--only/--skip-pty/--skip-diff) prevent full portmap verification.
	Strict bool
}

// RunSuite executes all selected DropIn contracts, E2E scenarios, Tern visual suites,
// and optional allowlist reference verification, returning a complete SuiteReport.
func RunSuite(ctx context.Context, suite *spec.Suite, opts RunOptions, deps RunnerDeps) (*SuiteReport, error) {
	if suite == nil {
		return nil, errors.New("runner: suite is nil")
	}

	binary, binErr := resolveBinary(suite, opts)
	if binErr != nil {
		return nil, binErr
	}
	start := time.Now()
	report := &SuiteReport{
		Suite:             suite.Name,
		Agent:             suite.Agent,
		Binary:            binary,
		LeakCheckNotAvail: runtime.GOOS == "windows",
		Cases:             make([]CaseResult, 0, len(suite.DropIn)+len(suite.Scenarios)+len(suite.TernSuites)+len(suite.PTYSuites)+len(suite.DiffSuites)),
	}
	rootDir := opts.WorkRoot
	ownsRoot := false
	if rootDir == "" {
		var err error
		rootDir, err = os.MkdirTemp("", "porter-suite-*")
		if err != nil {
			return nil, fmt.Errorf("create suite work root: %w", err)
		}
		ownsRoot = true
	}
	defer func() {
		if ownsRoot && !opts.Keep {
			_ = os.RemoveAll(rootDir)
		}
	}()

	filters := normalizeFilters(opts.Only)

	// Optional allowlist reference verification.
	if strings.TrimSpace(suite.AllowlistFile) != "" && deps.VerifyAllowlist != nil {
		alStart := time.Now()
		alPath := suite.AllowlistFile
		if !filepath.IsAbs(alPath) && suite.BaseDir != "" {
			alPath = filepath.Join(suite.BaseDir, alPath)
		}
		repoRoot := opts.RepoRoot
		if repoRoot == "" {
			repoRoot = suite.BaseDir
		}
		violations, err := deps.VerifyAllowlist(alPath, repoRoot)
		alCase := CaseResult{
			ID:         "allowlist-refs",
			Kind:       "allowlist",
			Status:     StatusPass,
			DurationMs: time.Since(alStart).Milliseconds(),
		}
		if err != nil {
			alCase.Status = StatusFail
			alCase.Failures = append(alCase.Failures, err.Error())
			report.AllowlistErrors = append(report.AllowlistErrors, err.Error())
		}
		if len(violations) > 0 {
			alCase.Status = StatusFail
			alCase.Failures = append(alCase.Failures, violations...)
			report.AllowlistErrors = append(report.AllowlistErrors, violations...)
		}
		recordCase(report, alCase)
	}

	// Collect all scheduled cases in deterministic report order, then execute them
	// through a bounded worker pool while preserving exact output ordering.
	type scheduledCase struct {
		run func() CaseResult
	}
	var scheduled []scheduledCase

	// 1. Drop-in coexistence contracts.
	for _, c := range suite.DropIn {
		if !matchesFilter("dropin", c.ID, filters) {
			continue
		}
		contract := c
		scheduled = append(scheduled, scheduledCase{
			run: func() CaseResult {
				return runDropInWithBaseDir(ctx, rootDir, opts.Keep, binary, suite, contract, deps)
			},
		})
	}

	// 2. Headless real-binary E2E scenarios.
	for _, sc := range suite.Scenarios {
		if !matchesFilter("e2e", sc.ID, filters) {
			continue
		}
		scenario := sc
		scheduled = append(scheduled, scheduledCase{
			run: func() CaseResult {
				return runScenarioWithBaseDir(ctx, rootDir, opts.Keep, binary, suite, scenario, deps)
			},
		})
	}

	// 3. Interactive Tern visual/DOM scenarios.
	for _, ts := range suite.TernSuites {
		if !matchesFilter("tern", ts.ID, filters) {
			continue
		}
		ternScenario := ts
		if opts.SkipTern {
			scheduled = append(scheduled, scheduledCase{
				run: func() CaseResult {
					return CaseResult{
						ID:          ternScenario.ID,
						Kind:        "tern",
						Description: ternScenario.Description,
						Status:      StatusSkip,
						SkipReason:  "skipped via --skip-tern",
					}
				},
			})
			continue
		}
		scheduled = append(scheduled, scheduledCase{
			run: func() CaseResult {
				return runTernScenario(ctx, rootDir, opts.Keep, binary, suite, ternScenario, deps)
			},
		})
	}

	// 4. Interactive POSIX PTY + VT100 cell-grid scenarios.
	for _, ps := range suite.PTYSuites {
		if !matchesFilter("pty", ps.ID, filters) {
			continue
		}
		ptyScenario := ps
		if opts.SkipPTY {
			scheduled = append(scheduled, scheduledCase{
				run: func() CaseResult {
					return CaseResult{
						ID:          ptyScenario.ID,
						Kind:        "pty",
						Description: ptyScenario.Description,
						Status:      StatusSkip,
						SkipReason:  "skipped via --skip-pty",
					}
				},
			})
			continue
		}
		scheduled = append(scheduled, scheduledCase{
			run: func() CaseResult {
				return runPTYScenario(ctx, rootDir, opts.Keep, binary, suite, ptyScenario, deps)
			},
		})
	}

	// 5. Dual-lane upstream-vs-port differential scenarios.
	for _, ds := range suite.DiffSuites {
		if !matchesFilter("diff", ds.ID, filters) {
			continue
		}
		diffScenario := ds
		if opts.SkipDiff {
			scheduled = append(scheduled, scheduledCase{
				run: func() CaseResult {
					return CaseResult{
						ID:          diffScenario.ID,
						Kind:        "diff",
						Description: diffScenario.Description,
						Status:      StatusSkip,
						SkipReason:  "skipped via --skip-diff",
					}
				},
			})
			continue
		}
		scheduled = append(scheduled, scheduledCase{
			run: func() CaseResult {
				return runDiffScenario(ctx, rootDir, opts.Keep, binary, suite, diffScenario, deps)
			},
		})
	}

	workers := opts.Jobs
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 4 {
			workers = 4
		}
		if workers < 1 {
			workers = 1
		}
	}
	if workers > len(scheduled) {
		workers = len(scheduled)
	}

	results := make([]CaseResult, len(scheduled))
	if workers <= 1 {
		for i, item := range scheduled {
			results[i] = item.run()
		}
	} else {
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for i, item := range scheduled {
			idx := i
			fn := item.run
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[idx] = fn()
			}()
		}
		wg.Wait()
	}

	for _, res := range results {
		recordCase(report, res)
	}

	// Optional allowlist Tracker stale-entry detection against executed suite cases.
	if strings.TrimSpace(suite.AllowlistFile) != "" && deps.CheckAllowlistStale != nil && len(opts.Only) == 0 {
		alPath := suite.AllowlistFile
		if !filepath.IsAbs(alPath) && suite.BaseDir != "" {
			alPath = filepath.Join(suite.BaseDir, alPath)
		}
		executed := make(map[string]string, len(report.Cases))
		for _, c := range report.Cases {
			if c.Kind != "allowlist" && c.Kind != "portmap" && c.Status != StatusSkip {
				executed[c.ID] = c.Kind
				executed[c.Kind+"/"+c.ID] = c.Kind
			}
		}
		staleMsgs, staleErr := deps.CheckAllowlistStale(alPath, executed)
		if staleErr != nil {
			report.AllowlistErrors = append(report.AllowlistErrors, staleErr.Error())
		}
		if len(staleMsgs) > 0 {
			staleCase := CaseResult{
				ID:       "allowlist-stale",
				Kind:     "allowlist",
				Status:   StatusFail,
				Failures: staleMsgs,
			}
			report.AllowlistErrors = append(report.AllowlistErrors, staleMsgs...)
			recordCase(report, staleCase)
		}
	}

	// Optional derived completeness portmap verification.
	if strings.TrimSpace(suite.PortMapFile) != "" && deps.VerifyPortMap != nil {
		pmStart := time.Now()
		pmPath := suite.PortMapFile
		if !filepath.IsAbs(pmPath) && suite.BaseDir != "" {
			pmPath = filepath.Join(suite.BaseDir, pmPath)
		}
		repoRoot := opts.RepoRoot
		if repoRoot == "" {
			repoRoot = suite.BaseDir
		}

		declaredCases := make(map[string]string)
		addDeclared := func(kind, id string) {
			if id == "" {
				return
			}
			declaredCases[id] = kind
			declaredCases[kind+"/"+id] = kind
		}
		for _, c := range suite.DropIn {
			addDeclared("dropin", c.ID)
		}
		for _, c := range suite.Scenarios {
			addDeclared("e2e", c.ID)
		}
		for _, c := range suite.TernSuites {
			addDeclared("tern", c.ID)
		}
		for _, c := range suite.PTYSuites {
			addDeclared("pty", c.ID)
		}
		for _, c := range suite.DiffSuites {
			addDeclared("diff", c.ID)
		}

		partialRun := len(opts.Only) > 0 || opts.SkipPTY || opts.SkipDiff
		var passedCases map[string]string
		if !partialRun {
			passedCases = make(map[string]string)
			for _, c := range report.Cases {
				if c.Status == StatusPass && c.Kind != "allowlist" && c.Kind != "portmap" {
					passedCases[c.ID] = c.Kind
					passedCases[c.Kind+"/"+c.ID] = c.Kind
				}
			}
		} else {
			report.PartialRun = true
		}

		summary, violations, err := deps.VerifyPortMap(pmPath, repoRoot, passedCases, declaredCases)
		if partialRun {
			if summary != "" {
				summary += " (partial run: declared-only)"
			} else {
				summary = "(partial run: declared-only)"
			}
		}
		pmCase := CaseResult{
			ID:          "portmap-completeness",
			Kind:        "portmap",
			Status:      StatusPass,
			DurationMs:  time.Since(pmStart).Milliseconds(),
			DiffSummary: summary,
		}
		if summary != "" {
			report.PortMapSummary = summary
		}
		if partialRun && opts.Strict {
			pmCase.Status = StatusFail
			pmCase.Failures = append(pmCase.Failures, "strict mode: partial run (--only/--skip-pty/--skip-diff) bypassed live portmap proof verification")
		}
		if err != nil {
			pmCase.Status = StatusFail
			pmCase.Failures = append(pmCase.Failures, err.Error())
		}
		if len(violations) > 0 {
			pmCase.Status = StatusFail
			pmCase.Failures = append(pmCase.Failures, violations...)
		}
		recordCase(report, pmCase)
	}

	report.DurationMs = time.Since(start).Milliseconds()
	return report, nil
}

func runTernScenario(ctx context.Context, rootDir string, keep bool, binary string, suite *spec.Suite, ts spec.TernScenario, deps RunnerDeps) CaseResult {
	start := time.Now()
	res := CaseResult{
		ID:          ts.ID,
		Kind:        "tern",
		Description: ts.Description,
		Status:      StatusPass,
	}

	fail := func(msg string) CaseResult {
		res.Status = StatusFail
		res.Failures = append(res.Failures, msg)
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	if deps.NewSandbox == nil || deps.NewMockLLM == nil {
		return fail("runner deps incomplete: NewSandbox and NewMockLLM are required")
	}

	if err := spec.ValidateCaseID("ternSuite", ts.ID); err != nil {
		return fail(err.Error())
	}
	sb, err := deps.NewSandbox(rootDir, "tern-"+ts.ID)
	if err != nil {
		return fail(fmt.Sprintf("create sandbox: %v", err))
	}
	res.SandboxDir = sb.WorkDir()
	defer func() {
		_ = sb.Close()
		if !keep {
			_ = os.RemoveAll(filepath.Dir(sb.WorkDir()))
		}
	}()

	protocol := suite.Protocol
	if protocol == "" {
		protocol = "openai"
	}
	model := suite.Model.Defaults()

	llm, err := deps.NewMockLLM(MockLLMConfig{
		Protocol:        protocol,
		Model:           model,
		Turns:           ts.Turns,
		ChildTurns:      ts.ChildTurns,
		PredictionReply: ts.PredictionReply,
	})
	if err != nil {
		return fail(fmt.Sprintf("start mock LLM: %v", err))
	}
	defer func() { _ = llm.Close() }()

	if err := sb.WriteModelsAndConfig(llm.BaseURL(protocol), protocol, model, true); err != nil {
		return fail(fmt.Sprintf("write models/config: %v", err))
	}
	if len(ts.HomeFiles) > 0 {
		if err := sb.SeedFiles(sb.HomeDir(), expandTemplateMap(ts.HomeFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed homeFiles: %v", err))
		}
	}
	if len(ts.AgentFiles) > 0 {
		if err := sb.SeedFiles(sb.AgentDir(), expandTemplateMap(ts.AgentFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed agentFiles: %v", err))
		}
	}
	if len(ts.WorkspaceFiles) > 0 {
		if err := sb.SeedFiles(sb.WorkDir(), expandTemplateMap(ts.WorkspaceFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed workspaceFiles: %v", err))
		}
	}

	ternRoot := filepath.Join(sb.TmpDir(), "tern-runtime")
	outDir := filepath.Join(ternRoot, "out")
	tspPath := filepath.Join(outDir, "tsp.jsonl")

	drvCfg := tern.DriverConfig{
		TernBin: deps.TernBin,
		RootDir: ternRoot,
		OutDir:  outDir,
		TSPPath: tspPath,
		Theme:   ts.Theme,
		Width:   ts.Width,
		Height:  ts.Height,
		BaseEnv: sb.CleanEnv(nil),
		WaitTurnsFn: func(_ context.Context, target int, timeout time.Duration) error {
			return llm.WaitForTurns(target, timeout)
		},
	}
	newDriver := deps.NewTernDriver
	if newDriver == nil {
		newDriver = tern.NewDriver
	}
	drv, err := newDriver(drvCfg)
	if err != nil {
		if errors.Is(err, tern.ErrTernNotFound) {
			res.Status = StatusSkip
			res.SkipReason = err.Error()
			res.DurationMs = time.Since(start).Milliseconds()
			return res
		}
		return fail(fmt.Sprintf("init tern driver: %v", err))
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if ts.TimeoutSec > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(ts.TimeoutSec)*time.Second)
		defer cancel()
	}

	if err := drv.Start(runCtx); err != nil {
		return fail(fmt.Sprintf("start tern serve: %v", err))
	}
	defer func() { _ = drv.Close() }()

	launchPath, err := writeTernLaunchScript(ternRoot, binary, model, ts.ExtraArgs, ts.Env, tspPath, sb)
	if err != nil {
		return fail(fmt.Sprintf("write launch script: %v", err))
	}

	if err := drv.LaunchScript(runCtx, launchPath, ts.WaitReadyNeedle); err != nil {
		res.NetAttempts = append([]NetAttempt(nil), sb.NetAttempts()...)
		return fail(fmt.Sprintf("launch in tern: %v", err))
	}

	stepRun := drv.ExecuteSteps(runCtx, ts.Steps)
	_ = drv.Close()
	for _, s := range stepRun.Shots {
		res.Shots = append(res.Shots, s.PNGPath)
	}
	res.NetAttempts = append([]NetAttempt(nil), sb.NetAttempts()...)
	if len(res.NetAttempts) > 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("expected 0 external network attempts, observed %d", len(res.NetAttempts)))
	}
	if deps.ReapTagged != nil && sb.RunTag() != "" {
		leaked := deps.ReapTagged(sb.RunTag())
		if len(leaked) > 0 {
			res.LeakedPIDs = append(res.LeakedPIDs, leaked...)
			res.Failures = append(res.Failures, fmt.Sprintf("leaked %d tagged process(es): %v", len(leaked), leaked))
		}
	}
	if !stepRun.Passed {
		res.Failures = append(res.Failures, stepRun.Failures...)
	}
	if len(res.Failures) > 0 {
		res.Status = StatusFail
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res
}

func writeTernLaunchScript(
	ternRoot string,
	binary string,
	model spec.ModelSpec,
	extraArgs []string,
	extraEnv map[string]string,
	tspPath string,
	sb SandboxEnv,
) (string, error) {
	if runtime.GOOS == "windows" {
		return writeTernLaunchScriptWindows(ternRoot, binary, model, extraArgs, extraEnv, tspPath, sb)
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\nset -eu\n")
	merged := make(map[string]string, len(extraEnv)+1)
	for k, v := range extraEnv {
		merged[k] = v
	}
	merged["TERN_TSP_RECORD"] = tspPath
	for _, kv := range sb.CleanEnv(merged) {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isValidShellIdent(k) {
			continue
		}
		// Keep Tern's pane/terminal routing variables from the headless pane if present.
		if strings.HasPrefix(k, "TERN_") && k != "TERN_TSP_RECORD" {
			continue
		}
		fmt.Fprintf(&b, "export %s=%s\n", k, shellSingleQuote(v))
	}
	fmt.Fprintf(&b, "cd %s\n", shellSingleQuote(sb.WorkDir()))
	args := []string{
		binary,
		"--model", fmt.Sprintf("%s/%s", model.Provider, model.ID),
		"--no-session",
		"--approve",
	}
	args = append(args, extraArgs...)
	quotedArgs := make([]string, len(args))
	for i, a := range args {
		quotedArgs[i] = shellSingleQuote(a)
	}
	fmt.Fprintf(&b, "exec %s\n", strings.Join(quotedArgs, " "))

	scriptPath := filepath.Join(ternRoot, "launch.sh")
	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o755); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func writeTernLaunchScriptWindows(
	ternRoot string,
	binary string,
	model spec.ModelSpec,
	extraArgs []string,
	extraEnv map[string]string,
	tspPath string,
	sb SandboxEnv,
) (string, error) {
	var b strings.Builder
	b.WriteString("@echo off\r\n")
	merged := make(map[string]string, len(extraEnv)+1)
	for k, v := range extraEnv {
		merged[k] = v
	}
	merged["TERN_TSP_RECORD"] = tspPath
	for _, kv := range sb.CleanEnv(merged) {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isValidShellIdent(k) {
			continue
		}
		fmt.Fprintf(&b, "set \"%s=%s\"\r\n", k, strings.ReplaceAll(v, "\"", ""))
	}
	fmt.Fprintf(&b, "cd /d \"%s\"\r\n", sb.WorkDir())
	args := []string{
		fmt.Sprintf("\"%s\"", binary),
		"--model", fmt.Sprintf("%s/%s", model.Provider, model.ID),
		"--no-session",
		"--approve",
	}
	for _, a := range extraArgs {
		args = append(args, fmt.Sprintf("\"%s\"", a))
	}
	b.WriteString(strings.Join(args, " ") + "\r\n")

	scriptPath := filepath.Join(ternRoot, "launch.cmd")
	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o755); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func resolveBinary(suite *spec.Suite, opts RunOptions) (string, error) {
	if strings.TrimSpace(opts.Binary) != "" {
		return strings.TrimSpace(opts.Binary), nil
	}
	if env := strings.TrimSpace(os.Getenv("PORTER_BIN")); env != "" {
		return env, nil
	}
	if suite == nil || strings.TrimSpace(suite.Binary) == "" {
		return "", nil
	}
	candidate := strings.TrimSpace(suite.Binary)
	if filepath.IsAbs(candidate) {
		return candidate, nil
	}
	// Relative path containing a path separator resolves from suite.BaseDir (or cwd).
	if strings.ContainsAny(candidate, `/\`) {
		if suite.BaseDir != "" {
			return filepath.Join(suite.BaseDir, candidate), nil
		}
		return candidate, nil
	}
	// Bare executable name: resolve via PATH (or ~/.local/bin/<name> fallback).
	if found, err := exec.LookPath(candidate); err == nil {
		return found, nil
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		localBin := filepath.Join(home, ".local", "bin", candidate)
		if _, err := os.Stat(localBin); err == nil {
			return localBin, nil
		}
	}
	return "", fmt.Errorf("binary %q not found on PATH (pass --bin <path> or set PORTER_BIN)", candidate)
}

func normalizeFilters(only []string) []string {
	var out []string
	for _, raw := range only {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func matchesFilter(kind, id string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	full := kind + "/" + id
	for _, f := range filters {
		if f == id || f == full || f == kind || strings.Contains(id, f) || strings.Contains(full, f) {
			return true
		}
	}
	return false
}

func recordCase(report *SuiteReport, c CaseResult) {
	report.Cases = append(report.Cases, c)
	switch c.Status {
	case StatusPass:
		report.Passed++
	case StatusFail:
		report.Failed++
	case StatusSkip:
		report.Skipped++
	}
	report.NetAttempts = append(report.NetAttempts, c.NetAttempts...)
	report.LeakedPIDs = append(report.LeakedPIDs, c.LeakedPIDs...)
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isValidShellIdent(k string) bool {
	if k == "" {
		return false
	}
	for i := range len(k) {
		c := k[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}
