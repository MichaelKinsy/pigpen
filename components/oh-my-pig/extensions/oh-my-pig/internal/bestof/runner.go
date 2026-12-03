package bestof

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/lifecycle"
)

const (
	defaultMaxConcurrency = 4
)

// manager tracks active `/best-of` runs per session so lifecycle.End and
// `/best-of cancel` can cleanly cancel in-flight runs and tear down worktrees.
type runHandle struct {
	cancel context.CancelFunc
}

type manager struct {
	mu     sync.Mutex
	active map[string]*runHandle
}

var (
	defaultMu  sync.Mutex
	defaultMgr = newManager()
)

func newManager() *manager {
	return &manager{
		active: make(map[string]*runHandle),
	}
}

func getManager() *manager {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultMgr == nil {
		defaultMgr = newManager()
	}
	return defaultMgr
}

func (m *manager) registerRun(sid string, cancel context.CancelFunc) (*runHandle, bool) {
	h := &runHandle{cancel: cancel}
	if sid == "" {
		return h, true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, busy := m.active[sid]; busy {
		return nil, false
	}
	m.active[sid] = h
	return h, true
}

func (m *manager) clearRun(sid string, h *runHandle) {
	if sid == "" || h == nil {
		return
	}
	m.mu.Lock()
	if m.active[sid] == h {
		delete(m.active, sid)
	}
	m.mu.Unlock()
}

func (m *manager) cancelSession(sid string) bool {
	if sid == "" {
		return false
	}
	m.mu.Lock()
	h := m.active[sid]
	m.mu.Unlock()
	if h != nil && h.cancel != nil {
		h.cancel()
		return true
	}
	return false
}

// Register installs the `/best-of` slash command and `lifecycle.OnEnd("bestof", ...)`
// cancellation cleanup on e. Default-off / command-invoked only: zero impact on
// default sessions, active tools, or system prompt.
func Register(e *sdk.Extension) {
	m := getManager()
	lifecycle.OnEnd("bestof", func(sessionID string) {
		m.cancelSession(sessionID)
	})
	e.OnSessionShutdown(func(ctx sdk.Context, _ map[string]any) (any, error) {
		if sid := strictSessionID(ctx); sid != "" {
			m.cancelSession(sid)
		}
		return nil, nil
	})
	e.RegisterCommand("best-of", sdk.CommandOptions{
		Description: "Run N isolated git worktree candidates for a task, rank via pairwise verifier, and optionally --apply the winner",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			if strings.Contains(prefix, " ") {
				return nil, nil
			}
			items := []sdk.AutocompleteItem{
				{Value: "--n ", Label: "--n", Description: "Number of candidate worktrees (2..8, default 3)"},
				{Value: "--apply ", Label: "--apply", Description: "Apply winning patch if parent HEAD and working tree are unchanged"},
				{Value: "--model ", Label: "--model", Description: "Override candidate model selector"},
				{Value: "--thinking ", Label: "--thinking", Description: "Override candidate thinking level"},
				{Value: "--verifier-model ", Label: "--verifier-model", Description: "Override pairwise verifier model selector"},
				{Value: "--verifier-thinking ", Label: "--verifier-thinking", Description: "Override pairwise verifier thinking level"},
				{Value: "cancel", Label: "cancel", Description: "Cancel an active /best-of run in this session"},
			}
			lower := strings.ToLower(prefix)
			var out []sdk.AutocompleteItem
			for _, it := range items {
				if strings.HasPrefix(strings.ToLower(it.Label), lower) {
					out = append(out, it)
				}
			}
			return out, nil
		},
		Handler: m.handleCommand,
	})
}

func (m *manager) handleCommand(ctx sdk.Context, args string) error {
	opts, err := ParseArgs(args)
	if err != nil {
		safeNotify(ctx, err.Error(), "error")
		return nil
	}

	sid := strictSessionID(ctx)
	if opts.Cancel {
		if m.cancelSession(sid) {
			safeNotify(ctx, "Cancelled active /best-of run.", "info")
		} else {
			safeNotify(ctx, "No active /best-of run in this session.", "info")
		}
		return nil
	}

	if SpawnCandidate == nil {
		safeNotify(ctx, "/best-of is unavailable: candidate subagent spawner is not wired.", "error")
		return nil
	}

	// Derive cancellable context linked to ctx.Signal() if a run signal is active.
	baseCtx := context.Background()
	if sig := safeSignal(ctx); sig != nil {
		baseCtx = sig
	}
	runCtx, cancel := context.WithCancel(baseCtx)
	h, ok := m.registerRun(sid, cancel)
	if !ok {
		cancel()
		safeNotify(ctx, "A /best-of run is already active in this session. Run `/best-of cancel` first.", "warning")
		return nil
	}
	defer func() {
		cancel()
		m.clearRun(sid, h)
	}()

	safeNotify(ctx, fmt.Sprintf("Starting /best-of (%d isolated candidates): %s", opts.N, previewTask(opts.Task)), "info")

	report, err := Run(runCtx, ctx, opts)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			safeNotify(ctx, "/best-of cancelled; all temporary worktrees cleaned up.", "warning")
			return nil
		}
		if report != nil && report.ArtifactDir != "" {
			safeNotify(ctx, fmt.Sprintf("/best-of failed: %v (artifacts: %s)", err, report.ArtifactDir), "error")
		} else {
			safeNotify(ctx, fmt.Sprintf("/best-of failed: %v", err), "error")
		}
		return nil
	}

	safeNotify(ctx, formatUserSummary(report), "info")
	return nil
}

// RunConfig allows tests to inject deterministic seeds or custom temp/artifact roots.
type RunConfig struct {
	Seed           int64
	MaxConcurrency int
	TempBaseDir    string
	ArtifactDir    string
	Cwd            string
}

// Run executes the full `/best-of` workflow:
//  1. Clean-checkout git preflight
//  2. Isolated detached worktree creation + guaranteed teardown in defer
//  3. Concurrent candidate subagent execution + binary-safe diff capture
//  4. Candidate filtering (drop non-zero exit, error, empty, or unreadable patch)
//  5. Sampled pairwise LLM verifier (when >=2 survivors)
//  6. Inspectable artifact persistence (`0600`)
//  7. Winner-only `--apply` (only if parent HEAD and working tree remain unchanged)
func Run(goCtx context.Context, sdkCtx sdk.Context, opts Options) (*RunReport, error) {
	return RunWithConfig(goCtx, sdkCtx, opts, RunConfig{})
}

// RunWithConfig executes `/best-of` with explicit RunConfig overrides.
func RunWithConfig(goCtx context.Context, sdkCtx sdk.Context, opts Options, cfg RunConfig) (*RunReport, error) {
	if goCtx == nil {
		goCtx = context.Background()
	}
	if opts.N < MinCandidates || opts.N > MaxCandidates {
		opts.N = clampCandidates(opts.N)
	}
	if strings.TrimSpace(opts.Task) == "" {
		return nil, errors.New("task prompt is required")
	}
	spawnFn := SpawnCandidate
	if spawnFn == nil {
		return nil, errors.New("SpawnCandidate hook is not wired")
	}
	if err := validateExplicitModelSelectors(sdkCtx, opts); err != nil {
		return nil, err
	}

	cwd := strings.TrimSpace(cfg.Cwd)
	if cwd == "" {
		cwd = safeCwd(sdkCtx)
	}
	preflight, err := PreflightCleanRepo(goCtx, cwd)
	if err != nil {
		return nil, err
	}

	runID := generateRunID()
	seed := cfg.Seed
	if seed == 0 {
		seed = randomSeed()
	}
	maxConc := cfg.MaxConcurrency
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrency
	}
	if maxConc > opts.N {
		maxConc = opts.N
	}

	tempBase := cfg.TempBaseDir
	if tempBase == "" {
		tempBase = os.TempDir()
	}
	if err := os.MkdirAll(tempBase, 0o700); err != nil {
		return nil, fmt.Errorf("create best-of temp base: %w", err)
	}
	runTempRoot, err := os.MkdirTemp(tempBase, "bestof-"+runID+"-*")
	if err != nil {
		return nil, fmt.Errorf("create best-of temp workspace: %w", err)
	}

	// Track all created worktrees so defer ALWAYS removes every worktree and temp dir,
	// regardless of success, error, or cancellation.
	worktrees := make([]*CandidateWorktree, opts.N)
	defer func() {
		for _, wt := range worktrees {
			if wt != nil {
				_ = wt.Cleanup()
			}
		}
		_ = os.RemoveAll(runTempRoot)
	}()

	for i := range opts.N {
		if err := goCtx.Err(); err != nil {
			return nil, err
		}
		wt, err := CreateCandidateWorktree(goCtx, preflight.RepoRoot, preflight.BaseHeadSHA, runTempRoot, i+1)
		if err != nil {
			return nil, err
		}
		worktrees[i] = wt
	}

	startedAt := time.Now().UTC()
	report := &RunReport{
		RunID:       runID,
		Task:        opts.Task,
		RepoRoot:    preflight.RepoRoot,
		BaseHeadSHA: preflight.BaseHeadSHA,
		StartedAt:   startedAt,
		Options:     opts,
		Candidates:  make([]CandidateOutcome, opts.N),
	}

	// Fan out N candidates with bounded concurrency.
	sem := make(chan struct{}, maxConc)
	var wg sync.WaitGroup
	for i := range opts.N {
		idx := i
		wt := worktrees[idx]
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					report.Candidates[idx] = CandidateOutcome{
						Index:           idx + 1,
						CandidateID:     fmt.Sprintf("candidate-%d", idx+1),
						Result:          CandidateResult{ExitCode: 1, Error: fmt.Sprintf("candidate panicked: %v", r)},
						Survived:        false,
						ExclusionReason: fmt.Sprintf("candidate panicked: %v", r),
					}
				}
			}()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-goCtx.Done():
				report.Candidates[idx] = CandidateOutcome{
					Index:           idx + 1,
					CandidateID:     fmt.Sprintf("candidate-%d", idx+1),
					Result:          CandidateResult{ExitCode: 1, Error: goCtx.Err().Error()},
					Survived:        false,
					ExclusionReason: "cancelled",
				}
				return
			}

			candStart := time.Now()
			req := CandidateRequest{
				RunID:         runID,
				Index:         idx + 1,
				Total:         opts.N,
				WorktreeDir:   wt.WorktreeDir,
				BaseHeadSHA:   preflight.BaseHeadSHA,
				Task:          opts.Task,
				Model:         opts.Model,
				Thinking:      opts.Thinking,
				CandidateName: fmt.Sprintf("BestOfCand%d", idx+1),
			}
			res, runErr := spawnFn(goCtx, sdkCtx, req)
			durMs := time.Since(candStart).Milliseconds()
			if res.DurationMs == 0 {
				res.DurationMs = durMs
			}

			outcome := CandidateOutcome{
				Index:       idx + 1,
				CandidateID: fmt.Sprintf("candidate-%d", idx+1),
				Result:      res,
				DurationMs:  durMs,
			}

			if runErr != nil {
				if outcome.Result.Error == "" {
					outcome.Result.Error = runErr.Error()
				}
				if outcome.Result.ExitCode == 0 {
					outcome.Result.ExitCode = 1
				}
				outcome.Survived = false
				outcome.ExclusionReason = fmt.Sprintf("execution error: %v", runErr)
				report.Candidates[idx] = outcome
				return
			}
			if outcome.Result.ExitCode != 0 {
				outcome.Survived = false
				outcome.ExclusionReason = fmt.Sprintf("non-zero exit code (%d)", outcome.Result.ExitCode)
				report.Candidates[idx] = outcome
				return
			}
			if strings.TrimSpace(outcome.Result.Error) != "" {
				outcome.Survived = false
				outcome.ExclusionReason = fmt.Sprintf("candidate error: %s", strings.TrimSpace(outcome.Result.Error))
				report.Candidates[idx] = outcome
				return
			}

			diffText, files, diffErr := wt.CaptureDiff(goCtx)
			if diffErr != nil {
				outcome.Survived = false
				outcome.ExclusionReason = fmt.Sprintf("diff capture failed: %v", diffErr)
				report.Candidates[idx] = outcome
				return
			}
			outcome.Diff = diffText
			outcome.DiffBytes = len(diffText)
			outcome.DiffFiles = files

			if strings.TrimSpace(diffText) == "" {
				outcome.Survived = false
				outcome.ExclusionReason = "empty patch (no changes)"
				report.Candidates[idx] = outcome
				return
			}
			if verifyErr := VerifyPatchReadable(goCtx, preflight.RepoRoot, preflight.BaseHeadSHA, diffText); verifyErr != nil {
				outcome.Survived = false
				outcome.ExclusionReason = verifyErr.Error()
				report.Candidates[idx] = outcome
				return
			}

			outcome.Survived = true
			report.Candidates[idx] = outcome
		}()
	}
	wg.Wait()

	if err := goCtx.Err(); err != nil {
		return nil, err
	}

	var survivors []CandidateOutcome
	for _, c := range report.Candidates {
		if c.Survived {
			survivors = append(survivors, c)
		}
	}
	report.Survivors = len(survivors)

	// Run verifier (handles 0, 1, and >=2 survivors cleanly).
	vReport, vErr := runPairwiseVerifier(goCtx, sdkCtx, opts.Task, survivors, opts, seed)
	if vErr != nil {
		if errors.Is(vErr, context.Canceled) {
			return nil, vErr
		}
		// Preserve candidate artifacts even if verifier failed.
		report.Verifier = vReport
		report.Verifier.Skipped = true
		report.Verifier.SkipReason = fmt.Sprintf("verifier error: %v", vErr)
		report.FinishedAt = time.Now().UTC()
		artDir := cfg.ArtifactDir
		if artDir == "" {
			artDir = resolveArtifactDir(sdkCtx, runID)
		}
		if err := persistArtifacts(artDir, report); err != nil && cfg.ArtifactDir == "" {
			if fallbackDir, mkErr := os.MkdirTemp("", "omp-best-of-"+runID+"-*"); mkErr == nil {
				_ = persistArtifacts(fallbackDir, report)
			}
		}
		return report, vErr
	}
	report.Verifier = vReport
	report.WinnerIndex = vReport.WinnerIndex

	// Persist inspectable artifacts BEFORE optional apply so user always has patch paths.
	artDir := cfg.ArtifactDir
	if artDir == "" {
		artDir = resolveArtifactDir(sdkCtx, runID)
	}
	if err := persistArtifacts(artDir, report); err != nil {
		if cfg.ArtifactDir == "" {
			if fallbackDir, mkErr := os.MkdirTemp("", "omp-best-of-"+runID+"-*"); mkErr == nil {
				if err2 := persistArtifacts(fallbackDir, report); err2 == nil {
					err = nil
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}

	// Optional winner-only `--apply`, gated on unchanged parent HEAD & clean working tree.
	if opts.Apply && report.WinnerIndex > 0 {
		winner := report.Candidates[report.WinnerIndex-1]
		applied, refused, msg := ApplyPatchIfUnchanged(goCtx, preflight.RepoRoot, preflight.BaseHeadSHA, winner.Diff)
		report.Applied = applied
		report.ApplyRefused = refused
		if refused && winner.PatchFile != "" {
			report.ApplyMessage = fmt.Sprintf("%s; inspect/apply manually from %s", msg, winner.PatchFile)
		} else {
			report.ApplyMessage = msg
		}
		// Refresh summary.md to reflect the final apply outcome.
		if report.SummaryFile != "" {
			_ = os.WriteFile(report.SummaryFile, []byte(RenderSummaryMarkdown(report)), 0o600)
		}
	} else if opts.Apply && report.WinnerIndex == 0 {
		report.ApplyMessage = "no surviving winner to apply"
	}

	report.FinishedAt = time.Now().UTC()
	return report, nil
}

func formatUserSummary(r *RunReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "/best-of %s: %d/%d candidates survived.", r.RunID, r.Survivors, len(r.Candidates))
	if r.WinnerIndex > 0 {
		winner := r.Candidates[r.WinnerIndex-1]
		fmt.Fprintf(&b, " Winner: %s (%d files, %d bytes).", winner.CandidateID, len(winner.DiffFiles), winner.DiffBytes)
		if r.Verifier.Skipped && r.Verifier.SkipReason != "" {
			fmt.Fprintf(&b, " Verifier skipped (%s).", r.Verifier.SkipReason)
		} else if len(r.Verifier.Leaderboard) > 0 {
			top := r.Verifier.Leaderboard[0]
			fmt.Fprintf(&b, " Score: %.1f (%dW-%dL-%dT across %d matches).", top.Score, top.Wins, top.Losses, top.Ties, len(r.Verifier.Matches))
		}
		if r.Options.Apply {
			fmt.Fprintf(&b, " %s.", r.ApplyMessage)
		} else if winner.PatchFile != "" {
			fmt.Fprintf(&b, " Patch: %s", winner.PatchFile)
		}
	} else {
		b.WriteString(" No candidate produced a valid patch.")
	}
	if r.SummaryFile != "" {
		fmt.Fprintf(&b, " Summary: %s", r.SummaryFile)
	}
	return b.String()
}

func previewTask(task string) string {
	single := strings.Join(strings.Fields(task), " ")
	runes := []rune(single)
	if len(runes) <= 72 {
		return single
	}
	return string(runes[:71]) + "…"
}

func generateRunID() string {
	var raw [4]byte
	_, _ = rand.Read(raw[:])
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102-150405"), hex.EncodeToString(raw[:]))
}

func randomSeed() int64 {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		v := int64(binary.LittleEndian.Uint64(raw[:]) & 0x7fffffffffffffff)
		if v != 0 {
			return v
		}
	}
	return time.Now().UnixNano()
}

func safeCwd(ctx sdk.Context) string {
	var cwd string
	func() {
		defer func() { _ = recover() }()
		cwd = ctx.Cwd()
	}()
	return cwd
}

func strictSessionID(ctx sdk.Context) string {
	var sid string
	func() {
		defer func() { _ = recover() }()
		if id, err := ctx.GetSessionID(); err == nil {
			sid = strings.TrimSpace(id)
		}
	}()
	return sid
}

func safeSignal(ctx sdk.Context) context.Context {
	var sig context.Context
	func() {
		defer func() { _ = recover() }()
		sig = ctx.Signal()
	}()
	return sig
}

func safeNotify(ctx sdk.Context, msg, level string) {
	defer func() { _ = recover() }()
	ctx.Notify(msg, level)
}
