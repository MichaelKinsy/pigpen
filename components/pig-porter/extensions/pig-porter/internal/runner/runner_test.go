package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

type fakeSandbox struct {
	home     string
	pighome  string
	agent    string
	work     string
	tmp      string
	proxyURL string
	runTag   string

	mu          sync.Mutex
	netAttempts []NetAttempt
	runHandler  func(sb *fakeSandbox, bin string, args []string, env []string) (CommandResult, error)
}

func newFakeSandbox(baseDir, name string, handler func(sb *fakeSandbox, bin string, args []string, env []string) (CommandResult, error)) (*fakeSandbox, error) {
	root := filepath.Join(baseDir, name)
	sb := &fakeSandbox{
		home:       filepath.Join(root, "home"),
		pighome:    filepath.Join(root, "home", ".pig"),
		agent:      filepath.Join(root, "home", ".pig", "agent"),
		work:       filepath.Join(root, "work"),
		tmp:        filepath.Join(root, "tmp"),
		proxyURL:   "http://127.0.0.1:19999",
		runTag:     "test-" + name,
		runHandler: handler,
	}
	for _, d := range []string{sb.home, sb.pighome, sb.agent, sb.work, sb.tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	return sb, nil
}

func (f *fakeSandbox) HomeDir() string    { return f.home }
func (f *fakeSandbox) PigHomeDir() string { return f.pighome }
func (f *fakeSandbox) AgentDir() string   { return f.agent }
func (f *fakeSandbox) WorkDir() string    { return f.work }
func (f *fakeSandbox) TmpDir() string     { return f.tmp }
func (f *fakeSandbox) ProxyURL() string   { return f.proxyURL }
func (f *fakeSandbox) RunTag() string     { return f.runTag }

func (f *fakeSandbox) WriteModelsAndConfig(llmURL, protocol string, model spec.ModelSpec, trustWorkspace bool) error {
	payload := map[string]any{
		"llmURL":   llmURL,
		"protocol": protocol,
		"model":    model,
		"trust":    trustWorkspace,
	}
	raw, _ := json.Marshal(payload)
	return os.WriteFile(filepath.Join(f.agent, "models.json"), raw, 0o644)
}

func (f *fakeSandbox) SeedFiles(baseDir string, files map[string]string) error {
	for rel, content := range files {
		full := filepath.Join(baseDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeSandbox) InitGitRepo() error {
	return os.MkdirAll(filepath.Join(f.work, ".git"), 0o755)
}

func (f *fakeSandbox) CleanEnv(extra map[string]string) []string {
	env := []string{
		"HOME=" + f.home,
		"PIG_CODING_AGENT_DIR=" + f.agent,
		"PORTER_RUN_TAG=" + f.runTag,
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

func (f *fakeSandbox) RunCmd(_ context.Context, bin string, args []string, env []string, _ time.Duration) (CommandResult, error) {
	if f.runHandler == nil {
		return CommandResult{ExitCode: 0}, nil
	}
	return f.runHandler(f, bin, args, env)
}

func (f *fakeSandbox) NetAttempts() []NetAttempt {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]NetAttempt(nil), f.netAttempts...)
}

func (f *fakeSandbox) Close() error { return nil }

type fakeMockLLM struct {
	mu       sync.Mutex
	requests []RecordedLLMRequest
}

func (m *fakeMockLLM) BaseURL(protocol string) string {
	if protocol == "anthropic" {
		return "http://127.0.0.1:18080"
	}
	return "http://127.0.0.1:18080/v1"
}

func (m *fakeMockLLM) Snapshot() []RecordedLLMRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]RecordedLLMRequest(nil), m.requests...)
}

func (m *fakeMockLLM) WaitForTurns(_ int, _ time.Duration) error { return nil }
func (m *fakeMockLLM) Close() error                              { return nil }

func TestRunDropIn_DetectsUpstreamMutation(t *testing.T) {
	llm := &fakeMockLLM{
		requests: []RecordedLLMRequest{
			{Role: "parent", ToolNames: []string{"read", "bash"}, RawBody: `{"messages":[{"role":"user","content":"verify"}]}`},
		},
	}

	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			return newFakeSandbox(baseDir, name, func(sb *fakeSandbox, _ string, _ []string, _ []string) (CommandResult, error) {
				// Simulate a buggy Piglet mutating ~/.omp/agent/config.yml!
				target := filepath.Join(sb.HomeDir(), ".omp", "agent", "config.yml")
				if err := os.WriteFile(target, []byte("mutated: true\n"), 0o644); err != nil {
					return CommandResult{ExitCode: 1}, err
				}
				stdout := `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"DONE"}]}}`
				return CommandResult{ExitCode: 0, Stdout: stdout}, nil
			})
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return llm, nil
		},
	}

	suite := &spec.Suite{Name: "omp-dropin", Agent: "oh-my-pig", Protocol: "openai"}
	contract := spec.DropInContract{
		ID: "omp-readonly",
		UpstreamFiles: map[string]string{
			".omp/agent/config.yml": "theme: nord\n",
		},
		Expect: spec.ExpectSpec{
			FinalTextContains: []string{"DONE"},
		},
	}

	res := RunDropIn(context.Background(), "/fake/piglet", suite, contract, deps)
	if res.Status != StatusFail {
		t.Fatalf("expected DropIn to FAIL on upstream mutation, got %s", res.Status)
	}
	joined := strings.Join(res.Failures, "\n")
	if !strings.Contains(joined, "upstream read-only violation") || !strings.Contains(joined, ".omp/agent/config.yml") {
		t.Fatalf("expected upstream read-only violation message, got:\n%s", joined)
	}
}

func TestRunDropIn_PassesWhenUpstreamUntouched(t *testing.T) {
	llm := &fakeMockLLM{
		requests: []RecordedLLMRequest{
			{Role: "parent", ToolNames: []string{"read", "edit"}, RawBody: `{"messages":[{"role":"system","content":"upstream-config-loaded"}]}`},
		},
	}

	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			return newFakeSandbox(baseDir, name, func(sb *fakeSandbox, _ string, _ []string, _ []string) (CommandResult, error) {
				// Verify PigFiles and WorkspaceFiles were seeded properly, write only inside WorkDir.
				if _, err := os.Stat(filepath.Join(sb.AgentDir(), "override.yml")); err != nil {
					return CommandResult{ExitCode: 2}, err
				}
				if err := os.WriteFile(filepath.Join(sb.WorkDir(), "out.txt"), []byte("clean-dropin"), 0o644); err != nil {
					return CommandResult{ExitCode: 2}, err
				}
				stdout := strings.Join([]string{
					`{"type":"tool_execution_start","toolCallId":"c1","toolName":"read"}`,
					`{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","isError":false,"result":{"content":[{"type":"text","text":"theme: nord"}]}}`,
					`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"DROPIN_OK"}]}}`,
				}, "\n")
				return CommandResult{ExitCode: 0, Stdout: stdout}, nil
			})
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return llm, nil
		},
	}

	suite := &spec.Suite{Name: "omp-dropin", Agent: "oh-my-pig", Protocol: "openai"}
	contract := spec.DropInContract{
		ID: "omp-clean",
		UpstreamFiles: map[string]string{
			".omp/agent/config.yml": "theme: nord\n",
			".claude/settings.json": `{"mode":"default"}`,
		},
		PigFiles: map[string]string{
			"{{AGENT_DIR}}/override.yml": "pig: wins\n",
		},
		WorkspaceFiles: map[string]string{
			"README.txt": "hello\n",
		},
		Expect: spec.ExpectSpec{
			ToolsPresent:        []string{"read", "edit"},
			ToolsAbsent:         []string{"web_search"},
			ToolResultContains:  map[string]string{"c1": "theme: nord"},
			ToolResultIsError:   map[string]bool{"read": false},
			FinalTextContains:   []string{"DROPIN_OK"},
			RequestBodyContains: []string{"upstream-config-loaded"},
			FilesExist:          []string{"out.txt"},
			FilesAbsent:         []string{"should-not-exist.txt"},
			FilesContain:        map[string]string{"out.txt": "clean-dropin"},
		},
	}

	res := RunDropIn(context.Background(), "/fake/piglet", suite, contract, deps)
	if res.Status != StatusPass {
		t.Fatalf("expected DropIn PASS, got %s; failures: %v", res.Status, res.Failures)
	}
}

func TestRunScenario_ToolAssertionsAndFailureModes(t *testing.T) {
	llm := &fakeMockLLM{
		requests: []RecordedLLMRequest{
			{Role: "parent", ToolNames: []string{"bash", "read", "forbidden_tool"}, RawBody: `{"model":"porter-1"}`},
			{Role: "child", ToolNames: []string{"child_helper"}, RawBody: `{"role":"child"}`},
		},
	}

	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			sb, err := newFakeSandbox(baseDir, name, func(_ *fakeSandbox, _ string, _ []string, _ []string) (CommandResult, error) {
				stdout := strings.Join([]string{
					`{"type":"tool_execution_start","toolCallId":"call_1","toolName":"bash"}`,
					`{"type":"tool_execution_end","toolCallId":"call_1","toolName":"bash","isError":true,"result":{"content":[{"type":"text","text":"git guard refused force push"}]}}`,
					`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"GUARD_"}}`,
					`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"REFUSED"}}`,
				}, "\n")
				return CommandResult{ExitCode: 0, Stdout: stdout}, nil
			})
			return sb, err
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return llm, nil
		},
	}

	suite := &spec.Suite{Name: "e2e-suite", Agent: "oh-my-pig", Protocol: "openai"}

	// Passing scenario checking tool error result, streamed final text, and child tools.
	passSc := spec.Scenario{
		ID:      "git-guard",
		InitGit: true,
		Expect: spec.ExpectSpec{
			ToolsPresent:         []string{"bash", "read"},
			ToolsAbsent:          []string{"never_registered"},
			ChildToolsPresent:    []string{"child_helper"},
			ToolResultContains:   map[string]string{"bash": "git guard refused"},
			ToolResultIsError:    map[string]bool{"call_1": true},
			FinalTextContains:    []string{"GUARD_REFUSED"},
			FinalTextNotContains: []string{"PUSHED"},
		},
	}
	passRes := RunScenario(context.Background(), "/fake/piglet", suite, passSc, deps)
	if passRes.Status != StatusPass {
		t.Fatalf("expected Scenario PASS, got %s; failures: %v", passRes.Status, passRes.Failures)
	}

	// Failing scenario catching forbidden tool, missing tool, wrong isError, and wrong result substring.
	failSc := spec.Scenario{
		ID: "bad-expectations",
		Expect: spec.ExpectSpec{
			ToolsPresent:       []string{"missing_tool"},
			ToolsAbsent:        []string{"forbidden_tool"},
			ToolResultContains: map[string]string{"call_1": "not-in-output"},
			ToolResultIsError:  map[string]bool{"call_1": false},
		},
	}
	failRes := RunScenario(context.Background(), "/fake/piglet", suite, failSc, deps)
	if failRes.Status != StatusFail {
		t.Fatalf("expected Scenario FAIL, got %s", failRes.Status)
	}
	joined := strings.Join(failRes.Failures, "\n")
	for _, want := range []string{
		`expected advertised tool "missing_tool"`,
		`forbidden tool "forbidden_tool"`,
		`toolResultContains["call_1"]`,
		`toolResultIsError["call_1"]`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected failure containing %q, got:\n%s", want, joined)
		}
	}
}

func TestRunSuite_FilteringSkipTernAllowlistAndReportFormatting(t *testing.T) {
	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			sb, err := newFakeSandbox(baseDir, name, func(_ *fakeSandbox, _ string, _ []string, _ []string) (CommandResult, error) {
				return CommandResult{
					ExitCode: 0,
					Stdout:   `{"type":"agent_end","messages":[{"role":"assistant","content":"ALL_GOOD"}]}`,
				}, nil
			})
			if err == nil && strings.Contains(name, "net-leak") {
				sb.netAttempts = []NetAttempt{{Method: "CONNECT", Target: "api.example.com:443"}}
			}
			return sb, err
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return &fakeMockLLM{}, nil
		},
		VerifyAllowlist: func(_, _ string) ([]string, error) {
			return []string{"stale-entry-1: ref missing"}, nil
		},
	}

	suite := &spec.Suite{
		Name:          "demo-suite",
		Agent:         "oh-my-pig",
		Binary:        "/fake/oh-my-pig",
		AllowlistFile: "allowlist.json",
		BaseDir:       t.TempDir(),
		DropIn: []spec.DropInContract{
			{
				ID:            "drop-ok",
				UpstreamFiles: map[string]string{".omp/a.txt": "1"},
				Expect:        spec.ExpectSpec{FinalTextContains: []string{"ALL_GOOD"}},
			},
		},
		Scenarios: []spec.Scenario{
			{
				ID:     "net-leak",
				Expect: spec.ExpectSpec{FinalTextContains: []string{"ALL_GOOD"}},
			},
			{
				ID:     "filtered-out",
				Expect: spec.ExpectSpec{FinalTextContains: []string{"ALL_GOOD"}},
			},
		},
		TernSuites: []spec.TernScenario{
			{ID: "splash-check", Description: "Tern visual check"},
		},
	}

	report, err := RunSuite(context.Background(), suite, RunOptions{
		Only:     []string{"drop-ok,net-leak,splash-check"},
		SkipTern: true,
	}, deps)
	if err != nil {
		t.Fatalf("RunSuite returned error: %v", err)
	}

	if report.OK() {
		t.Fatalf("expected report.OK() == false due to allowlist + net-leak failures")
	}
	if report.Passed != 1 || report.Failed != 2 || report.Skipped != 1 {
		t.Fatalf("unexpected counts: passed=%d failed=%d skipped=%d", report.Passed, report.Failed, report.Skipped)
	}
	if len(report.NetAttempts) != 1 || report.NetAttempts[0].Target != "api.example.com:443" {
		t.Fatalf("expected 1 net attempt, got %+v", report.NetAttempts)
	}

	md := report.FormatMarkdown()
	for _, want := range []string{
		"# Porter Suite Report: demo-suite",
		"**FAIL**",
		"## Allowlist Errors",
		"stale-entry-1: ref missing",
		"| `dropin` | `drop-ok` | **PASS** |",
		"| `e2e` | `net-leak` | **FAIL** |",
		"| `tern` | `splash-check` | **SKIP** |",
		"skipped via --skip-tern",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown report missing %q:\n%s", want, md)
		}
	}

	jsonStr, err := report.FormatJSON()
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var decoded SuiteReport
	if err := json.Unmarshal([]byte(jsonStr), &decoded); err != nil {
		t.Fatalf("FormatJSON produced invalid JSON: %v", err)
	}
	if decoded.Suite != "demo-suite" || decoded.Failed != 2 || decoded.Skipped != 1 {
		t.Fatalf("round-trip JSON mismatch: %+v", decoded)
	}
}

func TestRunSuite_NilSuiteErrors(t *testing.T) {
	if _, err := RunSuite(context.Background(), nil, RunOptions{}, RunnerDeps{}); err == nil {
		t.Fatalf("expected error for nil suite")
	}
}

func TestRunDropIn_ExpectAppendOnlyAndPollutionDetection(t *testing.T) {
	baseContent := "{\"turn\":1,\"text\":\"hello\"}\n"

	makeDeps := func(mutate func(home string)) RunnerDeps {
		return RunnerDeps{
			NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
				return newFakeSandbox(baseDir, name, func(sb *fakeSandbox, _ string, _ []string, _ []string) (CommandResult, error) {
					if mutate != nil {
						mutate(sb.HomeDir())
					}
					return CommandResult{
						ExitCode: 0,
						Stdout:   `{"type":"message_end","message":{"role":"assistant","content":"WRITEBACK_OK"}}` + "\n",
					}, nil
				})
			},
			NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
				return &fakeMockLLM{}, nil
			},
		}
	}

	contract := spec.DropInContract{
		ID: "session-writeback",
		UpstreamFiles: map[string]string{
			".codex/sessions/s1.jsonl": baseContent,
			".codex/config.toml":       "model = \"o3\"\n",
		},
		ExpectAppendOnly: []string{".codex/sessions/s1.jsonl"},
		Expect: spec.ExpectSpec{
			FinalTextContains: []string{"WRITEBACK_OK"},
		},
	}

	// 1. Valid append-only write-back -> PASS.
	passRes := RunDropIn(context.Background(), "/fake/bin", nil, contract, makeDeps(func(home string) {
		p := filepath.Join(home, ".codex", "sessions", "s1.jsonl")
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
		if f != nil {
			_, _ = f.WriteString("{\"turn\":2,\"text\":\"appended\"}\n")
			_ = f.Close()
		}
	}))
	if passRes.Status != StatusPass {
		t.Fatalf("expected PASS on valid append-only write-back, got %s: %+v", passRes.Status, passRes.Failures)
	}

	// 2. Rewritten/truncated prefix -> FAIL.
	rewriteRes := RunDropIn(context.Background(), "/fake/bin", nil, contract, makeDeps(func(home string) {
		p := filepath.Join(home, ".codex", "sessions", "s1.jsonl")
		_ = os.WriteFile(p, []byte("{\"turn\":1,\"text\":\"CLOBBERED\"}\n{\"turn\":2}\n"), 0o644)
	}))
	if rewriteRes.Status != StatusFail || !strings.Contains(strings.Join(rewriteRes.Failures, "\n"), "rewritten or truncated") {
		t.Fatalf("expected prefix rewrite failure, got %s: %+v", rewriteRes.Status, rewriteRes.Failures)
	}

	// 3. Unchanged (not appended) -> FAIL.
	noopRes := RunDropIn(context.Background(), "/fake/bin", nil, contract, makeDeps(nil))
	if noopRes.Status != StatusFail || !strings.Contains(strings.Join(noopRes.Failures, "\n"), "was not appended to") {
		t.Fatalf("expected not-appended failure, got %s: %+v", noopRes.Status, noopRes.Failures)
	}

	// 4. Unexpected newly created file inside seeded .codex dir -> FAIL unless AllowNewFiles lists it.
	polluteRes := RunDropIn(context.Background(), "/fake/bin", nil, contract, makeDeps(func(home string) {
		p := filepath.Join(home, ".codex", "sessions", "s1.jsonl")
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
		if f != nil {
			_, _ = f.WriteString("{\"turn\":2}\n")
			_ = f.Close()
		}
		_ = os.WriteFile(filepath.Join(home, ".codex", "rogue.tmp"), []byte("junk"), 0o644)
	}))
	if polluteRes.Status != StatusFail || !strings.Contains(strings.Join(polluteRes.Failures, "\n"), "upstream pollution violation") {
		t.Fatalf("expected upstream pollution violation, got %s: %+v", polluteRes.Status, polluteRes.Failures)
	}

	// 5. Same new file listed in AllowNewFiles -> PASS.
	contractAllowed := contract
	contractAllowed.AllowNewFiles = []string{".codex/rogue.tmp"}
	allowedRes := RunDropIn(context.Background(), "/fake/bin", nil, contractAllowed, makeDeps(func(home string) {
		p := filepath.Join(home, ".codex", "sessions", "s1.jsonl")
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
		if f != nil {
			_, _ = f.WriteString("{\"turn\":2}\n")
			_ = f.Close()
		}
		_ = os.WriteFile(filepath.Join(home, ".codex", "rogue.tmp"), []byte("junk"), 0o644)
	}))
	if allowedRes.Status != StatusPass {
		t.Fatalf("expected PASS when new file is listed in AllowNewFiles, got %s: %+v", allowedRes.Status, allowedRes.Failures)
	}
}

func TestRunSuite_PartialRunPortMapAndStrictMode(t *testing.T) {
	deps := RunnerDeps{
		NewSandbox: func(baseDir, name string) (SandboxEnv, error) {
			return newFakeSandbox(baseDir, name, func(_ *fakeSandbox, _ string, _ []string, _ []string) (CommandResult, error) {
				return CommandResult{
					ExitCode: 0,
					Stdout:   `{"type":"message_end","message":{"role":"assistant","content":"OK"}}` + "\n",
				}, nil
			})
		},
		NewMockLLM: func(_ MockLLMConfig) (MockLLM, error) {
			return &fakeMockLLM{}, nil
		},
		VerifyPortMap: func(_, _ string, passedCases, _ map[string]string) (string, []string, error) {
			if passedCases != nil {
				t.Errorf("expected nil passedCases on partial run")
			}
			return "100.0% (1/1)", nil, nil
		},
	}
	suite := &spec.Suite{
		Name:        "partial-suite",
		Binary:      "/fake/bin",
		PortMapFile: "portmap.json",
		BaseDir:     t.TempDir(),
		Scenarios: []spec.Scenario{
			{ID: "s1", Expect: spec.ExpectSpec{FinalTextContains: []string{"OK"}}},
		},
	}

	// Non-strict partial run notes "(partial run: declared-only)" and passes.
	rep, err := RunSuite(context.Background(), suite, RunOptions{Only: []string{"s1"}}, deps)
	if err != nil {
		t.Fatalf("RunSuite: %v", err)
	}
	if !rep.PartialRun {
		t.Fatalf("expected report.PartialRun == true")
	}
	if !strings.Contains(rep.PortMapSummary, "(partial run: declared-only)") {
		t.Fatalf("expected partial-run note in PortMapSummary, got %q", rep.PortMapSummary)
	}
	if !rep.OK() {
		t.Fatalf("expected non-strict partial run to pass, got %+v", rep.Cases)
	}

	// Strict partial run fails.
	strictRep, err := RunSuite(context.Background(), suite, RunOptions{Only: []string{"s1"}, Strict: true}, deps)
	if err != nil {
		t.Fatalf("RunSuite strict: %v", err)
	}
	if strictRep.OK() {
		t.Fatalf("expected strict partial run to fail")
	}
}

func TestSanitizePTYEnv(t *testing.T) {
	toMap := func(env []string) map[string]string {
		m := make(map[string]string, len(env))
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok {
				m[k] = v
			}
		}
		return m
	}

	// 1. Strips inherited NO_COLOR and upgrades TERM=dumb + missing COLORTERM.
	got := toMap(sanitizePTYEnv([]string{"HOME=/tmp/h", "NO_COLOR=1", "TERM=dumb"}, nil))
	if _, exists := got["NO_COLOR"]; exists {
		t.Fatalf("expected NO_COLOR to be stripped by default, got %+v", got)
	}
	if got["TERM"] != "xterm-256color" {
		t.Fatalf("expected TERM=xterm-256color, got %q", got["TERM"])
	}
	if got["COLORTERM"] != "truecolor" {
		t.Fatalf("expected COLORTERM=truecolor, got %q", got["COLORTERM"])
	}

	// 2. Preserves explicit NO_COLOR / TERM / COLORTERM overrides from scenario Env.
	explicit := map[string]string{"NO_COLOR": "1", "TERM": "dumb", "COLORTERM": ""}
	gotExplicit := toMap(sanitizePTYEnv([]string{"NO_COLOR=1", "TERM=dumb", "COLORTERM="}, explicit))
	if gotExplicit["NO_COLOR"] != "1" || gotExplicit["TERM"] != "dumb" || gotExplicit["COLORTERM"] != "" {
		t.Fatalf("expected explicit env overrides to be preserved, got %+v", gotExplicit)
	}
}
