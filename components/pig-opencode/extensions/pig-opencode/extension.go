package pigopencode

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// fileSnapshot captures a file's pre-edit state for /undo and /redo.
type fileSnapshot struct {
	Path    string
	Existed bool
	Content []byte
	Mode    os.FileMode
}

// undoFrame captures all file edits and conversation tree anchors for one turn.
type undoFrame struct {
	// Files maps absPath -> pre-turn snapshot (for undo) or pre-undo snapshot (for redo).
	Files map[string]fileSnapshot
	// LeafID is the leaf entry ID at the end of this turn (used to restore on /redo).
	LeafID string
}

type runtimeState struct {
	mu               sync.RWMutex
	cwd              string
	cfg              *OpenCodeConfig
	agent            string
	leftPlanMode     bool
	theme            string
	todos            []TodoItem
	modifiedFiles    []string
	modifiedSet      map[string]bool
	readFiles        map[string]bool
	seenInstructions map[string]bool
	subagentDepth    int
	subagentSessions map[string]*subagentSession
	registeredMCPs   []string
	customCmdsBound  bool

	// Turn-level undo/redo state.
	currentTurnFiles map[string]fileSnapshot
	undoStack        []undoFrame
	redoStack        []undoFrame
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
		readFiles:        make(map[string]bool),
		seenInstructions: seen,
		subagentSessions: make(map[string]*subagentSession),
		currentTurnFiles: make(map[string]fileSnapshot),
	}
}

// Extension returns the fused pig-opencode PiG extension.
func Extension() *sdk.Extension {
	ext := sdk.New("pig-opencode")
	state := newRuntimeState("")

	state.registerTools(ext)
	state.registerV2Tools(ext)
	state.registerCommands(ext)
	state.registerShortcuts(ext)

	ext.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		cwd := ctx.Cwd()
		state.reloadForCwd(cwd)
		cfg := state.getConfig()

		state.mu.Lock()
		bindCustom := !state.customCmdsBound
		state.customCmdsBound = true
		state.mu.Unlock()
		if bindCustom {
			state.registerCustomCommands(ext, cfg)
		}

		state.registerConfiguredMCPServers(ctx, cfg)
		state.registerConfiguredProviders(ctx, cfg)
		state.syncActiveTools(ctx, "")
		if ctx.HasUI() {
			_ = ctx.RegisterSprite(OpenCodeSpriteDefinition())
			_ = ctx.SetLogin(OpenCodeLoginDefinition())
		}
		state.publishStatus(ctx)
		return nil, nil
	})

	ext.OnEvent(sdk.EventModelSelect, func(ctx sdk.Context, data map[string]any) (any, error) {
		modelID := ""
		if m, ok := data["model"].(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				modelID = id
			}
		}
		state.syncActiveTools(ctx, modelID)
		return nil, nil
	})

	ext.OnEvent(sdk.EventBeforeAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		cwd := state.effectiveCwd(ctx)
		cfg := state.getConfig()
		state.mu.Lock()
		agent := state.agent
		if agent == "" {
			agent = "build"
		}
		leftPlan := state.leftPlanMode
		state.leftPlanMode = false
		// Start fresh snapshot tracking for this turn.
		if len(state.currentTurnFiles) > 0 {
			state.undoStack = append(state.undoStack, undoFrame{Files: state.currentTurnFiles})
			state.currentTurnFiles = make(map[string]fileSnapshot)
		}
		state.mu.Unlock()

		providerID := safeModelProvider(ctx)
		modelID := safeModelID(ctx)
		if modelID == "" {
			modelID = safeModelQualified(ctx)
		}
		state.syncActiveTools(ctx, modelID)
		prompt := BuildSystemPromptWithModel(cwd, providerID, modelID, agent, leftPlan, cfg)
		return map[string]any{
			"systemPrompt": prompt,
		}, nil
	})

	ext.OnEvent(sdk.EventAgentEnd, func(ctx sdk.Context, _ map[string]any) (any, error) {
		state.commitCurrentTurnSnapshots(ctx)
		return nil, nil
	})

	ext.OnEvent(sdk.EventInput, func(ctx sdk.Context, data map[string]any) (any, error) {
		text, _ := data["text"].(string)
		trimmed := strings.TrimSpace(text)
		if !strings.HasPrefix(trimmed, "!") || strings.HasPrefix(trimmed, "!!") {
			return nil, nil
		}
		cmdline := strings.TrimSpace(trimmed[1:])
		if cmdline == "" {
			return nil, nil
		}
		cwd := state.effectiveCwd(ctx)
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/C", cmdline)
		} else {
			cmd = exec.Command("sh", "-c", cmdline)
		}
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		output := strings.TrimRight(string(out), "\n")
		if err != nil {
			if output != "" {
				output += "\n"
			}
			output += fmt.Sprintf("(exit error: %v)", err)
		}
		if output == "" {
			output = "(no output)"
		}
		msg := fmt.Sprintf("$ %s\n%s", cmdline, output)
		if sendErr := ctx.SendMessage("opencode-shell", msg, true, sdk.SendMessageOptions{}); sendErr != nil {
			ctx.Notify(msg, "info")
		}
		return map[string]any{"action": "handled"}, nil
	})

	return ext
}

// usesPatchModel reports whether modelID belongs to the GPT-5+ family that uses
// `patch` instead of `edit` + `write` (matching OpenCode v2.4.3).
func usesPatchModel(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if lower == "" {
		return false
	}
	if slash := strings.LastIndexByte(lower, '/'); slash >= 0 {
		lower = lower[slash+1:]
	}
	return strings.Contains(lower, "gpt-") && !strings.Contains(lower, "oss") && !strings.Contains(lower, "gpt-4")
}

// activeToolListForModel returns the exact OpenCode v2.4.3 active wire tool list
// for the given model and configuration.
func activeToolListForModel(modelID string, cfg *OpenCodeConfig) []string {
	var tools []string
	if usesPatchModel(modelID) {
		tools = []string{
			"glob",
			"grep",
			"patch",
			"question",
			"read",
			"shell",
			"skill",
			"subagent",
			"webfetch",
			"websearch",
			"execute",
		}
	} else {
		tools = []string{
			"edit",
			"glob",
			"grep",
			"question",
			"read",
			"shell",
			"skill",
			"subagent",
			"webfetch",
			"websearch",
			"write",
			"execute",
		}
	}
	if isTodoFeatureEnabled(cfg) {
		tools = append(tools, "todowrite")
	}
	return tools
}

func isTodoFeatureEnabled(cfg *OpenCodeConfig) bool {
	if cfg != nil && cfg.ExperimentalBool("todo") {
		return true
	}
	flags := strings.TrimSpace(os.Getenv("OPENCODE_FLAGS"))
	if flags == "" {
		return false
	}
	for _, tok := range strings.FieldsFunc(flags, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == ';'
	}) {
		if strings.EqualFold(strings.TrimSpace(tok), "todo") {
			return true
		}
	}
	return false
}

func (s *runtimeState) syncActiveTools(ctx sdk.Context, modelID string) {
	if modelID == "" {
		modelID = safeModelID(ctx)
	}
	active := activeToolListForModel(modelID, s.getConfig())
	defer func() { _ = recover() }()
	ctx.SetActiveTools(active)
}

func safeModelQualified(ctx sdk.Context) string {
	defer func() { _ = recover() }()
	return ctx.ModelQualified()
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
	prev := s.agent
	s.agent = agent
	if prev == "plan" && agent != "plan" {
		s.leftPlanMode = true
	} else if agent == "plan" {
		s.leftPlanMode = false
	}
	s.mu.Unlock()
	s.safeSetStatus(ctx, "opencode:agent", agent)
}

func (s *runtimeState) cycleAgent(ctx sdk.Context) string {
	primaries := s.primaryAgentNames()
	if len(primaries) == 0 {
		return s.getAgent()
	}
	cur := s.getAgent()
	nextIdx := 0
	for i, name := range primaries {
		if name == cur {
			nextIdx = (i + 1) % len(primaries)
			break
		}
	}
	next := primaries[nextIdx]
	s.setAgent(ctx, next)
	return next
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
	s.safeSetStatus(ctx, "opencode:todos", formatTodosStatus(todos))
}

func (s *runtimeState) snapshotBeforeEdit(absPath string) {
	if absPath == "" {
		return
	}
	clean := filepath.Clean(absPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.currentTurnFiles == nil {
		s.currentTurnFiles = make(map[string]fileSnapshot)
	}
	// Keep the earliest pre-turn snapshot for this file within the current turn.
	if _, already := s.currentTurnFiles[clean]; already {
		return
	}
	info, err := os.Stat(clean)
	if err != nil {
		s.currentTurnFiles[clean] = fileSnapshot{
			Path:    clean,
			Existed: false,
			Mode:    0o644,
		}
		return
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return
	}
	s.currentTurnFiles[clean] = fileSnapshot{
		Path:    clean,
		Existed: true,
		Content: data,
		Mode:    info.Mode().Perm(),
	}
}

func (s *runtimeState) commitCurrentTurnSnapshots(ctx sdk.Context) {
	leafID := ""
	if branch, err := safeGetBranch(ctx); err == nil && len(branch) > 0 {
		leafID = branch[len(branch)-1].ID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.currentTurnFiles) == 0 {
		return
	}
	s.undoStack = append(s.undoStack, undoFrame{
		Files:  s.currentTurnFiles,
		LeafID: leafID,
	})
	s.currentTurnFiles = make(map[string]fileSnapshot)
	s.redoStack = nil
}

func (s *runtimeState) resetSessionState(ctx sdk.Context) {
	s.mu.Lock()
	s.todos = nil
	s.modifiedFiles = nil
	s.modifiedSet = make(map[string]bool)
	s.readFiles = make(map[string]bool)
	s.currentTurnFiles = make(map[string]fileSnapshot)
	s.undoStack = nil
	s.redoStack = nil
	s.leftPlanMode = false
	s.mu.Unlock()
	s.publishStatus(ctx)
}

func (s *runtimeState) recordModifiedFile(ctx sdk.Context, absPath string) {
	s.mu.Lock()
	if !s.modifiedSet[absPath] {
		s.modifiedSet[absPath] = true
		s.modifiedFiles = append(s.modifiedFiles, absPath)
	}
	files := append([]string(nil), s.modifiedFiles...)
	cwd := s.cwd
	s.mu.Unlock()
	s.safeSetStatus(ctx, "opencode:modified", formatModifiedStatus(cwd, files))
}

func (s *runtimeState) getModifiedFiles() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.modifiedFiles))
	copy(out, s.modifiedFiles)
	return out
}

func (s *runtimeState) hasBeenRead(absPath string) bool {
	clean := filepath.Clean(absPath)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readFiles[clean]
}

func (s *runtimeState) markRead(absPath string) {
	clean := filepath.Clean(absPath)
	s.mu.Lock()
	if s.readFiles == nil {
		s.readFiles = make(map[string]bool)
	}
	s.readFiles[clean] = true
	s.mu.Unlock()
}

func (s *runtimeState) publishStatus(ctx sdk.Context) {
	s.safeSetStatus(ctx, "opencode:agent", s.getAgent())
	s.safeSetStatus(ctx, "opencode:theme", s.getTheme())
	s.safeSetStatus(ctx, "opencode:todos", formatTodosStatus(s.getTodos()))
	s.safeSetStatus(ctx, "opencode:modified", formatModifiedStatus(s.effectiveCwd(ctx), s.getModifiedFiles()))
	s.mu.RLock()
	regMCP := append([]string(nil), s.registeredMCPs...)
	s.mu.RUnlock()
	s.safeSetStatus(ctx, "opencode:mcp", formatMCPStatus(s.getConfig(), regMCP))
	if lvl, err := safeGetThinkingLevel(ctx); err == nil && lvl != "" {
		s.safeSetStatus(ctx, "opencode:thinking", lvl)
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

// collectUpwardInstructions walks from filepath.Dir(filePath) up to cwd looking for
// any unseen AGENTS.md or CLAUDE.md and returns a <system-reminder> block.
func (s *runtimeState) collectUpwardInstructions(filePath string) string {
	s.mu.RLock()
	cwd := s.cwd
	s.mu.RUnlock()
	return s.discoverUpwardAgentsMD(filePath, cwd)
}

// discoverUpwardAgentsMD walks from filepath.Dir(filePath) up to cwd looking for
// any AGENTS.md (preferred over CLAUDE.md per directory) not yet seen in this session,
// and returns a <system-reminder> block.
func (s *runtimeState) discoverUpwardAgentsMD(filePath, cwd string) string {
	dir := filepath.Dir(filePath)
	cleanCwd := filepath.Clean(cwd)
	var found []InstructionFile

	for {
		for _, fname := range []string{"AGENTS.md", "CLAUDE.md"} {
			candidate := filepath.Join(dir, fname)
			abs, err := filepath.Abs(candidate)
			if err != nil {
				abs = candidate
			}
			if _, statErr := os.Stat(abs); statErr != nil {
				continue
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
			// AGENTS.md preferred over CLAUDE.md per directory.
			break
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
