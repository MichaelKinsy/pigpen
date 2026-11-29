//go:build !unix

package pi_subagents

import (
	"os"
	"path/filepath"
)

// parentLinkDir returns the per-user temp directory on non-Unix platforms (Windows %TEMP% is already per-user).
func parentLinkDir() string {
	return filepath.Clean(os.TempDir())
}

// ensureParentLinkDir ensures the directory exists when creating on non-Unix platforms.
func ensureParentLinkDir(dir string, create bool) error {
	if !create {
		return nil
	}
	return os.MkdirAll(dir, 0o700)
}
