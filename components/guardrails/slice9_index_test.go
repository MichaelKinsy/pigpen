package guardrails

import (
	"errors"
	"strings"
	"testing"
)

// The path-access gate's twins: what the prompt shows, what it persists, and
// who it asks.

// fakePathUI is the dialog surface the path gate drives.
type fakePathUI struct {
	HasUIValue     bool
	CwdValue       string
	ModeValue      string
	CustomAnswer   any
	CustomErr      error
	CustomCalls    int
	LastComponent  *PathAccessPromptComponent
	SelectResult   string
	SelectOK       bool
	SelectTitle    string
	SelectOptions  []string
	NotifyMessages []string
	WidgetValue    WidgetUI
	// OnCustom runs after each Custom call, so a test can answer differently.
	OnCustom func()
}

func newFakePathUI() *fakePathUI {
	return &fakePathUI{HasUIValue: true, CwdValue: "/workspace", ModeValue: "tui", SelectOK: true}
}

func (u *fakePathUI) HasUI() bool { return u.HasUIValue }
func (u *fakePathUI) Cwd() string { return u.CwdValue }

func (u *fakePathUI) Custom(component *PathAccessPromptComponent) (any, error) {
	u.CustomCalls++
	u.LastComponent = component
	if u.OnCustom != nil {
		defer u.OnCustom()
	}
	return u.CustomAnswer, u.CustomErr
}

func (u *fakePathUI) Select(title string, options []string) (string, bool, error) {
	u.SelectTitle = title
	u.SelectOptions = options
	return u.SelectResult, u.SelectOK, nil
}

func (u *fakePathUI) Notify(message, level string) { u.NotifyMessages = append(u.NotifyMessages, message) }

func (u *fakePathUI) Delegation() DelegationContext {
	return DelegationContext{Cwd: u.CwdValue, Mode: u.ModeValue, Widget: u.WidgetValue}
}

// fakeGrantStore records the grants persisted and the scope each went to.
type fakeGrantStore struct {
	Raw      map[string]Config
	Saved    []savedGrant
	SaveErrs map[string]error
}

type savedGrant struct {
	Scope  string
	Config Config
}

func newFakeGrantStore() *fakeGrantStore {
	return &fakeGrantStore{Raw: map[string]Config{}, SaveErrs: map[string]error{}}
}

func (s *fakeGrantStore) RawConfig(scope string) Config { return s.Raw[scope] }

func (s *fakeGrantStore) Save(scope string, config Config) error {
	if err := s.SaveErrs[scope]; err != nil {
		return err
	}
	s.Saved = append(s.Saved, savedGrant{Scope: scope, Config: config})
	return nil
}

type pathGateHarness struct {
	gate        *PathAccessGate
	pi          *fakePi
	ui          *fakePathUI
	store       *fakeGrantStore
	targets     []string
	projectStat string
	config      *ResolvedConfig
}

func newPathGateHarness(t *testing.T, mode, applyTo, alwaysScope string, decide func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error)) *pathGateHarness {
	t.Helper()
	h := &pathGateHarness{
		pi:          newFakePi(),
		ui:          newFakePathUI(),
		store:       newFakeGrantStore(),
		projectStat: "trusted",
	}
	config := ResolvedConfig{
		Enabled:    true,
		Features:   map[string]bool{pathAccessFeatureID: true},
		Delegation: DelegationConfig{TimeoutMs: 1000},
		Prompts:    PromptsConfig{InputGuardMs: 0},
		PathAccess: ResolvedPathAccess{Mode: mode, ApplyTo: applyTo, AlwaysScope: alwaysScope},
	}
	h.config = &config
	if decide != nil {
		RegisterDelegate(h.pi.Bus, GuardrailsDelegate{
			ID: "test", Name: "test",
			Decide: func(request DelegationRequest, ctx DelegationContext) (DelegateAnswer, bool, error) {
				return decide(request, ctx)
			},
		})
	}
	h.gate = NewPathAccessGate(PathAccessOptions{
		Config:       func() ResolvedConfig { return *h.config },
		Recorder:     h.pi,
		Bus:          h.pi.Bus,
		Store:        h.store,
		ProjectState: func() string { return h.projectStat },
		Targets:      func(string, map[string]any, string) []string { return h.targets },
	})
	h.targets = []string{"/outside/secret.txt"}
	return h
}

func (h *pathGateHarness) run(t *testing.T, toolName string, input map[string]any) (*ToolCallResult, error) {
	t.Helper()
	return h.gate.HandleToolCall(ToolCallEvent{ToolName: toolName, Input: input}, h.ui)
}

func readEvent(path string) ToolCallEvent {
	return ToolCallEvent{ToolName: "read", Input: map[string]any{"path": path}}
}

func TestPathAccessIndex(t *testing.T) {
	newHarness := func(t *testing.T) *pathGateHarness {
		return newPathGateHarness(t, "ask", "all", "local", nil)
	}

	tw(t, paIndexFile, "emits a correlated lifecycle around an outside-path prompt", func(t *testing.T) {
		h := newHarness(t)
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		opened, ok := h.pi.Bus.lastPayload(GUARDRAILS_PROMPT_OPENED_EVENT)
		if !ok {
			t.Fatal("prompt opened event not emitted")
		}
		closed, ok := h.pi.Bus.lastPayload(GUARDRAILS_PROMPT_CLOSED_EVENT)
		if !ok {
			t.Fatal("prompt closed event not emitted")
		}
		if closed.(PromptClosedPayload).Prompt.ID != opened.(PromptOpenedPayload).Prompt.ID {
			t.Fatal("prompt close does not correlate with its open")
		}
	})

	tw(t, paIndexFile, "closes the prompt when its UI throws", func(t *testing.T) {
		h := newHarness(t)
		h.ui.CustomErr = errors.New("UI failed")
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err == nil || err.Error() != "UI failed" {
			t.Fatalf("err = %v, want UI failed", err)
		}
		opened, ok := h.pi.Bus.lastPayload(GUARDRAILS_PROMPT_OPENED_EVENT)
		if !ok {
			t.Fatal("prompt opened event not emitted")
		}
		closed, ok := h.pi.Bus.lastPayload(GUARDRAILS_PROMPT_CLOSED_EVENT)
		if !ok {
			t.Fatal("prompt closed event not emitted after the UI failed")
		}
		if closed.(PromptClosedPayload).Prompt.ID != opened.(PromptOpenedPayload).Prompt.ID {
			t.Fatal("prompt close does not correlate with its open")
		}
	})

	tw(t, paIndexFile, "omits directory grant options when the target directory is not grantable", func(t *testing.T) {
		h := newHarness(t)
		h.targets = []string{"/"}
		h.ui.CustomAnswer = "allow-dir-once"
		if _, err := h.run(t, "ls", map[string]any{"path": "/"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.LastComponent == nil {
			t.Fatal("the path access prompt was not shown")
		}
		rendered := promptText(h.ui.LastComponent, 100)
		if !strings.Contains(rendered, "Allow once") || !strings.Contains(rendered, "Deny") {
			t.Fatalf("rendered = %q", rendered)
		}
		if strings.Contains(rendered, "Allow directory") {
			t.Fatalf("rendered = %q", rendered)
		}
	})

	tw(t, paIndexFile, "shows the bash command in the outside-path prompt", func(t *testing.T) {
		h := newHarness(t)
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "bash", map[string]any{"command": "cat /outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.LastComponent == nil {
			t.Fatal("the path access prompt was not shown")
		}
		if !strings.Contains(promptText(h.ui.LastComponent, 100), "Command: cat /outside/secret.txt") {
			t.Fatalf("rendered = %q", promptText(h.ui.LastComponent, 100))
		}
	})

	tw(t, paIndexFile, "shows the PowerShell command in the outside-path prompt", func(t *testing.T) {
		h := newHarness(t)
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "powershell", map[string]any{"command": "Get-Content /outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.LastComponent == nil {
			t.Fatal("the path access prompt was not shown")
		}
		if !strings.Contains(promptText(h.ui.LastComponent, 100), "Command: Get-Content /outside/secret.txt") {
			t.Fatalf("rendered = %q", promptText(h.ui.LastComponent, 100))
		}
	})

	tw(t, paIndexFile, "persists 'allow file always' to the local scope by default", func(t *testing.T) {
		h := newHarness(t)
		h.ui.CustomAnswer = "allow-file-always"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "local" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
		if got := savedAllowedPaths(t, h.store.Saved[0].Config); len(got) != 1 ||
			got[0]["kind"] != KindFile || got[0]["path"] != "/outside/secret.txt" {
			t.Fatalf("allowedPaths = %+v", got)
		}
	})

	tw(t, paIndexFile, "persists 'allow file always' to the global scope when alwaysScope is global", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "global", nil)
		h.ui.CustomAnswer = "allow-file-always"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "global" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
		if got := savedAllowedPaths(t, h.store.Saved[0].Config); len(got) != 1 ||
			got[0]["kind"] != KindFile || got[0]["path"] != "/outside/secret.txt" {
			t.Fatalf("allowedPaths = %+v", got)
		}
	})

	tw(t, paIndexFile, "persists 'allow directory always' to the global scope when alwaysScope is global", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "global", nil)
		h.ui.CustomAnswer = "allow-dir-always"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "global" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
		if got := savedAllowedPaths(t, h.store.Saved[0].Config); len(got) != 1 ||
			got[0]["kind"] != KindDirectory || got[0]["path"] != "/outside" {
			t.Fatalf("allowedPaths = %+v", got)
		}
	})

	tw(t, paIndexFile, "persists session grants to memory regardless of alwaysScope", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "global", nil)
		h.ui.CustomAnswer = "allow-file-session"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "memory" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
	})

	tw(t, paIndexFile, "does not persist 'allow once' grants", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "global", nil)
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(h.store.Saved) != 0 {
			t.Fatalf("saves = %+v, want none", h.store.Saved)
		}
	})

	tw(t, paIndexFile, "lets bash process-device access pass without a prompt", func(t *testing.T) {
		h := newPathGateHarness(t, "block", "all", "local", nil)
		h.targets = []string{"/dev/stdin"}
		if result, err := h.run(t, "bash", map[string]any{"command": "cat /dev/stdin"}); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		h.targets = []string{"/dev/tty"}
		if result, err := h.run(t, "bash", map[string]any{"command": "foo >/dev/tty"}); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if h.ui.CustomCalls != 0 {
			t.Fatalf("custom calls = %d, want 0", h.ui.CustomCalls)
		}
		if emitted := nonHandshakeEmits(h.pi); len(emitted) != 0 {
			t.Fatalf("emits = %v, want none", emitted)
		}
	})

	tw(t, paIndexFile, "lets read-only tools pass without a prompt", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "write", "local", nil)
		if result, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil || result != nil {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if h.ui.CustomCalls != 0 {
			t.Fatalf("custom calls = %d, want 0", h.ui.CustomCalls)
		}
		if emitted := nonHandshakeEmits(h.pi); len(emitted) != 0 {
			t.Fatalf("emits = %v, want none", emitted)
		}
	})

	tw(t, paIndexFile, "still gates write tools", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "write", "local", nil)
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "bash", map[string]any{"command": "cat /outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.CustomCalls != 1 {
			t.Fatalf("custom calls = %d, want 1", h.ui.CustomCalls)
		}
	})

	tw(t, paIndexFile, "gates read-only tools again once applyTo is 'all'", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "local", nil)
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.CustomCalls != 1 {
			t.Fatalf("custom calls = %d, want 1", h.ui.CustomCalls)
		}
	})
}

func TestPathAccessIndexRPCFallback(t *testing.T) {
	newRPC := func(t *testing.T) *pathGateHarness {
		h := newPathGateHarness(t, "ask", "all", "local", nil)
		h.ui.ModeValue = "rpc"
		h.ui.CustomAnswer = nil // the component gives no answer in RPC mode
		return h
	}

	tw(t, paIndexFile, "falls back to ui.select with file options for file tools", func(t *testing.T) {
		h := newRPC(t)
		h.ui.SelectResult = "Allow once"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.SelectTitle == "" {
			t.Fatal("the select dialog was not shown")
		}
		for _, want := range []string{"/outside/secret.txt", "outside /workspace", "Directory grants apply to the parent directory"} {
			if !strings.Contains(h.ui.SelectTitle, want) {
				t.Fatalf("title = %q, missing %q", h.ui.SelectTitle, want)
			}
		}
		want := make([]string, len(FILE_OPTIONS))
		for i, option := range FILE_OPTIONS {
			want[i] = option.Label
		}
		if !sameStrings(h.ui.SelectOptions, want) {
			t.Fatalf("options = %q, want %q", h.ui.SelectOptions, want)
		}
	})

	tw(t, paIndexFile, "falls back to ui.select with directory-only options for ls", func(t *testing.T) {
		h := newRPC(t)
		h.ui.SelectResult = "Allow directory this session"
		if _, err := h.run(t, "ls", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(h.ui.SelectTitle, "/outside/secret.txt") {
			t.Fatalf("title = %q", h.ui.SelectTitle)
		}
		if strings.Contains(h.ui.SelectTitle, "Directory grants apply to the parent directory") {
			t.Fatalf("title = %q", h.ui.SelectTitle)
		}
		want := make([]string, len(DIR_OPTIONS))
		for i, option := range DIR_OPTIONS {
			want[i] = option.Label
		}
		if !sameStrings(h.ui.SelectOptions, want) {
			t.Fatalf("options = %q, want %q", h.ui.SelectOptions, want)
		}
	})

	t.Run("maps selection %j to the expected result", func(t *testing.T) {
		for _, tc := range []struct {
			label   string
			blocked bool
		}{
			{"Allow once", false}, {"Deny", true}, {"", true},
		} {
			h := newRPC(t)
			h.ui.SelectResult = tc.label
			result, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"})
			if err != nil {
				t.Fatalf("%q: err = %v", tc.label, err)
			}
			if tc.blocked {
				if result == nil || !result.Block || result.Reason != "User denied access outside working directory" {
					t.Fatalf("%q: result = %+v", tc.label, result)
				}
			} else if result != nil {
				t.Fatalf("%q: result = %+v, want nil", tc.label, result)
			}
			if len(h.store.Saved) != 0 {
				t.Fatalf("%q: saves = %+v", tc.label, h.store.Saved)
			}
		}
	})

	tw(t, paIndexFile, "maps 'Allow directory always' to a parent-directory grant", func(t *testing.T) {
		h := newRPC(t)
		h.ui.SelectResult = "Allow directory always"
		result, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result != nil {
			t.Fatalf("result = %+v, want nil", result)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "local" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
		if got := savedAllowedPaths(t, h.store.Saved[0].Config); len(got) != 1 ||
			got[0]["kind"] != KindDirectory || got[0]["path"] != "/outside" {
			t.Fatalf("allowedPaths = %+v", got)
		}
	})

	t.Run("omits local always grants from RPC while project state is %s", func(t *testing.T) {
		for _, state := range []string{"pending", "untrusted"} {
			h := newRPC(t)
			h.projectStat = state
			h.ui.SelectResult = "Allow file this session"
			result, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"})
			if err != nil {
				t.Fatalf("%s: err = %v", state, err)
			}
			if result != nil {
				t.Fatalf("%s: result = %+v, want nil", state, result)
			}
			want := []string{"Allow once", "Allow file this session", "Allow directory this session", "Deny"}
			if !sameStrings(h.ui.SelectOptions, want) {
				t.Fatalf("%s: options = %q, want %q", state, h.ui.SelectOptions, want)
			}
			if len(h.ui.NotifyMessages) == 0 || !strings.Contains(h.ui.NotifyMessages[0], "Use /trust and restart Pi") {
				t.Fatalf("%s: notices = %q", state, h.ui.NotifyMessages)
			}
			if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "memory" {
				t.Fatalf("%s: saves = %+v", state, h.store.Saved)
			}
			if h.ui.LastComponent == nil {
				t.Fatalf("%s: the component was not offered", state)
			}
			if !strings.Contains(promptText(h.ui.LastComponent, 100), "Allow file always (project not trusted)") {
				t.Fatalf("%s: rendered = %q", state, promptText(h.ui.LastComponent, 100))
			}
		}
	})

	tw(t, paIndexFile, "keeps global always grants available in an untrusted project", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "global", nil)
		h.ui.ModeValue = "rpc"
		h.ui.CustomAnswer = nil
		h.projectStat = "untrusted"
		h.ui.SelectResult = "Allow file always"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		want := make([]string, len(FILE_OPTIONS))
		for i, option := range FILE_OPTIONS {
			want[i] = option.Label
		}
		if !sameStrings(h.ui.SelectOptions, want) {
			t.Fatalf("options = %q, want %q", h.ui.SelectOptions, want)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "global" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
	})

	tw(t, paIndexFile, "persists fallback always grants to the configured scope", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "global", nil)
		h.ui.ModeValue = "rpc"
		h.ui.CustomAnswer = nil
		h.ui.SelectResult = "Allow file always"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(h.store.Saved) != 1 || h.store.Saved[0].Scope != "global" {
			t.Fatalf("saves = %+v", h.store.Saved)
		}
		if got := savedAllowedPaths(t, h.store.Saved[0].Config); len(got) != 1 ||
			got[0]["kind"] != KindFile || got[0]["path"] != "/outside/secret.txt" {
			t.Fatalf("allowedPaths = %+v", got)
		}
	})

	tw(t, paIndexFile, "omits directory grant options for an ungrantable directory target", func(t *testing.T) {
		h := newRPC(t)
		h.targets = []string{"/"}
		h.ui.SelectResult = "Allow once"
		if _, err := h.run(t, "ls", map[string]any{"path": "/"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if !sameStrings(h.ui.SelectOptions, []string{"Allow once", "Deny"}) {
			t.Fatalf("options = %q", h.ui.SelectOptions)
		}
	})

	tw(t, paIndexFile, "still emits the prompt lifecycle around the fallback", func(t *testing.T) {
		h := newRPC(t)
		h.ui.SelectResult = "Deny"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/secret.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		opened, ok := h.pi.Bus.lastPayload(GUARDRAILS_PROMPT_OPENED_EVENT)
		if !ok {
			t.Fatal("prompt opened event not emitted")
		}
		closed, ok := h.pi.Bus.lastPayload(GUARDRAILS_PROMPT_CLOSED_EVENT)
		if !ok {
			t.Fatal("prompt closed event not emitted")
		}
		if closed.(PromptClosedPayload).Prompt.ID != opened.(PromptOpenedPayload).Prompt.ID {
			t.Fatal("prompt close does not correlate with its open")
		}
	})
}

func TestPathAccessDelegation(t *testing.T) {
	allow := func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
		return DelegateAnswer{Verdict: "allow", Reason: "requested"}, true, nil
	}

	tw(t, paDelegFile, "lets delegates allow each outside path without a prompt", func(t *testing.T) {
		var calls int
		h := newPathGateHarness(t, "ask", "all", "local", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			calls++
			return DelegateAnswer{Verdict: "allow", Reason: "requested"}, true, nil
		})
		h.targets = []string{"/outside/a.txt", "/outside/b.txt"}
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/a.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.CustomCalls != 0 {
			t.Fatalf("custom calls = %d, want 0", h.ui.CustomCalls)
		}
		if calls != 2 {
			t.Fatalf("delegate calls = %d, want 2", calls)
		}
		h.pi.mu.Lock()
		entries := append([]fakeEntry{}, h.pi.Entries...)
		h.pi.mu.Unlock()
		if len(entries) != 2 {
			t.Fatalf("entries = %+v", entries)
		}
		decision := decisionOf(t, entries[0].Data)
		if decision.Feature != pathAccessFeatureID || decision.Verdict != "allow" {
			t.Fatalf("entry = %+v", decision)
		}
		if entries[0].Type != DELEGATION_ENTRY_TYPE {
			t.Fatalf("entry type = %q", entries[0].Type)
		}
	})

	tw(t, paDelegFile, "blocks when a delegate blocks", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "local", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "block", Reason: "secrets"}, true, nil
		})
		h.targets = []string{"/outside/a.txt", "/outside/b.txt"}
		result, err := h.run(t, "read", map[string]any{"path": "/outside/a.txt"})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || result.Reason != "Blocked by decision delegate: test: secrets" {
			t.Fatalf("result = %+v", result)
		}
		if h.ui.CustomCalls != 0 {
			t.Fatalf("custom calls = %d, want 0", h.ui.CustomCalls)
		}
	})

	tw(t, paDelegFile, "prompts when a delegate asks", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "local", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "ask", Reason: "unclear"}, true, nil
		})
		h.targets = []string{"/outside/a.txt", "/outside/b.txt"}
		h.ui.CustomAnswer = "allow-file-once"
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/a.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.CustomCalls != 2 {
			t.Fatalf("custom calls = %d, want 2", h.ui.CustomCalls)
		}
	})

	tw(t, paDelegFile, "asks delegates about every outside path at once", func(t *testing.T) {
		release := make(chan struct{})
		started := make(chan struct{}, 2)
		h := newPathGateHarness(t, "ask", "all", "local", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			started <- struct{}{}
			<-release
			return DelegateAnswer{Verdict: "allow", Reason: "requested"}, true, nil
		})
		h.targets = []string{"/outside/a.txt", "/outside/b.txt"}
		done := make(chan error, 1)
		go func() {
			_, err := h.run(t, "read", map[string]any{"path": "/outside/a.txt"})
			done <- err
		}()
		// Both delegates must be in flight before either is released.
		<-started
		<-started
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.CustomCalls != 0 {
			t.Fatalf("custom calls = %d, want 0", h.ui.CustomCalls)
		}
	})

	tw(t, paDelegFile, "skips the prompt for a path covered by a directory grant from an earlier prompt", func(t *testing.T) {
		h := newPathGateHarness(t, "ask", "all", "local", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			return DelegateAnswer{Verdict: "ask", Reason: "unclear"}, true, nil
		})
		h.targets = []string{"/outside/a.txt", "/outside/b.txt"}
		// The first prompt grants the directory; the second path is then covered.
		answers := []any{"allow-dir-session", "allow-file-once"}
		call := 0
		h.ui.OnCustom = func() {
			call++
			if call < len(answers) {
				h.ui.CustomAnswer = answers[call]
			}
		}
		h.ui.CustomAnswer = answers[0]
		if _, err := h.run(t, "read", map[string]any{"path": "/outside/a.txt"}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if h.ui.CustomCalls != 1 {
			t.Fatalf("custom calls = %d, want 1", h.ui.CustomCalls)
		}
	})

	tw(t, paDelegFile, "never consults delegates in block mode", func(t *testing.T) {
		var calls int
		h := newPathGateHarness(t, "block", "all", "local", func(DelegationRequest, DelegationContext) (DelegateAnswer, bool, error) {
			calls++
			return allow(DelegationRequest{}, DelegationContext{})
		})
		h.targets = []string{"/outside/a.txt", "/outside/b.txt"}
		result, err := h.run(t, "read", map[string]any{"path": "/outside/a.txt"})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if result == nil || !result.Block {
			t.Fatalf("result = %+v, want a block", result)
		}
		if calls != 0 {
			t.Fatalf("delegate calls = %d, want 0", calls)
		}
	})
}

// savedAllowedPaths is a saved config's pathAccess.allowedPaths records.
func savedAllowedPaths(t *testing.T, config Config) []map[string]any {
	t.Helper()
	list, _ := nested(config, "pathAccess")["allowedPaths"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		record, _ := entry.(map[string]any)
		out = append(out, record)
	}
	return out
}

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// nonHandshakeEmits is every emitted channel except the delegate handshake.
func nonHandshakeEmits(pi *fakePi) []string {
	pi.Bus.mu.Lock()
	defer pi.Bus.mu.Unlock()
	var out []string
	for _, channel := range pi.Bus.emitted {
		if channel == GUARDRAILS_DELEGATE_REQUEST_EVENT || channel == GUARDRAILS_DELEGATE_REGISTER_EVENT {
			continue
		}
		out = append(out, channel)
	}
	return out
}
