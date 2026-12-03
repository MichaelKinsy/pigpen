package pathaccess_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pathaccess "github.com/MichaelKinsy/pigpen/path-access"
)

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// TestPathAccessBlocksOutsideCwd: a read outside the working directory is
// blocked at the host boundary, and the reason names the path.
func TestPathAccessBlocksOutsideCwd(t *testing.T) {
	agent := t.TempDir()
	cwd := slashPath(t.TempDir())
	t.Setenv("PIG_CODING_AGENT_DIR", agent)
	outside := slashPath(filepath.Join(t.TempDir(), "secret.txt"))
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	writeJSON(t, filepath.Join(agent, "extensions", "guardrails.json"), map[string]any{
		"enabled": true,
		"features": map[string]any{
			"policies":       false,
			"pathAccess":     true,
			"permissionGate": false,
		},
		"pathAccess": map[string]any{"mode": "block"},
	})

	host := StartHost(t, pathaccess.Extension(), HostOptions{
		Cwd: cwd,
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			if method == "isProjectTrusted" {
				return map[string]any{"trusted": true}, ""
			}
			return nil, ""
		},
	})

	host.Fire("session_start", map[string]any{})

	reply := host.Fire("tool_call", map[string]any{
		"toolCallId": "call-1",
		"toolName":   "read",
		"input":      map[string]any{"path": outside},
	})
	if len(reply) == 0 || string(reply) == "null" {
		t.Fatalf("tool_call reply = %s, want a block", reply)
	}
	var result struct {
		Block  bool   `json:"block"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(reply, &result); err != nil {
		t.Fatalf("decode %s: %v", reply, err)
	}
	if !result.Block || !strings.Contains(result.Reason, "outside") {
		t.Fatalf("result = %+v", result)
	}
}

// TestPathAccessAllowsInsideCwd: a read inside the working directory passes.
func TestPathAccessAllowsInsideCwd(t *testing.T) {
	agent := t.TempDir()
	cwd := slashPath(t.TempDir())
	t.Setenv("PIG_CODING_AGENT_DIR", agent)
	inside := slashPath(filepath.Join(cwd, "notes.txt"))
	if err := os.WriteFile(inside, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	writeJSON(t, filepath.Join(agent, "extensions", "guardrails.json"), map[string]any{
		"enabled": true,
		"features": map[string]any{
			"policies":       false,
			"pathAccess":     true,
			"permissionGate": false,
		},
	})

	host := StartHost(t, pathaccess.Extension(), HostOptions{
		Cwd: cwd,
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			if method == "isProjectTrusted" {
				return map[string]any{"trusted": true}, ""
			}
			return nil, ""
		},
	})

	host.Fire("session_start", map[string]any{})

	reply := host.Fire("tool_call", map[string]any{
		"toolCallId": "call-1",
		"toolName":   "read",
		"input":      map[string]any{"path": inside},
	})
	if len(reply) != 0 && string(reply) != "null" {
		t.Fatalf("tool_call reply = %s, want no block", reply)
	}
}

// slashPath is a Windows 8.3-free, forward-slash form of a temp path: t.TempDir
// hands back a short name with backslashes, which the POSIX path handling does
// not read as absolute.
func slashPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	if resolved, err := filepath.Abs(p); err == nil {
		p = resolved
	}
	return filepath.ToSlash(p)
}
