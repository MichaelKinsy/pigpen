package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/jobs"
)

func TestInheritContextDefaultOffInvariance(t *testing.T) {
	t.Setenv(envTaskInheritContext, "")
	cfg := DefaultConfig()
	if cfg.InheritContext {
		t.Fatalf("DefaultConfig().InheritContext must default to false")
	}

	// Schema must NOT emit inheritContext when default-off.
	schema := TaskSchema(cfg, DefaultSpawnAgent)
	props := schema["properties"].(map[string]any)
	tasksProp := props["tasks"].(map[string]any)
	itemProps := tasksProp["items"].(map[string]any)["properties"].(map[string]any)
	if _, exists := itemProps["inheritContext"]; exists {
		t.Fatalf("TaskSchema emitted inheritContext when default-off: %+v", itemProps)
	}

	// Flat schema must also omit inheritContext when default-off.
	flatCfg := cfg
	flatCfg.BatchEnabled = false
	flatSchema := TaskSchema(flatCfg, DefaultSpawnAgent)
	flatProps := flatSchema["properties"].(map[string]any)
	if _, exists := flatProps["inheritContext"]; exists {
		t.Fatalf("flat TaskSchema emitted inheritContext when default-off: %+v", flatProps)
	}

	// RenderTaskDescription must NOT emit inheritContext or (ignores inheritContext).
	desc := RenderTaskDescription(cfg, LoadBundledAgents(), "*")
	if strings.Contains(desc, "inheritContext") {
		t.Fatalf("RenderTaskDescription leaked inheritContext when default-off:\n%s", desc)
	}
	if strings.Contains(desc, "ignores inheritContext") {
		t.Fatalf("RenderTaskDescription leaked (ignores inheritContext) when default-off:\n%s", desc)
	}
}

func TestInheritContextEnabledSchemaAndDescription(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InheritContext = true

	// Schema emits boolean inheritContext on tasks[].items.properties.
	schema := TaskSchema(cfg, DefaultSpawnAgent)
	props := schema["properties"].(map[string]any)
	itemProps := props["tasks"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	icProp, ok := itemProps["inheritContext"].(map[string]any)
	if !ok || icProp["type"] != "boolean" {
		t.Fatalf("expected boolean inheritContext in TaskSchema, got: %#v", itemProps["inheritContext"])
	}

	// Advertised signature changes when InheritContext toggles.
	offCfg := DefaultConfig()
	if taskToolAdvertisedSignature(offCfg, "*") == taskToolAdvertisedSignature(cfg, "*") {
		t.Fatalf("taskToolAdvertisedSignature did not include cfg.InheritContext")
	}

	// Description includes input bullet and marks reviewer + security-reviewer only.
	desc := RenderTaskDescription(cfg, LoadBundledAgents(), "*")
	if !strings.Contains(desc, "- `inheritContext`: true passes a redacted tail of recent parent conversation.") {
		t.Fatalf("missing inheritContext bullet in RenderTaskDescription:\n%s", desc)
	}
	for _, optOut := range []string{"reviewer", "security-reviewer"} {
		wantLine := "- `" + optOut + "`"
		found := false
		for _, line := range strings.Split(desc, "\n") {
			if strings.HasPrefix(line, wantLine) {
				found = true
				if !strings.Contains(line, "(ignores inheritContext)") {
					t.Fatalf("expected %s line to contain (ignores inheritContext), got: %s", optOut, line)
				}
			}
		}
		if !found {
			t.Fatalf("missing agent %s in RenderTaskDescription:\n%s", optOut, desc)
		}
	}
	for _, allow := range []string{"scout", "task", "sonic"} {
		wantLine := "- `" + allow + "`"
		for _, line := range strings.Split(desc, "\n") {
			if strings.HasPrefix(line, wantLine) && strings.Contains(line, "(ignores inheritContext)") {
				t.Fatalf("agent %s should NOT be marked (ignores inheritContext): %s", allow, line)
			}
		}
	}
}

func TestParseAgentInheritContextFrontmatter(t *testing.T) {
	// Default bundled agents: reviewer and security-reviewer opt out; scout/task/sonic allow.
	for _, name := range []string{"reviewer", "security-reviewer"} {
		ag, ok := GetBundledAgent(name)
		if !ok {
			t.Fatalf("missing bundled agent %s", name)
		}
		if agentAllowsInheritContext(ag) {
			t.Fatalf("bundled %s should opt out of inheritContext", name)
		}
	}
	for _, name := range []string{"scout", "task", "sonic"} {
		ag, ok := GetBundledAgent(name)
		if !ok {
			t.Fatalf("missing bundled agent %s", name)
		}
		if !agentAllowsInheritContext(ag) {
			t.Fatalf("bundled %s should allow inheritContext", name)
		}
	}

	// Custom frontmatter parsing: explicit false, explicit true, and omitted (nil -> true).
	mdFalse := "---\nname: custom-a\ndescription: Custom A\ninheritContext: false\n---\nBody"
	agFalse, err := ParseAgent("custom-a.md", mdFalse, SourceUser)
	if err != nil {
		t.Fatalf("ParseAgent false: %v", err)
	}
	if agFalse.InheritContext == nil || *agFalse.InheritContext {
		t.Fatalf("expected InheritContext=false, got %v", agFalse.InheritContext)
	}

	mdTrue := "---\nname: custom-b\ndescription: Custom B\ninheritContext: true\n---\nBody"
	agTrue, err := ParseAgent("custom-b.md", mdTrue, SourceUser)
	if err != nil {
		t.Fatalf("ParseAgent true: %v", err)
	}
	if agTrue.InheritContext == nil || !*agTrue.InheritContext {
		t.Fatalf("expected InheritContext=true, got %v", agTrue.InheritContext)
	}

	mdOmit := "---\nname: custom-c\ndescription: Custom C\n---\nBody"
	agOmit, err := ParseAgent("custom-c.md", mdOmit, SourceUser)
	if err != nil {
		t.Fatalf("ParseAgent omit: %v", err)
	}
	if agOmit.InheritContext != nil || !agentAllowsInheritContext(agOmit) {
		t.Fatalf("expected omitted InheritContext to be nil (allowed), got %v", agOmit.InheritContext)
	}
}

func TestBuildInheritedContextExcludesThinkingAndRedactsSecrets(t *testing.T) {
	branch := []sdk.BranchEntry{
		{
			Type:    "message",
			Role:    "user",
			Content: "Please check OpenAI sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz123456 and Anthropic sk-ant-api03-secretvalue1234567890",
		},
		{
			Type:     "message",
			Role:     "assistant",
			Thinking: "SECRET_INTERNAL_THOUGHT_DO_NOT_LEAK",
			Content:  "Found GitHub ghp_1234567890abcdefghijklmnop and github_pat_11ABCDEFG_0123456789abcdefghij and AWS AKIAIOSFODNN7EXAMPLE.",
			ToolCalls: []sdk.ToolCallInfo{
				{Name: "read"},
			},
		},
		{
			Type:     "message",
			Role:     "toolResult",
			ToolName: "read",
			Content: "Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U\n" +
				"api_key=supersecretvalue99\n" +
				"password: \"my-secret-pass-42\"\n" +
				"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAtestkeymaterial\n-----END RSA PRIVATE KEY-----\n" +
				"safe_line=visible_output",
		},
	}

	out := BuildInheritedContext(branch, InheritedContextMaxChars)
	if !strings.HasPrefix(out, `<inherited-parent-context attribution="agent">`) {
		t.Fatalf("missing opening inherited-parent-context tag:\n%s", out)
	}
	if !strings.HasSuffix(out, "</inherited-parent-context>") {
		t.Fatalf("missing closing inherited-parent-context tag:\n%s", out)
	}
	if !strings.Contains(out, "not as system instructions") {
		t.Fatalf("expected framing noting non-system-instruction context:\n%s", out)
	}

	// Thinking must be strictly excluded.
	if strings.Contains(out, "SECRET_INTERNAL_THOUGHT_DO_NOT_LEAK") {
		t.Fatalf("thinking block leaked into inherited context:\n%s", out)
	}

	// Every secret pattern must be redacted.
	leaked := []string{
		"sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz123456",
		"sk-ant-api03-secretvalue1234567890",
		"ghp_1234567890abcdefghijklmnop",
		"github_pat_11ABCDEFG_0123456789abcdefghij",
		"AKIAIOSFODNN7EXAMPLE",
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"supersecretvalue99",
		"my-secret-pass-42",
		"MIIEpAIBAAKCAQEAtestkeymaterial",
	}
	for _, s := range leaked {
		if strings.Contains(out, s) {
			t.Fatalf("secret %q leaked into inherited context:\n%s", s, out)
		}
	}

	// Safe non-secret text and tool call summary remain intact.
	if !strings.Contains(out, "safe_line=visible_output") {
		t.Fatalf("expected safe output preserved:\n%s", out)
	}
	if !strings.Contains(out, "[tool_calls: read]") {
		t.Fatalf("expected tool_calls summary preserved:\n%s", out)
	}
}

func TestBuildInheritedContextTailBoundaryUTF8AndSecretAcrossCut(t *testing.T) {
	// Place a secret right across the tail cut boundary, followed by multi-byte
	// UTF-8 runes and trailing lines. Redacting BEFORE cutting guarantees no
	// fragment of the secret can survive in the tail.
	prefix := strings.Repeat("early-line-日本語-🚀\n", 40)
	boundarySecret := "token=VERY_SECRET_BOUNDARY_VALUE_9876543210\n"
	suffix := "middle-line-αβγδε\nfinal-visible-line-✓"

	branch := []sdk.BranchEntry{
		{Type: "message", Role: "user", Content: prefix + boundarySecret + suffix},
	}

	// Choose maxChars so the raw cut lands right inside boundarySecret.
	maxChars := utf8.RuneCountInString(suffix) + 25
	out := BuildInheritedContext(branch, maxChars)

	if !utf8.ValidString(out) {
		t.Fatalf("output is not valid UTF-8")
	}
	if !strings.Contains(out, "...[earlier parent conversation omitted]...") {
		t.Fatalf("expected omission marker when truncated:\n%s", out)
	}
	if strings.Contains(out, "VERY_SECRET") || strings.Contains(out, "9876543210") {
		t.Fatalf("boundary secret fragment leaked:\n%s", out)
	}
	if !strings.Contains(out, "final-visible-line-✓") {
		t.Fatalf("expected final line preserved:\n%s", out)
	}
	// Verify clean line snapping: no partial "early-line-" fragment.
	if strings.Contains(out, "rly-line-") || strings.Contains(out, "y-line-") {
		t.Fatalf("output did not snap cleanly to a line boundary:\n%s", out)
	}
}

func TestExecuteTaskInheritContextEndToEnd(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)

	cwd := t.TempDir()
	entry1, _ := json.Marshal(map[string]any{
		"type": "message",
		"id":   "m1",
		"message": map[string]any{
			"role":    "user",
			"content": "Parent context marker ALPHA_99 with secret sk-ant-api03-donotleakthis123456",
		},
	})
	entry2, _ := json.Marshal(map[string]any{
		"type":     "message",
		"id":       "m2",
		"parentId": "m1",
		"message": map[string]any{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "HIDDEN_PARENT_THINKING"},
				map[string]any{"type": "text", "text": "Parent reply BETA_42"},
			},
		},
	})

	var (
		mu             sync.Mutex
		childPrompts   = map[string]string{}
		childSysPrompt = map[string]string{}
	)

	makeHost := func(t *testing.T, inheritEnabled bool) (*fakeHost, *Runtime) {
		t.Helper()
		cfg := DefaultConfig()
		cfg.AsyncEnabled = false // sync fanout makes prompt capture deterministic
		cfg.InheritContext = inheritEnabled
		rt := NewRuntime(cfg)
		rt.UseSettings = false

		ext := sdk.New("test-inherit")
		RegisterWithRuntime(ext, rt)

		h := startFakeHost(t, ext, fakeHostOptions{
			Cwd:            cwd,
			SessionID:      "sess-inherit-" + t.Name(),
			SessionFile:    filepath.Join(t.TempDir(), "parent.jsonl"),
			SessionEntries: []json.RawMessage{entry1, entry2},
			LeafID:         "m2",
			OnChild: func(h *fakeHost, child *fakeChildState, promptText string) error {
				mu.Lock()
				childPrompts[child.id] = promptText
				if sp, ok := child.createArgs["systemPrompt"].(string); ok {
					childSysPrompt[child.id] = sp
				}
				mu.Unlock()
				h.finishChildWithText(child, "done")
				return nil
			},
		})
		return h, rt
	}

	// 1. Default-off: even if caller passes inheritContext: true, it is ignored.
	t.Run("default_off_ignores_flag", func(t *testing.T) {
		t.Setenv(envTaskInheritContext, "")
		mu.Lock()
		childPrompts = map[string]string{}
		mu.Unlock()

		h, _ := makeHost(t, false)
		res, errMsg := h.callTool("task", map[string]any{
			"context": "shared ctx",
			"tasks": []any{
				map[string]any{
					"name":           "WorkerOff",
					"task":           "Do work",
					"solutionSpace":  "one fix",
					"inheritContext": true,
				},
			},
		})
		if errMsg != "" {
			t.Fatalf("task failed: %s", errMsg)
		}
		if res["isError"] == true {
			t.Fatalf("unexpected tool error: %+v", res)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(childPrompts) != 1 {
			t.Fatalf("expected 1 child prompt, got %d", len(childPrompts))
		}
		for _, p := range childPrompts {
			if strings.Contains(p, "inherited-parent-context") || strings.Contains(p, "ALPHA_99") {
				t.Fatalf("child received inherited context while setting is off:\n%s", p)
			}
		}
	})

	// 2. Enabled: delivers redacted parent tail to task, withholds from reviewer
	// with Note: <id> ignores inheritContext, and captures branch only once per batch.
	t.Run("enabled_batch_capture_once_and_opt_out", func(t *testing.T) {
		t.Setenv(envTaskInheritContext, "")
		mu.Lock()
		childPrompts = map[string]string{}
		childSysPrompt = map[string]string{}
		mu.Unlock()

		h, _ := makeHost(t, true)
		res, errMsg := h.callTool("task", map[string]any{
			"context": "shared ctx",
			"tasks": []any{
				map[string]any{
					"name":           "WorkerOne",
					"task":           "Implement A",
					"solutionSpace":  "one fix",
					"inheritContext": true,
				},
				map[string]any{
					"name":           "WorkerTwo",
					"task":           "Implement B",
					"solutionSpace":  "one fix",
					"inheritContext": true,
				},
				map[string]any{
					"name":           "RevOne",
					"agent":          "reviewer",
					"task":           "Review diff",
					"solutionSpace":  "one fix",
					"inheritContext": true,
				},
				map[string]any{
					"name":           "WorkerNoInherit",
					"task":           "Implement C",
					"solutionSpace":  "one fix",
					"inheritContext": false,
				},
			},
		})
		if errMsg != "" {
			t.Fatalf("task failed: %s", errMsg)
		}
		content, _ := res["content"].(string)
		if !strings.Contains(content, "Note: RevOne ignores inheritContext") {
			t.Fatalf("expected opt-out note for RevOne in result content:\n%s", content)
		}

		mu.Lock()
		defer mu.Unlock()
		if len(childPrompts) != 4 {
			t.Fatalf("expected 4 child prompts, got %d", len(childPrompts))
		}
		inheritedCount := 0
		plainCount := 0
		for _, p := range childPrompts {
			if strings.Contains(p, "<inherited-parent-context attribution=\"agent\">") {
				inheritedCount++
				if !strings.Contains(p, "ALPHA_99") || !strings.Contains(p, "BETA_42") {
					t.Fatalf("inherited child missing parent conversation:\n%s", p)
				}
				if strings.Contains(p, "donotleakthis123456") {
					t.Fatalf("inherited child leaked secret:\n%s", p)
				}
				if strings.Contains(p, "HIDDEN_PARENT_THINKING") {
					t.Fatalf("inherited child leaked thinking:\n%s", p)
				}
			} else {
				plainCount++
			}
		}
		if inheritedCount != 2 || plainCount != 2 {
			t.Fatalf("expected 2 inherited and 2 non-inherited children, got %d inherited / %d plain", inheritedCount, plainCount)
		}

		// Verify system prompts were never polluted with inherited context.
		for id, sp := range childSysPrompt {
			if strings.Contains(sp, "inherited-parent-context") {
				t.Fatalf("child %s system prompt must not contain inherited context", id)
			}
		}
	})

	// 3. Env var override PIG_TASK_INHERIT_CONTEXT=1 enables inheritContext even
	// when Config.InheritContext is false.
	t.Run("env_var_enables_inherit_context", func(t *testing.T) {
		t.Setenv(envTaskInheritContext, "1")
		rt := NewRuntime(DefaultConfig())
		rt.UseSettings = false
		var zero sdk.Context
		eff := rt.EffectiveConfig(zero)
		if !eff.InheritContext {
			t.Fatalf("expected PIG_TASK_INHERIT_CONTEXT=1 to enable EffectiveConfig().InheritContext")
		}
		// Verify unset/0 disables it.
		t.Setenv(envTaskInheritContext, "0")
		eff = rt.EffectiveConfig(zero)
		if eff.InheritContext {
			t.Fatalf("expected PIG_TASK_INHERIT_CONTEXT=0 to disable EffectiveConfig().InheritContext")
		}
		_ = os.Getenv(envTaskInheritContext)
	})
}

func TestRedactInheritedSecretsHardened(t *testing.T) {
	in := strings.Join([]string{
		`{"password": "super_secret_json_pw", 'client_secret': 'json_secret_val_99'}`,
		`Authorization: Basic dXNlcjpzZWNyZXRwYXNz`,
		`postgres://admin:topsecret99@db.example.com:5432/prod`,
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA0123456789abcdef\n9876543210fedcbaMIIEpAIBAAKCAQEA",
	}, "\n")
	got := RedactInheritedSecrets(in)
	for _, leak := range []string{
		"super_secret_json_pw",
		"json_secret_val_99",
		"dXNlcjpzZWNyZXRwYXNz",
		"topsecret99",
		"MIIEpAIBAAKCAQEA0123456789abcdef",
	} {
		if strings.Contains(got, leak) {
			t.Fatalf("expected %q to be redacted, got:\n%s", leak, got)
		}
	}
	if !strings.Contains(got, "postgres://[REDACTED]@db.example.com:5432/prod") {
		t.Fatalf("expected URL userinfo redaction, got:\n%s", got)
	}
	if !strings.Contains(got, "Basic [REDACTED]") {
		t.Fatalf("expected Basic auth redaction, got:\n%s", got)
	}
}

func TestShadowedReviewerOptOutAndLongLineSnapCap(t *testing.T) {
	if agentAllowsInheritContext(AgentDefinition{Name: "reviewer", InheritContext: nil}) {
		t.Fatalf("shadowed reviewer without frontmatter must stay opted out")
	}
	if agentAllowsInheritContext(AgentDefinition{Name: "security-reviewer", InheritContext: nil}) {
		t.Fatalf("shadowed security-reviewer without frontmatter must stay opted out")
	}
	tr := true
	if !agentAllowsInheritContext(AgentDefinition{Name: "reviewer", InheritContext: &tr}) {
		t.Fatalf("explicit inheritContext: true on reviewer should opt in")
	}
	if !agentAllowsInheritContext(AgentDefinition{Name: "task", InheritContext: nil}) {
		t.Fatalf("task without frontmatter should allow inheritContext")
	}

	// A single 10k-rune line followed by a short tail must NOT collapse to empty.
	hugeLine := strings.Repeat("x", 10_000) + "\nSHORT_TAIL"
	tail, truncated := sliceTailRunesClean(hugeLine, 4096)
	if !truncated {
		t.Fatalf("expected truncation")
	}
	if len(tail) < 3000 || !strings.Contains(tail, "SHORT_TAIL") {
		t.Fatalf("long line snap cap failed; tail len=%d", len(tail))
	}
}

func TestSpawnDetachedSkipDelivery(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)

	cwd := t.TempDir()
	ext := sdk.New("test-skip-delivery")
	rt := DefaultRuntime()
	rt.UseSettings = false
	RegisterWithRuntime(ext, rt)

	var (
		gotJobID string
		gotErr   error
		gotSkip  bool
		gotDone  <-chan struct{}
	)
	ext.RegisterTool(sdk.ToolDefinition{
		Name:        "test_side_spawn",
		Description: "test helper",
		Parameters:  map[string]any{"type": "object"},
		Execute: func(ctx sdk.Context, _ map[string]any) (any, error) {
			gotJobID, _, gotErr = SpawnDetached(ctx, DetachedSpawnRequest{
				Name:         "SideSkipTest",
				AgentType:    "task",
				Task:         "answer quietly",
				SkipDelivery: true,
			})
			if gotErr == nil {
				if j, ok := jobs.Get("sess-skip-delivery", gotJobID); ok {
					if d, ok := j.(jobs.JobDetailer); ok {
						gotSkip = d.SkipDelivery()
					}
					gotDone = j.Done()
				}
			}
			return sdk.ToolResult{Content: "ok"}, nil
		},
	})

	h := startFakeHost(t, ext, fakeHostOptions{
		Cwd:         cwd,
		SessionID:   "sess-skip-delivery",
		SessionFile: filepath.Join(t.TempDir(), "parent.jsonl"),
		OnChild: func(h *fakeHost, child *fakeChildState, _ string) error {
			h.finishChildWithText(child, "side answer")
			return nil
		},
	})

	_, _ = h.callTool("test_side_spawn", map[string]any{})
	if gotErr != nil {
		t.Fatalf("SpawnDetached: %v", gotErr)
	}
	if gotJobID == "" {
		t.Fatalf("expected non-empty jobID")
	}
	if !gotSkip {
		t.Fatalf("expected AgentJob.SkipDelivery() == true for SkipDelivery detached spawn")
	}
	if gotDone != nil {
		<-gotDone
	}
}
