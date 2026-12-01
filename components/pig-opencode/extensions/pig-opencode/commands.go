package pigopencode

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// OpenCodeThemes lists all 47 upstream OpenCode v2.4.3 themes (plus "opencode" alias for oc-2).
var OpenCodeThemes = []string{
	"opencode",
	"oc-2",
	"alabaster",
	"amoled",
	"aura",
	"ayu",
	"carbonfox",
	"catppuccin",
	"catppuccin-frappe",
	"catppuccin-macchiato",
	"cobalt2",
	"cursor",
	"cyberdream",
	"dracula",
	"dune",
	"eink",
	"espresso",
	"everforest",
	"flexoki",
	"github",
	"gruvbox",
	"kanagawa",
	"lucent-orng",
	"material",
	"matrix",
	"mercury",
	"modus",
	"monokai",
	"nightowl",
	"nord",
	"one-dark",
	"onedarkpro",
	"orng",
	"osaka-jade",
	"oxocarbon",
	"palenight",
	"poimandres",
	"rosepine",
	"sakura",
	"shadesofpurple",
	"solarized",
	"synthwave84",
	"tokyonight",
	"vercel",
	"vesper",
	"vscode",
	"witchhazel",
	"zenburn",
}

var thinkingLevels = []string{"off", "minimal", "low", "medium", "high"}

func (s *runtimeState) registerShortcuts(ext *sdk.Extension) {
	ext.Shortcut("shift+tab", "Cycle OpenCode primary agent (Build/Plan)", func(ctx sdk.Context) error {
		next := s.cycleAgent(ctx)
		ctx.Notify(fmt.Sprintf("Switched agent to %s", next), "info")
		return nil
	})

	ext.Shortcut("ctrl+t", "Cycle thinking/reasoning variant", func(ctx sdk.Context) error {
		return s.cmdThinking(ctx, "")
	})

	ext.Shortcut("ctrl+p", "Open OpenCode command palette", func(ctx sdk.Context) error {
		return s.openCommandPalette(ctx)
	})

	ext.Shortcut("f2", "Cycle recent OpenCode models", func(ctx sdk.Context) error {
		return s.cmdModels(ctx, "--recent")
	})
}

func (s *runtimeState) openCommandPalette(ctx sdk.Context) error {
	if !ctx.HasUI() {
		return s.cmdHelp(ctx)
	}
	items := []string{
		"Switch agent (/agents)",
		"Switch theme (/themes)",
		"Switch model (/models)",
		"Show status (/status)",
		"Show diff (/diff)",
		"Undo turn (/undo)",
		"Redo turn (/redo)",
		"Copy last response (/copy)",
		"Export transcript (/export)",
		"New session (/new)",
		"Compact session (/compact)",
		"Switch session (/sessions)",
		"Cycle thinking (/thinking)",
		"List MCPs (/mcps)",
		"List skills (/skills)",
	}
	choice, ok, err := ctx.Select("Commands", items)
	if err != nil || !ok {
		return err
	}
	sel, _ := choice.(string)
	switch sel {
	case "Switch agent (/agents)":
		return s.cmdAgents(ctx, "")
	case "Switch theme (/themes)":
		return s.cmdThemes(ctx, "")
	case "Switch model (/models)":
		return s.cmdModels(ctx, "")
	case "Show status (/status)":
		return s.cmdStatus(ctx)
	case "Show diff (/diff)":
		return s.cmdDiff(ctx)
	case "Undo turn (/undo)":
		return s.cmdUndo(ctx)
	case "Redo turn (/redo)":
		return s.cmdRedo(ctx)
	case "Copy last response (/copy)":
		return s.cmdCopy(ctx)
	case "Export transcript (/export)":
		return s.cmdExport(ctx, "")
	case "New session (/new)":
		return s.cmdNew(ctx)
	case "Compact session (/compact)":
		return s.cmdCompact(ctx)
	case "Switch session (/sessions)":
		return s.cmdSessions(ctx)
	case "Cycle thinking (/thinking)":
		return s.cmdThinking(ctx, "")
	case "List MCPs (/mcps)":
		return s.cmdMCPs(ctx)
	case "List skills (/skills)":
		return s.cmdSkills(ctx)
	}
	return nil
}

func (s *runtimeState) registerCommands(ext *sdk.Extension) {
	ext.Command("agents", "Switch active OpenCode agent (build, plan, or custom primary agent)", s.cmdAgents)
	ext.Command("agent", "Switch active OpenCode agent (alias for /agents)", s.cmdAgents)

	ext.Command("build", "Switch to build mode (default agent)", func(ctx sdk.Context, _ string) error {
		s.setAgent(ctx, "build")
		ctx.Notify("Switched to build mode", "info")
		return nil
	})

	ext.Command("plan", "Switch to plan mode (read-only)", func(ctx sdk.Context, _ string) error {
		s.setAgent(ctx, "plan")
		ctx.Notify("Switched to plan mode (read-only)", "info")
		return nil
	})

	ext.Command("themes", "Switch OpenCode theme (47 built-in themes)", s.cmdThemes)
	ext.Command("models", "List or switch available models", s.cmdModels)
	ext.Command("mcps", "List configured and registered MCP servers", func(ctx sdk.Context, _ string) error {
		return s.cmdMCPs(ctx)
	})
	ext.Command("status", "Show OpenCode status (agent, model, config, skills, MCP, modified files)", func(ctx sdk.Context, _ string) error {
		return s.cmdStatus(ctx)
	})
	ext.Command("sessions", "List or switch OpenCode sessions", func(ctx sdk.Context, _ string) error {
		return s.cmdSessions(ctx)
	})
	ext.Command("new", "Start a new OpenCode session", func(ctx sdk.Context, _ string) error {
		return s.cmdNew(ctx)
	})
	ext.Command("compact", "Compact the current session context", func(ctx sdk.Context, _ string) error {
		return s.cmdCompact(ctx)
	})
	ext.Command("find", "Search conversation messages in the current session", s.cmdFind)
	ext.Command("thinking", "Show, cycle, or set thinking/reasoning level", s.cmdThinking)
	ext.Command("variants", "Show, cycle, or set reasoning variant (alias for /thinking)", s.cmdThinking)
	ext.Command("undo", "Revert the last turn's file edits and conversation branch", func(ctx sdk.Context, _ string) error {
		return s.cmdUndo(ctx)
	})
	ext.Command("redo", "Restore the last undone turn's file edits and conversation branch", func(ctx sdk.Context, _ string) error {
		return s.cmdRedo(ctx)
	})
	ext.Command("copy", "Copy the last assistant response to the clipboard", func(ctx sdk.Context, _ string) error {
		return s.cmdCopy(ctx)
	})
	ext.Command("export", "Export the current session transcript to Markdown", s.cmdExport)
	ext.Command("diff", "Show git diff of modified files", func(ctx sdk.Context, _ string) error {
		return s.cmdDiff(ctx)
	})
	ext.Command("skills", "List discovered OpenCode skills", func(ctx sdk.Context, _ string) error {
		return s.cmdSkills(ctx)
	})

	ext.Command("init", "Generate an AGENTS.md file for this repository", func(ctx sdk.Context, _ string) error {
		prompt := strings.Join([]string{
			"Analyze this repository thoroughly and create a concise, accurate AGENTS.md at the workspace root.",
			"Include:",
			"1. Project layout and key directories/entry points.",
			"2. Build, lint, typecheck, and test commands (including running a single test).",
			"3. Code style, naming, error-handling, and architectural conventions observed in the codebase.",
			"4. Any important invariants or gotchas for coding agents.",
			"Inspect existing files (package.json, go.mod, Cargo.toml, Makefile, existing AGENTS.md/CLAUDE.md) before writing.",
		}, "\n")
		return ctx.SendUserMessage(prompt, "")
	})

	ext.Command("review", "Review recent changes in the repository", func(ctx sdk.Context, args string) error {
		target := strings.TrimSpace(args)
		prompt := "Review the current uncommitted git diff (`git status` and `git diff`) for correctness bugs, regressions, edge cases, security issues, and maintainability. Cite exact `file_path:line_number` references for each finding."
		if target != "" {
			prompt = fmt.Sprintf("Review %s for correctness bugs, regressions, edge cases, security issues, and maintainability. Cite exact `file_path:line_number` references for each finding.", target)
		}
		return ctx.SendUserMessage(prompt, "")
	})

	ext.Command("details", "Toggle tool output details expansion", func(ctx sdk.Context, _ string) error {
		expanded, err := ctx.GetToolsExpanded()
		if err != nil {
			ctx.Notify(fmt.Sprintf("Failed to toggle details: %v", err), "warning")
			return nil
		}
		ctx.SetToolsExpanded(!expanded)
		if !expanded {
			ctx.Notify("Tool details expanded", "info")
		} else {
			ctx.Notify("Tool details collapsed", "info")
		}
		return nil
	})

	ext.Command("help", "Show OpenCode slash commands", func(ctx sdk.Context, _ string) error {
		return s.cmdHelp(ctx)
	})

	exitFn := func(ctx sdk.Context, _ string) error {
		ctx.Shutdown()
		return nil
	}
	ext.Command("exit", "Exit OpenCode", exitFn)
	ext.Command("q", "Exit OpenCode", exitFn)
}

func (s *runtimeState) cmdAgents(ctx sdk.Context, args string) error {
	target := strings.TrimSpace(args)
	primary := s.primaryAgentNames()
	if target == "" {
		if ctx.HasUI() {
			choice, ok, err := ctx.Select("Select OpenCode agent", primary)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			if str, ok := choice.(string); ok {
				target = str
			}
		} else {
			ctx.Notify(fmt.Sprintf("Active agent: %s (available: %s)", s.getAgent(), strings.Join(primary, ", ")), "info")
			return nil
		}
	}
	if target == "" {
		return nil
	}
	if !s.isKnownAgent(target) {
		ctx.Notify(fmt.Sprintf("Unknown agent %q. Available: %s", target, strings.Join(primary, ", ")), "warning")
		return nil
	}
	s.setAgent(ctx, target)
	ctx.Notify(fmt.Sprintf("Switched agent to %s", target), "info")
	return nil
}

func (s *runtimeState) cmdThemes(ctx sdk.Context, args string) error {
	target := strings.TrimSpace(args)
	if target == "" {
		if ctx.HasUI() {
			choice, ok, err := ctx.Select("Select OpenCode theme", OpenCodeThemes)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			if str, ok := choice.(string); ok {
				target = str
			}
		} else {
			ctx.Notify(fmt.Sprintf("Active theme: %s (%d available: %s)", s.getTheme(), len(OpenCodeThemes), strings.Join(OpenCodeThemes, ", ")), "info")
			return nil
		}
	}
	if target == "" {
		return nil
	}
	s.setTheme(ctx, target)
	ctx.Notify(fmt.Sprintf("Switched theme to %s", target), "info")
	return nil
}

func (s *runtimeState) cmdModels(ctx sdk.Context, args string) error {
	target := strings.TrimSpace(args)
	if target == "--recent" || target == "-r" {
		recent := s.getRecentModels()
		if len(recent) < 2 {
			if len(recent) == 1 {
				safeNotify(ctx, fmt.Sprintf("Only one recent model recorded (%s).", recent[0]), "info")
			} else {
				safeNotify(ctx, "No recent models recorded yet. Switch models with /models first.", "info")
			}
			return nil
		}
		prev := recent[1]
		if _, setErr := safeSetModelNamed(ctx, prev); setErr != nil {
			safeNotify(ctx, fmt.Sprintf("Failed to switch to previous model %s: %v", prev, setErr), "warning")
			return nil
		}
		s.recordRecentModel(prev)
		s.syncActiveTools(ctx, prev)
		safeNotify(ctx, fmt.Sprintf("Switched to recent model %s", prev), "info")
		return nil
	}
	avail, err := ctx.ModelRegistry().GetAvailable()
	if err != nil {
		ctx.Notify(fmt.Sprintf("Failed to list models: %v", err), "warning")
		return nil
	}
	if len(avail) == 0 {
		ctx.Notify("No available models configured.", "info")
		return nil
	}

	byLabel := make(map[string]map[string]any, len(avail))
	labels := make([]string, 0, len(avail))
	for _, m := range avail {
		prov, _ := m["provider"].(string)
		id, _ := m["id"].(string)
		label := id
		if prov != "" && id != "" {
			label = prov + "/" + id
		}
		if label == "" {
			continue
		}
		if _, dup := byLabel[label]; !dup {
			byLabel[label] = m
			labels = append(labels, label)
		}
	}
	sort.Strings(labels)

	if target == "" {
		if ctx.HasUI() {
			choice, ok, selErr := ctx.Select("Select model", labels)
			if selErr != nil {
				return selErr
			}
			if !ok {
				return nil
			}
			target, _ = choice.(string)
		} else {
			ctx.Notify(fmt.Sprintf("Current model: %s\nAvailable (%d):\n  %s", safeModelQualified(ctx), len(labels), strings.Join(labels, "\n  ")), "info")
			return nil
		}
	}
	if target == "" {
		return nil
	}

	if m, ok := byLabel[target]; ok {
		if changed, setErr := ctx.SetModel(m); setErr != nil {
			ctx.Notify(fmt.Sprintf("Failed to switch model to %s: %v", target, setErr), "warning")
			return nil
		} else if changed {
			if id, _ := m["id"].(string); id != "" {
				s.syncActiveTools(ctx, id)
			}
		}
		s.recordRecentModel(target)
		ctx.Notify(fmt.Sprintf("Switched model to %s", target), "info")
		return nil
	}

	// Try SetModelNamed for partial/qualified spec.
	if _, setErr := ctx.SetModelNamed(target); setErr != nil {
		ctx.Notify(fmt.Sprintf("Model %q not found or failed to switch: %v", target, setErr), "warning")
		return nil
	}
	s.syncActiveTools(ctx, target)
	s.recordRecentModel(target)
	ctx.Notify(fmt.Sprintf("Switched model to %s", target), "info")
	return nil
}

func (s *runtimeState) cmdMCPs(ctx sdk.Context) error {
	cfg := s.getConfig()
	reg, regErr := safeGetMcpServers(ctx)

	var b strings.Builder
	b.WriteString("MCP Servers:\n")
	if regErr == nil && len(reg) > 0 {
		fmt.Fprintf(&b, "  Registered (%d):\n", len(reg))
		for _, srv := range reg {
			target := srv.Config.URL
			if target == "" {
				target = srv.Config.Command
				if len(srv.Config.Args) > 0 {
					target += " " + strings.Join(srv.Config.Args, " ")
				}
			}
			fmt.Fprintf(&b, "    - %s [%s] %s\n", srv.Name, srv.Config.Type, target)
		}
	}
	if cfg != nil && len(cfg.MCP) > 0 {
		names := make([]string, 0, len(cfg.MCP))
		for k := range cfg.MCP {
			names = append(names, k)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "  Configured in opencode.json (%d):\n", len(names))
		for _, name := range names {
			entry := cfg.MCP[name]
			status := "enabled"
			if entry.Enabled != nil && !*entry.Enabled {
				status = "disabled"
			}
			target := entry.URL
			if target == "" {
				target = strings.Join(entry.Command, " ")
			}
			fmt.Fprintf(&b, "    - %s (%s, %s) %s\n", name, entry.Type, status, target)
		}
	}
	if (regErr != nil || len(reg) == 0) && (cfg == nil || len(cfg.MCP) == 0) {
		b.WriteString("  None configured.\n")
	}
	ctx.Notify(strings.TrimRight(b.String(), "\n"), "info")
	return nil
}

func (s *runtimeState) cmdStatus(ctx sdk.Context) error {
	cfg := s.getConfig()
	modified := s.getModifiedFiles()
	todos := s.getTodos()
	thinking, _ := safeGetThinkingLevel(ctx)

	s.mu.RLock()
	regMCP := append([]string(nil), s.registeredMCPs...)
	s.mu.RUnlock()

	var b strings.Builder
	fmt.Fprintf(&b, "OpenCode Status\n")
	fmt.Fprintf(&b, "  Agent:    %s\n", s.getAgent())
	fmt.Fprintf(&b, "  Theme:    %s\n", s.getTheme())
	fmt.Fprintf(&b, "  Model:    %s\n", safeModelQualified(ctx))
	if thinking != "" {
		fmt.Fprintf(&b, "  Thinking: %s\n", thinking)
	}
	fmt.Fprintf(&b, "  Configs:  %d loaded\n", len(cfg.LoadedFiles))
	for _, f := range cfg.LoadedFiles {
		fmt.Fprintf(&b, "    - %s\n", f)
	}
	fmt.Fprintf(&b, "  Skills:   %d discovered\n", len(cfg.DiscoveredSkills))
	fmt.Fprintf(&b, "  MCP:      %s\n", formatMCPStatus(cfg, regMCP))
	if len(cfg.LSP) > 0 {
		fmt.Fprintf(&b, "  LSP:      %d configured\n", len(cfg.LSP))
	}
	if sp := s.getSpeed(); sp != "" && sp != "standard" {
		fmt.Fprintf(&b, "  Speed:    %s\n", sp)
	}
	fmt.Fprintf(&b, "  Todos:    %d\n", len(todos))
	fmt.Fprintf(&b, "  Modified: %d file(s)\n", len(modified))
	if len(cfg.Warnings) > 0 {
		fmt.Fprintf(&b, "  Warnings: %d\n", len(cfg.Warnings))
		for _, w := range cfg.Warnings {
			fmt.Fprintf(&b, "    ! %s\n", w)
		}
	}
	ctx.Notify(strings.TrimRight(b.String(), "\n"), "info")
	return nil
}

func (s *runtimeState) cmdSessions(ctx sdk.Context) error {
	sessFilePtr, err := ctx.GetSessionFile()
	if err != nil || sessFilePtr == nil || *sessFilePtr == "" {
		ctx.Notify(fmt.Sprintf("Current session: %s (ephemeral / in-memory)", ctx.SessionName()), "info")
		return nil
	}
	currentPath := *sessFilePtr
	sessDir := filepath.Dir(currentPath)
	entries, err := os.ReadDir(sessDir)
	if err != nil {
		ctx.Notify(fmt.Sprintf("Failed to list session directory %s: %v", sessDir, err), "warning")
		return nil
	}

	type sessionInfo struct {
		path    string
		label   string
		modTime time.Time
	}
	var list []sessionInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jsonl") {
			continue
		}
		full := filepath.Join(sessDir, e.Name())
		info, statErr := e.Info()
		var mt time.Time
		if statErr == nil {
			mt = info.ModTime()
		}
		marker := ""
		if filepath.Clean(full) == filepath.Clean(currentPath) {
			marker = " (current)"
		}
		label := fmt.Sprintf("%s  [%s]%s", strings.TrimSuffix(e.Name(), ".jsonl"), mt.Format("2006-01-02 15:04"), marker)
		list = append(list, sessionInfo{path: full, label: label, modTime: mt})
	}
	if len(list) == 0 {
		ctx.Notify("No saved sessions found.", "info")
		return nil
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].modTime.After(list[j].modTime)
	})

	labels := make([]string, len(list))
	pathByLabel := make(map[string]string, len(list))
	for i, item := range list {
		labels[i] = item.label
		pathByLabel[item.label] = item.path
	}

	if !ctx.HasUI() {
		ctx.Notify("Sessions:\n  "+strings.Join(labels, "\n  "), "info")
		return nil
	}
	choice, ok, selErr := ctx.Select("Switch OpenCode session", labels)
	if selErr != nil || !ok {
		return selErr
	}
	chosenLabel, _ := choice.(string)
	chosenPath := pathByLabel[chosenLabel]
	if chosenPath == "" || filepath.Clean(chosenPath) == filepath.Clean(currentPath) {
		return nil
	}
	res, swErr := ctx.SwitchSession(chosenPath, nil)
	if swErr != nil {
		ctx.Notify(fmt.Sprintf("Failed to switch session: %v", swErr), "warning")
		return nil
	}
	if res.Cancelled {
		ctx.Notify("Session switch cancelled.", "info")
		return nil
	}
	s.resetSessionState(ctx)
	ctx.Notify(fmt.Sprintf("Switched session to %s", filepath.Base(chosenPath)), "info")
	return nil
}

func (s *runtimeState) cmdNew(ctx sdk.Context) error {
	res, err := ctx.NewSession(nil)
	if err != nil {
		ctx.Notify(fmt.Sprintf("Failed to start new session: %v", err), "warning")
		return nil
	}
	if res.Cancelled {
		ctx.Notify("New session cancelled.", "info")
		return nil
	}
	s.resetSessionState(ctx)
	ctx.Notify("Started new OpenCode session.", "info")
	return nil
}

func (s *runtimeState) cmdCompact(ctx sdk.Context) error {
	ctx.Compact(nil)
	ctx.Notify("Compacting session context...", "info")
	return nil
}

func (s *runtimeState) cmdFind(ctx sdk.Context, args string) error {
	query := strings.TrimSpace(args)
	if query == "" {
		ctx.Notify("Usage: /find <query>", "info")
		return nil
	}
	branch, err := ctx.GetBranch()
	if err != nil {
		ctx.Notify(fmt.Sprintf("Failed to read conversation branch: %v", err), "warning")
		return nil
	}
	qLower := strings.ToLower(query)
	var matches []string
	turn := 0
	for _, entry := range branch {
		if entry.Type != "message" || (entry.Role != "user" && entry.Role != "assistant") {
			continue
		}
		turn++
		if !strings.Contains(strings.ToLower(entry.Content), qLower) {
			continue
		}
		snippet := extractMatchSnippet(entry.Content, query, 120)
		matches = append(matches, fmt.Sprintf("  #%d [%s] %s", turn, entry.Role, snippet))
	}
	if len(matches) == 0 {
		ctx.Notify(fmt.Sprintf("No messages matching %q.", query), "info")
		return nil
	}
	ctx.Notify(fmt.Sprintf("Found %d match(es) for %q:\n%s", len(matches), query, strings.Join(matches, "\n")), "info")
	return nil
}

func (s *runtimeState) cmdThinking(ctx sdk.Context, args string) error {
	target := strings.ToLower(strings.TrimSpace(args))
	cur, err := safeGetThinkingLevel(ctx)
	if err != nil {
		cur = "off"
	}
	if target == "" {
		nextIdx := 0
		for i, lvl := range thinkingLevels {
			if lvl == strings.ToLower(cur) {
				nextIdx = (i + 1) % len(thinkingLevels)
				break
			}
		}
		target = thinkingLevels[nextIdx]
	} else {
		valid := false
		for _, lvl := range thinkingLevels {
			if lvl == target {
				valid = true
				break
			}
		}
		if !valid {
			ctx.Notify(fmt.Sprintf("Unknown thinking level %q. Valid levels: %s", target, strings.Join(thinkingLevels, ", ")), "warning")
			return nil
		}
	}
	ctx.SetThinkingLevel(target)
	s.safeSetStatus(ctx, "opencode:thinking", target)
	ctx.Notify(fmt.Sprintf("Thinking level set to %s", target), "info")
	return nil
}

func (s *runtimeState) cmdUndo(ctx sdk.Context) error {
	// Flush any uncommitted snapshots from the current turn first.
	s.commitCurrentTurnSnapshots(ctx)

	branch, branchErr := safeGetBranch(ctx)
	var currentLeafID string
	var targetParentID string
	if branchErr == nil && len(branch) > 0 {
		currentLeafID = branch[len(branch)-1].ID
		// Find the last user message in the branch and navigate to the entry right before it.
		lastUserIdx := -1
		for i := len(branch) - 1; i >= 0; i-- {
			if branch[i].Type == "message" && branch[i].Role == "user" {
				lastUserIdx = i
				break
			}
		}
		if lastUserIdx > 0 {
			targetParentID = branch[lastUserIdx-1].ID
		}
	}

	s.mu.Lock()
	var frame undoFrame
	hasFileFrame := len(s.undoStack) > 0
	if hasFileFrame {
		frame = s.undoStack[len(s.undoStack)-1]
		s.undoStack = s.undoStack[:len(s.undoStack)-1]
	}
	s.mu.Unlock()

	if !hasFileFrame && targetParentID == "" {
		ctx.Notify("Nothing to undo.", "info")
		return nil
	}

	// Capture pre-undo file states for /redo before reverting files.
	redoFiles := make(map[string]fileSnapshot, len(frame.Files))
	revertedCount := 0
	for absPath, snap := range frame.Files {
		redoFiles[absPath] = captureCurrentFileSnapshot(absPath)
		if err := applyFileSnapshot(snap); err == nil {
			revertedCount++
		}
	}

	// Navigate conversation tree back to before the last user turn if possible.
	treeNavigated := false
	if targetParentID != "" {
		if res, err := ctx.NavigateTree(targetParentID, nil); err == nil && !res.Cancelled {
			treeNavigated = true
		}
	}

	// Push redo frame so /redo can restore both files and tree leaf.
	redoLeaf := frame.LeafID
	if redoLeaf == "" {
		redoLeaf = currentLeafID
	}
	s.mu.Lock()
	s.redoStack = append(s.redoStack, undoFrame{
		Files:  redoFiles,
		LeafID: redoLeaf,
	})
	s.mu.Unlock()

	var parts []string
	if revertedCount > 0 {
		parts = append(parts, fmt.Sprintf("reverted %d file(s)", revertedCount))
	}
	if treeNavigated {
		parts = append(parts, "reverted conversation turn")
	}
	if len(parts) == 0 {
		ctx.Notify("Undo complete.", "info")
	} else {
		ctx.Notify("Undo: "+strings.Join(parts, ", ")+".", "info")
	}
	return nil
}

func (s *runtimeState) cmdRedo(ctx sdk.Context) error {
	s.mu.Lock()
	if len(s.redoStack) == 0 {
		s.mu.Unlock()
		ctx.Notify("Nothing to redo.", "info")
		return nil
	}
	frame := s.redoStack[len(s.redoStack)-1]
	s.redoStack = s.redoStack[:len(s.redoStack)-1]
	s.mu.Unlock()

	undoFiles := make(map[string]fileSnapshot, len(frame.Files))
	restoredCount := 0
	for absPath, snap := range frame.Files {
		undoFiles[absPath] = captureCurrentFileSnapshot(absPath)
		if err := applyFileSnapshot(snap); err == nil {
			restoredCount++
		}
	}

	treeRestored := false
	if frame.LeafID != "" {
		if res, err := ctx.NavigateTree(frame.LeafID, nil); err == nil && !res.Cancelled {
			treeRestored = true
		}
	}

	s.mu.Lock()
	s.undoStack = append(s.undoStack, undoFrame{
		Files:  undoFiles,
		LeafID: frame.LeafID,
	})
	s.mu.Unlock()

	var parts []string
	if restoredCount > 0 {
		parts = append(parts, fmt.Sprintf("restored %d file(s)", restoredCount))
	}
	if treeRestored {
		parts = append(parts, "restored conversation turn")
	}
	if len(parts) == 0 {
		ctx.Notify("Redo complete.", "info")
	} else {
		ctx.Notify("Redo: "+strings.Join(parts, ", ")+".", "info")
	}
	return nil
}

func (s *runtimeState) cmdCopy(ctx sdk.Context) error {
	branch, err := ctx.GetBranch()
	if err != nil {
		ctx.Notify(fmt.Sprintf("Failed to read session branch: %v", err), "warning")
		return nil
	}
	var lastText string
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type == "message" && branch[i].Role == "assistant" && strings.TrimSpace(branch[i].Content) != "" {
			lastText = branch[i].Content
			break
		}
	}
	if lastText == "" {
		ctx.Notify("No assistant response to copy.", "info")
		return nil
	}
	if err := ctx.CopyToClipboard(lastText); err != nil {
		ctx.Notify(fmt.Sprintf("Failed to copy to clipboard: %v", err), "warning")
		return nil
	}
	ctx.Notify(fmt.Sprintf("Copied last assistant response (%d chars) to clipboard.", len(lastText)), "info")
	return nil
}

func (s *runtimeState) cmdExport(ctx sdk.Context, args string) error {
	cwd := s.effectiveCwd(ctx)
	outPath := strings.TrimSpace(args)
	sessionName := ctx.SessionName()
	if sessionName == "" {
		sessionName = time.Now().Format("20060102-150405")
	}
	safeID := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, sessionName)
	if outPath == "" {
		outPath = filepath.Join(cwd, fmt.Sprintf("opencode-session-%s.md", safeID))
	} else {
		outPath = expandHomePath(outPath)
		if !filepath.IsAbs(outPath) && cwd != "" {
			outPath = filepath.Join(cwd, outPath)
		}
	}

	branch, err := safeGetBranch(ctx)
	if err != nil {
		ctx.Notify(fmt.Sprintf("Failed to read session transcript: %v", err), "warning")
		return nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# OpenCode Session Export\n\n")
	fmt.Fprintf(&b, "- **Session**: %s\n", sessionName)
	fmt.Fprintf(&b, "- **Exported**: %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Agent**: %s\n", s.getAgent())
	if m := safeModelQualified(ctx); m != "" {
		fmt.Fprintf(&b, "- **Model**: %s\n", m)
	}
	fmt.Fprintf(&b, "- **Working Directory**: %s\n", cwd)
	modified := s.getModifiedFiles()
	if len(modified) > 0 {
		b.WriteString("\n## Modified Files\n\n")
		for _, f := range modified {
			fmt.Fprintf(&b, "- `%s`\n", f)
		}
	}
	if len(branch) > 0 || len(modified) > 0 {
		b.WriteString("\n## Summary\n\n```\n")
		b.WriteString(GenerateSessionSummary(branch, modified))
		b.WriteString("\n```\n")
	}
	b.WriteString("\n## Transcript\n\n")
	for _, entry := range branch {
		if entry.Type != "message" {
			continue
		}
		switch entry.Role {
		case "user":
			fmt.Fprintf(&b, "### User\n\n%s\n\n", strings.TrimSpace(entry.Content))
		case "assistant":
			fmt.Fprintf(&b, "### Assistant\n\n")
			if strings.TrimSpace(entry.Content) != "" {
				fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(entry.Content))
			}
			if len(entry.ToolCalls) > 0 {
				for _, tc := range entry.ToolCalls {
					fmt.Fprintf(&b, "- Tool call: `%s`\n", tc.Name)
				}
				b.WriteString("\n")
			}
		case "toolResult":
			status := "ok"
			if entry.IsError {
				status = "error"
			}
			fmt.Fprintf(&b, "#### Tool Result (`%s`, %s)\n\n```\n%s\n```\n\n", entry.ToolName, status, truncateSingleLine(entry.Content, 400))
		}
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		ctx.Notify(fmt.Sprintf("Failed to create export directory: %v", err), "warning")
		return nil
	}
	if err := os.WriteFile(outPath, []byte(b.String()), 0o644); err != nil {
		ctx.Notify(fmt.Sprintf("Failed to write export file %s: %v", outPath, err), "warning")
		return nil
	}
	_ = ctx.CopyToClipboard(outPath)
	ctx.Notify(fmt.Sprintf("Exported session transcript to %s", outPath), "info")
	return nil
}

func (s *runtimeState) cmdDiff(ctx sdk.Context) error {
	cwd := s.effectiveCwd(ctx)
	statCmd := exec.Command("git", "diff", "--stat")
	statCmd.Dir = cwd
	statOut, statErr := statCmd.CombinedOutput()
	if statErr != nil {
		ctx.Notify(fmt.Sprintf("git diff failed: %v", statErr), "warning")
		return nil
	}
	diffCmd := exec.Command("git", "diff")
	diffCmd.Dir = cwd
	diffOut, _ := diffCmd.CombinedOutput()

	statText := strings.TrimSpace(string(statOut))
	diffText := strings.TrimSpace(string(diffOut))
	if statText == "" && diffText == "" {
		ctx.Notify("No uncommitted changes.", "info")
		return nil
	}
	combined := statText
	if diffText != "" {
		if combined != "" {
			combined += "\n\n"
		}
		const maxDiffDisplay = 16 * 1024
		if len(diffText) > maxDiffDisplay {
			diffText = diffText[:maxDiffDisplay] + "\n... (diff truncated)"
		}
		combined += diffText
	}
	ctx.Notify(combined, "info")
	return nil
}

func (s *runtimeState) cmdSkills(ctx sdk.Context) error {
	cfg := s.getConfig()
	if len(cfg.DiscoveredSkills) == 0 {
		ctx.Notify("No skills discovered.", "info")
		return nil
	}
	names := make([]string, 0, len(cfg.DiscoveredSkills))
	for k := range cfg.DiscoveredSkills {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("Discovered skills:\n")
	for _, name := range names {
		sk := cfg.DiscoveredSkills[name]
		if sk.Description != "" {
			fmt.Fprintf(&b, "  - %s: %s\n", sk.Name, sk.Description)
		} else {
			fmt.Fprintf(&b, "  - %s\n", sk.Name)
		}
	}
	ctx.Notify(strings.TrimRight(b.String(), "\n"), "info")
	return nil
}

func (s *runtimeState) cmdHelp(ctx sdk.Context) error {
	help := strings.Join([]string{
		"OpenCode v2.4.3 commands:",
		"  /agents [name]     Switch agent (build, plan, custom) [alias: /agent]",
		"  /btw <question>    Ask an ephemeral side question from current context",
		"  /build             Switch to build mode",
		"  /cd <dir>          Change working directory and reload OpenCode config",
		"  /clear             Start a new session (alias for /new)",
		"  /compact           Compact session context",
		"  /connect [prov]    Inspect or configure provider auth [alias: /auth]",
		"  /copy              Copy last assistant response to clipboard",
		"  /debug             Show OpenCode diagnostics (cwd, tools, config, MCP, LSP)",
		"  /details           Toggle tool output expansion",
		"  /diff              Show git diff & --stat",
		"  /editor            Edit prompt in external $VISUAL / $EDITOR",
		"  /exit /quit /q     Exit OpenCode",
		"  /export [path]     Export session transcript to Markdown",
		"  /find <query>      Search messages in current session",
		"  /highlights        Show OpenCode v2.4.3 release highlights",
		"  /init              Generate AGENTS.md for this repository",
		"  /mcps              List registered & configured MCP servers",
		"  /models [spec]     List or switch models (--recent cycles previous)",
		"  /new               Start a new session",
		"  /open [path]       Show current project info or switch directory",
		"  /plan              Switch to plan mode (read-only)",
		"  /plugins           List configured plugins and fused components",
		"  /redo              Restore last undone turn's file edits & branch",
		"  /rename <title>    Rename the current session",
		"  /review [ref]      Review recent changes",
		"  /sessions          List or switch saved sessions",
		"  /skills            List discovered skills",
		"  /speed [tier]      Toggle or set model speed tier (standard|fast)",
		"  /stats             Show session statistics (turns, tools, tokens, cost)",
		"  /status            Show agent, model, config, skills, MCP, modified files",
		"  /themes [name]     Switch OpenCode theme (47 themes)",
		"  /thinking [level]  Cycle or set thinking level [alias: /variants]",
		"  /timeline          Browse conversation branch timeline and jump",
		"  /undo              Revert last turn's file edits & conversation branch",
		"  /usage             Show model context window utilization and pricing",
		"  /worktrees [cmd]   Manage git worktrees (list|create|remove)",
		"Shortcuts: Shift+Tab (cycle agent), Ctrl+T (cycle thinking), F2 (recent model), Ctrl+P (command palette), !<cmd> (shell)",
	}, "\n")
	ctx.Notify(help, "info")
	return nil
}

func (s *runtimeState) registerCustomCommands(ext *sdk.Extension, cfg *OpenCodeConfig) {
	if cfg == nil || len(cfg.CustomCommands) == 0 {
		return
	}
	names := make([]string, 0, len(cfg.CustomCommands))
	for k := range cfg.CustomCommands {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		cmdDef := cfg.CustomCommands[name]
		desc := cmdDef.Description
		if desc == "" {
			desc = fmt.Sprintf("Custom command from %s", cmdDef.SourcePath)
		}
		ext.Command(cmdDef.Name, desc, func(ctx sdk.Context, args string) error {
			rendered := expandCommandTemplate(cmdDef.Template, args)
			if cmdDef.Agent != "" && s.isKnownAgent(cmdDef.Agent) {
				s.setAgent(ctx, cmdDef.Agent)
			}
			return ctx.SendUserMessage(rendered, "")
		})
	}
}

func expandCommandTemplate(tmpl, args string) string {
	out := strings.ReplaceAll(tmpl, "$ARGUMENTS", args)
	fields := strings.Fields(args)
	for i, f := range fields {
		out = strings.ReplaceAll(out, fmt.Sprintf("$%d", i+1), f)
	}
	return out
}

func captureCurrentFileSnapshot(absPath string) fileSnapshot {
	info, err := os.Stat(absPath)
	if err != nil {
		return fileSnapshot{Path: absPath, Existed: false, Mode: 0o644}
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return fileSnapshot{Path: absPath, Existed: true, Mode: info.Mode().Perm()}
	}
	return fileSnapshot{
		Path:    absPath,
		Existed: true,
		Content: data,
		Mode:    info.Mode().Perm(),
	}
}

func applyFileSnapshot(snap fileSnapshot) error {
	if !snap.Existed {
		if err := os.Remove(snap.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(snap.Path), 0o755); err != nil {
		return err
	}
	mode := snap.Mode
	if mode == 0 {
		mode = 0o644
	}
	return os.WriteFile(snap.Path, snap.Content, mode)
}

func extractMatchSnippet(text, query string, maxLen int) string {
	flat := strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
	idx := strings.Index(strings.ToLower(flat), strings.ToLower(query))
	if idx < 0 {
		return truncateSingleLine(flat, maxLen)
	}
	start := idx - 30
	if start < 0 {
		start = 0
	}
	end := start + maxLen
	if end > len(flat) {
		end = len(flat)
	}
	snippet := flat[start:end]
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(flat) {
		snippet = snippet + "…"
	}
	return snippet
}

func safeGetBranch(ctx sdk.Context) (branch []sdk.BranchEntry, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("host unavailable: %v", r)
		}
	}()
	return ctx.GetBranch()
}

func safeGetThinkingLevel(ctx sdk.Context) (lvl string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("host unavailable: %v", r)
		}
	}()
	return ctx.GetThinkingLevel()
}

func safeGetMcpServers(ctx sdk.Context) (srvs []sdk.RegisteredMcpServer, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("host unavailable: %v", r)
		}
	}()
	return ctx.GetMcpServers()
}
