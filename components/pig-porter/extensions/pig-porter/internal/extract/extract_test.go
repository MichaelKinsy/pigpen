package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/portmap"
)

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestExtract_FullTSJSAndPythonFixture(t *testing.T) {
	root := t.TempDir()

	// Metadata files: package.json + fake .git repo
	writeFixture(t, root, "package.json", `{
		"name": "pi-atelier",
		"version": "1.4.2",
		"repository": {
			"type": "git",
			"url": "git+https://github.com/example/pi-atelier.git"
		}
	}`)
	commitSHA := "0123456789abcdef0123456789abcdef01234567"
	writeFixture(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeFixture(t, root, ".git/refs/heads/main", commitSHA+"\n")
	writeFixture(t, root, ".git/config", `[core]
	repositoryformatversion = 0
[remote "origin"]
	url = https://github.com/example/pi-atelier.git
`)

	// Main extension file: tools, commands, shortcuts, events, flags, UI
	writeFixture(t, root, "src/index.ts", `
// Commented-out registration must NOT be extracted:
// pi.registerTool({ name: "ghost_tool", description: "ignored" });
/* pi.registerCommand("ghost_cmd", () => {}); */

export default function extension(pi: ExtensionAPI) {
  pi.registerTool({
    name: "atelier_plan",
    description: "Create an architectural plan",
    parameters: { type: "object" },
    async execute(args) { return args; },
  });

  pi.registerTool("atelier_diff", diffHandler);
  pi.tool("atelier_lint", lintHandler);

  pi.registerCommand("plan", { handler: () => {} });
  pi.registerCommand("/review", { handler: () => {} });
  registerCommand({
    name: "status",
    description: "Show atelier status",
    handler: () => {},
  });

  pi.registerShortcut("ctrl+shift+p", () => {});
  registerShortcut({ key: "alt+r", description: "Reload panel" });

  pi.on("session_start", onStart);
  pi.events.on("atelier:updated", onUpdate);

  pi.registerFlag("atelier-strict", { type: "boolean" });
  registerFlag({ name: "atelier-profile", description: "Select profile" });

  pi.ui.setFooter(renderFooter);
  pi.ui.setHeader(renderHeader);
  pi.ui.setWidget("status-bar", renderWidget);
  pi.ui.setEditorComponent(CustomEditor);
}
`)

	// Tool definition array file (name + parameters/execute)
	writeFixture(t, root, "src/tools.ts", `
export const EXTRA_TOOLS = [
  {
    name: "atelier_search",
    description: "Search project symbols",
    parameters: { query: { type: "string" } },
    execute: async () => ({}),
  },
  {
    name: "atelier_plan", // duplicate of index.ts — must deduplicate
    parameters: {},
  },
  {
    name: "not_a_tool_object",
    label: "No parameters or execute",
  },
];
`)

	// Config & presets file
	writeFixture(t, root, "src/config.ts", `
export const DEFAULT_CONFIG = {
  maxSteps: 12,
  autoSave: true,
  nested: {
    innerOnly: "ignored",
  },
  "theme-name": "atelier-dark",
};

export const PRESET_FAST = { maxSteps: 4 };
export const PRESET_DEEP = { maxSteps: 32 };

export const PRESETS = {
  balanced: { maxSteps: 12 },
  minimal: { maxSteps: 2 },
};
`)

	// UI panels & overlay file
	writeFixture(t, root, "src/overlay.tsx", `
export const PANEL_FILES = "files";
export const PANEL_DIFF = "diff";

export const sidebarPanelLayout = {
  explorer: { width: 30 },
  outline: { width: 25 },
};

export function openOverlay(pi: any) {
  return pi.ui.custom((tui: any) => tui);
}
`)

	// Python tools file
	writeFixture(t, root, "scripts/helper.py", `
# @tool("commented_py_tool")
@tool("py_analyze")
def analyze_impl(path: str):
    return path

@pi.tool()
async def py_format(code: str):
    return code

def init(registry):
    registry.register_tool("py_verify")
`)

	// Themes
	writeFixture(t, root, "themes/atelier-dark.json", `{"name":"Atelier Dark","description":"Dark atelier palette"}`)
	writeFixture(t, root, "themes/atelier-light.json", `{"name":"Atelier Light"}`)

	// Ignored directories & test files
	writeFixture(t, root, "src/index.test.ts", `pi.registerTool({ name: "test_only_tool" });`)
	writeFixture(t, root, "src/tools.spec.ts", `pi.registerCommand("test_only_cmd", () => {});`)
	writeFixture(t, root, "node_modules/pkg/index.js", `pi.registerTool({ name: "dep_tool" });`)
	writeFixture(t, root, "dist/index.js", `pi.registerTool({ name: "dist_tool" });`)
	writeFixture(t, root, "__tests__/foo.ts", `pi.registerTool({ name: "dunder_test_tool" });`)
	writeFixture(t, root, "scripts/test_helper.py", `@tool("py_test_only")\ndef f(): pass\n`)

	inv, err := Extract(Options{SrcDir: root})
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}

	if inv.SchemaVersion != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", inv.SchemaVersion)
	}
	if inv.Upstream.Name != "pi-atelier" {
		t.Errorf("Upstream.Name = %q, want %q", inv.Upstream.Name, "pi-atelier")
	}
	if inv.Upstream.Version != "1.4.2" {
		t.Errorf("Upstream.Version = %q, want %q", inv.Upstream.Version, "1.4.2")
	}
	if inv.Upstream.RepoURL != "https://github.com/example/pi-atelier" {
		t.Errorf("Upstream.RepoURL = %q, want %q", inv.Upstream.RepoURL, "https://github.com/example/pi-atelier")
	}
	if inv.Upstream.Commit != commitSHA {
		t.Errorf("Upstream.Commit = %q, want %q", inv.Upstream.Commit, commitSHA)
	}

	byID := make(map[string]portmap.SurfaceItem, len(inv.Items))
	for _, it := range inv.Items {
		if _, dup := byID[it.ID]; dup {
			t.Errorf("duplicate ID %q in extracted inventory", it.ID)
		}
		byID[it.ID] = it
	}

	wantIDs := map[string]string{
		// Tools
		"tool:atelier_plan":   "tool",
		"tool:atelier_diff":   "tool",
		"tool:atelier_lint":   "tool",
		"tool:atelier_search": "tool",
		"tool:py_analyze":     "tool",
		"tool:py_format":      "tool",
		"tool:py_verify":      "tool",
		// Commands
		"command:plan":   "command",
		"command:review": "command",
		"command:status": "command",
		// Shortcuts
		"keybind:ctrl+shift+p": "keybind",
		"keybind:alt+r":        "keybind",
		// Events
		"event:session_start":   "event",
		"event:atelier:updated": "event",
		// Flags
		"flag:atelier-strict":  "flag",
		"flag:atelier-profile": "flag",
		// Config
		"config:maxSteps":    "config",
		"config:autoSave":    "config",
		"config:nested":      "config",
		"config:theme-name":  "config",
		"config:PRESET_FAST": "config",
		"config:PRESET_DEEP": "config",
		"config:balanced":    "config",
		"config:minimal":     "config",
		// UI
		"ui:footer":             "ui",
		"ui:header":             "ui",
		"ui:widget:status-bar":  "ui",
		"ui:editor-component":   "ui",
		"ui:custom:overlay":     "ui",
		"ui:PANEL_FILES":        "ui",
		"ui:PANEL_DIFF":         "ui",
		"ui:sidebarPanelLayout": "ui",
		"ui:panel:explorer":     "ui",
		"ui:panel:outline":      "ui",
		// Themes
		"theme:atelier-dark":  "theme",
		"theme:atelier-light": "theme",
		// Modules
		"module:index":   "module",
		"module:tools":   "module",
		"module:config":  "module",
		"module:overlay": "module",
	}

	for id, wantCat := range wantIDs {
		it, ok := byID[id]
		if !ok {
			t.Errorf("missing expected surface item %q", id)
			continue
		}
		if it.Category != wantCat {
			t.Errorf("item %q category = %q, want %q", id, it.Category, wantCat)
		}
		if it.UpstreamRef == "" {
			t.Errorf("item %q has empty UpstreamRef", id)
		}
	}

	forbiddenIDs := []string{
		"tool:ghost_tool",
		"command:ghost_cmd",
		"tool:not_a_tool_object",
		"tool:test_only_tool",
		"command:test_only_cmd",
		"tool:dep_tool",
		"tool:dist_tool",
		"tool:dunder_test_tool",
		"tool:py_test_only",
		"tool:analyze_impl", // @tool("py_analyze") must not also register def name
		"config:innerOnly",
	}
	for _, id := range forbiddenIDs {
		if _, found := byID[id]; found {
			t.Errorf("unexpected forbidden item %q extracted", id)
		}
	}

	// Verify deterministic sorting by (Category, ID).
	for i := 1; i < len(inv.Items); i++ {
		prev, cur := inv.Items[i-1], inv.Items[i]
		if prev.Category > cur.Category || (prev.Category == cur.Category && prev.ID >= cur.ID) {
			t.Errorf("items not sorted at index %d: (%s, %s) before (%s, %s)",
				i, prev.Category, prev.ID, cur.Category, cur.ID)
		}
	}

	// Verify repeated runs produce byte-identical output.
	inv2, err := Extract(Options{SrcDir: root})
	if err != nil {
		t.Fatalf("second Extract failed: %v", err)
	}
	if !reflect.DeepEqual(inv, inv2) {
		t.Errorf("Extract is not deterministic across runs")
	}
}

func TestExtract_IncludeExcludeDirsAndOverrides(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "packages/a/src/a.ts", `pi.registerTool({ name: "tool_a" });`)
	writeFixture(t, root, "packages/b/src/b.ts", `pi.registerTool({ name: "tool_b" });`)
	writeFixture(t, root, "packages/a/ignored/c.ts", `pi.registerTool({ name: "tool_c" });`)

	inv, err := Extract(Options{
		SrcDir:      root,
		Name:        "custom-name",
		Version:     "9.9.9",
		RepoURL:     "https://example.com/custom",
		Commit:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		IncludeDirs: []string{"packages/a"},
		ExcludeDirs: []string{"ignored"},
	})
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if inv.Upstream.Name != "custom-name" || inv.Upstream.Version != "9.9.9" ||
		inv.Upstream.RepoURL != "https://example.com/custom" ||
		inv.Upstream.Commit != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("explicit option overrides not preserved: %+v", inv.Upstream)
	}
	if len(inv.Items) != 1 || inv.Items[0].ID != "tool:tool_a" {
		t.Errorf("got items %+v, want only tool:tool_a", inv.Items)
	}
}

func TestExtract_PackedRefsAndGitFileWorktree(t *testing.T) {
	base := t.TempDir()
	commonGit := filepath.Join(base, "real.git")
	wtGit := filepath.Join(commonGit, "worktrees", "wt1")
	wtRoot := filepath.Join(base, "wt1")

	sha := "fedcba9876543210fedcba9876543210fedcba98"
	writeFixture(t, wtGit, "HEAD", "ref: refs/heads/release\n")
	writeFixture(t, wtGit, "commondir", "../..\n")
	writeFixture(t, commonGit, "packed-refs", "# pack-refs\n"+sha+" refs/heads/release\n")
	writeFixture(t, commonGit, "config", "[remote \"origin\"]\n\turl = https://github.com/org/repo.git\n")
	writeFixture(t, wtRoot, ".git", "gitdir: "+wtGit+"\n")
	writeFixture(t, wtRoot, "src/main.ts", `pi.registerCommand("hello", () => {});`)

	inv, err := Extract(Options{SrcDir: wtRoot})
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if inv.Upstream.Commit != sha {
		t.Errorf("Commit = %q, want %q", inv.Upstream.Commit, sha)
	}
	if inv.Upstream.RepoURL != "https://github.com/org/repo" {
		t.Errorf("RepoURL = %q, want https://github.com/org/repo", inv.Upstream.RepoURL)
	}
}

func TestGeneratePortMapSkeleton_VerifyRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	writeFixture(t, srcDir, "src/ext.ts", `
pi.registerTool({ name: "read_file", description: "Read a file" });
pi.registerCommand("init", () => {});
pi.registerShortcut("ctrl+k", () => {});
pi.on("agent_end", () => {});
`)
	writeFixture(t, srcDir, "themes/night.json", `{}`)

	inv, err := Extract(Options{
		SrcDir:  srcDir,
		Name:    "demo-ext",
		Version: "0.1.0",
		RepoURL: "https://github.com/example/demo-ext",
		Commit:  "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}

	pm := GeneratePortMapSkeleton(inv, "pig-demo", "inventory.json")
	if pm.SchemaVersion != 1 {
		t.Fatalf("PortMap SchemaVersion = %d, want 1", pm.SchemaVersion)
	}
	if len(pm.Entries) != len(inv.Items) {
		t.Fatalf("PortMap entries = %d, want %d", len(pm.Entries), len(inv.Items))
	}
	for _, e := range pm.Entries {
		if e.Status != portmap.StatusGap {
			t.Errorf("entry %q status = %q, want %q", e.ID, e.Status, portmap.StatusGap)
		}
		if e.Why == "" {
			t.Errorf("entry %q has empty Why", e.ID)
		}
	}

	proofDir := filepath.Join(t.TempDir(), "proof")
	if err := os.MkdirAll(proofDir, 0o755); err != nil {
		t.Fatalf("mkdir proof: %v", err)
	}

	invBytes, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		t.Fatalf("marshal inventory: %v", err)
	}
	invPath := filepath.Join(proofDir, "inventory.json")
	if err := os.WriteFile(invPath, invBytes, 0o644); err != nil {
		t.Fatalf("write inventory.json: %v", err)
	}

	pmBytes, err := json.MarshalIndent(pm, "", "  ")
	if err != nil {
		t.Fatalf("marshal portmap: %v", err)
	}
	pmPath := filepath.Join(proofDir, "portmap.json")
	if err := os.WriteFile(pmPath, pmBytes, 0o644); err != nil {
		t.Fatalf("write portmap.json: %v", err)
	}

	rep, err := portmap.Verify(pmPath, portmap.VerifyOptions{RepoRoot: proofDir})
	if err != nil {
		t.Fatalf("portmap.Verify returned error: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("portmap.Verify failed with violations: %+v", rep.Violations)
	}
	if rep.Overall.Total != len(inv.Items) {
		t.Errorf("rep.Overall.Total = %d, want %d", rep.Overall.Total, len(inv.Items))
	}
	if rep.Overall.Gap != len(inv.Items) {
		t.Errorf("rep.Overall.Gap = %d, want %d", rep.Overall.Gap, len(inv.Items))
	}
}

func TestExtract_InvalidSrcDir(t *testing.T) {
	if _, err := Extract(Options{}); err == nil {
		t.Errorf("expected error for empty SrcDir")
	}
	if _, err := Extract(Options{SrcDir: filepath.Join(t.TempDir(), "does-not-exist")}); err == nil {
		t.Errorf("expected error for missing SrcDir")
	}
}
