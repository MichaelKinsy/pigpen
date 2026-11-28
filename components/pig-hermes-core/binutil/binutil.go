// Package binutil resolves external CLI tools safely across isolated HOME /
// version-manager shim environments (mise, pyenv, asdf, nvm) and executes
// read-only SQLite queries cleanly against WAL-mode upstream Hermes state.db.
package binutil

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// FindWorking resolves the first executable matching any of names (via PATH
// plus unixFallbacks) that exits 0 when invoked with probeArgs (within 2s).
// This prevents broken version-manager shims (e.g. untrusted mise shims under
// an isolated HOME) from breaking plugins, execute_code, or state.db reads.
func FindWorking(names []string, unixFallbacks []string, probeArgs ...string) (string, error) {
	candidates := make([]string, 0, len(names)+len(unixFallbacks))
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			candidates = append(candidates, p)
		}
	}
	for _, fb := range unixFallbacks {
		if info, err := os.Stat(fb); err == nil && !info.IsDir() {
			candidates = append(candidates, fb)
		}
	}
	seen := make(map[string]bool, len(candidates))
	for _, p := range candidates {
		if seen[p] {
			continue
		}
		seen[p] = true
		if len(probeArgs) == 0 {
			return p, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := exec.CommandContext(ctx, p, probeArgs...).Run()
		cancel()
		if err == nil {
			return p, nil
		}
	}
	return "", errors.New("no working executable found for " + strings.Join(names, "/"))
}

// FindPython3 returns a working Python 3 interpreter, skipping broken shims.
func FindPython3() (string, error) {
	return FindWorking(
		[]string{"python3", "python"},
		[]string{"/opt/homebrew/bin/python3", "/usr/local/bin/python3", "/usr/bin/python3"},
		"-c", "import sys; sys.exit(0 if sys.version_info[0] >= 3 else 1)",
	)
}

// FindNode returns a working Node.js interpreter, skipping broken shims.
func FindNode() (string, error) {
	return FindWorking(
		[]string{"node"},
		[]string{"/opt/homebrew/bin/node", "/usr/local/bin/node", "/usr/bin/node"},
		"--version",
	)
}

// FindSQLite3 returns a working sqlite3 CLI binary, skipping broken shims.
func FindSQLite3() (string, error) {
	return FindWorking(
		[]string{"sqlite3"},
		[]string{"/opt/homebrew/bin/sqlite3", "/usr/local/bin/sqlite3", "/usr/bin/sqlite3"},
		"--version",
	)
}

// QuerySQLiteReadOnlyJSON executes query against dbPath using sqlite3 in
// read-only JSON mode. It first attempts `PRAGMA query_only=ON;` (which works
// on WAL-mode upstream Hermes state.db even when no -shm exists yet), and falls
// back to `-readonly -json file:<path>?mode=ro&immutable=1` if the directory is
// read-only. Returns (rows, true) on success.
func QuerySQLiteReadOnlyJSON[T any](sqliteBin, dbPath, query string, timeout time.Duration) ([]T, bool) {
	if sqliteBin == "" || dbPath == "" {
		return nil, false
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	attempts := [][]string{
		{"-cmd", "PRAGMA query_only=ON;", "-json", dbPath, query},
		{"-readonly", "-json", "file:" + dbPath + "?mode=ro&immutable=1", query},
		{"-readonly", "-json", dbPath, query},
	}

	for _, args := range attempts {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		cmd := exec.CommandContext(ctx, sqliteBin, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		cancel()
		if err != nil {
			continue
		}
		raw := strings.TrimSpace(stdout.String())
		if raw == "" {
			return nil, true
		}
		var rows []T
		if json.Unmarshal([]byte(raw), &rows) != nil {
			continue
		}
		return rows, true
	}
	return nil, false
}
