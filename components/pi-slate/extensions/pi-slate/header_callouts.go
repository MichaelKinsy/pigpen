package pislate

import (
	"path/filepath"
	"regexp"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// PaintLogo renders the monochrome white Pi header logo mark.
func PaintLogo(text string, truecolor bool) string {
	if text == "" {
		return text
	}
	if truecolor {
		return "\x1b[38;2;255;255;255m" + text + "\x1b[39m"
	}
	return "\x1b[97m" + text + "\x1b[39m"
}

var piMarkColors = [4][4]string{
	{"coral", "coral", "coral", ""},
	{"blue", "", "coral", ""},
	{"blue", "blue", "", "yellow"},
	{"blue", "", "", "yellow"},
}

var markRGB = map[string][3]int{
	"coral":  {228, 138, 122},
	"blue":   {79, 142, 179},
	"yellow": {234, 182, 93},
}

func rgbFG(c [3]int) string { return "\x1b[38;2;" + itoa3(c) + "m" }
func rgbBG(c [3]int) string { return "\x1b[48;2;" + itoa3(c) + "m" }

func itoa3(c [3]int) string {
	return strings.Join([]string{itoa(c[0]), itoa(c[1]), itoa(c[2])}, ";")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func PiLogoLines(truecolor bool) (string, string) {
	var rows [2]string
	for row := 0; row < 4; row += 2 {
		var b strings.Builder
		for col := 0; col < 4; col++ {
			top := piMarkColors[row][col]
			bot := piMarkColors[row+1][col]
			switch {
			case top == "" && bot == "":
				b.WriteByte(' ')
			case top != "" && bot != "":
				if top == bot {
					b.WriteString(rgbFG(markRGB[top]) + "█\x1b[0m")
				} else {
					b.WriteString(rgbFG(markRGB[top]) + rgbBG(markRGB[bot]) + "▀\x1b[0m")
				}
			case top != "":
				b.WriteString(rgbFG(markRGB[top]) + "▀\x1b[0m")
			default:
				b.WriteString(rgbFG(markRGB[bot]) + "▄\x1b[0m")
			}
		}
		rows[row/2] = b.String()
	}
	return rows[0], rows[1]
}

func PiMinimalLogoLines(truecolor bool) (string, string) {
	var rows [2]string
	for row := 0; row < 4; row += 2 {
		var b strings.Builder
		for col := 0; col < 4; col++ {
			top := piMarkColors[row][col] != ""
			bot := piMarkColors[row+1][col] != ""
			switch {
			case top && bot:
				b.WriteString(PaintLogo("█", truecolor))
			case top:
				b.WriteString(PaintLogo("▀", truecolor))
			case bot:
				b.WriteString(PaintLogo("▄", truecolor))
			default:
				b.WriteByte(' ')
			}
		}
		rows[row/2] = b.String()
	}
	return rows[0], rows[1]
}

func PiWordmark() string {
	return rgbFG(markRGB["coral"]) + "P\x1b[0m" + rgbFG(markRGB["yellow"]) + "i\x1b[0m"
}

func padHeaderLine(text string, width int) string {
	gap := max(0, width-tui.VisibleWidth(text))
	return text + strings.Repeat(" ", gap)
}

// RenderSlateHeader renders the 3-row compact Pi Slate workspace header matching header.ts.
func RenderSlateHeader(width int, cwd, version, model, thinking, logoStyle string, theme sdk.UITheme) []string {
	if width <= 0 {
		return nil
	}
	if version == "" {
		version = "0"
	}
	rawPath := SidebarText(cwd, 0)
	displayPath := rawPath
	if strings.HasPrefix(rawPath, "/") {
		if base := filepath.Base(rawPath); base != "" && base != "/" {
			displayPath = "~/" + base
		}
	}
	var modelParts []string
	if m := SidebarText(model, 0); m != "" {
		modelParts = append(modelParts, m)
	}
	if th := SidebarText(thinking, 0); th != "" {
		modelParts = append(modelParts, th)
	}
	modelLine := strings.Join(modelParts, " · ")

	truecolor := theme.GetColorMode() != "256color"
	if width >= 12 {
		var top, bot string
		if logoStyle == "original" {
			top, bot = PiLogoLines(truecolor)
		} else {
			top, bot = PiMinimalLogoLines(truecolor)
		}
		const cells = 4
		avail := max(0, width-cells-1)
		row1 := padHeaderLine(top+" "+tui.TruncateToWidth(theme.Fg("text", "Pi Agent v"+version), avail, "…", false), width)
		row2Text := ""
		if modelLine != "" {
			row2Text = theme.Fg("muted", modelLine)
		}
		row2 := padHeaderLine(bot+" "+tui.TruncateToWidth(row2Text, avail, "…", false), width)
		row3 := padHeaderLine(strings.Repeat(" ", cells+1)+tui.TruncateToWidth(theme.Fg("dim", displayPath), avail, "…", false), width)
		return []string{row1, row2, row3}
	}

	rows := []string{
		padHeaderLine(tui.TruncateToWidth(PiWordmark()+" "+theme.Fg("text", "Agent v"+version), width, "…", false), width),
	}
	if modelLine != "" {
		rows = append(rows, padHeaderLine(tui.TruncateToWidth(theme.Fg("muted", modelLine), width, "…", false), width))
	}
	if displayPath != "" {
		rows = append(rows, padHeaderLine(tui.TruncateToWidth(theme.Fg("dim", displayPath), width, "…", false), width))
	}
	return rows
}

// --- GitHub Callouts Markdown Transformer (port of callouts.ts) ---

var (
	reFence        = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	reFenceClose   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[ \t]*$")
	reQuotePrefix  = regexp.MustCompile("^ {0,3}>[ \t]?")
	reCalloutStart = regexp.MustCompile("(?i)^ {0,3}>[ \t]?\\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\\][ \t]*$")
	reStripQuotes  = regexp.MustCompile("^(?: {0,3}>[ \t]?)+")
)

var calloutLabels = map[string]string{
	"note":      "Note",
	"tip":       "Tip",
	"important": "Important",
	"warning":   "Warning",
	"caution":   "Caution",
}

var calloutTokens = map[string]string{
	"note":      "accent",
	"tip":       "success",
	"important": "mdLink",
	"warning":   "warning",
	"caution":   "error",
}

// DecorateCallouts replaces GitHub alert blockquotes (> [!NOTE], > [!TIP], > [!IMPORTANT],
// > [!WARNING], > [!CAUTION]) with colored rails matching callouts.ts.
func DecorateCallouts(markdown string, theme sdk.UITheme, availableWidth int) string {
	lines := strings.Split(markdown, "\n")
	out := make([]string, 0, len(lines))
	bodyWidth := max(1, availableWidth-2)

	var fenceChar byte
	var fenceLen int

	for i := 0; i < len(lines); {
		line := lines[i]
		content := reStripQuotes.ReplaceAllString(line, "")
		if fenceLen > 0 {
			if m := reFenceClose.FindStringSubmatch(content); m != nil && m[1][0] == fenceChar && len(m[1]) >= fenceLen {
				fenceLen = 0
			}
			out = append(out, line)
			i++
			continue
		}
		if m := reFence.FindStringSubmatch(content); m != nil {
			fenceChar = m[1][0]
			fenceLen = len(m[1])
			out = append(out, line)
			i++
			continue
		}
		cm := reCalloutStart.FindStringSubmatch(line)
		if cm == nil {
			out = append(out, line)
			i++
			continue
		}

		kind := strings.ToLower(cm[1])
		token := calloutTokens[kind]
		label := calloutLabels[kind]
		paint := func(s string) string { return theme.Fg(token, s) }

		end := i + 1
		var quoted []string
		for end < len(lines) && reQuotePrefix.MatchString(lines[end]) && !reCalloutStart.MatchString(lines[end]) {
			quoted = append(quoted, lines[end])
			end++
		}

		rail := paint("│")
		rendered := []string{rail + " " + paint("**"+label+"**")}
		for _, q := range quoted {
			body := reQuotePrefix.ReplaceAllString(q, "")
			if body == "" {
				rendered = append(rendered, rail)
				continue
			}
			wrapped := tui.WrapTextWithAnsi(body, bodyWidth)
			for _, wl := range wrapped {
				if wl == "" {
					rendered = append(rendered, rail)
				} else {
					rendered = append(rendered, rail+" "+wl)
				}
			}
		}
		out = append(out, strings.Join(rendered, "  \n"))
		if end < len(lines) && lines[end] != "" {
			out = append(out, "")
		}
		i = end
	}
	return strings.Join(out, "\n")
}
