// Package frontend implements PiG's native Slate TUI frontend slot member (D91).
//
// It renders PiG's interactive session in pi-slate's full workbench layout:
//   - Live side-by-side right-hand Session Sidebar (when width >= 100 && rows >= 30
//     and not in focused mode): session identity, model/thinking, 1/8-block CONTEXT
//     bar, token/cache hit telemetry, turns/cost, and live workspace path.
//   - Transcript message windowing (`messageLength`), consecutive tool-card grouping,
//     per-block `Thought for Ns` duration decoration, and UI-only turn completion
//     receipts (`Worked for Xs • HH:MM`).
//   - Slate bordered composer frame (┌── ... ──┐ / │ › ... │ / └── ... ──┘) with
//     inscribed project/branch/model/thinking/context labels, inverse-video cursor,
//     command/file autocomplete hints right below the composer, and animated progress
//     indicator (waves, dna-helix, snake, cylon-scanner).
//   - Interactive selectors, settings, and centered overlays (DEC 2026 synchronized
//     differential rendering with tall-transcript viewport safety).
//
// Set PIG_SLATE_STOCK_TUI=1 to fall back to PiG's stock ANSI renderer while
// keeping the pi-slate extension active.
package frontend

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// Frontend is the Piglet frontend slot factory registered at build time.
func Frontend() fe.Frontend {
	return &slateFrontend{}
}

type slateFrontend struct{}

func (f *slateFrontend) Open(env fe.Env) (fe.Session, error) {
	if env.Getenv != nil && env.Getenv("PIG_SLATE_STOCK_TUI") == "1" {
		return nil, nil
	}
	// Signal to the fused pi-slate extension that the native D91 frontend is
	// active so it leaves PiG's native Editor + Footer + autocomplete wired.
	_ = os.Setenv("PIG_SLATE_NATIVE_FRONTEND", "1")

	cols := env.Columns
	rows := 30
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
		startedAt:  time.Now(),
		pal:        defaultPalette(),
		mainNodes:  make([]treeNode, 0, 24),
		dockNodes:  make([]treeNode, 0, 8),
		overlays:   make([]treeNode, 0, 2),
		thinkTimes: make(map[string]time.Duration),
		thinkStart: make(map[string]time.Time),
	}
	s.reloadPrefs()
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

type slatePrefs struct {
	Focused           bool
	SidebarPercent    *int
	Progress          string
	Density           string
	FooterMode        string
	ShowPID           bool
	EffortBorderColor bool
	MessageLimit      int // 0 = unlimited
	OwnsSidebar       bool
	OwnsTranscript    bool
}

type palette struct {
	accent   string
	border   string
	text     string
	muted    string
	dim      string
	success  string
	warning  string
	errorCol string
	selected string
}

func defaultPalette() palette {
	return palette{
		accent:   "#7aa2f7",
		border:   "#3b4261",
		text:     "#c0caf5",
		muted:    "#9aa5ce",
		dim:      "#737aa2",
		success:  "#9ece6a",
		warning:  "#e0af68",
		errorCol: "#f7768e",
		selected: "#24283b",
	}
}

func paletteFromTheme(t *fe.Theme) palette {
	p := defaultPalette()
	if t == nil || len(t.Colors) == 0 {
		return p
	}
	pick := func(key, fallback string) string {
		if v := t.Colors[key]; strings.HasPrefix(v, "#") && len(v) == 7 {
			return v
		}
		return fallback
	}
	p.accent = pick("accent", p.accent)
	p.border = pick("border", p.border)
	p.text = pick("text", p.text)
	p.muted = pick("muted", p.muted)
	p.dim = pick("dim", p.dim)
	p.success = pick("success", p.success)
	p.warning = pick("warning", p.warning)
	p.errorCol = pick("error", p.errorCol)
	p.selected = pick("selectedBg", p.selected)
	return p
}

func fgHex(hex string) string {
	r, g, b := parseHex(hex)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

func bgHex(hex string) string {
	r, g, b := parseHex(hex)
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

func parseHex(h string) (int, int, int) {
	h = strings.TrimPrefix(h, "#")
	if len(h) != 6 {
		return 192, 202, 245
	}
	r, _ := strconv.ParseInt(h[0:2], 16, 32)
	g, _ := strconv.ParseInt(h[2:4], 16, 32)
	b, _ := strconv.ParseInt(h[4:6], 16, 32)
	return int(r), int(g), int(b)
}

const ansiReset = "\x1b[0m"

type treeNode struct {
	id   string
	node fe.Node
}

type session struct {
	mu sync.Mutex

	env       fe.Env
	cols      int
	rows      int
	startedAt time.Time
	pal       palette
	prefs     slatePrefs

	mainNodes []treeNode
	dockNodes []treeNode
	overlays  []treeNode

	footer       *fe.Footer
	working      *fe.Working
	workingStart time.Time
	lastTurnDur  time.Duration
	lastTurnAt   time.Time
	turns        int
	thinkStart   map[string]time.Time
	thinkTimes   map[string]time.Duration

	prevLines   []string
	prevWidth   int
	prevSBWidth int
	prevCursorR int
	suspended   bool
	closed      bool
	stopResize  func()

	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}
}

func (s *session) resolveConfigPath() string {
	getenv := s.env.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, key := range []string{"PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR"} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return filepath.Join(v, "pi-slate.json")
		}
	}
	if v := strings.TrimSpace(getenv("PIG_HOME")); v != "" {
		return filepath.Join(v, "agent", "pi-slate.json")
	}
	if h, err := os.UserHomeDir(); err == nil {
		for _, candidate := range []string{
			filepath.Join(h, ".pig", "agent", "pi-slate.json"),
			filepath.Join(h, ".pi", "agent", "pi-slate.json"),
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	return ""
}

func (s *session) reloadPrefs() {
	p := slatePrefs{
		Focused:        false, // In fused pig-slate frontend, show the signature sidebar by default when viewport permits
		Progress:       "waves",
		Density:        "comfortable",
		FooterMode:     "standard",
		MessageLimit:   100,
		OwnsSidebar:    true,
		OwnsTranscript: true,
	}
	cfgPath := s.resolveConfigPath()
	if cfgPath != "" {
		if data, err := os.ReadFile(cfgPath); err == nil {
			var raw map[string]any
			if json.Unmarshal(data, &raw) == nil {
				if b, ok := raw["focused"].(bool); ok {
					p.Focused = b
				}
				if v, ok := raw["progress"].(string); ok && v != "" {
					p.Progress = v
				}
				if v, ok := raw["density"].(string); ok && v != "" {
					p.Density = v
				}
				if v, ok := raw["composerMetadata"].(string); ok && v != "" {
					p.FooterMode = v
				}
				if b, ok := raw["showPid"].(bool); ok {
					p.ShowPID = b
				}
				if b, ok := raw["effortBorderColor"].(bool); ok {
					p.EffortBorderColor = b
				}
				if v, ok := raw["sidebarPercent"].(float64); ok && v >= 0 && v <= 80 {
					iv := int(math.Round(v))
					p.SidebarPercent = &iv
				}
				if raw["messageLength"] == "all" {
					p.MessageLimit = 0
				} else if v, ok := raw["messageLength"].(float64); ok && v >= 1 && v <= 2000 {
					p.MessageLimit = int(math.Round(v))
				}
				if arr, ok := raw["surfaces"].([]any); ok {
					p.OwnsSidebar = false
					p.OwnsTranscript = false
					for _, item := range arr {
						if str, ok := item.(string); ok {
							if str == "sidebar" {
								p.OwnsSidebar = true
							}
							if str == "transcript" {
								p.OwnsTranscript = true
							}
						}
					}
				}
			}
		}
	}
	s.prefs = p
}

func (s *session) sidebarWidthLocked() int {
	if !s.prefs.OwnsSidebar || s.prefs.Focused || s.cols < 100 || s.rows < 30 {
		return 0
	}
	const minW = 28
	const defaultMaxW = 40
	maxW := max(0, s.cols-32)
	var target int
	if s.prefs.SidebarPercent == nil {
		target = min(defaultMaxW, (s.cols*20)/100)
	} else if *s.prefs.SidebarPercent == 0 {
		target = minW
	} else {
		target = (s.cols * (*s.prefs.SidebarPercent)) / 100
	}
	return max(minW, min(maxW, target))
}

func (s *session) InputReady() {}

func (s *session) Columns() (main, dock int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sb := s.sidebarWidthLocked()
	if sb > 0 {
		w := max(32, s.cols-sb-1)
		return w, w
	}
	return s.cols, s.cols
}

func (s *session) HandleInput(data string) bool {
	return false
}

func (s *session) Suspend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopSpinnerLocked()
	s.suspended = true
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
	_ = s.paintLocked()
}

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.stopSpinnerLocked()
	if s.stopResize != nil {
		s.stopResize()
		s.stopResize = nil
	}
	if len(s.prevLines) > 0 {
		moveDown := len(s.prevLines) - 1 - s.prevCursorR
		var b strings.Builder
		if moveDown > 0 {
			fmt.Fprintf(&b, "\x1b[%dB", moveDown)
		}
		b.WriteString("\r\n\x1b[?25h")
		_, _ = io.WriteString(s.env.Out, b.String())
		s.prevLines = nil
	}
	return nil
}

func (s *session) Apply(frame fe.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended {
		return nil
	}
	if frame.Theme != nil {
		s.pal = paletteFromTheme(frame.Theme)
	}
	s.reloadPrefs()

	wasWorking := s.working != nil
	for _, op := range frame.Ops {
		switch op.Region {
		case fe.RegionMain:
			s.mainNodes = applyOp(s.mainNodes, op)
			if op.Kind != fe.Remove {
				if th, ok := op.Node.(fe.Thinking); ok {
					if th.Streaming {
						if _, exists := s.thinkStart[op.ID]; !exists {
							s.thinkStart[op.ID] = time.Now()
						}
					} else if st, exists := s.thinkStart[op.ID]; exists {
						s.thinkTimes[op.ID] = time.Since(st)
						delete(s.thinkStart, op.ID)
					}
				}
			}
		case fe.RegionDock:
			s.dockNodes = applyOp(s.dockNodes, op)
		case fe.RegionOverlay:
			s.overlays = applyOp(s.overlays, op)
		}
	}

	// Preserve the last known structured Footer across capturing overlays/selectors
	// so the live right-hand sidebar never blanks out while a menu or overlay is open.
	s.working = nil
	for _, n := range s.dockNodes {
		switch v := n.node.(type) {
		case fe.Footer:
			vc := v
			s.footer = &vc
		case fe.Working:
			vc := v
			s.working = &vc
		}
	}

	// Count user turns from transcript nodes.
	turns := 0
	for _, n := range s.mainNodes {
		if md, ok := n.node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
			turns++
		}
	}
	s.turns = turns

	if s.working != nil && !wasWorking {
		s.workingStart = time.Now()
		s.startSpinnerLocked()
	} else if s.working == nil && wasWorking {
		if !s.workingStart.IsZero() {
			s.lastTurnDur = time.Since(s.workingStart)
			s.lastTurnAt = time.Now()
			s.workingStart = time.Time{}
		}
		s.stopSpinnerLocked()
	}

	return s.paintLocked()
}

func applyOp(nodes []treeNode, op fe.Op) []treeNode {
	switch op.Kind {
	case fe.Insert:
		idx := max(0, min(op.Index, len(nodes)))
		nodes = append(nodes, treeNode{})
		copy(nodes[idx+1:], nodes[idx:])
		nodes[idx] = treeNode{id: op.ID, node: op.Node}
		return nodes
	case fe.Update:
		for i := range nodes {
			if nodes[i].id == op.ID {
				nodes[i].node = op.Node
				return nodes
			}
		}
		return append(nodes, treeNode{id: op.ID, node: op.Node})
	case fe.Remove:
		for i := range nodes {
			if nodes[i].id == op.ID {
				return append(nodes[:i], nodes[i+1:]...)
			}
		}
	}
	return nodes
}

func (s *session) startSpinnerLocked() {
	if s.spinRunning {
		return
	}
	s.spinRunning = true
	cancel := make(chan struct{})
	s.spinCancel = cancel
	go func() {
		ticker := time.NewTicker(120 * time.Millisecond)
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

func (s *session) buildFrameLinesLocked() []string {
	sbW := s.sidebarWidthLocked()
	mainW := s.cols
	if sbW > 0 {
		mainW = max(32, s.cols-sbW-1)
	}

	leftLines := s.renderMainAndDockLocked(mainW)
	var finalLines []string
	if sbW > 0 {
		viewH := s.rows
		if viewH <= 0 {
			viewH = 30
		}
		// Anchor the live sidebar in the visible bottom viewport when the transcript
		// scrolls taller than the screen, while keeping short transcripts top-aligned
		// so startup header & messages sit at row 0.
		totalH := max(len(leftLines), viewH)
		sbH := min(totalH, viewH)
		sbLines := s.renderSidebarLocked(sbW, sbH)
		sbStart := totalH - len(sbLines)
		leftStart := 0

		finalLines = make([]string, totalH)
		for i := 0; i < totalH; i++ {
			l := ""
			if i >= leftStart && i-leftStart < len(leftLines) {
				l = leftLines[i-leftStart]
			}
			r := ""
			if i >= sbStart && i-sbStart < len(sbLines) {
				r = sbLines[i-sbStart]
			}
			lFit := tui.TruncateToWidth(l, mainW, "", true)
			rFit := tui.TruncateToWidth(r, sbW, "", true)
			finalLines[i] = lFit + " " + rFit
		}
	} else {
		finalLines = leftLines
	}

	// Composite overlays directly onto the visible viewport rows so interactive
	// modals (/theme, /prompts, /slate diagnostics, /slate sidebar) are always visible.
	for _, ov := range s.overlays {
		o, ok := ov.node.(fe.Overlay)
		if !ok || len(o.Lines) == 0 {
			continue
		}
		if o.Fullscreen {
			return o.Lines
		}
		viewH := s.rows
		if viewH <= 0 {
			viewH = 30
		}
		for len(finalLines) < max(len(o.Lines)+2, min(viewH, len(o.Lines)+4)) {
			finalLines = append(finalLines, strings.Repeat(" ", s.cols))
		}
		viewTop := max(0, len(finalLines)-viewH)
		viewRows := len(finalLines) - viewTop
		ovH := min(len(o.Lines), viewRows)
		ovW := o.Width
		if ovW <= 0 {
			for _, ln := range o.Lines {
				if w := tui.VisibleWidth(ln); w > ovW {
					ovW = w
				}
			}
		}
		ovW = min(ovW, s.cols)
		startRow := viewTop + max(0, (viewRows-ovH)/2)
		startCol := max(0, (s.cols-ovW)/2)
		switch o.Anchor {
		case "top-right":
			startRow = viewTop
			startCol = max(0, s.cols-ovW)
		case "top-left":
			startRow = viewTop
			startCol = 0
		case "top-center":
			startRow = viewTop
		case "bottom-center":
			startRow = viewTop + max(0, viewRows-ovH)
		case "bottom-right":
			startRow = viewTop + max(0, viewRows-ovH)
			startCol = max(0, s.cols-ovW)
		}
		for i := 0; i < ovH; i++ {
			r := startRow + i
			if r < 0 || r >= len(finalLines) {
				continue
			}
			bgLine := finalLines[r]
			leftPart := ""
			if startCol > 0 {
				leftPart = tui.TruncateToWidth(bgLine, startCol, "", true)
			}
			ovRow := tui.TruncateToWidth(o.Lines[i], ovW, "", true)
			rightStart := startCol + ovW
			rightPart := ""
			if rightStart < s.cols {
				rightPart = tui.SliceByColumn(bgLine, rightStart, s.cols-rightStart, false)
			}
			finalLines[r] = leftPart + ansiReset + ovRow + ansiReset + rightPart
		}
	}

	if len(finalLines) == 0 {
		finalLines = []string{""}
	}
	return finalLines
}

func (s *session) paintLocked() error {
	if s.env.Out == nil || s.cols <= 0 {
		return nil
	}
	sbW := s.sidebarWidthLocked()
	next := s.buildFrameLinesLocked()
	width := s.cols
	rows := s.rows
	if rows <= 0 {
		rows = 24
	}
	layoutChanged := (s.prevWidth != 0 && s.prevWidth != width) || (len(s.prevLines) > 0 && s.prevSBWidth != sbW)
	if !layoutChanged && slicesEqual(next, s.prevLines) {
		return nil
	}

	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[?25l")

	writeWindow := func(start int) {
		for i := start; i < len(next); i++ {
			if i > start {
				b.WriteString("\r\n")
			}
			b.WriteString(tui.TruncateToWidth(next[i], width, "", false))
			b.WriteString("\x1b[K")
		}
	}

	if len(s.prevLines) == 0 {
		writeWindow(0)
	} else if layoutChanged {
		b.WriteString("\x1b[2J\x1b[H")
		writeWindow(max(0, len(next)-rows))
	} else {
		firstDiff := 0
		minLen := min(len(s.prevLines), len(next))
		for firstDiff < minLen && s.prevLines[firstDiff] == next[firstDiff] {
			firstDiff++
		}
		delta := s.prevCursorR - firstDiff
		if delta >= rows {
			// Change occurred above the current visible terminal viewport; repaint
			// the visible tail cleanly so CSI A never clamps at row 1.
			b.WriteString("\x1b[2J\x1b[H")
			writeWindow(max(0, len(next)-rows))
		} else {
			if delta > 0 {
				fmt.Fprintf(&b, "\x1b[%dA", delta)
			} else if delta < 0 {
				fmt.Fprintf(&b, "\x1b[%dB", -delta)
			}
			b.WriteString("\r")
			writeWindow(firstDiff)
			if len(s.prevLines) > len(next) {
				b.WriteString("\x1b[J")
			}
		}
	}

	b.WriteString("\x1b[?2026l")
	_, err := io.WriteString(s.env.Out, b.String())
	if err != nil {
		return err
	}
	s.prevLines = next
	s.prevWidth = width
	s.prevSBWidth = sbW
	s.prevCursorR = max(0, len(next)-1)
	return nil
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *session) renderMainAndDockLocked(width int) []string {
	var out []string
	nodes := s.mainNodes
	if s.prefs.OwnsTranscript && s.prefs.MessageLimit > 0 && len(nodes) > s.prefs.MessageLimit {
		hidden := len(nodes) - s.prefs.MessageLimit
		out = append(out, fgHex(s.pal.dim)+fmt.Sprintf("… %d earlier messages hidden (/slate message-length all to show)", hidden)+ansiReset)
		nodes = nodes[len(nodes)-s.prefs.MessageLimit:]
	}

	// Render transcript with consecutive tool-card grouping and per-block Thought duration.
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		switch v := n.node.(type) {
		case fe.Lines:
			out = append(out, v.Lines...)
		case fe.MarkdownText:
			if v.Role == fe.RoleUser {
				out = append(out, fgHex(s.pal.accent)+"› "+fgHex(s.pal.text)+v.Text+ansiReset)
			} else if strings.TrimSpace(v.Text) != "" {
				for _, ln := range strings.Split(v.Text, "\n") {
					out = append(out, tui.WrapTextWithAnsi(ln, width)...)
				}
			}
		case fe.Thinking:
			if v.Hidden {
				lbl := "Thought"
				if d, ok := s.thinkTimes[n.id]; ok && d >= time.Second {
					lbl = fmt.Sprintf("Thought for %ds", int(d.Seconds()))
				} else if v.Streaming {
					lbl = "Thinking…"
				}
				out = append(out, "\x1b[3m"+fgHex(s.pal.dim)+lbl+ansiReset)
			} else if strings.TrimSpace(v.Text) != "" {
				for _, ln := range strings.Split(v.Text, "\n") {
					out = append(out, fgHex(s.pal.dim)+tui.TruncateToWidth(ln, width, "…", false)+ansiReset)
				}
			}
		case fe.ToolCard:
			j := i
			for j+1 < len(nodes) {
				nextTC, ok := nodes[j+1].node.(fe.ToolCard)
				if !ok || nextTC.Expanded || nextTC.Diff != nil {
					break
				}
				j++
			}
			if j > i && !v.Expanded && v.Diff == nil {
				count := j - i + 1
				out = append(out, fgHex(s.pal.muted)+fmt.Sprintf("▾ %d tool calls", count)+ansiReset)
				for k := i; k <= j; k++ {
					tc := nodes[k].node.(fe.ToolCard)
					branch := "├"
					if k == j {
						branch = "└"
					}
					glyph, col := toolStatusGlyph(tc.Status, s.pal)
					out = append(out, fgHex(s.pal.dim)+" "+branch+" "+fgHex(col)+glyph+" "+fgHex(s.pal.text)+tui.TruncateToWidth(tc.Header, max(10, width-6), "…", false)+ansiReset)
				}
				i = j
			} else {
				glyph, col := toolStatusGlyph(v.Status, s.pal)
				out = append(out, fgHex(col)+glyph+" "+fgHex(s.pal.text)+tui.TruncateToWidth(v.Header, max(10, width-4), "…", false)+ansiReset)
				if len(v.Result) > 0 {
					out = append(out, v.Result...)
				}
			}
		}
	}

	// UI-only turn completion receipt ("Worked for Ns • HH:MM") when idle after a turn.
	if s.working == nil && !s.lastTurnAt.IsZero() && s.lastTurnDur > 0 {
		secs := int(s.lastTurnDur.Seconds())
		out = append(out, fgHex(s.pal.dim)+fmt.Sprintf("Worked for %ds • %s", secs, s.lastTurnAt.Format("15:04"))+ansiReset)
	}

	// Render dock in exact order: above-editor lines, editor/selector/settings,
	// and dock.below (slash-command / @-file autocomplete popup + widgets).
	for _, n := range s.dockNodes {
		switch v := n.node.(type) {
		case fe.Lines:
			if len(v.Lines) > 0 {
				out = append(out, v.Lines...)
			}
		case fe.Editor:
			out = append(out, s.renderEditorLocked(v, width)...)
		case fe.Selector:
			out = append(out, s.renderSelectorLocked(v, width)...)
		case fe.Settings:
			out = append(out, s.renderSettingsLocked(v, width)...)
		}
	}
	return out
}

func toolStatusGlyph(st fe.ToolStatus, p palette) (string, string) {
	switch st {
	case fe.ToolDone:
		return "✓", p.success
	case fe.ToolError, fe.ToolCancelled:
		return "✗", p.errorCol
	case fe.ToolRunning:
		return "⠋", p.accent
	default:
		return "·", p.muted
	}
}

func utf16ToRuneOffset(text string, utf16Off int) int {
	if utf16Off <= 0 {
		return 0
	}
	u := 0
	rIdx := 0
	for _, r := range text {
		if u >= utf16Off {
			return rIdx
		}
		u += utf16.RuneLen(r)
		rIdx++
	}
	return rIdx
}

func (s *session) renderEditorLocked(ed fe.Editor, width int) []string {
	borderHex := s.pal.border
	if s.prefs.EffortBorderColor && s.footer != nil {
		switch s.footer.ThinkingLevel {
		case "high", "xhigh", "max":
			borderHex = s.pal.accent
		case "medium":
			borderHex = s.pal.warning
		case "low", "minimal":
			borderHex = s.pal.muted
		}
	}
	paint := func(t string) string { return fgHex(borderHex) + t + ansiReset }
	status := ""
	if s.working != nil {
		status = fgHex(s.pal.accent) + waveProgress(s.prefs.Progress, s.spinFrame, max(7, width/3)) + ansiReset
		if msg := strings.TrimSpace(tui.StripTerminalSequences(s.working.Message)); msg != "" {
			status += " " + fgHex(s.pal.dim) + msg + ansiReset
		}
	}
	resLabel := ""
	if s.footer != nil && !s.footer.ContextUsage.Unknown {
		resLabel = fgHex(s.pal.dim) + fmt.Sprintf("ctx %d%%", int(math.Round(s.footer.ContextUsage.Percent))) + ansiReset
	}
	if s.prefs.ShowPID {
		pid := fgHex(s.pal.dim) + fmt.Sprintf("PID-%d", os.Getpid()) + ansiReset
		if resLabel != "" {
			resLabel += fgHex(s.pal.dim) + " · " + ansiReset + pid
		} else {
			resLabel = pid
		}
	}
	top := borderLine(
		func() string {
			if status == "" {
				return ""
			}
			return " " + status + " "
		}(),
		func() string {
			if resLabel == "" {
				return ""
			}
			return " " + resLabel + " "
		}(),
		width, paint, "┌", "┐",
	)

	proj := "slate"
	branch := ""
	model := ""
	thinking := ""
	if s.footer != nil {
		if s.footer.Cwd != "" {
			proj = filepath.Base(s.footer.Cwd)
		}
		branch = s.footer.GitBranch
		model = s.footer.Model
		thinking = s.footer.ThinkingLevel
	}
	left := " " + fgHex(s.pal.accent) + proj + ansiReset
	if branch != "" && width >= 42 {
		left += fgHex(s.pal.muted) + " / " + branch + ansiReset
	}
	left += " "
	right := ""
	if s.prefs.FooterMode != "minimal" && model != "" && width >= 66 {
		right = " " + fgHex(s.pal.muted) + model + ansiReset
		if thinking != "" && width >= 80 {
			right += fgHex(s.pal.muted) + " · " + fgHex(s.pal.dim) + thinking + ansiReset
		}
		right += " "
	}
	bottom := borderLine(left, right, width, paint, "└", "┘")

	inner := max(1, width-2)
	out := []string{top}
	if ed.Text == "" {
		placeholder := ed.Placeholder
		if placeholder == "" {
			placeholder = "/ commands · @ files · ! bash · /slate · /theme"
		}
		firstLine := " " + fgHex(s.pal.accent) + "›" + ansiReset + " \x1b[7m \x1b[27m" + fgHex(s.pal.dim) + placeholder + ansiReset
		out = append(out, paint("│")+tui.TruncateToWidth(firstLine, inner, "", true)+paint("│"))
	} else {
		cursorRune := utf16ToRuneOffset(ed.Text, ed.Cursor)
		runes := []rune(ed.Text)
		if cursorRune > len(runes) {
			cursorRune = len(runes)
		}
		// Insert inverse-video cursor marker at exact cursorRune position.
		var rendered strings.Builder
		for idx, r := range runes {
			if idx == cursorRune {
				if r == '\n' {
					rendered.WriteString("\x1b[7m \x1b[27m\n")
					continue
				}
				rendered.WriteString("\x1b[7m")
				rendered.WriteRune(r)
				rendered.WriteString("\x1b[27m")
			} else {
				rendered.WriteRune(r)
			}
		}
		if cursorRune == len(runes) {
			rendered.WriteString("\x1b[7m \x1b[27m")
		}
		lines := strings.Split(rendered.String(), "\n")
		for i, ln := range lines {
			prefix := "   "
			if i == 0 {
				prefix = " " + fgHex(s.pal.accent) + "›" + ansiReset + " "
			}
			body := prefix + ln
			out = append(out, paint("│")+tui.TruncateToWidth(body, inner, "", true)+paint("│"))
		}
	}
	minShelf := 4
	if s.prefs.Density == "compact" {
		minShelf = 3
	}
	for len(out)+1 < minShelf {
		out = append(out, paint("│")+strings.Repeat(" ", inner)+paint("│"))
	}
	out = append(out, bottom)
	return out
}

func (s *session) renderSelectorLocked(sel fe.Selector, width int) []string {
	paint := func(t string) string { return fgHex(s.pal.border) + t + ansiReset }
	title := sel.Title
	if title == "" {
		title = "Select"
	}
	inner := max(4, width-2)
	out := []string{borderLine(" "+fgHex(s.pal.accent)+title+ansiReset+" ", "", width, paint, "┌", "┐")}
	if sel.Description != "" {
		out = append(out, paint("│")+tui.TruncateToWidth(" "+fgHex(s.pal.muted)+sel.Description+ansiReset, inner, "…", true)+paint("│"))
	}
	if sel.Searchable {
		qRow := " " + fgHex(s.pal.accent) + "› " + ansiReset + fgHex(s.pal.text) + sel.Query + "\x1b[7m \x1b[27m" + ansiReset
		out = append(out, paint("│")+tui.TruncateToWidth(qRow, inner, "", true)+paint("│"))
	}

	// Center scrolling viewport around the currently selected item so Up/Down navigation
	// always highlights and scrolls into view even in long menus (>12 items).
	maxVis := 14
	selIdx := 0
	for i, it := range sel.Items {
		if it.ID == sel.Selected {
			selIdx = i
			break
		}
	}
	start := 0
	if len(sel.Items) > maxVis {
		start = max(0, min(len(sel.Items)-maxVis, selIdx-maxVis/2))
	}
	end := min(len(sel.Items), start+maxVis)

	for i := start; i < end; i++ {
		it := sel.Items[i]
		active := it.ID == sel.Selected
		indent := strings.Repeat("  ", it.Depth)
		mark := "  "
		if it.Checked {
			mark = "✓ "
		}
		prefix := "  "
		if active {
			prefix = "› "
		}
		label := indent + prefix + mark + it.Label
		if it.Detail != "" {
			label += "  " + it.Detail
		}
		var row string
		if active {
			row = bgHex(s.pal.selected) + "\x1b[1m" + fgHex(s.pal.accent) + tui.TruncateToWidth(label, inner, "…", true) + ansiReset
		} else {
			row = fgHex(s.pal.text) + tui.TruncateToWidth(label, inner, "…", true) + ansiReset
		}
		out = append(out, paint("│")+row+paint("│"))
	}
	hint := fmt.Sprintf(" ↑↓ navigate · Enter select · Esc cancel (%d/%d) ", selIdx+1, max(1, len(sel.Items)))
	if sel.Status != "" {
		hint = " " + sel.Status + " "
	}
	out = append(out, borderLine(fgHex(s.pal.dim)+hint+ansiReset, "", width, paint, "└", "┘"))
	return out
}

func (s *session) renderSettingsLocked(st fe.Settings, width int) []string {
	paint := func(t string) string { return fgHex(s.pal.border) + t + ansiReset }
	inner := max(4, width-2)
	out := []string{borderLine(" "+fgHex(s.pal.accent)+"Settings"+ansiReset+" ", "", width, paint, "┌", "┐")}
	if st.Searchable {
		qRow := " " + fgHex(s.pal.accent) + "› " + ansiReset + fgHex(s.pal.text) + st.Query + "\x1b[7m \x1b[27m" + ansiReset
		out = append(out, paint("│")+tui.TruncateToWidth(qRow, inner, "", true)+paint("│"))
	}
	maxVis := 14
	selIdx := 0
	for i, it := range st.Items {
		if it.ID == st.Selected {
			selIdx = i
			break
		}
	}
	start := 0
	if len(st.Items) > maxVis {
		start = max(0, min(len(st.Items)-maxVis, selIdx-maxVis/2))
	}
	end := min(len(st.Items), start+maxVis)
	for i := start; i < end; i++ {
		it := st.Items[i]
		active := it.ID == st.Selected
		val := it.Value
		if it.Submenu {
			val += " ›"
		}
		prefix := "  "
		if active {
			prefix = "› "
		}
		left := prefix + it.Label
		right := val + " "
		line := pairCols(left, right, inner)
		var row string
		if active {
			row = bgHex(s.pal.selected) + "\x1b[1m" + fgHex(s.pal.accent) + tui.TruncateToWidth(line, inner, "…", true) + ansiReset
		} else {
			row = fgHex(s.pal.text) + tui.TruncateToWidth(line, inner, "…", true) + ansiReset
		}
		out = append(out, paint("│")+row+paint("│"))
	}
	out = append(out, borderLine(fgHex(s.pal.dim)+" ↑↓ navigate · Enter cycle/open · Esc close "+ansiReset, "", width, paint, "└", "┘"))
	return out
}

// renderSidebarLocked draws pi-slate's right-hand live session rail with 1/8-block CONTEXT bar,
// cache hit ratio, turns/spend, model/thinking, and workspace identity.
func (s *session) renderSidebarLocked(width, height int) []string {
	paint := func(t string) string { return fgHex(s.pal.border) + t + ansiReset }
	inner := max(4, width-4)
	row := func(body string) string {
		return paint("│") + " " + tui.TruncateToWidth(body, inner, "…", true) + " " + paint("│")
	}

	model := "—"
	thinking := "—"
	cwd := "—"
	branch := ""
	sessionTitle := "Session"
	pct := 0.0
	hasPct := false
	ctxTokens := 0
	ctxWindow := 0
	cost := "$0.00"
	cacheHit := "—"
	inTok, outTok, cacheRead, cacheWrite := 0, 0, 0, 0
	if s.footer != nil {
		if s.footer.Routed.Model != "" {
			model = s.footer.Routed.Model
		} else if s.footer.Model != "" {
			model = s.footer.Model
		}
		if s.footer.Routed.ThinkingLevel != "" {
			thinking = s.footer.Routed.ThinkingLevel
		} else if s.footer.ThinkingLevel != "" {
			thinking = s.footer.ThinkingLevel
		}
		if s.footer.Cwd != "" {
			cwd = s.footer.Cwd
		}
		branch = s.footer.GitBranch
		if s.footer.SessionName != "" {
			sessionTitle = s.footer.SessionName
		}
		if !s.footer.ContextUsage.Unknown {
			pct = s.footer.ContextUsage.Percent
			ctxTokens = s.footer.ContextUsage.Tokens
			ctxWindow = s.footer.ContextUsage.ContextWindow
			hasPct = true
		}
		if s.footer.UsingSubscription && s.footer.UsageTotals.Cost == 0 {
			cost = "sub"
		} else {
			cost = fmt.Sprintf("$%.3f", s.footer.UsageTotals.Cost)
		}
		cacheRead = s.footer.UsageTotals.CacheRead
		cacheWrite = s.footer.UsageTotals.CacheWrite
		inTok = s.footer.UsageTotals.Input + cacheRead + cacheWrite
		outTok = s.footer.UsageTotals.Output
		if s.footer.LatestCacheHitRate != nil {
			cacheHit = fmt.Sprintf("%.0f%%", *s.footer.LatestCacheHitRate)
		} else if inTok > 0 {
			cacheHit = fmt.Sprintf("%.0f%%", float64(cacheRead)*100/float64(inTok))
		}
	}

	turnLbl := fmt.Sprintf("%d turns", s.turns)
	if s.turns == 1 {
		turnLbl = "1 turn"
	}
	ctxLbl := "—%"
	ctxDetail := ""
	if hasPct {
		if pct < 10 && pct > 0 {
			ctxLbl = fmt.Sprintf("%.1f%%", pct)
		} else {
			ctxLbl = fmt.Sprintf("%d%%", int(math.Round(pct)))
		}
		if ctxWindow > 0 {
			ctxDetail = fmt.Sprintf("%s / %s tokens", compactCount(ctxTokens), compactCount(ctxWindow))
		}
	}
	wsLine := cwd
	if branch != "" {
		wsLine += " (" + branch + ")"
	}

	lines := []string{
		borderLine("", "", width, paint, "┌", "┐"),
		row(pairCols(fgHex(s.pal.muted)+turnLbl+ansiReset, fgHex(s.pal.text)+cost+ansiReset, inner)),
		row(fgHex(s.pal.accent) + sessionTitle + ansiReset),
		row(pairCols(fgHex(s.pal.text)+model+ansiReset, fgHex(s.pal.dim)+thinking+ansiReset, inner)),
		row(""),
		row(pairCols(fgHex(s.pal.text)+"CONTEXT"+ansiReset, fgHex(s.pal.accent)+ctxLbl+ansiReset, inner)),
		row(contextBar(inner, pct, hasPct, s.pal)),
	}
	if ctxDetail != "" {
		lines = append(lines, row(fgHex(s.pal.dim)+ctxDetail+ansiReset))
	}
	lines = append(lines,
		row(""),
		row(pairCols(fgHex(s.pal.text)+"CACHE"+ansiReset, fgHex(s.pal.success)+cacheHit+" hit"+ansiReset, inner)),
		row(fgHex(s.pal.dim)+fmt.Sprintf("in %s · out %s", compactCount(inTok), compactCount(outTok))+ansiReset),
		borderLine("", "", width, paint, "├", "┤"),
		row(fgHex(s.pal.dim)+wsLine+ansiReset),
	)
	for len(lines)+1 < height {
		lines = append(lines, row(""))
	}
	lines = append(lines, borderLine("", "", width, paint, "└", "┘"))
	return lines
}

func compactCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return strconv.Itoa(n)
	}
}

var eighths = []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}

func contextBar(width int, pct float64, known bool, p palette) string {
	if width <= 0 {
		return ""
	}
	if !known || pct <= 0 {
		return fgHex(p.dim) + strings.Repeat("░", width) + ansiReset
	}
	clamped := max(0.0, min(100.0, pct))
	units := int(math.Round((clamped / 100.0) * float64(width*8)))
	if units == 0 {
		units = 1
	}
	full := units / 8
	rem := units % 8
	tone := p.accent
	if clamped >= 85 {
		tone = p.errorCol
	} else if clamped >= 70 {
		tone = p.warning
	}
	var b strings.Builder
	b.WriteString(fgHex(tone))
	b.WriteString(strings.Repeat("█", min(full, width)))
	filled := min(full, width)
	if rem > 0 && filled < width {
		b.WriteString(eighths[rem])
		filled++
	}
	b.WriteString(fgHex(p.dim))
	if filled < width {
		b.WriteString(strings.Repeat("░", width-filled))
	}
	b.WriteString(ansiReset)
	return b.String()
}

func pairCols(left, right string, width int) string {
	lw := tui.VisibleWidth(left)
	rw := tui.VisibleWidth(right)
	if lw+rw+1 > width {
		left = tui.TruncateToWidth(left, max(0, width-rw-1), "…", false)
		lw = tui.VisibleWidth(left)
	}
	gap := max(1, width-lw-rw)
	return left + strings.Repeat(" ", gap) + right
}

func borderLine(left, right string, width int, paint func(string) string, open, close string) string {
	if width <= 2 {
		return paint(open + close)
	}
	lw := tui.VisibleWidth(left)
	rw := tui.VisibleWidth(right)
	fill := max(1, width-2-lw-rw)
	return paint(open) + left + paint(strings.Repeat("─", fill)) + right + paint(close)
}

func waveProgress(style string, tick, width int) string {
	if tick < 0 {
		tick = 0
	}
	switch style {
	case "dna-helix":
		const (
			columns = 7
			pitch   = 6.0
			k       = (2 * math.Pi) / pitch
			groove  = 0.64 * math.Pi
			cross   = 0.75
			crest   = 0.45
		)
		a := float64(tick%8) * ((2 * math.Pi) / 8.0)
		var b strings.Builder
		for col := 0; col < columns; col++ {
			lead := k*(float64(col)+0.5) - a
			trail := lead - groove
			lh, ld := math.Cos(lead), -math.Sin(lead)
			th, td := math.Cos(trail), -math.Sin(trail)
			if math.Abs(lh-th) < cross {
				b.WriteRune('╳')
				continue
			}
			h := th
			if ld >= td {
				h = lh
			}
			if h > crest {
				b.WriteRune('▔')
			} else if h < -crest {
				b.WriteRune('▁')
			} else {
				b.WriteByte('\\')
			}
		}
		return b.String()
	case "snake":
		scale := []string{"-", "~", "*", "'", "*", "~", "-", ".", ",", "_", ","}
		w := max(3, min(24, width))
		step := (tick % 1056) / 2
		headCol := (step / 2) % w
		shift := step % len(scale)
		bodyLen := max(2, w-5)
		var b strings.Builder
		b.Grow(w)
		for col := 0; col < w; col++ {
			d := (((headCol - col) % w) + w) % w
			switch {
			case d > bodyLen:
				b.WriteByte(' ')
			case d == 0:
				b.WriteByte('>')
			case d == 1:
				b.WriteByte('@')
			default:
				b.WriteString(scale[(d-2+shift)%len(scale)])
			}
		}
		return b.String()
	case "cylon-scanner":
		w := max(4, min(12, width))
		inner := w - 2
		period := max(1, 2*(inner-2))
		step := tick % period
		at := step
		if step > inner-2 {
			at = period - step
		}
		return "[" + strings.Repeat(" ", at) + "==" + strings.Repeat(" ", max(0, inner-2-at)) + "]"
	default:
		blocks := []rune("▁▂▃▄▅▆▇█")
		step := tick % 8
		var b strings.Builder
		for x := 0; x < 7; x++ {
			idx := int(math.Round(3.5 + 3.5*math.Sin(float64(x-step)*math.Pi/4.0)))
			b.WriteRune(blocks[max(0, min(7, idx))])
		}
		return b.String()
	}
}
