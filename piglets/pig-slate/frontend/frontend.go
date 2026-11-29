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
//     inscribed project/branch/model/thinking/context labels and animated progress
//     indicator (waves, dna-helix, snake, cylon-scanner).
//   - Live theme palette synchronized from PiG's Frame.Theme.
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
	Focused        bool
	SidebarPercent *int
	Progress       string
	Density        string
	FooterMode     string
	ShowPID        bool
	MessageLimit   int // 0 = unlimited
	OwnsSidebar    bool
	OwnsTranscript bool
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
	prevCursorR int
	suspended   bool
	closed      bool
	stopResize  func()

	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}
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
	agentDir := ""
	if s.env.Getenv != nil {
		agentDir = s.env.Getenv("PI_CODING_AGENT_DIR")
	}
	if agentDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			agentDir = filepath.Join(h, ".pi", "agent")
		}
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "pi-slate.json"))
	if err == nil {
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
	// Reload preferences on config updates (lightweight stat/read).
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

	// Track footer and working state from dock nodes.
	s.footer = nil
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

func (s *session) paintLocked() error {
	if s.env.Out == nil || s.cols <= 0 {
		return nil
	}
	sbW := s.sidebarWidthLocked()
	mainW := s.cols
	if sbW > 0 {
		mainW = max(32, s.cols-sbW-1)
	}

	leftLines := s.renderMainAndDockLocked(mainW)
	var finalLines []string
	if sbW > 0 {
		sbH := max(len(leftLines), min(s.rows, 34))
		sbLines := s.renderSidebarLocked(sbW, sbH)
		totalH := max(len(leftLines), len(sbLines))
		finalLines = make([]string, totalH)
		for i := 0; i < totalH; i++ {
			l := ""
			if i < len(leftLines) {
				l = leftLines[i]
			}
			r := ""
			if i < len(sbLines) {
				r = sbLines[i]
			}
			lFit := tui.TruncateToWidth(l, mainW, "", true)
			rFit := tui.TruncateToWidth(r, sbW, "", true)
			finalLines[i] = lFit + " " + rFit
		}
	} else {
		finalLines = leftLines
	}

	// Render overlays centered on top of the frame.
	for _, ov := range s.overlays {
		if o, ok := ov.node.(fe.Overlay); ok && len(o.Lines) > 0 {
			finalLines = append(finalLines, "")
			finalLines = append(finalLines, o.Lines...)
		}
	}

	if len(finalLines) == 0 {
		finalLines = []string{""}
	}

	// Differential main-screen ANSI redraw.
	var b strings.Builder
	if len(s.prevLines) > 0 {
		if s.prevCursorR > 0 {
			fmt.Fprintf(&b, "\x1b[%dA", s.prevCursorR)
		}
		b.WriteString("\r\x1b[J")
	}
	for i, ln := range finalLines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(tui.TruncateToWidth(ln, s.cols, "", false))
		b.WriteString("\x1b[K")
	}
	s.prevLines = finalLines
	s.prevCursorR = len(finalLines) - 1
	_, err := io.WriteString(s.env.Out, b.String())
	return err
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
			// Group consecutive collapsed non-diff tool cards into a single compact Slate tree.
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

	// Render dock (editor / selector / settings / dock lines).
	for _, n := range s.dockNodes {
		switch v := n.node.(type) {
		case fe.Lines:
			out = append(out, v.Lines...)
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

func (s *session) renderEditorLocked(ed fe.Editor, width int) []string {
	paint := func(t string) string { return fgHex(s.pal.border) + t + ansiReset }
	status := ""
	if s.working != nil {
		status = fgHex(s.pal.accent) + waveProgress(s.prefs.Progress, s.spinFrame, max(7, width/3)) + ansiReset
	}
	resLabel := ""
	if s.footer != nil && !s.footer.ContextUsage.Unknown {
		resLabel = fgHex(s.pal.dim) + fmt.Sprintf("ctx %d%%", int(math.Round(s.footer.ContextUsage.Percent))) + ansiReset
	}
	top := borderLine(status, resLabel, width, paint, "┌", "┐")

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

	lines := strings.Split(ed.Text, "\n")
	out := []string{top}
	for i, ln := range lines {
		prefix := "   "
		if i == 0 {
			prefix = " › "
		}
		body := prefix + ln
		inner := max(0, width-2)
		clipped := tui.TruncateToWidth(body, inner, "", true)
		out = append(out, paint("│")+clipped+paint("│"))
	}
	for len(out)+1 < 4 {
		out = append(out, paint("│")+strings.Repeat(" ", max(0, width-2))+paint("│"))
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
	out := []string{borderLine(" "+fgHex(s.pal.accent)+title+ansiReset+" ", "", width, paint, "┌", "┐")}
	inner := max(0, width-2)
	limit := min(len(sel.Items), 12)
	for i := 0; i < limit; i++ {
		it := sel.Items[i]
		prefix := "  "
		color := s.pal.text
		if it.ID == sel.Selected {
			prefix = "› "
			color = s.pal.accent
		}
		row := fgHex(color) + prefix + it.Label + ansiReset
		out = append(out, paint("│")+tui.TruncateToWidth(row, inner, "…", true)+paint("│"))
	}
	out = append(out, borderLine("", "", width, paint, "└", "┘"))
	return out
}

func (s *session) renderSettingsLocked(st fe.Settings, width int) []string {
	paint := func(t string) string { return fgHex(s.pal.border) + t + ansiReset }
	out := []string{borderLine(" "+fgHex(s.pal.accent)+"Settings"+ansiReset+" ", "", width, paint, "┌", "┐")}
	inner := max(0, width-2)
	limit := min(len(st.Items), 12)
	for i := 0; i < limit; i++ {
		it := st.Items[i]
		prefix := "  "
		color := s.pal.text
		if it.ID == st.Selected {
			prefix = "› "
			color = s.pal.accent
		}
		row := fgHex(color) + prefix + it.Label + ansiReset + "  " + fgHex(s.pal.dim) + it.Value + ansiReset
		out = append(out, paint("│")+tui.TruncateToWidth(row, inner, "…", true)+paint("│"))
	}
	out = append(out, borderLine("", "", width, paint, "└", "┘"))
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
	sessionTitle := "Session"
	pct := 0.0
	hasPct := false
	cost := "$0.00"
	cacheHit := "—"
	inTok, outTok := 0, 0
	if s.footer != nil {
		if s.footer.Model != "" {
			model = s.footer.Model
		}
		if s.footer.ThinkingLevel != "" {
			thinking = s.footer.ThinkingLevel
		}
		if s.footer.Cwd != "" {
			cwd = s.footer.Cwd
		}
		if s.footer.SessionName != "" {
			sessionTitle = s.footer.SessionName
		}
		if !s.footer.ContextUsage.Unknown {
			pct = s.footer.ContextUsage.Percent
			hasPct = true
		}
		cost = fmt.Sprintf("$%.2f", s.footer.UsageTotals.Cost)
		inTok = s.footer.UsageTotals.Input + s.footer.UsageTotals.CacheRead + s.footer.UsageTotals.CacheWrite
		outTok = s.footer.UsageTotals.Output
		if inTok > 0 {
			cacheHit = fmt.Sprintf("%.0f%%", float64(s.footer.UsageTotals.CacheRead)*100/float64(inTok))
		}
	}

	turnLbl := fmt.Sprintf("%d turns", s.turns)
	if s.turns == 1 {
		turnLbl = "1 turn"
	}
	ctxLbl := "—%"
	if hasPct {
		ctxLbl = fmt.Sprintf("%d%%", int(math.Round(pct)))
	}

	lines := []string{
		borderLine("", "", width, paint, "┌", "┐"),
		row(pairCols(fgHex(s.pal.muted)+turnLbl+ansiReset, fgHex(s.pal.text)+cost+ansiReset, inner)),
		row(fgHex(s.pal.accent) + sessionTitle + ansiReset),
		row(pairCols(fgHex(s.pal.text)+model+ansiReset, fgHex(s.pal.dim)+thinking+ansiReset, inner)),
		row(""),
		row(pairCols(fgHex(s.pal.text)+"CONTEXT"+ansiReset, fgHex(s.pal.accent)+ctxLbl+ansiReset, inner)),
		row(contextBar(inner, pct, hasPct, s.pal)),
		row(""),
		row(pairCols(fgHex(s.pal.text)+"CACHE"+ansiReset, fgHex(s.pal.success)+cacheHit+" hit"+ansiReset, inner)),
		row(fgHex(s.pal.dim) + fmt.Sprintf("in %d · out %d", inTok, outTok) + ansiReset),
		borderLine("", "", width, paint, "├", "┤"),
		row(fgHex(s.pal.dim) + cwd + ansiReset),
	}
	for len(lines)+1 < height {
		lines = append(lines, row(""))
	}
	lines = append(lines, borderLine("", "", width, paint, "└", "┘"))
	return lines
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
	blocks := []rune("▁▂▃▄▅▆▇█")
	switch style {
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
		step := tick % 8
		var b strings.Builder
		for x := 0; x < 7; x++ {
			idx := int(math.Round(3.5 + 3.5*math.Sin(float64(x-step)*math.Pi/4.0)))
			b.WriteRune(blocks[max(0, min(7, idx))])
		}
		return b.String()
	}
}
