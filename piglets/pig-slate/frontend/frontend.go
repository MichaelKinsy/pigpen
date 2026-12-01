// Package frontend implements PiG's native Slate TUI frontend slot member (D91).
//
// It renders PiG's interactive session in pi-slate's full workbench layout:
//   - Alternate-screen (`?1049h`/`?1049l`) fullscreen rendering with full-viewport
//     theme background painting and row-level DEC 2026 synchronized diff updates.
//   - PiG v0.9.0 D91 ScreenSession and StructuredTranscriptSession (`Toast`,
//     `AssistantTurn`, `FormCard`).
//   - Live side-by-side right-hand Session Sidebar (when width >= 100 && rows >= 30
//     and not in focused mode): session identity, model/thinking, 1/8-block CONTEXT
//     bar, token/cache hit telemetry, turns/cost, and live workspace path.
//   - Transcript scrolling (PgUp/PgDn, Shift+Up/Down, End, SGR/X10 mouse wheel)
//     with `Jump to latest ↓` indicator and automatic reset on new user messages.
//   - Styled Markdown rendering (fenced code blocks with language header and
//     highlighting, headings, lists, blockquotes, inline bold/italic/code/links,
//     and Slate callouts), `ToolCard.Diff` colored +/- rendering, and `Ctrl+E`
//     toggle to expand/collapse consecutive tool call groups.
//   - Slate bordered composer frame (┌── ... ──┐ / │ › ... │ / └── ... ──┘) with
//     soft-wrapped multiline editing and exact UTF-16 cursor tracking, inscribed
//     project/branch/model/thinking/context labels, command/file autocomplete hints,
//     and animated progress indicator (waves, dna-helix, snake, cylon-scanner).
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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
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
	if cols <= 0 {
		if c, r, ok := queryTerminalSize(); ok {
			if c > 0 {
				cols = c
			}
			if r > 0 {
				rows = r
			}
		}
	} else if _, r, ok := queryTerminalSize(); ok && r > 0 && env.Getenv == nil {
		rows = r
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
	bg       string
	panel    string
	surface  string
	accent   string
	border   string
	text     string
	muted    string
	dim      string
	success  string
	warning  string
	errorCol string
	selected string
	link     string
	keyword  string
	codeText string
	diffAdd  string
	diffDel  string
}

func defaultPalette() palette {
	return palette{
		bg:       "#1a1b26",
		panel:    "#1f2335",
		surface:  "#24283b",
		accent:   "#7aa2f7",
		border:   "#3b4261",
		text:     "#c0caf5",
		muted:    "#9aa5ce",
		dim:      "#737aa2",
		success:  "#9ece6a",
		warning:  "#e0af68",
		errorCol: "#f7768e",
		selected: "#24283b",
		link:     "#7aa2f7",
		keyword:  "#bb9af7",
		codeText: "#c0caf5",
		diffAdd:  "#9ece6a",
		diffDel:  "#f7768e",
	}
}

func lightPalette() palette {
	return palette{
		bg:       "#eff1f5",
		panel:    "#e6e9ef",
		surface:  "#ccd0da",
		accent:   "#1e66f5",
		border:   "#acb0be",
		text:     "#4c4f69",
		muted:    "#6c6f85",
		dim:      "#8c8fa1",
		success:  "#40a02b",
		warning:  "#df8e1d",
		errorCol: "#d20f39",
		selected: "#ccd0da",
		link:     "#1e66f5",
		keyword:  "#8839ef",
		codeText: "#4c4f69",
		diffAdd:  "#40a02b",
		diffDel:  "#d20f39",
	}
}

func paletteFromTheme(t *fe.Theme) palette {
	p := defaultPalette()
	if t != nil && !t.Dark {
		p = lightPalette()
	}
	if t == nil || len(t.Colors) == 0 {
		return p
	}
	pick := func(fallback string, keys ...string) string {
		for _, key := range keys {
			if v := t.Colors[key]; strings.HasPrefix(v, "#") && len(v) == 7 {
				return v
			}
		}
		return fallback
	}
	p.bg = pick(p.bg, "pageBg", "userMessageBg", "scrollbarTrack")
	p.panel = pick(p.panel, "infoBg", "customMessageBg", "toolErrorBg")
	p.surface = pick(p.surface, "selectedBg", "searchMatchBg")
	p.accent = pick(p.accent, "accent")
	p.border = pick(p.border, "border")
	p.text = pick(p.text, "text")
	p.muted = pick(p.muted, "muted")
	p.dim = pick(p.dim, "dim")
	p.success = pick(p.success, "success")
	p.warning = pick(p.warning, "warning")
	p.errorCol = pick(p.errorCol, "error")
	p.selected = pick(p.selected, "selectedBg", "searchMatchBg")
	p.link = pick(p.link, "mdLink", "accent")
	p.keyword = pick(p.keyword, "syntaxKeyword", "accent")
	p.codeText = pick(p.codeText, "mdCodeBlock", "text")
	p.diffAdd = pick(p.diffAdd, "toolDiffAdded", "success")
	p.diffDel = pick(p.diffDel, "toolDiffRemoved", "error")
	return p
}

func fgHex(hex string) string {
	r, g, b := parseHex(hex)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

func bgHex(hex string) string {
	if !strings.HasPrefix(hex, "#") || len(hex) != 7 {
		return ""
	}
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

const (
	ansiReset     = "\x1b[0m"
	ansiBold      = "\x1b[1m"
	ansiItalic    = "\x1b[3m"
	ansiUnderline = "\x1b[4m"
)

// paintRowOnBg paints line across the full cols width on the given background hex,
// ensuring internal ANSI resets restore bg instead of bleeding the terminal default.
func paintRowOnBg(line, bg string, cols int) string {
	if cols <= 0 {
		return ""
	}
	clipped := tui.TruncateToWidth(line, cols, "", false)
	w := tui.VisibleWidth(clipped)
	bgSeq := bgHex(bg)
	if bgSeq == "" {
		if w < cols {
			return clipped + strings.Repeat(" ", cols-w)
		}
		return clipped
	}
	if clipped == "" {
		return bgSeq + strings.Repeat(" ", cols) + ansiReset
	}
	body := strings.ReplaceAll(clipped, ansiReset, ansiReset+bgSeq)
	var b strings.Builder
	b.Grow(len(bgSeq) + len(body) + (cols - w) + 2*len(ansiReset) + len(bgSeq))
	b.WriteString(bgSeq)
	b.WriteString(body)
	if w < cols {
		b.WriteString(ansiReset)
		b.WriteString(bgSeq)
		b.WriteString(strings.Repeat(" ", cols-w))
	}
	b.WriteString(ansiReset)
	return b.String()
}

func padRightBg(s, bg string, width int) string {
	clipped := tui.TruncateToWidth(s, width, "", false)
	w := tui.VisibleWidth(clipped)
	if w >= width {
		return clipped
	}
	bgSeq := bgHex(bg)
	return clipped + bgSeq + strings.Repeat(" ", width-w) + ansiReset
}

type treeNode struct {
	id   string
	node fe.Node
}

type prefsCache struct {
	loaded  bool
	path    string
	exists  bool
	modTime time.Time
	size    int64
}

type session struct {
	mu sync.Mutex

	env       fe.Env
	cols      int
	rows      int
	startedAt time.Time
	pal       palette
	prefs     slatePrefs
	prefCache prefsCache
	prefReads int // test instrumentation for mtime/size cache verification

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

	// Transcript scrolling and tool-group expansion state.
	scrollOffset       int
	maxScroll          int
	toolGroupsExpanded bool

	// Fullscreen alternate-screen differential renderer state.
	prevLines   []string
	prevWidth   int
	prevHeight  int
	prevSBWidth int
	inAltScr    bool
	suspended   bool
	closed      bool
	stopResize  func()

	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}
}

// Compile-time interface checks for PiG v0.9.0 D91 ScreenSession and StructuredTranscriptSession.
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
		FormCards:      false,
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

func defaultSlatePrefs() slatePrefs {
	return slatePrefs{
		Focused:        false, // Show Slate's signature sidebar by default when viewport permits.
		Progress:       "waves",
		Density:        "comfortable",
		FooterMode:     "standard",
		MessageLimit:   100,
		OwnsSidebar:    true,
		OwnsTranscript: true,
	}
}

func (s *session) resolveConfigPath() string {
	if s.env.Getenv == nil {
		if dir, err := sdk.AgentDir(); err == nil && dir != "" {
			return filepath.Join(dir, "pi-slate.json")
		}
	}
	getenv := s.env.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := strings.TrimSpace(getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return filepath.Join(v, "pi-slate.json")
	}
	if getenv("PIG_USE_PI_DIRS") == "1" {
		if v := strings.TrimSpace(getenv("PI_CODING_AGENT_DIR")); v != "" {
			return filepath.Join(v, "pi-slate.json")
		}
	}
	if v := strings.TrimSpace(getenv("PIG_HOME")); v != "" {
		return filepath.Join(v, "agent", "pi-slate.json")
	}
	if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "pig", "agent", "pi-slate.json")
	}
	// When a test supplies an explicit Getenv that returns empty for all vars, do not read real HOME.
	if s.env.Getenv != nil {
		return ""
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".pig", "agent", "pi-slate.json")
	}
	return ""
}

// reloadPrefs reloads pi-slate.json only when the file's path, existence, ModTime,
// or Size changes, avoiding per-frame ReadFile + json.Unmarshal during streaming.
func (s *session) reloadPrefs() {
	cfgPath := s.resolveConfigPath()
	if cfgPath == "" {
		if s.prefCache.loaded && s.prefCache.path == "" && !s.prefCache.exists {
			return
		}
		s.prefs = defaultSlatePrefs()
		s.prefCache = prefsCache{loaded: true, path: "", exists: false}
		return
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		if s.prefCache.loaded && s.prefCache.path == cfgPath && !s.prefCache.exists {
			return
		}
		s.prefs = defaultSlatePrefs()
		s.prefCache = prefsCache{loaded: true, path: cfgPath, exists: false}
		return
	}

	if s.prefCache.loaded &&
		s.prefCache.path == cfgPath &&
		s.prefCache.exists &&
		s.prefCache.modTime.Equal(fi.ModTime()) &&
		s.prefCache.size == fi.Size() {
		return
	}

	p := defaultSlatePrefs()
	if data, err := os.ReadFile(cfgPath); err == nil {
		s.prefReads++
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
	s.prefs = p
	s.prefCache = prefsCache{
		loaded:  true,
		path:    cfgPath,
		exists:  true,
		modTime: fi.ModTime(),
		size:    fi.Size(),
	}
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

func (s *session) findEditorLocked() (fe.Editor, bool) {
	for _, n := range s.dockNodes {
		if ed, ok := n.node.(fe.Editor); ok {
			return ed, true
		}
	}
	return fe.Editor{}, false
}

func (s *session) hasModalLocked() bool {
	if len(s.overlays) > 0 {
		return true
	}
	for _, n := range s.dockNodes {
		switch n.node.(type) {
		case fe.Selector, fe.Settings:
			return true
		}
	}
	return false
}

func (s *session) HandleInput(data string) bool {
	if data == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended || s.hasModalLocked() {
		return false
	}

	// Ctrl+E: toggle expand/collapse of grouped tool calls when editor is empty.
	if data == "\x05" || data == "\x1b[101;5u" {
		ed, hasEd := s.findEditorLocked()
		if !hasEd || ed.Text == "" {
			s.toolGroupsExpanded = !s.toolGroupsExpanded
			_ = s.paintLocked()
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
		return true
	}
	return false
}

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
	case "\x1b[F", "\x1b[4~", "\x1bOF": // End when scrolled up & editor empty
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
	s.stopSpinnerLocked()
	if s.stopResize != nil {
		s.stopResize()
		s.stopResize = nil
	}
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
		s.pal = paletteFromTheme(frame.Theme)
	}
	s.reloadPrefs()

	wasWorking := s.working != nil
	for _, op := range frame.Ops {
		switch op.Region {
		case fe.RegionMain:
			s.mainNodes = applyOp(s.mainNodes, op)
			if op.Kind == fe.Insert {
				if md, ok := op.Node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
					s.scrollOffset = 0
				}
			}
			if op.Kind != fe.Remove {
				if th, ok := op.Node.(fe.Thinking); ok {
					s.trackThinkingLocked(op.ID, th)
				} else if turn, ok := op.Node.(fe.AssistantTurn); ok {
					for _, part := range turn.Parts {
						if part.Thinking != nil {
							id := part.ID
							if id == "" {
								id = op.ID
							}
							s.trackThinkingLocked(id, *part.Thinking)
						}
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

	if s.suspended {
		return nil
	}
	return s.paintLocked()
}

func (s *session) trackThinkingLocked(id string, th fe.Thinking) {
	if th.Streaming {
		if _, exists := s.thinkStart[id]; !exists {
			s.thinkStart[id] = time.Now()
		}
	} else if st, exists := s.thinkStart[id]; exists {
		s.thinkTimes[id] = time.Since(st)
		delete(s.thinkStart, id)
	}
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

func (s *session) isPiGStartupNoiseToast(toast fe.Toast) bool {
	text := strings.TrimSpace(toast.Text)
	if text == "" && len(toast.Lines) > 0 {
		text = strings.TrimSpace(tui.StripTerminalSequences(strings.Join(toast.Lines, "\n")))
	}
	if strings.HasPrefix(text, "Piglet ") && strings.Contains(text, " hid ") {
		return true
	}
	return false
}

func (s *session) isPiGStartupBannerLines(lines []string) bool {
	joined := tui.StripTerminalSequences(strings.Join(lines, "\n"))
	if strings.Contains(joined, "escape interrupt · ctrl+c/ctrl+d") ||
		(strings.Contains(joined, "Piglet ") && strings.Contains(joined, " hid ")) {
		return true
	}
	for _, raw := range lines {
		t := strings.TrimSpace(tui.StripTerminalSequences(raw))
		if t == "" {
			continue
		}
		switch t {
		case "[Context]", "[Skills]", "[Prompts]", "[Extensions]", "[Themes]":
			return true
		}
		break
	}
	return false
}

func (s *session) buildFrameLinesLocked() []string {
	cols := s.cols
	if cols <= 0 {
		cols = 80
	}
	viewH := s.rows
	if viewH <= 0 {
		viewH = 30
	}

	// Fullscreen overlays take over the whole viewport directly.
	for _, ov := range s.overlays {
		if o, ok := ov.node.(fe.Overlay); ok && o.Fullscreen && len(o.Lines) > 0 {
			return o.Lines
		}
	}

	sbW := s.sidebarWidthLocked()
	mainW := cols
	if sbW > 0 {
		mainW = max(32, cols-sbW-1)
	}

	leftLines := s.renderMainAndDockLocked(mainW, viewH)
	var finalLines []string
	if sbW > 0 {
		sbLines := s.renderSidebarLocked(sbW, viewH)
		finalLines = make([]string, viewH)
		for i := range viewH {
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

	if len(finalLines) > viewH {
		finalLines = finalLines[len(finalLines)-viewH:]
	}
	for len(finalLines) < viewH {
		finalLines = append(finalLines, "")
	}

	// Composite overlays directly onto the visible viewport rows so interactive
	// modals (/theme, /prompts, /slate diagnostics, /slate sidebar) are always visible.
	for _, ov := range s.overlays {
		o, ok := ov.node.(fe.Overlay)
		if !ok || len(o.Lines) == 0 {
			continue
		}
		ovH := min(len(o.Lines), viewH)
		ovW := o.Width
		if ovW <= 0 {
			for _, ln := range o.Lines {
				if w := tui.VisibleWidth(ln); w > ovW {
					ovW = w
				}
			}
		}
		ovW = min(ovW, cols)
		startRow := max(0, (viewH-ovH)/2)
		startCol := max(0, (cols-ovW)/2)
		switch o.Anchor {
		case "top-right":
			startRow = 0
			startCol = max(0, cols-ovW)
		case "top-left":
			startRow = 0
			startCol = 0
		case "top-center":
			startRow = 0
		case "bottom-center":
			startRow = max(0, viewH-ovH)
		case "bottom-right":
			startRow = max(0, viewH-ovH)
			startCol = max(0, cols-ovW)
		}
		for i := range ovH {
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
			if rightStart < cols {
				rightPart = tui.SliceByColumn(bgLine, rightStart, cols-rightStart, false)
			}
			finalLines[r] = leftPart + ansiReset + ovRow + ansiReset + rightPart
		}
	}

	return finalLines
}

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

	sbW := s.sidebarWidthLocked()
	next := s.buildFrameLinesLocked()
	if len(next) > rows {
		next = next[len(next)-rows:]
	}
	for len(next) < rows {
		next = append(next, "")
	}
	painted := make([]string, rows)
	for i, line := range next {
		painted[i] = paintRowOnBg(line, s.pal.bg, cols)
	}

	fullRedraw := len(s.prevLines) != rows || s.prevWidth != cols || s.prevHeight != rows || s.prevSBWidth != sbW
	if !fullRedraw && slicesEqual(painted, s.prevLines) {
		return nil
	}

	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[?25l")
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
	b.WriteString("\x1b[?25l\x1b[?2026l")

	if _, err := io.WriteString(s.env.Out, b.String()); err != nil {
		return err
	}
	s.prevLines = append(s.prevLines[:0], painted...)
	s.prevWidth = cols
	s.prevHeight = rows
	s.prevSBWidth = sbW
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

func (s *session) renderMainAndDockLocked(width, viewH int) []string {
	var transcript []string
	nodes := s.mainNodes
	if s.prefs.OwnsTranscript && s.prefs.MessageLimit > 0 && len(nodes) > s.prefs.MessageLimit {
		hidden := len(nodes) - s.prefs.MessageLimit
		transcript = append(transcript, fgHex(s.pal.dim)+fmt.Sprintf("… %d earlier messages hidden (/slate message-length all to show)", hidden)+ansiReset)
		nodes = nodes[len(nodes)-s.prefs.MessageLimit:]
	}

	// Render transcript with consecutive tool-card grouping, per-block Thought duration,
	// structured D91 AssistantTurn/Toast/FormCard, and styled Markdown.
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		switch v := n.node.(type) {
		case fe.Lines:
			if n.id == "banner" || s.isPiGStartupBannerLines(v.Lines) {
				continue
			}
			transcript = append(transcript, v.Lines...)
		case fe.Toast:
			if s.isPiGStartupNoiseToast(v) {
				continue
			}
			transcript = append(transcript, s.renderToastLocked(v, width)...)
		case fe.FormCard:
			transcript = append(transcript, s.renderFormCardLocked(v, width)...)
		case fe.AssistantTurn:
			transcript = append(transcript, s.renderAssistantTurnLocked(n.id, v, width)...)
		case fe.MarkdownText:
			if v.Role == fe.RoleUser {
				for idx, wl := range wrapPlain(v.Text, max(4, width-2)) {
					if idx == 0 {
						transcript = append(transcript, fgHex(s.pal.accent)+"› "+fgHex(s.pal.text)+wl+ansiReset)
					} else {
						transcript = append(transcript, "  "+fgHex(s.pal.text)+wl+ansiReset)
					}
				}
			} else if strings.TrimSpace(v.Text) != "" {
				transcript = append(transcript, s.renderMarkdownBodyLocked(v.Text, width)...)
			}
		case fe.Thinking:
			transcript = append(transcript, s.renderThinkingLocked(n.id, v, width)...)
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
				if s.toolGroupsExpanded {
					transcript = append(transcript, fgHex(s.pal.muted)+fmt.Sprintf("▾ %d tool calls (ctrl+e collapse)", count)+ansiReset)
					for k := i; k <= j; k++ {
						tc := nodes[k].node.(fe.ToolCard)
						transcript = append(transcript, s.renderSingleToolCardLocked(tc, width, true)...)
					}
				} else {
					transcript = append(transcript, fgHex(s.pal.muted)+fmt.Sprintf("▸ %d tool calls (ctrl+e expand)", count)+ansiReset)
					for k := i; k <= j; k++ {
						tc := nodes[k].node.(fe.ToolCard)
						branch := "├"
						if k == j {
							branch = "└"
						}
						glyph, col := toolStatusGlyph(tc.Status, s.pal)
						transcript = append(transcript, fgHex(s.pal.dim)+" "+branch+" "+fgHex(col)+glyph+" "+fgHex(s.pal.text)+tui.TruncateToWidth(tc.Header, max(10, width-6), "…", false)+ansiReset)
					}
				}
				i = j
			} else {
				transcript = append(transcript, s.renderSingleToolCardLocked(v, width, false)...)
			}
		}
	}

	// UI-only turn completion receipt ("Worked for Ns • HH:MM") when idle after a turn.
	if s.working == nil && !s.lastTurnAt.IsZero() && s.lastTurnDur > 0 {
		secs := int(s.lastTurnDur.Seconds())
		transcript = append(transcript, fgHex(s.pal.dim)+fmt.Sprintf("Worked for %ds • %s", secs, s.lastTurnAt.Format("15:04"))+ansiReset)
	}

	// Render dock in exact order: above-editor lines, editor/selector/settings,
	// and dock.below (slash-command / @-file autocomplete popup + widgets).
	var dockLines []string
	for _, n := range s.dockNodes {
		switch v := n.node.(type) {
		case fe.Lines:
			if len(v.Lines) > 0 {
				dockLines = append(dockLines, v.Lines...)
			}
		case fe.Editor:
			dockLines = append(dockLines, s.renderEditorLocked(v, width)...)
		case fe.Selector:
			dockLines = append(dockLines, s.renderSelectorLocked(v, width)...)
		case fe.Settings:
			dockLines = append(dockLines, s.renderSettingsLocked(v, width)...)
		}
	}

	// Compute scrollable transcript viewport above the bottom-docked composer.
	transcriptBudget := viewH - len(dockLines)
	if transcriptBudget < 0 {
		transcriptBudget = 0
	}
	s.maxScroll = len(transcript) - transcriptBudget
	if s.maxScroll < 0 {
		s.maxScroll = 0
	}
	if s.scrollOffset > s.maxScroll {
		s.scrollOffset = s.maxScroll
	}
	if s.scrollOffset < 0 {
		s.scrollOffset = 0
	}

	showJump := s.scrollOffset > 0 && transcriptBudget >= 2
	effectiveBudget := transcriptBudget
	if showJump {
		effectiveBudget = transcriptBudget - 1
	}

	var visibleTranscript []string
	if effectiveBudget > 0 {
		if len(transcript) > effectiveBudget {
			end := len(transcript) - s.scrollOffset
			if end > len(transcript) {
				end = len(transcript)
			}
			start := end - effectiveBudget
			if start < 0 {
				start = 0
				end = min(effectiveBudget, len(transcript))
			}
			visibleTranscript = transcript[start:end]
		} else {
			visibleTranscript = transcript
		}
	}

	out := make([]string, 0, viewH)
	out = append(out, visibleTranscript...)
	for len(out) < effectiveBudget {
		out = append(out, "")
	}
	if showJump {
		jumpLabel := fgHex(s.pal.accent) + "Jump to latest ↓" + ansiReset
		jw := tui.VisibleWidth(jumpLabel)
		pad := max(0, width-jw)
		out = append(out, strings.Repeat(" ", pad)+jumpLabel)
	}
	out = append(out, dockLines...)
	return out
}

func (s *session) renderThinkingLocked(id string, v fe.Thinking, width int) []string {
	if v.Hidden {
		lbl := "Thought"
		if d, ok := s.thinkTimes[id]; ok && d >= time.Second {
			lbl = fmt.Sprintf("Thought for %ds", int(d.Seconds()))
		} else if v.Streaming {
			lbl = "Thinking…"
		}
		return []string{ansiItalic + fgHex(s.pal.dim) + lbl + ansiReset}
	}
	if strings.TrimSpace(v.Text) == "" {
		return nil
	}
	var out []string
	for _, ln := range wrapPlain(v.Text, max(4, width-2)) {
		out = append(out, fgHex(s.pal.dim)+"│ "+ansiItalic+ln+ansiReset)
	}
	return out
}

func (s *session) renderAssistantTurnLocked(turnID string, turn fe.AssistantTurn, width int) []string {
	var out []string
	for idx, part := range turn.Parts {
		if part.Thinking != nil {
			pid := part.ID
			if pid == "" {
				pid = fmt.Sprintf("%s.th.%d", turnID, idx)
			}
			out = append(out, s.renderThinkingLocked(pid, *part.Thinking, width)...)
		}
		if part.Markdown != nil && strings.TrimSpace(part.Markdown.Text) != "" {
			out = append(out, s.renderMarkdownBodyLocked(part.Markdown.Text, width)...)
		}
	}
	if len(turn.TerminalError) > 0 {
		for _, el := range turn.TerminalError {
			out = append(out, fgHex(s.pal.errorCol)+tui.TruncateToWidth(el, width, "…", false)+ansiReset)
		}
	}
	return out
}

func (s *session) renderToastLocked(toast fe.Toast, width int) []string {
	if width < 8 {
		width = 8
	}
	accent := s.pal.accent
	icon := "ℹ"
	switch toast.Level {
	case fe.ToastWarning:
		accent = s.pal.warning
		icon = "⚠"
	case fe.ToastError:
		accent = s.pal.errorCol
		icon = "✖"
	}
	innerW := max(4, width-2)
	bar := fgHex(accent) + bgHex(s.pal.panel) + "│" + ansiReset
	row := func(content string) string {
		return bar + bgHex(s.pal.panel) + " " + ansiReset + padRightBg(content, s.pal.panel, innerW)
	}
	text := strings.TrimSpace(toast.Text)
	if text == "" && len(toast.Lines) > 0 {
		var clean []string
		for _, l := range toast.Lines {
			if c := strings.TrimSpace(tui.StripTerminalSequences(l)); c != "" {
				clean = append(clean, c)
			}
		}
		text = strings.Join(clean, "\n")
	}
	if text == "" {
		return nil
	}
	wrapped := wrapPlain(text, max(4, innerW-2))
	out := make([]string, 0, len(wrapped))
	for i, wl := range wrapped {
		if i == 0 {
			out = append(out, row(fgHex(accent)+bgHex(s.pal.panel)+icon+" "+fgHex(s.pal.text)+wl+ansiReset))
		} else {
			out = append(out, row(fgHex(s.pal.text)+bgHex(s.pal.panel)+"  "+wl+ansiReset))
		}
	}
	return out
}

func (s *session) renderFormCardLocked(card fe.FormCard, width int) []string {
	if width < 12 {
		width = 12
	}
	innerW := max(6, width-2)
	bar := fgHex(s.pal.accent) + bgHex(s.pal.panel) + "│" + ansiReset
	row := func(content string) string {
		return bar + bgHex(s.pal.panel) + " " + ansiReset + padRightBg(content, s.pal.panel, innerW)
	}
	title := card.Title
	if title == "" {
		title = "Form"
	}
	out := []string{
		row(ansiBold + fgHex(s.pal.accent) + bgHex(s.pal.panel) + "? " + fgHex(s.pal.text) + title + ansiReset),
	}
	for _, sec := range card.Sections {
		if sec.Title != "" {
			out = append(out, row(ansiBold+fgHex(s.pal.muted)+bgHex(s.pal.panel)+sec.Title+ansiReset))
		}
		for _, f := range sec.Fields {
			if f.Label != "" {
				out = append(out, row(fgHex(s.pal.text)+bgHex(s.pal.panel)+f.Label+ansiReset))
			}
			for _, opt := range f.Options {
				lbl := "  · " + opt.Label
				if opt.Description != "" {
					lbl += " — " + opt.Description
				}
				out = append(out, row(fgHex(s.pal.muted)+bgHex(s.pal.panel)+tui.TruncateToWidth(lbl, innerW, "…", false)+ansiReset))
			}
		}
	}
	return out
}

func (s *session) renderSingleToolCardLocked(v fe.ToolCard, width int, forceOutput bool) []string {
	glyph, col := toolStatusGlyph(v.Status, s.pal)
	out := []string{
		fgHex(col) + glyph + " " + fgHex(s.pal.text) + tui.TruncateToWidth(v.Header, max(10, width-4), "…", false) + ansiReset,
	}
	if v.Diff != nil && strings.TrimSpace(v.Diff.Text) != "" {
		out = append(out, s.renderToolDiffLocked(v.Diff, width)...)
		return out
	}
	if len(v.Result) > 0 {
		out = append(out, v.Result...)
		return out
	}
	if (v.Expanded || forceOutput) && strings.TrimSpace(v.Output) != "" {
		lines := strings.Split(strings.TrimRight(strings.ReplaceAll(v.Output, "\r\n", "\n"), "\n"), "\n")
		limit := min(len(lines), 12)
		for _, ln := range lines[:limit] {
			clean := sanitizeTerminalLine(ln)
			out = append(out, fgHex(s.pal.dim)+"  │ "+fgHex(s.pal.muted)+tui.TruncateToWidth(clean, max(8, width-4), "…", false)+ansiReset)
		}
		if len(lines) > limit {
			out = append(out, fgHex(s.pal.dim)+fmt.Sprintf("  … (%d more lines)", len(lines)-limit)+ansiReset)
		}
	}
	return out
}

func (s *session) renderToolDiffLocked(diff *fe.Diff, width int) []string {
	innerW := max(8, width-4)
	bar := fgHex(s.pal.border) + bgHex(s.pal.panel) + "│" + ansiReset
	row := func(content string) string {
		return "  " + bar + bgHex(s.pal.panel) + " " + ansiReset + padRightBg(content, s.pal.panel, innerW)
	}
	var out []string
	if diff.Path != "" {
		out = append(out, row(fgHex(s.pal.muted)+bgHex(s.pal.panel)+ansiBold+diff.Path+ansiReset))
	}
	for _, raw := range strings.Split(strings.TrimRight(strings.ReplaceAll(diff.Text, "\r\n", "\n"), "\n"), "\n") {
		clean := sanitizeTerminalLine(raw)
		clipped := tui.TruncateToWidth(clean, innerW, "…", false)
		switch {
		case strings.HasPrefix(clean, "+++") || strings.HasPrefix(clean, "---"):
			out = append(out, row(fgHex(s.pal.dim)+bgHex(s.pal.panel)+clipped+ansiReset))
		case strings.HasPrefix(clean, "@@"):
			out = append(out, row(fgHex(s.pal.accent)+bgHex(s.pal.panel)+clipped+ansiReset))
		case strings.HasPrefix(clean, "+"):
			out = append(out, row(fgHex(s.pal.diffAdd)+bgHex(s.pal.panel)+clipped+ansiReset))
		case strings.HasPrefix(clean, "-"):
			out = append(out, row(fgHex(s.pal.diffDel)+bgHex(s.pal.panel)+clipped+ansiReset))
		default:
			out = append(out, row(fgHex(s.pal.muted)+bgHex(s.pal.panel)+clipped+ansiReset))
		}
	}
	return out
}

var reCalloutHeader = regexp.MustCompile(`(?i)^>\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*$`)

// renderMarkdownBodyLocked renders assistant Markdown with fenced code blocks on
// a tinted surface with language header, ATX headings, lists, blockquotes,
// GitHub/Slate callouts, horizontal rules, and inline bold/italic/code/links.
func (s *session) renderMarkdownBodyLocked(text string, width int) []string {
	if width < 4 {
		width = 4
	}
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	inFence := false
	fenceLang := ""
	var codeBuf []string

	flushCode := func() {
		bg := s.pal.panel
		bar := fgHex(s.pal.border) + bgHex(bg) + "│" + ansiReset
		innerW := max(4, width-2)
		if fenceLang != "" {
			hdr := fgHex(s.pal.muted) + bgHex(bg) + fenceLang + ansiReset
			out = append(out, bar+bgHex(bg)+" "+ansiReset+padRightBg(hdr, bg, innerW))
		}
		for _, cl := range codeBuf {
			styled := s.highlightCodeLineLocked(sanitizeTerminalLine(cl), bg)
			out = append(out, bar+bgHex(bg)+" "+ansiReset+padRightBg(styled, bg, innerW))
		}
		codeBuf = codeBuf[:0]
	}

	for i := 0; i < len(rawLines); i++ {
		raw := rawLines[i]
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				inFence = true
				fenceLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				codeBuf = codeBuf[:0]
			} else {
				flushCode()
				inFence = false
				fenceLang = ""
			}
			continue
		}
		if inFence {
			codeBuf = append(codeBuf, raw)
			continue
		}
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		// Pre-styled ANSI lines (e.g. callouts already decorated by pi-slate's MarkdownTransformer).
		if strings.Contains(raw, "\x1b[") {
			out = append(out, tui.WrapTextWithAnsi(raw, width)...)
			continue
		}
		// GitHub / Slate callouts: > [!NOTE], > [!TIP], > [!IMPORTANT], > [!WARNING], > [!CAUTION].
		if cm := reCalloutHeader.FindStringSubmatch(trimmed); cm != nil {
			kind := strings.ToUpper(cm[1])
			col := s.calloutColor(kind)
			label := strings.ToUpper(kind[:1]) + strings.ToLower(kind[1:])
			rail := fgHex(col) + "│" + ansiReset
			out = append(out, rail+" "+ansiBold+fgHex(col)+label+ansiReset)
			for i+1 < len(rawLines) {
				nextTrim := strings.TrimSpace(rawLines[i+1])
				if !strings.HasPrefix(nextTrim, ">") || reCalloutHeader.MatchString(nextTrim) {
					break
				}
				i++
				body := strings.TrimSpace(strings.TrimPrefix(nextTrim, ">"))
				if body == "" {
					out = append(out, rail)
					continue
				}
				for _, wl := range wrapPlain(body, max(4, width-2)) {
					out = append(out, rail+" "+s.renderInlineMarkdownLocked(wl))
				}
			}
			continue
		}
		// Horizontal rules.
		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			out = append(out, fgHex(s.pal.border)+strings.Repeat("─", min(width, 60))+ansiReset)
			continue
		}
		// ATX headings.
		if strings.HasPrefix(trimmed, "### ") {
			h := strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
			for _, wl := range wrapPlain(h, width) {
				out = append(out, ansiBold+fgHex(s.pal.text)+wl+ansiReset)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			h := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			for _, wl := range wrapPlain(h, width) {
				out = append(out, ansiBold+fgHex(s.pal.accent)+wl+ansiReset)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "# ") {
			h := strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
			for _, wl := range wrapPlain(h, width) {
				out = append(out, ansiBold+ansiUnderline+fgHex(s.pal.accent)+wl+ansiReset)
			}
			continue
		}
		// Blockquotes.
		if strings.HasPrefix(trimmed, "> ") || trimmed == ">" {
			q := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			for _, wl := range wrapPlain(q, max(4, width-2)) {
				out = append(out, fgHex(s.pal.border)+"│"+ansiReset+" "+fgHex(s.pal.muted)+ansiItalic+wl+ansiReset)
			}
			continue
		}
		// Unordered bullet lists.
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			indent := min(8, len(raw)-len(strings.TrimLeft(raw, " ")))
			lead := strings.Repeat(" ", indent)
			body := trimmed[2:]
			avail := max(4, width-indent-2)
			for idx, wl := range wrapPlain(body, avail) {
				if idx == 0 {
					out = append(out, lead+fgHex(s.pal.accent)+"•"+ansiReset+" "+s.renderInlineMarkdownLocked(wl))
				} else {
					out = append(out, lead+"  "+s.renderInlineMarkdownLocked(wl))
				}
			}
			continue
		}
		// Ordered lists (`1. item`).
		if dot := strings.Index(trimmed, ". "); dot > 0 && dot <= 3 {
			allDigits := true
			for _, r := range trimmed[:dot] {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				numPrefix := trimmed[:dot+2]
				body := trimmed[dot+2:]
				avail := max(4, width-len(numPrefix))
				pad := strings.Repeat(" ", len(numPrefix))
				for idx, wl := range wrapPlain(body, avail) {
					if idx == 0 {
						out = append(out, fgHex(s.pal.muted)+numPrefix+ansiReset+s.renderInlineMarkdownLocked(wl))
					} else {
						out = append(out, pad+s.renderInlineMarkdownLocked(wl))
					}
				}
				continue
			}
		}
		// Normal paragraph text with inline formatting.
		for _, wl := range wrapPlain(raw, width) {
			out = append(out, s.renderInlineMarkdownLocked(wl))
		}
	}
	if inFence && len(codeBuf) > 0 {
		flushCode()
	}
	return out
}

func (s *session) calloutColor(kind string) string {
	switch kind {
	case "TIP":
		return s.pal.success
	case "IMPORTANT":
		return s.pal.keyword
	case "WARNING":
		return s.pal.warning
	case "CAUTION":
		return s.pal.errorCol
	default:
		return s.pal.accent
	}
}

func (s *session) highlightCodeLineLocked(line, bg string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "--") {
		return fgHex(s.pal.dim) + bgHex(bg) + ansiItalic + line + ansiReset
	}
	var b strings.Builder
	base := fgHex(s.pal.codeText) + bgHex(bg)
	b.WriteString(base)
	for i := 0; i < len(line); {
		ch := line[i]
		if ch == '"' || ch == '\'' || ch == '`' {
			quote := ch
			j := i + 1
			for j < len(line) {
				if line[j] == '\\' && j+1 < len(line) {
					j += 2
					continue
				}
				if line[j] == quote {
					j++
					break
				}
				j++
			}
			b.WriteString(fgHex(s.pal.success) + bgHex(bg) + line[i:j] + base)
			i = j
			continue
		}
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' {
			j := i + 1
			for j < len(line) && ((line[j] >= 'a' && line[j] <= 'z') || (line[j] >= 'A' && line[j] <= 'Z') || (line[j] >= '0' && line[j] <= '9') || line[j] == '_') {
				j++
			}
			word := line[i:j]
			if isCodeKeyword(word) {
				b.WriteString(fgHex(s.pal.keyword) + bgHex(bg) + word + base)
			} else {
				b.WriteString(word)
			}
			i = j
			continue
		}
		b.WriteByte(ch)
		i++
	}
	b.WriteString(ansiReset)
	return b.String()
}

func isCodeKeyword(w string) bool {
	switch w {
	case "func", "return", "if", "else", "for", "range", "switch", "case", "type", "struct", "interface", "package", "import", "var", "const", "defer", "go", "select",
		"function", "let", "async", "await", "export", "from", "class", "new", "try", "catch", "throw",
		"def", "elif", "while", "with", "as", "in", "not", "and", "or", "True", "False", "None",
		"true", "false", "null", "nil":
		return true
	default:
		return false
	}
}

func (s *session) renderInlineMarkdownLocked(line string) string {
	var b strings.Builder
	baseFg := fgHex(s.pal.text)
	b.WriteString(baseFg)
	for i := 0; i < len(line); {
		// Inline code: `code`
		if line[i] == '`' {
			if end := strings.IndexByte(line[i+1:], '`'); end >= 0 {
				code := line[i+1 : i+1+end]
				b.WriteString(fgHex(s.pal.accent) + bgHex(s.pal.surface) + code + ansiReset + baseFg)
				i += end + 2
				continue
			}
		}
		// Bold: **text**
		if i+1 < len(line) && line[i] == '*' && line[i+1] == '*' {
			if end := strings.Index(line[i+2:], "**"); end >= 0 {
				b.WriteString(ansiBold + line[i+2:i+2+end] + ansiReset + baseFg)
				i += end + 4
				continue
			}
		}
		// Italic: *text*
		if line[i] == '*' && (i+1 >= len(line) || line[i+1] != '*') {
			if end := strings.IndexByte(line[i+1:], '*'); end > 0 {
				b.WriteString(ansiItalic + line[i+1:i+1+end] + ansiReset + baseFg)
				i += end + 2
				continue
			}
		}
		// Link: [label](url)
		if line[i] == '[' {
			if closeBracket := strings.IndexByte(line[i+1:], ']'); closeBracket > 0 {
				after := i + 1 + closeBracket + 1
				if after < len(line) && line[after] == '(' {
					if closeParen := strings.IndexByte(line[after+1:], ')'); closeParen > 0 {
						label := line[i+1 : i+1+closeBracket]
						url := line[after+1 : after+1+closeParen]
						b.WriteString(ansiUnderline + fgHex(s.pal.link) + label + ansiReset + fgHex(s.pal.dim) + " (" + url + ")" + ansiReset + baseFg)
						i = after + 1 + closeParen + 1
						continue
					}
				}
			}
		}
		b.WriteByte(line[i])
		i++
	}
	b.WriteString(ansiReset)
	return b.String()
}

func wrapPlain(text string, maxCols int) []string {
	if maxCols <= 0 {
		maxCols = 1
	}
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if line == "" {
			out = append(out, "")
			continue
		}
		out = append(out, tui.WrapTextWithAnsi(line, maxCols)...)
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

func utf16OffsetToByteOffset(text string, utf16Off int) int {
	if utf16Off <= 0 {
		return 0
	}
	u := 0
	for i, r := range text {
		if u >= utf16Off {
			return i
		}
		u += utf16.RuneLen(r)
	}
	return len(text)
}

// renderWrappedEditorLines soft-wraps multiline text to contentWidth with exact
// UTF-16 inverse-video cursor tracking across wrapped rows and caps height to maxRows.
func renderWrappedEditorLines(text string, cursorUTF16, contentWidth, maxRows int, textHex string) []string {
	if contentWidth < 1 {
		contentWidth = 1
	}
	if maxRows < 1 {
		maxRows = 6
	}
	byteOff := utf16OffsetToByteOffset(text, cursorUTF16)

	type cell struct {
		ch     string
		cursor bool
	}
	var rows [][]cell
	curRow := make([]cell, 0, contentWidth)
	curW := 0
	cursorRow := 0
	placedCursor := false

	flush := func() {
		rows = append(rows, curRow)
		curRow = make([]cell, 0, contentWidth)
		curW = 0
	}

	for i := 0; i < len(text); {
		r, sz := utf8.DecodeRuneInString(text[i:])
		isCur := i == byteOff
		if r == '\n' {
			if isCur {
				if curW+1 > contentWidth && curW > 0 {
					flush()
				}
				curRow = append(curRow, cell{ch: " ", cursor: true})
				cursorRow = len(rows)
				placedCursor = true
			}
			flush()
			i += sz
			continue
		}
		if r == '\r' {
			i += sz
			continue
		}
		disp := string(r)
		if r == '\t' {
			disp = "    "
		} else if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			disp = fmt.Sprintf("\\x%02x", r)
		}
		rw := tui.VisibleWidth(disp)
		if rw <= 0 {
			rw = 1
		}
		if curW+rw > contentWidth && curW > 0 {
			flush()
		}
		if isCur {
			cursorRow = len(rows)
			placedCursor = true
		}
		curRow = append(curRow, cell{ch: disp, cursor: isCur})
		curW += rw
		i += sz
	}
	if !placedCursor {
		if curW+1 > contentWidth && curW > 0 {
			flush()
		}
		curRow = append(curRow, cell{ch: " ", cursor: true})
		cursorRow = len(rows)
	}
	rows = append(rows, curRow)

	if len(rows) > maxRows {
		start := cursorRow - maxRows + 1
		if start < 0 {
			start = 0
		}
		if start+maxRows > len(rows) {
			start = len(rows) - maxRows
		}
		rows = rows[start : start+maxRows]
	}

	fg := fgHex(textHex)
	out := make([]string, 0, len(rows))
	for _, rc := range rows {
		var b strings.Builder
		b.WriteString(fg)
		for _, c := range rc {
			if c.cursor {
				b.WriteString("\x1b[7m")
				b.WriteString(c.ch)
				b.WriteString("\x1b[27m")
			} else {
				b.WriteString(c.ch)
			}
		}
		b.WriteString(ansiReset)
		out = append(out, b.String())
	}
	return out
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
		contentW := max(1, inner-3) // 3-cell prefix: " › " or "   "
		maxRows := max(4, s.rows/3)
		wrapped := renderWrappedEditorLines(ed.Text, ed.Cursor, contentW, maxRows, s.pal.text)
		for i, ln := range wrapped {
			prefix := "   "
			if i == 0 {
				prefix = " " + fgHex(s.pal.accent) + "›" + ansiReset + " "
			}
			out = append(out, paint("│")+tui.TruncateToWidth(prefix+ln, inner, "", true)+paint("│"))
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
			row = bgHex(s.pal.selected) + ansiBold + fgHex(s.pal.accent) + tui.TruncateToWidth(label, inner, "…", true) + ansiReset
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
			row = bgHex(s.pal.selected) + ansiBold + fgHex(s.pal.accent) + tui.TruncateToWidth(line, inner, "…", true) + ansiReset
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
		for col := range columns {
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
		for col := range w {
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
		for x := range 7 {
			idx := int(math.Round(3.5 + 3.5*math.Sin(float64(x-step)*math.Pi/4.0)))
			b.WriteRune(blocks[max(0, min(7, idx))])
		}
		return b.String()
	}
}

// sanitizeTerminalLine replaces tabs with 4 spaces and escapes C0/C1 control bytes
// (including ESC) so untrusted tool output, diffs, and code blocks cannot corrupt the frame.
func sanitizeTerminalLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r == '\r':
			continue
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			fmt.Fprintf(&b, "\\x%02x", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
