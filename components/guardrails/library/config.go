package guardrails

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Config loader and scope merge (src/shared/config/loader.ts +
// src/shared/config/migration/*). Scopes and their files are the Pigpen ones
// (port/PORT.md, Q6): <agent dir>/extensions/guardrails.json for global and
// <cwd>/.pig/extensions/guardrails.json for local, with memory in process.

// PackageName and PackageVersion are the upstream package identity. The version
// is what a saved config is stamped with and what the migrations compare
// against, so it stays upstream's value: bumping it would silently skip
// migrations on every existing config.
const (
	PackageName    = "@aliou/pi-guardrails"
	PackageVersion = "0.24.0"
)

// Config is one scope's raw config object, as read from its file.
type Config map[string]any

// ResolvedConfig is the merged, defaulted config the extensions read.
type ResolvedConfig struct {
	Version              string                 `json:"version"`
	Enabled              bool                   `json:"enabled"`
	ApplyBuiltinDefaults bool                   `json:"applyBuiltinDefaults"`
	Features             map[string]bool        `json:"features"`
	Policies             PoliciesConfig         `json:"policies"`
	PathAccess           ResolvedPathAccess     `json:"pathAccess"`
	Delegation           DelegationConfig       `json:"delegation"`
	Prompts              PromptsConfig          `json:"prompts"`
	PermissionGate       ResolvedPermissionGate `json:"permissionGate"`
}

type PoliciesConfig struct {
	Rules []PolicyRule `json:"rules"`
}

// PolicyRule is one named file-protection rule (types.ts PolicyRule).
type PolicyRule struct {
	ID              string          `json:"id"`
	Name            string          `json:"name,omitempty"`
	Description     string          `json:"description,omitempty"`
	Patterns        []PatternConfig `json:"patterns"`
	AllowedPatterns []PatternConfig `json:"allowedPatterns,omitempty"`
	Protection      string          `json:"protection"`
	OnlyIfExists    *bool           `json:"onlyIfExists,omitempty"`
	RespectCwd      *bool           `json:"respectCwd,omitempty"`
	BlockMessage    string          `json:"blockMessage,omitempty"`
	Enabled         *bool           `json:"enabled,omitempty"`
}

type ResolvedPathAccess struct {
	Mode         string        `json:"mode"`
	ApplyTo      string        `json:"applyTo"`
	AllowedPaths []AllowedPath `json:"allowedPaths"`
	AlwaysScope  string        `json:"alwaysScope"`
}

type DelegationConfig struct {
	TimeoutMs int `json:"timeoutMs"`
}

type PromptsConfig struct {
	InputGuardMs int `json:"inputGuardMs"`
}

type ResolvedPermissionGate struct {
	Patterns            []PatternConfig `json:"patterns"`
	UseBuiltinMatchers  bool            `json:"useBuiltinMatchers"`
	RequireConfirmation bool            `json:"requireConfirmation"`
	AllowedPatterns     []PatternConfig `json:"allowedPatterns"`
	AutoDenyPatterns    []PatternConfig `json:"autoDenyPatterns"`
}

// ConfigLoader holds the three scopes and the config they resolve to.
type ConfigLoader struct {
	globalPath   string
	localPath    string
	global       Config
	local        Config
	memory       Config
	resolved     ResolvedConfig
	messages     []string
	projectState string // "pending", "trusted" or "untrusted"
}

// NewConfigLoader resolves the global config path the way the host does and
// returns a loader with nothing read yet.
func NewConfigLoader() *ConfigLoader {
	return &ConfigLoader{
		globalPath:   filepath.Join(agentDir(), "extensions", "guardrails.json"),
		projectState: "pending",
	}
}

// agentDir is the directory the config lives in: the host's own answer first
// (PIG_EXT_HOST_INFO carries the directory the session runs with), then PiG's
// rule, then Pi's variable for compatibility with the original environment.
func agentDir() string {
	if d, err := sdk.AgentDir(); err == nil {
		if d = strings.TrimSpace(d); d != "" {
			return d
		}
	}
	for _, name := range []string{"PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR"} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return expandAgentHome(v)
		}
	}
	if h := strings.TrimSpace(os.Getenv("PIG_HOME")); h != "" {
		return filepath.Join(expandAgentHome(h), "agent")
	}
	return filepath.Join(homeDir(), ".pig", "agent")
}

func expandAgentHome(v string) string {
	if filepath.IsAbs(v) || strings.HasPrefix(v, "/") || strings.HasPrefix(v, `\`) {
		return filepath.Clean(v)
	}
	if v == "~" {
		return homeDir()
	}
	if strings.HasPrefix(v, "~/") || strings.HasPrefix(v, `~\`) {
		return filepath.Join(homeDir(), v[2:])
	}
	return filepath.Join(homeDir(), v)
}

// Load reads the global scope, migrates it, and merges. Memory resets, as
// upstream's does.
func (l *ConfigLoader) Load() error {
	l.projectState = "pending"
	l.localPath = ""
	l.local = nil
	l.memory = nil
	l.global = l.readFile(l.globalPath)
	if l.global != nil {
		l.global = l.applyMigrations(l.global, l.globalPath)
	}
	return l.merge()
}

// LoadProject reads the local scope when the project is trusted. An untrusted
// project's file is left alone and reported through DrainMessages.
func (l *ConfigLoader) LoadProject(cwd string, isProjectTrusted func() bool) error {
	l.local = nil
	// ponytail: no walk up to a project root; the session cwd owns the file.
	// Add the walk when a nested cwd is expected to share the project config.
	l.localPath = filepath.Join(cwd, ".pig", "extensions", "guardrails.json")
	if isProjectTrusted() {
		l.projectState = "trusted"
		l.local = l.readFile(l.localPath)
		if l.local != nil {
			l.local = l.applyMigrations(l.local, l.localPath)
		}
	} else {
		l.projectState = "untrusted"
		if _, err := os.Stat(l.localPath); err == nil {
			l.messages = append(l.messages, "Ignored "+l.localPath+
				": project not trusted. Use /trust and restart Pi to apply it.")
		}
	}
	return l.merge()
}

// Config is the resolved config. Call Load first.
func (l *ConfigLoader) Config() ResolvedConfig { return l.resolved }

// RawConfig is one scope's config as read, nil when that scope has none.
func (l *ConfigLoader) RawConfig(scope string) Config {
	switch scope {
	case "global":
		return l.global
	case "local":
		return l.local
	case "memory":
		return l.memory
	}
	return nil
}

// ScopePath is the file a scope reads and writes, "" for memory.
func (l *ConfigLoader) ScopePath(scope string) string {
	switch scope {
	case "global":
		return l.globalPath
	case "local":
		return l.localPath
	}
	return ""
}

// ProjectState reports whether the local scope was trusted when loaded.
func (l *ConfigLoader) ProjectState() string { return l.projectState }

// EnabledScopes is the scopes the commands may write, in upstream's order.
func (l *ConfigLoader) EnabledScopes() []string { return []string{"global", "local", "memory"} }

// DrainMessages returns the queued migration notices and config problems, and
// clears the queue.
func (l *ConfigLoader) DrainMessages() []string {
	out := l.messages
	l.messages = nil
	return out
}

// Save writes one scope and re-merges. Memory is in-process only.
func (l *ConfigLoader) Save(scope string, config Config) error {
	if scope == "memory" {
		l.memory = config
		return l.merge()
	}
	if scope != "global" && scope != "local" {
		return errors.New(`Scope "` + scope + `" is not enabled`)
	}
	if scope == "local" && l.projectState != "trusted" {
		return errors.New("Project settings are not trusted")
	}
	path := l.ScopePath(scope)
	if path == "" {
		return errors.New(`No path configured for scope "` + scope + `"`)
	}
	if err := l.writeFile(path, ensureConfigVersion(config)); err != nil {
		return err
	}
	if scope == "global" {
		l.global = l.readFile(path)
	} else {
		l.local = l.readFile(path)
	}
	return l.merge()
}

// ensureConfigVersion stamps the package version on a config that has none, so
// a file Guardrails writes is never treated as pre-v0.
func ensureConfigVersion(config Config) Config {
	if v, ok := config["version"].(string); ok && strings.TrimSpace(v) != "" {
		return config
	}
	stamped := cloneConfig(config)
	stamped["version"] = PackageVersion
	return stamped
}

func (l *ConfigLoader) readFile(path string) Config {
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			l.messages = append(l.messages, "[settings] Failed to read config "+path+": "+err.Error())
		}
		return nil
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		// A corrupt config behaves like a missing one; the extension surfaces it.
		l.messages = append(l.messages, "[settings] Failed to parse config "+path+": "+err.Error())
		return nil
	}
	delete(parsed, "$schema")
	return Config(parsed)
}

// writeFile writes a config with the schema URL first, two-space indent and a
// trailing newline, as upstream's save does.
func (l *ConfigLoader) writeFile(path string, config Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	output := string(body)
	if schemaURL := buildSchemaURL(); schemaURL != "" {
		quoted, err := json.Marshal(schemaURL)
		if err != nil {
			return err
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(output, "{"), "}")
		if strings.TrimSpace(inner) == "" {
			output = `{"$schema":` + string(quoted) + `}`
		} else {
			output = `{"$schema":` + string(quoted) + `,` + inner + `}`
		}
	}
	return os.WriteFile(path, []byte(output+"\n"), 0o644)
}

// buildSchemaURL is the schema URL a saved config points editors at
// (@aliou/pi-utils-settings buildSchemaUrl): the config shape is unchanged by
// the port, so the schema stays the one that describes it.
func buildSchemaURL() string {
	return "https://unpkg.com/" + PackageName + "@" + PackageVersion + "/schema.json"
}

func cloneConfig(config Config) Config {
	out := make(Config, len(config))
	for k, v := range config {
		out[k] = v
	}
	return out
}

// merge deep-merges defaults -> global -> local -> memory, then applies the
// after-merge rules, and decodes the result.
func (l *ConfigLoader) merge() error {
	merged := defaultConfig()
	for _, scope := range []Config{l.global, l.local, l.memory} {
		if scope != nil {
			deepMerge(merged, scope)
		}
	}
	afterMerge(merged, l.global, l.local, l.memory)
	body, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	var resolved ResolvedConfig
	if err := json.Unmarshal(body, &resolved); err != nil {
		return err
	}
	l.resolved = resolved
	return nil
}

func deepMerge(target, source map[string]any) {
	for key, value := range source {
		if value == nil {
			continue
		}
		if nested, ok := value.(map[string]any); ok {
			if existing, ok := target[key].(map[string]any); ok {
				deepMerge(existing, nested)
			} else {
				target[key] = nested
			}
			continue
		}
		target[key] = value
	}
}

// afterMerge applies the rules a plain deep merge cannot express: rules deduped
// by id, pattern arrays unioned by pattern, allowed paths deduped by kind:path,
// alwaysScope by scope priority, and the two numeric bounds.
func afterMerge(resolved, global, local, memory Config) {
	resolved["policies"] = map[string]any{
		"rules": mergeRules(resolved, global, local, memory),
	}
	mergePermissionGate(resolved, global, local, memory)
	mergeAllowedPaths(resolved, global, local, memory)

	alwaysScope := "local"
	for _, scope := range []Config{memory, local, global} {
		if v, _ := nested(scope, "pathAccess")["alwaysScope"].(string); v == "local" || v == "global" {
			alwaysScope = v
			break
		}
	}
	pathAccess := nested(resolved, "pathAccess")
	pathAccess["alwaysScope"] = alwaysScope

	delegation := nested(resolved, "delegation")
	delegation["timeoutMs"] = boundedNumber(delegation["timeoutMs"], 60000, 10000, 1)
	prompts := nested(resolved, "prompts")
	prompts["inputGuardMs"] = boundedNumber(prompts["inputGuardMs"], 10000, 1000, 0)
}

// boundedNumber clamps a finite number to max, and falls back to the default
// when the value is not a number or is below min.
func boundedNumber(value any, max, fallback, min int) int {
	n, ok := value.(float64)
	if !ok || n != n || n < float64(min) {
		return fallback
	}
	if n > float64(max) {
		return max
	}
	return int(n)
}

func mergeRules(resolved, global, local, memory Config) []any {
	var order []string
	byID := map[string]any{}
	add := func(rules any) {
		list, _ := rules.([]any)
		for _, item := range list {
			rule, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id, _ := rule["id"].(string)
			if _, seen := byID[id]; !seen {
				order = append(order, id)
			}
			byID[id] = rule
		}
	}
	if applyBuiltinDefaults, _ := resolved["applyBuiltinDefaults"].(bool); applyBuiltinDefaults {
		add(nested(defaultConfig(), "policies")["rules"])
	}
	for _, scope := range []Config{global, local, memory} {
		add(nested(scope, "policies")["rules"])
	}
	out := make([]any, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func mergePermissionGate(resolved, global, local, memory Config) {
	gate := nested(resolved, "permissionGate")
	customPatterns := firstPresent(
		nested(memory, "permissionGate")["customPatterns"],
		nested(local, "permissionGate")["customPatterns"],
		nested(global, "permissionGate")["customPatterns"],
	)
	if customPatterns != nil {
		gate["patterns"] = customPatterns
		gate["useBuiltinMatchers"] = false
	} else {
		gate["patterns"] = mergePatternArrays(
			nested(defaultConfig(), "permissionGate")["patterns"],
			nested(global, "permissionGate")["patterns"],
			nested(local, "permissionGate")["patterns"],
			nested(memory, "permissionGate")["patterns"],
		)
	}
	gate["allowedPatterns"] = mergePatternArrays(
		nested(global, "permissionGate")["allowedPatterns"],
		nested(local, "permissionGate")["allowedPatterns"],
		nested(memory, "permissionGate")["allowedPatterns"],
	)
	gate["autoDenyPatterns"] = mergePatternArrays(
		nested(global, "permissionGate")["autoDenyPatterns"],
		nested(local, "permissionGate")["autoDenyPatterns"],
		nested(memory, "permissionGate")["autoDenyPatterns"],
	)
}

// mergePatternArrays unions pattern lists by `pattern`, keeping the position of
// the first entry and the value of the last.
func mergePatternArrays(lists ...any) []any {
	var order []string
	byPattern := map[string]any{}
	for _, list := range lists {
		items, _ := list.([]any)
		for _, item := range items {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			pattern, _ := entry["pattern"].(string)
			if _, seen := byPattern[pattern]; !seen {
				order = append(order, pattern)
			}
			byPattern[pattern] = entry
		}
	}
	out := make([]any, 0, len(order))
	for _, pattern := range order {
		out = append(out, byPattern[pattern])
	}
	return out
}

func mergeAllowedPaths(resolved, global, local, memory Config) {
	var order []string
	byKey := map[string]any{}
	add := func(entry any) {
		obj, ok := entry.(map[string]any)
		if !ok {
			return
		}
		path, _ := obj["path"].(string)
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		kind := KindFile
		if obj["kind"] == KindDirectory {
			kind = KindDirectory
		}
		key := kind + ":" + path
		if _, seen := byKey[key]; !seen {
			order = append(order, key)
		}
		byKey[key] = map[string]any{"kind": kind, "path": path}
	}
	if applyBuiltinDefaults, _ := resolved["applyBuiltinDefaults"].(bool); applyBuiltinDefaults {
		items, _ := nested(defaultConfig(), "pathAccess")["allowedPaths"].([]any)
		for _, entry := range items {
			add(entry)
		}
	}
	for _, scope := range []Config{global, local, memory} {
		items, _ := nested(scope, "pathAccess")["allowedPaths"].([]any)
		for _, entry := range items {
			add(entry)
		}
	}
	out := make([]any, 0, len(order))
	for _, key := range order {
		out = append(out, byKey[key])
	}
	nested(resolved, "pathAccess")["allowedPaths"] = out
}

// nested returns a scope's object at key, as an empty map when absent, so
// callers can read and write without nil checks.
func nested(config Config, key string) map[string]any {
	if config == nil {
		return map[string]any{}
	}
	if obj, ok := config[key].(map[string]any); ok {
		return obj
	}
	return map[string]any{}
}

func firstPresent(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}
