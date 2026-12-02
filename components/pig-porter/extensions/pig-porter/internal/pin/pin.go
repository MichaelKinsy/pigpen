// Package pin manages a local content-verified cache of pinned upstream
// reference binaries outside auto-updating tool caches, plus deterministic
// CLI/help surface diffing across upstream versions.
package pin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/sandbox"
)

const (
	// EnvRefDir overrides the default pinned reference cache directory.
	EnvRefDir = "PORTER_REF_DIR"

	defaultCommandTimeout = 15 * time.Second
	defaultWaitDelay      = 5 * time.Second
	manifestFileName      = "manifest.json"
)

// Manifest records metadata and cryptographic integrity for one pinned binary.
type Manifest struct {
	Name          string    `json:"name"`
	Version       string    `json:"version"`
	SourcePath    string    `json:"sourcePath"`
	BinaryPath    string    `json:"binaryPath"`
	SHA256        string    `json:"sha256"`
	PinnedAt      time.Time `json:"pinnedAt"`
	VersionOutput string    `json:"versionOutput,omitempty"`
}

// PinOptions configures pinning an upstream binary into the local cache.
type PinOptions struct {
	// CacheDir overrides the cache root; if empty, ResolveCacheDir("") is used.
	CacheDir string
	// Name is the tool identifier (e.g. "omp", "codex", "claude").
	Name string
	// Version is the pinned version string (e.g. "19.1.1").
	Version string
	// SourcePath is the path to the executable to copy into the cache.
	SourcePath string
	// VersionCmd optionally runs arguments against the pinned binary (e.g. ["--version"])
	// and requires the combined output to contain Version.
	VersionCmd []string
	// Timeout bounds VersionCmd execution (defaults to 15s).
	Timeout time.Duration
	// Context optionally cancels VersionCmd execution when aborted by the host.
	Context context.Context
}

// ProbeDiff holds the result of running one deterministic probe command against two binaries.
type ProbeDiff struct {
	Args        []string `json:"args"`
	OldExitCode int      `json:"oldExitCode"`
	NewExitCode int      `json:"newExitCode"`
	OldOutput   string   `json:"oldOutput"`
	NewOutput   string   `json:"newOutput"`
	Changed     bool     `json:"changed"`
	UnifiedDiff string   `json:"unifiedDiff,omitempty"`
}

// VersionDiff summarizes surface changes between two upstream binary versions.
type VersionDiff struct {
	OldBin     string      `json:"oldBin"`
	NewBin     string      `json:"newBin"`
	Probes     []ProbeDiff `json:"probes"`
	HasChanges bool        `json:"hasChanges"`
}

// Summary formats a concise human-readable diff report across all probes.
func (d *VersionDiff) Summary() string {
	if d == nil {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Version diff: %s -> %s (changed=%t)\n", d.OldBin, d.NewBin, d.HasChanges)
	for _, p := range d.Probes {
		cmdStr := strings.Join(p.Args, " ")
		if !p.Changed {
			fmt.Fprintf(&sb, "  [%s] unchanged (exit %d)\n", cmdStr, p.NewExitCode)
			continue
		}
		fmt.Fprintf(&sb, "  [%s] CHANGED (exit %d -> %d)\n", cmdStr, p.OldExitCode, p.NewExitCode)
		if p.UnifiedDiff != "" {
			sb.WriteString(p.UnifiedDiff)
			if !strings.HasSuffix(p.UnifiedDiff, "\n") {
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

// DefaultCacheDir returns the default pinned reference cache root:
// $PORTER_REF_DIR if set, otherwise ~/.local/share/pig-porter/refs.
func DefaultCacheDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv(EnvRefDir)); env != "" {
		return filepath.Abs(env)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".local", "share", "pig-porter", "refs"), nil
}

// ResolveCacheDir returns cacheDir if non-empty, otherwise DefaultCacheDir().
func ResolveCacheDir(cacheDir string) (string, error) {
	if strings.TrimSpace(cacheDir) != "" {
		return filepath.Abs(cacheDir)
	}
	return DefaultCacheDir()
}

// Pin copies opts.SourcePath into the local pin cache atomically, computes SHA256,
// optionally verifies VersionCmd output contains opts.Version, and writes manifest.json atomically.
func Pin(opts PinOptions) (*Manifest, error) {
	if err := validateSegment("name", opts.Name); err != nil {
		return nil, err
	}
	if err := validateSegment("version", opts.Version); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.SourcePath) == "" {
		return nil, errors.New("pin: sourcePath is required")
	}
	srcAbs, err := filepath.Abs(opts.SourcePath)
	if err != nil {
		return nil, fmt.Errorf("pin: resolve sourcePath: %w", err)
	}
	info, err := os.Stat(srcAbs)
	if err != nil {
		return nil, fmt.Errorf("pin: stat source binary %s: %w", srcAbs, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("pin: sourcePath %s is a directory", srcAbs)
	}

	root, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return nil, fmt.Errorf("pin: %w", err)
	}
	destDir := filepath.Join(root, opts.Name, opts.Version)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, fmt.Errorf("pin: create cache dir %s: %w", destDir, err)
	}

	destBin := filepath.Join(destDir, opts.Name)
	tmpPath, digest, err := stageFileTemp(srcAbs, destDir, 0o755)
	if err != nil {
		return nil, fmt.Errorf("pin: stage binary: %w", err)
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	var versionOut string
	if len(opts.VersionCmd) > 0 {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = defaultCommandTimeout
		}
		out, exitCode, runErr := runProbe(opts.Context, tmpPath, opts.VersionCmd, timeout)
		if runErr != nil {
			return nil, fmt.Errorf("pin: version probe %v failed (exit %d): %w (output: %q)", opts.VersionCmd, exitCode, runErr, strings.TrimSpace(out))
		}
		if exitCode != 0 {
			return nil, fmt.Errorf("pin: version probe %v exited with %d (output: %q)", opts.VersionCmd, exitCode, strings.TrimSpace(out))
		}
		versionOut = strings.TrimSpace(out)
		if !strings.Contains(versionOut, opts.Version) {
			return nil, fmt.Errorf("pin: version mismatch: expected output of %v to contain %q, got %q", opts.VersionCmd, opts.Version, versionOut)
		}
	}

	if err := os.Rename(tmpPath, destBin); err != nil {
		return nil, fmt.Errorf("pin: install binary %s: %w", destBin, err)
	}
	cleanupTmp = false
	manifest := &Manifest{
		Name:          opts.Name,
		Version:       opts.Version,
		SourcePath:    srcAbs,
		BinaryPath:    destBin,
		SHA256:        digest,
		PinnedAt:      time.Now().UTC(),
		VersionOutput: versionOut,
	}

	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("pin: marshal manifest: %w", err)
	}
	raw = append(raw, '\n')

	manifestPath := filepath.Join(destDir, manifestFileName)
	if err := writeFileAtomic(manifestPath, raw, 0o644); err != nil {
		return nil, fmt.Errorf("pin: write manifest: %w", err)
	}

	return manifest, nil
}

// Resolve locates a pinned binary in cacheDir and verifies that its SHA256 on disk
// matches manifest.json, failing loudly on missing, corrupted, or tampered binaries.
func Resolve(cacheDir, name, version string) (*Manifest, error) {
	if err := validateSegment("name", name); err != nil {
		return nil, err
	}
	if err := validateSegment("version", version); err != nil {
		return nil, err
	}
	root, err := ResolveCacheDir(cacheDir)
	if err != nil {
		return nil, fmt.Errorf("resolve: %w", err)
	}
	destDir := filepath.Join(root, name, version)
	manifestPath := filepath.Join(destDir, manifestFileName)

	manifest, err := readManifest(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("resolve %s@%s: %w", name, version, err)
	}
	if manifest.SHA256 == "" {
		return nil, fmt.Errorf("resolve %s@%s: manifest missing sha256", name, version)
	}

	binPath := filepath.Join(destDir, name)
	manifest.BinaryPath = binPath
	actual, err := hashFileSHA256(binPath)
	if err != nil {
		return nil, fmt.Errorf("resolve %s@%s: hash binary %s: %w", name, version, binPath, err)
	}
	if !strings.EqualFold(actual, manifest.SHA256) {
		return nil, fmt.Errorf("resolve %s@%s: sha256 mismatch for %s: manifest=%s disk=%s", name, version, binPath, manifest.SHA256, actual)
	}
	return manifest, nil
}

// List returns all pinned manifests under cacheDir sorted by Name, then Version.
func List(cacheDir string) ([]*Manifest, error) {
	root, err := ResolveCacheDir(cacheDir)
	if err != nil {
		return nil, fmt.Errorf("list pins: %w", err)
	}
	nameEntries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list pins %s: %w", root, err)
	}

	var manifests []*Manifest
	for _, ne := range nameEntries {
		if !ne.IsDir() {
			continue
		}
		nameDir := filepath.Join(root, ne.Name())
		verEntries, err := os.ReadDir(nameDir)
		if err != nil {
			return nil, fmt.Errorf("list pins %s: %w", nameDir, err)
		}
		for _, ve := range verEntries {
			if !ve.IsDir() {
				continue
			}
			mPath := filepath.Join(nameDir, ve.Name(), manifestFileName)
			if _, statErr := os.Stat(mPath); errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			m, err := readManifest(mPath)
			if err != nil {
				return nil, fmt.Errorf("list pins %s: %w", mPath, err)
			}
			manifests = append(manifests, m)
		}
	}

	sort.Slice(manifests, func(i, j int) bool {
		if manifests[i].Name != manifests[j].Name {
			return manifests[i].Name < manifests[j].Name
		}
		return manifests[i].Version < manifests[j].Version
	})
	return manifests, nil
}

// DiffVersions runs deterministic probe commands against oldBin and newBin and
// returns per-probe unified line diffs showing CLI/help surface changes.
func DiffVersions(oldBin, newBin string, probeArgs [][]string, timeout time.Duration) (*VersionDiff, error) {
	return DiffVersionsContext(context.Background(), oldBin, newBin, probeArgs, timeout)
}

// DiffVersionsContext is like DiffVersions but cancels running probes when ctx ends.
func DiffVersionsContext(ctx context.Context, oldBin, newBin string, probeArgs [][]string, timeout time.Duration) (*VersionDiff, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(oldBin) == "" || strings.TrimSpace(newBin) == "" {
		return nil, errors.New("diff versions: oldBin and newBin are required")
	}
	if len(probeArgs) == 0 {
		probeArgs = [][]string{{"--version"}, {"--help"}}
	}
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}

	diff := &VersionDiff{
		OldBin: oldBin,
		NewBin: newBin,
		Probes: make([]ProbeDiff, 0, len(probeArgs)),
	}

	for _, args := range probeArgs {
		oldOut, oldCode, oldErr := runProbe(ctx, oldBin, args, timeout)
		if oldErr != nil {
			return nil, fmt.Errorf("diff versions: run oldBin %s %v: %w", oldBin, args, oldErr)
		}
		newOut, newCode, newErr := runProbe(ctx, newBin, args, timeout)
		if newErr != nil {
			return nil, fmt.Errorf("diff versions: run newBin %s %v: %w", newBin, args, newErr)
		}
		oldNorm := normalizeNewlines(oldOut)
		newNorm := normalizeNewlines(newOut)
		changed := oldCode != newCode || oldNorm != newNorm

		pd := ProbeDiff{
			Args:        append([]string(nil), args...),
			OldExitCode: oldCode,
			NewExitCode: newCode,
			OldOutput:   oldNorm,
			NewOutput:   newNorm,
			Changed:     changed,
		}
		if oldNorm != newNorm {
			pd.UnifiedDiff = unifiedDiff("old", "new", oldNorm, newNorm, 3)
		}
		if changed {
			diff.HasChanges = true
		}
		diff.Probes = append(diff.Probes, pd)
	}

	return diff, nil
}

func validateSegment(field, val string) error {
	if strings.TrimSpace(val) == "" {
		return fmt.Errorf("pin: %s must be non-empty", field)
	}
	if val == "." || val == ".." || strings.ContainsAny(val, `/\`) || strings.Contains(val, "..") {
		return fmt.Errorf("pin: invalid %s %q", field, val)
	}
	return nil
}

func readManifest(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &m, nil
}

func stageFileTemp(src, destDir string, mode os.FileMode) (string, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", "", err
	}
	defer in.Close()

	pattern := ".pin-bin-*" + filepath.Ext(src)
	tmp, err := os.CreateTemp(destDir, pattern)
	if err != nil {
		return "", "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), in); err != nil {
		_ = tmp.Close()
		return "", "", err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return "", "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", "", err
	}
	if err := tmp.Close(); err != nil {
		return "", "", err
	}
	cleanup = false
	return tmpPath, hex.EncodeToString(hasher.Sum(nil)), nil
}

func writeFileAtomic(dst string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".pin-manifest-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// runProbe executes bin with args inside an isolated sandbox (CleanEnv + process-group kill)
// under a bounded timeout. Non-zero exit codes are returned in exitCode with err == nil;
// start/timeout errors return non-nil err.
func runProbe(ctx context.Context, bin string, args []string, timeout time.Duration) (output string, exitCode int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tmpRoot, err := os.MkdirTemp("", "porter-probe-*")
	if err != nil {
		return "", -1, fmt.Errorf("create probe sandbox root: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	sb, err := sandbox.New(tmpRoot, "probe")
	if err != nil {
		return "", -1, fmt.Errorf("create probe sandbox: %w", err)
	}

	out, runErr := sb.RunCmd(ctx, bin, args, sb.CleanEnv("", nil), timeout)
	combined := out.Stdout + out.Stderr
	if out.TimedOut {
		return combined, -1, fmt.Errorf("command timed out after %s", timeout)
	}
	if runErr != nil {
		return combined, out.ExitCode, runErr
	}
	return combined, out.ExitCode, nil
}
func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func computeLineOps(a, b []string) []diffOp {
	// Trim common prefix and suffix to keep DP matrix small.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	aMid := a[prefix : len(a)-suffix]
	bMid := b[prefix : len(b)-suffix]

	var ops []diffOp
	for i := range prefix {
		ops = append(ops, diffOp{kind: ' ', text: a[i]})
	}

	m, n := len(aMid), len(bMid)
	// Guard memory on extreme inputs (> 4M cells): emit direct delete+insert block.
	if m*n > 4_000_000 {
		for _, line := range aMid {
			ops = append(ops, diffOp{kind: '-', text: line})
		}
		for _, line := range bMid {
			ops = append(ops, diffOp{kind: '+', text: line})
		}
	} else {
		dp := make([]int, (m+1)*(n+1))
		stride := n + 1
		for i := m - 1; i >= 0; i-- {
			row := i * stride
			nextRow := (i + 1) * stride
			for j := n - 1; j >= 0; j-- {
				if aMid[i] == bMid[j] {
					dp[row+j] = dp[nextRow+j+1] + 1
				} else if dp[nextRow+j] >= dp[row+j+1] {
					dp[row+j] = dp[nextRow+j]
				} else {
					dp[row+j] = dp[row+j+1]
				}
			}
		}

		i, j := 0, 0
		for i < m && j < n {
			if aMid[i] == bMid[j] {
				ops = append(ops, diffOp{kind: ' ', text: aMid[i]})
				i++
				j++
			} else if dp[(i+1)*stride+j] >= dp[i*stride+j+1] {
				ops = append(ops, diffOp{kind: '-', text: aMid[i]})
				i++
			} else {
				ops = append(ops, diffOp{kind: '+', text: bMid[j]})
				j++
			}
		}
		for ; i < m; i++ {
			ops = append(ops, diffOp{kind: '-', text: aMid[i]})
		}
		for ; j < n; j++ {
			ops = append(ops, diffOp{kind: '+', text: bMid[j]})
		}
	}

	for i := len(a) - suffix; i < len(a); i++ {
		ops = append(ops, diffOp{kind: ' ', text: a[i]})
	}
	return ops
}

func unifiedDiff(oldLabel, newLabel, oldText, newText string, contextLines int) string {
	a := splitLines(oldText)
	b := splitLines(newText)
	ops := computeLineOps(a, b)

	// Locate indices of changed ops.
	var changeIdx []int
	for i, op := range ops {
		if op.kind != ' ' {
			changeIdx = append(changeIdx, i)
		}
	}
	if len(changeIdx) == 0 {
		return ""
	}

	type hunkRange struct{ start, end int }
	var hunks []hunkRange
	for _, idx := range changeIdx {
		s := idx - contextLines
		if s < 0 {
			s = 0
		}
		e := idx + contextLines + 1
		if e > len(ops) {
			e = len(ops)
		}
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end {
			if e > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = e
			}
		} else {
			hunks = append(hunks, hunkRange{start: s, end: e})
		}
	}

	// Precompute 1-based old/new line numbers before each op index.
	oldLine := make([]int, len(ops)+1)
	newLine := make([]int, len(ops)+1)
	ol, nl := 1, 1
	for i, op := range ops {
		oldLine[i] = ol
		newLine[i] = nl
		switch op.kind {
		case ' ':
			ol++
			nl++
		case '-':
			ol++
		case '+':
			nl++
		}
	}
	oldLine[len(ops)] = ol
	newLine[len(ops)] = nl

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", oldLabel, newLabel)
	for _, h := range hunks {
		oCount, nCount := 0, 0
		for i := h.start; i < h.end; i++ {
			switch ops[i].kind {
			case ' ':
				oCount++
				nCount++
			case '-':
				oCount++
			case '+':
				nCount++
			}
		}
		oStart := oldLine[h.start]
		nStart := newLine[h.start]
		if oCount == 0 {
			oStart--
		}
		if nCount == 0 {
			nStart--
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oStart, oCount, nStart, nCount)
		for i := h.start; i < h.end; i++ {
			sb.WriteByte(ops[i].kind)
			sb.WriteString(ops[i].text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}
