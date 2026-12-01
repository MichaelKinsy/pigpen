package frontend

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// palette holds resolved truecolor hex tokens for Hermes TUI rendering.
type palette struct {
	dark          bool
	background    string // full-viewport canvas background (#16141A dark / #FAF6EE light)
	codeBg        string // tinted fenced code block surface (#1F1C26 dark / #EFE9DC light)
	primary       string // double-border FloatBox / accent gold (#FFD700)
	border        string // muted border / rule (#CD7F32)
	label         string // command names / labels (#DAA520)
	text          string // primary text (#FFF8DC)
	muted         string // descriptions / secondary text (#9E9E9E)
	dim           string // dim hints (#8A7A4A)
	accent        string // prompt glyph / active highlight (#FFBF00)
	shell         string // shell mode `$` (#4DABF7)
	ok            string // success (#4CAF50)
	warn          string // warning (#FFA726)
	err           string // error (#EF5350)
	selectedBg    string // active completion/selector row chip (#333355)
	surfaceBg     string // subtle user message tint (#1E1E2E)
	syntaxKeyword string // syntax keyword tint
	syntaxString  string // syntax string literal tint
	syntaxNumber  string // syntax numeric literal tint
	syntaxComment string // syntax comment tint
}

func defaultPalette() palette {
	return palette{
		dark:          true,
		background:    "#16141A",
		codeBg:        "#1F1C26",
		primary:       "#FFD700",
		border:        "#CD7F32",
		label:         "#DAA520",
		text:          "#FFF8DC",
		muted:         "#A8A8B3",
		dim:           "#8A7A4A",
		accent:        "#FFBF00",
		shell:         "#4DABF7",
		ok:            "#4CAF50",
		warn:          "#FFA726",
		err:           "#EF5350",
		selectedBg:    "#333355",
		surfaceBg:     "#232336",
		syntaxKeyword: "#7DD3FC",
		syntaxString:  "#A7F3D0",
		syntaxNumber:  "#FDE047",
		syntaxComment: "#7B788A",
	}
}

func paletteFromTheme(t *fe.Theme) palette {
	p := defaultPalette()
	if t == nil {
		return p
	}
	p.dark = t.Dark
	if !t.Dark {
		p.background = "#FAF6EE"
		p.codeBg = "#EFE9DC"
		p.primary = "#C8961E"
		p.border = "#B8860B"
		p.label = "#A97E10"
		p.text = "#3B2F14"
		p.muted = "#6F6F6F"
		p.dim = "#9A8A5A"
		p.accent = "#D89B04"
		p.shell = "#1E6FC0"
		p.ok = "#2E7D32"
		p.warn = "#D97706"
		p.err = "#C62828"
		p.selectedBg = "#E0D1BF"
		p.surfaceBg = "#F5F0E6"
		p.syntaxKeyword = "#1D4ED8"
		p.syntaxString = "#15803D"
		p.syntaxNumber = "#B45309"
		p.syntaxComment = "#7A7468"
	}
	pick := func(dst *string, keys ...string) {
		for _, k := range keys {
			if v, ok := t.Colors[k]; ok && isHexColor(v) {
				*dst = v
				return
			}
		}
	}
	pick(&p.background, "pageBg", "background")
	pick(&p.codeBg, "cardBg", "toolPendingBg", "userMessageBg")
	pick(&p.primary, "borderAccent", "accent")
	pick(&p.accent, "accent", "borderAccent")
	pick(&p.border, "border", "borderMuted")
	pick(&p.label, "customMessageLabel", "mdHeading", "accent")
	pick(&p.text, "text", "userMessageText")
	pick(&p.muted, "muted", "toolOutput")
	pick(&p.dim, "dim", "borderMuted", "muted")
	pick(&p.ok, "success")
	pick(&p.warn, "warning")
	pick(&p.err, "error")
	pick(&p.selectedBg, "selectedBg")
	pick(&p.surfaceBg, "userMessageBg", "cardBg")
	pick(&p.syntaxKeyword, "syntaxKeyword", "mdLink")
	pick(&p.syntaxString, "syntaxString", "success")
	pick(&p.syntaxNumber, "syntaxNumber", "warning")
	pick(&p.syntaxComment, "syntaxComment", "dim", "muted")
	return p
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseHex(hex string) (uint8, uint8, uint8, bool) {
	if !isHexColor(hex) {
		return 0, 0, 0, false
	}
	r, err1 := strconv.ParseUint(hex[1:3], 16, 8)
	g, err2 := strconv.ParseUint(hex[3:5], 16, 8)
	b, err3 := strconv.ParseUint(hex[5:7], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return uint8(r), uint8(g), uint8(b), true
}

func fg(hex, s string) string {
	r, g, b, ok := parseHex(hex)
	if !ok {
		return s
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", r, g, b, s)
}

func fgBold(hex, s string) string {
	r, g, b, ok := parseHex(hex)
	if !ok {
		return "\x1b[1m" + s + "\x1b[22m"
	}
	return fmt.Sprintf("\x1b[1;38;2;%d;%d;%dm%s\x1b[22;39m", r, g, b, s)
}

func bgSeq(hex string) string {
	r, g, b, ok := parseHex(hex)
	if !ok {
		return ""
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

func fgSeq(hex string) string {
	r, g, b, ok := parseHex(hex)
	if !ok {
		return ""
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

const resetAll = "\x1b[0m"

// stripANSI removes CSI, OSC, and APC escape sequences from s.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) {
			next := s[i+1]
			switch next {
			case '[': // CSI
				i += 2
				for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
				continue
			case ']', '_', 'P': // OSC / APC / DCS
				i += 2
				for i < len(s) {
					if s[i] == '\x07' {
						i++
						break
					}
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// visibleWidth returns the approximate terminal cell width of s ignoring ANSI escapes.
func visibleWidth(s string) int {
	plain := stripANSI(s)
	w := 0
	for _, r := range plain {
		w += runeWidth(r)
	}
	return w
}

func runeWidth(r rune) int {
	if r < 32 || r == 0x7f {
		return 0
	}
	// Combining marks
	if (r >= 0x0300 && r <= 0x036f) || (r >= 0xfe00 && r <= 0xfe0f) || r == 0x200d {
		return 0
	}
	// Wide CJK / fullwidth / emoji blocks
	if (r >= 0x1100 && r <= 0x115f) ||
		(r >= 0x2e80 && r <= 0x303e) ||
		(r >= 0x3041 && r <= 0x33ff) ||
		(r >= 0x3400 && r <= 0x4dbf) ||
		(r >= 0x4e00 && r <= 0xa4cf) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff01 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) {
		return 2
	}
	return 1
}

// truncatePlain clips plain text (no ANSI) to maxW cells with optional ellipsis.
func truncatePlain(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if visibleWidth(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := runeWidth(r)
		if w+rw > maxW-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

// truncateANSI clips an ANSI-styled string to maxW visible cells and resets SGR.
func truncateANSI(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	var b strings.Builder
	w := 0
	truncated := false
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) {
			next := s[i+1]
			if next == '[' {
				start := i
				i += 2
				for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
				b.WriteString(s[start:i])
				continue
			}
			if next == ']' || next == '_' || next == 'P' {
				start := i
				i += 2
				for i < len(s) {
					if s[i] == '\x07' {
						i++
						break
					}
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				b.WriteString(s[start:i])
				continue
			}
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		rw := runeWidth(r)
		if w+rw > maxW {
			truncated = true
			break
		}
		b.WriteString(s[i : i+sz])
		w += rw
		i += sz
	}
	if truncated {
		b.WriteString(resetAll)
	}
	return b.String()
}

// padRight pads s (which may contain ANSI escapes) with spaces to exactly targetW cells.
func padRight(s string, targetW int) string {
	w := visibleWidth(s)
	if w > targetW {
		s = truncateANSI(s, targetW)
		w = visibleWidth(s)
	}
	if w < targetW {
		return s + strings.Repeat(" ", targetW-w)
	}
	return s
}

// paintRowOnBg paints line across the full cols width on the given background hex,
// ensuring internal ANSI resets restore bg instead of bleeding the terminal default.
func paintRowOnBg(line, bg string, cols int) string {
	if cols <= 0 {
		return ""
	}
	clipped := truncateANSI(line, cols)
	w := visibleWidth(clipped)
	bgS := bgSeq(bg)
	if bgS == "" {
		if w < cols {
			return clipped + strings.Repeat(" ", cols-w)
		}
		return clipped
	}
	if clipped == "" {
		return bgS + strings.Repeat(" ", cols) + resetAll
	}
	body := strings.ReplaceAll(clipped, resetAll, resetAll+bgS)
	var b strings.Builder
	b.Grow(len(bgS) + len(body) + (cols - w) + 2*len(resetAll) + len(bgS))
	b.WriteString(bgS)
	b.WriteString(body)
	if w < cols {
		b.WriteString(resetAll)
		b.WriteString(bgS)
		b.WriteString(strings.Repeat(" ", cols-w))
	}
	b.WriteString(resetAll)
	return b.String()
}

// renderFloatBox wraps inner lines in Hermes's signature double-bordered FloatBox:
//
//	╔════════════════════╗
//	║  <content line>    ║
//	╚════════════════════╝
//
// Matches ui-tui/src/components/appChrome.tsx FloatBox (borderStyle="double", paddingX=1).
func renderFloatBox(inner []string, totalWidth int, borderHex string) []string {
	if totalWidth < 8 {
		return inner
	}
	// Outer margin: 1 leading space so it sits flush with the `❯ ` prompt, like real hermes --tui.
	boxW := totalWidth - 2
	if boxW < 6 {
		boxW = totalWidth
	}
	innerW := boxW - 4 // "║ " + innerW + " ║"
	if innerW < 1 {
		innerW = 1
	}

	top := " " + fg(borderHex, "╔"+strings.Repeat("═", boxW-2)+"╗")
	bot := " " + fg(borderHex, "╚"+strings.Repeat("═", boxW-2)+"╝")
	side := fg(borderHex, "║")

	out := make([]string, 0, len(inner)+2)
	out = append(out, top)
	for _, line := range inner {
		padded := padRight(line, innerW)
		out = append(out, " "+side+" "+padded+" "+side)
	}
	out = append(out, bot)
	return out
}

// renderRoundedBox wraps inner lines in Hermes's rounded panel border (╭───╮ / │ ... │ / ╰───╯).
func renderRoundedBox(title string, inner []string, totalWidth int, borderHex, titleHex string) []string {
	if totalWidth < 8 {
		return inner
	}
	boxW := totalWidth - 2
	if boxW < 6 {
		boxW = totalWidth
	}
	innerW := boxW - 4
	if innerW < 1 {
		innerW = 1
	}

	var top string
	if title != "" {
		tClip := truncatePlain(" "+title+" ", boxW-6)
		tw := visibleWidth(tClip)
		rem := boxW - 2 - 2 - tw
		if rem < 0 {
			rem = 0
		}
		top = " " + fg(borderHex, "╭──") + fgBold(titleHex, tClip) + fg(borderHex, strings.Repeat("─", rem)+"╮")
	} else {
		top = " " + fg(borderHex, "╭"+strings.Repeat("─", boxW-2)+"╮")
	}
	bot := " " + fg(borderHex, "╰"+strings.Repeat("─", boxW-2)+"╯")
	side := fg(borderHex, "│")

	out := make([]string, 0, len(inner)+2)
	out = append(out, top)
	for _, line := range inner {
		padded := padRight(line, innerW)
		out = append(out, " "+side+" "+padded+" "+side)
	}
	out = append(out, bot)
	return out
}
