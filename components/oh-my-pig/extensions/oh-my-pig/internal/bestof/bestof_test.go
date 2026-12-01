package bestof

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/lifecycle"
)

// ── Test Git Repo Helpers ────────────────────────────────────────────────────

func initTestRepo(t *testing.T) (repoDir, baseHead string) {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	mustGit(t, dir, "init", "-b", "main")
	mustGit(t, dir, "config", "user.name", "BestOf Test")
	mustGit(t, dir, "config", "user.email", "bestof@example.com")
	mustGit(t, dir, "config", "commit.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n\nfunc Value() int { return 1 }\n"), 0o644); err != nil {
		t.Fatalf("write initial file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-m", "initial commit")

	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	return dir, head
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func countWorktrees(t *testing.T, repoDir string) int {
	t.Helper()
	out := mustGit(t, repoDir, "worktree", "list", "--porcelain")
	count := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "worktree ") {
			count++
		}
	}
	return count
}

func resetBestOfHooks(t *testing.T) {
	t.Helper()
	origSetting := Setting
	origResolve := ResolveModelRole
	origLocalRoot := LocalRoot
	origSpawn := SpawnCandidate
	origComplete := CompleteVerifier
	t.Cleanup(func() {
		Setting = origSetting
		ResolveModelRole = origResolve
		LocalRoot = origLocalRoot
		SpawnCandidate = origSpawn
		CompleteVerifier = origComplete
		lifecycle.ResetForTests()
	})
}

func makeVerifierResp(winner, confidence, rationale string) json.RawMessage {
	payload, _ := json.Marshal(map[string]any{
		"winner":     winner,
		"confidence": confidence,
		"rationale":  rationale,
	})
	resp, _ := json.Marshal(map[string]any{
		"stopReason": "stop",
		"content": []map[string]any{
			{"type": "text", "text": string(payload)},
		},
	})
	return resp
}

// ── 1. Arg Parsing & Schedule Unit Tests ─────────────────────────────────────

func TestParseArgs(t *testing.T) {
	opts, err := ParseArgs("fix race in cache")
	if err != nil {
		t.Fatalf("ParseArgs default failed: %v", err)
	}
	if opts.N != DefaultCandidates || opts.Apply || opts.Task != "fix race in cache" {
		t.Fatalf("unexpected defaults: %+v", opts)
	}

	opts, err = ParseArgs(`--n 99 --apply --model @slow --thinking high --verifier-model anthropic/claude-opus-4-6 --verifier-thinking xhigh "implement fast parser"`)
	if err != nil {
		t.Fatalf("ParseArgs full failed: %v", err)
	}
	if opts.N != MaxCandidates || !opts.Apply || opts.Model != "@slow" || opts.Thinking != "high" ||
		opts.VerifierModel != "anthropic/claude-opus-4-6" || opts.VerifierThinking != "xhigh" ||
		opts.Task != `"implement fast parser"` {
		t.Fatalf("unexpected full opts: %+v", opts)
	}

	// Clamp below MinCandidates (1 -> 2)
	opts, err = ParseArgs("--n=1 fix bug")
	if err != nil {
		t.Fatalf("ParseArgs clamp low failed: %v", err)
	}
	if opts.N != MinCandidates {
		t.Fatalf("expected N clamped to %d, got %d", MinCandidates, opts.N)
	}

	// Cancel command
	opts, err = ParseArgs("cancel")
	if err != nil || !opts.Cancel {
		t.Fatalf("expected cancel=true, got opts=%+v err=%v", opts, err)
	}

	// Error cases
	for _, bad := range []string{"", "   ", "--n 0 fix", "--n abc fix", "--apply", "--bogus fix"} {
		if _, err := ParseArgs(bad); err == nil {
			t.Errorf("ParseArgs(%q) expected error, got nil", bad)
		}
	}
}

func TestBuildPairScheduleBalancingAndCapping(t *testing.T) {
	// K=3 -> C(3,2) = 3 pairs, each candidate plays twice, balanced A/B slots.
	s3 := buildPairSchedule([]int{1, 2, 3}, 42, DefaultMaxPairs)
	if len(s3) != 3 {
		t.Fatalf("K=3 schedule len = %d, want 3", len(s3))
	}
	slotA := map[int]int{}
	slotB := map[int]int{}
	for _, p := range s3 {
		slotA[p.slotA]++
		slotB[p.slotB]++
	}
	for _, id := range []int{1, 2, 3} {
		if slotA[id]+slotB[id] != 2 {
			t.Fatalf("candidate %d played %d matches, want 2", id, slotA[id]+slotB[id])
		}
	}

	// K=8 -> capped cleanly at DefaultMaxPairs (12), deterministic for same seed.
	s8a := buildPairSchedule([]int{1, 2, 3, 4, 5, 6, 7, 8}, 12345, DefaultMaxPairs)
	s8b := buildPairSchedule([]int{1, 2, 3, 4, 5, 6, 7, 8}, 12345, DefaultMaxPairs)
	if len(s8a) != DefaultMaxPairs {
		t.Fatalf("K=8 schedule len = %d, want %d", len(s8a), DefaultMaxPairs)
	}
	for i := range s8a {
		if s8a[i] != s8b[i] {
			t.Fatalf("schedule not deterministic at %d: %+v vs %+v", i, s8a[i], s8b[i])
		}
	}
	played := map[int]int{}
	for _, p := range s8a {
		played[p.slotA]++
		played[p.slotB]++
	}
	for id := 1; id <= 8; id++ {
		if played[id] != 3 {
			t.Fatalf("K=8 candidate %d played %d matches, want balanced 3", id, played[id])
		}
	}
}

// ── 2. Preflight Dirty Tree Refusal ──────────────────────────────────────────

func TestPreflightDirtyTreeRefusal(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)

	// Non-git dir refused.
	nonGit := t.TempDir()
	if _, err := PreflightCleanRepo(context.Background(), nonGit); err == nil {
		t.Fatalf("expected error for non-git dir")
	}

	// Modified tracked file refused.
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package app\nfunc Value() int { return 99 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PreflightCleanRepo(context.Background(), repoDir); err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("expected dirty working tree refusal, got %v", err)
	}

	// Restore tracked file and add untracked file -> also refused.
	mustGit(t, repoDir, "checkout", "--", "app.go")
	if err := os.WriteFile(filepath.Join(repoDir, "untracked.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PreflightCleanRepo(context.Background(), repoDir); err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("expected dirty refusal on untracked file, got %v", err)
	}
}

// ── 3. Zero-Survivor & Single-Survivor Short-Circuit ─────────────────────────

func TestZeroSurvivorShortCircuitAndWorktreeTeardown(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)
	tempBase := t.TempDir()
	artDir := filepath.Join(t.TempDir(), "artifacts")

	verifierCalled := 0
	CompleteVerifier = func(_ context.Context, _ sdk.Context, _, _, _ map[string]any) (json.RawMessage, error) {
		verifierCalled++
		return makeVerifierResp("A", "high", "should not be called"), nil
	}
	SpawnCandidate = func(_ context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		switch req.Index {
		case 1:
			return CandidateResult{ExitCode: 1, Error: "compile failed"}, nil
		case 2:
			return CandidateResult{}, errors.New("subagent crashed")
		default:
			// Exit 0 but make zero file changes -> empty patch excluded.
			return CandidateResult{ExitCode: 0, Trajectory: "inspected repo, no edits"}, nil
		}
	}

	report, err := RunWithConfig(context.Background(), sdk.Context{}, Options{
		N:     3,
		Apply: true,
		Task:  "fix Value()",
	}, RunConfig{
		Cwd:         repoDir,
		TempBaseDir: tempBase,
		ArtifactDir: artDir,
		Seed:        7,
	})
	if err != nil {
		t.Fatalf("RunWithConfig returned error: %v", err)
	}
	if report.Survivors != 0 || report.WinnerIndex != 0 {
		t.Fatalf("expected 0 survivors and winner=0, got survivors=%d winner=%d", report.Survivors, report.WinnerIndex)
	}
	if !report.Verifier.Skipped || verifierCalled != 0 {
		t.Fatalf("expected verifier skipped with 0 calls, skipped=%v calls=%d", report.Verifier.Skipped, verifierCalled)
	}
	if report.Applied {
		t.Fatalf("expected applied=false with 0 survivors")
	}

	// Verify worktrees completely torn down.
	if wtCount := countWorktrees(t, repoDir); wtCount != 1 {
		t.Fatalf("expected only 1 worktree (main repo) after teardown, got %d", wtCount)
	}
	entries, _ := os.ReadDir(tempBase)
	if len(entries) != 0 {
		t.Fatalf("expected empty tempBase after teardown, found %d entries", len(entries))
	}

	// Artifacts still persisted for inspection.
	for _, f := range []string{"summary.md", "verifier.json", "candidate-1.json", "candidate-2.json", "candidate-3.json", "candidate-1.patch"} {
		p := filepath.Join(artDir, f)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing artifact %s: %v", f, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("artifact %s perm = %o, want 0600", f, info.Mode().Perm())
		}
	}
}

func TestSingleSurvivorShortCircuit(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)
	tempBase := t.TempDir()
	artDir := filepath.Join(t.TempDir(), "artifacts")

	verifierCalled := 0
	CompleteVerifier = func(_ context.Context, _ sdk.Context, _, _, _ map[string]any) (json.RawMessage, error) {
		verifierCalled++
		return makeVerifierResp("A", "high", "should not run"), nil
	}
	SpawnCandidate = func(_ context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		if req.Index != 2 {
			return CandidateResult{ExitCode: 2, Error: "failed tests"}, nil
		}
		if err := os.WriteFile(filepath.Join(req.WorktreeDir, "app.go"), []byte("package app\n\nfunc Value() int { return 42 }\n"), 0o644); err != nil {
			return CandidateResult{}, err
		}
		return CandidateResult{ExitCode: 0, Trajectory: "updated Value to 42"}, nil
	}

	report, err := RunWithConfig(context.Background(), sdk.Context{}, Options{
		N:    3,
		Task: "return 42",
	}, RunConfig{
		Cwd:         repoDir,
		TempBaseDir: tempBase,
		ArtifactDir: artDir,
		Seed:        9,
	})
	if err != nil {
		t.Fatalf("RunWithConfig failed: %v", err)
	}
	if report.Survivors != 1 || report.WinnerIndex != 2 {
		t.Fatalf("expected 1 survivor (candidate 2), got survivors=%d winner=%d", report.Survivors, report.WinnerIndex)
	}
	if !report.Verifier.Skipped || verifierCalled != 0 {
		t.Fatalf("expected verifier skipped for 1 survivor, skipped=%v calls=%d", report.Verifier.Skipped, verifierCalled)
	}
	// Without --apply, parent repo remains clean at Value() == 1.
	got, _ := os.ReadFile(filepath.Join(repoDir, "app.go"))
	if !strings.Contains(string(got), "return 1") {
		t.Fatalf("parent repo modified despite --apply=false: %s", string(got))
	}
	if wtCount := countWorktrees(t, repoDir); wtCount != 1 {
		t.Fatalf("expected 1 worktree after teardown, got %d", wtCount)
	}
}

// ── 4. Multi-Candidate Pairwise Verifier + A/B Swap Bias Check + Apply ───────

func TestPairwiseVerifierRankingSwapBiasAndApply(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, baseHead := initTestRepo(t)
	tempBase := t.TempDir()
	localRoot := t.TempDir()
	LocalRoot = func(_ sdk.Context) (string, bool) {
		return localRoot, true
	}

	// Create 3 distinct candidates with identifiable quality markers + untracked new file + binary blob.
	// True ranking: candidate 2 (BEST_IMPL) > candidate 3 (OK_IMPL) > candidate 1 (WEAK_IMPL).
	SpawnCandidate = func(_ context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		var code, marker string
		switch req.Index {
		case 1:
			marker = "WEAK_IMPL"
			code = "package app\n\n// WEAK_IMPL\nfunc Value() int { return 10 }\n"
		case 2:
			marker = "BEST_IMPL"
			code = "package app\n\n// BEST_IMPL\nfunc Value() int { return 42 }\n"
			if err := os.WriteFile(filepath.Join(req.WorktreeDir, "helper.go"), []byte("package app\n\nfunc Helper() string { return \"ok\" }\n"), 0o644); err != nil {
				return CandidateResult{}, err
			}
			if err := os.WriteFile(filepath.Join(req.WorktreeDir, "data.bin"), []byte{0x00, 0x01, 0x02, 0xff, 0xfe}, 0o644); err != nil {
				return CandidateResult{}, err
			}
		case 3:
			marker = "OK_IMPL"
			code = "package app\n\n// OK_IMPL\nfunc Value() int { return 21 }\n"
		}
		if err := os.WriteFile(filepath.Join(req.WorktreeDir, "app.go"), []byte(code), 0o644); err != nil {
			return CandidateResult{}, err
		}
		return CandidateResult{
			AgentID:    fmt.Sprintf("agent-cand-%d", req.Index),
			ExitCode:   0,
			Trajectory: "implemented " + marker,
			Output:     "done: " + marker,
		}, nil
	}

	rankOf := func(section string) int {
		switch {
		case strings.Contains(section, "BEST_IMPL"):
			return 3
		case strings.Contains(section, "OK_IMPL"):
			return 2
		case strings.Contains(section, "WEAK_IMPL"):
			return 1
		default:
			return 0
		}
	}

	CompleteVerifier = func(_ context.Context, _ sdk.Context, _ map[string]any, req map[string]any, _ map[string]any) (json.RawMessage, error) {
		msgs := req["messages"].([]map[string]any)
		content := msgs[0]["content"].([]map[string]any)
		promptText := content[0]["text"].(string)

		aIdx := strings.Index(promptText, "# Candidate A")
		bIdx := strings.Index(promptText, "# Candidate B")
		if aIdx < 0 || bIdx < 0 || bIdx <= aIdx {
			return nil, errors.New("malformed verifier prompt")
		}
		secA := promptText[aIdx:bIdx]
		secB := promptText[bIdx:]

		rA := rankOf(secA)
		rB := rankOf(secB)
		if rA > rB {
			return makeVerifierResp("A", "high", "Slot A has stronger implementation"), nil
		}
		if rB > rA {
			return makeVerifierResp("B", "high", "Slot B has stronger implementation"), nil
		}
		return makeVerifierResp("TIE", "low", "equal"), nil
	}

	// Pick a seed where at least one pair is swapped to prove A/B slot de-biasing works.
	var chosenSeed int64 = 1
	for s := int64(1); s < 50; s++ {
		sched := buildPairSchedule([]int{1, 2, 3}, s, DefaultMaxPairs)
		for _, p := range sched {
			if p.swapped {
				chosenSeed = s
				break
			}
		}
		if chosenSeed == s {
			break
		}
	}

	report, err := RunWithConfig(context.Background(), sdk.Context{}, Options{
		N:                3,
		Apply:            true,
		VerifierThinking: "high",
		Task:             "return 42 with helper and binary asset",
	}, RunConfig{
		Cwd:         repoDir,
		TempBaseDir: tempBase,
		Seed:        chosenSeed,
	})
	if err != nil {
		t.Fatalf("RunWithConfig failed: %v", err)
	}
	if report.BaseHeadSHA != baseHead {
		t.Fatalf("baseHead mismatch: got %s want %s", report.BaseHeadSHA, baseHead)
	}
	if report.Survivors != 3 {
		t.Fatalf("expected 3 survivors, got %d", report.Survivors)
	}
	if len(report.Verifier.Matches) != 3 {
		t.Fatalf("expected 3 pairwise matches for K=3, got %d", len(report.Verifier.Matches))
	}
	sawSwapped := false
	for _, m := range report.Verifier.Matches {
		if m.Swapped {
			sawSwapped = true
		}
	}
	if !sawSwapped {
		t.Fatalf("expected at least one swapped A/B pair for seed %d", chosenSeed)
	}
	if report.WinnerIndex != 2 {
		t.Fatalf("expected candidate 2 to win, got %d (leaderboard: %+v)", report.WinnerIndex, report.Verifier.Leaderboard)
	}
	lb := report.Verifier.Leaderboard
	if len(lb) != 3 || lb[0].Index != 2 || lb[1].Index != 3 || lb[2].Index != 1 {
		t.Fatalf("unexpected leaderboard order: %+v", lb)
	}

	// Verify --apply succeeded cleanly on unchanged repo (including untracked helper.go + binary data.bin).
	if !report.Applied || report.ApplyRefused {
		t.Fatalf("expected applied=true refused=false, got applied=%v refused=%v msg=%q", report.Applied, report.ApplyRefused, report.ApplyMessage)
	}
	appBytes, err := os.ReadFile(filepath.Join(repoDir, "app.go"))
	if err != nil || !strings.Contains(string(appBytes), "BEST_IMPL") {
		t.Fatalf("expected BEST_IMPL applied to app.go, got %q err=%v", string(appBytes), err)
	}
	helperBytes, err := os.ReadFile(filepath.Join(repoDir, "helper.go"))
	if err != nil || !strings.Contains(string(helperBytes), "func Helper()") {
		t.Fatalf("expected untracked helper.go applied, got %q err=%v", string(helperBytes), err)
	}
	binBytes, err := os.ReadFile(filepath.Join(repoDir, "data.bin"))
	if err != nil || len(binBytes) != 5 || binBytes[3] != 0xff {
		t.Fatalf("expected binary data.bin applied verbatim, got %x err=%v", binBytes, err)
	}

	// Verify artifacts persisted under <localRoot>/best-of/<runID>.
	expectedDir := filepath.Join(localRoot, "best-of", report.RunID)
	if report.ArtifactDir != expectedDir {
		t.Fatalf("artifactDir = %q, want %q", report.ArtifactDir, expectedDir)
	}
	if _, err := os.Stat(filepath.Join(expectedDir, "summary.md")); err != nil {
		t.Fatalf("missing summary.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(expectedDir, "verifier.json")); err != nil {
		t.Fatalf("missing verifier.json: %v", err)
	}
	if wtCount := countWorktrees(t, repoDir); wtCount != 1 {
		t.Fatalf("expected 1 worktree after teardown, got %d", wtCount)
	}
}

// ── 5. --apply Refusal When Parent HEAD or Working Tree Changes Mid-Run ──────

func TestApplyRefusedWhenParentHeadMovesMidRun(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)
	tempBase := t.TempDir()
	artDir := filepath.Join(t.TempDir(), "artifacts")

	var movedOnce sync.Once
	SpawnCandidate = func(_ context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreeDir, "app.go"), []byte(fmt.Sprintf("package app\n\nfunc Value() int { return %d }\n", 100+req.Index)), 0o644); err != nil {
			return CandidateResult{}, err
		}
		movedOnce.Do(func() {
			_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Updated mid-run\n"), 0o644)
			mustGit(t, repoDir, "add", "README.md")
			mustGit(t, repoDir, "commit", "-m", "concurrent commit")
		})
		return CandidateResult{ExitCode: 0, Trajectory: "done"}, nil
	}
	CompleteVerifier = func(_ context.Context, _ sdk.Context, _, _, _ map[string]any) (json.RawMessage, error) {
		return makeVerifierResp("A", "high", "A wins"), nil
	}

	report, err := RunWithConfig(context.Background(), sdk.Context{}, Options{
		N:     2,
		Apply: true,
		Task:  "update Value()",
	}, RunConfig{
		Cwd:         repoDir,
		TempBaseDir: tempBase,
		ArtifactDir: artDir,
		Seed:        3,
	})
	if err != nil {
		t.Fatalf("RunWithConfig returned error: %v", err)
	}
	if report.Applied || !report.ApplyRefused {
		t.Fatalf("expected apply refused when HEAD moved, got applied=%v refused=%v msg=%q", report.Applied, report.ApplyRefused, report.ApplyMessage)
	}
	if !strings.Contains(report.ApplyMessage, "HEAD moved") || !strings.Contains(report.ApplyMessage, ".patch") {
		t.Fatalf("expected refusal message to mention HEAD moved and .patch path, got %q", report.ApplyMessage)
	}
	appBytes, _ := os.ReadFile(filepath.Join(repoDir, "app.go"))
	if !strings.Contains(string(appBytes), "return 1") {
		t.Fatalf("parent repo app.go was mutated despite apply refusal: %s", string(appBytes))
	}
}

func TestApplyRefusedWhenParentBecomesDirtyMidRun(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)
	tempBase := t.TempDir()
	artDir := filepath.Join(t.TempDir(), "artifacts")

	var dirtiedOnce sync.Once
	SpawnCandidate = func(_ context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreeDir, "app.go"), []byte("package app\n\nfunc Value() int { return 77 }\n"), 0o644); err != nil {
			return CandidateResult{}, err
		}
		dirtiedOnce.Do(func() {
			_ = os.WriteFile(filepath.Join(repoDir, "scratch.txt"), []byte("dirty mid-run\n"), 0o644)
		})
		return CandidateResult{ExitCode: 0, Trajectory: "done"}, nil
	}
	CompleteVerifier = func(_ context.Context, _ sdk.Context, _, _, _ map[string]any) (json.RawMessage, error) {
		return makeVerifierResp("A", "high", "A wins"), nil
	}

	report, err := RunWithConfig(context.Background(), sdk.Context{}, Options{
		N:     2,
		Apply: true,
		Task:  "update Value()",
	}, RunConfig{
		Cwd:         repoDir,
		TempBaseDir: tempBase,
		ArtifactDir: artDir,
		Seed:        5,
	})
	if err != nil {
		t.Fatalf("RunWithConfig returned error: %v", err)
	}
	if report.Applied || !report.ApplyRefused {
		t.Fatalf("expected apply refused on dirty tree, got applied=%v refused=%v msg=%q", report.Applied, report.ApplyRefused, report.ApplyMessage)
	}
	if !strings.Contains(report.ApplyMessage, "dirty") || !strings.Contains(report.ApplyMessage, ".patch") {
		t.Fatalf("expected dirty refusal referencing .patch, got %q", report.ApplyMessage)
	}
	appBytes, _ := os.ReadFile(filepath.Join(repoDir, "app.go"))
	if !strings.Contains(string(appBytes), "return 1") {
		t.Fatalf("parent app.go mutated despite dirty refusal: %s", string(appBytes))
	}
}

// ── 6. Cancellation & Lifecycle Cleanup ──────────────────────────────────────

func TestCancellationCleansUpAllWorktrees(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)
	tempBase := t.TempDir()

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var started atomic.Int32
	SpawnCandidate = func(goCtx context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		if started.Add(1) == 2 {
			cancel()
		}
		<-goCtx.Done()
		return CandidateResult{ExitCode: 1, Error: goCtx.Err().Error()}, goCtx.Err()
	}

	_, err := RunWithConfig(runCtx, sdk.Context{}, Options{
		N:    3,
		Task: "long task",
	}, RunConfig{
		Cwd:         repoDir,
		TempBaseDir: tempBase,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if wtCount := countWorktrees(t, repoDir); wtCount != 1 {
		t.Fatalf("expected 1 worktree after cancel teardown, got %d", wtCount)
	}
	entries, _ := os.ReadDir(tempBase)
	if len(entries) != 0 {
		t.Fatalf("expected empty tempBase after cancel teardown, found %d entries", len(entries))
	}
}

func TestLifecycleEndCancelsActiveBestOfCommand(t *testing.T) {
	resetBestOfHooks(t)
	repoDir, _ := initTestRepo(t)

	startedCh := make(chan struct{}, 2)
	SpawnCandidate = func(goCtx context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-goCtx.Done()
		return CandidateResult{ExitCode: 1, Error: goCtx.Err().Error()}, goCtx.Err()
	}

	ext := sdk.New("bestof-test")
	Register(ext)
	h := startBestOfHost(t, ext, "s-bestof-cancel", repoDir)

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		h.callCommand("best-of", "--n 2 slow task")
	}()

	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for best-of candidate to start")
	}

	// Trigger lifecycle.End for this session -> must cancel the active run cleanly.
	lifecycle.End("s-bestof-cancel")

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for /best-of command to exit after lifecycle.End")
	}

	if wtCount := countWorktrees(t, repoDir); wtCount != 1 {
		t.Fatalf("expected 1 worktree after lifecycle.End cancel, got %d", wtCount)
	}
}

// ── Minimal Fake Host for Slash Command Test ─────────────────────────────────

type testHost struct {
	t         *testing.T
	conn      net.Conn
	sessionID string
	cwd       string
	mu        sync.Mutex
	writeMu   sync.Mutex
	notifies  []string
	nextID    int
	pending   map[string]chan json.RawMessage
	runDone   chan error
	done      chan struct{}
}

type rawWireFrame struct {
	Type     string `json:"type"`
	ID       string `json:"id,omitempty"`
	Response *struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"response,omitempty"`
	Call *struct {
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	} `json:"call,omitempty"`
}

func startBestOfHost(t *testing.T, ext *sdk.Extension, sessionID, cwd string) *testHost {
	t.Helper()
	server, client := net.Pipe()
	h := &testHost{
		t:         t,
		conn:      server,
		sessionID: sessionID,
		cwd:       cwd,
		pending:   make(map[string]chan json.RawMessage),
		runDone:   make(chan error, 1),
		done:      make(chan struct{}),
	}
	go func() {
		h.runDone <- ext.RunWithConn(client)
		_ = client.Close()
	}()

	reg := h.readFrame()
	if reg.Type != "register" {
		t.Fatalf("expected register frame, got %q", reg.Type)
	}
	stateRaw, _ := json.Marshal(map[string]any{
		"hasUI":     true,
		"sessionId": sessionID,
	})
	h.writeFrame(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"cwd":   cwd,
			"mode":  "tui",
			"width": 100,
			"state": json.RawMessage(stateRaw),
		},
	})

	go h.serve()
	t.Cleanup(func() {
		h.writeFrame(map[string]any{"type": "shutdown"})
		_ = server.Close()
		<-h.done
		select {
		case <-h.runDone:
		case <-time.After(2 * time.Second):
		}
	})
	return h
}

func (h *testHost) readFrame() rawWireFrame {
	var hdr [4]byte
	if _, err := io.ReadFull(h.conn, hdr[:]); err != nil {
		return rawWireFrame{}
	}
	n := binary.BigEndian.Uint32(hdr[:])
	buf := make([]byte, n)
	if _, err := io.ReadFull(h.conn, buf); err != nil {
		return rawWireFrame{}
	}
	var f rawWireFrame
	_ = json.Unmarshal(buf, &f)
	return f
}

func (h *testHost) writeFrame(v any) {
	b, _ := json.Marshal(v)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_, _ = h.conn.Write(hdr[:])
	_, _ = h.conn.Write(b)
}

func (h *testHost) serve() {
	defer close(h.done)
	for {
		f := h.readFrame()
		if f.Type == "" {
			return
		}
		switch f.Type {
		case "response":
			h.mu.Lock()
			ch := h.pending[f.ID]
			delete(h.pending, f.ID)
			h.mu.Unlock()
			if ch != nil {
				var res json.RawMessage
				if f.Response != nil {
					res = f.Response.Result
				}
				ch <- res
			}
		case "call":
			if f.Call == nil {
				continue
			}
			var res any
			switch f.Call.Method {
			case "getSessionID", "getSessionId", "sessionId":
				res = map[string]any{"sessionId": h.sessionID}
			case "cwd":
				res = h.cwd
			case "ui.notify", "notify":
				var a map[string]any
				_ = json.Unmarshal(f.Call.Args, &a)
				if msg, ok := a["message"].(string); ok {
					h.mu.Lock()
					h.notifies = append(h.notifies, msg)
					h.mu.Unlock()
				}
				res = nil
			default:
				res = nil
			}
			rawRes, _ := json.Marshal(res)
			h.writeFrame(map[string]any{
				"type": "call_result",
				"id":   f.ID,
				"call_result": map[string]any{
					"result": json.RawMessage(rawRes),
				},
			})
		}
	}
}

func (h *testHost) callCommand(name, args string) {
	h.mu.Lock()
	h.nextID++
	id := fmt.Sprintf("cmd-%d", h.nextID)
	ch := make(chan json.RawMessage, 1)
	h.pending[id] = ch
	h.mu.Unlock()

	h.writeFrame(map[string]any{
		"type": "request",
		"id":   id,
		"request": map[string]any{
			"method": "command",
			"tool":   name,
			"args":   args,
		},
	})
	<-ch
}

func TestParseArgsPreservesTaskVerbatimAndValidatesThinking(t *testing.T) {
	opts, err := ParseArgs(`fix handling of the --apply flag and user's \d+ regex`)
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if opts.Apply {
		t.Fatalf("literal --apply inside task must not enable opts.Apply")
	}
	want := `fix handling of the --apply flag and user's \d+ regex`
	if opts.Task != want {
		t.Fatalf("opts.Task = %q, want %q", opts.Task, want)
	}

	if _, err := ParseArgs(`--thinking bogus do work`); err == nil {
		t.Fatalf("expected invalid --thinking to fail")
	}
	if _, err := ParseArgs(`--verifier-thinking bogus do work`); err == nil {
		t.Fatalf("expected invalid --verifier-thinking to fail")
	}
	opts2, err := ParseArgs(`--thinking high --verifier-thinking medium -- --model foo`)
	if err != nil {
		t.Fatalf("ParseArgs with -- separator: %v", err)
	}
	if opts2.Thinking != "high" || opts2.VerifierThinking != "medium" || opts2.Task != "--model foo" {
		t.Fatalf("unexpected opts2: %+v", opts2)
	}
}

func TestRunAllVerifierCallsFailDoesNotCrownWinnerOrApply(t *testing.T) {
	repoDir, _ := initTestRepo(t)
	origSpawn := SpawnCandidate
	origComplete := CompleteVerifier
	t.Cleanup(func() {
		SpawnCandidate = origSpawn
		CompleteVerifier = origComplete
	})

	SpawnCandidate = func(_ context.Context, _ sdk.Context, req CandidateRequest) (CandidateResult, error) {
		path := filepath.Join(req.WorktreeDir, "hello.txt")
		if err := os.WriteFile(path, []byte(fmt.Sprintf("cand %d\n", req.Index)), 0o644); err != nil {
			return CandidateResult{ExitCode: 1, Error: err.Error()}, err
		}
		return CandidateResult{AgentID: req.CandidateName, ExitCode: 0, Output: "done"}, nil
	}
	CompleteVerifier = func(_ context.Context, _ sdk.Context, _, _, _ map[string]any) (json.RawMessage, error) {
		return nil, errors.New("provider 503 unavailable")
	}

	report, err := RunWithConfig(context.Background(), sdk.Context{}, Options{
		N:     2,
		Apply: true,
		Task:  "update hello.txt",
	}, RunConfig{
		Seed:        7,
		Cwd:         repoDir,
		TempBaseDir: t.TempDir(),
		ArtifactDir: filepath.Join(t.TempDir(), "artifacts"),
	})
	if err != nil {
		t.Fatalf("RunWithConfig returned unexpected error: %v", err)
	}
	if !report.Verifier.Skipped {
		t.Fatalf("expected Verifier.Skipped=true when all verifier calls fail")
	}
	if report.WinnerIndex != 0 || report.Verifier.WinnerIndex != 0 {
		t.Fatalf("expected WinnerIndex=0 when all verifier calls fail, got report=%d verifier=%d", report.WinnerIndex, report.Verifier.WinnerIndex)
	}
	if report.Applied {
		t.Fatalf("expected Applied=false when all verifier calls fail")
	}
	// Parent repo must remain untouched (hello.txt must not have been created).
	if _, err := os.Stat(filepath.Join(repoDir, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("parent repo was modified despite all verifier failures: stat err=%v", err)
	}
}
