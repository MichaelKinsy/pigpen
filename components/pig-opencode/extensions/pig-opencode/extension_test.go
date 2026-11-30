package pigopencode

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestStripJSONCAndConfigLoading(t *testing.T) {
	tmp := t.TempDir()
	xdg := filepath.Join(tmp, "xdg")
	project := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(xdg, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".opencode", "skills", "go-lint"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".opencode", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".opencode", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Mark project as git root so ancestor walk stops there.
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	globalCfg := `{
		// Global comment
		"model": "anthropic/claude-sonnet-4-5",
		"theme": "dracula",
		/* Block comment */
		"permission": {
			"bash": "allow",
		},
	}`
	globalPath := filepath.Join(xdg, "opencode", "opencode.jsonc")
	if err := os.WriteFile(globalPath, []byte(globalCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	projectCfg := `{
		"theme": "catppuccin",
		"tool_output": { "max_bytes": 65536, "max_lines": 1500, },
	}`
	projectPath := filepath.Join(project, "opencode.jsonc")
	if err := os.WriteFile(projectPath, []byte(projectCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	skillMD := "---\nname: go-lint\ndescription: Run Go linters\n---\nAlways run go vet.\n"
	if err := os.WriteFile(filepath.Join(project, ".opencode", "skills", "go-lint", "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatal(err)
	}
	agentMD := "---\ndescription: Security reviewer\nmode: primary\n---\nFocus on security.\n"
	if err := os.WriteFile(filepath.Join(project, ".opencode", "agents", "sec.md"), []byte(agentMD), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdMD := "---\ndescription: Run tests\n---\nRun tests for $ARGUMENTS\n"
	if err := os.WriteFile(filepath.Join(project, ".opencode", "commands", "test.md"), []byte(cmdMD), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("Project rules."), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("OPENCODE_PERMISSION", "")
	t.Setenv("OPENCODE_DISABLE_PROJECT_CONFIG", "")

	// Record mtime before load to assert read-only non-mutation.
	statBefore, err := os.Stat(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	cfg := LoadOpenCodeConfig(project)
	if cfg.Model != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("expected global model, got %q", cfg.Model)
	}
	if cfg.Theme != "catppuccin" {
		t.Fatalf("expected project theme override catppuccin, got %q", cfg.Theme)
	}
	if cfg.ToolOutput.MaxBytes != 65536 || cfg.ToolOutput.MaxLines != 1500 {
		t.Fatalf("unexpected tool_output: %+v", cfg.ToolOutput)
	}
	if _, ok := cfg.DiscoveredSkills["go-lint"]; !ok {
		t.Fatalf("expected skill go-lint to be discovered")
	}
	if _, ok := cfg.CustomAgents["sec"]; !ok {
		t.Fatalf("expected custom agent sec to be discovered")
	}
	if _, ok := cfg.CustomCommands["test"]; !ok {
		t.Fatalf("expected custom command test to be discovered")
	}
	if len(cfg.InstructionFiles) == 0 {
		t.Fatalf("expected AGENTS.md instruction file to be discovered")
	}

	statAfter, err := os.Stat(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !statAfter.ModTime().Equal(statBefore.ModTime()) {
		t.Fatalf("global config file was mutated during read-only load")
	}
}

func TestMalformedConfigNonFatal(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "opencode.json"), []byte("{not valid json"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "empty-xdg"))
	t.Setenv("OPENCODE_CONFIG_CONTENT", "{also bad")

	cfg := LoadOpenCodeConfig(tmp)
	if len(cfg.Warnings) < 2 {
		t.Fatalf("expected at least 2 warnings for malformed configs, got %v", cfg.Warnings)
	}
	if cfg.Theme != "opencode" {
		t.Fatalf("expected default theme opencode, got %q", cfg.Theme)
	}
}

func TestPermissionEngineLastMatchWinsAndPlanMode(t *testing.T) {
	cfg := &OpenCodeConfig{
		PermissionRules: []PermissionRule{
			{Permission: "bash", Pattern: "*", Action: ActionDeny},
			{Permission: "bash", Pattern: "git status*", Action: ActionAllow},
		},
	}

	buildEng := NewPermissionEngine("build", cfg)
	if got := buildEng.Evaluate("bash", "rm -rf /"); got != ActionDeny {
		t.Fatalf("expected deny for rm -rf, got %s", got)
	}
	if got := buildEng.Evaluate("bash", "git status -s"); got != ActionAllow {
		t.Fatalf("expected allow for git status, got %s", got)
	}
	if got := buildEng.Evaluate("read", ".env"); got != ActionAsk {
		t.Fatalf("expected ask for .env, got %s", got)
	}
	if got := buildEng.Evaluate("read", ".env.example"); got != ActionAllow {
		t.Fatalf("expected allow for .env.example, got %s", got)
	}

	planEng := NewPermissionEngine("plan", nil)
	if got := planEng.Evaluate("edit", "src/main.go"); got != ActionDeny {
		t.Fatalf("expected plan mode to deny edit on src/main.go, got %s", got)
	}
	if got := planEng.Evaluate("edit", ".opencode/plans/design.md"); got != ActionAllow {
		t.Fatalf("expected plan mode to allow edit on .opencode/plans/design.md, got %s", got)
	}
	if err := planEng.Check(sdk.Context{}, "bash", "rm -rf build/", "plan"); err == nil {
		t.Fatalf("expected plan mode to deny mutating bash command")
	}
	if err := planEng.Check(sdk.Context{}, "bash", "git status", "plan"); err != nil {
		t.Fatalf("expected plan mode to allow read-only bash command, got %v", err)
	}
}

func TestReadToolFileDirOffsetAndAgentsMD(t *testing.T) {
	tmp := t.TempDir()
	sub := filepath.Join(tmp, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "AGENTS.md"), []byte("Use strict error handling."), 0o644); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(sub, "hello.txt")
	if err := os.WriteFile(filePath, []byte("line1\nline2\nline3\nline4\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := newRuntimeState(tmp)

	res, err := st.handleRead(sdk.Context{}, map[string]any{
		"path":   filePath,
		"offset": 2,
		"limit":  2,
	})
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	tr := res.(sdk.ToolResult)
	if !strings.Contains(tr.Content, "2: line2") || !strings.Contains(tr.Content, "3: line3") {
		t.Fatalf("unexpected read content:\n%s", tr.Content)
	}
	if !strings.Contains(tr.Content, "[Output truncated. Continue reading with offset: 4]") {
		t.Fatalf("expected v2.4.3 pagination footer, got:\n%s", tr.Content)
	}
	if !strings.Contains(tr.Content, "<system-reminder>") || !strings.Contains(tr.Content, "Use strict error handling.") {
		t.Fatalf("expected upward AGENTS.md system reminder, got:\n%s", tr.Content)
	}

	// Negative offset tail read (v2.4.3).
	tailRes, err := st.handleRead(sdk.Context{}, map[string]any{
		"path":   filePath,
		"offset": -2,
	})
	if err != nil {
		t.Fatalf("negative offset read failed: %v", err)
	}
	if !strings.Contains(tailRes.(sdk.ToolResult).Content, "3: line3") || !strings.Contains(tailRes.(sdk.ToolResult).Content, "4: line4") {
		t.Fatalf("unexpected tail read:\n%s", tailRes.(sdk.ToolResult).Content)
	}

	// Directory listing.
	dirRes, err := st.handleRead(sdk.Context{}, map[string]any{"path": tmp})
	if err != nil {
		t.Fatalf("dir read failed: %v", err)
	}
	dirTR := dirRes.(sdk.ToolResult)
	if !strings.Contains(dirTR.Content, "pkg/") {
		t.Fatalf("unexpected dir listing:\n%s", dirTR.Content)
	}
}

func TestEditWriteBashGlobGrepTodoSkillWebFetch(t *testing.T) {
	tmp := t.TempDir()
	st := newRuntimeState(tmp)

	// 1. write
	target := filepath.Join(tmp, "src", "app.ts")
	wRes, err := st.handleWrite(sdk.Context{}, map[string]any{
		"filePath": target,
		"content":  "function greet() {\n    console.log('hi');\n    return 1;\n}\n",
	})
	if err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if wRes.(sdk.ToolResult).Content != "Wrote file successfully." {
		t.Fatalf("unexpected write response: %+v", wRes)
	}

	// 2. edit (fuzzy indentation + replaceAll)
	eRes, err := st.handleEdit(sdk.Context{}, map[string]any{
		"filePath":  target,
		"oldString": "  console.log('hi');",
		"newString": "    console.log('hello');",
	})
	if err != nil {
		t.Fatalf("fuzzy edit failed: %v", err)
	}
	if details, ok := eRes.(sdk.ToolResult).Details.(map[string]any); !ok || details["patch"] == "" {
		t.Fatalf("expected unified diff patch in edit details")
	}

	// 3. glob
	gRes, err := st.handleGlob(sdk.Context{}, map[string]any{
		"pattern": "**/*.ts",
		"path":    tmp,
	})
	if err != nil {
		t.Fatalf("glob failed: %v", err)
	}
	if !strings.Contains(gRes.(sdk.ToolResult).Content, target) {
		t.Fatalf("glob missed %s: %s", target, gRes.(sdk.ToolResult).Content)
	}

	// 4. grep with brace include
	grRes, err := st.handleGrep(sdk.Context{}, map[string]any{
		"pattern": "hello",
		"path":    tmp,
		"include": "*.{ts,tsx}",
	})
	if err != nil {
		t.Fatalf("grep failed: %v", err)
	}
	if !strings.Contains(grRes.(sdk.ToolResult).Content, "Found 1 matches") {
		t.Fatalf("unexpected grep output: %s", grRes.(sdk.ToolResult).Content)
	}

	// 5. bash
	bRes, err := st.handleBash(sdk.Context{}, map[string]any{
		"command": "echo ok-bash",
		"workdir": tmp,
	})
	if err != nil {
		t.Fatalf("bash failed: %v", err)
	}
	if !strings.Contains(bRes.(sdk.ToolResult).Content, "ok-bash") {
		t.Fatalf("unexpected bash output: %s", bRes.(sdk.ToolResult).Content)
	}

	// 6. todowrite
	tRes, err := st.handleTodoWrite(sdk.Context{}, map[string]any{
		"todos": []map[string]any{
			{"content": "Ship pig-opencode", "status": "in_progress", "priority": "high"},
		},
	})
	if err != nil {
		t.Fatalf("todowrite failed: %v", err)
	}
	if !strings.Contains(tRes.(sdk.ToolResult).Content, "Ship pig-opencode") {
		t.Fatalf("unexpected todowrite output: %s", tRes.(sdk.ToolResult).Content)
	}

	// 7. skill
	st.cfg.DiscoveredSkills["demo"] = SkillDef{
		Name:       "demo",
		Content:    "Demo instructions.",
		BaseDir:    tmp,
		SourcePath: filepath.Join(tmp, "SKILL.md"),
	}
	skRes, err := st.handleSkill(sdk.Context{}, map[string]any{"name": "demo"})
	if err != nil {
		t.Fatalf("skill failed: %v", err)
	}
	if !strings.Contains(skRes.(sdk.ToolResult).Content, "<skill_content name=\"demo\">") {
		t.Fatalf("unexpected skill output: %s", skRes.(sdk.ToolResult).Content)
	}

	// 8. webfetch against httptest loopback
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "opencode" {
			t.Errorf("expected User-Agent opencode, got %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><h1>Hello</h1><p>World</p></body></html>"))
	}))
	defer srv.Close()

	wfRes, err := st.handleWebFetch(sdk.Context{}, map[string]any{
		"url":    srv.URL,
		"format": "markdown",
	})
	if err != nil {
		t.Fatalf("webfetch failed: %v", err)
	}
	if !strings.Contains(wfRes.(sdk.ToolResult).Content, "# Hello") {
		t.Fatalf("expected markdown heading, got: %s", wfRes.(sdk.ToolResult).Content)
	}
}

func TestOpenCodeV243ToolsPatchExecuteUndoAndModelPolicy(t *testing.T) {
	ext := Extension()
	if ext == nil || ext.Name() != "pig-opencode" {
		t.Fatalf("expected extension named pig-opencode")
	}

	// 1. Model policy: default 12 wire tools vs GPT-5+ patch swap vs opt-in todowrite.
	cfg := &OpenCodeConfig{}
	defTools := activeToolListForModel("porter-1", cfg)
	wantDef := []string{"edit", "glob", "grep", "question", "read", "shell", "skill", "subagent", "webfetch", "websearch", "write", "execute"}
	if !reflect.DeepEqual(defTools, wantDef) {
		t.Fatalf("default active tools = %v, want %v", defTools, wantDef)
	}
	gpt5Tools := activeToolListForModel("gpt-5", cfg)
	hasPatch, hasEdit, hasWrite := false, false, false
	for _, name := range gpt5Tools {
		switch name {
		case "patch":
			hasPatch = true
		case "edit":
			hasEdit = true
		case "write":
			hasWrite = true
		}
	}
	if !hasPatch || hasEdit || hasWrite {
		t.Fatalf("expected GPT-5+ to use patch instead of edit/write, got %v", gpt5Tools)
	}

	// 2. Patch tool (add, update, delete) + undo snapshot revert.
	tmp := t.TempDir()
	st := newRuntimeState(tmp)
	patchText := "*** Begin Patch\n*** Add File: p.txt\n+alpha\n+beta\n*** End Patch"
	if _, err := st.handlePatch(sdk.Context{}, map[string]any{"patchText": patchText}); err != nil {
		t.Fatalf("patch add failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "p.txt"))
	if err != nil || string(data) != "alpha\nbeta\n" {
		t.Fatalf("unexpected patched file: %q err=%v", string(data), err)
	}
	updatePatch := "*** Begin Patch\n*** Update File: p.txt\n@@\n alpha\n-beta\n+BETA\n*** End Patch"
	if _, err := st.handlePatch(sdk.Context{}, map[string]any{"patchText": updatePatch}); err != nil {
		t.Fatalf("patch update failed: %v", err)
	}
	data, _ = os.ReadFile(filepath.Join(tmp, "p.txt"))
	if string(data) != "alpha\nBETA\n" {
		t.Fatalf("unexpected updated file: %q", string(data))
	}

	// 3. Edit single-pass replaceAll (must not recurse when newString contains oldString).
	repPath := filepath.Join(tmp, "rep.txt")
	_ = os.WriteFile(repPath, []byte("foo bar foo\n"), 0o644)
	if _, err := st.handleEdit(sdk.Context{}, map[string]any{
		"path":       repPath,
		"oldString":  "foo",
		"newString":  "foobar",
		"replaceAll": true,
	}); err != nil {
		t.Fatalf("replaceAll edit failed: %v", err)
	}
	repData, _ := os.ReadFile(repPath)
	if string(repData) != "foobar bar foobar\n" {
		t.Fatalf("single-pass replaceAll mismatch: %q", string(repData))
	}

	// 4. Execute Code Mode tool.
	execRes, err := st.handleExecute(sdk.Context{}, map[string]any{
		"code": `JSON.stringify(search("models"))`,
	})
	if err != nil {
		t.Fatalf("execute failed: %v", err)
	}
	if !strings.Contains(execRes.(sdk.ToolResult).Content, "opencode") {
		t.Fatalf("expected opencode catalog match in execute output, got: %s", execRes.(sdk.ToolResult).Content)
	}

	// 5. Grep long-line windowing centered around match.
	longLine := strings.Repeat("a", 1500) + "NEEDLE_TOKEN" + strings.Repeat("b", 1500)
	_ = os.WriteFile(filepath.Join(tmp, "long.txt"), []byte(longLine+"\n"), 0o644)
	gRes, err := st.handleGrep(sdk.Context{}, map[string]any{
		"pattern": "NEEDLE_TOKEN",
		"path":    tmp,
		"literal": true,
	})
	if err != nil {
		t.Fatalf("grep failed: %v", err)
	}
	if !strings.Contains(gRes.(sdk.ToolResult).Content, "NEEDLE_TOKEN") || !strings.Contains(gRes.(sdk.ToolResult).Content, "...") {
		t.Fatalf("expected windowed grep output containing NEEDLE_TOKEN and ellipsis, got: %s", gRes.(sdk.ToolResult).Content)
	}

	// 6. Verify extractCompletionResult helper.
	raw := json.RawMessage(`{"content":[{"type":"text","text":"done"}]}`)
	txt, calls := extractCompletionResult(raw)
	if txt != "done" || len(calls) != 0 {
		t.Fatalf("unexpected completion extraction: txt=%q calls=%v", txt, calls)
	}
}

func TestBrandingLoginAndSpriteDefinitions(t *testing.T) {
	login := OpenCodeLoginDefinition()
	if len(login.Brand) != LoginBrandHeight {
		t.Fatalf("brand height = %d, want %d", len(login.Brand), LoginBrandHeight)
	}
	for i, row := range login.Brand {
		if len(row) != LoginBrandWidth {
			t.Fatalf("brand row %d width = %d, want %d", i, len(row), LoginBrandWidth)
		}
	}
	if len(login.Hero) != LoginHeroHeight {
		t.Fatalf("hero height = %d, want %d", len(login.Hero), LoginHeroHeight)
	}
	for i, row := range login.Hero {
		if len(row) != LoginHeroWidth {
			t.Fatalf("hero row %d width = %d, want %d", i, len(row), LoginHeroWidth)
		}
	}
	if len(login.Mascot) != LoginMascotHeight {
		t.Fatalf("mascot height = %d, want %d", len(login.Mascot), LoginMascotHeight)
	}
	for i, row := range login.Mascot {
		if len(row) != LoginMascotWidth {
			t.Fatalf("mascot row %d width = %d, want %d", i, len(row), LoginMascotWidth)
		}
	}
	if len(login.Palette) == 0 || len(login.Palette) > 32 {
		t.Fatalf("unexpected login palette size: %d", len(login.Palette))
	}
	if login.Name != "pig-opencode" {
		t.Fatalf("login name = %q, want pig-opencode", login.Name)
	}

	sprite := OpenCodeSpriteDefinition()
	if sprite.ID != "pig-opencode" || len(sprite.Mascot) != LoginMascotHeight {
		t.Fatalf("unexpected sprite definition: %+v", sprite)
	}
}
