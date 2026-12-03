package guardrails

import (
	"strings"
	"time"
	"unicode/utf8"
)

// The path-access confirmation dialog (extensions/path-access/prompt.ts): one
// option per row with its shortcut, a collapsed command row that expands on x,
// and the same input guard the permission gate uses.

// PromptOption is one answer the dialog offers. Key is its single-key shortcut.
type PromptOption struct {
	Label  string
	Result string
	Key    string
}

// FILE_OPTIONS are the file tools' answers: file and directory grants.
var FILE_OPTIONS = []PromptOption{
	{Label: "Allow once", Result: "allow-file-once", Key: "o"},
	{Label: "Allow file this session", Result: "allow-file-session", Key: "f"},
	{Label: "Allow file always", Result: "allow-file-always", Key: "F"},
	{Label: "Allow directory this session", Result: "allow-dir-session", Key: "d"},
	{Label: "Allow directory always", Result: "allow-dir-always", Key: "D"},
	{Label: "Deny", Result: "deny"},
}

// DIR_OPTIONS are the directory tools' answers (ls, find).
var DIR_OPTIONS = []PromptOption{
	{Label: "Allow once", Result: "allow-dir-once", Key: "o"},
	{Label: "Allow directory this session", Result: "allow-dir-session", Key: "d"},
	{Label: "Allow directory always", Result: "allow-dir-always", Key: "D"},
	{Label: "Deny", Result: "deny"},
}

// DisabledPromptOption is an offered answer plus whether it is unavailable.
type DisabledPromptOption struct {
	PromptOption
	Disabled bool
}

// PromptOptions is the answers for one prompt: directory grants are omitted when
// the directory is not grantable, and "always" is disabled while the project is
// not trusted.
func PromptOptions(showFileOptions, dirGrantable, alwaysEnabled bool) []DisabledPromptOption {
	options := DIR_OPTIONS
	if showFileOptions {
		options = FILE_OPTIONS
	}
	out := make([]DisabledPromptOption, 0, len(options))
	for _, option := range options {
		if !dirGrantable && (option.Result == "allow-dir-session" || option.Result == "allow-dir-always") {
			continue
		}
		out = append(out, DisabledPromptOption{
			PromptOption: option,
			Disabled:     !alwaysEnabled && strings.HasSuffix(option.Result, "-always"),
		})
	}
	return out
}

// PathAccessPromptOptions is the dialog's inputs. A nil grant switch is
// upstream's `?? true`: absent means enabled.
type PathAccessPromptOptions struct {
	Command       string
	DirGrantable  *bool
	AlwaysEnabled *bool
	InputGuardMs  int
}

func (o PathAccessPromptOptions) dirGrantable() bool {
	return o.DirGrantable == nil || *o.DirGrantable
}

func (o PathAccessPromptOptions) alwaysEnabled() bool {
	return o.AlwaysEnabled == nil || *o.AlwaysEnabled
}

// PathAccessPromptComponent is the outside-path dialog. Now is the clock the
// input guard reads; nil uses the wall clock.
type PathAccessPromptComponent struct {
	ToolName        string
	DisplayPath     string
	DisplayDir      string
	Cwd             string
	ShowFileOptions bool
	Options         PathAccessPromptOptions
	Now             func() int64
	Theme           Theme
	Bg              func(token, text string) string
	Bold            func(text string) string

	armed           bool
	tick            func() bool
	selectedIndex   int
	commandExpanded bool
	commandCanExpand bool
}

// NewPathAccessPromptComponent returns the dialog for one outside path.
func NewPathAccessPromptComponent(toolName, displayPath, displayDir, cwd string, showFileOptions bool, options PathAccessPromptOptions) *PathAccessPromptComponent {
	return &PathAccessPromptComponent{
		ToolName:        toolName,
		DisplayPath:     displayPath,
		DisplayDir:      displayDir,
		Cwd:             cwd,
		ShowFileOptions: showFileOptions,
		Options:         options,
	}
}

func (c *PathAccessPromptComponent) theme() Theme {
	if c.Theme.Fg == nil {
		return Theme{Fg: func(_, text string) string { return text }}
	}
	return c.Theme
}

func (c *PathAccessPromptComponent) bg() func(token, text string) string {
	if c.Bg == nil {
		return func(_, text string) string { return text }
	}
	return c.Bg
}

func (c *PathAccessPromptComponent) bold() func(text string) string {
	if c.Bold == nil {
		return func(text string) string { return text }
	}
	return c.Bold
}

func (c *PathAccessPromptComponent) promptOptions() []DisabledPromptOption {
	return PromptOptions(c.ShowFileOptions, c.Options.dirGrantable(), c.Options.alwaysEnabled())
}

// Render lays the dialog out at width columns, inside a rounded border.
func (c *PathAccessPromptComponent) Render(width int) []string {
	if width < 1 {
		width = 1
	}
	theme := c.theme()
	innerWidth := width - 2
	if innerWidth < 1 {
		innerWidth = 1
	}
	contentWidth := width - 4
	if contentWidth < 1 {
		contentWidth = 1
	}
	textContentWidth := contentWidth - 2
	if textContentWidth < 1 {
		textContentWidth = 1
	}

	normalizedCommand := ""
	if c.Options.Command != "" {
		normalizedCommand = normalizePromptCommand(c.Options.Command)
	}

	var body []string
	body = append(body,
		" "+theme.Fg("warning", c.bold()("Outside Workspace Access")),
		"",
		" "+theme.Fg("text", "`"+c.ToolName+"` targets a path outside the working directory."),
	)
	if normalizedCommand != "" {
		collapsed := collapsedCommandRow(normalizedCommand, textContentWidth)
		c.commandCanExpand = collapsed.Truncated
		if c.commandExpanded {
			body = append(body, " "+theme.Fg("dim", expandedCommandRow(normalizedCommand)))
		} else {
			body = append(body, " "+theme.Fg("dim", collapsed.Text))
		}
	} else {
		c.commandCanExpand = false
	}
	body = append(body,
		"",
		" "+theme.Fg("dim", "  Cwd:  "+displayCwd(c.Cwd)),
		" "+theme.Fg("dim", "  Path: "+c.DisplayPath),
		" "+theme.Fg("dim", "  Dir:  "+c.DisplayDir),
		"",
	)

	options := c.promptOptions()
	available := contentWidth - 1
	if available < 1 {
		available = 1
	}
	for index, option := range options {
		key := " "
		if option.Key != "" {
			key = option.Key
		}
		raw := " " + key + " " + option.Label
		if option.Disabled {
			raw += " (project not trusted)"
		}
		raw += " "
		truncated := truncateVisibleEnd(raw, available)
		styled := theme.Fg("dim", truncated)
		if index == c.selectedIndex && !option.Disabled {
			styled = c.bg()("selectedBg", theme.Fg("accent", truncated))
		}
		pad := available - visibleWidth(truncated)
		if pad < 0 {
			pad = 0
		}
		body = append(body, " "+styled+strings.Repeat(" ", pad))
	}
	if hasDisabled(options) {
		body = append(body, " "+theme.Fg("dim", `"Always" grants are saved in this project's settings, which are ignored because this folder is not trusted. Use /trust and restart Pi to enable them.`))
	}

	commandToggleHint := ""
	if c.commandCanExpand {
		if c.commandExpanded {
			commandToggleHint = "x collapse command"
		} else {
			commandToggleHint = "x expand command"
		}
	}
	shortcuts := []string{}
	for _, option := range options {
		if option.Key != "" && !option.Disabled {
			shortcuts = append(shortcuts, option.Key)
		}
	}
	hints := "↑/↓/Tab · Enter · " + strings.Join(shortcuts, "/") + " · Esc deny"
	if commandToggleHint != "" {
		hints += "\n" + commandToggleHint
	}
	body = append(body, "", " "+theme.Fg("dim", hints))

	border := func(s string) string { return theme.Fg("warning", s) }
	lines := []string{border("╭" + strings.Repeat("─", innerWidth) + "╮")}
	for _, line := range body {
		pad := contentWidth - visibleWidth(line)
		if pad < 0 {
			pad = 0
		}
		lines = append(lines, border("│")+" "+line+strings.Repeat(" ", pad)+" "+border("│"))
	}
	return append(lines, border("╰"+strings.Repeat("─", innerWidth)+"╯"))
}

// HandleInput consumes one key. done is true when the key answered the prompt;
// the answer is empty while the input guard is still locked.
func (c *PathAccessPromptComponent) HandleInput(data string) (answer string, done bool) {
	if c.Now == nil {
		c.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if c.tick == nil {
		c.tick = NewInputGuard(c.Options.InputGuardMs, c.Now)
	}
	c.armed = c.tick()

	options := c.promptOptions()
	moveLinear := func(direction int) {
		if len(options) == 0 {
			return
		}
		for i := 0; i < len(options); i++ {
			c.selectedIndex = (c.selectedIndex + direction + len(options)) % len(options)
			if !options[c.selectedIndex].Disabled {
				return
			}
		}
	}
	decide := func(result string) (string, bool) {
		if !c.armed {
			return "", false
		}
		return result, true
	}

	switch {
	case data == "\x1b[A" || data == "\x1b[D" || data == "k" || data == "h" || data == "\x1b[Z":
		moveLinear(-1)
		return "", false
	case data == "\x1b[B" || data == "\x1b[C" || data == "j" || data == "l" || data == "\t":
		moveLinear(1)
		return "", false
	case (data == "x" || data == "X") && c.commandCanExpand:
		c.commandExpanded = !c.commandExpanded
		return "", false
	}

	for _, option := range options {
		if option.Key != "" && option.Key == data && !option.Disabled {
			return decide(option.Result)
		}
	}
	if data == "\r" || data == "\n" {
		if c.selectedIndex < len(options) && !options[c.selectedIndex].Disabled {
			return decide(options[c.selectedIndex].Result)
		}
		return "", false
	}
	if data == "\x1b" {
		return decide("deny")
	}
	return "", false
}

func hasDisabled(options []DisabledPromptOption) bool {
	for _, option := range options {
		if option.Disabled {
			return true
		}
	}
	return false
}

// displayCwd collapses the home directory to ~ for display.
func displayCwd(cwd string) string {
	home := homeDir()
	if cwd == home {
		return "~"
	}
	if strings.HasPrefix(cwd, home+"/") || strings.HasPrefix(cwd, home+`\`) {
		return "~" + cwd[len(home):]
	}
	return cwd
}

// MAX_COMMAND_DISPLAY_WIDTH caps the command row before the width is applied.
const MAX_COMMAND_DISPLAY_WIDTH = 500

// ELLIPSIS marks a truncated command.
const ELLIPSIS = "…"

// CommandRow is the collapsed command line and whether it lost text.
type CommandRow struct {
	Text      string
	Truncated bool
}

func truncateVisibleEnd(text string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if visibleWidth(text) <= maxWidth {
		return text
	}
	if maxWidth <= visibleWidth(ELLIPSIS) {
		return ELLIPSIS
	}
	var builder strings.Builder
	width := 0
	for _, char := range text {
		charWidth := utf8.RuneLen(char)
		if charWidth < 1 {
			charWidth = 1
		}
		if width+charWidth+visibleWidth(ELLIPSIS) > maxWidth {
			break
		}
		builder.WriteRune(char)
		width += charWidth
	}
	return builder.String() + ELLIPSIS
}

// normalizeCommand collapses newlines, tabs and repeated spaces, and escapes
// terminal control characters so a command cannot repaint the dialog.
func normalizePromptCommand(command string) string {
	collapsed := strings.ReplaceAll(command, "\r\n", "\n")
	collapsed = replaceRuns(collapsed, "\r\n", " ⏎ ")
	collapsed = strings.ReplaceAll(collapsed, "\t", " ")
	for strings.Contains(collapsed, "  ") {
		collapsed = strings.ReplaceAll(collapsed, "  ", " ")
	}
	collapsed = strings.TrimSpace(collapsed)

	var safe strings.Builder
	for _, char := range collapsed {
		switch {
		case char == 0x1b:
			safe.WriteRune('␛')
		case char <= 0x1f || char == 0x7f:
			safe.WriteRune('�')
		default:
			safe.WriteRune(char)
		}
	}
	return safe.String()
}

// replaceRuns replaces every run of one or more runes in set with replacement.
func replaceRuns(text, set, replacement string) string {
	var out strings.Builder
	inRun := false
	for _, char := range text {
		if strings.ContainsRune(set, char) {
			if !inRun {
				out.WriteString(replacement)
				inRun = true
			}
			continue
		}
		inRun = false
		out.WriteRune(char)
	}
	return out.String()
}

func collapsedCommandRow(command string, contentWidth int) CommandRow {
	prefix := "  Command: "
	if visibleWidth(prefix) >= contentWidth {
		return CommandRow{Text: truncateVisibleEnd(prefix, contentWidth), Truncated: true}
	}
	capped := truncateVisibleEnd(command, MAX_COMMAND_DISPLAY_WIDTH)
	commandWidth := contentWidth - visibleWidth(prefix)
	if commandWidth < 0 {
		commandWidth = 0
	}
	return CommandRow{
		Text: prefix + truncateVisibleEnd(capped, commandWidth),
		Truncated: visibleWidth(command) > MAX_COMMAND_DISPLAY_WIDTH ||
			visibleWidth(command) > commandWidth,
	}
}

func expandedCommandRow(command string) string { return "  Command: " + command }
