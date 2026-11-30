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
	Name        string         `json:"name,omitempty"`
	Description string         `json:"description,omitempty"`
	Mode        string         `json:"mode,omitempty"` // "primary", "subagent", "all"
	Model       string         `json:"model,omitempty"`
	Prompt      string         `json:"prompt,omitempty"`
	Permission  map[string]any `json:"permission,omitempty"`
	Color       string         `json:"color,omitempty"`
	Hidden      bool           `json:"hidden,omitempty"`
	Steps       int            `json:"steps,omitempty"`
	Temperature *float64       `json:"temperature,omitempty"`
	TopP        *float64       `json:"top_p,omitempty"`
	SourcePath  string         `json:"-"`
}

// CommandDef holds a discovered custom slash command from .opencode/commands/*.md.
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

// OpenCodeConfig is the merged read-only OpenCode configuration.
type OpenCodeConfig struct {
	Model        string                     `json:"model,omitempty"`
	SmallModel   string                     `json:"small_model,omitempty"`
	Theme        string                     `json:"theme,omitempty"`
	DefaultAgent string                     `json:"default_agent,omitempty"`
	Instructions []string                   `json:"instructions,omitempty"`
	Permission   any                        `json:"permission,omitempty"` // string or map[string]any
	Agent        map[string]*AgentConfig    `json:"agent,omitempty"`
	MCP          map[string]MCPServerConfig `json:"mcp,omitempty"`
	ToolOutput   ToolOutputConfig           `json:"tool_output,omitempty"`
	Skills       SkillsConfig               `json:"skills,omitempty"`

	// Runtime discovery metadata (never written back to disk).
	LoadedFiles      []string               `json:"-"`
	Warnings         []string               `json:"-"`
	PermissionRules  []PermissionRule       `json:"-"`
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
		MCP:              make(map[string]MCPServerConfig),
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

	// 1. Global config files in precedence order.
	gDir := globalConfigDir()
	if gDir != "" {
		for _, name := range []string{"config.json", "opencode.json", "opencode.jsonc"} {
			cfg.mergeConfigFile(filepath.Join(gDir, name))
		}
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

	// Merge agent overrides from opencode.json into CustomAgents as well.
	for name, ac := range cfg.Agent {
		if ac == nil {
			continue
		}
		existing := cfg.CustomAgents[name]
		if existing.Name == "" {
			existing.Name = name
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
		cfg.CustomAgents[name] = existing
	}

	cfg.discoverInstructions(gDir, ancestors, cwd, disableProject)
	return cfg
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
		if v == nil {
			continue
		}
		cfg.Agent[k] = v
	}
	if permRaw, ok := raw["permission"]; ok && len(permRaw) > 0 {
		var p any
		if err := json.Unmarshal(permRaw, &p); err == nil {
			cfg.Permission = p
			cfg.PermissionRules = append(cfg.PermissionRules, parsePermissionConfig(p)...)
		}
	}
	return true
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
	for _, sub := range []string{"agent", "agents"} {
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
