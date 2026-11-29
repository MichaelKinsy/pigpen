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
	"fmt"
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
		env:        env,
		cols:       cols,
		rows:       rows,
		theme:      defaultPalette(),
		mainNodes:  make([]treeNode, 0, 16),
		dockNodes:  make([]treeNode, 0, 6),
		overlays:   make([]treeNode, 0, 2),
		spinStopCh: make(chan struct{}),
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
	theme palette

	mainNodes []treeNode
	dockNodes []treeNode
	overlays  []treeNode

	// Terminal differential renderer state (inline scrolling renderer, matching
	// PiG's main-screen ANSI renderer so native terminal scrollback works).
	prevLines   []string
	prevWidth   int
	prevCursorR int // row index within prevLines where terminal cursor sits
	suspended   bool
	closed      bool
	stopResize  func()

	// Busy working indicator ticker.
	spinFrame   int
	spinStopCh  chan struct{}
	spinRunning bool
	spinCancel  chan struct{}
}

func (s *session) InputReady() {}

func (s *session) Columns() (main, dock int) {
	// Returning (0, 0) tells PiG's TuiSurface to use the live terminal width on
	// every frame so resize events automatically reflow main and dock regions.
	return 0, 0
}

func (s *session) HandleInput(data string) bool {
	// Never intercept terminal color queries, DA1 replies, or keyboard input:
	// PiG's own editor/selector/overlay input loop handles all keys natively
	// and updates the retained tree, which Apply() then draws in Hermes style.
	return false
}

func (s *session) Suspend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopSpinnerLocked()
	s.suspended = true
	// Park cursor cleanly below the drawn region and show cursor before
	// lending the terminal to another program.
	if len(s.prevLines) > 0 {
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
	s.suspended = false
	s.prevLines = nil
	s.prevCursorR = 0
	s.paintLocked()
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
	if len(s.prevLines) > 0 {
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
