package pislate

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Extension is the PiG Go extension entry point for pi-slate.
func Extension() *sdk.Extension {
	ext := sdk.New("pi-slate")
	s := newSlateState(ext)
	s.wire()
	return ext
}

type slateState struct {
	ext  *sdk.Extension
	mu   sync.Mutex
	diag *Diagnostics

	configPath string
	cfg        SlateConfig
	loadErr    string
	selected   []string // runtime surface ownership fixed until /reload

	sessionStartedAt time.Time
	turnStartedAt    time.Time
	lastTurnMs       *int64
	working          bool
	waveStartedAt    time.Time
	wordIdx          int

	gitBranch  string
	cwd        string
	modelLabel string
	thinking   string
	ctxPercent *float64
	ctxTokens  *float64
	ctxWindow  *float64
	ctxEst     bool
	mcpCount   int
	theme      sdk.UITheme

	readGrouper *ReadGrouper
	claudeTools bool
}

func newSlateState(ext *sdk.Extension) *slateState {
	return &slateState{
		ext:         ext,
		diag:        NewDiagnostics(),
		readGrouper: NewReadGrouper(),
	}
}

func (s *slateState) owns(surface string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return HasSurface(s.selected, surface)
}

func resolveAgentDir(ctx *sdk.Context) string {
	if dir, err := sdk.AgentDir(); err == nil && dir != "" {
		return dir
	}
	if v := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return v
	}
	if os.Getenv("PIG_USE_PI_DIRS") == "1" {
		if v := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); v != "" {
			return v
		}
	}
	if ctx != nil {
		if home, err := ctx.ConfigHome(); err == nil && home != "" {
			return filepath.Join(home, "agent")
		}
	}
	if v := strings.TrimSpace(os.Getenv("PIG_HOME")); v != "" {
		return filepath.Join(v, "agent")
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "pig", "agent")
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".pig", "agent")
	}
	return ""
}

func (s *slateState) resolveConfigPath(ctx sdk.Context) string {
	s.mu.Lock()
	if s.configPath != "" {
		p := s.configPath
		s.mu.Unlock()
		return p
	}
	s.mu.Unlock()

	agentDir := resolveAgentDir(&ctx)
	p := filepath.Join(agentDir, "pi-slate.json")
	s.mu.Lock()
	s.configPath = p
	s.mu.Unlock()
	return p
}

func (s *slateState) loadInitialConfig(configPath string) {
	parsed := LoadConfig(configPath)
	s.mu.Lock()
	s.configPath = configPath
	s.cfg = parsed.Config
	s.loadErr = parsed.Error
	s.selected = append([]string(nil), parsed.Config.Surfaces...)
	s.mu.Unlock()
}

func (s *slateState) wire() {
	// Preload config from resolved agent dir so early registrations (tool-cards, shortcuts)
	// match onSessionStart's resolveAgentDir(&ctx).
	earlyDir := resolveAgentDir(nil)
	s.loadInitialConfig(filepath.Join(earlyDir, "pi-slate.json"))
	// Tool-cards surface: Claude Code tool renderer + diff cards.
	if s.owns("tool-cards") && s.cfg.ToolStyle != "default" {
		InstallClaudeToolStyle(s.ext)
		s.claudeTools = true
	}

	// GitHub callouts Markdown transformer (assistant messages).
	s.ext.MarkdownTransformer(func(markdown string, info sdk.MarkdownTransformContext) string {
		s.mu.Lock()
		th := s.theme
		s.mu.Unlock()
		return DecorateCallouts(markdown, th, info.AvailableWidth)
	}, sdk.MarkdownTransformerOptions{MessageTypes: []string{"assistant"}})

	// Lifecycle hooks
	s.ext.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.onSessionStart(ctx)
		return nil, nil
	})
	s.ext.OnEvent("agent_start", func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.mu.Lock()
		s.working = true
		s.turnStartedAt = time.Now()
		s.waveStartedAt = time.Now()
		word := WorkingWords[s.wordIdx%len(WorkingWords)]
		s.wordIdx++
		ownsEditor := HasSurface(s.selected, "editor")
		s.mu.Unlock()
		if ownsEditor {
			ctx.SetWorkingMessage(ctx.UITheme().Italic(word))
		}
		return nil, nil
	})
	s.ext.OnEvent("agent_end", func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.mu.Lock()
		s.working = false
		if !s.turnStartedAt.IsZero() {
			ms := time.Since(s.turnStartedAt).Milliseconds()
			s.lastTurnMs = &ms
			s.turnStartedAt = time.Time{}
		}
		s.waveStartedAt = time.Time{}
		s.mu.Unlock()
		s.refreshState(ctx)
		return nil, nil
	})
	s.ext.OnEvent("model_select", func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.refreshState(ctx)
		return nil, nil
	})
	s.ext.OnEvent("thinking_level_select", func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.refreshState(ctx)
		return nil, nil
	})
	s.ext.OnEvent("turn_end", func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.refreshState(ctx)
		return nil, nil
	})
	s.ext.OnEvent("session_compact", func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.refreshState(ctx)
		return nil, nil
	})
	s.ext.OnSessionShutdown(func(ctx sdk.Context, _ map[string]any) (any, error) {
		s.mu.Lock()
		s.working = false
		s.waveStartedAt = time.Time{}
		s.mu.Unlock()
		_ = ctx.SetHiddenThinkingLabel("")
		return nil, nil
	})

	// Commands
	s.ext.RegisterCommand("exit", sdk.CommandOptions{
		Description: "Quit Pi",
		Handler: func(ctx sdk.Context, _ string) error {
			ctx.Shutdown()
			return nil
		},
	})

	s.ext.RegisterCommand("theme", sdk.CommandOptions{
		Description: "Choose a theme with live preview",
		Handler: func(ctx sdk.Context, args string) error {
			trimmed := strings.TrimSpace(args)
			if trimmed != "" && trimmed != "slate" {
				ctx.Notify("Usage: /theme (Pi themes are also available in /settings)", "info")
				return nil
			}
			return s.runThemePicker(ctx)
		},
	})

	s.ext.RegisterCommand("logo", sdk.CommandOptions{
		Description: "Toggle the header logo, or set original/minimal",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			matches := LogoArgumentCompletions(prefix)
			items := make([]sdk.AutocompleteItem, len(matches))
			for i, m := range matches {
				items[i] = sdk.AutocompleteItem{Value: m, Label: m}
			}
			return items, nil
		},
		Handler: func(ctx sdk.Context, args string) error {
			val, ok := ParseLogoArgs(args)
			if !ok {
				ctx.Notify(LogoUsage, "error")
				return nil
			}
			if val == "" {
				s.mu.Lock()
				cur := s.cfg.Logo
				s.mu.Unlock()
				if cur == "original" {
					val = "minimal"
				} else {
					val = "original"
				}
			}
			msg := "Header logo set to original"
			if val == "minimal" {
				msg = "Header logo set to minimal (classic white Pi)"
			}
			s.applyPatch(ctx, map[string]any{"logo": val}, msg)
			return nil
		},
	})

	s.ext.RegisterCommand("prompts", sdk.CommandOptions{
		Description: "Search and insert a prompt template into the composer",
		Handler: func(ctx sdk.Context, _ string) error {
			return s.runPromptPicker(ctx)
		},
	})

	s.ext.RegisterCommand("shortcuts", sdk.CommandOptions{
		Description: "Assign keyboard shortcuts to Slate actions",
		Handler: func(ctx sdk.Context, _ string) error {
			return s.runShortcutsMenu(ctx)
		},
	})

	s.ext.RegisterCommand("slate", sdk.CommandOptions{
		Description: "Diagnostics, surfaces, density, composer metadata, sidebar, focused mode, PID display, effort border color, progress indicator, message length, theme, shortcuts, or report a bug",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			matches := SlateArgumentCompletions(prefix)
			items := make([]sdk.AutocompleteItem, len(matches))
			for i, m := range matches {
				items[i] = sdk.AutocompleteItem{Value: m, Label: m}
			}
			return items, nil
		},
		Handler: func(ctx sdk.Context, args string) error {
			return s.handleSlateCommand(ctx, args)
		},
	})

	// Register user-configured shortcuts from pi-slate.json if present.
	s.registerConfiguredShortcuts()
}

var reservedShortcuts = map[string]bool{
	"ctrl+a": true, "ctrl+b": true, "ctrl+c": true, "ctrl+d": true,
	"ctrl+e": true, "ctrl+f": true, "ctrl+g": true, "ctrl+h": true,
	"ctrl+i": true, "ctrl+j": true, "ctrl+k": true, "ctrl+l": true,
	"ctrl+m": true, "ctrl+n": true, "ctrl+o": true, "ctrl+p": true,
	"ctrl+q": true, "ctrl+r": true, "ctrl+s": true, "ctrl+t": true,
	"ctrl+u": true, "ctrl+v": true, "ctrl+w": true, "ctrl+x": true,
	"ctrl+y": true, "ctrl+z": true, "ctrl+-": true, "ctrl+]": true,
	"ctrl+alt+]": true, "ctrl+home": true, "ctrl+end": true,
	"ctrl+up": true, "ctrl+down": true, "ctrl+left": true, "ctrl+right": true,
	"ctrl+pageup": true, "ctrl+pagedown": true,
	"ctrl+shift+up": true, "ctrl+shift+down": true,
	"ctrl+shift+f": true, "ctrl+shift+g": true,
	"escape": true, "esc": true, "enter": true, "return": true,
	"tab": true, "shift+tab": true, "shift+enter": true,
	"backspace": true, "delete": true, "home": true, "end": true,
	"pageup": true, "pagedown": true, "up": true, "down": true,
	"left": true, "right": true,
}

func isReservedShortcut(key string) bool {
	norm := strings.ToLower(strings.TrimSpace(key))
	if norm == "" {
		return true
	}
	return reservedShortcuts[norm]
}

func (s *slateState) registerConfiguredShortcuts() {
	s.mu.Lock()
	sc := s.cfg.Shortcuts
	s.mu.Unlock()
	if len(sc) == 0 {
		return
	}
	actions := map[string]struct {
		label string
		fn    func(ctx sdk.Context) error
	}{
		"sidebar":       {"Toggle sidebar", func(ctx sdk.Context) error { return s.toggleFocused(ctx, nil) }},
		"theme":         {"Open theme picker", func(ctx sdk.Context) error { return s.runThemePicker(ctx) }},
		"prompts":       {"Open prompt picker", func(ctx sdk.Context) error { return s.runPromptPicker(ctx) }},
		"pid":           {"Toggle PID display", func(ctx sdk.Context) error { return s.togglePID(ctx, nil) }},
		"effort-border": {"Toggle effort border color", func(ctx sdk.Context) error { return s.toggleEffortBorder(ctx, nil) }},
		"density":       {"Toggle composer density", func(ctx sdk.Context) error { return s.toggleDensity(ctx, "") }},
		"footer":        {"Toggle composer metadata", func(ctx sdk.Context) error { return s.toggleFooter(ctx, "") }},
	}
	for id, spec := range actions {
		rawKey, ok := sc[id].(string)
		if !ok || strings.TrimSpace(rawKey) == "" {
			continue
		}
		if isReservedShortcut(rawKey) {
			continue
		}
		fn := spec.fn
		s.ext.Shortcut(rawKey, spec.label, func(ctx sdk.Context) error {
			return fn(ctx)
		})
	}
}

func (s *slateState) onSessionStart(ctx sdk.Context) {
	cfgPath := s.resolveConfigPath(ctx)
	s.loadInitialConfig(cfgPath)
	// Themes are shipped verbatim via pi.themes / piglet.yaml themes: (no writes into user agent/themes).
	s.mu.Lock()
	s.sessionStartedAt = time.Now()
	s.turnStartedAt = time.Time{}
	s.lastTurnMs = nil
	s.cwd = ctx.Cwd()
	s.theme = ctx.UITheme()
	loadErr := s.loadErr
	selected := append([]string(nil), s.selected...)
	claudeTools := s.claudeTools
	s.mu.Unlock()

	s.diag.Reset()
	if loadErr != "" {
		s.diag.Set("configuration", "fallback", "Slate surfaces disabled because pi-slate.json could not be read or parsed. File preserved; repair it and /reload.")
		ctx.Notify(loadErr, "warning")
	}
	if claudeTools {
		s.diag.Set("tool-style", "active", "Public tool renderer hook installed (Claude Code style + Slate diff cards).")
	}

	s.refreshState(ctx)

	if HasSurface(selected, "header") {
		_ = ctx.SetHeaderRenderer(func(width int) []string {
			s.mu.Lock()
			cwd := s.cwd
			model := s.modelLabel
			thinking := s.thinking
			logo := s.cfg.Logo
			th := s.theme
			s.mu.Unlock()
			return RenderSlateHeader(width, cwd, SlateVersion, model, thinking, logo, th)
		})
		s.diag.Set("session-notices", "active", "Compact Slate header mounted; native notices retained.")
	}

	if HasSurface(selected, "editor") {
		_ = ctx.SetHiddenThinkingLabel("Thought")
		// PiG's delegated SetEditorComponent suppresses native `/` and `@` autocomplete
		// (`tui/editor_autocomplete_request.go:54` returns early when `e.forwards()` is true).
		// Keep PiG's native Editor + Footer intact so both the native D91 Slate frontend
		// and stock ANSI TUI preserve slash-command and @-file autocomplete hinting;
		// users can opt into the delegated SlateComposer via PIG_SLATE_CUSTOM_EDITOR=1.
		if os.Getenv("PIG_SLATE_CUSTOM_EDITOR") == "1" {
			err := ctx.SetEditorComponent(func(base *sdk.Editor) sdk.EditorComponent {
				return NewSlateComposer(base, func() ComposerSnapshot {
					return s.composerSnapshot()
				}, func(text string) {
					if err := ctx.CopyToClipboard(text); err == nil {
						ctx.Notify("Copied prompt to clipboard", "info")
					}
				})
			})
			if err != nil {
				s.diag.Set("surface-host", "fallback", "Native editor retained; custom editor unavailable in current mode.")
			} else {
				s.diag.Set("surface-host", "active", "Delegated SlateComposer mounted (PIG_SLATE_CUSTOM_EDITOR=1).")
			}
		} else {
			s.diag.Set("surface-host", "active", "Native editor retained; D91 Slate frontend owns bordered composer, autocomplete hints, and split sidebar.")
		}
	}

	if HasSurface(selected, "sidebar") {
		s.diag.Set("sidebar", "active", "Dashboard available via `/slate sidebar` overlay and fused `pig-slate` native split-rail frontend.")
	}
	if HasSurface(selected, "transcript") {
		s.diag.Set("transcript", "fallback", "Display-only transcript windowing requires the fused `pig-slate` frontend slot.")
	}

	_, _ = ctx.OnThemeChange(func(ctx sdk.Context, theme sdk.UITheme) {
		s.mu.Lock()
		s.theme = theme
		s.mu.Unlock()
	})
}

func (s *slateState) refreshState(ctx sdk.Context) {
	var modelLabel, thinking, branch string
	if m, err := ctx.GetModelInfo(); err == nil && m != nil {
		s.mu.Lock()
		md := s.cfg.ModelDisplay
		s.mu.Unlock()
		modelLabel = ModelStatusLabel(m.ID, m.Name, m.Provider, md)
	}
	if th, err := ctx.GetThinkingLevel(); err == nil {
		thinking = th
	}
	if res, err := ctx.ExecWithOptions("git", []string{"rev-parse", "--abbrev-ref", "HEAD"}, sdk.ExecOptions{Cwd: ctx.Cwd(), Timeout: 400}); err == nil && res != nil && res.ExitCode == 0 {
		branch = strings.TrimSpace(res.Stdout)
	}
	var pct, toks, win *float64
	if cu, err := ctx.GetContextUsage(); err == nil && cu != nil {
		if cu.Percent != nil {
			v := *cu.Percent
			pct = &v
		}
		if cu.Tokens != nil {
			v := float64(*cu.Tokens)
			toks = &v
		}
		if cu.ContextWindow > 0 {
			v := float64(cu.ContextWindow)
			win = &v
		}
	}
	mcpCount := 0
	if servers, err := ctx.GetMcpServers(); err == nil {
		mcpCount = len(servers)
	}

	s.mu.Lock()
	s.cwd = ctx.Cwd()
	s.theme = ctx.UITheme()
	if modelLabel != "" {
		s.modelLabel = modelLabel
	}
	if thinking != "" {
		s.thinking = thinking
	}
	s.gitBranch = branch
	s.ctxPercent = pct
	s.ctxTokens = toks
	s.ctxWindow = win
	s.mcpCount = mcpCount
	s.mu.Unlock()
}

func (s *slateState) composerSnapshot() ComposerSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	proj := filepath.Base(s.cwd)
	if proj == "" || proj == "." {
		proj = s.cwd
	}
	return ComposerSnapshot{
		Project:           proj,
		Branch:            s.gitBranch,
		Model:             s.modelLabel,
		Thinking:          s.thinking,
		ContextResources:  FormatFocusedContextResources(s.ctxPercent, s.ctxEst, s.mcpCount),
		ContextTokens:     FormatFocusedContextTokens(s.ctxPercent, nil, s.ctxWindow),
		Footer:            s.cfg.ComposerMetadata,
		Density:           s.cfg.Density,
		Progress:          s.cfg.Progress,
		ShowPID:           s.cfg.ShowPID,
		EffortBorderColor: s.cfg.EffortBorderColor,
		Focused:           s.cfg.Focused,
		Working:           s.working,
		WaveStartedAt:     s.waveStartedAt,
		Theme:             s.theme,
	}
}

func (s *slateState) savePatch(cfgPath string, patch map[string]any) (SlateConfig, string, error) {
	// On a fresh install where pi-slate.json does not yet exist, preserve the native
	// frontend's visible sidebar (`focused: false`) and transcript windowing (`transcript`
	// surface) unless the patch explicitly overrides them.
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		cp := make(map[string]any, len(patch)+2)
		for k, v := range patch {
			cp[k] = v
		}
		if _, hasFocused := cp["focused"]; !hasFocused {
			cp["focused"] = false
		}
		if _, hasSurfaces := cp["surfaces"]; !hasSurfaces {
			cp["surfaces"] = toAnySlice(append(slices.Clone(FreshSurfaces), "transcript"))
		}
		patch = cp
	}
	return SaveConfigPatch(cfgPath, patch)
}

func (s *slateState) applyPatch(ctx sdk.Context, patch map[string]any, message string) {
	cfgPath := s.resolveConfigPath(ctx)
	next, warning, err := s.savePatch(cfgPath, patch)
	if err != nil {
		ctx.Notify(fmt.Sprintf("Could not save Slate settings: %v", err), "error")
		return
	}
	if warning != "" {
		ctx.Notify(warning, "warning")
		return
	}
	s.mu.Lock()
	s.cfg = next
	s.mu.Unlock()
	ctx.Notify(message, "info")
}

func (s *slateState) toggleFocused(ctx sdk.Context, val *bool) error {
	s.mu.Lock()
	on := !s.cfg.Focused
	s.mu.Unlock()
	if val != nil {
		on = *val
	}
	msg := "Focused mode off"
	if on {
		msg = "Focused mode on"
	}
	s.applyPatch(ctx, map[string]any{"focused": on}, msg)
	return nil
}

func (s *slateState) togglePID(ctx sdk.Context, val *bool) error {
	s.mu.Lock()
	on := !s.cfg.ShowPID
	s.mu.Unlock()
	if val != nil {
		on = *val
	}
	msg := "PID display off"
	if on {
		msg = "PID display on"
	}
	s.applyPatch(ctx, map[string]any{"showPid": on}, msg)
	return nil
}

func (s *slateState) toggleEffortBorder(ctx sdk.Context, val *bool) error {
	s.mu.Lock()
	on := !s.cfg.EffortBorderColor
	s.mu.Unlock()
	if val != nil {
		on = *val
	}
	msg := "Effort border color off"
	if on {
		msg = "Effort border color on"
	}
	s.applyPatch(ctx, map[string]any{"effortBorderColor": on}, msg)
	return nil
}

func (s *slateState) toggleDensity(ctx sdk.Context, val string) error {
	if val == "" {
		s.mu.Lock()
		cur := s.cfg.Density
		s.mu.Unlock()
		if cur == "compact" {
			val = "comfortable"
		} else {
			val = "compact"
		}
	}
	s.applyPatch(ctx, map[string]any{"density": val}, "Density set to "+val)
	return nil
}

func (s *slateState) toggleFooter(ctx sdk.Context, val string) error {
	if val == "" {
		s.mu.Lock()
		cur := s.cfg.ComposerMetadata
		s.mu.Unlock()
		if cur == "minimal" {
			val = "standard"
		} else {
			val = "minimal"
		}
	}
	s.applyPatch(ctx, map[string]any{"composerMetadata": val}, "Composer metadata set to "+val)
	return nil
}

func (s *slateState) runThemePicker(ctx sdk.Context) error {
	if agentDir := resolveAgentDir(&ctx); agentDir != "" {
		_ = EnsureInstalledThemes(agentDir)
	}
	initial := ctx.UITheme().Name
	if initial == "" {
		initial = SlateNativeTheme
	}
	picker := NewThemePicker(initial, func() sdk.UITheme { return ctx.UITheme() }, func(name string) string {
		ok, errMsg := ctx.SetTheme(name)
		if !ok {
			if errMsg == "" {
				return fmt.Sprintf("Could not load %s (run /reload to load newly installed Slate themes)", name)
			}
			return errMsg
		}
		return ""
	})
	res, err := ctx.Custom(picker, sdk.RemoteOverlayOptions{
		Title:   "Slate Theme",
		Overlay: true,
		OverlayOptions: &sdk.OverlayOptions{
			Anchor: "center",
		},
	})
	if err != nil {
		// Fallback to ctx.Select in non-overlay/RPC modes.
		var opts []string
		for _, n := range AllShippedThemeNames() {
			opts = append(opts, WithCurrent(n, n == initial))
		}
		choice, ok, serr := ctx.Select("Theme", opts)
		if serr != nil || !ok {
			return nil
		}
		if chosen, ok := choice.(string); ok {
			name := WithoutCurrent(chosen)
			if applied, errMsg := ctx.SetTheme(name); applied {
				ctx.Notify("Theme set to "+name, "info")
			} else {
				ctx.Notify(nonEmptyOr(errMsg, "Could not load "+name), "error")
			}
		}
		return nil
	}
	chosen, _ := res.(string)
	if chosen == "" {
		_, _ = ctx.SetTheme(initial)
		return nil
	}
	if ok, errMsg := ctx.SetTheme(chosen); !ok {
		ctx.Notify(nonEmptyOr(errMsg, "Could not load "+chosen), "error")
		return nil
	}
	label := chosen
	if chosen == SlateNativeTheme {
		label = "system default"
	}
	ctx.Notify("Theme set to "+label, "info")
	return nil
}

func (s *slateState) runPromptPicker(ctx sdk.Context) error {
	cmds, err := ctx.GetCommands()
	if err != nil {
		ctx.Notify("Could not read prompt templates", "warning")
		return nil
	}
	var items []PromptItem
	for _, cmd := range cmds {
		if cmd.Source != "prompt" {
			continue
		}
		content := "/" + cmd.Name
		desc := cmd.Description
		if cmd.SourceInfo.Path != "" {
			if d, body, rerr := ReadPromptFile(cmd.SourceInfo.Path); rerr == nil && body != "" {
				if desc == "" {
					desc = d
				}
				content = body
			}
		}
		items = append(items, PromptItem{Name: cmd.Name, Description: desc, Content: content})
	}
	if len(items) == 0 {
		ctx.Notify("No prompt templates found", "info")
		return nil
	}
	picker := NewPromptPicker(items, func() sdk.UITheme { return ctx.UITheme() })
	res, err := ctx.Custom(picker, sdk.RemoteOverlayOptions{
		Title:   "Prompts",
		Overlay: true,
		OverlayOptions: &sdk.OverlayOptions{
			Anchor: "center",
		},
	})
	if err != nil {
		names := make([]string, len(items))
		for i, it := range items {
			names[i] = it.Name
		}
		choice, ok, _ := ctx.Select("Prompts", names)
		if ok {
			if sname, ok := choice.(string); ok {
				for _, it := range items {
					if it.Name == sname {
						ctx.PasteToEditor(it.Content)
						break
					}
				}
			}
		}
		return nil
	}
	if text, ok := res.(string); ok && text != "" {
		ctx.PasteToEditor(text)
	}
	return nil
}

func (s *slateState) runShortcutsMenu(ctx sdk.Context) error {
	actions := []struct{ id, label string }{
		{"sidebar", "Toggle sidebar"},
		{"theme", "Open theme picker"},
		{"prompts", "Open prompt picker"},
		{"pid", "Toggle PID display"},
		{"effort-border", "Toggle effort border color"},
		{"density", "Toggle composer density"},
		{"footer", "Toggle composer metadata"},
	}
	s.mu.Lock()
	cur := s.cfg.Shortcuts
	s.mu.Unlock()
	opts := make([]string, len(actions))
	for i, a := range actions {
		k := "(unbound)"
		if cur != nil {
			if v, ok := cur[a.id].(string); ok && v != "" {
				k = v
			}
		}
		opts[i] = fmt.Sprintf("%s — %s", a.label, k)
	}
	picked, ok, err := ctx.Select("Slate Shortcuts (changes require /reload)", opts)
	if err != nil || !ok {
		return nil
	}
	ps, _ := picked.(string)
	for i, opt := range opts {
		if opt == ps {
			keyVal, ok, _ := ctx.Input("Key chord for "+actions[i].label+" (blank to clear, e.g. f8 or ctrl+shift+s)", "")
			if !ok {
				return nil
			}
			ks := strings.TrimSpace(fmt.Sprint(keyVal))
			nextMap := map[string]any{}
			for k, v := range cur {
				nextMap[k] = v
			}
			if ks == "" {
				delete(nextMap, actions[i].id)
			} else if isReservedShortcut(ks) {
				ctx.Notify(fmt.Sprintf("Shortcut %q is reserved by PiG; choose another key (e.g. f8 or ctrl+shift+s).", ks), "warning")
				return nil
			} else {
				nextMap[actions[i].id] = ks
			}
			s.applyPatch(ctx, map[string]any{"shortcuts": nextMap}, fmt.Sprintf("Shortcut %s saved. Run /reload to apply.", actions[i].id))
			return nil
		}
	}
	return nil
}

func (s *slateState) showSidebarOverlay(ctx sdk.Context) error {
	s.refreshState(ctx)
	sid, _ := ctx.GetSessionID()
	snamePtr, _ := ctx.GetSessionName()
	sname := ""
	if snamePtr != nil {
		sname = *snamePtr
	}
	branch, _ := ctx.GetBranch()
	turns, msgs, inTok, outTok, cRead, cWrite, cost, hasUsage := ComputeBranchStats(branch)
	var skills, prompts, mcpNames []string
	if cmds, err := ctx.GetCommands(); err == nil {
		for _, c := range cmds {
			switch c.Source {
			case "skill":
				skills = append(skills, strings.TrimPrefix(c.Name, "skill:"))
			case "prompt":
				prompts = append(prompts, c.Name)
			}
		}
	}
	if servers, err := ctx.GetMcpServers(); err == nil {
		for _, sv := range servers {
			mcpNames = append(mcpNames, sv.Name)
		}
	}
	s.mu.Lock()
	snap := SidebarSnapshot{
		SessionID:     sid,
		SessionName:   sname,
		CWD:           s.cwd,
		Model:         s.modelLabel,
		Thinking:      s.thinking,
		Tokens:        s.ctxTokens,
		Percent:       s.ctxPercent,
		ContextWindow: s.ctxWindow,
		Estimated:     s.ctxEst,
		Turns:         turns,
		Messages:      msgs,
		InputTokens:   inTok,
		OutputTokens:  outTok,
		CacheRead:     cRead,
		CacheWrite:    cWrite,
		Cost:          cost,
		HasUsage:      hasUsage,
		LastTurnMs:    s.lastTurnMs,
		StartedAt:     s.sessionStartedAt,
		Skills:        skills,
		Prompts:       prompts,
		MCPServers:    mcpNames,
	}
	s.mu.Unlock()
	body := FormatSidebarDashboard(snap)
	insp := NewTextInspector("Slate Sidebar", body, func() sdk.UITheme { return ctx.UITheme() })
	if _, err := ctx.Custom(insp, sdk.RemoteOverlayOptions{
		Title:   "Slate Sidebar",
		Overlay: true,
		OverlayOptions: &sdk.OverlayOptions{
			Anchor: "top-right",
		},
	}); err != nil {
		ctx.Notify(body, "info")
	}
	return nil
}

func (s *slateState) handleSlateCommand(ctx sdk.Context, args string) error {
	if strings.TrimSpace(strings.ToLower(args)) == "sidebar" {
		return s.showSidebarOverlay(ctx)
	}
	parsed := ParseSlateArgs(args)
	if !parsed.OK {
		ctx.Notify(SlateUsage, "error")
		return nil
	}
	kind := parsed.Kind
	if kind == "menu" {
		choice, ok, err := ctx.Select("Slate", []string{
			"Surfaces", "Density", "Composer metadata", "Sidebar width", "Focused",
			"PID display", "Effort border color", "Progress indicator", "Message length",
			"Theme", "Shortcuts", "Sidebar dashboard", "Diagnostics", "Report a bug",
		})
		if err != nil || !ok {
			return nil
		}
		switch choice {
		case "Shortcuts":
			return s.runShortcutsMenu(ctx)
		case "Sidebar dashboard":
			return s.showSidebarOverlay(ctx)
		case "Surfaces":
			s.mu.Lock()
			cur := FormatSurfaces(s.cfg.Surfaces)
			s.mu.Unlock()
			in, ok, _ := ctx.Input("Surfaces (names separated by spaces, full, or none; reload required)", cur)
			if !ok {
				return nil
			}
			txt := strings.TrimSpace(fmt.Sprint(in))
			if txt == "" {
				return nil
			}
			sub := "surfaces set " + txt
			if txt == "full" || txt == "none" {
				sub = "surfaces " + txt
			}
			p := ParseSlateArgs(sub)
			if !p.OK || !p.HasSurfaces {
				ctx.Notify(SlateUsage, "error")
				return nil
			}
			s.applyPatch(ctx, map[string]any{"surfaces": toAnySlice(p.Surfaces)}, fmt.Sprintf("Slate surfaces saved: %s. Run /reload (reload required).", FormatSurfaces(p.Surfaces)))
			return nil
		case "Density":
			kind = "density"
		case "Composer metadata":
			kind = "footer"
		case "Sidebar width":
			kind = "width-menu"
		case "Focused":
			kind = "focused"
		case "PID display":
			kind = "pid"
		case "Effort border color":
			kind = "effort-border"
		case "Progress indicator":
			kind = "progress"
		case "Message length":
			kind = "message-length-menu"
		case "Theme":
			kind = "theme-menu"
		case "Diagnostics":
			kind = "diagnostics"
		case "Report a bug":
			kind = "bug"
		default:
			return nil
		}
	}

	switch kind {
	case "diagnostics":
		s.mu.Lock()
		sel := append([]string(nil), s.selected...)
		s.mu.Unlock()
		report := s.diag.Report("1.6.0", sel)
		insp := NewTextInspector("Slate diagnostics", report, func() sdk.UITheme { return ctx.UITheme() })
		if _, err := ctx.Custom(insp, sdk.RemoteOverlayOptions{Title: "Slate diagnostics", Overlay: true}); err != nil {
			ctx.Notify(report, "info")
		}
	case "surfaces":
		if !parsed.HasSurfaces {
			s.mu.Lock()
			saved := FormatSurfaces(s.cfg.Surfaces)
			active := FormatSurfaces(s.selected)
			s.mu.Unlock()
			ctx.Notify(fmt.Sprintf("Slate surfaces: %s. Active: %s. Use /slate surfaces set <names>, full, or none; changes require /reload.", saved, active), "info")
			return nil
		}
		s.applyPatch(ctx, map[string]any{"surfaces": toAnySlice(parsed.Surfaces)}, fmt.Sprintf("Slate surfaces saved: %s. Run /reload (reload required).", FormatSurfaces(parsed.Surfaces)))
	case "density":
		val := parsed.Density
		if val == "" {
			s.mu.Lock()
			cur := s.cfg.Density
			s.mu.Unlock()
			picked, ok, _ := ctx.Select("Density", []string{
				WithCurrent("Comfortable", cur == "comfortable"),
				WithCurrent("Compact", cur == "compact"),
			})
			if !ok {
				return nil
			}
			val = strings.ToLower(WithoutCurrent(fmt.Sprint(picked)))
		}
		return s.toggleDensity(ctx, val)
	case "footer":
		val := parsed.Footer
		if val == "" {
			s.mu.Lock()
			cur := s.cfg.ComposerMetadata
			s.mu.Unlock()
			picked, ok, _ := ctx.Select("Composer metadata", []string{
				WithCurrent("Standard", cur == "standard"),
				WithCurrent("Minimal", cur == "minimal"),
			})
			if !ok {
				return nil
			}
			val = strings.ToLower(WithoutCurrent(fmt.Sprint(picked)))
		}
		return s.toggleFooter(ctx, val)
	case "progress":
		val := parsed.Progress
		if val == "" {
			s.mu.Lock()
			cur := s.cfg.Progress
			s.mu.Unlock()
			opts := make([]string, len(ProgressStyles))
			for i, st := range ProgressStyles {
				opts[i] = WithCurrent(ProgressLabels[st], cur == st)
			}
			picked, ok, _ := ctx.Select("Progress indicator", opts)
			if !ok {
				return nil
			}
			lbl := WithoutCurrent(fmt.Sprint(picked))
			for _, st := range ProgressStyles {
				if ProgressLabels[st] == lbl {
					val = st
					break
				}
			}
		}
		if val != "" {
			s.applyPatch(ctx, map[string]any{"progress": val}, "Progress indicator set to "+ProgressLabels[val])
		}
	case "focused":
		return s.toggleFocused(ctx, parsed.BoolVal)
	case "pid":
		return s.togglePID(ctx, parsed.BoolVal)
	case "effort-border":
		return s.toggleEffortBorder(ctx, parsed.BoolVal)
	case "width":
		var patchVal any
		if parsed.Width != nil {
			patchVal = *parsed.Width
		}
		s.applyPatch(ctx, map[string]any{"sidebarPercent": patchVal, "focused": false}, WidthMessage(parsed.Width))
	case "width-menu":
		s.mu.Lock()
		cur := s.cfg.SidebarPercent
		s.mu.Unlock()
		opts := []string{
			WithCurrent("Default (20%, up to 40 columns)", cur == nil),
			WithCurrent("Narrow (minimum)", cur != nil && *cur == SidebarPercentNarrow),
			WithCurrent("Medium (30%)", cur != nil && *cur == SidebarPercentMedium),
			WithCurrent("Wide (40%)", cur != nil && *cur == SidebarPercentWide),
		}
		picked, ok, _ := ctx.Select("Sidebar width", opts)
		if !ok {
			return nil
		}
		k := WithoutCurrent(fmt.Sprint(picked))
		var p *int
		switch k {
		case "Narrow (minimum)":
			v := SidebarPercentNarrow
			p = &v
		case "Medium (30%)":
			v := SidebarPercentMedium
			p = &v
		case "Wide (40%)":
			v := SidebarPercentWide
			p = &v
		}
		var patchVal any
		if p != nil {
			patchVal = *p
		}
		s.applyPatch(ctx, map[string]any{"sidebarPercent": patchVal, "focused": false}, WidthMessage(p))
	case "message-length":
		var patchVal any
		if parsed.MessageLengthAll {
			patchVal = "all"
		} else if parsed.MessageLength != nil {
			patchVal = *parsed.MessageLength
		}
		s.applyPatch(ctx, map[string]any{"messageLength": patchVal}, MessageLengthMessage(parsed.MessageLength, parsed.MessageLengthAll))
	case "message-length-menu":
		opts := []string{"Default (100)", "50", "200", "All"}
		picked, ok, _ := ctx.Select("Message length", opts)
		if !ok {
			return nil
		}
		switch fmt.Sprint(picked) {
		case "Default (100)":
			s.applyPatch(ctx, map[string]any{"messageLength": nil}, MessageLengthMessage(nil, false))
		case "50":
			n := 50
			s.applyPatch(ctx, map[string]any{"messageLength": n}, MessageLengthMessage(&n, false))
		case "200":
			n := 200
			s.applyPatch(ctx, map[string]any{"messageLength": n}, MessageLengthMessage(&n, false))
		case "All":
			s.applyPatch(ctx, map[string]any{"messageLength": "all"}, MessageLengthMessage(nil, true))
		}
	case "theme-menu":
		return s.runThemePicker(ctx)
	case "bug":
		cmd, cmdArgs := platformOpenArgs(SlateIssuesURL)
		if res, err := ctx.ExecWithOptions(cmd, cmdArgs, sdk.ExecOptions{Timeout: 5000}); err != nil || res == nil || res.ExitCode != 0 {
			ctx.Notify("Open "+SlateIssuesURL, "error")
		}
	}
	return nil
}

func platformOpenArgs(target string) (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", []string{target}
	case "windows":
		return "cmd", []string{"/c", "start", "", target}
	default:
		return "xdg-open", []string{target}
	}
}
