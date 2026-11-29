package pislate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const (
	ComposerShelfLines      = 4
	FocusedThinkingMinWidth = 32
)

func ComposerPaddingX(density string) int {
	if density == "compact" {
		return 2
	}
	return 4
}

// InscribedBorder draws a single horizontal box edge with optional left and right labels.
func InscribedBorder(left, right string, width int, paint func(string) string, open, close string) string {
	if width <= 0 {
		return ""
	}
	if width == 1 {
		return paint(open)
	}
	if width == 2 {
		return paint(open + close)
	}
	leftText := left
	rightText := right
	const corners = 2
	const minFill = 1
	for corners+tui.VisibleWidth(leftText)+tui.VisibleWidth(rightText)+minFill > width && tui.VisibleWidth(rightText) > 0 {
		rightText = tui.TruncateToWidth(rightText, max(0, tui.VisibleWidth(rightText)-1), "", false)
	}
	for corners+tui.VisibleWidth(leftText)+tui.VisibleWidth(rightText)+minFill > width && tui.VisibleWidth(leftText) > 0 {
		leftText = tui.TruncateToWidth(leftText, max(0, tui.VisibleWidth(leftText)-1), "", false)
	}
	fill := max(minFill, width-corners-tui.VisibleWidth(leftText)-tui.VisibleWidth(rightText))
	return paint(open) + leftText + paint(strings.Repeat("─", fill)) + rightText + paint(close)
}

// ComposerStatusContextEdge renders the top border with working animation/status,
// overflow count, context resources, and optional PID.
func ComposerStatusContextEdge(resources string, width int, paint func(string) string, hiddenLines int, status string, rightSuffix string) string {
	if width <= 0 {
		return ""
	}
	if width == 1 {
		return paint("┌")
	}
	if width == 2 {
		return paint("┌┐")
	}
	innerWidth := width - 2
	more := ""
	if hiddenLines > 0 {
		more = paint(fmt.Sprintf(" ↑ %d more ", hiddenLines))
	}
	const minFill = 1
	prefix := paint("── ")
	suffix := ""
	if rightSuffix != "" {
		suffix = " " + rightSuffix + " "
	}
	statusReserve := 0
	if status != "" {
		statusReserve = 5
	}
	if tui.VisibleWidth(suffix)+minFill+statusReserve > innerWidth {
		suffix = ""
	}
	suffixWidth := tui.VisibleWidth(suffix)
	leftBudget := innerWidth - minFill - suffixWidth
	left := ""
	if status != "" {
		bodyBudget := max(0, leftBudget-tui.VisibleWidth(prefix)-1)
		body := tui.TruncateToWidth(status, bodyBudget, "", false)
		left = tui.TruncateToWidth(prefix+body+" ", leftBudget, "", false)
		if more != "" && tui.VisibleWidth(left)+tui.VisibleWidth(more) <= leftBudget {
			left += more
		}
	} else {
		left = tui.TruncateToWidth(more, leftBudget, "", false)
	}
	right := ""
	if resources != "" {
		right = tui.TruncateToWidth(" "+resources+" ", max(0, leftBudget-tui.VisibleWidth(left)), "", false)
	}
	fill := max(minFill, innerWidth-tui.VisibleWidth(left)-tui.VisibleWidth(right)-suffixWidth)
	return paint("┌") + left + paint(strings.Repeat("─", fill)) + right + suffix + paint("┐")
}

type ComposerLabelsInput struct {
	Project  string
	Branch   string
	Model    string
	Thinking string
	Tokens   string
	Footer   string // "standard" | "minimal"
	Focused  bool
}

func ComposerLabels(in ComposerLabelsInput, theme sdk.UITheme, width int) (string, string) {
	vis := FooterVisibility(width)
	if in.Focused {
		vis.ShowThinking = width >= FocusedThinkingMinWidth
	}
	proj := theme.Fg("accent", in.Project)
	branch := ""
	if vis.ShowBranch && in.Branch != "" {
		branch = theme.Fg("muted", " / "+in.Branch)
	}
	left := " " + proj + branch + " "
	if in.Footer == "minimal" {
		return left, ""
	}
	var parts []string
	if vis.ShowTokens && in.Tokens != "" {
		parts = append(parts, theme.Fg("muted", in.Tokens))
	}
	if vis.ShowModel && in.Model != "" {
		parts = append(parts, theme.Fg("muted", in.Model))
	}
	if vis.ShowThinking && in.Thinking != "" {
		parts = append(parts, theme.Fg("dim", in.Thinking))
	}
	if len(parts) == 0 {
		return left, ""
	}
	sep := theme.Fg("muted", " · ")
	return left, " " + strings.Join(parts, sep) + " "
}

// FrameRow wraps an interior line with │ left/right box borders.
func FrameRow(body string, width int, paint func(string) string) string {
	if width <= 0 {
		return ""
	}
	if width == 1 {
		return paint("│")
	}
	inner := max(0, width-2)
	text := body
	if tui.VisibleWidth(text) > inner {
		text = tui.TruncateToWidth(text, inner, "", false)
	}
	gap := max(0, inner-tui.VisibleWidth(text))
	return paint("│") + text + strings.Repeat(" ", gap) + paint("│")
}

type ComposerSnapshot struct {
	Project           string
	Branch            string
	Model             string
	Thinking          string
	ContextResources  string
	ContextTokens     string
	Footer            string
	Density           string
	Progress          string
	ShowPID           bool
	EffortBorderColor bool
	Focused           bool
	Working           bool
	WaveStartedAt     time.Time
	Theme             sdk.UITheme
}

// SlateComposer wraps PiG's stock sdk.Editor to draw Slate's bordered composer chrome,
// inscribed project/branch/model/thinking/context edges, embedded progress animation,
// and Ctrl+A / Ctrl+C / Esc+Esc prompt selection ergonomics.
type SlateComposer struct {
	*sdk.Editor
	mu              sync.Mutex
	snapshot        func() ComposerSnapshot
	copyFn          func(string)
	selectionActive bool
	lastEscAt       time.Time
	workingStatus   *sdk.EditorStatus
}

func NewSlateComposer(base *sdk.Editor, snapshot func() ComposerSnapshot, copyFn func(string)) *SlateComposer {
	return &SlateComposer{
		Editor:   base,
		snapshot: snapshot,
		copyFn:   copyFn,
	}
}

// EmbedWorkingStatus tells PiG's host to let Slate render working status in its top border.
func (c *SlateComposer) EmbedWorkingStatus() bool { return true }

// SetWorkingStatusIndicator receives host working/retry/compaction status updates.
func (c *SlateComposer) SetWorkingStatusIndicator(status *sdk.EditorStatus) {
	c.mu.Lock()
	c.workingStatus = status
	c.mu.Unlock()
}

func (c *SlateComposer) HandleInput(data string) error {
	if tui.IsKeyRelease(data) {
		return nil
	}
	c.mu.Lock()
	sel := c.selectionActive
	lastEsc := c.lastEscAt
	c.mu.Unlock()

	switch {
	case tui.MatchesKey(data, tui.Key.Ctrl("a")): // Ctrl+A: select all prompt text
		txt, err := c.Editor.GetText()
		if err == nil && txt != "" {
			c.mu.Lock()
			c.selectionActive = true
			c.mu.Unlock()
			return nil
		}
	case tui.MatchesKey(data, tui.Key.Ctrl("c")): // Ctrl+C: copy when prompt selected
		if sel {
			txt, err := c.Editor.GetExpandedText()
			if err != nil {
				txt, _ = c.Editor.GetText()
			}
			c.mu.Lock()
			c.selectionActive = false
			c.mu.Unlock()
			if c.copyFn != nil && txt != "" {
				c.copyFn(txt)
			}
			return nil
		}
	case tui.MatchesKey(data, tui.Key.Escape): // Esc: cancel selection or Esc+Esc clear prompt
		now := time.Now()
		if sel {
			c.mu.Lock()
			c.selectionActive = false
			c.lastEscAt = now
			c.mu.Unlock()
			return nil
		}
		if !lastEsc.IsZero() && now.Sub(lastEsc) <= 450*time.Millisecond {
			c.mu.Lock()
			c.lastEscAt = time.Time{}
			c.mu.Unlock()
			return c.Editor.SetText("")
		}
		c.mu.Lock()
		c.lastEscAt = now
		c.mu.Unlock()
	case tui.MatchesKey(data, tui.Key.Backspace): // Backspace while selected clears entire prompt
		if sel {
			c.mu.Lock()
			c.selectionActive = false
			c.mu.Unlock()
			return c.Editor.SetText("")
		}
	default:
		if sel {
			c.mu.Lock()
			c.selectionActive = false
			c.mu.Unlock()
		}
	}
	return c.Editor.HandleInput(data)
}

func (c *SlateComposer) HandleMouse(event sdk.EditorMouseEvent) error {
	return c.Editor.HandleMouse(event)
}

func (c *SlateComposer) Render(width int) ([]string, error) {
	if width <= 0 {
		return nil, nil
	}
	snap := c.snapshot()
	padX := ComposerPaddingX(snap.Density)
	innerW := max(1, width-2)
	raw, err := c.Editor.Render(innerW)
	if err != nil {
		return nil, err
	}

	paint := func(s string) string { return snap.Theme.Fg("border", s) }
	if snap.EffortBorderColor {
		paint = snap.Theme.GetThinkingBorderColor(snap.Thinking)
	}

	// Extract interior lines from base editor render (strip top/bottom stock rules).
	var body []string
	var autocomplete []string
	if len(raw) >= 2 {
		bottomIdx := len(raw) - 1
		for i := len(raw) - 1; i >= 1; i-- {
			plain := strings.TrimSpace(tui.StripTerminalSequences(raw[i]))
			if strings.HasPrefix(plain, "─") || strings.HasPrefix(plain, "└") || strings.HasPrefix(plain, "╰") {
				bottomIdx = i
				break
			}
		}
		body = raw[1:bottomIdx]
		if bottomIdx+1 < len(raw) {
			autocomplete = raw[bottomIdx+1:]
		}
	} else {
		body = raw
	}

	c.mu.Lock()
	sel := c.selectionActive
	ws := c.workingStatus
	c.mu.Unlock()

	// Top border with animated working indicator or status, context resources, optional PID.
	statusStr := ""
	if snap.Working && !snap.WaveStartedAt.IsZero() {
		tick := int(time.Since(snap.WaveStartedAt).Milliseconds() / WaveStepMs)
		statusStr = snap.Theme.Fg("accent", ProgressFrame(snap.Progress, tick, max(7, width/3)))
	} else if ws != nil && ws.Message != "" {
		statusStr = snap.Theme.Italic(snap.Theme.Fg("accent", ws.Message))
	}

	pidLabel := ""
	if snap.ShowPID {
		pidLabel = snap.Theme.Fg("dim", fmt.Sprintf("PID-%d", os.Getpid()))
	}
	resourcesStyled := ""
	if snap.ContextResources != "" {
		parts := strings.Split(snap.ContextResources, " · ")
		for i, p := range parts {
			parts[i] = snap.Theme.Fg("dim", p)
		}
		resourcesStyled = strings.Join(parts, snap.Theme.Fg("dim", " · "))
	}

	topBorder := ComposerStatusContextEdge(resourcesStyled, width, paint, 0, statusStr, pidLabel)

	leftLbl, rightLbl := ComposerLabels(ComposerLabelsInput{
		Project:  snap.Project,
		Branch:   snap.Branch,
		Model:    snap.Model,
		Thinking: snap.Thinking,
		Tokens:   snap.ContextTokens,
		Footer:   snap.Footer,
		Focused:  snap.Focused,
	}, snap.Theme, width)
	bottomBorder := InscribedBorder(leftLbl, rightLbl, width, paint, "└", "┘")

	out := make([]string, 0, max(ComposerShelfLines, len(body)+2)+len(autocomplete))
	out = append(out, topBorder)

	promptLead := padX >= 4
	for i, line := range body {
		rowBody := line
		if sel {
			rowBody = "\x1b[7m" + rowBody + "\x1b[27m"
		}
		if promptLead && i == 0 {
			prefix := " › "
			avail := max(0, width-2-tui.VisibleWidth(prefix))
			trimmed := strings.TrimPrefix(rowBody, " ")
			if tui.VisibleWidth(trimmed) > avail {
				trimmed = tui.TruncateToWidth(trimmed, avail, "", false)
			}
			gap := max(0, avail-tui.VisibleWidth(trimmed))
			out = append(out, paint("│")+prefix+trimmed+strings.Repeat(" ", gap)+paint("│"))
		} else {
			out = append(out, FrameRow(rowBody, width, paint))
		}
	}
	for len(out)+1 < ComposerShelfLines {
		out = append(out, FrameRow("", width, paint))
	}
	out = append(out, bottomBorder)
	out = append(out, autocomplete...)
	return out, nil
}

// --- Diagnostics & Modals (port of diagnostics.ts + theme-selector.ts + sidebar-inspector.ts) ---

type DiagnosticEntry struct {
	Feature string
	State   string // "active" | "fallback"
	Detail  string
}

type Diagnostics struct {
	mu      sync.Mutex
	entries map[string]DiagnosticEntry
}

func NewDiagnostics() *Diagnostics {
	return &Diagnostics{entries: make(map[string]DiagnosticEntry)}
}

func (d *Diagnostics) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.entries)
}

func (d *Diagnostics) Set(feature, state, detail string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entries[feature] = DiagnosticEntry{Feature: feature, State: state, Detail: detail}
}

func (d *Diagnostics) Report(piVersion string, surfaces []string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	keys := make([]string, 0, len(d.entries))
	for k := range d.entries {
		keys = append(keys, k)
	}
	// Deterministic sorted output
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	surfStr := "none"
	if len(surfaces) > 0 {
		surfStr = strings.Join(surfaces, ", ")
	}
	lines := []string{
		fmt.Sprintf("Slate %s · Pi %s (PiG Go port)", SlateVersion, piVersion),
		"Selected surfaces: " + surfStr,
		"",
		"Optional presentation features (not MCP/server health):",
	}
	if len(keys) == 0 {
		lines = append(lines, "No optional integrations selected or probed.")
	} else {
		for _, k := range keys {
			e := d.entries[k]
			lines = append(lines, fmt.Sprintf("%s: %s — %s", e.Feature, e.State, e.Detail))
		}
	}
	lines = append(lines,
		"",
		"Fallbacks preserve native behavior; no preferences are changed. /reload retries failed adapters.",
		"MCP is configuration-only in Slate. Use /mcp for validation and live connection status.",
	)
	return strings.Join(lines, "\n")
}

// --- Read-only Modal Inspector (port of sidebar-inspector.ts) ---

type TextInspectorComponent struct {
	title  string
	lines  []string
	offset int
	theme  func() sdk.UITheme
}

func NewTextInspector(title, body string, theme func() sdk.UITheme) *TextInspectorComponent {
	return &TextInspectorComponent{
		title: title,
		lines: strings.Split(body, "\n"),
		theme: theme,
	}
}

func (t *TextInspectorComponent) Render(width int) []string {
	if width <= 4 {
		return nil
	}
	th := t.theme()
	paint := func(s string) string { return th.Fg("border", s) }
	inner := width - 4
	out := []string{
		InscribedBorder(" "+th.Bold(th.Fg("accent", t.title))+" ", " "+th.Fg("dim", "Esc close · ↑↓ scroll")+" ", width, paint, "┌", "┐"),
	}
	maxVisible := 22
	if t.offset > max(0, len(t.lines)-maxVisible) {
		t.offset = max(0, len(t.lines)-maxVisible)
	}
	end := min(len(t.lines), t.offset+maxVisible)
	for _, ln := range t.lines[t.offset:end] {
		row := " " + tui.TruncateToWidth(ln, inner, "…", false)
		out = append(out, FrameRow(row, width, paint))
	}
	out = append(out, InscribedBorder("", "", width, paint, "└", "┘"))
	return out
}

func (t *TextInspectorComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if tui.IsKeyRelease(data) {
		return sdk.RemoteComponentResult{}, nil
	}
	switch {
	case tui.MatchesKey(data, tui.Key.Escape), tui.MatchesKey(data, tui.Key.Ctrl("c")), tui.MatchesKey(data, tui.Key.Enter), data == "q", data == "Q":
		return sdk.RemoteComponentResult{Done: true}, nil
	case tui.MatchesKey(data, tui.Key.Up), data == "k":
		if t.offset > 0 {
			t.offset--
		}
	case tui.MatchesKey(data, tui.Key.Down), data == "j":
		if t.offset+1 < len(t.lines) {
			t.offset++
		}
	case tui.MatchesKey(data, tui.Key.PageUp):
		t.offset = max(0, t.offset-10)
	case tui.MatchesKey(data, tui.Key.PageDown):
		t.offset = min(max(0, len(t.lines)-1), t.offset+10)
	}
	return sdk.RemoteComponentResult{}, nil
}

// --- Interactive 2-Column Theme Picker with Live Preview (port of theme-selector.ts) ---

type ThemePickerComponent struct {
	choices  []ThemeChoice
	selected int
	variants []int
	right    bool
	errMsg   string
	theme    func() sdk.UITheme
	preview  func(name string) string
}

func NewThemePicker(initial string, theme func() sdk.UITheme, preview func(name string) string) *ThemePickerComponent {
	choices := SlateThemeChoices(initial)
	variants := make([]int, len(choices))
	selected := 0
	for i, c := range choices {
		for j, v := range c.Variants {
			if v.Name == initial {
				selected = i
				variants[i] = j
			}
		}
	}
	return &ThemePickerComponent{
		choices:  choices,
		selected: selected,
		variants: variants,
		theme:    theme,
		preview:  preview,
	}
}

func (p *ThemePickerComponent) currentVariant() *ThemeVariant {
	if p.selected < 0 || p.selected >= len(p.choices) {
		return nil
	}
	vs := p.choices[p.selected].Variants
	idx := p.variants[p.selected]
	if idx < 0 || idx >= len(vs) {
		return nil
	}
	return &vs[idx]
}

func (p *ThemePickerComponent) Render(width int) []string {
	if width < 20 {
		return nil
	}
	th := p.theme()
	paint := func(s string) string { return th.Fg("border", s) }
	cur := p.choices[p.selected]
	title := cur.Label
	if cur.Family != "" {
		title = cur.Family + " " + cur.Label
	}
	hint := "↑↓ Theme · →/Enter Palettes · Esc Close"
	if p.right {
		hint = "↑↓ Palette · Enter Save · ←/Esc Back"
	}
	out := []string{
		InscribedBorder(" "+th.Bold(th.Fg("accent", "Theme · "+title))+" ", "", width, paint, "┌", "┐"),
	}
	inner := width - 2
	leftW := max(16, inner*42/100)
	rightW := max(10, inner-leftW-1)
	maxRows := max(len(p.choices), len(cur.Variants))
	if maxRows > 18 {
		maxRows = 18
	}
	vStart := 0
	if p.variants[p.selected] >= maxRows {
		vStart = p.variants[p.selected] - maxRows + 1
	}

	for r := 0; r < maxRows; r++ {
		leftCell := ""
		if r < len(p.choices) {
			c := p.choices[r]
			marker := "  "
			if r == p.selected {
				marker = "› "
			}
			lbl := marker + c.Label
			if r == p.selected {
				if !p.right {
					lbl = th.Bold(th.Fg("accent", lbl))
				} else {
					lbl = th.Fg("text", lbl)
				}
			} else {
				lbl = th.Fg("muted", lbl)
			}
			leftCell = tui.TruncateToWidth(lbl, leftW, "…", true)
		} else {
			leftCell = strings.Repeat(" ", leftW)
		}

		rightCell := ""
		vi := vStart + r
		if vi < len(cur.Variants) {
			v := cur.Variants[vi]
			swatch := th.Fg("muted", "▒▒▒▒")
			if v.Color != "" {
				swatch = AnsiColor(v.Color, false) + "████" + ansiReset
			}
			marker := "  "
			if vi == p.variants[p.selected] {
				marker = "› "
			}
			lbl := v.Label
			if vi == p.variants[p.selected] && p.right {
				lbl = th.Bold(th.Fg("accent", lbl))
			} else if vi == p.variants[p.selected] {
				lbl = th.Fg("text", lbl)
			} else {
				lbl = th.Fg("muted", lbl)
			}
			cell := marker + swatch + " " + lbl
			if v.Color != "" && rightW >= 26 {
				cell += " " + th.Fg("dim", v.Color)
			}
			rightCell = tui.TruncateToWidth(cell, rightW, "…", true)
		} else {
			rightCell = strings.Repeat(" ", rightW)
		}
		out = append(out, paint("│")+leftCell+paint("│")+rightCell+paint("│"))
	}
	if p.errMsg != "" {
		out = append(out, FrameRow(" "+th.Fg("error", p.errMsg), width, paint))
	}
	out = append(out, InscribedBorder(" "+th.Fg("dim", hint)+" ", "", width, paint, "└", "┘"))
	return out
}

func (p *ThemePickerComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if tui.IsKeyRelease(data) {
		return sdk.RemoteComponentResult{}, nil
	}
	switch {
	case tui.MatchesKey(data, tui.Key.Escape), tui.MatchesKey(data, tui.Key.Ctrl("c")):
		if p.right {
			p.right = false
			return sdk.RemoteComponentResult{}, nil
		}
		return sdk.RemoteComponentResult{Done: true, Value: ""}, nil
	case tui.MatchesKey(data, tui.Key.Left), data == "h":
		p.right = false
	case tui.MatchesKey(data, tui.Key.Right), data == "l", tui.MatchesKey(data, tui.Key.Tab):
		if len(p.choices[p.selected].Variants) > 1 {
			p.right = !p.right || tui.MatchesKey(data, tui.Key.Right) || data == "l"
		}
	case tui.MatchesKey(data, tui.Key.Up), data == "k":
		if !p.right {
			p.selected = (p.selected - 1 + len(p.choices)) % len(p.choices)
		} else {
			vs := p.choices[p.selected].Variants
			if len(vs) > 1 {
				p.variants[p.selected] = (p.variants[p.selected] - 1 + len(vs)) % len(vs)
			}
		}
		if v := p.currentVariant(); v != nil && p.preview != nil {
			p.errMsg = p.preview(v.Name)
		}
	case tui.MatchesKey(data, tui.Key.Down), data == "j":
		if !p.right {
			p.selected = (p.selected + 1) % len(p.choices)
		} else {
			vs := p.choices[p.selected].Variants
			if len(vs) > 1 {
				p.variants[p.selected] = (p.variants[p.selected] + 1) % len(vs)
			}
		}
		if v := p.currentVariant(); v != nil && p.preview != nil {
			p.errMsg = p.preview(v.Name)
		}
	case tui.MatchesKey(data, tui.Key.Enter):
		if !p.right && len(p.choices[p.selected].Variants) > 1 {
			p.right = true
			return sdk.RemoteComponentResult{}, nil
		}
		if v := p.currentVariant(); v != nil && p.errMsg == "" {
			return sdk.RemoteComponentResult{Done: true, Value: v.Name}, nil
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

// --- Prompt Template Picker Overlay (port of prompts.ts) ---

type PromptItem struct {
	Name        string
	Description string
	Content     string
}

type PromptPickerComponent struct {
	items    []PromptItem
	filtered []PromptItem
	query    string
	selected int
	theme    func() sdk.UITheme
}

func NewPromptPicker(items []PromptItem, theme func() sdk.UITheme) *PromptPickerComponent {
	p := &PromptPickerComponent{items: items, theme: theme}
	p.applyFilter()
	return p
}

func (p *PromptPickerComponent) applyFilter() {
	q := strings.ToLower(strings.TrimSpace(p.query))
	p.filtered = p.filtered[:0]
	for _, it := range p.items {
		if q == "" || strings.Contains(strings.ToLower(it.Name), q) || strings.Contains(strings.ToLower(it.Description), q) {
			p.filtered = append(p.filtered, it)
		}
	}
	if p.selected >= len(p.filtered) {
		p.selected = max(0, len(p.filtered)-1)
	}
}

func (p *PromptPickerComponent) Render(width int) []string {
	if width < 16 {
		return nil
	}
	th := p.theme()
	paint := func(s string) string { return th.Fg("border", s) }
	out := []string{
		InscribedBorder(" "+th.Bold(th.Fg("accent", "Prompts"))+" ", " "+th.Fg("dim", fmt.Sprintf("%d/%d", len(p.filtered), len(p.items)))+" ", width, paint, "┌", "┐"),
		FrameRow(" "+th.Fg("muted", "Filter: ")+p.query+th.Fg("accent", "▏"), width, paint),
	}
	maxVisible := 12
	if len(p.filtered) == 0 {
		out = append(out, FrameRow(" "+th.Fg("dim", "No matching prompt templates"), width, paint))
	} else {
		start := 0
		if p.selected >= maxVisible {
			start = p.selected - maxVisible + 1
		}
		end := min(len(p.filtered), start+maxVisible)
		for i := start; i < end; i++ {
			it := p.filtered[i]
			prefix := "  "
			name := it.Name
			if i == p.selected {
				prefix = "› "
				name = th.Bold(th.Fg("accent", it.Name))
			} else {
				name = th.Fg("text", it.Name)
			}
			desc := ""
			if it.Description != "" {
				desc = "  " + th.Fg("dim", it.Description)
			}
			out = append(out, FrameRow(" "+prefix+name+desc, width, paint))
		}
	}
	out = append(out, InscribedBorder(" "+th.Fg("dim", "↑↓ Select · Enter Insert · Esc Close")+" ", "", width, paint, "└", "┘"))
	return out
}

func (p *PromptPickerComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if tui.IsKeyRelease(data) {
		return sdk.RemoteComponentResult{}, nil
	}
	switch {
	case tui.MatchesKey(data, tui.Key.Escape), tui.MatchesKey(data, tui.Key.Ctrl("c")):
		return sdk.RemoteComponentResult{Done: true, Value: ""}, nil
	case tui.MatchesKey(data, tui.Key.Up):
		if len(p.filtered) > 0 {
			p.selected = (p.selected - 1 + len(p.filtered)) % len(p.filtered)
		}
	case tui.MatchesKey(data, tui.Key.Down):
		if len(p.filtered) > 0 {
			p.selected = (p.selected + 1) % len(p.filtered)
		}
	case tui.MatchesKey(data, tui.Key.Enter):
		if p.selected >= 0 && p.selected < len(p.filtered) {
			return sdk.RemoteComponentResult{Done: true, Value: p.filtered[p.selected].Content}, nil
		}
		return sdk.RemoteComponentResult{Done: true, Value: ""}, nil
	case tui.MatchesKey(data, tui.Key.Backspace):
		rs := []rune(p.query)
		if len(rs) > 0 {
			p.query = string(rs[:len(rs)-1])
			p.applyFilter()
		}
	default:
		if ch, ok := tui.DecodePrintableKey(data); ok {
			p.query += ch
			p.applyFilter()
		} else if len(data) == 1 && data[0] >= 0x20 && data[0] < 0x7f {
			p.query += data
			p.applyFilter()
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

// --- Sidebar Telemetry & Dashboard Overlay (port of sidebar-data.ts + perf-stats.ts + sidebar.ts) ---

type SidebarSnapshot struct {
	SessionID     string
	SessionName   string
	CWD           string
	Model         string
	Thinking      string
	Tokens        *float64
	Percent       *float64
	ContextWindow *float64
	Estimated     bool
	Turns         int
	Messages      int
	InputTokens   float64
	OutputTokens  float64
	CacheRead     float64
	CacheWrite    float64
	Cost          float64
	HasUsage      bool
	LastTurnMs    *int64
	StartedAt     time.Time
	Skills        []string
	Prompts       []string
	MCPServers    []string
}

func FormatSidebarDashboard(s SidebarSnapshot) string {
	idShort := s.SessionID
	if len(idShort) > 8 {
		idShort = idShort[:8]
	}
	if idShort == "" {
		idShort = "—"
	}
	wallMs := time.Since(s.StartedAt).Milliseconds()
	lines := []string{
		fmt.Sprintf("Session %s · PID %d", idShort, os.Getpid()),
		fmt.Sprintf("Title: %s", nonEmptyOr(s.SessionName, "—")),
		fmt.Sprintf("Model: %s · %s", nonEmptyOr(s.Model, "no model"), nonEmptyOr(s.Thinking, "—")),
		fmt.Sprintf("Context: %s / %s (%s)", FormatCompactTokenCount(s.Tokens), FormatCompactTokenCount(s.ContextWindow), FormatPercent(s.Percent)),
		fmt.Sprintf("Wall time: %s · Last turn: %s", SidebarDuration(&wallMs), SidebarDuration(s.LastTurnMs)),
		fmt.Sprintf("Turns: %d · Messages: %d", s.Turns, s.Messages),
	}
	if s.HasUsage {
		in := s.InputTokens + s.CacheRead + s.CacheWrite
		out := s.OutputTokens
		tot := in + out
		hit := "—"
		if in > 0 {
			hit = fmt.Sprintf("%.1f%%", (s.CacheRead/in)*100)
		}
		lines = append(lines,
			"",
			"Active-branch usage:",
			fmt.Sprintf("  Input: %s · Output: %s · Total: %s", FormatCompactTokenCount(&in), FormatCompactTokenCount(&out), FormatCompactTokenCount(&tot)),
			fmt.Sprintf("  Cache read: %s · Cache write: %s · Hit: %s", FormatCompactTokenCount(&s.CacheRead), FormatCompactTokenCount(&s.CacheWrite), hit),
			fmt.Sprintf("  Cost: %s", SidebarCost(&s.Cost)),
		)
	}
	lines = append(lines,
		"",
		fmt.Sprintf("MCP Servers (%d): %s", len(s.MCPServers), listOrNone(s.MCPServers)),
		fmt.Sprintf("Skills (%d): %s", len(s.Skills), listOrNone(s.Skills)),
		fmt.Sprintf("Prompts (%d): %s", len(s.Prompts), listOrNone(s.Prompts)),
		"",
		"Workspace: "+CompactPath(s.CWD, os.Getenv("HOME")),
	)
	return strings.Join(lines, "\n")
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	if len(items) > 8 {
		return strings.Join(items[:8], ", ") + fmt.Sprintf(" (+%d more)", len(items)-8)
	}
	return strings.Join(items, ", ")
}

// ComputeBranchStats summarizes turns, messages, and token usage across branch entries.
func ComputeBranchStats(entries []sdk.BranchEntry) (turns, messages int, inTok, outTok, cacheRead, cacheWrite, cost float64, hasUsage bool) {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.ID != "" {
			if _, ok := seen[entry.ID]; ok {
				continue
			}
			seen[entry.ID] = struct{}{}
		}
		if entry.Type != "message" {
			continue
		}
		if entry.Role == "user" {
			turns++
			messages++
		} else if entry.Role == "assistant" {
			messages++
		}
		if entry.Usage != nil {
			hasUsage = true
			if entry.Usage.Input > 0 {
				inTok += float64(entry.Usage.Input)
			}
			if entry.Usage.Output > 0 {
				outTok += float64(entry.Usage.Output)
			}
			if entry.Usage.CacheRead > 0 {
				cacheRead += float64(entry.Usage.CacheRead)
			}
			if entry.Usage.CacheWrite > 0 {
				cacheWrite += float64(entry.Usage.CacheWrite)
			}
		}
	}
	return
}

// ReadPromptFile parses optional YAML frontmatter description and returns body text.
func ReadPromptFile(path string) (string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	text := string(data)
	desc := ""
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---\n"); end >= 0 {
			fm := text[4 : 4+end]
			for _, ln := range strings.Split(fm, "\n") {
				if strings.HasPrefix(strings.TrimSpace(ln), "description:") {
					desc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ln), "description:")), `"'`)
				}
			}
			text = strings.TrimLeft(text[4+end+5:], "\n")
		}
	}
	if desc == "" {
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		desc = base
	}
	return desc, strings.TrimSpace(text), nil
}
