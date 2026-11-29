//go:build windows

package pi_subagents

// The read-only hold, on the platform where share modes are enforced: readers get in, writers do not.

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFindWindowsTerminalFallsBackToTheAlias pins the discovery past PATH: with LookPath failing, the WindowsApps
// execution alias under LOCALAPPDATA is used — the pig TUI's PATH often lacks it.
func TestFindWindowsTerminalFallsBackToTheAlias(t *testing.T) {
	prevLook := inspectLookPath
	t.Cleanup(func() { inspectLookPath = prevLook })
	inspectLookPath = func(string) (string, error) { return "", os.ErrNotExist }
	home := t.TempDir()
	alias := filepath.Join(home, "Microsoft", "WindowsApps", "wt.exe")
	if err := os.MkdirAll(filepath.Dir(alias), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte("fake wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", home)

	got, err := findWindowsTerminal()
	if err != nil {
		t.Fatal(err)
	}
	if got != alias {
		t.Errorf("got %q, want the alias %q", got, alias)
	}
}

// TestFindWindowsTerminalFindsAnInstall exercises the real discovery on a machine that has Windows Terminal.
func TestFindWindowsTerminalFindsAnInstall(t *testing.T) {
	got, err := findWindowsTerminal()
	if err != nil {
		t.Skipf("Windows Terminal is not installed: %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("the path is absolute: %q", got)
	}
	if !fileExists(got) {
		t.Errorf("the file exists: %q", got)
	}
}

func TestInspectHoldDeniesWritersAndAllowsReaders(t *testing.T) {
	t.Cleanup(closeInspectTempFiles)
	src := filepath.Join(t.TempDir(), "child.jsonl")
	if err := os.WriteFile(src, []byte("{\"type\":\"session\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyPath, err := snapshotSessionForInspect(src)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := os.ReadFile(copyPath); err != nil {
		t.Errorf("a reader must be allowed while the copy is held: %v", err)
	}
	w, err := os.OpenFile(copyPath, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		w.Close()
		t.Fatal("a writer must be denied while the copy is held")
	}

	closeInspectTempFiles()
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Errorf("the copy is removed once the hold closes: %v", err)
	}
}
