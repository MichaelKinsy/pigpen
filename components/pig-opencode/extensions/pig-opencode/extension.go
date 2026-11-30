package pigopencode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

type runtimeState struct {
	mu               sync.RWMutex
	cwd              string
	cfg              *OpenCodeConfig
	agent            string
	theme            string
	todos            []TodoItem
	modifiedFiles    []string
	modifiedSet      map[string]bool
	seenInstructions map[string]bool
	subagentDepth    int
	subagentSessions map[string]*subagentSession
	customCmdsBound  bool
}

func newRuntimeState(cwd string) *runtimeState {
	cfg := LoadOpenCodeConfig(cwd)
	agent := cfg.DefaultAgent
	if agent == "" {
		agent = "build"
	}
	theme := cfg.Theme
	if theme == "" {
		theme = "opencode"
	}
	seen := make(map[string]bool)
	for _, inst := range cfg.InstructionFiles {
		seen[inst.Path] = true
	}
	return &runtimeState{
		cwd:              cwd,
		cfg:              cfg,
		agent:            agent,
		theme:            theme,
		modifiedSet:      make(map[string]bool),
		seenInstructions: seen,
		subagentSessions: make(map[string]*subagentSession),
	}
}

// Extension returns the fused pig-opencode PiG extension.
func Extension() *sdk.Extension {
	ext := sdk.New("pig-opencode")
	state := newRuntimeState("")

	state.registerTools(ext)
	state.registerCommands(ext)

	ext.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		cwd := ctx.Cwd()
		state.reloadForCwd(cwd)
		state.mu.Lock()
		if !state.customCmdsBound {
			state.customCmdsBound = true
			cfg := state.cfg
			state.mu.Unlock()
			state.registerCustomCommands(ext, cfg)
		} else {
			state.mu.Unlock()
		}
		state.publishStatus(ctx)
		return nil, nil
	})

	ext.OnEvent(sdk.EventBeforeAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		cwd := state.effectiveCwd(ctx)
		cfg := state.getConfig()
		agent := state.getAgent()
		model := ctx.ModelQualified()
		if model == "" {
			model = ctx.Model()
		}
		prompt := BuildSystemPrompt(cwd, model, agent, cfg)
		return map[string]any{
			"systemPrompt": prompt,
		}, nil
	})

	return ext
}

func (s *runtimeState) reloadForCwd(cwd string) {
	cfg := LoadOpenCodeConfig(cwd)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cwd = cwd
	s.cfg = cfg
	if cfg.DefaultAgent != "" {
		s.agent = cfg.DefaultAgent
	}
	if cfg.Theme != "" {
		s.theme = cfg.Theme
	}
	s.seenInstructions = make(map[string]bool)
	for _, inst := range cfg.InstructionFiles {
		s.seenInstructions[inst.Path] = true
	}
}

func (s *runtimeState) effectiveCwd(ctx sdk.Context) string {
	s.mu.RLock()
	cwd := s.cwd
	s.mu.RUnlock()
	if cwd != "" {
		return cwd
	}
	// Safely try ctx.Cwd() if connected to a host.
	defer func() { _ = recover() }()
	if c := ctx.Cwd(); c != "" {
		return c
	}
	if d, err := os.Getwd(); err == nil {
		return d
	}
	return ""
}

func (s *runtimeState) getConfig() *OpenCodeConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cfg == nil {
		return &OpenCodeConfig{}
	}
	return s.cfg
}

func (s *runtimeState) getAgent() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.agent == "" {
		return "build"
	}
	return s.agent
}

func (s *runtimeState) setAgent(ctx sdk.Context, agent string) {
	s.mu.Lock()
	s.agent = agent
	s.mu.Unlock()
	s.safeSetStatus(ctx, "opencode:agent", agent)
}

func (s *runtimeState) getTheme() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.theme == "" {
		return "opencode"
	}
	return s.theme
}

func (s *runtimeState) setTheme(ctx sdk.Context, theme string) {
	s.mu.Lock()
	s.theme = theme
	s.mu.Unlock()
	s.safeSetStatus(ctx, "opencode:theme", theme)
}

func (s *runtimeState) getTodos() []TodoItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]TodoItem, len(s.todos))
	copy(out, s.todos)
	return out
}

func (s *runtimeState) setTodos(ctx sdk.Context, todos []TodoItem) {
	s.mu.Lock()
	s.todos = append([]TodoItem(nil), todos...)
	s.mu.Unlock()
	if data, err := json.Marshal(todos); err == nil {
		s.safeSetStatus(ctx, "opencode:todos", string(data))
	}
}

func (s *runtimeState) recordModifiedFile(ctx sdk.Context, absPath string) {
	s.mu.Lock()
	if !s.modifiedSet[absPath] {
		s.modifiedSet[absPath] = true
		s.modifiedFiles = append(s.modifiedFiles, absPath)
	}
	files := append([]string(nil), s.modifiedFiles...)
	s.mu.Unlock()
	if data, err := json.Marshal(files); err == nil {
		s.safeSetStatus(ctx, "opencode:modified", string(data))
	}
}

func (s *runtimeState) getModifiedFiles() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.modifiedFiles))
	copy(out, s.modifiedFiles)
	return out
}

func (s *runtimeState) publishStatus(ctx sdk.Context) {
	s.safeSetStatus(ctx, "opencode:agent", s.getAgent())
	s.safeSetStatus(ctx, "opencode:theme", s.getTheme())
	if data, err := json.Marshal(s.getTodos()); err == nil {
		s.safeSetStatus(ctx, "opencode:todos", string(data))
	}
	if data, err := json.Marshal(s.getModifiedFiles()); err == nil {
		s.safeSetStatus(ctx, "opencode:modified", string(data))
	}
	cfg := s.getConfig()
	mcpNames := make([]string, 0, len(cfg.MCP))
	for k := range cfg.MCP {
		mcpNames = append(mcpNames, k)
	}
	sort.Strings(mcpNames)
	if data, err := json.Marshal(mcpNames); err == nil {
		s.safeSetStatus(ctx, "opencode:mcp", string(data))
	}
}

func (s *runtimeState) safeSetStatus(ctx sdk.Context, key, val string) {
	defer func() { _ = recover() }()
	ctx.SetStatus(key, val)
}

func (s *runtimeState) checkPermission(ctx sdk.Context, permission, pattern string) error {
	agent := s.getAgent()
	cfg := s.getConfig()
	engine := NewPermissionEngine(agent, cfg)
	return engine.Check(ctx, permission, pattern, agent)
}

func (s *runtimeState) maxOutputBytes() int {
	cfg := s.getConfig()
	if cfg.ToolOutput.MaxBytes > 0 {
		return cfg.ToolOutput.MaxBytes
	}
	return defaultMaxOutputByte
}

func (s *runtimeState) maxOutputLines() int {
	cfg := s.getConfig()
	if cfg.ToolOutput.MaxLines > 0 {
		return cfg.ToolOutput.MaxLines
	}
	return defaultReadLimit
}

func (s *runtimeState) primaryAgentNames() []string {
	names := []string{"build", "plan"}
	seen := map[string]bool{"build": true, "plan": true}
	cfg := s.getConfig()
	var custom []string
	for name, ac := range cfg.CustomAgents {
		if seen[name] || ac.Hidden {
			continue
		}
		if ac.Mode == "" || ac.Mode == "primary" || ac.Mode == "all" {
			custom = append(custom, name)
		}
	}
	sort.Strings(custom)
	return append(names, custom...)
}

func (s *runtimeState) isKnownAgent(name string) bool {
	if _, ok := BuiltinAgents()[name]; ok {
		return true
	}
	_, ok := s.getConfig().CustomAgents[name]
	return ok
}

// discoverUpwardAgentsMD walks from filepath.Dir(filePath) up to cwd looking for
// any AGENTS.md not yet seen in this session, and returns a <system-reminder> block.
func (s *runtimeState) discoverUpwardAgentsMD(filePath, cwd string) string {
	dir := filepath.Dir(filePath)
	cleanCwd := filepath.Clean(cwd)
	var found []InstructionFile

	for {
		candidate := filepath.Join(dir, "AGENTS.md")
		abs, err := filepath.Abs(candidate)
		if err != nil {
			abs = candidate
		}
		s.mu.RLock()
		alreadySeen := s.seenInstructions[abs]
		s.mu.RUnlock()

		if !alreadySeen {
			if data, err := os.ReadFile(abs); err == nil {
				content := strings.TrimSpace(string(data))
				s.mu.Lock()
				s.seenInstructions[abs] = true
				s.mu.Unlock()
				if content != "" {
					found = append(found, InstructionFile{Path: abs, Content: content})
				}
			}
		}

		if cleanCwd != "" && filepath.Clean(dir) == cleanCwd {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	if len(found) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<system-reminder>\n")
	for _, f := range found {
		fmt.Fprintf(&b, "Instructions from: %s\n%s\n", f.Path, f.Content)
	}
	b.WriteString("</system-reminder>")
	return b.String()
}
