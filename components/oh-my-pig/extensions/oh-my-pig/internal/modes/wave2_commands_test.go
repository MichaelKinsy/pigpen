package modes

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/toolcmd"
)

func TestOpenSlashCommand(t *testing.T) {
	origOpen := openURLFn
	t.Cleanup(func() { openURLFn = origOpen })

	var opened []string
	openURLFn = func(href string) error {
		opened = append(opened, href)
		return nil
	}

	// 1. No link in branch.
	_, h := newTestExtension(t, hostOptions{SessionID: "s-open-empty"})
	h.callCommand("open", "")
	if got := h.lastNotify(); got != "No link to open." {
		t.Fatalf("expected No link to open., got %q", got)
	}

	// 2. Invalid arg -> usage.
	h.callCommand("open", "bogus")
	if got := h.lastNotify(); !strings.Contains(got, "Usage: /open [link]") {
		t.Fatalf("expected usage, got %q", got)
	}

	// 3. Opens last assistant link.
	_, h2 := newTestExtension(t, hostOptions{
		SessionID: "s-open-link",
		Branch: []map[string]any{
			{
				"id":   "a1",
				"type": "message",
				"message": map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "text", "text": "See https://example.com/one and https://example.com/two."},
					},
				},
			},
		},
	})
	h2.callCommand("open", "link")
	if len(opened) != 1 || opened[0] != "https://example.com/two" {
		t.Fatalf("expected https://example.com/two, got %v (notify=%q)", opened, h2.lastNotify())
	}
	if got := h2.lastNotify(); got != "Opening https://example.com/two" {
		t.Fatalf("expected Opening notice, got %q", got)
	}

	// 4. defaultOpenURL rejects non-http(s) schemes.
	if err := defaultOpenURL("file:///etc/passwd"); err == nil {
		t.Fatalf("expected file:// scheme rejection")
	}
}

func TestSkillfulSlashCommand(t *testing.T) {
	origSetting := Setting
	origSetSetting := SetSetting
	t.Cleanup(func() {
		Setting = origSetting
		SetSetting = origSetSetting
	})

	skillfulVal := true
	Setting = func(_ sdk.Context, key string) any {
		if key == "skillful" {
			return skillfulVal
		}
		return nil
	}
	SetSetting = func(_ sdk.Context, key string, value any, persist bool) error {
		if key == "skillful" {
			if persist {
				t.Errorf("/skillful must be session-only (persist=false)")
			}
			skillfulVal = value.(bool)
		}
		return nil
	}

	hasUI := true
	_, h := newTestExtension(t, hostOptions{SessionID: "s-skillful", HasUI: &hasUI})

	h.callCommand("skillful", "status")
	if got := h.lastNotify(); got != "Skill listing: on." {
		t.Fatalf("expected Skill listing: on., got %q", got)
	}

	h.callCommand("skillful", "")
	if skillfulVal || h.lastNotify() != "Skill listing disabled for this session." {
		t.Fatalf("expected disabled, got val=%v notify=%q", skillfulVal, h.lastNotify())
	}

	h.callCommand("skillful", "on")
	if !skillfulVal || h.lastNotify() != "Skill listing enabled for this session." {
		t.Fatalf("expected enabled, got val=%v notify=%q", skillfulVal, h.lastNotify())
	}

	h.callCommand("skillful", "wat")
	if got := h.lastNotify(); got != "Usage: /skillful [on|off|status]" {
		t.Fatalf("expected usage, got %q", got)
	}
}

func TestModelPresetSlashCommand(t *testing.T) {
	origAgentDir := AgentDirForContext
	AgentDirForContext = nil
	t.Cleanup(func() { AgentDirForContext = origAgentDir })
	cfgHome := t.TempDir()
	t.Setenv("HOME", cfgHome)
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	t.Setenv("PIG_HOME", "")
	currentModel := "anthropic/claude-sonnet-4-5"
	currentThinking := "high"
	hasUI := false
	_, h := newTestExtension(t, hostOptions{
		SessionID: "s-preset",
		HasUI:     &hasUI,
		Model:     "claude-sonnet-4-5",
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			switch method {
			case "getConfigHome", "configHome":
				return map[string]any{"path": cfgHome}, ""
			case "getThinkingLevel":
				return map[string]any{"level": currentThinking}, ""
			case "setThinkingLevel":
				if lvl, ok := args["level"].(string); ok {
					currentThinking = lvl
				}
				return map[string]any{}, ""
			case "setModelNamed":
				if m, ok := args["model"].(string); ok {
					currentModel = m
				} else if m, ok := args["name"].(string); ok {
					currentModel = m
				}
				return map[string]any{"ok": true}, ""
			}
			return nil, ""
		},
	})

	// 1. Empty list.
	h.callCommand("modelpreset", "list")
	if got := h.lastNotify(); got != noPresetsMessage {
		t.Fatalf("expected no presets message, got %q", got)
	}

	// 2. Invalid name rejected.
	h.callCommand("modelpreset", "save 123bad")
	if got := h.lastNotify(); !strings.Contains(got, "Invalid preset name") {
		t.Fatalf("expected invalid preset name, got %q", got)
	}

	// 3. Save preset.
	h.callCommand("modelpreset", "save fast")
	if got := h.lastNotify(); got != `Saved model preset "fast"` {
		t.Fatalf("expected saved notice, got %q", got)
	}

	// 4. List shows saved preset.
	h.callCommand("modelpreset", "list")
	if got := h.lastNotify(); got != "Model presets: fast" {
		t.Fatalf("expected Model presets: fast, got %q", got)
	}

	// 5. Switch restores model + thinking level.
	_ = currentModel
	currentThinking = "low"
	h.callCommand("modelpreset", "switch fast")
	if currentThinking != "high" {
		t.Fatalf("expected thinking restored to high, got %q", currentThinking)
	}
	if got := h.lastNotify(); !strings.Contains(got, `Switched to model preset "fast"`) {
		t.Fatalf("expected switched notice, got %q", got)
	}

	// 6. Delete preset.
	h.callCommand("modelpreset", "delete fast")
	if got := h.lastNotify(); got != `Deleted model preset "fast"` {
		t.Fatalf("expected deleted notice, got %q", got)
	}
}

func TestToolsCommandMarkdownAndCompact(t *testing.T) {
	allTools := []map[string]any{
		{"name": "read", "description": "Read files | directories\nwith line ranges."},
		{"name": "bash", "description": "Run shell commands."},
		{"name": "find", "description": "Find files."},
	}
	activeTools := []string{"read", "bash"}

	// Interactive UI -> Markdown table.
	hasUI := true
	_, hUI := newTestExtension(t, hostOptions{
		SessionID:   "s-tools-ui",
		HasUI:       &hasUI,
		AllTools:    allTools,
		ActiveTools: activeTools,
	})
	hUI.callCommand("tools", "")
	md := hUI.lastNotify()
	if !strings.Contains(md, "| Tool | Description |") || !strings.Contains(md, "| `read` | Read files \\| directories with line ranges. |") {
		t.Fatalf("expected markdown table with escaped pipe, got:\n%s", md)
	}
	if strings.Contains(md, "`find`") {
		t.Fatalf("inactive tool find should not appear in interactive table:\n%s", md)
	}

	// Non-UI -> compact */- format.
	noUI := false
	_, hPrint := newTestExtension(t, hostOptions{
		SessionID:   "s-tools-print",
		HasUI:       &noUI,
		AllTools:    allTools,
		ActiveTools: activeTools,
	})
	hPrint.callCommand("tools", "")
	compact := hPrint.lastNotify()
	if !strings.Contains(compact, "* read") || !strings.Contains(compact, "- find") {
		t.Fatalf("expected compact */- format, got:\n%s", compact)
	}

	// BuildToolsMarkdown empty case.
	if got := BuildToolsMarkdown(nil, nil); got != "No tools are currently visible to the agent." {
		t.Fatalf("unexpected empty BuildToolsMarkdown: %q", got)
	}
	// BuildToolsMarkdown with mounted command.
	got := BuildToolsMarkdown(
		[]sdk.ToolInfo{{Name: "bash", Description: "Shell"}},
		[]toolcmd.CommandEntry{{Name: "lsp", Summary: "Language server"}},
	)
	if !strings.Contains(got, "| `lsp` | Language server |") {
		t.Fatalf("expected mounted command in table:\n%s", got)
	}
}

func TestModelPresetPathResolutionOrder(t *testing.T) {
	origAgentDir := AgentDirForContext
	t.Cleanup(func() { AgentDirForContext = origAgentDir })

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	var capturedPath string
	capture := func(t *testing.T, onCall func(string, map[string]any) (map[string]any, string)) string {
		t.Helper()
		var got string
		hasUI := false
		_, h := newTestExtension(t, hostOptions{
			SessionID: "s-preset-path-" + t.Name(),
			HasUI:     &hasUI,
			OnCall:    onCall,
		})
		h.callCommand("modelpreset", "save check")
		// Resolve via the same helper under test by locating the written file.
		got = h.lastNotify()
		if got != `Saved model preset "check"` {
			t.Fatalf("save failed: %q", got)
		}
		return got
	}

	// 1. AgentDirForContext takes highest precedence.
	hookDir := filepath.Join(home, "from-hook")
	AgentDirForContext = func(_ sdk.Context) string { return hookDir }
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(home, "from-env"))
	t.Setenv("PIG_HOME", filepath.Join(home, "from-pighome"))
	capture(t, nil)
	capturedPath = filepath.Join(hookDir, "model-presets.json")
	if _, err := os.Stat(capturedPath); err != nil {
		t.Fatalf("expected presets at AgentDirForContext path %s: %v", capturedPath, err)
	}

	// 2. PIG_CODING_AGENT_DIR when AgentDirForContext is unset.
	AgentDirForContext = nil
	envAgentDir := filepath.Join(home, "from-env-agent")
	t.Setenv("PIG_CODING_AGENT_DIR", envAgentDir)
	capture(t, nil)
	capturedPath = filepath.Join(envAgentDir, "model-presets.json")
	if _, err := os.Stat(capturedPath); err != nil {
		t.Fatalf("expected presets at PIG_CODING_AGENT_DIR path %s: %v", capturedPath, err)
	}

	// 3. PIG_HOME/agent when PIG_CODING_AGENT_DIR and ConfigHome are empty.
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	pigHome := filepath.Join(home, "custom-pighome")
	t.Setenv("PIG_HOME", pigHome)
	capture(t, func(method string, _ map[string]any) (map[string]any, string) {
		if method == "getConfigHome" || method == "configHome" {
			return map[string]any{"path": ""}, ""
		}
		return nil, ""
	})
	capturedPath = filepath.Join(pigHome, "agent", "model-presets.json")
	if _, err := os.Stat(capturedPath); err != nil {
		t.Fatalf("expected presets at PIG_HOME/agent path %s: %v", capturedPath, err)
	}

	// 3b. XDG_CONFIG_HOME/pig/agent when PIG_CODING_AGENT_DIR and PIG_HOME are empty.
	t.Setenv("PIG_HOME", "")
	xdg := filepath.Join(home, "custom-xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	capture(t, nil)
	capturedPath = filepath.Join(xdg, "pig", "agent", "model-presets.json")
	if _, err := os.Stat(capturedPath); err != nil {
		t.Fatalf("expected presets at XDG_CONFIG_HOME/pig/agent path %s: %v", capturedPath, err)
	}

	// 4. Default fallback is ~/.pig/agent (never ~/.omp).
	t.Setenv("XDG_CONFIG_HOME", "")
	capture(t, nil)
	capturedPath = filepath.Join(home, ".pig", "agent", "model-presets.json")
	if _, err := os.Stat(capturedPath); err != nil {
		t.Fatalf("expected presets at ~/.pig/agent fallback %s: %v", capturedPath, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".omp", "agent", "model-presets.json")); err == nil {
		t.Fatalf("unexpected fallback write under ~/.omp")
	}
}

func TestModelPresetConcurrentSaveAndDeleteNoLostUpdatesOrTmpFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "model-presets.json")

	// Pre-populate presets to delete concurrently alongside concurrent saves.
	const totalSave = 24
	const totalDelete = 12
	if err := updateModelPresets(path, func(st *modelPresetStore) (bool, error) {
		for i := range totalDelete {
			st.Presets[fmt.Sprintf("del_%d", i)] = ModelPreset{Model: "anthropic/old"}
		}
		return true, nil
	}); err != nil {
		t.Fatalf("seed presets: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, totalSave+totalDelete)

	for i := range totalSave {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			name := fmt.Sprintf("preset_%d", idx)
			if err := updateModelPresets(path, func(st *modelPresetStore) (bool, error) {
				st.Presets[name] = ModelPreset{
					Model:                fmt.Sprintf("anthropic/model-%d", idx),
					DefaultThinkingLevel: "high",
				}
				return true, nil
			}); err != nil {
				errCh <- err
			}
		}(i)
	}
	for i := range totalDelete {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			name := fmt.Sprintf("del_%d", idx)
			if err := updateModelPresets(path, func(st *modelPresetStore) (bool, error) {
				if _, ok := st.Presets[name]; !ok {
					return false, errPresetNotFound
				}
				delete(st.Presets, name)
				return true, nil
			}); err != nil {
				errCh <- err
			}
		}(i)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent updateModelPresets error: %v", err)
	}

	st, err := loadModelPresets(path)
	if err != nil {
		t.Fatalf("loadModelPresets after concurrent updates: %v", err)
	}
	if len(st.Presets) != totalSave {
		t.Fatalf("expected %d presets, got %d (%v)", totalSave, len(st.Presets), sortedPresetNames(st))
	}
	for i := range totalSave {
		name := fmt.Sprintf("preset_%d", i)
		got, ok := st.Presets[name]
		if !ok || got.Model != fmt.Sprintf("anthropic/model-%d", i) {
			t.Fatalf("missing or corrupted preset %q: %+v", name, got)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") || strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}

func TestStartupPresetFlagAppliesSavedPreset(t *testing.T) {
	origAgentDir := AgentDirForContext
	t.Cleanup(func() { AgentDirForContext = origAgentDir })

	agentDir := t.TempDir()
	AgentDirForContext = func(_ sdk.Context) string { return agentDir }
	presetPath := filepath.Join(agentDir, "model-presets.json")
	if err := saveModelPresets(presetPath, &modelPresetStore{
		Presets: map[string]ModelPreset{
			"deep": {
				Model:                "anthropic/claude-opus-4-6",
				DefaultThinkingLevel: "high",
			},
		},
	}); err != nil {
		t.Fatalf("saveModelPresets: %v", err)
	}

	var switchedModel string
	var thinkingSet string
	hasUI := false
	_, h := newTestExtension(t, hostOptions{
		SessionID: "s-startup-preset",
		HasUI:     &hasUI,
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			switch method {
			case "getFlag":
				if args["name"] == "preset" {
					return map[string]any{"value": "deep"}, ""
				}
			case "resolveModel":
				if s, ok := args["spec"].(string); ok {
					return map[string]any{"model": map[string]any{"id": s, "provider": "anthropic"}}, ""
				}
			case "setModel":
				if m, ok := args["model"].(map[string]any); ok {
					if id, ok := m["id"].(string); ok {
						switchedModel = id
					}
				}
				return map[string]any{"success": true}, ""
			case "setThinkingLevel":
				if l, ok := args["level"].(string); ok {
					thinkingSet = l
				}
				return map[string]any{}, ""
			}
			return nil, ""
		},
	})
	h.fireEvent(sdk.EventSessionStart, map[string]any{"type": "session_start"})
	if switchedModel != "anthropic/claude-opus-4-6" {
		t.Fatalf("expected --preset deep to switch model to anthropic/claude-opus-4-6, got %q", switchedModel)
	}
	if thinkingSet != "high" {
		t.Fatalf("expected --preset deep to set thinking level high, got %q", thinkingSet)
	}
}
