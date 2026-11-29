package pin

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeFakeBinary writes a tiny cross-platform executable script (.sh on Unix, .cmd on Windows)
// that outputs versionOut for --version and helpOut for --help.
func writeFakeBinary(t *testing.T, dir, name, versionOut, helpOut string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, name+".cmd")
		var sb strings.Builder
		sb.WriteString("@echo off\r\n")
		sb.WriteString("if \"%~1\"==\"--version\" (\r\n")
		for _, line := range strings.Split(strings.TrimSuffix(versionOut, "\n"), "\n") {
			fmt.Fprintf(&sb, "  echo %s\r\n", line)
		}
		sb.WriteString("  exit /b 0\r\n")
		sb.WriteString(")\r\n")
		sb.WriteString("if \"%~1\"==\"--help\" (\r\n")
		for _, line := range strings.Split(strings.TrimSuffix(helpOut, "\n"), "\n") {
			fmt.Fprintf(&sb, "  echo %s\r\n", line)
		}
		sb.WriteString("  exit /b 0\r\n")
		sb.WriteString(")\r\n")
		sb.WriteString("echo unknown arg %1\r\n")
		sb.WriteString("exit /b 2\r\n")
		if err := os.WriteFile(p, []byte(sb.String()), 0o755); err != nil {
			t.Fatalf("write fake cmd %s: %v", p, err)
		}
		return p
	}

	p := filepath.Join(dir, name)
	script := fmt.Sprintf(`#!/bin/sh
case "$1" in
  --version)
    cat <<'EOF'
%s
EOF
    exit 0
    ;;
  --help)
    cat <<'EOF'
%s
EOF
    exit 0
    ;;
  *)
    echo "unknown arg: $1" >&2
    exit 2
    ;;
esac
`, strings.TrimSuffix(versionOut, "\n"), strings.TrimSuffix(helpOut, "\n"))

	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake script %s: %v", p, err)
	}
	return p
}

func TestPinResolveAndTamperDetection(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()

	srcBin := writeFakeBinary(t, srcDir, "omp", "omp 19.1.1", "Usage: omp [options]\n  -p  print mode")

	m, err := Pin(PinOptions{
		CacheDir:   cacheDir,
		Name:       "omp",
		Version:    "19.1.1",
		SourcePath: srcBin,
		VersionCmd: []string{"--version"},
		Timeout:    5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if m.Name != "omp" || m.Version != "19.1.1" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if m.SHA256 == "" || len(m.SHA256) != 64 {
		t.Fatalf("unexpected sha256: %q", m.SHA256)
	}
	if !strings.Contains(m.VersionOutput, "19.1.1") {
		t.Fatalf("unexpected version output: %q", m.VersionOutput)
	}

	// Remove source binary to prove pinned binary is completely self-contained.
	if err := os.Remove(srcBin); err != nil {
		t.Fatalf("remove source: %v", err)
	}

	resolved, err := Resolve(cacheDir, "omp", "19.1.1")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.SHA256 != m.SHA256 || resolved.BinaryPath != m.BinaryPath {
		t.Fatalf("resolved manifest mismatch: got %+v want %+v", resolved, m)
	}

	// Tamper with pinned binary on disk -> Resolve MUST fail loudly.
	if err := os.WriteFile(resolved.BinaryPath, []byte("tampered-bytes"), 0o755); err != nil {
		t.Fatalf("tamper binary: %v", err)
	}
	if _, err := Resolve(cacheDir, "omp", "19.1.1"); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error after tampering, got: %v", err)
	}
}

func TestPinVersionMismatchRefused(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()

	srcBin := writeFakeBinary(t, srcDir, "omp", "omp 19.3.0", "Usage: omp")
	_, err := Pin(PinOptions{
		CacheDir:   cacheDir,
		Name:       "omp",
		Version:    "19.1.1",
		SourcePath: srcBin,
		VersionCmd: []string{"--version"},
	})
	if err == nil || !strings.Contains(err.Error(), "version mismatch") {
		t.Fatalf("expected version mismatch error, got: %v", err)
	}

	// Ensure neither binary nor manifest was left behind.
	if _, statErr := os.Stat(filepath.Join(cacheDir, "omp", "19.1.1", "omp")); !os.IsNotExist(statErr) {
		t.Fatalf("expected failed pin binary to be absent, statErr=%v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(cacheDir, "omp", "19.1.1", "manifest.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected failed pin manifest to be absent, statErr=%v", statErr)
	}
}

func TestListSortedAndEnvOverride(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	t.Setenv(EnvRefDir, cacheDir)

	// Empty / non-existent cache lists cleanly.
	got, err := List(filepath.Join(cacheDir, "missing"))
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty list on missing dir, got=%v err=%v", got, err)
	}

	bins := []struct{ name, ver string }{
		{"omp", "19.3.0"},
		{"codex", "0.5.0"},
		{"omp", "19.1.1"},
	}
	for _, b := range bins {
		src := writeFakeBinary(t, srcDir, b.name+"-"+b.ver, b.name+" "+b.ver, "help")
		if _, err := Pin(PinOptions{
			// Leave CacheDir empty to verify PORTER_REF_DIR env override.
			Name:       b.name,
			Version:    b.ver,
			SourcePath: src,
			VersionCmd: []string{"--version"},
		}); err != nil {
			t.Fatalf("Pin %s@%s: %v", b.name, b.ver, err)
		}
	}

	list, err := List("")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 manifests, got %d", len(list))
	}
	wantOrder := []string{"codex@0.5.0", "omp@19.1.1", "omp@19.3.0"}
	for i, want := range wantOrder {
		gotID := list[i].Name + "@" + list[i].Version
		if gotID != want {
			t.Fatalf("list[%d] = %q, want %q", i, gotID, want)
		}
	}
}

func TestDiffVersions(t *testing.T) {
	dir := t.TempDir()
	oldBin := writeFakeBinary(t, dir, "omp-old",
		"omp 19.1.1",
		"Usage: omp [flags]\n  -p, --print       print mode\n  --old-flag        deprecated flag")
	newBin := writeFakeBinary(t, dir, "omp-new",
		"omp 19.3.0",
		"Usage: omp [flags]\n  -p, --print       print mode\n  --new-flag        added flag")

	diff, err := DiffVersions(oldBin, newBin, [][]string{{"--version"}, {"--help"}}, 5*time.Second)
	if err != nil {
		t.Fatalf("DiffVersions: %v", err)
	}
	if !diff.HasChanges {
		t.Fatalf("expected HasChanges=true")
	}
	if len(diff.Probes) != 2 {
		t.Fatalf("expected 2 probe diffs, got %d", len(diff.Probes))
	}

	verDiff := diff.Probes[0]
	if !verDiff.Changed || !strings.Contains(verDiff.UnifiedDiff, "-omp 19.1.1") || !strings.Contains(verDiff.UnifiedDiff, "+omp 19.3.0") {
		t.Fatalf("unexpected --version diff:\n%s", verDiff.UnifiedDiff)
	}

	helpDiff := diff.Probes[1]
	if !helpDiff.Changed || !strings.Contains(helpDiff.UnifiedDiff, "-  --old-flag") || !strings.Contains(helpDiff.UnifiedDiff, "+  --new-flag") {
		t.Fatalf("unexpected --help diff:\n%s", helpDiff.UnifiedDiff)
	}

	summary := diff.Summary()
	if !strings.Contains(summary, "[--version] CHANGED") || !strings.Contains(summary, "[--help] CHANGED") {
		t.Fatalf("unexpected Summary():\n%s", summary)
	}

	// Identical binaries should report HasChanges=false and empty UnifiedDiff.
	same, err := DiffVersions(oldBin, oldBin, [][]string{{"--version"}, {"--help"}}, 5*time.Second)
	if err != nil {
		t.Fatalf("DiffVersions identical: %v", err)
	}
	if same.HasChanges {
		t.Fatalf("expected HasChanges=false for identical binaries, got %+v", same)
	}
	for _, p := range same.Probes {
		if p.Changed || p.UnifiedDiff != "" {
			t.Fatalf("expected unchanged probe, got %+v", p)
		}
	}
}
