//go:build unix

package pi_subagents

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// parentLinkDir chooses the per-user directory that holds parent-link sockets on Unix.
// Prefer $XDG_RUNTIME_DIR when set and absolute (already per-user 0700 on systemd Linux);
// otherwise use <os.TempDir()>/pig-<uid> so a shared /tmp cannot let another local user
// pre-create or squat a resumed session's socket path.
func parentLinkDir() string {
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" && filepath.IsAbs(runtimeDir) {
		return filepath.Clean(runtimeDir)
	}
	return filepath.Join(filepath.Clean(os.TempDir()), "pig-"+strconv.Itoa(os.Getuid()))
}

// ensureParentLinkDir creates dir (when absent) with 0700 permissions and verifies that
// dir is a real directory (not a symlink) owned by the current user with no group/other
// access bits set. Called by both listener and dialer so neither side trusts a squatted path.
func ensureParentLinkDir(dir string, create bool) error {
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("creating parent link directory %s: %w", dir, err)
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspecting parent link directory %s: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("parent link directory %s is not a real directory", dir)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("parent link directory %s has unsafe mode %04o (want 0700)", dir, perm)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot verify owner of parent link directory %s", dir)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("parent link directory %s is owned by uid %d, want %d", dir, st.Uid, os.Getuid())
	}
	return nil
}
