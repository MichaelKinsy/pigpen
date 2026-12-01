package frontend

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// 4-row PiG homage block wordmark (`pig` in PiG emerald + `opencode` in OpenCode
// two-tone shadow-glyph style) plus a tiny pixel pig head emblem so pig-opencode
// is unmistakably a PiG Piglet and never confused with upstream OpenCode's login.
var (
	logoPig = [4]string{
		`              `,
		`█▀▀█ ▀█▀ █▀▀▀ `,
		`█__█ _█_ █_▀█ `,
		`█▀▀▀ ▀▀▀ ▀▀▀▀ `,
	}
	logoOpen = [4]string{
		`                   `,
		`█▀▀█ █▀▀█ █▀▀█ █▀▀▄`,
		`█__█ █__█ █^^^ █__█`,
		`▀▀▀▀ █▀▀▀ ▀▀▀▀ ▀~~▀`,
	}
	logoCode = [4]string{
		`             ▄     `,
		`█▀▀▀ █▀▀█ █▀▀█ █▀▀█`,
		`█___ █__█ █__█ █^^^`,
		`▀▀▀▀ ▀▀▀▀ ▀▀▀▀ ▀▀▀▀`,
	}
)

const (
	pigEmeraldHex  = "#48A381"
	pigEmeraldLite = "#64BE9E"
	pigSnoutHex    = "#32775E"
	pigBrandTag    = "PiG · pig-opencode (unofficial OpenCode v2.4.3 homage)"
)

// knightRiderWidth is OpenCode v2.4.3's 8-cell sliding-block spinner width
// (packages/tui/src/ui/spinner.ts createFrames default width=8, style="blocks").
const knightRiderWidth = 8

var blockSpinnerFrames = []string{"▖", "▘", "▝", "▗"}

// renderKnightRiderSpinner renders OpenCode v2.4.3's exact 8-cell bidirectional
// sliding-block progress bar (`■` active trail fading via accent -> bg, `⬝` inactive).
func renderKnightRiderSpinner(frameIdx int, accent, bg string) string {
	const (
		width       = knightRiderWidth
		trailLength = 6
		holdStart   = 12
		holdEnd     = 6
	)
	totalFrames := width + holdEnd + (width - 1) + holdStart
	f := frameIdx % totalFrames
	if f < 0 {
		f += totalFrames
	}

	var activePos int
	var isHolding bool
	var holdProg int
	var movingFwd bool

	forwardFrames := width
	backwardFrames := width - 1
	switch {
	case f < forwardFrames:
		activePos = f
		movingFwd = true
	case f < forwardFrames+holdEnd:
		activePos = width - 1
		isHolding = true
		holdProg = f - forwardFrames
		movingFwd = true
	case f < forwardFrames+holdEnd+backwardFrames:
		backIdx := f - forwardFrames - holdEnd
		activePos = width - 2 - backIdx
		movingFwd = false
	default:
		activePos = 0
		isHolding = true
		holdProg = f - forwardFrames - holdEnd - backwardFrames
		movingFwd = false
	}

	trailAlphas := [trailLength]float64{1.0, 0.88, 0.65, 0.45, 0.30, 0.18}
	inactiveColor := tint(bg, accent, 0.28)

	var b strings.Builder
	for c := range width {
		var dist int
		if movingFwd {
			dist = activePos - c
		} else {
			dist = c - activePos
		}
		idx := -1
		if isHolding {
			if dist >= 0 {
				idx = dist + holdProg
			}
		} else if dist >= 0 && dist < trailLength {
			idx = dist
		}
		if idx >= 0 && idx < trailLength {
			col := tint(bg, accent, trailAlphas[idx])
			b.WriteString(fgHex(col) + "■" + ansiReset)
		} else {
			b.WriteString(fgHex(inactiveColor) + "⬝" + ansiReset)
		}
	}
	return b.String()
}

type opencodeStatus struct {
	agent    string // "Build", "Plan", or "Shell"
	theme    string
	todos    []string
	modified []string
	mcp      string
}

func (s *session) parseStatusesLocked() opencodeStatus {
	st := opencodeStatus{agent: "Build"}
	footer, ok := s.findFooterLocked()
	if !ok {
		return st
	}
	for _, raw := range footer.ExtensionStatuses {
		line := strings.TrimSpace(stripANSI(raw))
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "opencode:agent="):
			v := strings.TrimSpace(line[len("opencode:agent="):])
			st.agent = normalizeAgentName(v)
		case strings.HasPrefix(lower, "agent:"):
			v := strings.TrimSpace(line[len("agent:"):])
			st.agent = normalizeAgentName(v)
		case lower == "plan" || lower == "[plan]" || strings.Contains(lower, "mode: plan"):
			st.agent = "Plan"
		case lower == "shell" || lower == "[shell]" || strings.Contains(lower, "mode: shell"):
			st.agent = "Shell"
		case strings.HasPrefix(lower, "opencode:theme="):
			st.theme = strings.TrimSpace(line[len("opencode:theme="):])
		case strings.HasPrefix(lower, "opencode:todos="):
			rest := strings.TrimSpace(line[len("opencode:todos="):])
			st.todos = append(st.todos, parseStatusList(rest)...)
		case strings.HasPrefix(lower, "opencode:modified="):
			rest := strings.TrimSpace(line[len("opencode:modified="):])
			st.modified = append(st.modified, parseStatusList(rest)...)
		case strings.HasPrefix(lower, "opencode:mcp="):
			rest := strings.TrimSpace(line[len("opencode:mcp="):])
			if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
				items := parseStatusList(rest)
				if len(items) == 0 {
					st.mcp = "0 configured"
				} else {
					st.mcp = fmt.Sprintf("%d configured (%s)", len(items), strings.Join(items, ", "))
				}
			} else {
				st.mcp = rest
			}
		}
	}
	return st
}

// parseStatusList parses either pipe-delimited items (`a|b`) or a JSON array
// (`["a","b"]` or `[{"content":"a","status":"completed"}]`) so raw JSON never
// leaks into the sidebar.
func parseStatusList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		var strSlice []string
		if err := json.Unmarshal([]byte(raw), &strSlice); err == nil {
			out := make([]string, 0, len(strSlice))
			for _, item := range strSlice {
				if t := strings.TrimSpace(item); t != "" {
					out = append(out, t)
				}
			}
			return out
		}
		var objSlice []map[string]any
		if err := json.Unmarshal([]byte(raw), &objSlice); err == nil {
			out := make([]string, 0, len(objSlice))
			for _, obj := range objSlice {
				text, _ := obj["content"].(string)
				if text == "" {
					text, _ = obj["title"].(string)
				}
				if text == "" {
					text, _ = obj["name"].(string)
				}
				if text == "" {
					text, _ = obj["path"].(string)
				}
				if text == "" {
					continue
				}
				status, _ := obj["status"].(string)
				switch strings.ToLower(status) {
				case "completed", "done":
					out = append(out, "[✓] "+text)
				case "in_progress":
					out = append(out, "[•] "+text)
				case "pending":
					out = append(out, "[ ] "+text)
				default:
					out = append(out, text)
				}
			}
			return out
		}
	}
	var out []string
	for _, item := range strings.Split(raw, "|") {
		if t := strings.TrimSpace(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func normalizeAgentName(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "plan":
		return "Plan"
	case "shell":
		return "Shell"
	case "build", "":
		return "Build"
	default:
		if len(v) > 0 {
			return strings.ToUpper(v[:1]) + v[1:]
		}
		return "Build"
	}
}

func (s *session) agentColorLocked(agent string) string {
	switch strings.ToLower(agent) {
	case "plan":
		return s.theme.Accent
	case "shell":
		return s.theme.Success
	default:
		return s.theme.Secondary
	}
}

func (s *session) findFooterLocked() (fe.Footer, bool) {
	for _, n := range s.dockNodes {
		if f, ok := n.node.(fe.Footer); ok {
			return f, true
		}
	}
	return fe.Footer{}, false
}

func (s *session) findEditorLocked() (fe.Editor, bool) {
	for _, n := range s.dockNodes {
		if e, ok := n.node.(fe.Editor); ok {
			return e, true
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
		if set, ok := n.node.(fe.Settings); ok {
			return set, true
		}
	}
	return fe.Settings{}, false
}

func (s *session) findDockBelowLocked() (fe.Lines, bool) {
	for _, n := range s.dockNodes {
		if n.id == "dock.below" {
			if l, ok := n.node.(fe.Lines); ok {
				return l, true
			}
		}
	}
	return fe.Lines{}, false
}
func (s *session) findFormCardLocked() (fe.FormCard, bool) {
	for i := len(s.mainNodes) - 1; i >= 0; i-- {
		if fc, ok := s.mainNodes[i].node.(fe.FormCard); ok {
			return fc, true
		}
	}
	return fe.FormCard{}, false
}

func (s *session) isPiGStartupNoiseToast(toast fe.Toast) bool {
	text := strings.TrimSpace(toast.Text)
	if text == "" && len(toast.Lines) > 0 {
		text = strings.TrimSpace(stripANSI(strings.Join(toast.Lines, "\n")))
	}
	if strings.HasPrefix(text, "Piglet pig-opencode hid ") && strings.Contains(text, "from the registry") {
		return true
	}
	return false
}

func (s *session) isPiGStartupBannerLines(lines []string) bool {
	joined := stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(joined, "PIG-OPENCODE") ||
		strings.Contains(joined, "Unofficial OpenCode v2.4.3 homage, forged in Go on PiG") ||
		strings.Contains(joined, "escape interrupt · ctrl+c/ctrl+d") {
		return true
	}
	// PiG emits startup resource inventory blocks as standalone fe.Lines nodes
	// starting with [Context], [Skills], [Prompts], [Extensions], [Themes], or [Extension issues].
	for _, raw := range lines {
		t := strings.TrimSpace(stripANSI(raw))
		if t == "" {
			continue
		}
		switch t {
		case "[Context]", "[Skills]", "[Prompts]", "[Extensions]", "[Themes]", "[Extension issues]":
			return true
		}
		break
	}
	return false
}

func (s *session) hasConversationLocked() bool {
	for _, n := range s.mainNodes {
		switch node := n.node.(type) {
		case fe.MarkdownText, fe.Thinking, fe.ToolCard, fe.AssistantTurn, fe.FormCard:
			return true
		case fe.Toast:
			if !s.isPiGStartupNoiseToast(node) {
				return true
			}
		}
	}
	return false
}
func (s *session) composeFrameLocked(cols, rows int) []string {
	st := s.parseStatusesLocked()
	footer, hasFooter := s.findFooterLocked()

	var lines []string
	if !s.hasConversationLocked() {
		lines = s.renderSplashLocked(cols, rows, st, footer, hasFooter)
	} else {
		lines = s.renderSessionLocked(cols, rows, st, footer, hasFooter)
	}

	// Render modal selector, settings, overlay, or native Command Palette on top.
	if s.paletteOpen {
		modal := s.renderCommandPaletteModalLocked(cols)
		lines = overlayCentered(lines, modal, cols)
	} else if sel, ok := s.findSelectorLocked(); ok {
		modal := s.renderSelectorModalLocked(sel, cols)
		lines = overlayCentered(lines, modal, cols)
	} else if set, ok := s.findSettingsLocked(); ok {
		modal := s.renderSettingsModalLocked(set, cols)
		lines = overlayCentered(lines, modal, cols)
	} else if len(s.overlays) > 0 {
		if ov, ok := s.overlays[len(s.overlays)-1].node.(fe.Overlay); ok {
			modal := s.renderOverlayModalLocked(ov, cols)
			lines = overlayCentered(lines, modal, cols)
		}
	}

	return lines
}

// renderLogoLine renders one row of the `open code` logo using OpenCode's
// shadow-glyph substitution (`_` -> shadow bg space, `^` -> `▀` fg+shadow bg,
// `~` -> `▀` shadow fg).
func renderLogoHalf(row, fg, bg string, bold bool) string {
	shadow := tint(bg, fg, 0.25)
	bgSeq := bgHex(bg)
	var b strings.Builder
	if bold {
		b.WriteString(ansiBold)
	}
	for _, r := range row {
		switch r {
		case '_':
			b.WriteString(bgHex(shadow) + " " + ansiReset)
			if bold {
				b.WriteString(ansiBold)
			}
		case '^':
			b.WriteString(fgHex(fg) + bgHex(shadow) + "▀" + ansiReset)
			if bold {
				b.WriteString(ansiBold)
			}
		case '~':
			b.WriteString(fgHex(shadow) + bgSeq + "▀" + ansiReset)
			if bold {
				b.WriteString(ansiBold)
			}
		case ' ':
			b.WriteString(bgSeq + " " + ansiReset)
			if bold {
				b.WriteString(ansiBold)
			}
		default:
			b.WriteString(fgHex(fg) + bgSeq)
			b.WriteRune(r)
			b.WriteString(ansiReset)
			if bold {
				b.WriteString(ansiBold)
			}
		}
	}
	b.WriteString(ansiReset)
	return b.String()
}

func (s *session) renderLogoLocked(cols int) []string {
	out := make([]string, 0, 6)
	useFull := cols >= 66
	for i := range 4 {
		var combined string
		if useFull {
			pigPart := renderLogoHalf(logoPig[i], pigEmeraldHex, s.theme.Background, true)
			dot := "  "
			if i == 2 {
				dot = styleFg(pigEmeraldLite, "· ")
			}
			openPart := renderLogoHalf(logoOpen[i], s.theme.TextMuted, s.theme.Background, false)
			codePart := renderLogoHalf(logoCode[i], s.theme.Text, s.theme.Background, true)
			combined = pigPart + dot + openPart + " " + codePart
		} else {
			openPart := renderLogoHalf(logoOpen[i], s.theme.TextMuted, s.theme.Background, false)
			codePart := renderLogoHalf(logoCode[i], s.theme.Text, s.theme.Background, true)
			combined = openPart + " " + codePart
		}
		w := visibleWidth(combined)
		pad := 0
		if cols > w {
			pad = (cols - w) / 2
		}
		out = append(out, strings.Repeat(" ", pad)+combined)
	}
	badge := styleFgBold(pigEmeraldHex, "PiG") + styleFg(s.theme.TextMuted, " · pig-opencode · unofficial OpenCode v2.4.3 homage")
	if bw := visibleWidth(badge); bw <= cols {
		pad := (cols - bw) / 2
		out = append(out, "", strings.Repeat(" ", pad)+badge)
	}
	return out
}
func (s *session) renderSplashLocked(cols, rows int, st opencodeStatus, footer fe.Footer, hasFooter bool) []string {
	var promptWidth int
	if cols >= 44 {
		promptWidth = cols - 4
		if promptWidth > 75 {
			promptWidth = 75
		}
	} else {
		promptWidth = cols - 2
		if promptWidth < 10 {
			promptWidth = cols
		}
	}
	promptPad := 0
	if cols > promptWidth {
		promptPad = (cols - promptWidth) / 2
	}

	logoLines := s.renderLogoLocked(cols)
	promptLines := s.renderPromptBoxLocked(promptWidth, st, footer, hasFooter)
	prefix := strings.Repeat(" ", promptPad)

	// Fixed vertical layout for [logo, "", promptBox] so opening/shrinking
	// the autocomplete popup never shifts the logo or prompt box.
	var center []string
	center = append(center, logoLines...)
	center = append(center, "")
	promptOffsetInCenter := len(center)
	for _, pl := range promptLines {
		center = append(center, prefix+pl)
	}

	// Home footer pinned to bottom row (matching OpenCode v2.4.3 home/footer.tsx).
	rightStr := appDisplayVersion
	margin := 2
	if cols < 44 {
		margin = 1
	}
	availCols := cols - margin*2
	if availCols < 10 {
		availCols = cols
		margin = 0
	}
	leftBudget := availCols - visibleWidth(rightStr) - 2
	var leftStyled string
	if st.mcp != "" {
		mcpLabel := formatHomeMCPStatus(st.mcp)
		if leftBudget > 4 && visibleWidth(mcpLabel) > leftBudget {
			mcpLabel = clipANSI(mcpLabel, leftBudget)
		}
		leftStyled = styleFg(s.theme.Success, "⊙") + " " + styleFg(s.theme.Text, mcpLabel) + " " + styleFg(s.theme.TextMuted, "/mcps")
		if leftBudget > 4 && visibleWidth(leftStyled) > leftBudget {
			leftStyled = clipANSI(leftStyled, leftBudget)
		}
	} else if hasFooter && footer.Cwd != "" {
		leftStr := footer.Cwd
		if footer.GitBranch != "" {
			leftStr += ":" + footer.GitBranch
		}
		if leftBudget > 4 && visibleWidth(leftStr) > leftBudget {
			leftStr = truncateLeft(leftStr, leftBudget)
		}
		leftStyled = styleFg(s.theme.TextMuted, leftStr)
	}
	rightStyled := styleFg(s.theme.TextMuted, rightStr)
	gap := availCols - visibleWidth(leftStyled) - visibleWidth(rightStyled)
	if gap < 1 {
		gap = 1
	}
	marginPad := strings.Repeat(" ", margin)
	footerLine := marginPad + leftStyled + strings.Repeat(" ", gap) + rightStyled + marginPad

	// Fill full terminal height: flexGrow spacers above & below centered block,
	// with footer anchored to the final row.
	bodyBudget := rows - 1
	if bodyBudget < len(center) {
		bodyBudget = len(center)
	}
	topPad := (bodyBudget - len(center)) / 2
	if topPad < 1 {
		topPad = 1
	}
	bottomPad := bodyBudget - topPad - len(center)
	if bottomPad < 0 {
		bottomPad = 0
	}

	lines := make([]string, 0, rows)
	for range topPad {
		lines = append(lines, "")
	}
	lines = append(lines, center...)
	for range bottomPad {
		lines = append(lines, "")
	}
	lines = append(lines, footerLine)

	// Composite autocomplete popup flush ABOVE the prompt box (OpenCode v2.4.3
	// autocomplete.tsx: position="absolute" top={anchor.y - height}).
	if below, ok := s.findDockBelowLocked(); ok {
		ac := s.renderAutocompleteLocked(below, promptWidth)
		if len(ac) > 0 {
			promptStartRow := topPad + promptOffsetInCenter
			startRow := promptStartRow - len(ac)
			if startRow < 0 {
				ac = ac[-startRow:]
				startRow = 0
			}
			for i, al := range ac {
				r := startRow + i
				if r >= 0 && r < promptStartRow && r < len(lines) {
					lines[r] = prefix + al
				}
			}
		}
	}

	return lines
}

func formatHomeMCPStatus(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) > 0 {
		if _, err := strconv.Atoi(fields[0]); err == nil {
			return fields[0] + " MCP"
		}
	}
	return trimmed
}

func (s *session) renderSessionLocked(cols, rows int, st opencodeStatus, footer fe.Footer, hasFooter bool) []string {
	showSidebar := cols >= sidebarMinCols && !s.sidebarHidden
	mainCols := cols
	if showSidebar {
		mainCols = cols - sidebarWidth - 1
	}

	// Horizontal outer margins matching OpenCode v2.4.3 routes/session/index.tsx (paddingLeft/Right=2, or 1 if <44).
	hMargin := 2
	if mainCols < 44 {
		hMargin = 1
	}
	contentCols := mainCols - hMargin*2
	if contentCols < 12 {
		hMargin = 0
		contentCols = mainCols
	}
	mPad := strings.Repeat(" ", hMargin)

	// Top session tab bar (matching OpenCode v2.4.3 session-tabs.tsx).
	tabBar := s.renderSessionTabBarLocked(mainCols, footer, hasFooter)

	var transcriptLines []string
	for _, tn := range s.mainNodes {
		switch node := tn.node.(type) {
		case fe.MarkdownText:
			for _, l := range s.renderMarkdownNodeLocked(node, contentCols, st, footer, hasFooter) {
				transcriptLines = append(transcriptLines, mPad+l)
			}
			transcriptLines = append(transcriptLines, "")
		case fe.Thinking:
			for _, l := range s.renderThinkingNodeLocked(node, contentCols) {
				transcriptLines = append(transcriptLines, mPad+l)
			}
			transcriptLines = append(transcriptLines, "")
		case fe.AssistantTurn:
			for _, l := range s.renderAssistantTurnLocked(node, contentCols, st, footer, hasFooter) {
				transcriptLines = append(transcriptLines, mPad+l)
			}
			transcriptLines = append(transcriptLines, "")
		case fe.Toast:
			if s.isPiGStartupNoiseToast(node) {
				continue
			}
			for _, l := range s.renderToastLocked(node, contentCols) {
				transcriptLines = append(transcriptLines, mPad+l)
			}
			transcriptLines = append(transcriptLines, "")
		case fe.FormCard:
			for _, l := range s.renderFormCardLocked(node, contentCols) {
				transcriptLines = append(transcriptLines, mPad+l)
			}
			transcriptLines = append(transcriptLines, "")
		case fe.ToolCard:
			for _, l := range s.renderToolCardLocked(node, contentCols) {
				transcriptLines = append(transcriptLines, mPad+l)
			}
		case fe.Lines:
			// Suppress PiG's stock startup banner / extension-issues dump in RegionMain
			// so OpenCode's clean session view starts directly with the user's message.
			if tn.id == "header" || tn.id == "banner" || s.isPiGStartupBannerLines(node.Lines) {
				continue
			}
			for _, l := range node.Lines {
				if strings.TrimSpace(stripANSI(l)) == "" {
					continue
				}
				transcriptLines = append(transcriptLines, mPad+clipANSI(l, contentCols))
			}
		}
	}

	// Bottom-docked prompt box (inset by hMargin on left/right, matching OpenCode session layout).
	rawPromptLines := s.renderPromptBoxLocked(contentCols, st, footer, hasFooter)
	promptLines := make([]string, len(rawPromptLines))
	for i, pl := range rawPromptLines {
		promptLines[i] = mPad + pl
	}

	// Layout: [tabBar (1 row)] + [blank (1 row)] + [transcript] + [promptLines]
	headerRows := 2 // tab bar + 1-row top breathing room
	viewRows := rows
	if viewRows < headerRows+len(promptLines)+1 {
		viewRows = headerRows + len(promptLines) + 1
	}
	transcriptBudget := viewRows - headerRows - len(promptLines)
	if transcriptBudget < 0 {
		transcriptBudget = 0
	}
	visibleTranscript := transcriptLines
	if len(visibleTranscript) > transcriptBudget {
		visibleTranscript = visibleTranscript[len(visibleTranscript)-transcriptBudget:]
	}

	mainLines := make([]string, 0, viewRows)
	mainLines = append(mainLines, tabBar, "")
	mainLines = append(mainLines, visibleTranscript...)
	for len(mainLines) < headerRows+transcriptBudget {
		mainLines = append(mainLines, "")
	}
	promptStartRow := len(mainLines)
	mainLines = append(mainLines, promptLines...)

	// Composite autocomplete popup flush ABOVE the prompt box, overlaying the
	// bottom rows of the transcript viewport rather than shifting the prompt.
	if below, ok := s.findDockBelowLocked(); ok {
		ac := s.renderAutocompleteLocked(below, contentCols)
		if len(ac) > 0 {
			startRow := promptStartRow - len(ac)
			if startRow < headerRows {
				trim := headerRows - startRow
				if trim < len(ac) {
					ac = ac[trim:]
					startRow = headerRows
				} else {
					ac = nil
				}
			}
			for i, al := range ac {
				r := startRow + i
				if r >= headerRows && r < promptStartRow && r < len(mainLines) {
					mainLines[r] = mPad + al
				}
			}
		}
	}
	if !showSidebar {
		return mainLines
	}

	// Full-height side-by-side right sidebar (38 cols, BackgroundPanel).
	sideLines := s.renderSidebarLocked(sidebarWidth, st, footer, hasFooter)
	totalRows := len(mainLines)
	if len(sideLines) > totalRows {
		totalRows = len(sideLines)
	}
	merged := make([]string, 0, totalRows)
	sep := styleFg(s.theme.BorderSubtle, " ")
	for i := range totalRows {
		left := ""
		if i < len(mainLines) {
			left = mainLines[i]
		}
		right := padRightBg("", s.theme.BackgroundPanel, sidebarWidth)
		if i < len(sideLines) {
			right = sideLines[i]
		}
		merged = append(merged, padRightANSI(left, mainCols)+sep+right)
	}
	return merged
}

// renderSessionTabBarLocked draws OpenCode v2.4.3's compact top session tab strip
// (`⋮ Session Title   +` on BackgroundPanel).
func (s *session) renderSessionTabBarLocked(width int, footer fe.Footer, hasFooter bool) string {
	title := "New session"
	if hasFooter && strings.TrimSpace(footer.SessionName) != "" {
		title = strings.TrimSpace(footer.SessionName)
	}
	if len([]rune(title)) > 28 {
		title = string([]rune(title)[:27]) + "…"
	}
	tabBg := s.theme.BackgroundPanel
	barBg := s.theme.Background
	indicator := "⋮"
	indColor := s.theme.TextMuted
	if _, working := s.findWorkingLocked(); working {
		indicator = blockSpinnerFrames[s.spinFrame%len(blockSpinnerFrames)]
		indColor = s.theme.Secondary
	}
	tabText := " " + fgHex(indColor) + bgHex(tabBg) + indicator + " " + fgHex(s.theme.Text) + title + ansiReset
	tabW := visibleWidth(tabText) + 4
	if tabW < 20 {
		tabW = 20
	}
	if tabW > width-4 {
		tabW = width - 4
	}
	if tabW < 4 {
		return padRightBg("", barBg, width)
	}
	tab := padRightBg(tabText, tabBg, tabW)
	plus := fgHex(s.theme.TextMuted) + bgHex(barBg) + " + " + ansiReset
	return clipANSI(tab+plus, width)
}

// renderPromptBoxLocked draws OpenCode v2.4.3's prompt box:
// - Top padding row inside tinted BackgroundElement box
// - Left vertical accent bar `┃` in agent accent color
// - Inner padding (2 spaces when width >= 44, else 1) with placeholder or cursor
// - Blank separator row before metadata
// - Inside-prompt metadata row: `Build` / `Plan` / `Shell` + `· <model> <provider>` + thinking
// - Bottom half-cell lip `╹` + `▀`
// - Below-prompt hint row: workspace/spinner on left, keybinds/tokens on right
func (s *session) renderPromptBoxLocked(width int, st opencodeStatus, footer fe.Footer, hasFooter bool) []string {
	if width < 10 {
		width = 10
	}
	ed, hasEd := s.findEditorLocked()
	displayAgent := st.agent
	if hasEd && strings.HasPrefix(ed.Text, "!") {
		displayAgent = "Shell"
	}
	accent := s.agentColorLocked(displayAgent)
	bg := s.theme.BackgroundElement
	hPad := 2
	if width < 44 {
		hPad = 1
	}
	// Layout: "┃" (1) + leftPad (hPad) + content (innerW) + rightPad (hPad)
	innerW := width - 1 - hPad*2
	if innerW < 4 {
		hPad = 1
		innerW = width - 3
		if innerW < 4 {
			innerW = 4
		}
	}
	sidePad := strings.Repeat(" ", hPad)

	bar := fgHex(accent) + bgHex(bg) + "┃" + ansiReset
	padRow := func(content string) string {
		return bar + bgHex(bg) + sidePad + ansiReset + padRightBg(content, bg, innerW) + bgHex(bg) + sidePad + ansiReset
	}

	var lines []string
	// 1. Top padding row (paddingTop={1}).
	lines = append(lines, padRow(""))

	// 2. Editor text line(s) or placeholder.
	if !hasEd || ed.Text == "" {
		placeholder := `Ask anything… "Fix a TODO in the codebase"`
		if hasEd && ed.Placeholder != "" {
			placeholder = ed.Placeholder
		}
		cursorCell := fgHex(s.theme.Text) + bgHex(bg) + ansiReverse + " " + ansiReset
		ph := fgHex(s.theme.TextMuted) + bgHex(bg) + clipANSI(placeholder, innerW-1) + ansiReset
		lines = append(lines, padRow(cursorCell+ph))
	} else {
		edLines := renderEditorWithCursor(ed.Text, ed.Cursor, innerW, s.theme.Text, bg)
		for _, el := range edLines {
			lines = append(lines, padRow(el))
		}
	}

	// 3. Blank separator row between editor and metadata (paddingTop={1} on metadata).
	lines = append(lines, padRow(""))

	// 4. Inside-prompt metadata row (no square brackets): Build · <model> <provider> · <thinking>
	agentBadge := ansiBold + fgHex(accent) + bgHex(bg) + displayAgent + ansiReset
	meta := ""
	if hasFooter && footer.Model != "" {
		meta = fgHex(s.theme.TextMuted) + bgHex(bg) + " · " + ansiReset +
			fgHex(s.theme.Text) + bgHex(bg) + footer.Model + ansiReset
		if footer.Provider != "" {
			meta += fgHex(s.theme.TextMuted) + bgHex(bg) + " " + footer.Provider + ansiReset
		}
		if footer.ThinkingLevel != "" && footer.ThinkingLevel != "off" {
			meta += fgHex(s.theme.TextMuted) + bgHex(bg) + " · " + ansiReset +
				ansiBold + fgHex(s.theme.Warning) + bgHex(bg) + footer.ThinkingLevel + ansiReset
		}
	}
	lines = append(lines, padRow(agentBadge+meta))

	// 5. Bottom half-cell lip: `╹` in accent + `▀` (fg=promptBg, bg=pageBg).
	pageBg := bgHex(s.theme.Background)
	lip := fgHex(accent) + pageBg + "╹" + ansiReset + fgHex(bg) + pageBg + strings.Repeat("▀", width-1) + ansiReset
	lines = append(lines, lip)

	// 6. Below-prompt hint row (matching OpenCode v2.4.3 prompt/index.tsx:1963-2047).
	var leftHint, rightHint string
	_, working := s.findWorkingLocked()
	if working {
		barSpinner := renderKnightRiderSpinner(s.spinFrame, accent, s.theme.Background)
		leftHint = " " + barSpinner + "  " + styleFg(s.theme.Text, "esc") + " " + styleFg(s.theme.TextMuted, "interrupt")
	} else if hasFooter && footer.Cwd != "" {
		cwd := footer.Cwd
		if footer.GitBranch != "" {
			cwd += ":" + footer.GitBranch
		}
		leftHint = styleFg(s.theme.TextMuted, cwd)
	}

	if hasFooter && footer.ContextUsage.Tokens > 0 {
		tokStr := formatTokens(footer.ContextUsage.Tokens)
		var ctxMeta string
		if footer.ContextUsage.Percent > 0 {
			ctxMeta = fmt.Sprintf("%s (%.0f%%)", tokStr, footer.ContextUsage.Percent)
		} else {
			ctxMeta = tokStr
		}
		rightHint = styleFg(s.theme.TextMuted, ctxMeta) + "  " +
			styleFg(s.theme.Text, "ctrl+p") + " " + styleFg(s.theme.TextMuted, "commands")
	} else {
		rightHint = styleFg(s.theme.Text, "shift+tab") + " " + styleFg(s.theme.TextMuted, "agents") + "  " +
			styleFg(s.theme.Text, "ctrl+p") + " " + styleFg(s.theme.TextMuted, "commands")
	}

	rightW := visibleWidth(rightHint)
	leftBudget := width - rightW - 2
	if leftBudget < 0 {
		leftBudget = 0
	}
	if visibleWidth(leftHint) > leftBudget {
		if !working && hasFooter && footer.Cwd != "" {
			cwd := footer.Cwd
			if footer.GitBranch != "" {
				cwd += ":" + footer.GitBranch
			}
			leftHint = styleFg(s.theme.TextMuted, truncateLeft(cwd, leftBudget))
		} else {
			leftHint = clipANSI(leftHint, leftBudget)
		}
	}
	gap := width - visibleWidth(leftHint) - rightW
	if gap < 1 {
		gap = 1
	}
	lines = append(lines, clipANSI(leftHint+strings.Repeat(" ", gap)+rightHint, width))
	return lines
}

// renderEditorWithCursor places an inverse-video cursor at exact UTF-16 offset.
func renderEditorWithCursor(text string, cursorUTF16, width int, fg, bg string) []string {
	// Convert UTF-16 offset to byte offset in text.
	byteOff := utf16OffsetToByteOffset(text, cursorUTF16)
	before := text[:byteOff]
	after := text[byteOff:]

	var curChar string
	if len(after) > 0 {
		r, sz := utf8.DecodeRuneInString(after)
		if r == '\n' {
			curChar = " "
		} else {
			curChar = string(r)
			after = after[sz:]
		}
	} else {
		curChar = " "
	}

	styled := fgHex(fg) + bgHex(bg) + before + ansiReverse + curChar + ansiReset + fgHex(fg) + bgHex(bg) + after + ansiReset
	rawLines := strings.Split(styled, "\n")
	out := make([]string, 0, len(rawLines))
	for _, rl := range rawLines {
		out = append(out, clipANSI(rl, width))
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

func utf16OffsetToByteOffset(s string, u16 int) int {
	if u16 <= 0 {
		return 0
	}
	units := 0
	for i, r := range s {
		if units >= u16 {
			return i
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return len(s)
}

func (s *session) renderAutocompleteLocked(below fe.Lines, width int) []string {
	if width < 8 {
		width = 8
	}
	innerW := width - 2 // left rail (1) + inner body + right border (1)
	pageBg := bgHex(s.theme.Background)
	popupBg := s.theme.popupBg()
	selBg := s.theme.selectionBg()
	selBorder := s.theme.selectionBorder()
	rightRail := fgHex(s.theme.Border) + pageBg + "┃" + ansiReset

	isSlash := false
	if ed, hasEd := s.findEditorLocked(); hasEd && strings.HasPrefix(strings.TrimLeft(ed.Text, " "), "/") {
		isSlash = true
	}

	type acRow struct {
		name     string
		desc     string
		selected bool
	}

	var rows []acRow
	if below.View != nil {
		if list := findSelectList(&below.View.Root); list != nil && len(list.Items) > 0 {
			maxShow := 10
			total := len(list.Items)
			start := 0
			if list.Selected >= maxShow {
				start = list.Selected - maxShow + 1
			}
			if start+maxShow > total {
				start = total - maxShow
				if start < 0 {
					start = 0
				}
			}
			end := start + maxShow
			if end > total {
				end = total
			}
			for i, item := range list.Items[start:end] {
				name := item.Label
				if name == "" {
					name = item.Value
				}
				if isSlash && name != "" && !strings.HasPrefix(name, "/") {
					name = "/" + name
				}
				rows = append(rows, acRow{
					name:     name,
					desc:     stripProvenanceTag(strings.TrimSpace(item.Description)),
					selected: start+i == list.Selected,
				})
			}
		}
	}

	// Fallback: parse PiG plain-text autocomplete lines ("→ name   description") into structured rows.
	if len(rows) == 0 {
		for _, l := range below.Lines {
			trimmed := strings.TrimSpace(stripANSI(l))
			if trimmed == "" {
				continue
			}
			// Skip PiG's "(1/54)" counter footer lines if present.
			if strings.HasPrefix(trimmed, "(") && strings.HasSuffix(trimmed, ")") && strings.Contains(trimmed, "/") {
				continue
			}
			if len(rows) >= 10 {
				break
			}
			selected := strings.HasPrefix(trimmed, "→") || strings.HasPrefix(trimmed, "▸") || strings.HasPrefix(trimmed, ">")
			clean := strings.TrimSpace(strings.TrimLeft(trimmed, "→▸>"))
			name, desc := splitAutocompletePlainLine(clean)
			if isSlash && name != "" && !strings.HasPrefix(name, "/") {
				name = "/" + name
			}
			rows = append(rows, acRow{name: name, desc: stripProvenanceTag(desc), selected: selected})
		}
	}

	if len(rows) == 0 {
		return nil
	}

	maxCmdW := 0
	for _, r := range rows {
		if w := visibleWidth(r.name); w > maxCmdW {
			maxCmdW = w
		}
	}
	if maxCmdW > 22 {
		maxCmdW = 22
	}
	cmdColW := maxCmdW + 2
	bodyAvail := innerW - 2 // 1 space left + 1 space right padding
	if bodyAvail < 4 {
		bodyAvail = 4
	}
	if cmdColW > bodyAvail {
		cmdColW = bodyAvail
	}

	out := make([]string, 0, len(rows))
	for _, r := range rows {
		rowBg := popupBg
		leftColor := s.theme.Border
		nameFg := s.theme.Text
		descFg := s.theme.TextMuted
		if r.selected {
			rowBg = selBg
			leftColor = selBorder
			nameFg = s.theme.Text
			descFg = s.theme.Text
		}
		leftRail := fgHex(leftColor) + pageBg + "┃" + ansiReset

		nameDisp := clipANSI(r.name, cmdColW)
		nameW := visibleWidth(nameDisp)
		padCols := cmdColW - nameW
		if padCols < 0 {
			padCols = 0
		}

		var body string
		if r.desc != "" && bodyAvail > cmdColW+1 {
			descMax := bodyAvail - cmdColW - 1
			desc := clipANSI(r.desc, descMax)
			body = fgHex(nameFg) + bgHex(rowBg) + " " + nameDisp + strings.Repeat(" ", padCols+1) + ansiReset +
				fgHex(descFg) + bgHex(rowBg) + desc + ansiReset
		} else {
			body = fgHex(nameFg) + bgHex(rowBg) + " " + nameDisp + ansiReset
		}
		out = append(out, leftRail+padRightBg(body, rowBg, innerW)+rightRail)
	}
	return out
}

// stripProvenanceTag removes PiG's leading provenance tag ("[t] ", "[u] ", "[p] ", "[u:...] ")
// from slash command descriptions so the popup matches OpenCode v2.4.3's clean description text.
func stripProvenanceTag(desc string) string {
	if strings.HasPrefix(desc, "[") {
		if closeIdx := strings.IndexByte(desc, ']'); closeIdx > 1 && closeIdx < 24 {
			rest := strings.TrimSpace(desc[closeIdx+1:])
			if rest != "" {
				return rest
			}
		}
	}
	return desc
}

// splitAutocompletePlainLine splits a PiG SelectList fallback row ("cmd   description text")
// into (name, description) on a run of 2+ spaces (or single space if first token is a command).
func splitAutocompletePlainLine(s string) (name, desc string) {
	if idx := strings.Index(s, "  "); idx > 0 {
		return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx:])
	}
	if idx := strings.IndexByte(s, ' '); idx > 0 {
		return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+1:])
	}
	return s, ""
}
func findSelectList(node *fe.ViewNode) *fe.ViewNode {
	if node == nil {
		return nil
	}
	if node.Kind == fe.ViewKindSelectList {
		return node
	}
	for i := range node.Children {
		if found := findSelectList(&node.Children[i]); found != nil {
			return found
		}
	}
	return nil
}

func (s *session) renderMarkdownNodeLocked(node fe.MarkdownText, width int, st opencodeStatus, footer fe.Footer, hasFooter bool) []string {
	accent := s.agentColorLocked(st.agent)
	if node.Role == fe.RoleUser {
		// Match OpenCode v2.4.3 UserMessage (routes/session/index.tsx:2564-2612):
		// left ┃ accent bar, BackgroundPanel fill, paddingTop=1, paddingBottom=1, paddingLeft/Right=2.
		bg := s.theme.BackgroundPanel
		hPad := 2
		if width < 44 {
			hPad = 1
		}
		innerW := width - 1 - hPad*2
		if innerW < 4 {
			hPad = 1
			innerW = width - 3
			if innerW < 4 {
				innerW = 4
			}
		}
		sidePad := strings.Repeat(" ", hPad)
		wrapped := wrapPlain(node.Text, innerW)
		out := make([]string, 0, len(wrapped)+2)
		bar := fgHex(accent) + bgHex(bg) + "┃" + ansiReset
		padRow := func(content string) string {
			return bar + bgHex(bg) + sidePad + ansiReset + padRightBg(content, bg, innerW) + bgHex(bg) + sidePad + ansiReset
		}
		out = append(out, padRow(""))
		for _, wl := range wrapped {
			out = append(out, padRow(fgHex(s.theme.Text)+bgHex(bg)+wl+ansiReset))
		}
		out = append(out, padRow(""))
		return out
	}

	// Assistant message: wrapped Markdown + footer `▣ Build · <model>`
	wrapped := wrapPlain(node.Text, width)
	out := make([]string, 0, len(wrapped)+1)
	for _, wl := range wrapped {
		out = append(out, styleFg(s.theme.Text, wl))
	}
	if !node.Streaming {
		model := ""
		if hasFooter && footer.Model != "" {
			model = " · " + footer.Model
		}
		badge := styleFg(accent, "▣ "+st.agent) + styleFg(s.theme.TextMuted, model)
		out = append(out, badge)
	}
	return out
}
func (s *session) renderThinkingNodeLocked(node fe.Thinking, width int) []string {
	if node.Hidden || strings.TrimSpace(node.Text) == "" {
		label := "Thought"
		if node.Streaming {
			label = "Thinking…"
		}
		return []string{styleFg(s.theme.Warning, ansiItalic+label)}
	}
	header := "Thought"
	if node.Streaming {
		header = "Thinking…"
	}
	out := []string{styleFg(s.theme.Warning, header)}
	for _, wl := range wrapPlain(node.Text, width-2) {
		out = append(out, "  "+styleFg(s.theme.TextMuted, wl))
	}
	return out
}
func (s *session) renderAssistantTurnLocked(turn fe.AssistantTurn, width int, st opencodeStatus, footer fe.Footer, hasFooter bool) []string {
	accent := s.agentColorLocked(st.agent)
	var out []string
	for _, part := range turn.Parts {
		if part.Thinking != nil {
			out = append(out, s.renderThinkingNodeLocked(*part.Thinking, width)...)
		}
		if part.Markdown != nil {
			wrapped := wrapPlain(part.Markdown.Text, width)
			for _, wl := range wrapped {
				out = append(out, styleFg(s.theme.Text, wl))
			}
		}
	}
	for _, errLine := range turn.TerminalError {
		if strings.TrimSpace(stripANSI(errLine)) == "" {
			continue
		}
		out = append(out, clipANSI(styleFg(s.theme.Error, stripANSI(errLine)), width))
	}
	if !turn.Streaming {
		model := ""
		if hasFooter && footer.Model != "" {
			model = " · " + footer.Model
		}
		usageMeta := ""
		if turn.TurnUsage != nil {
			u := turn.TurnUsage
			var bits []string
			if total := u.Input + u.Output; total > 0 {
				bits = append(bits, formatTokens(total)+" tok")
			}
			if u.Cost > 0 {
				bits = append(bits, fmt.Sprintf("$%.4f", u.Cost))
			}
			if u.Duration > 0 {
				bits = append(bits, formatDurationShort(u.Duration))
			}
			if len(bits) > 0 {
				usageMeta = " · " + strings.Join(bits, " · ")
			}
		}
		badge := styleFg(accent, "▣ "+st.agent) + styleFg(s.theme.TextMuted, model+usageMeta)
		out = append(out, clipANSI(badge, width))
	}
	return out
}

func formatDurationShort(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func (s *session) renderToastLocked(toast fe.Toast, width int) []string {
	if width < 8 {
		width = 8
	}
	bg := s.theme.BackgroundPanel
	accent := s.theme.Info
	icon := "ℹ"
	switch toast.Level {
	case fe.ToastWarning:
		accent = s.theme.Warning
		icon = "⚠"
	case fe.ToastError:
		accent = s.theme.Error
		icon = "✖"
	}
	innerW := width - 2
	if innerW < 4 {
		innerW = 4
	}
	bar := fgHex(accent) + bgHex(bg) + "┃" + ansiReset
	row := func(content string) string {
		return bar + bgHex(bg) + " " + ansiReset + padRightBg(content, bg, innerW)
	}

	text := strings.TrimSpace(toast.Text)
	if text == "" && len(toast.Lines) > 0 {
		var clean []string
		for _, l := range toast.Lines {
			if s := strings.TrimSpace(stripANSI(l)); s != "" {
				clean = append(clean, s)
			}
		}
		text = strings.Join(clean, "\n")
	}
	wrapped := wrapPlain(text, innerW-2)
	out := make([]string, 0, len(wrapped))
	for i, wl := range wrapped {
		if i == 0 {
			out = append(out, row(fgHex(accent)+bgHex(bg)+icon+" "+fgHex(s.theme.Text)+wl+ansiReset))
		} else {
			out = append(out, row(fgHex(s.theme.Text)+bgHex(bg)+"  "+wl+ansiReset))
		}
	}
	return out
}

func (s *session) renderFormCardLocked(card fe.FormCard, width int) []string {
	s.ensureFormStateLocked(card)
	if width < 16 {
		width = 16
	}
	bg := s.theme.BackgroundPanel
	bd := s.theme.BorderActive
	innerW := width - 2
	if innerW < 8 {
		innerW = 8
	}
	bar := fgHex(bd) + bgHex(bg) + "┃" + ansiReset
	row := func(content string) string {
		return bar + bgHex(bg) + " " + ansiReset + padRightBg(content, bg, innerW)
	}

	title := card.Title
	if title == "" {
		title = "Question"
	}
	out := []string{
		row(ansiBold + fgHex(s.theme.Secondary) + bgHex(bg) + "? " + fgHex(s.theme.Text) + title + ansiReset),
	}

	fields := flattenFormFields(card)
	for fi, f := range fields {
		if f.Label != "" {
			out = append(out, row(fgHex(s.theme.Text)+bgHex(bg)+f.Label+ansiReset))
		}
		if f.Description != "" {
			out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+f.Description+ansiReset))
		}
		isMulti := strings.EqualFold(f.Kind, "checkbox")
		for oi, opt := range f.Options {
			focused := fi == s.form.fieldIdx && oi == s.form.optIdx
			cursor := "  "
			if focused {
				cursor = "▸ "
			}
			var mark string
			if isMulti {
				if s.form.multiCheck[f.ID][opt.Value] {
					mark = "☑ "
				} else {
					mark = "☐ "
				}
			} else {
				if s.form.singlePick[f.ID] == opt.Value {
					mark = "◉ "
				} else {
					mark = "○ "
				}
			}
			label := opt.Label
			if label == "" {
				label = opt.Value
			}
			numPrefix := fmt.Sprintf("%d. ", oi+1)
			if focused {
				line := fgHex(s.theme.Secondary) + bgHex(s.theme.BackgroundElement) + cursor + mark + numPrefix + ansiBold + label + ansiReset
				if opt.Description != "" {
					line += fgHex(s.theme.TextMuted) + bgHex(s.theme.BackgroundElement) + " — " + opt.Description + ansiReset
				}
				out = append(out, bar+bgHex(s.theme.BackgroundElement)+" "+ansiReset+padRightBg(line, s.theme.BackgroundElement, innerW))
			} else {
				line := fgHex(s.theme.Text) + bgHex(bg) + cursor + mark + numPrefix + label + ansiReset
				if opt.Description != "" {
					line += fgHex(s.theme.TextMuted) + bgHex(bg) + " — " + opt.Description + ansiReset
				}
				out = append(out, row(line))
			}
		}
	}

	hint := "↑/↓ move · space toggle · 1-9 pick · enter submit · esc cancel"
	out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+hint+ansiReset))
	return out
}

func (s *session) renderToolCardLocked(card fe.ToolCard, width int) []string {
	name := strings.ToLower(strings.TrimSpace(card.Name))
	argStr := func(keys ...string) string {
		if card.Arguments == nil {
			return ""
		}
		for _, k := range keys {
			if v, ok := card.Arguments[k]; ok {
				if str, ok := v.(string); ok && str != "" {
					return str
				}
			}
		}
		return ""
	}

	// Inline tools
	switch name {
	case "read":
		p := argStr("filePath", "path", "file_path")
		if p == "" {
			p = strings.TrimPrefix(card.Header, "read ")
		}
		return []string{clipANSI(styleFg(s.theme.TextMuted, "→ Read ")+styleFg(s.theme.Text, p), width)}
	case "glob":
		pat := argStr("pattern")
		return []string{clipANSI(styleFg(s.theme.TextMuted, "✱ Glob ")+styleFg(s.theme.Text, fmt.Sprintf("%q", pat)), width)}
	case "grep":
		pat := argStr("pattern")
		return []string{clipANSI(styleFg(s.theme.TextMuted, "✱ Grep ")+styleFg(s.theme.Text, fmt.Sprintf("%q", pat)), width)}
	case "skill":
		sn := argStr("id", "name", "skill")
		return []string{clipANSI(styleFg(s.theme.TextMuted, "→ Skill ")+styleFg(s.theme.Text, sn), width)}
	case "webfetch":
		u := argStr("url")
		return []string{clipANSI(styleFg(s.theme.TextMuted, "% WebFetch ")+styleFg(s.theme.Info, u), width)}
	case "websearch":
		q := argStr("query", "q")
		return []string{clipANSI(styleFg(s.theme.Info, "◈ WebSearch ")+styleFg(s.theme.Text, fmt.Sprintf("%q", q)), width)}
	case "question":
		q := argStr("question", "header", "title")
		if q == "" {
			q = card.Header
		}
		if q != "" {
			return []string{clipANSI(styleFg(s.theme.Secondary, "? Question ")+styleFg(s.theme.Text, q), width)}
		}
		return []string{clipANSI(styleFg(s.theme.Secondary, "? Question"), width)}
	case "subagent", "task":
		agent := argStr("subagent_type", "agent", "type")
		desc := argStr("description", "prompt")
		if desc == "" {
			desc = card.Header
		}
		label := "✓ Subagent"
		if agent != "" {
			label += " [" + agent + "]"
		}
		if desc != "" {
			return []string{clipANSI(styleFg(s.theme.Success, label)+styleFg(s.theme.TextMuted, " ")+styleFg(s.theme.Text, desc), width)}
		}
		return []string{clipANSI(styleFg(s.theme.Success, label), width)}
	}

	// Block tools: BackgroundPanel + left `┃` border
	bg := s.theme.BackgroundPanel
	borderColor := s.theme.Border
	if card.Status == fe.ToolError {
		borderColor = s.theme.Error
	}
	innerW := width - 2
	if innerW < 4 {
		innerW = 4
	}
	bar := fgHex(borderColor) + bgHex(bg) + "┃" + ansiReset
	row := func(content string) string {
		return bar + bgHex(bg) + " " + ansiReset + padRightBg(content, bg, innerW)
	}
	renderDiffLines := func(diffText string) []string {
		var diffOut []string
		for i, dl := range strings.Split(strings.TrimRight(diffText, "\n"), "\n") {
			if i >= 16 && !card.Expanded {
				break
			}
			switch {
			case strings.HasPrefix(dl, "@@"):
				diffOut = append(diffOut, row(fgHex(s.theme.Info)+bgHex(bg)+dl+ansiReset))
			case strings.HasPrefix(dl, "+") && !strings.HasPrefix(dl, "+++"):
				diffOut = append(diffOut, bar+bgHex(s.theme.DiffAddedBg)+" "+fgHex(s.theme.DiffAdded)+padRightBg(dl, s.theme.DiffAddedBg, innerW))
			case strings.HasPrefix(dl, "-") && !strings.HasPrefix(dl, "---"):
				diffOut = append(diffOut, bar+bgHex(s.theme.DiffRemovedBg)+" "+fgHex(s.theme.DiffRemoved)+padRightBg(dl, s.theme.DiffRemovedBg, innerW))
			default:
				diffOut = append(diffOut, row(fgHex(s.theme.TextMuted)+bgHex(bg)+dl+ansiReset))
			}
		}
		return diffOut
	}

	var out []string
	switch name {
	case "shell", "bash":
		cmd := argStr("command")
		if cmd == "" {
			cmd = strings.TrimPrefix(card.Header, "$ ")
		}
		out = append(out, row(fgHex(s.theme.Primary)+bgHex(bg)+"$ "+fgHex(s.theme.Text)+cmd+ansiReset))
		if card.Output != "" {
			lines := strings.Split(strings.TrimRight(card.Output, "\n"), "\n")
			limit := 10
			if card.Expanded && len(lines) > limit {
				limit = len(lines)
			}
			for i, l := range lines {
				if i >= limit {
					out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+fmt.Sprintf("… %d more lines", len(lines)-limit)+ansiReset))
					break
				}
				out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+l+ansiReset))
			}
		}
	case "edit":
		p := argStr("filePath", "path", "file_path")
		if p == "" && card.Diff != nil {
			p = card.Diff.Path
		}
		out = append(out, row(fgHex(s.theme.Secondary)+bgHex(bg)+"← Edit "+fgHex(s.theme.Text)+p+ansiReset))
		diffText := ""
		if card.Diff != nil {
			diffText = card.Diff.Text
		} else if card.Output != "" {
			diffText = card.Output
		}
		if diffText != "" {
			out = append(out, renderDiffLines(diffText)...)
		}
	case "patch":
		out = append(out, row(fgHex(s.theme.Secondary)+bgHex(bg)+"← Patch"+ansiReset))
		diffText := ""
		if card.Diff != nil {
			diffText = card.Diff.Text
		} else if patchArg := argStr("patchText", "patch"); patchArg != "" {
			diffText = patchArg
		} else if card.Output != "" {
			diffText = card.Output
		}
		if diffText != "" {
			out = append(out, renderDiffLines(diffText)...)
		}
	case "write":
		p := argStr("filePath", "path", "file_path")
		out = append(out, row(fgHex(s.theme.Success)+bgHex(bg)+"# Wrote "+fgHex(s.theme.Text)+p+ansiReset))
	case "execute":
		desc := argStr("description")
		hdr := "⚡ CodeMode"
		if desc != "" {
			hdr += " " + desc
		}
		out = append(out, row(fgHex(s.theme.Accent)+bgHex(bg)+hdr+ansiReset))
		if card.Output != "" {
			lines := strings.Split(strings.TrimRight(card.Output, "\n"), "\n")
			limit := 8
			if card.Expanded && len(lines) > limit {
				limit = len(lines)
			}
			for i, l := range lines {
				if i >= limit {
					out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+fmt.Sprintf("… %d more lines", len(lines)-limit)+ansiReset))
					break
				}
				out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+l+ansiReset))
			}
		}
	case "todowrite":
		out = append(out, row(fgHex(s.theme.Primary)+bgHex(bg)+"# Todos"+ansiReset))
		if card.Output != "" {
			for _, tl := range strings.Split(strings.TrimSpace(card.Output), "\n") {
				out = append(out, row(fgHex(s.theme.Text)+bgHex(bg)+tl+ansiReset))
			}
		}
	default:
		hdr := card.Header
		if hdr == "" {
			hdr = card.Name
		}
		out = append(out, row(fgHex(s.theme.Text)+bgHex(bg)+hdr+ansiReset))
	}

	return out
}

func (s *session) renderSidebarLocked(width int, st opencodeStatus, footer fe.Footer, hasFooter bool) []string {
	bg := s.theme.BackgroundPanel
	innerW := width - 2
	row := func(content string) string {
		return bgHex(bg) + " " + ansiReset + padRightBg(content, bg, innerW) + bgHex(bg) + " " + ansiReset
	}
	heading := func(title string) string {
		return row(ansiBold + fgHex(s.theme.Text) + bgHex(bg) + title + ansiReset)
	}

	var out []string
	// Session Title
	title := "New Session"
	if hasFooter && footer.SessionName != "" {
		title = footer.SessionName
	}
	out = append(out, heading(title))
	out = append(out, row(""))

	// Context
	out = append(out, heading("Context"))
	toks := 0
	pct := 0.0
	cost := 0.0
	if hasFooter {
		toks = footer.ContextUsage.Tokens
		pct = footer.ContextUsage.Percent
		cost = footer.UsageTotals.Cost
	}
	out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+fmt.Sprintf("%s tokens", formatTokens(toks))+ansiReset))
	out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+fmt.Sprintf("%.0f%% used", pct)+ansiReset))
	out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+fmt.Sprintf("$%.2f spent", cost)+ansiReset))
	out = append(out, row(""))

	// Todo
	out = append(out, heading("Todo"))
	if len(st.todos) == 0 {
		out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+"No todos"+ansiReset))
	} else {
		for _, td := range st.todos {
			out = append(out, row(fgHex(s.theme.Text)+bgHex(bg)+td+ansiReset))
		}
	}
	out = append(out, row(""))

	// Modified Files
	out = append(out, heading("Modified Files"))
	if len(st.modified) == 0 {
		out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+"None"+ansiReset))
	} else {
		for _, mf := range st.modified {
			out = append(out, row(fgHex(s.theme.Text)+bgHex(bg)+mf+ansiReset))
		}
	}
	out = append(out, row(""))

	// MCP
	out = append(out, heading("MCP"))
	mcpText := "0 connected"
	if st.mcp != "" {
		mcpText = st.mcp
	}
	out = append(out, row(fgHex(s.theme.TextMuted)+bgHex(bg)+mcpText+ansiReset))
	out = append(out, row(""))

	// Bottom version
	out = append(out, row(fgHex(s.theme.Success)+bgHex(bg)+"• "+fgHex(s.theme.TextMuted)+appDisplayVersion+ansiReset))

	return out
}

func (s *session) renderSelectorModalLocked(sel fe.Selector, cols int) []string {
	w := cols - 8
	if w > 64 {
		w = 64
	}
	if w < 28 {
		w = cols - 2
	}
	bg := s.theme.BackgroundPanel
	bd := s.theme.BorderActive
	innerW := w - 2

	var out []string
	out = append(out, fgHex(bd)+"┌"+strings.Repeat("─", innerW)+"┐"+ansiReset)
	title := sel.Title
	if title == "" {
		title = "Select"
	}
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(" "+ansiBold+fgHex(s.theme.Text)+bgHex(bg)+title+ansiReset, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	if sel.Searchable {
		q := sel.Query
		if q == "" {
			q = "Type to filter…"
		}
		out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(" "+fgHex(s.theme.TextMuted)+bgHex(bg)+q+ansiReset, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	}
	maxItems := 10
	for i, item := range sel.Items {
		if i >= maxItems {
			break
		}
		mark := "  "
		if item.Checked {
			mark = "✓ "
		}
		if item.ID == sel.Selected {
			line := " " + fgHex(s.theme.Secondary) + bgHex(s.theme.BackgroundElement) + "→ " + mark + item.Label + ansiReset
			out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(line, s.theme.BackgroundElement, innerW)+fgHex(bd)+"│"+ansiReset)
		} else {
			line := "   " + fgHex(s.theme.Text) + bgHex(bg) + mark + item.Label + ansiReset
			out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(line, bg, innerW)+fgHex(bd)+"│"+ansiReset)
		}
	}
	hint := " " + fgHex(s.theme.TextMuted) + bgHex(bg) + "enter select · esc close" + ansiReset
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(hint, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	out = append(out, fgHex(bd)+"└"+strings.Repeat("─", innerW)+"┘"+ansiReset)
	return out
}

func (s *session) renderSettingsModalLocked(set fe.Settings, cols int) []string {
	w := cols - 8
	if w > 64 {
		w = 64
	}
	if w < 28 {
		w = cols - 2
	}
	bg := s.theme.BackgroundPanel
	bd := s.theme.BorderActive
	innerW := w - 2

	var out []string
	out = append(out, fgHex(bd)+"┌"+strings.Repeat("─", innerW)+"┐"+ansiReset)
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(" "+ansiBold+fgHex(s.theme.Text)+bgHex(bg)+"Settings"+ansiReset, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	for i, item := range set.Items {
		if i >= 12 {
			break
		}
		val := item.Value
		if item.Submenu {
			val = "›"
		}
		if item.ID == set.Selected {
			line := " " + fgHex(s.theme.Secondary) + bgHex(s.theme.BackgroundElement) + "→ " + item.Label + "  " + val + ansiReset
			out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(line, s.theme.BackgroundElement, innerW)+fgHex(bd)+"│"+ansiReset)
		} else {
			line := "   " + fgHex(s.theme.Text) + bgHex(bg) + item.Label + "  " + fgHex(s.theme.TextMuted) + val + ansiReset
			out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(line, bg, innerW)+fgHex(bd)+"│"+ansiReset)
		}
	}
	hint := " " + fgHex(s.theme.TextMuted) + bgHex(bg) + "enter toggle · esc close" + ansiReset
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(hint, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	out = append(out, fgHex(bd)+"└"+strings.Repeat("─", innerW)+"┘"+ansiReset)
	return out
}

func (s *session) renderOverlayModalLocked(ov fe.Overlay, cols int) []string {
	w := ov.Width + 2
	if w < 24 {
		w = 40
	}
	if w > cols-2 {
		w = cols - 2
	}
	bg := s.theme.BackgroundPanel
	bd := s.theme.BorderActive
	innerW := w - 2

	out := make([]string, 0, len(ov.Lines)+2)
	out = append(out, fgHex(bd)+"┌"+strings.Repeat("─", innerW)+"┐"+ansiReset)
	for _, l := range ov.Lines {
		out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(l, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	}
	out = append(out, fgHex(bd)+"└"+strings.Repeat("─", innerW)+"┘"+ansiReset)
	return out
}

func (s *session) renderCommandPaletteModalLocked(cols int) []string {
	w := cols - 8
	if w > 64 {
		w = 64
	}
	if w < 28 {
		w = cols - 2
	}
	if w < 12 {
		w = 12
	}
	bg := s.theme.BackgroundPanel
	bd := s.theme.BorderActive
	innerW := w - 2

	items := s.filteredPaletteItemsLocked()
	var out []string
	out = append(out, fgHex(bd)+"┌"+strings.Repeat("─", innerW)+"┐"+ansiReset)
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(" "+ansiBold+fgHex(s.theme.Text)+bgHex(bg)+"Commands"+ansiReset, bg, innerW)+fgHex(bd)+"│"+ansiReset)

	queryLine := s.paletteQuery
	if queryLine == "" {
		queryLine = fgHex(s.theme.TextMuted) + bgHex(bg) + "Type to filter commands…" + ansiReset
	} else {
		queryLine = fgHex(s.theme.Text) + bgHex(bg) + "> " + queryLine + ansiReverse + " " + ansiReset
	}
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(" "+queryLine, bg, innerW)+fgHex(bd)+"│"+ansiReset)

	maxItems := 10
	if len(items) == 0 {
		out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg("   "+fgHex(s.theme.TextMuted)+bgHex(bg)+"No matching commands"+ansiReset, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	} else {
		selIdx := s.paletteIdx
		if selIdx < 0 || selIdx >= len(items) {
			selIdx = 0
		}
		start := 0
		if selIdx >= maxItems {
			start = selIdx - maxItems + 1
		}
		for i := start; i < len(items) && i < start+maxItems; i++ {
			it := items[i]
			if i == selIdx {
				line := " " + fgHex(s.theme.Secondary) + bgHex(s.theme.BackgroundElement) + "▸ " + ansiBold + it.Command + ansiReset +
					fgHex(s.theme.TextMuted) + bgHex(s.theme.BackgroundElement) + "  " + it.Description + ansiReset
				out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(line, s.theme.BackgroundElement, innerW)+fgHex(bd)+"│"+ansiReset)
			} else {
				line := "   " + fgHex(s.theme.Text) + bgHex(bg) + it.Command + ansiReset +
					fgHex(s.theme.TextMuted) + bgHex(bg) + "  " + it.Description + ansiReset
				out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(line, bg, innerW)+fgHex(bd)+"│"+ansiReset)
			}
		}
	}

	hint := " " + fgHex(s.theme.TextMuted) + bgHex(bg) + "↑/↓ navigate · enter run · esc close" + ansiReset
	out = append(out, fgHex(bd)+"│"+ansiReset+padRightBg(hint, bg, innerW)+fgHex(bd)+"│"+ansiReset)
	out = append(out, fgHex(bd)+"└"+strings.Repeat("─", innerW)+"┘"+ansiReset)
	return out
}

func overlayCentered(base, modal []string, cols int) []string {
	if len(modal) == 0 {
		return base
	}
	out := make([]string, len(base))
	copy(out, base)
	for len(out) < len(modal) {
		out = append(out, "")
	}
	startR := (len(out) - len(modal)) / 2
	if startR < 0 {
		startR = 0
	}
	modalW := visibleWidth(modal[0])
	padL := 0
	if cols > modalW {
		padL = (cols - modalW) / 2
	}
	prefix := strings.Repeat(" ", padL)
	for i, ml := range modal {
		r := startR + i
		if r < len(out) {
			out[r] = prefix + ml
		}
	}
	return out
}

func formatTokens(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

func truncateLeft(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= maxCols {
		return s
	}
	if maxCols == 1 {
		return "…"
	}
	return "…" + string(rs[len(rs)-(maxCols-1):])
}

// Keep utf16 import used for UTF-16 helpers if needed by tests.
var _ = utf16.Encode
