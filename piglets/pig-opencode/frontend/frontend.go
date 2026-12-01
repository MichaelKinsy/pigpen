// Package frontend is pig-opencode's native OpenCode TUI frontend slot member (D91).
//
// It implements PiG's extensions/sdk/frontend.Frontend contract and renders
// the interactive session in OpenCode v2.4.3's visual language:
//   - Splash / Home screen with the 4-row `open code` block logo with shadow-glyph
//     substitution, centered cleanly above the OpenCode prompt box.
//   - Left-accented prompt box (`┃` in Secondary/Build, Accent/Plan, Primary/Shell)
//     over a BackgroundElement panel with bottom half-cell lip (`╹` + `▀`),
//     inside-prompt `[Build]`/`[Plan]` + model/provider footer, and below-prompt
//     keybind/status hint row.
//   - Side-by-side 38-col right sidebar on wide terminals (cols >= 120) showing
//     Session Title, Context usage, Todo list, Modified Files, and MCP status.
//   - OpenCode inline and block tool cards (`→ Read`, `✱ Glob`, `✱ Grep`,
//     `$ <cmd>`, `← Edit`, `# Wrote`, `← Patch`, `? Question`, `✓ Subagent`,
//     `→ Skill`, `% WebFetch`, `◈ WebSearch`, `⚡ CodeMode`, `# Todos`).
//   - PiG v0.9.0 D91 StructuredTranscriptSession (`AssistantTurn`, `Toast`, `FormCard`).
//   - Native interactive keybinds: `Ctrl+P` Command Palette, `Shift+Tab` / empty `Tab`
//     agent cycling, `Ctrl+X` leader chords, `Ctrl+B` sidebar toggle, `Ctrl+T` thinking.
//   - Differential DEC 2026 synchronized rendering with tall-transcript viewport
//     clamping so cursor movement and live typing never flicker.
package frontend

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

const (
	appDisplayVersion = "pig-opencode v0.2.0 (v2.4.3)"
	sidebarMinCols    = 120
	sidebarWidth      = 38
)

// Frontend is the member's factory, the symbol the Piglet build registers.
func Frontend() fe.Frontend {
	return &opencodeFrontend{}
}

type opencodeFrontend struct{}

func (f *opencodeFrontend) Open(env fe.Env) (fe.Session, error) {
	if env.Getenv != nil && env.Getenv("PIG_OPENCODE_STOCK_TUI") == "1" {
		return nil, nil
	}
	cols := env.Columns
	rows := 24
	if c, r, ok := queryTerminalSize(); ok {
		if c > 0 {
			cols = c
		}
		if r > 0 {
			rows = r
		}
	}
	if cols <= 0 {
		cols = 80
	}
	themeName := "opencode"
	if env.Getenv != nil {
		if v := strings.TrimSpace(env.Getenv("OPENCODE_THEME")); v != "" {
			themeName = v
		}
	}
	s := &session{
		env:       env,
		cols:      cols,
		rows:      rows,
		theme:     ResolveTheme(themeName),
		mainNodes: make([]treeNode, 0, 16),
		dockNodes: make([]treeNode, 0, 6),
		overlays:  make([]treeNode, 0, 2),
	}
	s.enterAltScreenLocked()
	s.stopResize = watchResize(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.suspended {
			return
		}
		if c, r, ok := queryTerminalSize(); ok {
			changed := c != s.cols || r != s.rows
			s.cols = c
			s.rows = r
			if changed && len(s.prevLines) > 0 {
				s.prevLines = nil
				_ = s.paintLocked()
			}
		}
	})
	return s, nil
}

type treeNode struct {
	id   string
	node fe.Node
}

type paletteItem struct {
	Command     string
	Description string
}

var defaultPaletteItems = []paletteItem{
	{Command: "/agents", Description: "Switch or inspect active agent"},
	{Command: "/build", Description: "Switch to Build agent"},
	{Command: "/plan", Description: "Switch to Plan agent"},
	{Command: "/themes", Description: "Change OpenCode color theme"},
	{Command: "/models", Description: "Select model and provider"},
	{Command: "/status", Description: "Show session status and diagnostics"},
	{Command: "/diff", Description: "Inspect modified files diff"},
	{Command: "/undo", Description: "Undo last agent turn"},
	{Command: "/redo", Description: "Redo previously undone turn"},
	{Command: "/copy", Description: "Copy last assistant response"},
	{Command: "/export", Description: "Export session transcript"},
	{Command: "/find", Description: "Search session history"},
	{Command: "/sessions", Description: "Browse or switch sessions"},
	{Command: "/new", Description: "Start a new session"},
	{Command: "/compact", Description: "Compact conversation context"},
	{Command: "/mcps", Description: "Manage MCP servers"},
	{Command: "/skills", Description: "List available skills"},
	{Command: "/thinking", Description: "Cycle thinking effort level"},
	{Command: "/btw", Description: "Ask a side question without polluting context"},
	{Command: "/cd", Description: "Change working directory"},
	{Command: "/clear", Description: "Clear current session view"},
	{Command: "/connect", Description: "Connect an AI provider"},
	{Command: "/editor", Description: "Open prompt in external editor"},
	{Command: "/highlights", Description: "Toggle syntax highlights"},
	{Command: "/open", Description: "Open file or workspace item"},
	{Command: "/plugins", Description: "Manage installed plugins"},
	{Command: "/rename", Description: "Rename current session"},
	{Command: "/speed", Description: "Toggle fast / speed mode"},
	{Command: "/stats", Description: "Show session token and cost statistics"},
	{Command: "/timeline", Description: "Jump to a turn in the session timeline"},
	{Command: "/usage", Description: "Show token and billing usage"},
	{Command: "/worktrees", Description: "Manage git worktrees"},
	{Command: "/debug", Description: "Show debug diagnostics"},
	{Command: "/help", Description: "Show available commands and shortcuts"},
	{Command: "/exit", Description: "Exit OpenCode session"},
}

type formState struct {
	formID     string
	fieldIdx   int
	optIdx     int
	multiCheck map[string]map[string]bool // fieldID -> optionValue -> checked
	singlePick map[string]string          // fieldID -> optionValue
}

type session struct {
	mu sync.Mutex

	env   fe.Env
	cols  int
	rows  int
	theme ThemePalette

	mainNodes []treeNode
	dockNodes []treeNode
	overlays  []treeNode

	// Fullscreen alternate-screen differential renderer state.
	prevLines   []string
	prevWidth   int
	prevHeight  int
	inAltScr    bool
	suspended   bool
	closed      bool
	stopResize  func()
	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}

	// Interactive UX state.
	sidebarHidden   bool
	leaderPending   bool
	detailsExpanded bool
	scrollOffset    int
	maxScroll       int

	paletteOpen  bool
	paletteQuery string
	paletteIdx   int

	form formState
}

// Compile-time checks for D91 StructuredTranscriptSession and ScreenSession.
var (
	_ fe.StructuredTranscriptSession = (*session)(nil)
	_ fe.ScreenSession               = (*session)(nil)
)

func (s *session) Screen() (fe.Screen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended {
		return fe.Screen{}, false
	}
	cols, rows := s.cols, s.rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return fe.Screen{Columns: cols, Rows: rows}, true
}

func (s *session) enterAltScreenLocked() {
	if s.inAltScr || s.env.Out == nil {
		return
	}
	_, _ = io.WriteString(s.env.Out, "\x1b[?1049h\x1b[2J\x1b[H")
	s.inAltScr = true
}

func (s *session) leaveAltScreenLocked() {
	if !s.inAltScr || s.env.Out == nil {
		return
	}
	_, _ = io.WriteString(s.env.Out, "\x1b[?25h\x1b[?1049l")
	s.inAltScr = false
}

func (s *session) StructuredTranscript() fe.StructuredTranscriptOptions {
	return fe.StructuredTranscriptOptions{
		Toasts:         true,
		AssistantTurns: true,
		FormCards:      true,
	}
}

func (s *session) InputReady() {}

func (s *session) Columns() (main, dock int) {
	// Return (0, 0) so PiG uses the live terminal width on every frame.
	return 0, 0
}

func isTerminalQueryResponse(data string) bool {
	if data == "" {
		return false
	}
	// OSC 10 / 11 / 4 color query replies: \x1b]10;... \x1b]11;... \x1b]4;...
	if strings.HasPrefix(data, "\x1b]10;") || strings.HasPrefix(data, "\x1b]11;") || strings.HasPrefix(data, "\x1b]4;") {
		return true
	}
	// DA1 reply: \x1b[?...c
	if strings.HasPrefix(data, "\x1b[?") && strings.HasSuffix(data, "c") {
		return true
	}
	// Light/dark mode report: \x1b[?997;1n or \x1b[?997;2n
	if strings.HasPrefix(data, "\x1b[?997;") && strings.HasSuffix(data, "n") {
		return true
	}
	return false
}

func (s *session) HandleInput(data string) bool {
	if isTerminalQueryResponse(data) {
		return false
	}

	s.mu.Lock()
	if s.closed || s.suspended {
		s.mu.Unlock()
		return false
	}

	// Never hijack active PiG Selector, Settings, or Overlay modals.
	if _, ok := s.findSelectorLocked(); ok {
		s.leaderPending = false
		s.mu.Unlock()
		return false
	}
	if _, ok := s.findSettingsLocked(); ok {
		s.leaderPending = false
		s.mu.Unlock()
		return false
	}
	if len(s.overlays) > 0 {
		s.leaderPending = false
		s.mu.Unlock()
		return false
	}

	// 1. Command Palette modal (Ctrl+P).
	if s.paletteOpen {
		handled, sendCmd := s.handlePaletteInputLocked(data)
		if handled {
			_ = s.paintLocked()
		}
		s.mu.Unlock()
		if sendCmd != "" && s.env.Send != nil {
			s.env.Send(sendCmd)
		}
		return handled
	}

	// 2. Active inline FormCard in RegionMain.
	if card, ok := s.findFormCardLocked(); ok {
		handled, submit := s.handleFormCardInputLocked(card, data)
		if handled {
			_ = s.paintLocked()
		}
		s.mu.Unlock()
		if submit != nil && s.env.SubmitForm != nil {
			s.env.SubmitForm(*submit)
		}
		return handled
	}

	// 3. Leader chord second key (after Ctrl+X).
	if s.leaderPending {
		s.leaderPending = false
		var sendCmd string
		var prefill string
		repainted := false
		switch data {
		case "b", "B":
			s.sidebarHidden = !s.sidebarHidden
			_ = s.paintLocked()
			repainted = true
		case "n", "N":
			sendCmd = "/new"
		case "u", "U":
			sendCmd = "/undo"
		case "r", "R":
			sendCmd = "/redo"
		case "y", "Y":
			sendCmd = "/copy"
		case "x", "X":
			sendCmd = "/export"
		case "f", "F":
			prefill = "/find "
		case "c", "C":
			sendCmd = "/compact"
		case "a", "A":
			sendCmd = "/agents"
		case "e", "E":
			sendCmd = "/editor"
		case "g", "G":
			sendCmd = "/timeline"
		case "l", "L":
			sendCmd = "/sessions"
		case "m", "M":
			sendCmd = "/models"
		case "t", "T":
			sendCmd = "/themes"
		default:
			// Unrecognized leader key: cancel leader cleanly.
			s.mu.Unlock()
			return true
		}
		var edLen int
		if prefill != "" {
			if ed, hasEd := s.findEditorLocked(); hasEd {
				edLen = utf16Len(ed.Text)
			}
		}
		s.mu.Unlock()
		if sendCmd != "" && s.env.Send != nil {
			s.env.Send(sendCmd)
		} else if prefill != "" && s.env.Edit != nil {
			s.env.Edit(fe.Edit{From: 0, To: edLen, Text: prefill, Cursor: utf16Len(prefill), Len: edLen})
		}
		_ = repainted
		return true
	}

	// 4. Ctrl+P: open Command Palette.
	if data == "\x10" || data == "\x1b[112;5u" {
		s.paletteOpen = true
		s.paletteQuery = ""
		s.paletteIdx = 0
		_ = s.paintLocked()
		s.mu.Unlock()
		return true
	}
	// 4b. Ctrl+T: cycle thinking/reasoning variant when idle (handled natively so it
	// never conflicts with PiG's built-in ctrl+t binding).
	if data == "\x14" || data == "\x1b[116;5u" {
		if _, working := s.findWorkingLocked(); !working {
			s.mu.Unlock()
			if s.env.Send != nil {
				s.env.Send("/thinking")
			}
			return true
		}
		s.mu.Unlock()
		return false
	}

	// 4c. Ctrl+E: toggle collapsed tool & thought group details.
	if data == "\x05" || data == "\x1b[101;5u" {
		if s.hasConversationLocked() {
			s.detailsExpanded = !s.detailsExpanded
			_ = s.paintLocked()
			s.mu.Unlock()
			return true
		}
	}

	// 4d. Transcript scrolling: PgUp/PgDn, Shift+Up/Shift+Down, Ctrl+U (empty editor),
	// End (when scrolled up + empty editor), and SGR/X10 mouse wheel events.
	if s.hasConversationLocked() {
		if delta, jumpBottom, ok := s.parseScrollInputLocked(data); ok {
			if jumpBottom {
				s.scrollOffset = 0
			} else {
				s.scrollOffset += delta
				if s.scrollOffset < 0 {
					s.scrollOffset = 0
				}
				if s.scrollOffset > s.maxScroll {
					s.scrollOffset = s.maxScroll
				}
			}
			_ = s.paintLocked()
			s.mu.Unlock()
			return true
		}
	}
	// 5. Ctrl+X: start leader chord.
	if data == "\x18" || data == "\x1b[120;5u" {
		s.leaderPending = true
		s.mu.Unlock()
		return true
	}
	// 6. Ctrl+B: background active tool when working, otherwise toggle sidebar visibility.
	if data == "\x02" || data == "\x1b[98;5u" {
		if _, working := s.findWorkingLocked(); working {
			s.mu.Unlock()
			if s.env.Send != nil {
				s.env.Send("/background")
			}
			return true
		}
		s.sidebarHidden = !s.sidebarHidden
		_ = s.paintLocked()
		s.mu.Unlock()
		return true
	}

	// 6b. Ctrl+O: open file/workspace picker.
	if data == "\x0f" || data == "\x1b[111;5u" {
		s.mu.Unlock()
		if s.env.Send != nil {
			s.env.Send("/open")
		}
		return true
	}

	// 6c. F2: cycle recent model.
	if data == "\x1bOQ" || data == "\x1b[1;1Q" || data == "\x1b[12~" {
		s.mu.Unlock()
		if s.env.Send != nil {
			s.env.Send("/models --recent")
		}
		return true
	}

	// 7. Shift+Tab (always) or bare Tab (ONLY when editor is empty and no autocomplete dock is visible).
	isShiftTab := data == "\x1b[Z" || data == "\x1b[9;2u"
	isBareTab := data == "\t" || data == "\x1b[9u"
	if isShiftTab || isBareTab {
		if isBareTab {
			ed, hasEd := s.findEditorLocked()
			if hasEd && ed.Text != "" {
				s.mu.Unlock()
				return false
			}
			if _, hasAC := s.findDockBelowLocked(); hasAC {
				s.mu.Unlock()
				return false
			}
		}
		st := s.parseStatusesLocked()
		cmd := "/plan"
		if strings.EqualFold(st.agent, "Plan") {
			cmd = "/build"
		}
		s.mu.Unlock()
		if s.env.Send != nil {
			s.env.Send(cmd)
		}
		return true
	}

	s.mu.Unlock()
	return false
}

// parseScrollInputLocked recognizes transcript scroll keys and mouse wheel events.
// Positive delta scrolls UP (into history); negative delta scrolls DOWN (toward latest).
func (s *session) parseScrollInputLocked(data string) (delta int, jumpBottom bool, ok bool) {
	halfPage := s.rows / 2
	if halfPage < 1 {
		halfPage = 1
	}
	editorEmpty := true
	if ed, hasEd := s.findEditorLocked(); hasEd && ed.Text != "" {
		editorEmpty = false
	}

	switch data {
	case "\x1b[5~", "\x1b[1;2A": // PgUp, Shift+Up
		return halfPage, false, true
	case "\x1b[6~", "\x1b[1;2B": // PgDn, Shift+Down
		return -halfPage, false, true
	case "\x15", "\x1b[117;5u": // Ctrl+U when editor empty and transcript scrollable
		if editorEmpty && s.maxScroll > 0 {
			return halfPage, false, true
		}
		return 0, false, false
	case "\x1b[F", "\x1b[4~", "\x1bOF": // End when scrolled up and editor empty
		if editorEmpty && s.scrollOffset > 0 {
			return 0, true, true
		}
		return 0, false, false
	}

	// SGR mouse wheel: \x1b[<64;x;yM (wheel up) / \x1b[<65;x;yM (wheel down).
	if strings.HasPrefix(data, "\x1b[<") && (strings.HasSuffix(data, "M") || strings.HasSuffix(data, "m")) {
		body := data[3 : len(data)-1]
		if semi := strings.IndexByte(body, ';'); semi > 0 {
			switch body[:semi] {
			case "64":
				return 3, false, true
			case "65":
				return -3, false, true
			}
		}
	}

	// Legacy X10 mouse wheel: \x1b[M<cb><cx><cy> where cb=96 (wheel up) or 97 (wheel down).
	if len(data) == 6 && strings.HasPrefix(data, "\x1b[M") {
		switch data[3] {
		case 96:
			return 3, false, true
		case 97:
			return -3, false, true
		}
	}
	return 0, false, false
}

func (s *session) filteredPaletteItemsLocked() []paletteItem {
	q := strings.ToLower(strings.TrimSpace(s.paletteQuery))
	if q == "" {
		return defaultPaletteItems
	}
	out := make([]paletteItem, 0, len(defaultPaletteItems))
	for _, it := range defaultPaletteItems {
		if strings.Contains(strings.ToLower(it.Command), q) || strings.Contains(strings.ToLower(it.Description), q) {
			out = append(out, it)
		}
	}
	return out
}

func (s *session) handlePaletteInputLocked(data string) (handled bool, sendCmd string) {
	items := s.filteredPaletteItemsLocked()
	switch data {
	case "\x1b", "\x10", "\x1b[112;5u", "\x03": // Esc, Ctrl+P, Ctrl+C
		s.paletteOpen = false
		s.paletteQuery = ""
		s.paletteIdx = 0
		return true, ""
	case "\x1b[A", "\x10p": // Up
		if len(items) > 0 {
			s.paletteIdx--
			if s.paletteIdx < 0 {
				s.paletteIdx = len(items) - 1
			}
		}
		return true, ""
	case "\x1b[B": // Down
		if len(items) > 0 {
			s.paletteIdx = (s.paletteIdx + 1) % len(items)
		}
		return true, ""
	case "\r", "\n": // Enter
		if len(items) > 0 {
			idx := s.paletteIdx
			if idx < 0 || idx >= len(items) {
				idx = 0
			}
			sendCmd = items[idx].Command
		}
		s.paletteOpen = false
		s.paletteQuery = ""
		s.paletteIdx = 0
		return true, sendCmd
	case "\x7f", "\b": // Backspace
		if len(s.paletteQuery) > 0 {
			rs := []rune(s.paletteQuery)
			s.paletteQuery = string(rs[:len(rs)-1])
			s.paletteIdx = 0
		}
		return true, ""
	default:
		// Printable single/multi-char text appends to filter query.
		if len(data) > 0 && data[0] >= 0x20 && data[0] != 0x7f && !strings.HasPrefix(data, "\x1b") {
			s.paletteQuery += data
			s.paletteIdx = 0
			return true, ""
		}
		return true, ""
	}
}

func flattenFormFields(card fe.FormCard) []fe.FormField {
	var fields []fe.FormField
	for _, sec := range card.Sections {
		fields = append(fields, sec.Fields...)
	}
	return fields
}

func (s *session) ensureFormStateLocked(card fe.FormCard) {
	if s.form.formID == card.FormID {
		return
	}
	s.form = formState{
		formID:     card.FormID,
		fieldIdx:   0,
		optIdx:     0,
		multiCheck: make(map[string]map[string]bool),
		singlePick: make(map[string]string),
	}
	for _, f := range flattenFormFields(card) {
		switch strings.ToLower(f.Kind) {
		case "checkbox":
			m := make(map[string]bool)
			switch def := f.Default.(type) {
			case []string:
				for _, v := range def {
					m[v] = true
				}
			case []any:
				for _, v := range def {
					if str, ok := v.(string); ok {
						m[str] = true
					}
				}
			}
			s.form.multiCheck[f.ID] = m
		default:
			if str, ok := f.Default.(string); ok && str != "" {
				s.form.singlePick[f.ID] = str
			} else if len(f.Options) > 0 {
				s.form.singlePick[f.ID] = f.Options[0].Value
			}
		}
	}
}

func (s *session) handleFormCardInputLocked(card fe.FormCard, data string) (bool, *fe.FormSubmit) {
	s.ensureFormStateLocked(card)
	fields := flattenFormFields(card)
	if len(fields) == 0 {
		switch data {
		case "\r", "\n":
			return true, &fe.FormSubmit{FormID: card.FormID, Submitted: true, Values: map[string]any{}}
		case "\x1b":
			return true, &fe.FormSubmit{FormID: card.FormID, Submitted: false}
		default:
			return false, nil
		}
	}
	if s.form.fieldIdx < 0 || s.form.fieldIdx >= len(fields) {
		s.form.fieldIdx = 0
	}
	f := fields[s.form.fieldIdx]
	isMulti := strings.EqualFold(f.Kind, "checkbox")
	optCount := len(f.Options)

	switch data {
	case "\x1b": // Esc -> cancel
		return true, &fe.FormSubmit{FormID: card.FormID, Submitted: false}
	case "\x1b[A": // Up
		if optCount > 0 {
			s.form.optIdx--
			if s.form.optIdx < 0 {
				s.form.optIdx = optCount - 1
			}
			if !isMulti {
				s.form.singlePick[f.ID] = f.Options[s.form.optIdx].Value
			}
		}
		return true, nil
	case "\x1b[B": // Down
		if optCount > 0 {
			s.form.optIdx = (s.form.optIdx + 1) % optCount
			if !isMulti {
				s.form.singlePick[f.ID] = f.Options[s.form.optIdx].Value
			}
		}
		return true, nil
	case " ": // Space -> toggle checkbox or select radio
		if optCount > 0 {
			idx := s.form.optIdx
			if idx < 0 || idx >= optCount {
				idx = 0
			}
			val := f.Options[idx].Value
			if isMulti {
				if s.form.multiCheck[f.ID] == nil {
					s.form.multiCheck[f.ID] = make(map[string]bool)
				}
				s.form.multiCheck[f.ID][val] = !s.form.multiCheck[f.ID][val]
			} else {
				s.form.singlePick[f.ID] = val
			}
		}
		return true, nil
	case "\r", "\n": // Enter -> submit
		if optCount > 0 && !isMulti {
			idx := s.form.optIdx
			if idx >= 0 && idx < optCount {
				s.form.singlePick[f.ID] = f.Options[idx].Value
			}
		}
		values := make(map[string]any, len(fields))
		for _, fld := range fields {
			if strings.EqualFold(fld.Kind, "checkbox") {
				var picked []string
				m := s.form.multiCheck[fld.ID]
				for _, opt := range fld.Options {
					if m[opt.Value] {
						picked = append(picked, opt.Value)
					}
				}
				values[fld.ID] = picked
			} else {
				values[fld.ID] = s.form.singlePick[fld.ID]
			}
		}
		return true, &fe.FormSubmit{FormID: card.FormID, Submitted: true, Values: values}
	default:
		// Digit 1-9 quick-pick option.
		if len(data) == 1 && data[0] >= '1' && data[0] <= '9' && optCount > 0 {
			idx := int(data[0] - '1')
			if idx < optCount {
				s.form.optIdx = idx
				val := f.Options[idx].Value
				if isMulti {
					if s.form.multiCheck[f.ID] == nil {
						s.form.multiCheck[f.ID] = make(map[string]bool)
					}
					s.form.multiCheck[f.ID][val] = !s.form.multiCheck[f.ID][val]
				} else {
					s.form.singlePick[f.ID] = val
				}
				return true, nil
			}
		}
		return false, nil
	}
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}
func (s *session) Suspend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopSpinnerLocked()
	s.suspended = true
	s.leaveAltScreenLocked()
	s.prevLines = nil
}

func (s *session) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.suspended = false
	s.prevLines = nil
	s.enterAltScreenLocked()
	_ = s.paintLocked()
}

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.stopResize != nil {
		s.stopResize()
		s.stopResize = nil
	}
	s.stopSpinnerLocked()
	s.leaveAltScreenLocked()
	s.prevLines = nil
	return nil
}
func (s *session) Apply(frame fe.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if frame.Theme != nil {
		if frame.Theme.Name != "" {
			if t, ok := builtinThemes[strings.ToLower(strings.TrimSpace(frame.Theme.Name))]; ok {
				s.theme = t
			} else if !frame.Theme.Dark {
				s.theme = ResolveTheme("opencode-light")
			}
		}
	}
	for _, op := range frame.Ops {
		s.applyOpLocked(op)
	}
	// Check if extension status specifies a theme override (opencode:theme=<name>).
	if st := s.parseStatusesLocked(); st.theme != "" {
		s.theme = ResolveTheme(st.theme)
	}

	// Sync Knight Rider sliding-bar spinner ticker with Working node presence
	// (matching OpenCode v2.4.3 prompt/index.tsx interval={40}ms).
	if _, ok := s.findWorkingLocked(); ok {
		s.startSpinnerLocked(40 * time.Millisecond)
	} else {
		s.stopSpinnerLocked()
	}

	if s.suspended {
		return nil
	}
	return s.paintLocked()
}

func (s *session) regionSlicePtr(region fe.Region) *[]treeNode {
	switch region {
	case fe.RegionMain:
		return &s.mainNodes
	case fe.RegionDock:
		return &s.dockNodes
	case fe.RegionOverlay:
		return &s.overlays
	default:
		return nil
	}
}

func (s *session) applyOpLocked(op fe.Op) {
	listPtr := s.regionSlicePtr(op.Region)
	if listPtr == nil {
		return
	}
	list := *listPtr
	switch op.Kind {
	case fe.Insert:
		idx := op.Index
		if idx < 0 {
			idx = 0
		}
		if idx > len(list) {
			idx = len(list)
		}
		list = append(list, treeNode{})
		copy(list[idx+1:], list[idx:])
		list[idx] = treeNode{id: op.ID, node: op.Node}
		*listPtr = list
		if op.Region == fe.RegionMain {
			if md, ok := op.Node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
				s.scrollOffset = 0
			}
		}
	case fe.Update:
		for i := range list {
			if list[i].id == op.ID {
				list[i].node = op.Node
				return
			}
		}
		// Fallback: insert if not found.
		*listPtr = append(list, treeNode{id: op.ID, node: op.Node})
	case fe.Remove:
		for i := range list {
			if list[i].id == op.ID {
				list = append(list[:i], list[i+1:]...)
				*listPtr = list
				return
			}
		}
	}
}

func (s *session) findWorkingLocked() (fe.Working, bool) {
	for _, n := range s.dockNodes {
		if w, ok := n.node.(fe.Working); ok {
			return w, true
		}
	}
	return fe.Working{}, false
}

func (s *session) startSpinnerLocked(interval time.Duration) {
	if s.spinRunning {
		return
	}
	s.spinRunning = true
	cancel := make(chan struct{})
	s.spinCancel = cancel
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-cancel:
				return
			case <-ticker.C:
				s.mu.Lock()
				if s.closed || s.suspended || !s.spinRunning {
					s.mu.Unlock()
					return
				}
				s.spinFrame++
				_ = s.paintLocked()
				s.mu.Unlock()
			}
		}
	}()
}

func (s *session) stopSpinnerLocked() {
	if !s.spinRunning {
		return
	}
	s.spinRunning = false
	if s.spinCancel != nil {
		close(s.spinCancel)
		s.spinCancel = nil
	}
}

// paintLocked renders the current tree to the full alternate-screen viewport
// using DEC 2026 synchronized updates and row-level differential painting.
func (s *session) paintLocked() error {
	if s.env.Out == nil {
		return nil
	}
	cols := s.cols
	if cols <= 0 {
		cols = 80
	}
	rows := s.rows
	if rows <= 0 {
		rows = 24
	}

	s.enterAltScreenLocked()

	lines := s.composeFrameLocked(cols, rows)
	if len(lines) > rows {
		lines = lines[len(lines)-rows:]
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	painted := make([]string, rows)
	for i, line := range lines {
		painted[i] = paintRowOnBg(line, s.theme.Background, cols)
	}

	var b strings.Builder
	// DEC 2026 synchronized update begin + hide cursor during paint.
	b.WriteString("\x1b[?2026h\x1b[?25l")

	fullRedraw := len(s.prevLines) != rows || s.prevWidth != cols || s.prevHeight != rows
	if fullRedraw {
		b.WriteString("\x1b[2J\x1b[H")
		for i, line := range painted {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(line)
		}
	} else {
		for i, line := range painted {
			if s.prevLines[i] == line {
				continue
			}
			fmt.Fprintf(&b, "\x1b[%d;1H", i+1)
			b.WriteString(line)
		}
	}

	// Keep cursor cleanly tucked on final row while rendering inverse-video
	// editor cursor inline inside the prompt box.
	b.WriteString("\x1b[?25l\x1b[?2026l")

	s.prevLines = append(s.prevLines[:0], painted...)
	s.prevWidth = cols
	s.prevHeight = rows

	_, err := io.WriteString(s.env.Out, b.String())
	return err
}
