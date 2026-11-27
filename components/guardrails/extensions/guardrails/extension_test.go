package guardrails_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	guardrailsext "github.com/MichaelKinsy/pigpen/guardrails"
)

// layer1Env points the config loader at a scratch agent dir and a scratch cwd,
// and returns both.
func layer1Env(t *testing.T) (agent, cwd string) {
	t.Helper()
	agent = t.TempDir()
	cwd = t.TempDir()
	t.Setenv("PIG_CODING_AGENT_DIR", agent)
	t.Setenv("PIG_HOME", "")
	t.Setenv("PIG_USE_PI_DIRS", "")
	return agent, cwd
}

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

// TestGuardrailsExtensionSessionStart: session_start loads the config, asks the
// features to announce themselves, and reports the loader's warnings.
func TestGuardrailsExtensionSessionStart(t *testing.T) {
	agent, cwd := layer1Env(t)
	writeJSON(t, filepath.Join(agent, "extensions", "guardrails.json"), map[string]any{
		"enabled":     true,
		"onboarding":  map[string]any{"completed": true},
		"permissions": map[string]any{"nonsense": true},
	})

	host := StartHost(t, guardrailsext.Extension(), HostOptions{Cwd: cwd})

	host.Fire("session_start", map[string]any{})

	if len(host.CallsTo("events.emit")) == 0 {
		t.Fatalf("session_start emitted no feature request")
	}
}

// TestGuardrailsExtensionToolCall: a policy'd file is blocked through the real
// host boundary, with the reason the rule carries.
func TestGuardrailsExtensionToolCall(t *testing.T) {
	_, cwd := layer1Env(t)
	writeJSON(t, filepath.Join(cwd, ".pig", "extensions", "guardrails.json"), map[string]any{
		"enabled": true,
		"features": map[string]any{
			"policies":       true,
			"pathAccess":     false,
			"permissionGate": false,
		},
		"policies": map[string]any{"rules": []any{map[string]any{
			"id":           "secrets",
			"name":         "Secrets",
			"patterns":     []any{map[string]any{"pattern": ".env"}},
			"protection":   "noAccess",
			"onlyIfExists": false,
		}}},
	})

	host := StartHost(t, guardrailsext.Extension(), HostOptions{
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
		"input":      map[string]any{"path": ".env"},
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
	if !result.Block {
		t.Fatalf("block = false, want true")
	}
	if !strings.Contains(result.Reason, "is not allowed") {
		t.Fatalf("reason = %q", result.Reason)
	}
}

// TestGuardrailsExtensionCommands: the three commands are registered and the
// settings command refuses an untrusted project's Local tab.
func TestGuardrailsExtensionCommands(t *testing.T) {
	_, cwd := layer1Env(t)
	writeJSON(t, filepath.Join(cwd, ".pig", "extensions", "guardrails.json"), map[string]any{"enabled": true})

	host := StartHost(t, guardrailsext.Extension(), HostOptions{
		Cwd: cwd,
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			if method == "isProjectTrusted" {
				return map[string]any{"trusted": false}, ""
			}
			return nil, ""
		},
	})

	host.Fire("session_start", map[string]any{})

	for _, name := range []string{"guardrails:onboarding", "guardrails:settings", "guardrails:examples"} {
		if failure := host.Command(name, ""); failure != "" {
			t.Fatalf("%s: %s", name, failure)
		}
	}

	notices := host.CallsTo("ui.notify")
	if len(notices) == 0 {
		t.Fatalf("settings notified nothing")
	}
	joined := ""
	for _, call := range notices {
		message, _ := call.Args["message"].(string)
		joined += message + "\n"
	}
	if !strings.Contains(joined, "Project not trusted") {
		t.Fatalf("notices = %q, want the untrusted notice", joined)
	}
}
