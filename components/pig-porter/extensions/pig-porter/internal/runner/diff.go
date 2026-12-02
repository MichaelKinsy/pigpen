package runner

import (
	"context"
	"fmt"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/diff"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func runDiffScenario(
	ctx context.Context,
	rootDir string,
	keep bool,
	binary string,
	suite *spec.Suite,
	ds spec.DiffScenario,
	deps RunnerDeps,
) CaseResult {
	start := time.Now()
	res := CaseResult{
		ID:          ds.ID,
		Kind:        "diff",
		Description: ds.Description,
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

	upstreamBin := ds.Upstream.Binary
	if strings.TrimSpace(upstreamBin) == "" && suite != nil && suite.UpstreamRef != nil {
		upstreamBin = suite.UpstreamRef.BinaryPath
	}
	if strings.TrimSpace(upstreamBin) == "" {
		return fail("diff scenario requires upstream.binary (or suite.upstreamRef.binaryPath)")
	}
	if !filepath.IsAbs(upstreamBin) && !strings.ContainsAny(upstreamBin, `/\`) {
		if found, lookErr := exec.LookPath(upstreamBin); lookErr == nil {
			upstreamBin = found
		} else if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			localBin := filepath.Join(home, ".local", "bin", upstreamBin)
			if _, sErr := os.Stat(localBin); sErr == nil {
				upstreamBin = localBin
			}
		}
	}
	if _, err := os.Stat(upstreamBin); err != nil {
		if ds.SkipIfUpstreamMissing {
			res.Status = StatusSkip
			res.SkipReason = fmt.Sprintf("upstream binary not found at %s", upstreamBin)
			res.DurationMs = time.Since(start).Milliseconds()
			return res
		}
		return fail(fmt.Sprintf("upstream binary not found at %s: %v", upstreamBin, err))
	}

	protocol := ds.Protocol
	if protocol == "" && suite != nil {
		protocol = suite.Protocol
	}
	if protocol == "" {
		protocol = "openai"
	}
	model := spec.ModelSpec{}.Defaults()
	if suite != nil {
		model = suite.Model.Defaults()
	}

	timeout := 60 * time.Second
	if ds.TimeoutSec > 0 {
		timeout = time.Duration(ds.TimeoutSec) * time.Second
	}

	// Execute upstream and port lanes concurrently in isolated sandboxes with independent loopback LLMs.
	var (
		upCap       diff.LaneCapture
		upErr       error
		portCap     diff.LaneCapture
		portNet     []NetAttempt
		portLeaks   []int
		portWorkDir string
		portErr     error
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		upCap, upErr = runUpstreamDiffLane(ctx, rootDir, keep, upstreamBin, protocol, model, ds, timeout, deps)
	}()
	go func() {
		defer wg.Done()
		portCap, portNet, portLeaks, portWorkDir, portErr = runPortDiffLane(ctx, rootDir, keep, binary, protocol, model, ds, timeout, deps)
	}()
	wg.Wait()

	res.SandboxDir = portWorkDir
	res.NetAttempts = portNet
	res.LeakedPIDs = portLeaks
	if upErr != nil {
		return fail(fmt.Sprintf("upstream lane error: %v", upErr))
	}
	if portErr != nil {
		return fail(fmt.Sprintf("port lane error: %v", portErr))
	}
	res.ExitCode = portCap.ExitCode
	cmp := diff.Compare(upCap, portCap, diff.CompareOptions{
		ToolAliases:                ds.ToolAliases,
		RequiredSharedTools:        ds.RequiredSharedTools,
		IgnoreUpstreamOnlyTools:    ds.IgnoreUpstreamOnlyTools,
		IgnorePortOnlyTools:        ds.IgnorePortOnlyTools,
		CompareSchemas:             ds.CompareSchemas,
		IgnoreSchemaTools:          ds.IgnoreSchemaTools,
		CompareFiles:               ds.CompareFiles,
		IgnoreFilePaths:            ds.IgnoreFilePaths,
		RequireSameTurnCount:       ds.RequireSameTurnCount,
		RequirePortZeroNet:         ds.RequirePortZeroNet,
		PortToolResultContains:     ds.PortToolResultContains,
		UpstreamToolResultContains: ds.UpstreamToolResultContains,
	})
	res.DiffSummary = fmt.Sprintf("shared=%d missing=%d extra=%d schemaDrifts=%d turns=%d/%d net=%d/%d",
		len(cmp.SharedTools), len(cmp.MissingInPort), len(cmp.ExtraInPort), len(cmp.SchemaDrifts),
		cmp.PortTurns, cmp.UpstreamTurns, cmp.PortNet, cmp.UpstreamNet)

	res.Failures = append(res.Failures, cmp.Failures...)
	if len(portLeaks) > 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("port leaked PIDs: %v", portLeaks))
	}
	if len(res.Failures) > 0 {
		res.Status = StatusFail
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res
}

func runUpstreamDiffLane(
	ctx context.Context,
	rootDir string,
	keep bool,
	upstreamBin string,
	protocol string,
	model spec.ModelSpec,
	ds spec.DiffScenario,
	timeout time.Duration,
	deps RunnerDeps,
) (diff.LaneCapture, error) {
	sb, err := deps.NewSandbox(rootDir, "diff-up-"+ds.ID)
	if err != nil {
		return diff.LaneCapture{}, err
	}
	defer func() {
		_ = sb.Close()
		if !keep && rootDir == "" {
			_ = os.RemoveAll(sb.WorkDir())
		}
	}()

	llm, err := deps.NewMockLLM(MockLLMConfig{
		Protocol:   protocol,
		Model:      model,
		Turns:      ds.Turns,
		ChildTurns: ds.ChildTurns,
	})
	if err != nil {
		return diff.LaneCapture{}, err
	}
	defer func() { _ = llm.Close() }()

	llmURL := llm.BaseURL(protocol)
	expand := func(s string) string {
		s = expandTemplateString(s, sb)
		s = strings.ReplaceAll(s, "{{LLM_URL}}", llmURL)
		s = strings.ReplaceAll(s, "{{PROMPT}}", ds.Prompt)
		s = strings.ReplaceAll(s, "{{MODEL_ID}}", model.ID)
		s = strings.ReplaceAll(s, "{{API_KEY}}", model.MockHeader)
		return s
	}

	if len(ds.WorkspaceFiles) > 0 {
		ws := make(map[string]string, len(ds.WorkspaceFiles))
		for k, v := range ds.WorkspaceFiles {
			ws[expand(k)] = expand(v)
		}
		if err := sb.SeedFiles(sb.WorkDir(), ws); err != nil {
			return diff.LaneCapture{}, fmt.Errorf("seed workspaceFiles: %w", err)
		}
	}
	if len(ds.Upstream.WorkspaceFiles) > 0 {
		ws := make(map[string]string, len(ds.Upstream.WorkspaceFiles))
		for k, v := range ds.Upstream.WorkspaceFiles {
			ws[expand(k)] = expand(v)
		}
		if err := sb.SeedFiles(sb.WorkDir(), ws); err != nil {
			return diff.LaneCapture{}, fmt.Errorf("seed upstream.workspaceFiles: %w", err)
		}
	}
	if len(ds.Upstream.HomeFiles) > 0 {
		hf := make(map[string]string, len(ds.Upstream.HomeFiles))
		for k, v := range ds.Upstream.HomeFiles {
			hf[expand(k)] = expand(v)
		}
		if err := sb.SeedFiles(sb.HomeDir(), hf); err != nil {
			return diff.LaneCapture{}, fmt.Errorf("seed upstream.homeFiles: %w", err)
		}
	}

	args := make([]string, len(ds.Upstream.Args))
	for i, a := range ds.Upstream.Args {
		args[i] = expand(a)
	}
	extraEnv := make(map[string]string, len(ds.Upstream.Env))
	for k, v := range ds.Upstream.Env {
		extraEnv[k] = expand(v)
	}
	env := sb.CleanEnv(extraEnv)

	cmdRes, runErr := sb.RunCmd(ctx, upstreamBin, args, env, timeout)
	if runErr != nil {
		return diff.LaneCapture{}, runErr
	}
	if cmdRes.TimedOut {
		return diff.LaneCapture{}, fmt.Errorf("upstream command timed out after %s", timeout)
	}

	reqs := llm.Snapshot()
	rawBodies := make([]string, len(reqs))
	for i, r := range reqs {
		rawBodies[i] = r.RawBody
	}
	tools, sysText, toolResults := diff.ExtractFromRawBodies(rawBodies)
	files, err := snapshotWorkspaceFiles(sb.WorkDir())
	if err != nil {
		return diff.LaneCapture{}, err
	}

	return diff.LaneCapture{
		Label:       filepath.Base(upstreamBin),
		ExitCode:    cmdRes.ExitCode,
		Turns:       len(reqs),
		Tools:       tools,
		ToolResults: toolResults,
		SystemText:  sysText,
		Files:       files,
		NetAttempts: len(sb.NetAttempts()),
		Stdout:      cmdRes.Stdout,
		Stderr:      cmdRes.Stderr,
	}, nil
}

func runPortDiffLane(
	ctx context.Context,
	rootDir string,
	keep bool,
	binary string,
	protocol string,
	model spec.ModelSpec,
	ds spec.DiffScenario,
	timeout time.Duration,
	deps RunnerDeps,
) (diff.LaneCapture, []NetAttempt, []int, string, error) {
	sb, err := deps.NewSandbox(rootDir, "diff-port-"+ds.ID)
	if err != nil {
		return diff.LaneCapture{}, nil, nil, "", err
	}
	workDir := sb.WorkDir()
	defer func() {
		_ = sb.Close()
		if !keep && rootDir == "" {
			_ = os.RemoveAll(sb.WorkDir())
		}
	}()

	llm, err := deps.NewMockLLM(MockLLMConfig{
		Protocol:   protocol,
		Model:      model,
		Turns:      ds.Turns,
		ChildTurns: ds.ChildTurns,
	})
	if err != nil {
		return diff.LaneCapture{}, nil, nil, workDir, err
	}
	defer func() { _ = llm.Close() }()

	if err := sb.WriteModelsAndConfig(llm.BaseURL(protocol), protocol, model, true); err != nil {
		return diff.LaneCapture{}, nil, nil, workDir, err
	}
	if len(ds.WorkspaceFiles) > 0 {
		if err := sb.SeedFiles(sb.WorkDir(), expandTemplateMap(ds.WorkspaceFiles, sb)); err != nil {
			return diff.LaneCapture{}, nil, nil, workDir, err
		}
	}
	if len(ds.Port.HomeFiles) > 0 {
		if err := sb.SeedFiles(sb.HomeDir(), expandTemplateMap(ds.Port.HomeFiles, sb)); err != nil {
			return diff.LaneCapture{}, nil, nil, workDir, err
		}
	}

	args := buildPrintArgs(model, ds.Port.ExtraArgs, ds.Prompt)
	extraEnv := make(map[string]string, len(ds.Port.Env))
	for k, v := range ds.Port.Env {
		extraEnv[k] = expandTemplateString(v, sb)
	}
	env := sb.CleanEnv(extraEnv)

	cmdRes, runErr := sb.RunCmd(ctx, binary, args, env, timeout)
	if runErr != nil {
		return diff.LaneCapture{}, sb.NetAttempts(), cmdRes.LeakedPIDs, workDir, runErr
	}
	if cmdRes.TimedOut {
		return diff.LaneCapture{}, sb.NetAttempts(), cmdRes.LeakedPIDs, workDir, fmt.Errorf("port command timed out after %s", timeout)
	}

	reqs := llm.Snapshot()
	rawBodies := make([]string, len(reqs))
	for i, r := range reqs {
		rawBodies[i] = r.RawBody
	}
	tools, sysText, toolResults := diff.ExtractFromRawBodies(rawBodies)
	files, err := snapshotWorkspaceFiles(sb.WorkDir())
	if err != nil {
		return diff.LaneCapture{}, sb.NetAttempts(), cmdRes.LeakedPIDs, workDir, err
	}

	nets := append([]NetAttempt(nil), sb.NetAttempts()...)
	leaks := append([]int(nil), cmdRes.LeakedPIDs...)

	return diff.LaneCapture{
		Label:       filepath.Base(binary),
		ExitCode:    cmdRes.ExitCode,
		Turns:       len(reqs),
		Tools:       tools,
		ToolResults: toolResults,
		SystemText:  sysText,
		Files:       files,
		NetAttempts: len(nets),
		Stdout:      cmdRes.Stdout,
		Stderr:      cmdRes.Stderr,
	}, nets, leaks, workDir, nil
}

func snapshotWorkspaceFiles(workDir string) (map[string]string, error) {
	out := make(map[string]string)
	err := filepath.WalkDir(workDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(workDir, path)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(raw)
		return nil
	})
	return out, err
}
