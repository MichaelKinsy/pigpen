package bestof

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	repoLocksMu sync.Mutex
	repoLocks   = map[string]*sync.Mutex{}
)

func lockRepo(repoRoot string) func() {
	key := filepath.Clean(repoRoot)
	repoLocksMu.Lock()
	mu := repoLocks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		repoLocks[key] = mu
	}
	repoLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// runGit executes git with explicit argv (never via a shell) in dir.
func runGit(ctx context.Context, dir string, extraEnv []string, stdin []byte, args ...string) (stdout, stderr string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.WaitDelay = 500 * time.Millisecond
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func formatGitError(op string, err error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return fmt.Errorf("%s: %s", op, msg)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// PreflightInfo holds verified repository state before candidate fan-out.
type PreflightInfo struct {
	RepoRoot    string
	BaseHeadSHA string
}

// PreflightCleanRepo verifies cwd is inside a git work tree, checks that
// `git status --porcelain` is completely clean, and records the base HEAD SHA.
func PreflightCleanRepo(ctx context.Context, cwd string) (PreflightInfo, error) {
	if strings.TrimSpace(cwd) == "" {
		return PreflightInfo{}, errors.New("/best-of requires a git repository working directory")
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return PreflightInfo{}, fmt.Errorf("/best-of: resolve cwd: %w", err)
	}
	insideOut, _, err := runGit(ctx, absCwd, nil, nil, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(insideOut) != "true" {
		return PreflightInfo{}, errors.New("/best-of requires a git repository (not inside a git work tree)")
	}
	rootOut, stderr, err := runGit(ctx, absCwd, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return PreflightInfo{}, formatGitError("git rev-parse --show-toplevel", err, stderr)
	}
	repoRoot := filepath.Clean(strings.TrimSpace(rootOut))
	if repoRoot == "" {
		return PreflightInfo{}, errors.New("/best-of: could not determine git repository root")
	}
	if resolved, err := filepath.EvalSymlinks(repoRoot); err == nil && resolved != "" {
		repoRoot = filepath.Clean(resolved)
	}

	headOut, stderr, err := runGit(ctx, repoRoot, nil, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return PreflightInfo{}, formatGitError("/best-of requires at least one commit (git rev-parse HEAD)", err, stderr)
	}
	baseHead := strings.TrimSpace(headOut)
	if baseHead == "" {
		return PreflightInfo{}, errors.New("/best-of: empty HEAD SHA")
	}

	statusOut, stderr, err := runGit(ctx, repoRoot, nil, nil, "status", "--porcelain")
	if err != nil {
		return PreflightInfo{}, formatGitError("git status --porcelain", err, stderr)
	}
	if strings.TrimSpace(statusOut) != "" {
		return PreflightInfo{}, errors.New("/best-of refuses to run on a dirty working tree; commit or stash your changes first")
	}
	// Prune any stale worktree metadata left by prior crashed processes.
	unlock := lockRepo(repoRoot)
	_, _, _ = runGit(ctx, repoRoot, nil, nil, "worktree", "prune")
	unlock()

	return PreflightInfo{
		RepoRoot:    repoRoot,
		BaseHeadSHA: baseHead,
	}, nil
}

// CandidateWorktree tracks one isolated detached git worktree.
type CandidateWorktree struct {
	RepoRoot    string
	WorktreeDir string
	BaseHeadSHA string
	cleanupOnce sync.Once
	cleanupErr  error
}

// CreateCandidateWorktree creates an isolated detached git worktree at baseHeadSHA
// under `<runTempRoot>/cand-<index>`.
func CreateCandidateWorktree(ctx context.Context, repoRoot, baseHeadSHA, runTempRoot string, index int) (*CandidateWorktree, error) {
	if err := os.MkdirAll(runTempRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create best-of temp dir: %w", err)
	}
	wtDir := filepath.Join(runTempRoot, fmt.Sprintf("cand-%d", index))
	// Run git worktree add under WithoutCancel so a mid-add cancellation cannot
	// leave half-registered worktree metadata; check ctx.Err() immediately after.
	addCtx, addCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer addCancel()
	unlock := lockRepo(repoRoot)
	_, stderr, err := runGit(addCtx, repoRoot, nil, nil, "worktree", "add", "--detach", "--", wtDir, baseHeadSHA)
	if err != nil {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, _, _ = runGit(cleanCtx, repoRoot, nil, nil, "worktree", "remove", "--force", "--force", "--", wtDir)
		_ = os.RemoveAll(wtDir)
		_, _, _ = runGit(cleanCtx, repoRoot, nil, nil, "worktree", "prune")
		cleanCancel()
		unlock()
		return nil, formatGitError(fmt.Sprintf("git worktree add cand-%d", index), err, stderr)
	}
	unlock()
	wt := &CandidateWorktree{
		RepoRoot:    repoRoot,
		WorktreeDir: wtDir,
		BaseHeadSHA: baseHeadSHA,
	}
	if ctx != nil && ctx.Err() != nil {
		_ = wt.Cleanup()
		return nil, ctx.Err()
	}
	return wt, nil
}

// Cleanup removes the detached git worktree forcefully and deletes its directory.
// Safe to call multiple times and even after context cancellation.
func (w *CandidateWorktree) Cleanup() error {
	if w == nil {
		return nil
	}
	w.cleanupOnce.Do(func() {
		bg, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if w.RepoRoot != "" && w.WorktreeDir != "" {
			unlock := lockRepo(w.RepoRoot)
			_, stderr, err := runGit(bg, w.RepoRoot, nil, nil, "worktree", "remove", "--force", "--force", "--", w.WorktreeDir)
			if err != nil {
				w.cleanupErr = formatGitError("git worktree remove --force", err, stderr)
			}
			if rmErr := os.RemoveAll(w.WorktreeDir); rmErr != nil && w.cleanupErr == nil {
				w.cleanupErr = rmErr
			}
			_, _, _ = runGit(bg, w.RepoRoot, nil, nil, "worktree", "prune")
			unlock()
		} else if w.WorktreeDir != "" {
			if err := os.RemoveAll(w.WorktreeDir); err != nil && w.cleanupErr == nil {
				w.cleanupErr = err
			}
		}
	})
	return w.cleanupErr
}

// CaptureDiff produces a binary-safe unified git diff from BaseHeadSHA to the
// current working tree inside w.WorktreeDir, including tracked edits, deletions,
// binary changes, commits made inside the worktree, and newly created untracked
// non-ignored files, using an ephemeral GIT_INDEX_FILE so the worktree's index
// is never mutated.
func (w *CandidateWorktree) CaptureDiff(ctx context.Context) (diffText string, files []string, err error) {
	if w == nil || w.WorktreeDir == "" {
		return "", nil, errors.New("nil candidate worktree")
	}
	idxDir := filepath.Dir(w.WorktreeDir)
	tmpIdx, err := os.CreateTemp(idxDir, "omp-bestof-idx-*")
	if err != nil {
		return "", nil, fmt.Errorf("create temp git index: %w", err)
	}
	idxPath := tmpIdx.Name()
	_ = tmpIdx.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := []string{"GIT_INDEX_FILE=" + idxPath}
	if _, stderr, err := runGit(ctx, w.WorktreeDir, env, nil, "read-tree", w.BaseHeadSHA); err != nil {
		return "", nil, formatGitError("git read-tree", err, stderr)
	}
	if _, stderr, err := runGit(ctx, w.WorktreeDir, env, nil, "add", "-A", "--", "."); err != nil {
		return "", nil, formatGitError("git add -A", err, stderr)
	}
	treeOut, stderr, err := runGit(ctx, w.WorktreeDir, env, nil, "write-tree")
	if err != nil {
		return "", nil, formatGitError("git write-tree", err, stderr)
	}
	currentTree := strings.TrimSpace(treeOut)

	baseTreeOut, stderr, err := runGit(ctx, w.WorktreeDir, nil, nil, "rev-parse", w.BaseHeadSHA+"^{tree}")
	if err != nil {
		return "", nil, formatGitError("git rev-parse base tree", err, stderr)
	}
	baseTree := strings.TrimSpace(baseTreeOut)
	if currentTree == "" || currentTree == baseTree {
		return "", nil, nil
	}

	diffOut, stderr, err := runGit(ctx, w.WorktreeDir, nil, nil, "diff-tree", "-p", "--binary", "--no-renames", baseTree, currentTree)
	if err != nil {
		return "", nil, formatGitError("git diff-tree", err, stderr)
	}
	if strings.TrimSpace(diffOut) == "" {
		return "", nil, nil
	}

	namesOut, _, _ := runGit(ctx, w.WorktreeDir, nil, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", baseTree, currentTree)
	var changed []string
	for _, line := range strings.Split(namesOut, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			changed = append(changed, line)
		}
	}
	sort.Strings(changed)
	return diffOut, changed, nil
}

// VerifyPatchReadable checks that patchText is a structurally valid git patch
// against baseHeadSHA using an ephemeral GIT_INDEX_FILE seeded from baseHeadSHA
// (`git read-tree <base>` + `git apply --cached --check --binary`), never
// depending on or mutating the live parent working tree.
func VerifyPatchReadable(ctx context.Context, repoRoot, baseHeadSHA, patchText string) error {
	if strings.TrimSpace(patchText) == "" {
		return errors.New("empty patch")
	}
	if !strings.HasSuffix(patchText, "\n") {
		patchText += "\n"
	}
	// Quick structural guard: must contain a git diff header.
	if !strings.Contains(patchText, "diff --git ") {
		return errors.New("unreadable patch: missing diff --git header")
	}
	if strings.TrimSpace(baseHeadSHA) == "" {
		_, stderr, err := runGit(ctx, repoRoot, nil, []byte(patchText), "apply", "--check", "--binary", "--whitespace=nowarn", "-")
		if err != nil {
			return formatGitError("unreadable or conflicting patch", err, stderr)
		}
		return nil
	}
	tmpIdx, err := os.CreateTemp("", "omp-bestof-verify-idx-*")
	if err != nil {
		return fmt.Errorf("create temp verify index: %w", err)
	}
	idxPath := tmpIdx.Name()
	_ = tmpIdx.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := []string{"GIT_INDEX_FILE=" + idxPath}
	if _, stderr, err := runGit(ctx, repoRoot, env, nil, "read-tree", baseHeadSHA); err != nil {
		return formatGitError("git read-tree for patch verify", err, stderr)
	}
	_, stderr, err := runGit(ctx, repoRoot, env, []byte(patchText), "apply", "--cached", "--check", "--binary", "--whitespace=nowarn", "-")
	if err != nil {
		return formatGitError("unreadable or conflicting patch", err, stderr)
	}
	return nil
}

// ApplyPatchIfUnchanged re-verifies under the per-repo lock that repoRoot's
// HEAD SHA still equals expectedHeadSHA and `git status --porcelain` is still
// completely clean. If either changed mid-run, it refuses without mutating the
// repository and returns refused=true. Otherwise it validates via `--check` and
// applies the patch cleanly.
func ApplyPatchIfUnchanged(ctx context.Context, repoRoot, expectedHeadSHA, patchText string) (applied bool, refused bool, msg string) {
	if strings.TrimSpace(patchText) == "" {
		return false, true, "winning patch is empty"
	}
	if !strings.HasSuffix(patchText, "\n") {
		patchText += "\n"
	}

	unlock := lockRepo(repoRoot)
	defer unlock()

	headOut, stderr, err := runGit(ctx, repoRoot, nil, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false, true, formatGitError("failed to re-check HEAD before apply", err, stderr).Error()
	}
	curHead := strings.TrimSpace(headOut)
	if curHead != expectedHeadSHA {
		return false, true, fmt.Sprintf("refused --apply: parent repo HEAD moved during run (preflight=%s, now=%s)", shortSHA(expectedHeadSHA), shortSHA(curHead))
	}

	statusOut, stderr, err := runGit(ctx, repoRoot, nil, nil, "status", "--porcelain")
	if err != nil {
		return false, true, formatGitError("failed to re-check git status before apply", err, stderr).Error()
	}
	if strings.TrimSpace(statusOut) != "" {
		return false, true, "refused --apply: parent working tree became dirty during run"
	}

	if _, stderr, err := runGit(ctx, repoRoot, nil, []byte(patchText), "apply", "--check", "--binary", "--whitespace=nowarn", "-"); err != nil {
		return false, true, formatGitError("refused --apply: patch failed git apply --check", err, stderr).Error()
	}
	applyCtx, applyCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer applyCancel()
	if _, stderr, err := runGit(applyCtx, repoRoot, nil, []byte(patchText), "apply", "--binary", "--whitespace=nowarn", "-"); err != nil {
		return false, true, formatGitError("git apply failed", err, stderr).Error()
	}
	return true, false, "applied winning patch cleanly to working tree"
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
