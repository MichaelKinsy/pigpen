// Package frontend is pig-hermes's native Hermes TUI frontend slot member
// (inherited automatically by oh-my-hermes-pig via extends:).
//
// It implements PiG's extensions/sdk/frontend.Frontend contract (D91) and
// renders the interactive session in Hermes Agent's real ui-tui visual language:
//   - Floating double-bordered FloatBox (╔═══╗ / ║ ... ║ / ╚═══╝) ABOVE the
//     composer for slash-command and @-file autocomplete suggestions (up to 16
//     rows, 2-column aligned name + description, active selection chip).
//   - Borderless Hermes `❯ ` prompt composer (with `$ ` in shell mode and
//     placeholder hint when empty).
//   - Single-line Hermes StatusRule (`─ status │ model │ ctx bar │ cwd`)
//     anchored above the composer.
//   - Double-bordered FloatBox rendering for /model, /settings, selectors,
//     confirm dialogs, and overlays.
//   - Hermes-styled transcript (user prompt rows, assistant markdown, thinking
//     blocks, and compact `┊ ` tool cards).
package frontend

import (
	"io"
	"strings"
	"sync"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// Frontend is the member's factory, the symbol the Piglet build registers.
func Frontend() fe.Frontend {
	return &hermesFrontend{}
}

type hermesFrontend struct{}

func (f *hermesFrontend) Open(env fe.Env) (fe.Session, error) {
	if env.Getenv != nil && env.Getenv("PIG_HERMES_STOCK_TUI") == "1" {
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
	s := &session{
		env:       env,
		cols:      cols,
		rows:      rows,
		theme:     defaultPalette(),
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
	theme palette

	mainNodes []treeNode
	dockNodes []treeNode
	overlays  []treeNode

	// Fullscreen alternate-screen differential renderer state.
	prevLines  []string
	prevWidth  int
	prevHeight int
	inAltScr   bool
	suspended  bool
	closed     bool
	stopResize func()

	// Transcript viewport scroll state (lines scrolled up from bottom).
	scrollOffset int
	maxScroll    int

	// Active inline FormCard interaction state.
	form formState

	// Busy working indicator ticker.
	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}
}

// Compile-time checks for D91 ScreenSession and StructuredTranscriptSession.
var (
	_ fe.ScreenSession               = (*session)(nil)
	_ fe.StructuredTranscriptSession = (*session)(nil)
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

func (s *session) StructuredTranscript() fe.StructuredTranscriptOptions {
	return fe.StructuredTranscriptOptions{
		Toasts:         true,
		AssistantTurns: true,
		FormCards:      true,
	}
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

func (s *session) InputReady() {}

func (s *session) Columns() (main, dock int) {
	// Returning (0, 0) tells PiG's TuiSurface to use the live terminal width on
	// every frame so resize events automatically reflow main and dock regions.
	return 0, 0
}

func isTerminalQueryResponse(data string) bool {
	if data == "" {
		return false
	}
	if strings.HasPrefix(data, "\x1b]10;") || strings.HasPrefix(data, "\x1b]11;") || strings.HasPrefix(data, "\x1b]4;") {
		return true
	}
	if strings.HasPrefix(data, "\x1b[?") && strings.HasSuffix(data, "c") {
		return true
	}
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
		s.mu.Unlock()
		return false
	}
	if _, ok := s.findSettingsLocked(); ok {
		s.mu.Unlock()
		return false
	}
	if len(s.overlays) > 0 {
		s.mu.Unlock()
		return false
	}

	// Handle active inline FormCard navigation/submission when present.
	if card, ok := s.findActiveFormCardLocked(); ok {
		if handled, submit := s.handleFormInputLocked(card, data); handled {
			_ = s.paintLocked()
			s.mu.Unlock()
			if submit != nil && s.env.SubmitForm != nil {
				s.env.SubmitForm(*submit)
			}
			return true
		}
	}

	// Transcript scrolling: PgUp/PgDn, Shift+Up/Shift+Down, End (when scrolled & editor empty),
	// and SGR/X10 mouse wheel events.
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
		if s.maxScroll > 0 || s.scrollOffset > 0 {
			return halfPage, false, true
		}
		return 0, false, false
	case "\x1b[6~", "\x1b[1;2B": // PgDn, Shift+Down
		if s.maxScroll > 0 || s.scrollOffset > 0 {
			return -halfPage, false, true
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
		s.theme = paletteFromTheme(frame.Theme)
	}
	for _, op := range frame.Ops {
		s.applyOpLocked(op)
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
	if !s.suspended {
		return s.paintLocked()
	}
	return nil
}

func (s *session) applyOpLocked(op fe.Op) {
	var target *[]treeNode
	switch op.Region {
	case fe.RegionMain:
		target = &s.mainNodes
	case fe.RegionDock:
		target = &s.dockNodes
	case fe.RegionOverlay:
		target = &s.overlays
	default:
		return
	}
	list := *target
	switch op.Kind {
	case fe.Insert:
		idx := op.Index
		if idx < 0 {
			idx = 0
		}
		if idx > len(list) {
			idx = len(list)
		}
		entry := treeNode{id: op.ID, node: op.Node}
		list = append(list, treeNode{})
		copy(list[idx+1:], list[idx:])
		list[idx] = entry
		if op.Region == fe.RegionMain {
			if md, ok := op.Node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
				s.scrollOffset = 0
			}
		}
	case fe.Update:
		if op.Index >= 0 && op.Index < len(list) && list[op.Index].id == op.ID {
			list[op.Index].node = op.Node
		} else {
			for i := range list {
				if list[i].id == op.ID {
					list[i].node = op.Node
					break
				}
			}
		}
	case fe.Remove:
		if op.Index >= 0 && op.Index < len(list) && list[op.Index].id == op.ID {
			list = append(list[:op.Index], list[op.Index+1:]...)
		} else {
			for i := range list {
				if list[i].id == op.ID {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
		}
	}
	*target = list
}

func (s *session) findWorkingLocked() (fe.Working, bool) {
	for _, n := range s.dockNodes {
		if w, ok := n.node.(fe.Working); ok {
			return w, true
		}
	}
	return fe.Working{}, false
}

func (s *session) findEditorLocked() (fe.Editor, bool) {
	for _, n := range s.dockNodes {
		if ed, ok := n.node.(fe.Editor); ok {
			return ed, true
		}
	}
	return fe.Editor{}, false
}

func (s *session) findSelectorLocked() (fe.Selector, bool) {
	for _, n := range s.dockNodes {
		if sel, ok := n.node.(fe.Selector); ok {
			return sel, true
		}
	}
	return fe.Selector{}, false
}

func (s *session) findSettingsLocked() (fe.Settings, bool) {
	for _, n := range s.dockNodes {
		if st, ok := n.node.(fe.Settings); ok {
			return st, true
		}
	}
	return fe.Settings{}, false
}

func (s *session) findActiveFormCardLocked() (fe.FormCard, bool) {
	for i := len(s.mainNodes) - 1; i >= 0; i-- {
		if fc, ok := s.mainNodes[i].node.(fe.FormCard); ok {
			return fc, true
		}
	}
	return fe.FormCard{}, false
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
		multiCheck: make(map[string]map[string]bool),
		singlePick: make(map[string]string),
	}
	for _, f := range flattenFormFields(card) {
		if strings.EqualFold(f.Kind, "checkbox") {
			s.form.multiCheck[f.ID] = make(map[string]bool)
		} else if len(f.Options) > 0 {
			if def, ok := f.Default.(string); ok && def != "" {
				s.form.singlePick[f.ID] = def
			} else {
				s.form.singlePick[f.ID] = f.Options[0].Value
			}
		}
	}
}

func (s *session) handleFormInputLocked(card fe.FormCard, data string) (bool, *fe.FormSubmit) {
	s.ensureFormStateLocked(card)
	fields := flattenFormFields(card)
	if len(fields) == 0 {
		return false, nil
	}
	if s.form.fieldIdx >= len(fields) {
		s.form.fieldIdx = 0
	}
	f := fields[s.form.fieldIdx]
	switch data {
	case "\x1b": // Esc cancels form
		return true, &fe.FormSubmit{FormID: card.FormID, Submitted: false}
	case "\x1b[A", "k": // Up
		if s.form.optIdx > 0 {
			s.form.optIdx--
		}
		return true, nil
	case "\x1b[B", "j": // Down
		if s.form.optIdx+1 < len(f.Options) {
			s.form.optIdx++
		}
		return true, nil
	case " ": // Toggle checkbox or select radio
		if s.form.optIdx >= 0 && s.form.optIdx < len(f.Options) {
			val := f.Options[s.form.optIdx].Value
			if strings.EqualFold(f.Kind, "checkbox") {
				if s.form.multiCheck[f.ID] == nil {
					s.form.multiCheck[f.ID] = make(map[string]bool)
				}
				s.form.multiCheck[f.ID][val] = !s.form.multiCheck[f.ID][val]
			} else {
				s.form.singlePick[f.ID] = val
			}
		}
		return true, nil
	case "\r", "\n": // Submit
		if s.form.optIdx >= 0 && s.form.optIdx < len(f.Options) && !strings.EqualFold(f.Kind, "checkbox") {
			s.form.singlePick[f.ID] = f.Options[s.form.optIdx].Value
		}
		vals := make(map[string]any, len(fields))
		for _, fld := range fields {
			if strings.EqualFold(fld.Kind, "checkbox") {
				var picked []string
				for _, opt := range fld.Options {
					if s.form.multiCheck[fld.ID][opt.Value] {
						picked = append(picked, opt.Value)
					}
				}
				vals[fld.ID] = picked
			} else {
				vals[fld.ID] = s.form.singlePick[fld.ID]
			}
		}
		return true, &fe.FormSubmit{FormID: card.FormID, Submitted: true, Values: vals}
	}
	return false, nil
}

func (s *session) startSpinnerLocked(interval time.Duration) {
	if s.spinRunning {
		return
	}
	cancel := make(chan struct{})
	s.spinCancel = cancel
	s.spinRunning = true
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
	s.spinFrame = 0
}
