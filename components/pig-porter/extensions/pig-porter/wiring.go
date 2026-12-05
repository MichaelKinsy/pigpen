// Package porter wires the concrete sandbox, refusing proxy, OpenAI/Anthropic
// mock LLM, allowlist verifier, and Tern driver together for both the
// standalone `porter` CLI and the `pig-porter` PiG extension.
package porter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/allowlist"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/extract"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/lint"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/mockllm"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/pin"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/portmap"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/runner"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/sandbox"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/tern"
)

// Exported type aliases so companion CLI module cmd/porter can call pig-porter
// without importing internal/ packages across the Go module boundary.
type (
	RunOptions       = runner.RunOptions
	SuiteReport      = runner.SuiteReport
	RefViolation     = allowlist.RefViolation
	AllowlistEntry   = allowlist.Entry
	PinOptions       = pin.PinOptions
	PinManifest      = pin.Manifest
	VersionDiff      = pin.VersionDiff
	PortMapReport    = portmap.Report
	SurfaceInventory = portmap.SurfaceInventory
	PortMap          = portmap.PortMap
	LintOptions      = lint.Options
	LintReport       = lint.Report
	ExtractOptions   = extract.Options
)

// internal/mockllm, internal/allowlist, and internal/tern.
func DefaultDeps(ternBin string) runner.RunnerDeps {
	return runner.RunnerDeps{
		NewSandbox: func(baseDir, name string) (runner.SandboxEnv, error) {
			sb, err := sandbox.New(baseDir, name)
			if err != nil {
				return nil, err
			}
			proxy, err := sandbox.StartRefusingProxy()
			if err != nil {
				return nil, err
			}
			return &sandboxAdapter{sb: sb, proxy: proxy}, nil
		},
		NewMockLLM: func(cfg runner.MockLLMConfig) (runner.MockLLM, error) {
			srv, err := mockllm.NewServer(mockllm.Config{
				Turns:           cfg.Turns,
				ChildTurns:      cfg.ChildTurns,
				PredictionReply: cfg.PredictionReply,
				ParentMarker:    cfg.ParentMarker,
				ModelID:         cfg.Model.ID,
			})
			if err != nil {
				return nil, err
			}
			return &mockLLMAdapter{srv: srv}, nil
		},
		VerifyAllowlist: func(allowlistPath, repoRoot string) ([]string, error) {
			al, err := allowlist.Load(allowlistPath)
			if err != nil {
				return nil, err
			}
			viols := al.VerifyRefs(repoRoot)
			out := make([]string, 0, len(viols))
			for _, v := range viols {
				out = append(out, v.String())
			}
			return out, nil
		},
		CheckAllowlistStale: func(allowlistPath string, executedCases map[string]string) ([]string, error) {
			al, err := allowlist.Load(allowlistPath)
			if err != nil {
				return nil, err
			}
			tr := allowlist.NewTracker(al)
			for caseID, kind := range executedCases {
				tr.Match(kind, caseID, "*", "")
			}
			var out []string
			for _, e := range tr.StaleEntries() {
				if e.Case != "" && e.Case != "*" {
					out = append(out, fmt.Sprintf("stale allowlist entry %q [%s/%s]: case %q was not matched in suite run", e.ID, e.Channel, e.Class, e.Case))
				}
			}
			return out, nil
		},
		VerifyPortMap: func(portMapPath, repoRoot string, passedCases, declaredCases map[string]string) (string, []string, error) {
			rep, err := portmap.Verify(portMapPath, portmap.VerifyOptions{
				RepoRoot:      repoRoot,
				PassedCases:   passedCases,
				DeclaredCases: declaredCases,
			})
			if err != nil {
				return "", nil, err
			}
			viols := make([]string, 0, len(rep.Violations))
			for _, v := range rep.Violations {
				viols = append(viols, v.String())
			}
			return rep.SummaryLine(), viols, nil
		},
		NewTernDriver: tern.NewDriver,
		ReapTagged:    sandbox.ReapTagged,
		TernBin:       ternBin,
	}
}

type sandboxAdapter struct {
	sb    *sandbox.Sandbox
	proxy *sandbox.RefusingProxy
}

func (a *sandboxAdapter) HomeDir() string    { return a.sb.Home }
func (a *sandboxAdapter) PigHomeDir() string { return a.sb.PigHome }
func (a *sandboxAdapter) AgentDir() string   { return a.sb.AgentDir }
func (a *sandboxAdapter) WorkDir() string    { return a.sb.WorkDir }
func (a *sandboxAdapter) TmpDir() string     { return a.sb.TmpDir }
func (a *sandboxAdapter) ProxyURL() string   { return a.proxy.URL() }
func (a *sandboxAdapter) RunTag() string     { return a.sb.RunTag }

func (a *sandboxAdapter) WriteModelsAndConfig(llmURL, protocol string, model spec.ModelSpec, trustWorkspace bool) error {
	return a.sb.WriteModelsAndConfig(llmURL, protocol, model, trustWorkspace)
}

func (a *sandboxAdapter) SeedFiles(baseDir string, files map[string]string) error {
	return a.sb.SeedFiles(baseDir, files)
}

func (a *sandboxAdapter) InitGitRepo() error {
	return a.sb.InitGitRepo()
}

func (a *sandboxAdapter) CleanEnv(extra map[string]string) []string {
	return a.sb.CleanEnv(a.proxy.URL(), extra)
}

func (a *sandboxAdapter) RunCmd(ctx context.Context, bin string, args []string, env []string, timeout time.Duration) (runner.CommandResult, error) {
	out, err := a.sb.RunCmd(ctx, bin, args, env, timeout)
	return runner.CommandResult{
		ExitCode:   out.ExitCode,
		Stdout:     out.Stdout,
		Stderr:     out.Stderr,
		TimedOut:   out.TimedOut,
		DurationMs: out.Elapsed.Milliseconds(),
		LeakedPIDs: out.LeakedPIDs,
	}, err
}

func (a *sandboxAdapter) NetAttempts() []runner.NetAttempt {
	raw := a.proxy.Attempts()
	out := make([]runner.NetAttempt, 0, len(raw))
	for _, n := range raw {
		out = append(out, runner.NetAttempt{
			Method: n.Method,
			Target: n.URL,
			Host:   n.Host,
		})
	}
	return out
}

func (a *sandboxAdapter) Close() error {
	if a.proxy != nil {
		return a.proxy.Close()
	}
	return nil
}

type mockLLMAdapter struct {
	srv *mockllm.Server
}

func (m *mockLLMAdapter) BaseURL(protocol string) string {
	return m.srv.BaseURLForProtocol(protocol)
}

func (m *mockLLMAdapter) Snapshot() []runner.RecordedLLMRequest {
	raw := m.srv.Snapshot()
	out := make([]runner.RecordedLLMRequest, 0, len(raw))
	for _, r := range raw {
		out = append(out, runner.RecordedLLMRequest{
			Role:      r.Role,
			ToolNames: r.ToolNames,
			RawBody:   r.RawBody,
			Path:      r.Path,
		})
	}
	return out
}

func (m *mockLLMAdapter) WaitForTurns(target int, timeout time.Duration) error {
	return m.srv.WaitForTurns(target, timeout)
}

func (m *mockLLMAdapter) Close() error {
	return m.srv.Close()
}

// VerifySuite loads suitePath and executes it with DefaultDeps.
func VerifySuite(ctx context.Context, suitePath string, opts runner.RunOptions, ternBin string) (*runner.SuiteReport, error) {
	suite, err := spec.LoadSuite(suitePath)
	if err != nil {
		return nil, err
	}
	if opts.Binary == "" && suite.Binary == "" {
		if envBin := os.Getenv("PORTER_BIN"); envBin != "" {
			opts.Binary = envBin
		}
	}
	if opts.Binary == "" && suite.Binary == "" {
		return nil, fmt.Errorf("no target Piglet binary specified (pass --bin, set PORTER_BIN, or set suite.binary)")
	}
	return runner.RunSuite(ctx, suite, opts, DefaultDeps(ternBin))
}

// CheckAllowlist loads path and verifies all refFile + refTerms citations.
func CheckAllowlist(path, repoRoot, hostSrcRoot string) (int, []RefViolation, error) {
	al, err := allowlist.Load(path)
	if err != nil {
		return 0, nil, err
	}
	if hostSrcRoot != "" {
		return len(al.Entries), al.VerifyRefsWithRoots(repoRoot, hostSrcRoot), nil
	}
	return len(al.Entries), al.VerifyRefs(repoRoot), nil
}

// CheckAllowlistStale loads path, verifies citations, and checks for stale entries
// against an optional suite file using allowlist.Tracker.
func CheckAllowlistStale(path, repoRoot, hostSrcRoot, suitePath string) (int, []RefViolation, []AllowlistEntry, error) {
	al, err := allowlist.Load(path)
	if err != nil {
		return 0, nil, nil, err
	}
	var viols []RefViolation
	if hostSrcRoot != "" {
		viols = al.VerifyRefsWithRoots(repoRoot, hostSrcRoot)
	} else {
		viols = al.VerifyRefs(repoRoot)
	}
	tr := allowlist.NewTracker(al)
	tr.SetViolations(viols)
	if suitePath != "" {
		suite, err := spec.LoadSuite(suitePath)
		if err != nil {
			return len(al.Entries), viols, nil, fmt.Errorf("load suite %q: %w", suitePath, err)
		}
		declared := portmap.DeclaredCasesFromSuite(suite)
		for caseID, kind := range declared {
			tr.Match(kind, caseID, "*", "")
		}
	}
	var stale []AllowlistEntry
	for _, e := range tr.StaleEntries() {
		if suitePath == "" || (e.Case != "" && e.Case != "*") {
			stale = append(stale, e)
		}
	}
	return len(al.Entries), viols, stale, nil
}

// PinRef copies and SHA256-pins an upstream binary into the local pin cache.
func PinRef(opts PinOptions) (*PinManifest, error) {
	return pin.Pin(opts)
}

// ListRefs lists all pinned upstream binaries in cacheDir.
func ListRefs(cacheDir string) ([]*PinManifest, error) {
	return pin.List(cacheDir)
}

// DiffUpstream runs deterministic CLI/help probes between two upstream binary versions.
func DiffUpstream(oldBin, newBin string, probeArgs [][]string, timeout time.Duration) (*VersionDiff, error) {
	return pin.DiffVersions(oldBin, newBin, probeArgs, timeout)
}

// CheckPortMap loads portMapPath (and optionally suitePath for declared case validation)
// and returns the derived completeness Report.
func CheckPortMap(portMapPath, suitePath, repoRoot string) (*PortMapReport, error) {
	var declared map[string]string
	if suitePath != "" {
		suite, err := spec.LoadSuite(suitePath)
		if err != nil {
			return nil, fmt.Errorf("load suite %q: %w", suitePath, err)
		}
		declared = portmap.DeclaredCasesFromSuite(suite)
	}
	return portmap.Verify(portMapPath, portmap.VerifyOptions{
		RepoRoot:      repoRoot,
		DeclaredCases: declared,
	})
}

// UpdatePortMapGapBaseline writes the current GAP IDs from portMapPath to its
// configured gapBaselineFile (relative to portMapPath's directory).
func UpdatePortMapGapBaseline(portMapPath string, gapIDs []string) (string, error) {
	pm, err := portmap.LoadPortMap(portMapPath)
	if err != nil {
		return "", err
	}
	if pm.GapBaselineFile == "" {
		return "", fmt.Errorf("portmap %q has no gapBaselineFile configured", portMapPath)
	}
	basePath := pm.GapBaselineFile
	if !filepath.IsAbs(basePath) {
		basePath = filepath.Join(filepath.Dir(portMapPath), basePath)
	}
	if err := portmap.WriteGapBaseline(basePath, gapIDs); err != nil {
		return "", err
	}
	return basePath, nil
}

// AuditRepo runs the 14 compiler-grade Go AST static invariant passes over repoRoot.
func AuditRepo(repoRoot string, opts LintOptions) (*LintReport, error) {
	return lint.Audit(repoRoot, opts)
}

// ExtractInventory deterministically extracts upstream Pi extension/agent surfaces
// into a schema-valid SurfaceInventory (inventory.json).
func ExtractInventory(opts ExtractOptions) (*SurfaceInventory, error) {
	return extract.Extract(opts)
}

// GeneratePortMapSkeleton builds a starter PortMap from an extracted SurfaceInventory
// with every item initialized to GAP.
func GeneratePortMapSkeleton(inv *SurfaceInventory, agent, inventoryRelPath string) *PortMap {
	return extract.GeneratePortMapSkeleton(inv, agent, inventoryRelPath)
}
