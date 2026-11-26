package guardrails

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const loaderFile = "src/shared/config/loader"

// newLoaderFixture points the agent dir at a fresh temp dir and returns the
// project cwd, which is a second fresh temp dir.
func newLoaderFixture(t *testing.T) (agentDir, cwd string) {
	t.Helper()
	agentDir = t.TempDir()
	cwd = t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	t.Setenv("PIG_HOME", "")
	t.Setenv("PIG_USE_PI_DIRS", "")
	return agentDir, cwd
}

func writeConfigFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func readConfigFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(b)
}

func localConfigPath(cwd string) string {
	return filepath.Join(cwd, ".pig", "extensions", "guardrails.json")
}

func globalConfigPath(agentDir string) string {
	return filepath.Join(agentDir, "extensions", "guardrails.json")
}

func trusted() bool { return true }

func TestConfigLoader(t *testing.T) {
	tw(t, loaderFile, "ignores project settings during setup without modifying the file", func(t *testing.T) {
		_, cwd := newLoaderFixture(t)
		path := localConfigPath(cwd)
		contents := `{"enabled":false}`
		writeConfigFile(t, path, contents)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}

		if !loader.Config().Enabled {
			t.Fatal("enabled = false, want true")
		}
		if got := readConfigFile(t, path); got != contents {
			t.Fatalf("file changed: %q", got)
		}
	})

	tw(t, loaderFile, "adds the current config version when saving a new partial local config", func(t *testing.T) {
		_, cwd := newLoaderFixture(t)
		path := localConfigPath(cwd)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		if err := loader.Save("local", Config{
			"pathAccess": map[string]any{
				"allowedPaths": []any{map[string]any{"kind": "directory", "path": "/tmp/outside"}},
			},
		}); err != nil {
			t.Fatalf("save: %v", err)
		}

		saved := configFromJSON(t, readConfigFile(t, path))
		if saved["version"] != PackageVersion {
			t.Fatalf("version = %v, want %s", saved["version"], PackageVersion)
		}
		want := `[{"kind":"directory","path":"/tmp/outside"}]`
		if got := jsonOf(t, allowedPathsOf(t, saved)); got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}

		loader2 := NewConfigLoader()
		if err := loader2.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader2.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		backup := filepath.Join(cwd, ".pig", "extensions", "guardrails.v0.json")
		if _, err := os.Stat(backup); err == nil {
			t.Fatal("backup file exists, want none")
		}
	})

	tw(t, loaderFile, "preserves an existing config version when saving", func(t *testing.T) {
		_, cwd := newLoaderFixture(t)
		path := localConfigPath(cwd)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		if err := loader.Save("local", Config{
			"version": "0.9.0-20260327",
			"enabled": false,
			"pathAccess": map[string]any{
				"allowedPaths": []any{map[string]any{"kind": "directory", "path": "/tmp/existing"}},
			},
		}); err != nil {
			t.Fatalf("save: %v", err)
		}

		saved := configFromJSON(t, readConfigFile(t, path))
		if saved["version"] != "0.9.0-20260327" {
			t.Fatalf("version = %v, want 0.9.0-20260327", saved["version"])
		}
		if saved["enabled"] != false {
			t.Fatalf("enabled = %v, want false", saved["enabled"])
		}
		want := `[{"kind":"directory","path":"/tmp/existing"}]`
		if got := jsonOf(t, allowedPathsOf(t, saved)); got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}
	})

	tw(t, loaderFile, "queues migration messages via drainMessages() when migrations run", func(t *testing.T) {
		_, cwd := newLoaderFixture(t)
		writeConfigFile(t, localConfigPath(cwd), `{"version":"0.12.2-20260521","pathAccess":{"mode":"ask","allowedPaths":["/tmp/outside/"]}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}

		messages := loader.DrainMessages()
		if !containsLine(messages, "pathAccess.allowedPaths was migrated from path strings to { kind, path } objects.") {
			t.Fatalf("messages = %q", messages)
		}
		if got := loader.DrainMessages(); len(got) != 0 {
			t.Fatalf("second drain = %q, want empty", got)
		}
	})

	tw(t, loaderFile, "notifies about permission gate pattern merging once per config", func(t *testing.T) {
		_, cwd := newLoaderFixture(t)
		path := localConfigPath(cwd)
		writeConfigFile(t, path, `{"version":"0.17.1","permissionGate":{"autoDenyPatterns":[{"pattern":"foo","regex":true}]}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		messages := loader.DrainMessages()
		if len(messages) != 1 || !strings.Contains(messages[0], "merged across global and project configs") {
			t.Fatalf("messages = %q", messages)
		}

		writeConfigFile(t, path, `{"version":"0.17.1","enabled":true}`)
		other := NewConfigLoader()
		if err := other.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := other.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		if got := other.DrainMessages(); len(got) != 0 {
			t.Fatalf("messages = %q, want empty", got)
		}

		writeConfigFile(t, path, `{"version":"0.19.0","permissionGate":{"autoDenyPatterns":[{"pattern":"foo","regex":true}]}}`)
		fresh := NewConfigLoader()
		if err := fresh.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := fresh.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		if got := fresh.DrainMessages(); len(got) != 0 {
			t.Fatalf("messages = %q, want empty", got)
		}
	})

	tw(t, loaderFile, `defaults to "local" when no scope sets alwaysScope`, func(t *testing.T) {
		newLoaderFixture(t)
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := loader.Config().PathAccess.AlwaysScope; got != "local" {
			t.Fatalf("alwaysScope = %q, want local", got)
		}
	})

	tw(t, loaderFile, `resolves to "global" when the global config sets alwaysScope`, func(t *testing.T) {
		agentDir, _ := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","pathAccess":{"alwaysScope":"global"}}`)
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := loader.Config().PathAccess.AlwaysScope; got != "global" {
			t.Fatalf("alwaysScope = %q, want global", got)
		}
	})

	tw(t, loaderFile, "prefers local over global, and memory over local", func(t *testing.T) {
		agentDir, cwd := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","pathAccess":{"alwaysScope":"global"}}`)
		writeConfigFile(t, localConfigPath(cwd), `{"version":"`+PackageVersion+`","pathAccess":{"alwaysScope":"local"}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		if got := loader.Config().PathAccess.AlwaysScope; got != "local" {
			t.Fatalf("alwaysScope = %q, want local", got)
		}

		if err := loader.Save("memory", Config{"pathAccess": map[string]any{"alwaysScope": "global"}}); err != nil {
			t.Fatalf("save: %v", err)
		}
		if got := loader.Config().PathAccess.AlwaysScope; got != "global" {
			t.Fatalf("alwaysScope = %q, want global", got)
		}
	})

	tw(t, loaderFile, "ignores invalid alwaysScope values", func(t *testing.T) {
		agentDir, cwd := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","pathAccess":{"alwaysScope":"global"}}`)
		writeConfigFile(t, localConfigPath(cwd), `{"version":"`+PackageVersion+`","pathAccess":{"alwaysScope":"bogus"}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		if got := loader.Config().PathAccess.AlwaysScope; got != "global" {
			t.Fatalf("alwaysScope = %q, want global", got)
		}
	})

	tw(t, loaderFile, "unions permissionGate.autoDenyPatterns from global and local scopes", func(t *testing.T) {
		agentDir, cwd := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","permissionGate":{"autoDenyPatterns":[{"pattern":"\\\\bfind\\\\s+/(?=\\\\s|$)","regex":true,"description":"global find /"}]}}`)
		writeConfigFile(t, localConfigPath(cwd), `{"version":"`+PackageVersion+`","permissionGate":{"autoDenyPatterns":[{"pattern":"project-skills-cli","regex":true,"description":"local skills cli"}]}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		var patterns []string
		for _, p := range loader.Config().PermissionGate.AutoDenyPatterns {
			patterns = append(patterns, p.Pattern)
		}
		if !containsString(patterns, `\\bfind\\s+/(?=\\s|$)`) {
			t.Fatalf("patterns = %q, missing global entry", patterns)
		}
		if !containsString(patterns, "project-skills-cli") {
			t.Fatalf("patterns = %q, missing local entry", patterns)
		}
	})

	tw(t, loaderFile, "unions permissionGate.allowedPatterns and patterns, deduped by pattern", func(t *testing.T) {
		agentDir, cwd := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","permissionGate":{"patterns":[{"pattern":"global-only"}],"allowedPatterns":[{"pattern":"allowed-a"}]}}`)
		writeConfigFile(t, localConfigPath(cwd), `{"version":"`+PackageVersion+`","permissionGate":{"patterns":[{"pattern":"global-only"},{"pattern":"local-only"}],"allowedPatterns":[{"pattern":"allowed-b"}]}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		cfg := loader.Config()
		var patterns []string
		for _, p := range cfg.PermissionGate.Patterns {
			patterns = append(patterns, p.Pattern)
		}
		for _, want := range []string{"global-only", "local-only", "rm -rf"} {
			if !containsString(patterns, want) {
				t.Fatalf("patterns = %q, missing %q", patterns, want)
			}
		}
		if n := countString(patterns, "global-only"); n != 1 {
			t.Fatalf("global-only appears %d times, want 1", n)
		}
		var allowed []string
		for _, p := range cfg.PermissionGate.AllowedPatterns {
			allowed = append(allowed, p.Pattern)
		}
		sortStrings(allowed)
		if jsonOf(t, allowed) != `["allowed-a","allowed-b"]` {
			t.Fatalf("allowedPatterns = %q", allowed)
		}
	})

	tw(t, loaderFile, "includes /dev/null when no user allowedPaths are configured", func(t *testing.T) {
		newLoaderFixture(t)
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		got := jsonOf(t, allowedPathsJSON(loader.Config()))
		if got != `[{"kind":"file","path":"/dev/null"}]` {
			t.Fatalf("allowedPaths = %s", got)
		}
	})

	tw(t, loaderFile, "layers user allowedPaths on top of /dev/null, deduped by kind:path", func(t *testing.T) {
		agentDir, cwd := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","pathAccess":{"allowedPaths":[{"kind":"file","path":"/dev/null"},{"kind":"directory","path":"~/code"}]}}`)
		writeConfigFile(t, localConfigPath(cwd), `{"version":"`+PackageVersion+`","pathAccess":{"allowedPaths":[{"kind":"directory","path":"~/code"},{"kind":"file","path":"/var/log/app.log"}]}}`)

		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if err := loader.LoadProject(cwd, trusted); err != nil {
			t.Fatalf("loadProject: %v", err)
		}
		got := jsonOf(t, allowedPathsJSON(loader.Config()))
		want := `[{"kind":"file","path":"/dev/null"},{"kind":"directory","path":"~/code"},{"kind":"file","path":"/var/log/app.log"}]`
		if got != want {
			t.Fatalf("allowedPaths = %s, want %s", got, want)
		}
	})

	tw(t, loaderFile, "excludes /dev/null when applyBuiltinDefaults is false", func(t *testing.T) {
		agentDir, _ := newLoaderFixture(t)
		writeConfigFile(t, globalConfigPath(agentDir), `{"version":"`+PackageVersion+`","applyBuiltinDefaults":false}`)
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := jsonOf(t, allowedPathsJSON(loader.Config())); got != `[]` {
			t.Fatalf("allowedPaths = %s, want []", got)
		}
	})

	tw(t, loaderFile, "defaults delegation.timeoutMs to 10000", func(t *testing.T) {
		newLoaderFixture(t)
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := loader.Config().Delegation.TimeoutMs; got != 10000 {
			t.Fatalf("timeoutMs = %d, want 10000", got)
		}
	})

	tw(t, loaderFile, "defaults prompts.inputGuardMs to 1000", func(t *testing.T) {
		newLoaderFixture(t)
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := loader.Config().Prompts.InputGuardMs; got != 1000 {
			t.Fatalf("inputGuardMs = %d, want 1000", got)
		}
	})
}

func TestConfigLoaderBounds(t *testing.T) {
	loadWith := func(t *testing.T, config map[string]any) ResolvedConfig {
		t.Helper()
		agentDir, _ := newLoaderFixture(t)
		raw := map[string]any{"version": PackageVersion}
		for k, v := range config {
			raw[k] = v
		}
		writeConfigFile(t, globalConfigPath(agentDir), jsonOf(t, raw))
		loader := NewConfigLoader()
		if err := loader.Load(); err != nil {
			t.Fatalf("load: %v", err)
		}
		return loader.Config()
	}

	for _, tc := range []struct {
		in   any
		want int
	}{
		{-1, 10000},
		{"fast", 10000},
		{120000, 60000},
		{2500, 2500},
	} {
		got := loadWith(t, map[string]any{"delegation": map[string]any{"timeoutMs": tc.in}}).Delegation.TimeoutMs
		if got != tc.want {
			t.Fatalf("timeoutMs %v = %d, want %d", tc.in, got, tc.want)
		}
	}

	for _, tc := range []struct {
		in   any
		want int
	}{
		{-1, 1000},
		{"slow", 1000},
		{60000, 10000},
		{0, 0},
		{1500, 1500},
	} {
		got := loadWith(t, map[string]any{"prompts": map[string]any{"inputGuardMs": tc.in}}).Prompts.InputGuardMs
		if got != tc.want {
			t.Fatalf("inputGuardMs %v = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func allowedPathsJSON(config ResolvedConfig) any {
	if config.PathAccess.AllowedPaths == nil {
		return []AllowedPath{}
	}
	return config.PathAccess.AllowedPaths
}

func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

func containsString(list []string, want string) bool { return countString(list, want) > 0 }

func countString(list []string, want string) int {
	n := 0
	for _, item := range list {
		if item == want {
			n++
		}
	}
	return n
}

func sortStrings(list []string) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j] < list[j-1]; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}
