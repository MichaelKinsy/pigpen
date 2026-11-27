package guardrails

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	paRulesFile   = "extensions/path-access/rules"
	paTargetsFile = "extensions/path-access/targets"
	paGrantsFile  = "extensions/path-access/grants"
	paDynFile     = "extensions/path-access/dynamic-resources"
	paDynOMPFile  = "extensions/path-access/dynamic-resources-omp-compat"
	paPromptFile  = "extensions/path-access/prompt"
	paIndexFile   = "extensions/path-access/index"
	paDelegFile   = "extensions/path-access/delegation"
)

func pathAccessState(allowedPaths []AllowedPath) PathAccessState {
	return PathAccessState{Cwd: "/repo", Mode: "block", AllowedPaths: allowedPaths, HasUI: true}
}

func TestPathAccessRules(t *testing.T) {
	tw(t, paRulesFile, "passes command actions", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState(nil))
		if got := rule.Check(Action{Kind: "command", Command: "cat /tmp/a"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, paRulesFile, "passes files inside cwd", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState(nil))
		if got := rule.Check(Action{Kind: "file", Path: "/repo/src/index.ts"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, paRulesFile, "matches outside files in block mode", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState(nil))
		got := rule.Check(Action{Kind: "file", Path: "/tmp/secret.txt"})
		if got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
		meta, ok := got.Metadata.(PathAccessMeta)
		if !ok || meta.AbsolutePath != "/tmp/secret.txt" || meta.DisplayPath != "/tmp/secret.txt" {
			t.Fatalf("metadata = %#v", got.Metadata)
		}
	})

	tw(t, paRulesFile, "passes explicitly allowed outside paths", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState([]AllowedPath{{Kind: KindDirectory, Path: "/tmp"}}))
		if got := rule.Check(Action{Kind: "file", Path: "/tmp/secret.txt"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})
}

func TestPathAccessRulesProcessDevices(t *testing.T) {
	passing := []string{"/dev/stdin", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/fd/0", "/dev/fd/1", "/dev/fd/2"}
	t.Run("passes bash-origin %s in block mode", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState(nil))
		for _, path := range passing {
			if got := rule.Check(Action{Kind: "file", Path: path, Origin: "bash"}); got.Kind != "pass" {
				t.Fatalf("%s = %+v, want pass", path, got)
			}
		}
	})

	t.Run("still matches bash-origin %s in block mode", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState(nil))
		for _, path := range []string{"/dev/fd/3", "/dev/urandom"} {
			got := rule.Check(Action{Kind: "file", Path: path, Origin: "bash"})
			if got.Kind != "match" {
				t.Fatalf("%s = %+v, want match", path, got)
			}
			if meta := got.Metadata.(PathAccessMeta); meta.AbsolutePath != path {
				t.Fatalf("%s metadata = %+v", path, meta)
			}
		}
	})

	t.Run("still matches %s for non-bash origins", func(t *testing.T) {
		rule := CreatePathAccessRule(pathAccessState(nil))
		for _, path := range []string{"/dev/stdin", "/dev/tty"} {
			if got := rule.Check(Action{Kind: "file", Path: path, Origin: "read"}); got.Kind != "match" {
				t.Fatalf("%s (read) = %+v, want match", path, got)
			}
			if got := rule.Check(Action{Kind: "file", Path: path}); got.Kind != "match" {
				t.Fatalf("%s (no origin) = %+v, want match", path, got)
			}
		}
	})
}

func TestPathAccessTargets(t *testing.T) {
	// memfs stand-in: a fake filesystem probe and no glob expansion.
	existing := func(paths ...string) func(string) bool {
		set := map[string]bool{}
		for _, p := range paths {
			set[p] = true
		}
		return func(p string) bool { return set[p] }
	}
	targets := func(toolName string, input map[string]any, cwd string, paths ...string) []string {
		return TargetsForTool(toolName, input, cwd, TargetsOptions{PathExists: existing(paths...)})
	}

	tw(t, paTargetsFile, "resolves direct file tool targets from cwd", func(t *testing.T) {
		got := targets("read", map[string]any{"path": "README.md"}, "/repo")
		if len(got) != 1 || got[0] != "/repo/README.md" {
			t.Fatalf("targets = %v", got)
		}
	})

	tw(t, paTargetsFile, "extracts bash path candidates", func(t *testing.T) {
		got := targets("bash", map[string]any{"command": "cat ./README.md"}, "/repo", "/repo/README.md")
		if len(got) != 1 || got[0] != "/repo/README.md" {
			t.Fatalf("targets = %v", got)
		}
	})

	tw(t, paTargetsFile, "extracts paths from the PowerShell tool", func(t *testing.T) {
		got := targets("powershell", map[string]any{"command": "Get-Content /outside/secret.txt"}, "/repo", "/outside/secret.txt")
		if len(got) != 1 || got[0] != "/outside/secret.txt" {
			t.Fatalf("targets = %v", got)
		}
		if got := targets("powershell", map[string]any{"command": `Remove-Item -Recurse -Force .\dir`}, "/repo"); len(got) != 1 || got[0] != resolveFromCwd(`.\dir`, "/repo") {
			t.Fatalf("targets = %v", got)
		}
	})

	tw(t, paTargetsFile, "extracts paths from PowerShell command strings", func(t *testing.T) {
		path := "/home/user/.pi/agent/AGENTS.md"
		command := `powershell -Command "Get-Content -Path '` + path + `' -TotalCount 1"`
		got := targets("bash", map[string]any{"command": command}, "/repo", path)
		if len(got) != 1 || got[0] != path {
			t.Fatalf("targets = %v", got)
		}
	})

	tw(t, paTargetsFile, "extracts paths from Python command strings", func(t *testing.T) {
		path := "/home/user/.pi/agent/AGENTS.md"
		command := `python3 -c 'open("` + path + `").read()'`
		got := targets("bash", map[string]any{"command": command}, "/repo", path)
		if len(got) != 1 || got[0] != path {
			t.Fatalf("targets = %v", got)
		}
	})

	tw(t, paTargetsFile, "does not treat awk regexes as paths", func(t *testing.T) {
		got := targets("bash", map[string]any{"command": "awk '/aaa/{flag=1} flag{print}' ./test.txt"}, "/repo", "/repo/test.txt")
		if len(got) != 1 || got[0] != "/repo/test.txt" {
			t.Fatalf("targets = %v", got)
		}
	})

	tw(t, paTargetsFile, "ignores unrelated tools", func(t *testing.T) {
		if got := targets("custom", map[string]any{"path": "README.md"}, "/repo"); len(got) != 0 {
			t.Fatalf("targets = %v, want none", got)
		}
	})

	tw(t, paTargetsFile, "classifies read-only tools", func(t *testing.T) {
		for _, tool := range []string{"read", "grep", "find", "ls"} {
			if !IsReadOnlyTool(tool) {
				t.Fatalf("%s is not read-only", tool)
			}
		}
	})

	tw(t, paTargetsFile, "never treats write-capable tools as read-only", func(t *testing.T) {
		for _, tool := range []string{"write", "edit", "bash", "custom"} {
			if IsReadOnlyTool(tool) {
				t.Fatalf("%s is read-only", tool)
			}
		}
	})
}

func TestPathAccessGrants(t *testing.T) {
	t.Run("persists $scope grants only to available scopes when trusted=$trusted", func(t *testing.T) {
		// One table-driven case per upstream row: local/trusted, local/untrusted,
		// global/untrusted, memory/untrusted.
		for _, tc := range []struct {
			trusted bool
			scope   string
		}{
			{false, "local"}, {true, "local"}, {false, "global"}, {false, "memory"},
		} {
			cwd := t.TempDir()
			loader := NewConfigLoader()
			loader.globalPath = filepath.Join(t.TempDir(), "extensions", "guardrails.json")
			projectPath := filepath.Join(cwd, ".pig", "extensions", "guardrails.json")
			if err := os.MkdirAll(filepath.Dir(projectPath), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			contents := `{"enabled": true}`
			if err := os.WriteFile(projectPath, []byte(contents), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
			if err := loader.Load(); err != nil {
				t.Fatalf("load: %v", err)
			}
			if err := loader.LoadProject(cwd, func() bool { return tc.trusted }); err != nil {
				t.Fatalf("load project: %v", err)
			}
			grant := CreatePendingGrant("/tmp/outside.txt", false, tc.scope)

			err := PersistGrant(loader, grant)
			if tc.scope == "local" && !tc.trusted {
				if err == nil || err.Error() != "Project settings are not trusted" {
					t.Fatalf("err = %v, want the trust refusal", err)
				}
				assertFileEquals(t, projectPath, contents)
				continue
			}
			if err != nil {
				t.Fatalf("persist: %v", err)
			}
			if !containsAllowedPath(loader.Config().PathAccess.AllowedPaths, grant.StorageGrant) {
				t.Fatalf("allowed paths = %+v, missing the grant", loader.Config().PathAccess.AllowedPaths)
			}
			if tc.scope != "memory" {
				path := loader.globalPath
				if tc.scope == "local" {
					path = projectPath
				}
				saved := loader.readFile(path)
				list, _ := nested(saved, "pathAccess")["allowedPaths"].([]any)
				found := false
				for _, entry := range list {
					record, _ := entry.(map[string]any)
					if record["kind"] == grant.StorageGrant.Kind && record["path"] == grant.StorageGrant.Path {
						found = true
					}
				}
				if !found {
					t.Fatalf("%s allowedPaths = %+v, missing the grant", path, list)
				}
			}
			if !tc.trusted {
				assertFileEquals(t, projectPath, contents)
			}
		}
	})

	tw(t, paGrantsFile, "resolves allowed paths relative to cwd, preserving kind", func(t *testing.T) {
		got := ResolveAllowedPaths([]AllowedPath{
			{Kind: KindDirectory, Path: "../shared"},
			{Kind: KindDirectory, Path: "logs"},
		}, "/repo/app")
		want := []AllowedPath{
			{Kind: KindDirectory, Path: "/repo/shared"},
			{Kind: KindDirectory, Path: "/repo/app/logs"},
		}
		if len(got) != len(want) {
			t.Fatalf("got = %+v", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	tw(t, paGrantsFile, "converts pending grants to absolute allowed paths", func(t *testing.T) {
		got := PendingAllowedPaths([]PendingPathGrant{
			{Kind: KindFile, StorageGrant: AllowedPath{Kind: KindFile, Path: "/tmp/file.txt"}, AbsolutePath: "/tmp/file.txt", Scope: "memory"},
			{Kind: KindDirectory, StorageGrant: AllowedPath{Kind: KindDirectory, Path: "/tmp/logs"}, AbsolutePath: "/tmp/logs", Scope: "local"},
		})
		want := []AllowedPath{{Kind: KindFile, Path: "/tmp/file.txt"}, {Kind: KindDirectory, Path: "/tmp/logs"}}
		if len(got) != len(want) {
			t.Fatalf("got = %+v", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	tw(t, paGrantsFile, "rejects home grants as too broad", func(t *testing.T) {
		if !IsGrantTooBroad(homeDir() + "/") {
			t.Fatal("the home directory was grantable")
		}
		if IsGrantTooBroad(homeDir() + "/project") {
			t.Fatal("a project under home was refused")
		}
	})

	tw(t, paGrantsFile, "rejects filesystem root grants as too broad", func(t *testing.T) {
		if !IsGrantTooBroad("/") || !IsGrantTooBroad("//") {
			t.Fatal("the filesystem root was grantable")
		}
		if IsGrantTooBroad("/etc") {
			t.Fatal("/etc was refused")
		}
	})

	tw(t, paGrantsFile, "creates pending grants with a storage grant", func(t *testing.T) {
		got := CreatePendingGrant("/tmp/logs", true, "local")
		if got.Kind != KindDirectory || got.AbsolutePath != "/tmp/logs" || got.Scope != "local" {
			t.Fatalf("grant = %+v", got)
		}
		if got.StorageGrant != (AllowedPath{Kind: KindDirectory, Path: "/tmp/logs"}) {
			t.Fatalf("storage grant = %+v", got.StorageGrant)
		}
	})

	tw(t, paGrantsFile, "creates pending grants for the global scope", func(t *testing.T) {
		got := CreatePendingGrant("/tmp/logs", true, "global")
		if got.Scope != "global" || got.StorageGrant != (AllowedPath{Kind: KindDirectory, Path: "/tmp/logs"}) {
			t.Fatalf("grant = %+v", got)
		}
	})
}

func slashOf(p string) string { return strings.ReplaceAll(p, `\`, "/") }

func containsAllowedPath(list []AllowedPath, want AllowedPath) bool {
	for _, entry := range list {
		if entry == want {
			return true
		}
	}
	return false
}

func assertFileEquals(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(data) != want {
		t.Fatalf("%s = %q, want %q", path, data, want)
	}
}

func TestPathAccessDynamicResources(t *testing.T) {
	packageDir := t.TempDir()

	tw(t, paDynFile, "returns README as a file grant and docs/examples as directory grants", func(t *testing.T) {
		got := PiDocumentationPaths(packageDir)
		want := []AllowedPath{
			{Kind: KindFile, Path: slashOf(packageDir) + "/README.md"},
			{Kind: KindDirectory, Path: slashOf(packageDir) + "/docs"},
			{Kind: KindDirectory, Path: slashOf(packageDir) + "/examples"},
		}
		if len(got) != 3 {
			t.Fatalf("got = %+v", got)
		}
		for i := range want {
			if slashOf(got[i].Path) != want[i].Path || got[i].Kind != want[i].Kind {
				t.Fatalf("got[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	tw(t, paDynFile, "resolves readme and directories under the same package root", func(t *testing.T) {
		got := PiDocumentationPaths(packageDir)
		root := dirOf(slashOf(got[0].Path))
		for i, name := range []string{"README.md", "docs", "examples"} {
			want := root + "/" + name
			if slashOf(got[i].Path) != want {
				t.Fatalf("got[%d] = %q, want %q", i, got[i].Path, want)
			}
		}
	})

	tw(t, paDynFile, "carries kind explicitly instead of relying on trailing slashes", func(t *testing.T) {
		got := PiDocumentationPaths(packageDir)
		if got[0].Kind != KindFile || got[1].Kind != KindDirectory || got[2].Kind != KindDirectory {
			t.Fatalf("kinds = %q/%q/%q", got[0].Kind, got[1].Kind, got[2].Kind)
		}
	})

	tw(t, paDynFile, "honors PI_PACKAGE_DIR override (Nix/Guix store paths)", func(t *testing.T) {
		fakeRoot := "/tmp/pi-fake-package-dir"
		got := PiDocumentationPaths(fakeRoot)
		for i, name := range []string{"README.md", "docs", "examples"} {
			want := fakeRoot + "/" + name
			if got[i].Path != want {
				t.Fatalf("got[%d] = %q, want %q", i, got[i].Path, want)
			}
		}
	})

	tw(t, paDynFile, "returns exactly three entries", func(t *testing.T) {
		if got := PiDocumentationPaths(packageDir); len(got) != 3 {
			t.Fatalf("got %d entries", len(got))
		}
	})

	tw(t, paDynOMPFile, "returns an empty array when the helpers are not exported", func(t *testing.T) {
		if got := PiDocumentationPaths(""); len(got) != 0 {
			t.Fatalf("got = %+v, want none", got)
		}
	})
}
