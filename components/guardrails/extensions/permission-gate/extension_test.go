package permissiongate_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	permissiongate "github.com/MichaelKinsy/pigpen/permission-gate"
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

// gateConfig writes a config that turns the permission gate on and nothing else.
func gateConfig(t *testing.T, extra map[string]any) {
	t.Helper()
	config := map[string]any{
		"enabled": true,
		"features": map[string]any{
			"policies":       false,
			"pathAccess":     false,
			"permissionGate": true,
		},
		"permissionGate": map[string]any{"requireConfirmation": true},
	}
	for key, value := range extra {
		config[key] = value
	}
	writeJSON(t, filepath.Join(os.Getenv("PIG_CODING_AGENT_DIR"), "extensions", "guardrails.json"), config)
}

// TestPermissionGateBlocksWithoutUI: with no UI to confirm in, a dangerous
// command is blocked at the host boundary.
func TestPermissionGateBlocksWithoutUI(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", t.TempDir())
	gateConfig(t, nil)

	host := StartHost(t, permissiongate.Extension(), HostOptions{
		Mode: "json",
		Cwd:  t.TempDir(),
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
		"toolName":   "bash",
		"input":      map[string]any{"command": "rm -rf /"},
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
	if !result.Block || !strings.Contains(result.Reason, "no UI to confirm") {
		t.Fatalf("result = %+v", result)
	}
}

// TestPermissionGateAllowsSafeCommand: an ordinary command passes untouched.
func TestPermissionGateAllowsSafeCommand(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", t.TempDir())
	gateConfig(t, nil)

	host := StartHost(t, permissiongate.Extension(), HostOptions{
		Mode: "json",
		Cwd:  t.TempDir(),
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
		"toolName":   "bash",
		"input":      map[string]any{"command": "ls -la"},
	})
	if len(reply) != 0 && string(reply) != "null" {
		t.Fatalf("tool_call reply = %s, want no block", reply)
	}
}

// TestPermissionGateAsksAndAllows: in a TUI, a dangerous command opens the
// confirmation prompt, and the host's answer decides the call.
func TestPermissionGateAsksAndAllows(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", t.TempDir())
	gateConfig(t, nil)

	host := StartHost(t, permissiongate.Extension(), HostOptions{
		Cwd: t.TempDir(),
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			switch method {
			case "isProjectTrusted":
				return map[string]any{"trusted": true}, ""
			case "ui.custom":
				return map[string]any{"ok": true, "result": "allow"}, ""
			}
			return nil, ""
		},
	})

	host.Fire("session_start", map[string]any{})

	reply := host.Fire("tool_call", map[string]any{
		"toolCallId": "call-1",
		"toolName":   "bash",
		"input":      map[string]any{"command": "rm -rf /"},
	})
	if len(host.CallsTo("ui.custom")) == 0 {
		t.Fatalf("no confirmation prompt was opened")
	}
	if len(reply) != 0 && string(reply) != "null" {
		t.Fatalf("tool_call reply = %s, want no block after allowing once", reply)
	}
}
