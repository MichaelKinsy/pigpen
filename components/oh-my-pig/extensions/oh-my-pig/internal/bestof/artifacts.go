package bestof

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// resolveArtifactDir returns `<localRoot>/best-of/<runID>` when LocalRoot is
// wired and returns a directory, falling back to `<tempDir>/omp-best-of/<runID>`.
func resolveArtifactDir(ctx sdk.Context, runID string) string {
	if LocalRoot != nil {
		if root, ok := LocalRoot(ctx); ok && strings.TrimSpace(root) != "" {
			return filepath.Join(root, "best-of", runID)
		}
	}
	if dir, err := os.MkdirTemp("", "omp-best-of-"+runID+"-*"); err == nil {
		return dir
	}
	return filepath.Join(os.TempDir(), "omp-best-of", runID)
}

// writeFileExclusive writes data to path with O_CREATE|O_EXCL|O_WRONLY (0600) so
// symlinks are never followed and existing files are never clobbered.
func writeFileExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// persistArtifacts writes inspectable artifacts under artifactDir with 0600 permissions:
//   - candidate-<i>.patch
//   - candidate-<i>.json
//   - verifier.json
//   - summary.md
func persistArtifacts(artifactDir string, report *RunReport) error {
	if artifactDir == "" || report == nil {
		return nil
	}
	if err := os.MkdirAll(artifactDir, 0o700); err != nil {
		return fmt.Errorf("create best-of artifact dir: %w", err)
	}
	report.ArtifactDir = artifactDir

	for i := range report.Candidates {
		c := &report.Candidates[i]
		patchName := fmt.Sprintf("candidate-%d.patch", c.Index)
		patchPath := filepath.Join(artifactDir, patchName)
		if err := writeFileExclusive(patchPath, []byte(c.Diff)); err != nil {
			return fmt.Errorf("write %s: %w", patchName, err)
		}
		c.PatchFile = patchPath

		metaName := fmt.Sprintf("candidate-%d.json", c.Index)
		metaPath := filepath.Join(artifactDir, metaName)
		c.MetaFile = metaPath
		metaBytes, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal %s: %w", metaName, err)
		}
		if err := writeFileExclusive(metaPath, append(metaBytes, '\n')); err != nil {
			return fmt.Errorf("write %s: %w", metaName, err)
		}
	}

	// Propagate persisted patch paths onto leaderboard entries.
	patchByIdx := make(map[int]string, len(report.Candidates))
	for _, c := range report.Candidates {
		patchByIdx[c.Index] = c.PatchFile
	}
	for i := range report.Verifier.Leaderboard {
		if p, ok := patchByIdx[report.Verifier.Leaderboard[i].Index]; ok {
			report.Verifier.Leaderboard[i].PatchFile = p
		}
	}

	verifierPath := filepath.Join(artifactDir, "verifier.json")
	verifierBytes, err := json.MarshalIndent(report.Verifier, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal verifier.json: %w", err)
	}
	if err := writeFileExclusive(verifierPath, append(verifierBytes, '\n')); err != nil {
		return fmt.Errorf("write verifier.json: %w", err)
	}
	report.VerifierFile = verifierPath

	summaryPath := filepath.Join(artifactDir, "summary.md")
	summaryMD := RenderSummaryMarkdown(report)
	if err := writeFileExclusive(summaryPath, []byte(summaryMD)); err != nil {
		return fmt.Errorf("write summary.md: %w", err)
	}
	report.SummaryFile = summaryPath
	return nil
}

// RenderSummaryMarkdown formats a concise, human-readable Markdown summary of a
// `/best-of` run including candidate status, leaderboard, pairwise rationales,
// and artifact paths.
func RenderSummaryMarkdown(r *RunReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Best-of-%d Run `%s`\n\n", r.Options.N, r.RunID)
	fmt.Fprintf(&b, "- **Task**: %s\n", strings.TrimSpace(r.Task))
	fmt.Fprintf(&b, "- **Repo**: `%s`\n", r.RepoRoot)
	fmt.Fprintf(&b, "- **Base HEAD**: `%s`\n", r.BaseHeadSHA)
	fmt.Fprintf(&b, "- **Survivors**: %d / %d\n", r.Survivors, len(r.Candidates))
	if r.WinnerIndex > 0 {
		fmt.Fprintf(&b, "- **Winner**: candidate-%d\n", r.WinnerIndex)
	} else {
		b.WriteString("- **Winner**: none\n")
	}
	if r.Options.Apply {
		if r.Applied {
			fmt.Fprintf(&b, "- **Apply**: applied (%s)\n", r.ApplyMessage)
		} else {
			fmt.Fprintf(&b, "- **Apply**: not applied (%s)\n", r.ApplyMessage)
		}
	} else {
		b.WriteString("- **Apply**: skipped (`--apply` not passed)\n")
	}
	if r.ArtifactDir != "" {
		fmt.Fprintf(&b, "- **Artifacts**: `%s`\n", r.ArtifactDir)
	}

	b.WriteString("\n## Candidates\n\n")
	b.WriteString("| Candidate | Status | Exit | Diff Bytes | Files | Patch |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, c := range r.Candidates {
		status := "survived"
		if !c.Survived {
			status = "excluded: " + c.ExclusionReason
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | `%s` |\n",
			c.CandidateID, status, c.Result.ExitCode, c.DiffBytes, len(c.DiffFiles), c.PatchFile)
	}

	if len(r.Verifier.Leaderboard) > 0 {
		b.WriteString("\n## Leaderboard\n\n")
		b.WriteString("| Rank | Candidate | W-L-T | Score | Win Rate | Patch |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, row := range r.Verifier.Leaderboard {
			fmt.Fprintf(&b, "| %d | %s | %d-%d-%d | %.1f | %.0f%% | `%s` |\n",
				row.Rank, row.CandidateID, row.Wins, row.Losses, row.Ties, row.Score, row.WinRate*100, row.PatchFile)
		}
	}

	if r.Verifier.Skipped {
		fmt.Fprintf(&b, "\n## Verifier\n\nSkipped: %s\n", r.Verifier.SkipReason)
	} else if len(r.Verifier.Matches) > 0 {
		b.WriteString("\n## Pairwise Matches\n\n")
		for _, m := range r.Verifier.Matches {
			winnerLabel := "TIE"
			if m.Winner > 0 {
				winnerLabel = fmt.Sprintf("candidate-%d (slot %s)", m.Winner, m.SlotWinner)
			}
			swapNote := ""
			if m.Swapped {
				swapNote = " [swapped]"
			}
			fmt.Fprintf(&b, "- **Match %d**: A=`candidate-%d` vs B=`candidate-%d`%s → **%s**",
				m.MatchIndex, m.CandidateA, m.CandidateB, swapNote, winnerLabel)
			if m.Confidence != "" {
				fmt.Fprintf(&b, " (%s)", m.Confidence)
			}
			if m.Rationale != "" {
				fmt.Fprintf(&b, ": %s", strings.TrimSpace(m.Rationale))
			}
			if m.Error != "" {
				fmt.Fprintf(&b, " [error: %s]", m.Error)
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}
