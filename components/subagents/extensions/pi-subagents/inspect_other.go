//go:build !windows

package pi_subagents

// The non-Windows half of the inspect tab. The feature only runs inside Windows Terminal (WT_SESSION), which is
// Windows-only, so the hold keeps a plain read handle — no write denial — and the spawn reports why it cannot work.

import (
	"errors"
	"os"
)

// findWindowsTerminal is the non-Windows stub: the feature only runs inside Windows Terminal (WT_SESSION), which
// is Windows-only.
func findWindowsTerminal() (string, error) {
	return "", errors.New("Windows Terminal is only available on Windows")
}

func openInspectHold(path string) (*os.File, error) {
	return os.Open(path)
}

func spawnWindowsTerminalTab(argv []string) error {
	return errors.New("Windows Terminal tabs are only available on Windows")
}
