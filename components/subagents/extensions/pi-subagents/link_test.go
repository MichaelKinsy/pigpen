// The parent link's socket path (link.go): bounded by construction, and never silently down. The platform's sun_path
// limit — 103 usable bytes on macOS, 107 on Linux and Windows — makes a name built from the raw session id fail on
// long ids ($TMPDIR 49 + a uuidv7 is 106 bytes and the bind never comes up), and startSessionLink used to drop that
// bind error, so every steer silently became a queued turn. These tests pin the length budget against long ids and
// deep temp directories, that both ends derive the same path, and that a link failure reaches the caller.

package pi_subagents

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setTempDir points every platform's temp lookup at dir: os.TempDir reads TMPDIR on Unix, TMP/TEMP on Windows.
func setTempDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

// padTemp builds a temp directory about want bytes long inside the real one — a sandbox only allows sockets inside its
// own temp tree, so the fake has to live there (the fake's own length is what the budget is tested against).
func padTemp(t *testing.T, want int) string {
	t.Helper()
	dir := filepath.Clean(os.TempDir())
	for len(dir)+1 < want {
		step := want - len(dir) - 1
		if step > 24 {
			step = 24
		}
		dir = filepath.Join(dir, strings.Repeat("d", step))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("building the padded temp directory: %v", err)
	}
	return dir
}

// TestParentLinkPathFitsTheSocketLimit: long session ids under temp directories shaped like the environments that broke
// it (macOS $TMPDIR at 49 bytes, the Windows sandbox's redirected temp at 95) — every path fits the platform limit and
// actually binds; a directory too deep to name a socket in says so instead of failing blind.
func TestParentLinkPathFitsTheSocketLimit(t *testing.T) {
	ids := map[string]string{
		"short":     "sess-1",
		"uuidv7":    "0193b2c4-7f11-7a2b-9c3d-8e6f5a4b2c1d",
		"very long": strings.Repeat("session-", 25), // 200 bytes: the id never sets the path's length
	}
	for _, want := range []int{49, 95} {
		t.Run(fmt.Sprintf("temp-%d", want), func(t *testing.T) {
			dir := padTemp(t, want)
			setTempDir(t, dir)
			linkDir := parentLinkDir()
			room := linkPathLimit() - len(linkDir) - 1
			for name, id := range ids {
				t.Run(name, func(t *testing.T) {
					path, err := parentLinkPath(id)
					if room < 1+minLinkHashHex {
						// deeper than any socket name fits: the failure is explicit, never a blind bind miss
						if err == nil || !strings.Contains(err.Error(), "too deep") {
							t.Fatalf("a %d-byte temp directory should refuse a socket path, got %q, %v", len(dir), path, err)
						}
						return
					}
					if err != nil {
						t.Fatalf("parentLinkPath: %v", err)
					}
					if len(path) > linkPathLimit() {
						t.Fatalf("path is %d bytes, over the %d-byte limit: %q", len(path), linkPathLimit(), path)
					}
					l, err := listenParentLink(id)
					if err != nil {
						t.Fatalf("listen at a %d-byte path: %v", len(path), err)
					}
					l.close()
				})
			}
		})
	}
}

// TestParentLinkPathIsTheSameAtBothEnds: the parent and the child derive the path independently from the session id,
// so the two derivations must agree — and different sessions must never share a socket.
func TestParentLinkPathIsTheSameAtBothEnds(t *testing.T) {
	id := "0193b2c4-7f11-7a2b-9c3d-8e6f5a4b2c1d"
	first, err := parentLinkPath(id)
	if err != nil {
		t.Fatalf("parentLinkPath: %v", err)
	}
	again, err := parentLinkPath(id)
	if err != nil {
		t.Fatalf("parentLinkPath: %v", err)
	}
	if first != again {
		t.Fatalf("the two ends derive different paths: %q vs %q", first, again)
	}
	other, err := parentLinkPath(id + "-b")
	if err != nil {
		t.Fatalf("parentLinkPath: %v", err)
	}
	if first == other {
		t.Fatalf("two sessions share the socket path %q", first)
	}
	if !strings.HasPrefix(first, parentLinkDir()) {
		t.Fatalf("the socket does not live under the parent link directory: %q (dir %q)", first, parentLinkDir())
	}
}

// TestSessionLinkFailuresAreReported: the bind error used to be dropped at startSessionLink, leaving only the bare
// "no parent link" long after the fact. Whatever kills the link, the caller hears the reason.
func TestSessionLinkFailuresAreReported(t *testing.T) {
	t.Cleanup(closeSessionLink)
	t.Run("no session id", func(t *testing.T) {
		startSessionLink("")
		err := sendToChild("child-1", map[string]any{"op": "ping"})
		if err == nil || !strings.Contains(err.Error(), "session id") {
			t.Fatalf("the link failure never reached the caller: %v", err)
		}
	})
	t.Run("temp too deep", func(t *testing.T) {
		setTempDir(t, padTemp(t, linkPathLimit()))
		startSessionLink("sess-1")
		err := sendToChild("child-1", map[string]any{"op": "ping"})
		if err == nil || !strings.Contains(err.Error(), "too deep") {
			t.Fatalf("the link failure never reached the caller: %v", err)
		}
	})
}

func TestParentLinkDirVerification(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("Unix permission and symlink directory checks")
	}
	t.Run("prefers XDG_RUNTIME_DIR when set", func(t *testing.T) {
		rt := t.TempDir()
		if err := os.Chmod(rt, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", rt)
		p, err := parentLinkPath("sess-xdg")
		if err != nil {
			t.Fatalf("parentLinkPath: %v", err)
		}
		if filepath.Dir(p) != filepath.Clean(rt) {
			t.Fatalf("got dir %q, want %q", filepath.Dir(p), filepath.Clean(rt))
		}
		l, err := listenParentLink("sess-xdg")
		if err != nil {
			t.Fatalf("listenParentLink: %v", err)
		}
		l.close()
	})
	t.Run("refuses group or world accessible dir", func(t *testing.T) {
		rt := t.TempDir()
		if err := os.Chmod(rt, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", rt)
		if _, err := listenParentLink("sess-unsafe"); err == nil || !strings.Contains(err.Error(), "unsafe mode") {
			t.Fatalf("expected unsafe mode error, got %v", err)
		}
		if err := ensureParentLinkDir(rt, false); err == nil || !strings.Contains(err.Error(), "unsafe mode") {
			t.Fatalf("expected dialer check to refuse unsafe mode, got %v", err)
		}
	})
	t.Run("refuses symlink dir", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "real")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(base, "link")
		if err := os.Symlink(target, sym); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", sym)
		if _, err := listenParentLink("sess-sym"); err == nil || !strings.Contains(err.Error(), "not a real directory") {
			t.Fatalf("expected symlink refusal, got %v", err)
		}
	})
}
