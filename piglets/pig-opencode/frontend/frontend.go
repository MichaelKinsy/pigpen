// Package frontend is pig-opencode's native OpenCode TUI frontend slot member (D91).
//
// It implements PiG's extensions/sdk/frontend.Frontend contract and renders
// the interactive session in OpenCode v1.19.6's visual language:
//   - Splash / Home screen with the 4-row `open code` block logo with shadow-glyph
//     substitution, centered cleanly above the OpenCode prompt box.
//   - Left-accented prompt box (`┃` in Secondary/Build, Accent/Plan, Primary/Shell)
//     over a BackgroundElement panel with bottom half-cell lip (`╹` + `▀`),
//     inside-prompt `[Build]`/`[Plan]` + model/provider footer, and below-prompt
//     keybind/status hint row.
//   - Side-by-side 38-col right sidebar on wide terminals (cols >= 120) showing
//     Session Title, Context usage, Todo list, Modified Files, and MCP status.
//   - OpenCode inline and block tool cards (`→ Read`, `✱ Glob`, `✱ Grep`,
//     `$ <cmd>`, `← Edit`, `# Wrote`, `# Todos`, `→ Skill`, `% WebFetch`, `✓ Task`).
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
	appDisplayVersion = "pig-opencode v0.1.0"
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
}

func (s *session) InputReady() {}

func (s *session) Columns() (main, dock int) {
	// Return (0, 0) so PiG uses the live terminal width on every frame.
	return 0, 0
}

func (s *session) HandleInput(data string) bool {
	// Let PiG's input loop handle all keyboard shortcuts, Kitty CSI-u,
	// autocomplete, selectors, and terminal color queries natively.
	return false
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
