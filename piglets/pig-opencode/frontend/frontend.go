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

	// Terminal differential renderer state (inline scrolling renderer).
	prevLines   []string
	prevWidth   int
	prevCursorR int // row index within prevLines where terminal cursor sits
	suspended   bool
	closed      bool
	stopResize  func()

	// Busy working indicator ticker.
	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}

	// Interactive UX state.
	sidebarHidden bool
	leaderPending bool

	paletteOpen  bool
	paletteQuery string
	paletteIdx   int

	form formState
}

// Compile-time check that *session implements fe.StructuredTranscriptSession.
var _ fe.StructuredTranscriptSession = (*session)(nil)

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

	// 5. Ctrl+X: start leader chord.
	if data == "\x18" || data == "\x1b[120;5u" {
		s.leaderPending = true
		s.mu.Unlock()
		return true
	}

	// 6. Ctrl+B: toggle sidebar visibility.
	if data == "\x02" || data == "\x1b[98;5u" {
		s.sidebarHidden = !s.sidebarHidden
		_ = s.paintLocked()
		s.mu.Unlock()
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

	// 8. Ctrl+T: cycle thinking effort when idle.
	if data == "\x14" || data == "\x1b[116;5u" {
		if _, working := s.findWorkingLocked(); !working {
			s.mu.Unlock()
			if s.env.Send != nil {
				s.env.Send("/thinking")
			}
			return true
		}
	}

	s.mu.Unlock()
	return false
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
	if len(s.prevLines) > 0 && s.env.Out != nil {
		moveDown := len(s.prevLines) - 1 - s.prevCursorR
		var b strings.Builder
		if moveDown > 0 {
			fmt.Fprintf(&b, "\x1b[%dB", moveDown)
		}
		b.WriteString("\r\n\x1b[?25h")
		_, _ = io.WriteString(s.env.Out, b.String())
		s.prevLines = nil
		s.prevCursorR = 0
	}
}

func (s *session) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.suspended = false
	s.prevLines = nil
	s.prevCursorR = 0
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
	if len(s.prevLines) > 0 && s.env.Out != nil {
		moveDown := len(s.prevLines) - 1 - s.prevCursorR
		var b strings.Builder
		if moveDown > 0 {
			fmt.Fprintf(&b, "\x1b[%dB", moveDown)
		}
		b.WriteString("\r\n\x1b[?25h")
		_, _ = io.WriteString(s.env.Out, b.String())
		s.prevLines = nil
		s.prevCursorR = 0
	}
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

	// Sync spinner ticker with Working node presence.
	if w, ok := s.findWorkingLocked(); ok {
		interval := w.Interval
		if interval < 80*time.Millisecond {
			interval = 100 * time.Millisecond
		}
		s.startSpinnerLocked(interval)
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

// paintLocked renders the current tree and writes a DEC 2026 synchronized
// differential update to s.env.Out.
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

	lines := s.composeFrameLocked(cols, rows)

	// Tall-transcript viewport clamping so cursor movement and live typing
	// never drift out of the terminal viewport.
	maxView := rows
	if maxView < 6 {
		maxView = 6
	}
	if len(lines) > maxView {
		lines = lines[len(lines)-maxView:]
	}

	var b strings.Builder
	// DEC 2026 synchronized update begin + hide cursor during paint.
	b.WriteString("\x1b[?2026h\x1b[?25l")

	fullRedraw := len(s.prevLines) == 0 || s.prevWidth != cols
	if fullRedraw {
		if len(s.prevLines) > 0 && s.prevCursorR > 0 {
			fmt.Fprintf(&b, "\x1b[%dA", s.prevCursorR)
		}
		b.WriteString("\r")
		for i, line := range lines {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(clipANSI(line, cols))
			b.WriteString("\x1b[K")
		}
		// Clear any trailing lines left over from a taller previous frame.
		if extra := len(s.prevLines) - len(lines); extra > 0 {
			for range extra {
				b.WriteString("\r\n\x1b[K")
			}
			fmt.Fprintf(&b, "\x1b[%dA", extra)
		}
	} else {
		// Differential update: only repaint changed lines.
		firstDiff := -1
		maxLen := len(lines)
		if len(s.prevLines) > maxLen {
			maxLen = len(s.prevLines)
		}
		for i := range maxLen {
			var prev, cur string
			if i < len(s.prevLines) {
				prev = s.prevLines[i]
			}
			if i < len(lines) {
				cur = lines[i]
			}
			if prev != cur {
				firstDiff = i
				break
			}
		}
		if firstDiff >= 0 {
			curR := s.prevCursorR
			moveTo := func(target int) {
				if target < curR {
					fmt.Fprintf(&b, "\x1b[%dA", curR-target)
				} else if target > curR {
					fmt.Fprintf(&b, "\x1b[%dB", target-curR)
				}
				curR = target
			}
			for i := firstDiff; i < len(lines); i++ {
				if i < len(s.prevLines) && s.prevLines[i] == lines[i] {
					continue
				}
				moveTo(i)
				b.WriteString("\r")
				b.WriteString(clipANSI(lines[i], cols))
				b.WriteString("\x1b[K")
			}
			if len(s.prevLines) > len(lines) {
				for i := len(lines); i < len(s.prevLines); i++ {
					moveTo(i)
					b.WriteString("\r\x1b[K")
				}
			}
			lastRow := len(lines) - 1
			if lastRow < 0 {
				lastRow = 0
			}
			moveTo(lastRow)
		}
	}

	b.WriteString("\x1b[?25h\x1b[?2026l")

	s.prevLines = append(s.prevLines[:0], lines...)
	s.prevWidth = cols
	if len(lines) > 0 {
		s.prevCursorR = len(lines) - 1
	} else {
		s.prevCursorR = 0
	}

	_, err := io.WriteString(s.env.Out, b.String())
	return err
}
