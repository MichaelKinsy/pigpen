package guardrails

import (
	"strconv"
	"strings"
	"time"
)

// The permission gate's confirmation dialog
// (extensions/permission-gate/prompt.ts): a numbered, scrollable view of the
// flagged command, the key map, and the input guard that keeps keys typed for
// the editor from answering a prompt that just opened.

// DefaultInputGuardMs is the quiet period before a prompt accepts an answer.
const DefaultInputGuardMs = 1000

// COMMAND_VIEWPORT_LINES is how many command rows the dialog shows.
const COMMAND_VIEWPORT_LINES = 12

// NumberedWrappedRow is one rendered row of the command, tagged with the
// logical line it came from.
type NumberedWrappedRow struct {
	LogicalLineNumber int
	Rendered          string
}

// CommandViewportState is the scroll geometry of the command block.
type CommandViewportState struct {
	MaxScrollOffset   int
	PinnedRows        []NumberedWrappedRow
	ScrollWindowLines int
	ScrollableRows    []NumberedWrappedRow
}

// NewInputGuard returns the quiet-period check: it reports whether input was
// quiet for quietMs beforehand, and every call restarts the window. 0 disables.
func NewInputGuard(quietMs int, now func() int64) func() bool {
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	lastActivity := now()
	return func() bool {
		current := now()
		armed := current-lastActivity >= int64(quietMs)
		lastActivity = current
		return armed
	}
}

// PermissionPromptComponent is the confirmation dialog. Now is the clock the
// input guard reads; nil uses the wall clock.
type PermissionPromptComponent struct {
	Command      string
	Description  string
	InputGuardMs int
	Now          func() int64
	Theme        Theme

	armed        bool
	scrollOffset int
	width        int
	tick         func() bool
}

// NewPermissionPromptComponent returns the dialog for one command.
func NewPermissionPromptComponent(command, description string, inputGuardMs int) *PermissionPromptComponent {
	return &PermissionPromptComponent{
		Command:      command,
		Description:  description,
		InputGuardMs: inputGuardMs,
		width:        80,
	}
}

func (c *PermissionPromptComponent) theme() Theme {
	if c.Theme.Fg == nil {
		return Theme{Fg: func(_, text string) string { return text }}
	}
	return c.Theme
}

// Render lays the dialog out at width columns.
func (c *PermissionPromptComponent) Render(width int) []string {
	if width < 1 {
		width = 1
	}
	c.width = width
	theme := c.theme()
	contentWidth := width - 4
	if contentWidth < 1 {
		contentWidth = 1
	}

	state := getCommandViewportState(c.Command, contentWidth, theme)
	if c.scrollOffset > state.MaxScrollOffset {
		c.scrollOffset = state.MaxScrollOffset
	}
	if c.scrollOffset < 0 {
		c.scrollOffset = 0
	}

	end := c.scrollOffset + state.ScrollWindowLines
	if end > len(state.ScrollableRows) {
		end = len(state.ScrollableRows)
	}
	visibleScrollable := state.ScrollableRows[c.scrollOffset:end]
	visible := append(append([]NumberedWrappedRow{}, state.PinnedRows...), visibleScrollable...)
	linesBelow := len(state.ScrollableRows) - end

	topLabel := ""
	if c.scrollOffset > 0 {
		topLabel = "↑ " + strconv.Itoa(c.scrollOffset) + " more"
	}
	bottomLabel := ""
	if linesBelow > 0 {
		bottomLabel = "↓ " + strconv.Itoa(linesBelow) + " more"
	}

	border := theme.Fg("error", strings.Repeat("─", width))
	lines := []string{
		border,
		" " + theme.Fg("error", "Dangerous Command Detected"),
		"",
		" " + theme.Fg("warning", "This command contains "+c.Description+":"),
		"",
		buildRightAlignedBorder(width, func(s string) string { return theme.Fg("dim", s) }, topLabel),
	}
	for _, row := range visible {
		lines = append(lines, " "+row.Rendered)
	}
	lines = append(lines,
		buildRightAlignedBorder(width, func(s string) string { return theme.Fg("dim", s) }, bottomLabel),
		"",
		" "+theme.Fg("text", "Allow execution?"),
		"",
		" "+theme.Fg("dim", "↑/↓ or j/k: scroll • y/enter: allow • a: session • n/esc: deny • s: decline & stop"),
		border,
	)
	return lines
}

// HandleInput consumes one key. done is true when the key answered the prompt;
// the answer is empty while the input guard is still locked.
func (c *PermissionPromptComponent) HandleInput(data string) (answer string, done bool) {
	if c.Now == nil {
		c.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if c.tick == nil {
		c.tick = NewInputGuard(c.InputGuardMs, c.Now)
	}
	c.armed = c.tick()

	decide := func(result string) (string, bool) {
		if !c.armed {
			return "", false
		}
		return result, true
	}

	switch {
	case data == "\x1b[A" || data == "k":
		if c.scrollOffset > 0 {
			c.scrollOffset--
		}
		return "", false
	case data == "\x1b[B" || data == "j":
		if c.scrollOffset < c.maxScrollOffset() {
			c.scrollOffset++
		}
		return "", false
	case data == "\r" || data == "\n" || data == "y" || data == "Y":
		return decide("allow")
	case data == "a" || data == "A":
		return decide("allow-session")
	case data == "\x1b" || data == "n" || data == "N":
		return decide("deny")
	case data == "s" || data == "S":
		return decide("stop")
	}
	return "", false
}




func (c *PermissionPromptComponent) maxScrollOffset() int {
	contentWidth := c.width - 4
	if contentWidth < 1 {
		contentWidth = 1
	}
	return getCommandViewportState(c.Command, contentWidth, c.theme()).MaxScrollOffset
}

// buildNumberedWrappedLines numbers each logical line and wraps it to textWidth.
func buildNumberedWrappedLines(command string, contentWidth int, theme Theme) []NumberedWrappedRow {
	logicalLines := strings.Split(command, "\n")
	lineNumberWidth := len(strconv.Itoa(len(logicalLines)))
	if lineNumberWidth < 2 {
		lineNumberWidth = 2
	}
	textWidth := contentWidth - lineNumberWidth - 1
	if textWidth < 1 {
		textWidth = 1
	}

	rows := []NumberedWrappedRow{}
	for index, logicalLine := range logicalLines {
		lineNumber := index + 1
		wrapped := wrapText(theme.Fg("text", logicalLine), textWidth)
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		prefix := theme.Fg("dim", padStart(strconv.Itoa(lineNumber), lineNumberWidth))
		for _, line := range wrapped {
			rows = append(rows, NumberedWrappedRow{LogicalLineNumber: lineNumber, Rendered: prefix + " " + line})
		}
	}
	return rows
}

// getCommandViewportState pins the first logical line and scrolls the rest.
func getCommandViewportState(command string, contentWidth int, theme Theme) CommandViewportState {
	numbered := buildNumberedWrappedLines(command, contentWidth, theme)
	pinned := []NumberedWrappedRow{}
	scrollable := []NumberedWrappedRow{}
	for _, row := range numbered {
		if row.LogicalLineNumber == 1 {
			pinned = append(pinned, row)
			continue
		}
		scrollable = append(scrollable, row)
	}
	window := COMMAND_VIEWPORT_LINES - len(pinned)
	if window < 0 {
		window = 0
	}
	offset := len(scrollable) - window
	if offset < 0 {
		offset = 0
	}
	return CommandViewportState{
		MaxScrollOffset:   offset,
		PinnedRows:        pinned,
		ScrollWindowLines: window,
		ScrollableRows:    scrollable,
	}
}

// buildRightAlignedBorder is a border line with its label at the right edge.
func buildRightAlignedBorder(width int, themeLine func(string) string, label string) string {
	if width < 1 {
		width = 1
	}
	truncated := truncateToWidth(label, width)
	remaining := width - visibleWidth(truncated)
	if remaining < 0 {
		remaining = 0
	}
	return themeLine(strings.Repeat("─", remaining) + truncated)
}

// wrapText breaks text into rows of at most width runes.
// ponytail: plain rune wrapping, no ANSI-aware widths or word boundaries; the
// command block is plain text, so nothing here needs them.
func wrapText(text string, width int) []string {
	if width < 1 {
		width = 1
	}
	if text == "" {
		return []string{""}
	}
	runes := []rune(text)
	rows := make([]string, 0, (len(runes)/width)+1)
	for len(runes) > width {
		rows = append(rows, string(runes[:width]))
		runes = runes[width:]
	}
	return append(rows, string(runes))
}

func truncateToWidth(text string, width int) string {
	runes := []rune(text)
	if len(runes) <= width {
		return text
	}
	if width <= 0 {
		return ""
	}
	return string(runes[:width])
}

func visibleWidth(text string) int { return len([]rune(text)) }

func padStart(text string, width int) string {
	for len(text) < width {
		text = " " + text
	}
	return text
}
