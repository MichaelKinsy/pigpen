package pigopencode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ToolOutputConfig holds output truncation limits for tool responses.
type ToolOutputConfig struct {
	MaxBytes int `json:"max_bytes,omitempty"`
	MaxLines int `json:"max_lines,omitempty"`
}

// SkillsConfig holds extra skill discovery paths.
type SkillsConfig struct {
	Paths []string `json:"paths,omitempty"`
}

// AgentConfig holds per-agent configuration overrides from opencode.json or markdown frontmatter.
type AgentConfig struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Mode        string   `json:"mode,omitempty"` // "primary", "subagent", "all"
	Model       string   `json:"model,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	Permission  any      `json:"permission,omitempty"`
	Permissions any      `json:"permissions,omitempty"`
	Color       string   `json:"color,omitempty"`
	Hidden      bool     `json:"hidden,omitempty"`
	Steps       int      `json:"steps,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	TopP        *float64 `json:"top_p,omitempty"`
	SourcePath  string   `json:"-"`
}

// CommandConfig holds an inline custom command declared in opencode.json (`command` / `commands`).
type CommandConfig struct {
	Template    string `json:"template,omitempty"`
	Description string `json:"description,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Model       string `json:"model,omitempty"`
	Subtask     bool   `json:"subtask,omitempty"`
}

// ProviderModelLimit holds context/output token limits for a custom provider model.
type ProviderModelLimit struct {
	Context int `json:"context,omitempty"`
	Output  int `json:"output,omitempty"`
}

// ProviderModelEntry holds a model entry inside a custom provider declaration.
type ProviderModelEntry struct {
	ID        string             `json:"id,omitempty"`
	Name      string             `json:"name,omitempty"`
	Limit     ProviderModelLimit `json:"limit,omitempty"`
	Reasoning bool               `json:"reasoning,omitempty"`
}

// ProviderOptions holds transport/auth options for a custom provider.
type ProviderOptions struct {
	BaseURL string            `json:"baseURL,omitempty"`
	APIKey  string            `json:"apiKey,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// ProviderEntry holds a provider declaration from opencode.json (`provider` / `providers`).
type ProviderEntry struct {
	Name    string                        `json:"name,omitempty"`
	NPM     string                        `json:"npm,omitempty"`
	API     string                        `json:"api,omitempty"`
	Options ProviderOptions               `json:"options,omitempty"`
	Models  map[string]ProviderModelEntry `json:"models,omitempty"`
}

// CLIConfig holds read-only preferences from cli.json (theme, keybinds).
type CLIConfig struct {
	Theme    string            `json:"theme,omitempty"`
	Keybinds map[string]string `json:"keybinds,omitempty"`
}

// CommandDef holds a discovered custom slash command from .opencode/commands/*.md or config.
type CommandDef struct {
	Name        string
	Description string
	Agent       string
	Model       string
	Subtask     bool
	Template    string
	SourcePath  string
}

// SkillDef holds a discovered skill from SKILL.md.
type SkillDef struct {
	Name        string
	Description string
	Content     string
	BaseDir     string
	SourcePath  string
}

// MCPServerConfig holds an MCP server declaration from opencode.json.
type MCPServerConfig struct {
	Type        string            `json:"type,omitempty"` // "local" or "remote"
	Command     []string          `json:"command,omitempty"`
	URL         string            `json:"url,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
	Timeout     int               `json:"timeout,omitempty"`
}

// FormatterConfig holds an optional post-edit auto-formatter configuration.
type FormatterConfig struct {
	Command     []string          `json:"command,omitempty"`
	Extensions  []string          `json:"extensions,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	Disabled    bool              `json:"disabled,omitempty"`
}

// WebsearchConfig holds optional websearch provider settings.
type WebsearchConfig struct {
	Provider string `json:"provider,omitempty"` // exa, brave, tavily, parallel, ddg
	APIKey   string `json:"api_key,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
}

// WorktreeConfig holds optional git worktree defaults.
type WorktreeConfig struct {
	BaseDir    string `json:"base_dir,omitempty"`
	AutoCreate bool   `json:"auto_create,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
}

// WatcherConfig holds file watcher / search ignore patterns.
type WatcherConfig struct {
	Ignore []string `json:"ignore,omitempty"`
}

// ReferenceConfig describes an external reference repo/path/URL surfaced in the prompt.
type ReferenceConfig struct {
	Name        string `json:"name,omitempty"`
	Path        string `json:"path,omitempty"`
	URL         string `json:"url,omitempty"`
	Repository  string `json:"repository,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Description string `json:"description,omitempty"`
	Hidden      bool   `json:"hidden,omitempty"`
}

// OpenCodeConfig is the merged read-only OpenCode configuration (supports both v1 and v2.4.3 keys).
type OpenCodeConfig struct {
	Model        string                     `json:"model,omitempty"`
	SmallModel   string                     `json:"small_model,omitempty"`
	Theme        string                     `json:"theme,omitempty"`
	DefaultAgent string                     `json:"default_agent,omitempty"`
	Instructions []string                   `json:"instructions,omitempty"`
	Permission   any                        `json:"permission,omitempty"`  // v1 string or map[string]any
	Permissions  any                        `json:"permissions,omitempty"` // v2 array of {action,resource,effect} or map
	Agent        map[string]*AgentConfig    `json:"agent,omitempty"`       // v1 singular
	Agents       map[string]*AgentConfig    `json:"agents,omitempty"`      // v2 plural
	Command      map[string]*CommandConfig  `json:"command,omitempty"`     // v1 singular
	Commands     map[string]*CommandConfig  `json:"commands,omitempty"`    // v2 plural
	Provider     map[string]*ProviderEntry  `json:"provider,omitempty"`    // v1 singular
	Providers    map[string]*ProviderEntry  `json:"providers,omitempty"`   // v2 plural
	Plugin       []string                   `json:"plugin,omitempty"`      // v1 singular
	Plugins      []string                   `json:"plugins,omitempty"`     // v2 plural
	Experimental map[string]any             `json:"experimental,omitempty"`
	Automations  map[string]any             `json:"automations,omitempty"`
	MCP          map[string]MCPServerConfig `json:"mcp,omitempty"`
	ToolOutput   ToolOutputConfig           `json:"tool_output,omitempty"`
	Skills       SkillsConfig               `json:"skills,omitempty"`
	Keybinds     map[string]string          `json:"keybinds,omitempty"`
	Timezone     string                     `json:"timezone,omitempty"`
	Username     string                     `json:"username,omitempty"`
	Formatter    map[string]FormatterConfig `json:"-"`
	Websearch    WebsearchConfig            `json:"websearch,omitempty"`
	Snapshots    *bool                      `json:"snapshots,omitempty"`
	Worktree     WorktreeConfig             `json:"worktree,omitempty"`
	Policies     any                        `json:"policies,omitempty"`
	Watcher      WatcherConfig              `json:"watcher,omitempty"`
	References   []ReferenceConfig          `json:"-"`
	LSP          map[string]any             `json:"-"`

	// Runtime discovery metadata (never written back to disk).
	LoadedFiles      []string               `json:"-"`
	Warnings         []string               `json:"-"`
	PermissionRules  []PermissionRule       `json:"-"`
	PolicyRules      []PermissionRule       `json:"-"`
	CustomAgents     map[string]AgentConfig `json:"-"`
	CustomCommands   map[string]CommandDef  `json:"-"`
	DiscoveredSkills map[string]SkillDef    `json:"-"`
	InstructionFiles []InstructionFile      `json:"-"`
}

// InstructionFile is a discovered instruction file (AGENTS.md, CLAUDE.md, etc.).
type InstructionFile struct {
	Path    string
	Content string
}

// StripJSONC strips // line comments, /* */ block comments, and trailing commas
// before } or ] while preserving string literals verbatim.
func StripJSONC(input []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(input))

	inString := false
	escaped := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(input); i++ {
		c := input[i]

		if inLineComment {
			if c == '\n' {
				inLineComment = false
				out.WriteByte(c)
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(input) && input[i+1] == '/' {
				inBlockComment = false
				i++
			} else if c == '\n' {
				out.WriteByte('\n')
			}
			continue
		}
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}

		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(input) {
			if input[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if input[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		out.WriteByte(c)
	}

	// Second pass: remove trailing commas before '}' or ']'.
	cleaned := out.Bytes()
	var final bytes.Buffer
	final.Grow(len(cleaned))
	inString = false
	escaped = false
	for i := 0; i < len(cleaned); i++ {
		c := cleaned[i]
		if inString {
			final.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			final.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(cleaned) && (cleaned[j] == ' ' || cleaned[j] == '\t' || cleaned[j] == '\r' || cleaned[j] == '\n') {
				j++
			}
			if j < len(cleaned) && (cleaned[j] == '}' || cleaned[j] == ']') {
				continue
			}
		}
		final.WriteByte(c)
	}
	return final.Bytes()
}

// globalConfigDir returns $XDG_CONFIG_HOME/opencode or ~/.config/opencode.
func globalConfigDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "opencode")
}

// LoadOpenCodeConfig loads OpenCode configuration and discovers agents, commands,
// skills, and instruction files strictly read-only. Never creates or modifies files.
func LoadOpenCodeConfig(cwd string) *OpenCodeConfig {
	cfg := &OpenCodeConfig{
		Theme:            "opencode",
		DefaultAgent:     "build",
		Agent:            make(map[string]*AgentConfig),
		Agents:           make(map[string]*AgentConfig),
		Command:          make(map[string]*CommandConfig),
		Commands:         make(map[string]*CommandConfig),
		Provider:         make(map[string]*ProviderEntry),
		Providers:        make(map[string]*ProviderEntry),
		Experimental:     make(map[string]any),
		Automations:      make(map[string]any),
		MCP:              make(map[string]MCPServerConfig),
		Keybinds:         make(map[string]string),
		Formatter:        make(map[string]FormatterConfig),
		LSP:              make(map[string]any),
		CustomAgents:     make(map[string]AgentConfig),
		CustomCommands:   make(map[string]CommandDef),
		DiscoveredSkills: make(map[string]SkillDef),
		ToolOutput: ToolOutputConfig{
			MaxBytes: 50 * 1024,
			MaxLines: 2000,
		},
	}

	if cwd == "" {
		if d, err := os.Getwd(); err == nil {
			cwd = d
		}
	}
	absCwd, err := filepath.Abs(cwd)
	if err == nil {
		cwd = absCwd
	}

	// 1. Global config files in precedence order (including v2 cli.json read-only).
	gDir := globalConfigDir()
	if gDir != "" {
		for _, name := range []string{"config.json", "opencode.json", "opencode.jsonc"} {
			cfg.mergeConfigFile(filepath.Join(gDir, name))
		}
		cfg.mergeCLIConfigFile(filepath.Join(gDir, "cli.json"))
	}

	// 2. $OPENCODE_CONFIG explicit file path.
	if envPath := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG")); envPath != "" {
		cfg.mergeConfigFile(expandHomePath(envPath))
	}

	// 3. Project ancestor configs (top-down from root/git-root to cwd) unless disabled.
	disableProject := strings.TrimSpace(os.Getenv("OPENCODE_DISABLE_PROJECT_CONFIG")) == "1" ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("OPENCODE_DISABLE_PROJECT_CONFIG")), "true")
	var ancestors []string
	if cwd != "" {
		ancestors = projectAncestors(cwd)
	}
	if !disableProject {
		for _, dir := range ancestors {
			for _, rel := range []string{
				"opencode.json",
				"opencode.jsonc",
				filepath.Join(".opencode", "opencode.json"),
				filepath.Join(".opencode", "opencode.jsonc"),
			} {
				cfg.mergeConfigFile(filepath.Join(dir, rel))
			}
			cfg.mergeCLIConfigFile(filepath.Join(dir, ".opencode", "cli.json"))
		}
	}
	// 4. $OPENCODE_CONFIG_CONTENT inline JSONC.
	if inline := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_CONTENT")); inline != "" {
		cfg.mergeConfigBytes([]byte(inline), "env:OPENCODE_CONFIG_CONTENT")
	}

	// 5. $OPENCODE_PERMISSION inline JSON.
	if permEnv := strings.TrimSpace(os.Getenv("OPENCODE_PERMISSION")); permEnv != "" {
		var raw any
		if err := json.Unmarshal(StripJSONC([]byte(permEnv)), &raw); err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("invalid OPENCODE_PERMISSION JSON: %v", err))
		} else {
			rules := parsePermissionConfig(raw)
			cfg.PermissionRules = append(cfg.PermissionRules, rules...)
		}
	}

	// 6. Discover custom agents, commands, skills, and instructions.
	var searchRoots []string
	if gDir != "" {
		searchRoots = append(searchRoots, gDir)
	}
	if !disableProject {
		for _, dir := range ancestors {
			searchRoots = append(searchRoots, filepath.Join(dir, ".opencode"))
		}
	}

	for _, root := range searchRoots {
		cfg.discoverAgents(root)
		cfg.discoverCommands(root)
		cfg.discoverSkills(root)
	}

	// Additional skill locations: .claude/skills, .agents/skills, and config.skills.paths.
	home, _ := os.UserHomeDir()
	if home != "" {
		cfg.discoverSkillsFromDir(filepath.Join(home, ".claude", "skills"))
		cfg.discoverSkillsFromDir(filepath.Join(home, ".agents", "skills"))
	}
	if !disableProject {
		for _, dir := range ancestors {
			cfg.discoverSkillsFromDir(filepath.Join(dir, ".claude", "skills"))
			cfg.discoverSkillsFromDir(filepath.Join(dir, ".agents", "skills"))
		}
	}
	for _, p := range cfg.Skills.Paths {
		resolved := expandHomePath(p)
		if !filepath.IsAbs(resolved) && cwd != "" {
			resolved = filepath.Join(cwd, resolved)
		}
		cfg.discoverSkillsFromDir(resolved)
	}

	// Merge agent overrides from opencode.json (both v1 `agent` and v2 `agents`) into CustomAgents.
	mergeAgentMap := func(m map[string]*AgentConfig) {
		for name, ac := range m {
			if ac == nil {
				continue
			}
			existing := cfg.CustomAgents[name]
			if existing.Name == "" {
				existing.Name = name
			}
			if ac.Name != "" {
				existing.Name = ac.Name
			}
			if ac.Description != "" {
				existing.Description = ac.Description
			}
			if ac.Mode != "" {
				existing.Mode = ac.Mode
			}
			if ac.Model != "" {
				existing.Model = ac.Model
			}
			if ac.Prompt != "" {
				existing.Prompt = ac.Prompt
			}
			if ac.Color != "" {
				existing.Color = ac.Color
			}
			if ac.Hidden {
				existing.Hidden = true
			}
			if ac.Steps > 0 {
				existing.Steps = ac.Steps
			}
			if ac.Permission != nil {
				existing.Permission = ac.Permission
			}
			if ac.Permissions != nil {
				existing.Permissions = ac.Permissions
			}
			cfg.CustomAgents[name] = existing
		}
	}
	mergeAgentMap(cfg.Agent)
	mergeAgentMap(cfg.Agents)

	// Merge inline commands from opencode.json (both v1 `command` and v2 `commands`).
	mergeCmdMap := func(m map[string]*CommandConfig) {
		for name, cc := range m {
			if cc == nil || strings.TrimSpace(cc.Template) == "" {
				continue
			}
			cfg.CustomCommands[name] = CommandDef{
				Name:        name,
				Description: cc.Description,
				Agent:       cc.Agent,
				Model:       cc.Model,
				Subtask:     cc.Subtask,
				Template:    strings.TrimSpace(cc.Template),
				SourcePath:  "opencode.json",
			}
		}
	}
	mergeCmdMap(cfg.Command)
	mergeCmdMap(cfg.Commands)

	cfg.discoverInstructions(gDir, ancestors, cwd, disableProject)
	// Re-append high-precedence policies at the end of PermissionRules so org/managed
	// policies outrank user/project permissions under last-match-wins evaluation.
	if len(cfg.PolicyRules) > 0 {
		cfg.PermissionRules = append(cfg.PermissionRules, cfg.PolicyRules...)
	}
	return cfg
}

func (cfg *OpenCodeConfig) mergeCLIConfigFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	stripped := StripJSONC(data)
	var cli CLIConfig
	if err := json.Unmarshal(stripped, &cli); err != nil {
		cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("failed to parse %s: %v", path, err))
		return
	}
	cfg.LoadedFiles = append(cfg.LoadedFiles, path)
	if cli.Theme != "" {
		cfg.Theme = cli.Theme
	}
	for k, v := range cli.Keybinds {
		cfg.Keybinds[k] = v
	}
}
func (cfg *OpenCodeConfig) mergeConfigFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if cfg.mergeConfigBytes(data, path) {
		cfg.LoadedFiles = append(cfg.LoadedFiles, path)
	}
}

func (cfg *OpenCodeConfig) mergeConfigBytes(data []byte, source string) bool {
	stripped := StripJSONC(data)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(stripped, &raw); err != nil {
		cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("failed to parse %s: %v", source, err))
		return false
	}

	var partial OpenCodeConfig
	if err := json.Unmarshal(stripped, &partial); err != nil {
		cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("partial parse warning in %s: %v", source, err))
	}

	if partial.Model != "" {
		cfg.Model = partial.Model
	}
	if partial.SmallModel != "" {
		cfg.SmallModel = partial.SmallModel
	}
	if partial.Theme != "" {
		cfg.Theme = partial.Theme
	}
	if partial.DefaultAgent != "" {
		cfg.DefaultAgent = partial.DefaultAgent
	}
	if len(partial.Instructions) > 0 {
		cfg.Instructions = append(cfg.Instructions, partial.Instructions...)
	}
	if partial.ToolOutput.MaxBytes > 0 {
		cfg.ToolOutput.MaxBytes = partial.ToolOutput.MaxBytes
	}
	if partial.ToolOutput.MaxLines > 0 {
		cfg.ToolOutput.MaxLines = partial.ToolOutput.MaxLines
	}
	if len(partial.Skills.Paths) > 0 {
		cfg.Skills.Paths = append(cfg.Skills.Paths, partial.Skills.Paths...)
	}
	for k, v := range partial.MCP {
		cfg.MCP[k] = v
	}
	for k, v := range partial.Agent {
		if v != nil {
			cfg.Agent[k] = v
		}
	}
	for k, v := range partial.Agents {
		if v != nil {
			cfg.Agents[k] = v
			cfg.Agent[k] = v
		}
	}
	for k, v := range partial.Command {
		if v != nil {
			cfg.Command[k] = v
		}
	}
	for k, v := range partial.Commands {
		if v != nil {
			cfg.Commands[k] = v
			cfg.Command[k] = v
		}
	}
	for k, v := range partial.Provider {
		if v != nil {
			cfg.Provider[k] = mergeProviderEntry(cfg.Provider[k], v)
		}
	}
	for k, v := range partial.Providers {
		if v != nil {
			merged := mergeProviderEntry(cfg.Providers[k], v)
			cfg.Providers[k] = merged
			cfg.Provider[k] = mergeProviderEntry(cfg.Provider[k], v)
		}
	}
	if len(partial.Plugin) > 0 {
		cfg.Plugin = append(cfg.Plugin, partial.Plugin...)
	}
	if len(partial.Plugins) > 0 {
		cfg.Plugins = append(cfg.Plugins, partial.Plugins...)
	}
	for k, v := range partial.Experimental {
		cfg.Experimental[k] = v
	}
	for k, v := range partial.Automations {
		cfg.Automations[k] = v
	}
	for k, v := range partial.Keybinds {
		cfg.Keybinds[k] = v
	}
	if partial.Timezone != "" {
		cfg.Timezone = partial.Timezone
	}
	if partial.Username != "" {
		cfg.Username = partial.Username
	}
	if partial.Snapshots != nil {
		val := *partial.Snapshots
		cfg.Snapshots = &val
	}
	if partial.Websearch.Provider != "" {
		cfg.Websearch.Provider = partial.Websearch.Provider
	}
	if partial.Websearch.APIKey != "" {
		cfg.Websearch.APIKey = partial.Websearch.APIKey
	}
	if partial.Websearch.BaseURL != "" {
		cfg.Websearch.BaseURL = partial.Websearch.BaseURL
	}
	if partial.Worktree.BaseDir != "" {
		cfg.Worktree.BaseDir = partial.Worktree.BaseDir
	}
	if partial.Worktree.AutoCreate {
		cfg.Worktree.AutoCreate = true
	}
	if partial.Worktree.Prefix != "" {
		cfg.Worktree.Prefix = partial.Worktree.Prefix
	}
	if len(partial.Watcher.Ignore) > 0 {
		cfg.Watcher.Ignore = append(cfg.Watcher.Ignore, partial.Watcher.Ignore...)
	}
	// Formatter: supports false (disable all), true (keep existing), or map[string]FormatterConfig.
	if fmtRaw, ok := raw["formatter"]; ok && len(fmtRaw) > 0 {
		var b bool
		if err := json.Unmarshal(fmtRaw, &b); err == nil {
			if !b {
				cfg.Formatter = make(map[string]FormatterConfig)
			}
		} else {
			var fm map[string]FormatterConfig
			if err := json.Unmarshal(fmtRaw, &fm); err == nil {
				for name, fc := range fm {
					cfg.Formatter[name] = fc
				}
			}
		}
	}
	// References: supports array of ReferenceConfig or map[string](string|ReferenceConfig).
	for _, refKey := range []string{"reference", "references"} {
		if refRaw, ok := raw[refKey]; ok && len(refRaw) > 0 {
			cfg.References = append(cfg.References, parseReferencesConfig(refRaw)...)
		}
	}
	// LSP: supports false or map[string]any without warning.
	if lspRaw, ok := raw["lsp"]; ok && len(lspRaw) > 0 {
		var b bool
		if err := json.Unmarshal(lspRaw, &b); err == nil {
			if !b {
				cfg.LSP = make(map[string]any)
			}
		} else {
			var lm map[string]any
			if err := json.Unmarshal(lspRaw, &lm); err == nil {
				for k, v := range lm {
					cfg.LSP[k] = v
				}
			}
		}
	}
	// Policies: high-precedence org/managed permission rules.
	if polRaw, ok := raw["policies"]; ok && len(polRaw) > 0 {
		var p any
		if err := json.Unmarshal(polRaw, &p); err == nil {
			cfg.Policies = p
			rules := parsePermissionConfig(p)
			cfg.PolicyRules = append(cfg.PolicyRules, rules...)
			cfg.PermissionRules = append(cfg.PermissionRules, rules...)
		}
	}
	// Support both v1 singular `permission` and v2 plural `permissions`.
	if permRaw, ok := raw["permission"]; ok && len(permRaw) > 0 {
		var p any
		if err := json.Unmarshal(permRaw, &p); err == nil {
			cfg.Permission = p
			cfg.PermissionRules = append(cfg.PermissionRules, parsePermissionConfig(p)...)
		}
	}
	if permsRaw, ok := raw["permissions"]; ok && len(permsRaw) > 0 {
		var p any
		if err := json.Unmarshal(permsRaw, &p); err == nil {
			cfg.Permissions = p
			cfg.PermissionRules = append(cfg.PermissionRules, parsePermissionConfig(p)...)
		}
	}
	return true
}

func mergeProviderEntry(base, over *ProviderEntry) *ProviderEntry {
	if base == nil {
		cp := *over
		if over.Options.Headers != nil {
			cp.Options.Headers = make(map[string]string, len(over.Options.Headers))
			for k, v := range over.Options.Headers {
				cp.Options.Headers[k] = v
			}
		}
		if over.Models != nil {
			cp.Models = make(map[string]ProviderModelEntry, len(over.Models))
			for k, v := range over.Models {
				cp.Models[k] = v
			}
		}
		return &cp
	}
	cp := *base
	if over.Name != "" {
		cp.Name = over.Name
	}
	if over.NPM != "" {
		cp.NPM = over.NPM
	}
	if over.API != "" {
		cp.API = over.API
	}
	if over.Options.BaseURL != "" {
		cp.Options.BaseURL = over.Options.BaseURL
	}
	if over.Options.APIKey != "" {
		cp.Options.APIKey = over.Options.APIKey
	}
	if len(over.Options.Headers) > 0 {
		if cp.Options.Headers == nil {
			cp.Options.Headers = make(map[string]string)
		}
		for k, v := range over.Options.Headers {
			cp.Options.Headers[k] = v
		}
	}
	if len(over.Models) > 0 {
		if cp.Models == nil {
			cp.Models = make(map[string]ProviderModelEntry)
		}
		for k, v := range over.Models {
			cp.Models[k] = v
		}
	}
	return &cp
}

// parseReferencesConfig decodes OpenCode v2.4.3 references from either an array
// of ReferenceConfig objects or a map[name](path/url | ReferenceConfig).
func parseReferencesConfig(raw json.RawMessage) []ReferenceConfig {
	var arr []ReferenceConfig
	if err := json.Unmarshal(raw, &arr); err == nil {
		var out []ReferenceConfig
		for _, r := range arr {
			if r.URL == "" && r.Repository != "" {
				r.URL = r.Repository
			}
			if r.Name != "" || r.Path != "" || r.URL != "" {
				out = append(out, r)
			}
		}
		return out
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []ReferenceConfig
	for _, name := range keys {
		val := obj[name]
		var s string
		if err := json.Unmarshal(val, &s); err == nil {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			rc := ReferenceConfig{Name: name}
			if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "git@") {
				rc.URL = s
			} else {
				rc.Path = s
			}
			out = append(out, rc)
			continue
		}
		var rc ReferenceConfig
		if err := json.Unmarshal(val, &rc); err == nil {
			if rc.Name == "" {
				rc.Name = name
			}
			if rc.URL == "" && rc.Repository != "" {
				rc.URL = rc.Repository
			}
			out = append(out, rc)
		}
	}
	return out
}

// SnapshotsEnabled reports whether pre-edit file snapshots are enabled (default true).
func (cfg *OpenCodeConfig) SnapshotsEnabled() bool {
	if cfg == nil || cfg.Snapshots == nil {
		return true
	}
	return *cfg.Snapshots
}

// ShouldIgnorePath reports whether relSlash or baseName matches any configured watcher.ignore pattern.
func (cfg *OpenCodeConfig) ShouldIgnorePath(relSlash, baseName string) bool {
	if cfg == nil || len(cfg.Watcher.Ignore) == 0 {
		return false
	}
	for _, pat := range cfg.Watcher.Ignore {
		p := strings.TrimSpace(filepath.ToSlash(pat))
		if p == "" {
			continue
		}
		if matchGlobPath(p, relSlash) || matchGlobPath(p, baseName) {
			return true
		}
	}
	return false
}

// ExperimentalBool returns true if cfg.Experimental[key] is boolean true.
func (cfg *OpenCodeConfig) ExperimentalBool(key string) bool {
	if cfg == nil || cfg.Experimental == nil {
		return false
	}
	v, ok := cfg.Experimental[key]
	if !ok {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

// ExperimentalInt returns an integer value from cfg.Experimental[key], or def if absent.
func (cfg *OpenCodeConfig) ExperimentalInt(key string, def int) int {
	if cfg == nil || cfg.Experimental == nil {
		return def
	}
	v, ok := cfg.Experimental[key]
	if !ok {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return def
	}
}

// projectAncestors returns directories from the git root (or cwd if no git root)
// down to cwd in top-down order so closer directories override parent ones.
func projectAncestors(cwd string) []string {
	var chain []string
	cur := filepath.Clean(cwd)
	for {
		chain = append(chain, cur)
		if info, err := os.Stat(filepath.Join(cur, ".git")); err == nil && info != nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	// Reverse to top-down order.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

func (cfg *OpenCodeConfig) discoverAgents(root string) {
	for _, sub := range []string{"agent", "agents", "mode", "modes"} {
		dir := filepath.Join(root, sub)
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return nil
			}
			name := strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel))
			fm, body := parseFrontmatter(string(data))
			// v2.4.3 supports optional `name` override in markdown agent frontmatter.
			if override := strings.TrimSpace(fm["name"]); override != "" {
				name = override
			}
			ac := AgentConfig{
				Name:        name,
				Description: fm["description"],
				Mode:        fm["mode"],
				Model:       fm["model"],
				Color:       fm["color"],
				Hidden:      strings.EqualFold(fm["hidden"], "true"),
				Prompt:      strings.TrimSpace(body),
				SourcePath:  path,
			}
			if ac.Mode == "" {
				ac.Mode = "all"
			}
			cfg.CustomAgents[name] = ac
			return nil
		})
	}
}

func (cfg *OpenCodeConfig) discoverCommands(root string) {
	for _, sub := range []string{"command", "commands"} {
		dir := filepath.Join(root, sub)
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return nil
			}
			name := strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel))
			fm, body := parseFrontmatter(string(data))
			cfg.CustomCommands[name] = CommandDef{
				Name:        name,
				Description: fm["description"],
				Agent:       fm["agent"],
				Model:       fm["model"],
				Subtask:     strings.EqualFold(fm["subtask"], "true"),
				Template:    strings.TrimSpace(body),
				SourcePath:  path,
			}
			return nil
		})
	}
}

func (cfg *OpenCodeConfig) discoverSkills(root string) {
	for _, sub := range []string{"skill", "skills"} {
		cfg.discoverSkillsFromDir(filepath.Join(root, sub))
	}
}

func (cfg *OpenCodeConfig) discoverSkillsFromDir(dir string) {
	if dir == "" {
		return
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		fm, body := parseFrontmatter(string(data))
		name := strings.TrimSpace(fm["name"])
		if name == "" {
			name = filepath.Base(filepath.Dir(path))
		}
		cfg.DiscoveredSkills[name] = SkillDef{
			Name:        name,
			Description: fm["description"],
			Content:     strings.TrimSpace(body),
			BaseDir:     filepath.Dir(path),
			SourcePath:  path,
		}
		return nil
	})
}

func (cfg *OpenCodeConfig) discoverInstructions(gDir string, ancestors []string, cwd string, disableProject bool) {
	seen := make(map[string]bool)
	addFile := func(path string) {
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if seen[abs] {
			return
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return
		}
		seen[abs] = true
		cfg.InstructionFiles = append(cfg.InstructionFiles, InstructionFile{
			Path:    abs,
			Content: strings.TrimSpace(string(data)),
		})
	}

	// Global AGENTS.md, fallback ~/.claude/CLAUDE.md.
	globalFound := false
	if gDir != "" {
		p := filepath.Join(gDir, "AGENTS.md")
		if _, err := os.Stat(p); err == nil {
			addFile(p)
			globalFound = true
		}
	}
	if !globalFound {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			addFile(filepath.Join(home, ".claude", "CLAUDE.md"))
		}
	}

	// Project upward instruction files (first matching filename per directory).
	if !disableProject {
		for _, dir := range ancestors {
			for _, name := range []string{"AGENTS.md", "CLAUDE.md", "CONTEXT.md"} {
				p := filepath.Join(dir, name)
				if _, err := os.Stat(p); err == nil {
					addFile(p)
					break
				}
			}
		}
	}

	// Config-specified instructions (paths or globs).
	for _, pat := range cfg.Instructions {
		expanded := expandHomePath(pat)
		if !filepath.IsAbs(expanded) && cwd != "" {
			expanded = filepath.Join(cwd, expanded)
		}
		matches, err := filepath.Glob(expanded)
		if err == nil && len(matches) > 0 {
			sort.Strings(matches)
			for _, m := range matches {
				addFile(m)
			}
		} else {
			addFile(expanded)
		}
	}
}

// parseFrontmatter parses simple YAML frontmatter delimited by --- lines.
func parseFrontmatter(content string) (map[string]string, string) {
	fm := make(map[string]string)
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return fm, content
	}
	rest := normalized[4:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return fm, content
	}
	header := rest[:idx]
	body := rest[idx+4:]
	if strings.HasPrefix(body, "\n") {
		body = body[1:]
	}
	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:colon])
		v := strings.TrimSpace(line[colon+1:])
		v = strings.Trim(v, `"'`)
		fm[k] = v
	}
	return fm, body
}

func expandHomePath(p string) string {
	if p == "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(home, p[2:])
	}
	if strings.HasPrefix(p, "$HOME/") || strings.HasPrefix(p, "$HOME\\") {
		return filepath.Join(home, p[6:])
	}
	return p
}
