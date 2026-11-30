package frontend

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// completionItem is a parsed autocomplete suggestion row extracted from PiG's
// dock.below SelectList output so we can redraw it inside Hermes's FloatBox
// above the ❯ composer.
type completionItem struct {
	selected bool
	name     string
	desc     string
}

var selectLineRe = regexp.MustCompile(`^\s*(→)?\s*(\S+)(?:\s{2,}(.*))?$`)

// parseAutocompleteLines extracts structured autocomplete rows from the leading
// lines of PiG's dock.below node (which PiG's Editor.frontendParts emits when
// the autocomplete popup is open).
//
// Returns (items, remainingFooterOrWidgetLines).
func parseAutocompleteLines(lines []string) ([]completionItem, []string) {
	if len(lines) == 0 {
		return nil, nil
	}
	// PiG's SelectList renders one row per visible item; the active item starts
	// with "→ " (after padding) and optional footer "(N/M)" scroll hint.
	// Detect whether lines start with a SelectList (must contain a row with "→ "
	// within the first 20 rows).
	hasArrow := false
	scanLimit := len(lines)
	if scanLimit > 22 {
		scanLimit = 22
	}
	for i := 0; i < scanLimit; i++ {
		plain := strings.TrimSpace(stripANSI(lines[i]))
		if strings.HasPrefix(plain, "→ ") {
			hasArrow = true
			break
		}
	}
	if !hasArrow {
		return nil, lines
	}

	var items []completionItem
	consumed := 0
	for i, raw := range lines {
		plain := strings.TrimRight(stripANSI(raw), " \t")
		trimmed := strings.TrimSpace(plain)
		if trimmed == "" {
			consumed = i + 1
			continue
		}
		// PiG SelectList scroll indicator line: "(1/12)" or "  (1/12) ↑↓..."
		if strings.HasPrefix(trimmed, "(") && strings.Contains(trimmed, "/") && strings.Contains(trimmed, ")") {
			consumed = i + 1
			break
		}
		// Heuristic: if we hit our Hermes footer line (contains "☤" or "⚔" or "/ cmds"),
		// stop consuming autocomplete rows.
		if strings.Contains(trimmed, "/ cmds") || strings.Contains(trimmed, "enter steer") {
			break
		}
		m := selectLineRe.FindStringSubmatch(plain)
		if m == nil {
			break
		}
		items = append(items, completionItem{
			selected: m[1] == "→",
			name:     m[2],
			desc:     strings.TrimSpace(m[3]),
		})
		consumed = i + 1
	}
	if len(items) == 0 {
		return nil, lines
	}
	return items, lines[consumed:]
}

// renderCompletionsFloatBox renders Hermes's floating double-bordered command
// suggestion box ABOVE the composer, matching ui-tui/src/components/appOverlays.tsx:
//   - Double border (╔═══╗ / ║ ... ║ / ╚═══╝) in theme.primary
//   - Two-column aligned layout: command name (bold label color) + description (muted)
//   - Active row highlighted with theme.selectedBg chip
func renderCompletionsFloatBox(items []completionItem, width int, p palette, isSlash bool) []string {
	if len(items) == 0 {
		return nil
	}
	boxInnerW := width - 6 // 1 left margin + "║ " + inner + " ║" + 1 right margin
	if boxInnerW < 20 {
		boxInnerW = 20
	}

	// Compute aligned name column width.
	nameW := 0
	displays := make([]string, len(items))
	for i, it := range items {
		disp := it.name
		if isSlash && !strings.HasPrefix(disp, "/") {
			disp = "/" + disp
		}
		displays[i] = disp
		if w := visibleWidth(disp); w > nameW {
			nameW = w
		}
	}
	nameW += 2 // gap between name and description
	if maxName := boxInnerW / 2; nameW > maxName && maxName >= 10 {
		nameW = maxName
	}
	descW := boxInnerW - nameW - 1
	if descW < 8 {
		descW = 8
	}

	rows := make([]string, 0, len(items))
	for i, it := range items {
		disp := truncatePlain(displays[i], nameW-1)
		namePad := nameW - visibleWidth(disp)
		if namePad < 1 {
			namePad = 1
		}
		desc := truncatePlain(it.desc, descW)

		if it.selected {
			bg := bgSeq(p.selectedBg)
			nameCol := "\x1b[1m" + fgSeq(p.primary) + " " + disp + strings.Repeat(" ", namePad) + "\x1b[22m"
			descCol := fgSeq(p.text) + desc
			line := bg + nameCol + descCol
			if w := visibleWidth(line); w < boxInnerW {
				line += strings.Repeat(" ", boxInnerW-w)
			}
			rows = append(rows, line+resetAll)
		} else {
			nameCol := fgBold(p.label, " "+disp) + strings.Repeat(" ", namePad)
			descCol := fg(p.muted, desc)
			rows = append(rows, nameCol+descCol)
		}
	}

	return renderFloatBox(rows, width, p.primary)
}

// renderStatusRule renders Hermes's single-line StatusRule:
//
//	─ ☤ Ready │ claude-sonnet-5.5 │ ████░░░░░░ 12% │ ~/project (main)
//
// Matches ui-tui/src/components/appChrome.tsx StatusRule.
func renderStatusRule(footer *fe.Footer, working *fe.Working, spinFrame int, width int, p palette) string {
	if width < 10 {
		return ""
	}
	sep := fg(p.dim, " │ ")
	var leftParts []string

	// 1. Status / busy indicator slot
	if working != nil {
		frame := "⠋"
		frames := working.Frames
		if len(frames) == 0 {
			frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		}
		frame = frames[spinFrame%len(frames)]
		msg := strings.TrimSpace(working.Message)
		if msg == "" {
			msg = "Working…"
		}
		leftParts = append(leftParts, fg(p.accent, frame+" "+msg))
	} else {
		leftParts = append(leftParts, fg(p.ok, "☤ Ready"))
	}


	// 2. Model (+ thinking level)
	var rightLabel string
	if footer != nil {
		model := strings.TrimSpace(footer.Model)
		if footer.Routed.Model != "" {
			model = footer.Routed.Model
		}
		if model != "" && model != "unknown" {
			if tl := strings.TrimSpace(footer.ThinkingLevel); tl != "" && tl != "off" && tl != "medium" {
				model = model + " " + tl
			}
			leftParts = append(leftParts, fg(p.text, model))
		}

		// 3. Context usage bar + %
		if footer.ContextUsage.ContextWindow > 0 && !footer.ContextUsage.Unknown {
			pct := footer.ContextUsage.Percent
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			barColor := p.ok
			switch {
			case pct >= 95:
				barColor = p.err
			case pct >= 80:
				barColor = p.warn
			}
			filled := int(pct/10.0 + 0.5)
			if filled > 10 {
				filled = 10
			}
			bar := fg(barColor, strings.Repeat("█", filled)) + fg(p.dim, strings.Repeat("░", 10-filled))
			leftParts = append(leftParts, fmt.Sprintf("%s %s", bar, fg(barColor, fmt.Sprintf("%.0f%%", pct))))
		}

		// 4. Right label: session name or cwd (branch)
		if footer.SessionName != "" {
			rightLabel = footer.SessionName
		} else if footer.Cwd != "" {
			rightLabel = footer.Cwd
			if footer.GitBranch != "" {
				rightLabel += " (" + footer.GitBranch + ")"
			}
		}
	}

	left := " " + fg(p.border, "─") + " " + strings.Join(leftParts, sep)
	if rightLabel == "" {
		rem := width - visibleWidth(left) - 1
		if rem > 1 {
			return left + " " + fg(p.border, strings.Repeat("─", rem))
		}
		return truncateANSI(left, width)
	}

	right := " " + fg(p.border, "─") + " " + fg(p.label, rightLabel) + " "
	leftW := visibleWidth(left)
	rightW := visibleWidth(right)
	gap := width - leftW - rightW
	if gap >= 2 {
		return left + " " + fg(p.border, strings.Repeat("─", gap-1)) + right
	}
	// Narrow terminal: truncate right label or drop it
	availRight := width - leftW - 4
	if availRight >= 8 {
		clipped := truncatePlain(rightLabel, availRight)
		return left + " " + fg(p.border, "─") + " " + fg(p.label, clipped)
	}
	return truncateANSI(left, width)
}

// renderComposer renders Hermes's borderless `❯ ` composer (or `$ ` in bash mode)
// with an inverse-video synthetic cursor at the UTF-16 cursor offset.
func renderComposer(ed fe.Editor, width int, p palette) []string {
	if width < 6 {
		width = 6
	}
	text := ed.Text
	isShell := strings.HasPrefix(strings.TrimLeft(text, " \t"), "!")
	promptGlyph := fgBold(p.accent, "❯")
	if isShell {
		promptGlyph = fgBold(p.shell, "$")
	}

	if text == "" {
		placeholder := ed.Placeholder
		if placeholder == "" {
			placeholder = `Try "explain this codebase"  ·  / commands  ·  @ files  ·  ! shell`
		}
		avail := width - 4
		if avail < 1 {
			avail = 1
		}
		ph := truncatePlain(placeholder, avail)
		// Show cursor on first char of placeholder (bubbles pattern, matching hermes textInput.tsx)
		if ph != "" {
			runes := []rune(ph)
			first := "\x1b[7m" + string(runes[0]) + "\x1b[27m"
			rest := fg(p.dim, string(runes[1:]))
			return []string{" " + promptGlyph + " " + first + rest}
		}
		return []string{" " + promptGlyph + " \x1b[7m \x1b[27m"}
	}

	// Convert UTF-16 cursor offset to rune offset in text and soft-wrap each
	// logical line to width-3 cells so long prompts wrap across rows with an
	// accurate inverse-video cursor (matching real hermes textInput.tsx).
	cursorRune := utf16OffsetToRuneOffset(text, ed.Cursor)
	contentW := width - 3
	if contentW < 4 {
		contentW = 4
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	runePos := 0
	visualRow := 0
	for _, line := range lines {
		runes := []rune(line)
		lineLen := len(runes)
		hasCursor := cursorRune >= runePos && cursorRune <= runePos+lineLen
		localCursor := cursorRune - runePos

		type chunk struct {
			start int
			end   int
		}
		var chunks []chunk
		if lineLen == 0 {
			chunks = []chunk{{0, 0}}
		} else {
			start := 0
			w := 0
			for idx, r := range runes {
				rw := runeWidth(r)
				if w > 0 && w+rw > contentW {
					chunks = append(chunks, chunk{start, idx})
					start = idx
					w = 0
				}
				w += rw
			}
			chunks = append(chunks, chunk{start, lineLen})
		}

		for ci, ch := range chunks {
			prefix := "   "
			if visualRow == 0 {
				prefix = " " + promptGlyph + " "
			}
			seg := runes[ch.start:ch.end]
			isLastChunk := ci == len(chunks)-1
			var rendered string
			if hasCursor && localCursor >= ch.start && (localCursor < ch.end || (isLastChunk && localCursor == ch.end)) {
				col := localCursor - ch.start
				before := string(seg[:col])
				var cur, after string
				if col < len(seg) {
					cur = "\x1b[7m" + string(seg[col]) + "\x1b[27m"
					after = string(seg[col+1:])
				} else {
					cur = "\x1b[7m \x1b[27m"
				}
				rendered = fg(p.text, before) + cur + fg(p.text, after)
			} else {
				rendered = fg(p.text, string(seg))
			}
			out = append(out, prefix+rendered)
			visualRow++
		}
		runePos += lineLen + 1 // +1 for '\n'
	}
	return out
}

func utf16OffsetToRuneOffset(s string, utf16Off int) int {
	if utf16Off <= 0 {
		return 0
	}
	u16 := 0
	runes := 0
	for _, r := range s {
		if u16 >= utf16Off {
			return runes
		}
		u16 += utf16.RuneLen(r)
		runes++
	}
	return runes
}

// renderSelectorFloatBox renders a PiG Selector (such as /model, /login, /resume,
// confirm dialogs) inside Hermes's double-bordered FloatBox.
func renderSelectorFloatBox(sel fe.Selector, width int, p palette) []string {
	innerW := width - 6
	if innerW < 24 {
		innerW = 24
	}
	var rows []string

	if sel.Title != "" {
		rows = append(rows, fgBold(p.primary, sel.Title))
	}
	if sel.Description != "" {
		rows = append(rows, fg(p.muted, truncatePlain(sel.Description, innerW)))
	}
	if len(sel.Tabs) > 0 {
		var tabs []string
		for _, tb := range sel.Tabs {
			if tb.ID == sel.Tab {
				tabs = append(tabs, fgBold(p.primary, "["+tb.Label+"]"))
			} else {
				tabs = append(tabs, fg(p.muted, tb.Label))
			}
		}
		rows = append(rows, strings.Join(tabs, "  "))
	}
	if sel.Searchable {
		q := sel.Query
		rows = append(rows, fg(p.accent, "❯ ")+fg(p.text, q)+"\x1b[7m \x1b[27m")
	}
	if sel.Confirm != "" {
		rows = append(rows, fgBold(p.warn, sel.Confirm)+" "+fg(p.muted, "(Enter yes · Esc no)"))
	}
	if sel.Loading {
		rows = append(rows, fg(p.muted, "Loading…"))
	}

	// Render up to 16 visible items centered on Selected.
	maxVis := 16
	selIdx := 0
	for i, it := range sel.Items {
		if it.ID == sel.Selected {
			selIdx = i
			break
		}
	}
	start := 0
	if len(sel.Items) > maxVis {
		start = selIdx - maxVis/2
		if start < 0 {
			start = 0
		}
		if start+maxVis > len(sel.Items) {
			start = len(sel.Items) - maxVis
		}
	}
	end := start + maxVis
	if end > len(sel.Items) {
		end = len(sel.Items)
	}

	for i := start; i < end; i++ {
		it := sel.Items[i]
		active := it.ID == sel.Selected
		indent := strings.Repeat("  ", it.Depth)
		mark := "  "
		if it.Checked {
			mark = "✓ "
		}
		label := indent + mark + it.Label
		detail := ""
		if it.Detail != "" {
			detail = "  " + it.Detail
		}
		if active {
			bg := bgSeq(p.selectedBg)
			line := bg + "\x1b[1m" + fgSeq(p.primary) + truncatePlain(label, innerW) + "\x1b[22m"
			rem := innerW - visibleWidth(line)
			if detail != "" && rem > 3 {
				line += fgSeq(p.text) + truncatePlain(detail, rem)
			}
			if w := visibleWidth(line); w < innerW {
				line += strings.Repeat(" ", innerW-w)
			}
			rows = append(rows, line+resetAll)
		} else {
			line := fg(p.label, truncatePlain(label, innerW))
			rem := innerW - visibleWidth(line)
			if detail != "" && rem > 3 {
				line += fg(p.muted, truncatePlain(detail, rem))
			}
			rows = append(rows, line)
		}
	}

	if sel.Status != "" {
		rows = append(rows, fg(p.dim, truncatePlain(sel.Status, innerW)))
	} else if len(sel.Items) > 0 {
		rows = append(rows, fg(p.dim, fmt.Sprintf("↑↓ navigate · Enter select · Esc cancel (%d/%d)", selIdx+1, len(sel.Items))))
	}
	return renderFloatBox(rows, width, p.border)
}

// renderSettingsFloatBox renders PiG's /settings list inside Hermes's FloatBox.
func renderSettingsFloatBox(st fe.Settings, width int, p palette) []string {
	innerW := width - 6
	if innerW < 24 {
		innerW = 24
	}
	rows := []string{fgBold(p.primary, "Settings")}
	if st.Searchable {
		rows = append(rows, fg(p.accent, "❯ ")+fg(p.text, st.Query)+"\x1b[7m \x1b[27m")
	}
	maxVis := 16
	selIdx := 0
	for i, it := range st.Items {
		if it.ID == st.Selected {
			selIdx = i
			break
		}
	}
	start := 0
	if len(st.Items) > maxVis {
		start = selIdx - maxVis/2
		if start < 0 {
			start = 0
		}
		if start+maxVis > len(st.Items) {
			start = len(st.Items) - maxVis
		}
	}
	end := start + maxVis
	if end > len(st.Items) {
		end = len(st.Items)
	}
	for i := start; i < end; i++ {
		it := st.Items[i]
		active := it.ID == st.Selected
		val := it.Value
		if it.Submenu {
			val += " ›"
		}
		left := " " + it.Label
		right := val + " "
		gap := innerW - visibleWidth(left) - visibleWidth(right)
		if gap < 1 {
			gap = 1
		}
		if active {
			bg := bgSeq(p.selectedBg)
			line := bg + "\x1b[1m" + fgSeq(p.primary) + left + strings.Repeat(" ", gap) + fgSeq(p.text) + right + resetAll
			rows = append(rows, truncateANSI(line, innerW))
		} else {
			line := fg(p.label, left) + strings.Repeat(" ", gap) + fg(p.muted, right)
			rows = append(rows, truncateANSI(line, innerW))
		}
	}
	rows = append(rows, fg(p.dim, "↑↓ navigate · Enter cycle/open · Esc close"))
	return renderFloatBox(rows, width, p.border)
}

// renderMainNode renders one transcript node in Hermes's visual style.
func renderMainNode(n fe.Node, width int, p palette) []string {
	switch v := n.(type) {
	case fe.Lines:
		return v.Lines
	case fe.MarkdownText:
		return renderMarkdownNode(v, width, p)
	case fe.Thinking:
		return renderThinkingNode(v, width, p)
	case fe.ToolCard:
		return renderToolCardNode(v, width, p)
	default:
		return nil
	}
}

func renderMarkdownNode(m fe.MarkdownText, width int, p palette) []string {
	contentW := width - 3
	if contentW < 12 {
		contentW = 12
	}
	if m.Role == fe.RoleUser {
		rawLines := strings.Split(strings.TrimRight(m.Text, "\n"), "\n")
		out := make([]string, 0, len(rawLines)+1)
		first := true
		for _, line := range rawLines {
			wrapped := wrapPlainWords(line, contentW)
			for _, w := range wrapped {
				prefix := "   "
				if first {
					prefix = " " + fgBold(p.accent, "❯") + " "
					first = false
				}
				out = append(out, prefix+fg(p.text, w))
			}
		}
		out = append(out, "")
		return out
	}

	// Assistant message: full word-wrapped ANSI markdown with Hermes ☤ badge on row 0.
	mdLines := renderMarkdownLines(m.Text, contentW, p)
	if len(mdLines) == 0 {
		return nil
	}
	out := make([]string, 0, len(mdLines)+1)
	for i, line := range mdLines {
		prefix := "   "
		if i == 0 {
			prefix = " " + fg(p.primary, "☤") + " "
		}
		out = append(out, prefix+line)
	}
	if !m.Streaming {
		out = append(out, "")
	}
	return out
}

func renderThinkingNode(th fe.Thinking, width int, p palette) []string {
	if th.Hidden {
		return []string{" " + fg(p.dim, "┊ thinking…")}
	}
	contentW := width - 3
	if contentW < 12 {
		contentW = 12
	}
	rawLines := strings.Split(strings.TrimSpace(th.Text), "\n")
	out := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		for _, w := range wrapPlainWords(l, contentW) {
			out = append(out, " "+fg(p.dim, "┊ "+w))
		}
	}
	return out
}

func renderToolCardNode(tc fe.ToolCard, width int, p palette) []string {
	var icon string
	switch tc.Status {
	case fe.ToolPending, fe.ToolRunning:
		icon = fg(p.accent, "◌")
	case fe.ToolDone:
		icon = fg(p.ok, "✓")
	case fe.ToolError:
		icon = fg(p.err, "✗")
	case fe.ToolCancelled:
		icon = fg(p.warn, "⊘")
	default:
		icon = fg(p.muted, "·")
	}
	hdr := tc.Header
	if hdr == "" {
		hdr = tc.Name
	}
	elapsed := ""
	if tc.Elapsed > 0 {
		elapsed = " " + fg(p.dim, fmt.Sprintf("(%.1fs)", tc.Elapsed.Seconds()))
	}
	out := []string{truncateANSI(" "+fg(p.dim, "┊")+" "+icon+" "+fgBold(p.label, hdr)+elapsed, width)}

	// Always render unified diffs (capped when collapsed, full when expanded).
	if tc.Diff != nil && strings.TrimSpace(tc.Diff.Text) != "" {
		out = append(out, renderDiffLines(tc.Diff.Path, tc.Diff.Text, width, p, tc.Expanded)...)
		return out
	}

	if len(tc.Result) > 0 && tc.Expanded {
		for _, r := range tc.Result {
			out = append(out, truncateANSI(" "+fg(p.dim, "┊   ")+r, width))
		}
	} else if tc.Expanded && tc.Output != "" {
		contentW := width - 5
		if contentW < 12 {
			contentW = 12
		}
		for _, l := range strings.Split(strings.TrimRight(tc.Output, "\n"), "\n") {
			for _, w := range wrapPlainWords(l, contentW) {
				out = append(out, " "+fg(p.dim, "┊   ")+fg(p.muted, w))
			}
		}
	}
	return out
}

// buildScreenLines composes the complete Hermes TUI frame from the retained tree:
//  1. Main transcript (header/banner, messages, tool cards)
//  2. Floating double-bordered overlays & autocomplete FloatBox ABOVE the composer
//  3. Hermes StatusRule (`─ ☤ Ready │ model │ ctx bar │ cwd`)
//  4. Hermes borderless `❯ ` composer (or FloatBox Selector / Settings)
func (s *session) buildScreenLines() []string {
	width := s.cols
	if width <= 0 {
		width = 80
	}
	p := s.theme

	var out []string
	// 1. Main transcript region (style PiG's startup [Context]/[Skills]/[Prompts]/[Extensions]
	//    resource dump inside Hermes's rounded ╭───╮ panel).
	for _, entry := range s.mainNodes {
		if lNode, ok := entry.node.(fe.Lines); ok && isStartupResourceDump(lNode.Lines) {
			out = append(out, renderStartupResourcePanel(lNode.Lines, width, p)...)
			continue
		}
		lines := renderMainNode(entry.node, width, p)
		out = append(out, lines...)
	}
	// Extract dock parts
	var (
		aboveLines []string
		working    *fe.Working
		editor     *fe.Editor
		selector   *fe.Selector
		settings   *fe.Settings
		belowLines []string
		footer     *fe.Footer
	)
	for _, entry := range s.dockNodes {
		switch v := entry.node.(type) {
		case fe.Lines:
			if entry.id == "dock.below" {
				belowLines = append(belowLines, v.Lines...)
			} else {
				// Filter out the legacy extension hermes_input_rule widget since
				// the native frontend draws the real Hermes StatusRule + ❯ prompt.
				for _, l := range v.Lines {
					plain := stripANSI(l)
					if strings.Contains(plain, "☤ hermes ·") {
						continue
					}
					aboveLines = append(aboveLines, l)
				}
			}
		case fe.Working:
			w := v
			working = &w
		case fe.Editor:
			ed := v
			editor = &ed
		case fe.Selector:
			sel := v
			selector = &sel
		case fe.Settings:
			st := v
			settings = &st
		case fe.Footer:
			f := v
			footer = &f
		}
	}

	// Parse autocomplete suggestions out of dock.below so they render in a
	// double-bordered FloatBox ABOVE the composer (matching real hermes --tui).
	completions, trailingBelow := parseAutocompleteLines(belowLines)

	// Render any non-empty widgets above the dock
	for _, l := range aboveLines {
		if strings.TrimSpace(stripANSI(l)) != "" {
			out = append(out, l)
		}
	}

	// Render overlays in Hermes FloatBox above the composer
	for _, ovEntry := range s.overlays {
		if ov, ok := ovEntry.node.(fe.Overlay); ok && len(ov.Lines) > 0 {
			if ov.Fullscreen {
				return ov.Lines
			}
			out = append(out, renderFloatBox(ov.Lines, width, p.border)...)
		}
	}

	// Render autocomplete FloatBox ABOVE the StatusRule/composer (exact hermes --tui placement!)
	if len(completions) > 0 {
		isSlash := editor != nil && strings.HasPrefix(strings.TrimLeft(editor.Text, " \t"), "/")
		out = append(out, renderCompletionsFloatBox(completions, width, p, isSlash)...)
	}

	// Hermes `?` Quick HelpHint rounded box above composer (matching ui-tui/src/components/helpHint.tsx)
	if len(completions) == 0 && selector == nil && settings == nil && editor != nil && editor.Text == "?" {
		out = append(out, renderHelpHintBox(width, p)...)
	}

	// Collect any non-empty extension footer/status lines from trailingBelow.
	var extFooterLines []string
	for _, l := range trailingBelow {
		if strings.TrimSpace(stripANSI(l)) != "" {
			extFooterLines = append(extFooterLines, l)
		}
	}

	// Render Hermes StatusRule directly above the composer.
	// When pig-hermes's extension footer replaced PiG's stock Footer, merge it
	// into the single Hermes StatusRule above the composer (matching hermes --tui).
	if footer != nil || len(extFooterLines) == 0 {
		statusLine := renderStatusRule(footer, working, s.spinFrame, width, p)
		if statusLine != "" {
			out = append(out, statusLine)
		}
	} else {
		out = append(out, renderMergedExtStatusRule(extFooterLines[0], working, s.spinFrame, width, p))
	}

	// Render composer, selector, or settings
	switch {
	case selector != nil:
		out = append(out, renderSelectorFloatBox(*selector, width, p)...)
	case settings != nil:
		out = append(out, renderSettingsFloatBox(*settings, width, p)...)
	case editor != nil:
		out = append(out, renderComposer(*editor, width, p)...)
	}

	// Any extra trailing widgets below the composer (beyond the merged footer line)
	if footer == nil && len(extFooterLines) > 1 {
		out = append(out, extFooterLines[1:]...)
	}
	return out
}

// isStartupResourceDump detects PiG's startup [Context]/[Skills]/[Prompts]/[Extensions]
// text block so the Hermes frontend can frame it inside a rounded ╭───╮ panel.
func isStartupResourceDump(lines []string) bool {
	hits := 0
	for _, l := range lines {
		plain := strings.TrimSpace(stripANSI(l))
		switch plain {
		case "[Context]", "[Skills]", "[Prompts]", "[Extensions]", "[Themes]":
			hits++
		}
	}
	return hits >= 2
}

func renderStartupResourcePanel(lines []string, width int, p palette) []string {
	var inner []string
	innerW := width - 6
	if innerW < 20 {
		innerW = 20
	}
	for _, l := range lines {
		plain := strings.TrimRight(stripANSI(l), " \t")
		trimmed := strings.TrimSpace(plain)
		if trimmed == "" {
			if len(inner) > 0 && inner[len(inner)-1] != "" {
				inner = append(inner, "")
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			label := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
			inner = append(inner, fgBold(p.label, label))
			continue
		}
		for _, w := range wrapPlainWords(trimmed, innerW-2) {
			inner = append(inner, "  "+fg(p.muted, w))
		}
	}
	for len(inner) > 0 && inner[len(inner)-1] == "" {
		inner = inner[:len(inner)-1]
	}
	if len(inner) == 0 {
		return lines
	}
	return append(renderRoundedBox("☤ Session Context", inner, width, p.border, p.primary), "")
}

// renderHelpHintBox renders Hermes's `?` quick help card (matching
// ui-tui/src/components/helpHint.tsx) in a rounded primary-colored box above
// the composer.
func renderHelpHintBox(width int, p palette) []string {
	commands := [][2]string{
		{"/model", "Switch model / reasoning level"},
		{"/skills", "Open interactive Skills Hub"},
		{"/plugins", "Open interactive Plugins Hub"},
		{"/sessions", "Browse PiG + Hermes sessions"},
		{"/skin", "Switch Hermes TUI skin (9 built-ins)"},
		{"/status", "Show session, memory & token gauges"},
		{"/quit", "Exit session cleanly"},
	}
	hotkeys := [][2]string{
		{"Ctrl+L", "Open model selector"},
		{"Ctrl+O", "Expand / collapse tool output & diffs"},
		{"Ctrl+T", "Toggle thinking blocks"},
		{"Esc", "Interrupt run / dismiss popup"},
		{"!cmd", "Run shell command directly"},
		{"@path", "Attach file with fuzzy completion"},
	}

	const colW = 12
	inner := []string{
		fgBold(p.primary, "Quick Help") + fg(p.muted, "  (clear `?` or press Esc to close)"),
		"",
		fgBold(p.accent, "Commands"),
	}
	for _, kv := range commands {
		pad := colW - visibleWidth(kv[0])
		if pad < 1 {
			pad = 1
		}
		inner = append(inner, fg(p.label, kv[0])+strings.Repeat(" ", pad)+fg(p.muted, kv[1]))
	}
	inner = append(inner, "", fgBold(p.accent, "Hotkeys"))
	for _, kv := range hotkeys {
		pad := colW - visibleWidth(kv[0])
		if pad < 1 {
			pad = 1
		}
		inner = append(inner, fg(p.label, kv[0])+strings.Repeat(" ", pad)+fg(p.muted, kv[1]))
	}
	return renderRoundedBox("☤ Help", inner, width, p.primary, p.primary)
}

// renderMergedExtStatusRule formats pig-hermes's extension footer line into
// Hermes's single horizontal StatusRule above the ❯ composer, prepending the
// live busy spinner when a Working node is active.
func renderMergedExtStatusRule(extLine string, working *fe.Working, spinFrame int, width int, p palette) string {
	prefix := " " + fg(p.border, "─") + " "
	if working != nil {
		frames := working.Frames
		if len(frames) == 0 {
			frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		}
		frame := frames[spinFrame%len(frames)]
		msg := strings.TrimSpace(working.Message)
		if msg == "" {
			msg = "Working…"
		}
		prefix += fg(p.accent, frame+" "+msg) + fg(p.dim, " │ ")
	}
	return truncateANSI(prefix+strings.TrimLeft(extLine, " "), width)
}

// paintLocked writes the differential ANSI update to Env.Out using synchronized
// output (DEC 2026) so frames never flicker.
//
// Tall-transcript & resize safety:
//   - When width changed since the last frame, or when firstDiff falls above the
//     visible terminal viewport (prevCursorR - firstDiff >= rows), moving up with
//     CSI A would clamp at row 1 and corrupt the screen. In that case we emit a
//     clean viewport redraw (\x1b[2J\x1b[H) of the full frame (for width changes)
//     or of the visible tail, keeping native scrollback intact on normal updates.
//   - When len(next) shrinks below len(prevLines), we use \x1b[J (clear to end of
//     screen) instead of writing blank newlines that could push scrollback up.
func (s *session) paintLocked() error {
	next := s.buildScreenLines()
	width := s.cols
	if width <= 0 {
		width = 80
	}
	rows := s.rows
	if rows <= 0 {
		rows = 24
	}
	widthChanged := s.prevWidth != 0 && s.prevWidth != width
	if !widthChanged && slicesEqual(next, s.prevLines) {
		return nil
	}

	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[?25l") // begin sync update + hide hardware cursor

	if len(s.prevLines) == 0 {
		for i, line := range next {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(line)
			b.WriteString("\x1b[K")
		}
	} else if widthChanged {
		// Terminal width changed: clear screen and repaint cleanly at new width.
		b.WriteString("\x1b[2J\x1b[H")
		start := 0
		if len(next) > rows {
			start = len(next) - rows
		}
		for i := start; i < len(next); i++ {
			if i > start {
				b.WriteString("\r\n")
			}
			b.WriteString(next[i])
			b.WriteString("\x1b[K")
		}
	} else {
		// Find first differing line.
		firstDiff := 0
		minLen := len(s.prevLines)
		if len(next) < minLen {
			minLen = len(next)
		}
		for firstDiff < minLen && s.prevLines[firstDiff] == next[firstDiff] {
			firstDiff++
		}

		delta := s.prevCursorR - firstDiff
		if delta >= rows {
			// The change is above the current visible viewport (scrolled off top).
			// Repaint the visible viewport cleanly instead of clamping CSI A at row 1.
			b.WriteString("\x1b[2J\x1b[H")
			start := 0
			if len(next) > rows {
				start = len(next) - rows
			}
			for i := start; i < len(next); i++ {
				if i > start {
					b.WriteString("\r\n")
				}
				b.WriteString(next[i])
				b.WriteString("\x1b[K")
			}
		} else {
			if delta > 0 {
				fmt.Fprintf(&b, "\x1b[%dA", delta)
			} else if delta < 0 {
				fmt.Fprintf(&b, "\x1b[%dB", -delta)
			}
			b.WriteString("\r")

			// Write from firstDiff through end of next.
			for i := firstDiff; i < len(next); i++ {
				if i > firstDiff {
					b.WriteString("\r\n")
				}
				b.WriteString(next[i])
				b.WriteString("\x1b[K")
			}

			// Clear any leftover lines below when the frame shrank (e.g. FloatBox closed)
			// without scrolling the viewport.
			if len(s.prevLines) > len(next) {
				b.WriteString("\x1b[J")
			}
		}
	}

	b.WriteString("\x1b[?2026l") // end sync update
	_, err := io.WriteString(s.env.Out, b.String())
	if err != nil {
		return err
	}
	s.prevLines = next
	s.prevWidth = width
	if len(next) > 0 {
		s.prevCursorR = len(next) - 1
	} else {
		s.prevCursorR = 0
	}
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
