package frontend

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiItalic  = "\x1b[3m"
	ansiReverse = "\x1b[7m"
)

// ThemePalette holds OpenCode's exact semantic color tokens as #rrggbb hex strings.
type ThemePalette struct {
	Name              string
	Primary           string
	Secondary         string
	Accent            string
	Background        string
	BackgroundPanel   string
	BackgroundElement string
	Text              string
	TextMuted         string
	Border            string
	BorderActive      string
	BorderSubtle      string
	DiffAdded         string
	DiffRemoved       string
	DiffAddedBg       string
	DiffRemovedBg     string
	Error             string
	Warning           string
	Success           string
	Info              string
}

var builtinThemes = map[string]ThemePalette{
	"opencode": {
		Name:              "opencode",
		Primary:           "#fab283",
		Secondary:         "#5c9cf5",
		Accent:            "#9d7cd8",
		Background:        "#0a0a0a",
		BackgroundPanel:   "#141414",
		BackgroundElement: "#1e1e1e",
		Text:              "#eeeeee",
		TextMuted:         "#808080",
		Border:            "#484848",
		BorderActive:      "#606060",
		BorderSubtle:      "#3c3c3c",
		DiffAdded:         "#4fd6be",
		DiffRemoved:       "#c53b53",
		DiffAddedBg:       "#20303b",
		DiffRemovedBg:     "#37222c",
		Error:             "#e06c75",
		Warning:           "#f5a742",
		Success:           "#7fd88f",
		Info:              "#56b6c2",
	},
	"opencode-light": {
		Name:              "opencode-light",
		Primary:           "#d16b27",
		Secondary:         "#2b6cb0",
		Accent:            "#6b46c1",
		Background:        "#fafafa",
		BackgroundPanel:   "#f0f0f0",
		BackgroundElement: "#e5e5e5",
		Text:              "#1a1a1a",
		TextMuted:         "#666666",
		Border:            "#cccccc",
		BorderActive:      "#999999",
		BorderSubtle:      "#dddddd",
		DiffAdded:         "#1b7f5a",
		DiffRemoved:       "#b91c1c",
		DiffAddedBg:       "#e6f4ea",
		DiffRemovedBg:     "#fce8e6",
		Error:             "#c53030",
		Warning:           "#b7791f",
		Success:           "#2f855a",
		Info:              "#2c7a7b",
	},
	"tokyonight": {
		Name:              "tokyonight",
		Primary:           "#82aaff",
		Secondary:         "#bb9af7",
		Accent:            "#ff966c",
		Background:        "#1a1b26",
		BackgroundPanel:   "#1e2030",
		BackgroundElement: "#24283b",
		Text:              "#c8d3f5",
		TextMuted:         "#828bb8",
		Border:            "#3b4261",
		BorderActive:      "#545c7e",
		BorderSubtle:      "#292e42",
		DiffAdded:         "#4fd6be",
		DiffRemoved:       "#c53b53",
		DiffAddedBg:       "#20303b",
		DiffRemovedBg:     "#37222c",
		Error:             "#ff757f",
		Warning:           "#ffc777",
		Success:           "#c3e88d",
		Info:              "#86e1fc",
	},
	"catppuccin": {
		Name:              "catppuccin",
		Primary:           "#89b4fa",
		Secondary:         "#cba6f7",
		Accent:            "#f5c2e7",
		Background:        "#1e1e2e",
		BackgroundPanel:   "#181825",
		BackgroundElement: "#313244",
		Text:              "#cdd6f4",
		TextMuted:         "#a6adc8",
		Border:            "#45475a",
		BorderActive:      "#585b70",
		BorderSubtle:      "#313244",
		DiffAdded:         "#a6e3a1",
		DiffRemoved:       "#f38ba8",
		DiffAddedBg:       "#24342a",
		DiffRemovedBg:     "#3b222c",
		Error:             "#f38ba8",
		Warning:           "#f9e2af",
		Success:           "#a6e3a1",
		Info:              "#89dceb",
	},
	"dracula": {
		Name:              "dracula",
		Primary:           "#bd93f9",
		Secondary:         "#8be9fd",
		Accent:            "#ff79c6",
		Background:        "#282a36",
		BackgroundPanel:   "#21222c",
		BackgroundElement: "#343746",
		Text:              "#f8f8f2",
		TextMuted:         "#6272a4",
		Border:            "#44475a",
		BorderActive:      "#6272a4",
		BorderSubtle:      "#343746",
		DiffAdded:         "#50fa7b",
		DiffRemoved:       "#ff5555",
		DiffAddedBg:       "#1f3528",
		DiffRemovedBg:     "#3b2024",
		Error:             "#ff5555",
		Warning:           "#f1fa8c",
		Success:           "#50fa7b",
		Info:              "#8be9fd",
	},
	"gruvbox": {
		Name:              "gruvbox",
		Primary:           "#fe8019",
		Secondary:         "#83a598",
		Accent:            "#d3869b",
		Background:        "#282828",
		BackgroundPanel:   "#1d2021",
		BackgroundElement: "#3c3836",
		Text:              "#ebdbb2",
		TextMuted:         "#a89984",
		Border:            "#504945",
		BorderActive:      "#665c54",
		BorderSubtle:      "#3c3836",
		DiffAdded:         "#b8bb26",
		DiffRemoved:       "#fb4934",
		DiffAddedBg:       "#2e3322",
		DiffRemovedBg:     "#3c2320",
		Error:             "#fb4934",
		Warning:           "#fabd2f",
		Success:           "#b8bb26",
		Info:              "#8ec07c",
	},
	"nord": {
		Name:              "nord",
		Primary:           "#88c0d0",
		Secondary:         "#81a1c1",
		Accent:            "#b48ead",
		Background:        "#2e3440",
		BackgroundPanel:   "#272c36",
		BackgroundElement: "#3b4252",
		Text:              "#eceff4",
		TextMuted:         "#9aa5b8",
		Border:            "#4c566a",
		BorderActive:      "#5e81ac",
		BorderSubtle:      "#3b4252",
		DiffAdded:         "#a3be8c",
		DiffRemoved:       "#bf616a",
		DiffAddedBg:       "#2b3830",
		DiffRemovedBg:     "#3b282c",
		Error:             "#bf616a",
		Warning:           "#ebcb8b",
		Success:           "#a3be8c",
		Info:              "#88c0d0",
	},
	"one-dark": {
		Name:              "one-dark",
		Primary:           "#61afef",
		Secondary:         "#c678dd",
		Accent:            "#e5c07b",
		Background:        "#282c34",
		BackgroundPanel:   "#21252b",
		BackgroundElement: "#2c313c",
		Text:              "#abb2bf",
		TextMuted:         "#5c6370",
		Border:            "#3e4451",
		BorderActive:      "#5c6370",
		BorderSubtle:      "#2c313c",
		DiffAdded:         "#98c379",
		DiffRemoved:       "#e06c75",
		DiffAddedBg:       "#253429",
		DiffRemovedBg:     "#3b2328",
		Error:             "#e06c75",
		Warning:           "#e5c07b",
		Success:           "#98c379",
		Info:              "#56b6c2",
	},
	"rosepine": {
		Name:              "rosepine",
		Primary:           "#ebbcba",
		Secondary:         "#9ccfd8",
		Accent:            "#c4a7e7",
		Background:        "#191724",
		BackgroundPanel:   "#1f1d2e",
		BackgroundElement: "#26233a",
		Text:              "#e0def4",
		TextMuted:         "#908caa",
		Border:            "#403d52",
		BorderActive:      "#524f67",
		BorderSubtle:      "#26233a",
		DiffAdded:         "#9ccfd8",
		DiffRemoved:       "#eb6f92",
		DiffAddedBg:       "#202f36",
		DiffRemovedBg:     "#3a202c",
		Error:             "#eb6f92",
		Warning:           "#f6c177",
		Success:           "#31748f",
		Info:              "#9ccfd8",
	},
	"everforest": {
		Name:              "everforest",
		Primary:           "#a7c080",
		Secondary:         "#7fbbb3",
		Accent:            "#d699b6",
		Background:        "#2d353b",
		BackgroundPanel:   "#272e33",
		BackgroundElement: "#343f44",
		Text:              "#d3c6aa",
		TextMuted:         "#859289",
		Border:            "#475258",
		BorderActive:      "#56635f",
		BorderSubtle:      "#343f44",
		DiffAdded:         "#a7c080",
		DiffRemoved:       "#e67e80",
		DiffAddedBg:       "#2f3c2f",
		DiffRemovedBg:     "#3f2b2e",
		Error:             "#e67e80",
		Warning:           "#dbbc7f",
		Success:           "#a7c080",
		Info:              "#7fbbb3",
	},
	"kanagawa": {
		Name:              "kanagawa",
		Primary:           "#7e9cd8",
		Secondary:         "#957fb8",
		Accent:            "#ffa066",
		Background:        "#1f1f28",
		BackgroundPanel:   "#16161d",
		BackgroundElement: "#2a2a37",
		Text:              "#dcd7ba",
		TextMuted:         "#727169",
		Border:            "#363646",
		BorderActive:      "#54546d",
		BorderSubtle:      "#2a2a37",
		DiffAdded:         "#76946a",
		DiffRemoved:       "#c34043",
		DiffAddedBg:       "#243025",
		DiffRemovedBg:     "#382124",
		Error:             "#e82424",
		Warning:           "#dca561",
		Success:           "#98bb6c",
		Info:              "#7fb4ca",
	},
	"github": {
		Name:              "github",
		Primary:           "#58a6ff",
		Secondary:         "#bc8cff",
		Accent:            "#f78166",
		Background:        "#0d1117",
		BackgroundPanel:   "#161b22",
		BackgroundElement: "#21262d",
		Text:              "#c9d1d9",
		TextMuted:         "#8b949e",
		Border:            "#30363d",
		BorderActive:      "#484f58",
		BorderSubtle:      "#21262d",
		DiffAdded:         "#3fb950",
		DiffRemoved:       "#f85149",
		DiffAddedBg:       "#172c21",
		DiffRemovedBg:     "#351b1d",
		Error:             "#f85149",
		Warning:           "#d29922",
		Success:           "#3fb950",
		Info:              "#58a6ff",
	},
	"monokai": {
		Name:              "monokai",
		Primary:           "#a6e22e",
		Secondary:         "#66d9ef",
		Accent:            "#ae81ff",
		Background:        "#272822",
		BackgroundPanel:   "#1e1f1c",
		BackgroundElement: "#3e3d32",
		Text:              "#f8f8f2",
		TextMuted:         "#75715e",
		Border:            "#49483e",
		BorderActive:      "#75715e",
		BorderSubtle:      "#3e3d32",
		DiffAdded:         "#a6e22e",
		DiffRemoved:       "#f92672",
		DiffAddedBg:       "#2c351f",
		DiffRemovedBg:     "#3b1d28",
		Error:             "#f92672",
		Warning:           "#e6db74",
		Success:           "#a6e22e",
		Info:              "#66d9ef",
	},
	"solarized": {
		Name:              "solarized",
		Primary:           "#268bd2",
		Secondary:         "#2aa198",
		Accent:            "#6c71c4",
		Background:        "#002b36",
		BackgroundPanel:   "#073642",
		BackgroundElement: "#0e4351",
		Text:              "#839496",
		TextMuted:         "#586e75",
		Border:            "#2a4c56",
		BorderActive:      "#586e75",
		BorderSubtle:      "#073642",
		DiffAdded:         "#859900",
		DiffRemoved:       "#dc322f",
		DiffAddedBg:       "#12382b",
		DiffRemovedBg:     "#322328",
		Error:             "#dc322f",
		Warning:           "#b58900",
		Success:           "#859900",
		Info:              "#2aa198",
	},
	"vesper": {
		Name:              "vesper",
		Primary:           "#ffc799",
		Secondary:         "#99ffe4",
		Accent:            "#ffc799",
		Background:        "#101010",
		BackgroundPanel:   "#161616",
		BackgroundElement: "#1f1f1f",
		Text:              "#ffffff",
		TextMuted:         "#a0a0a0",
		Border:            "#2e2e2e",
		BorderActive:      "#505050",
		BorderSubtle:      "#232323",
		DiffAdded:         "#99ffe4",
		DiffRemoved:       "#ff8080",
		DiffAddedBg:       "#1b2e2a",
		DiffRemovedBg:     "#331c1c",
		Error:             "#ff8080",
		Warning:           "#ffc799",
		Success:           "#99ffe4",
		Info:              "#99ffe4",
	},
	"vercel": {
		Name:              "vercel",
		Primary:           "#0070f3",
		Secondary:         "#52a8ff",
		Accent:            "#bf7af0",
		Background:        "#000000",
		BackgroundPanel:   "#0a0a0a",
		BackgroundElement: "#171717",
		Text:              "#ededed",
		TextMuted:         "#888888",
		Border:            "#333333",
		BorderActive:      "#555555",
		BorderSubtle:      "#1f1f1f",
		DiffAdded:         "#46a758",
		DiffRemoved:       "#e5484d",
		DiffAddedBg:       "#13261a",
		DiffRemovedBg:     "#2e1518",
		Error:             "#e5484d",
		Warning:           "#f5a623",
		Success:           "#46a758",
		Info:              "#52a8ff",
	},
}

// ResolveTheme looks up a built-in OpenCode theme by name (case-insensitive),
// falling back to the default "opencode" dark theme.
func ResolveTheme(name string) ThemePalette {
	key := strings.ToLower(strings.TrimSpace(name))
	if t, ok := builtinThemes[key]; ok {
		return t
	}
	return builtinThemes["opencode"]
}

func parseHexRGB(hex string) (r, g, b uint8, ok bool) {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	rv, err1 := strconv.ParseUint(s[0:2], 16, 8)
	gv, err2 := strconv.ParseUint(s[2:4], 16, 8)
	bv, err3 := strconv.ParseUint(s[4:6], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return uint8(rv), uint8(gv), uint8(bv), true
}

func fgHex(hex string) string {
	r, g, b, ok := parseHexRGB(hex)
	if !ok {
		return ""
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

func bgHex(hex string) string {
	r, g, b, ok := parseHexRGB(hex)
	if !ok {
		return ""
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

// tint blends fg over bg by factor alpha in [0, 1] and returns a #rrggbb string.
func tint(bg, fg string, alpha float64) string {
	br, bgc, bb, ok1 := parseHexRGB(bg)
	fr, fgc, fb, ok2 := parseHexRGB(fg)
	if !ok1 || !ok2 {
		return fg
	}
	if alpha < 0 {
		alpha = 0
	}
	if alpha > 1 {
		alpha = 1
	}
	mix := func(a, b uint8) uint8 {
		v := math.Round(float64(a)*(1-alpha) + float64(b)*alpha)
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return fmt.Sprintf("#%02x%02x%02x", mix(br, fr), mix(bgc, fgc), mix(bb, fb))
}

func styleFg(hex, s string) string {
	if s == "" {
		return ""
	}
	return fgHex(hex) + s + ansiReset
}

func styleFgBold(hex, s string) string {
	if s == "" {
		return ""
	}
	return ansiBold + fgHex(hex) + s + ansiReset
}

func styleFgBg(fg, bg, s string) string {
	if s == "" {
		return ""
	}
	return fgHex(fg) + bgHex(bg) + s + ansiReset
}

// visibleWidth returns the terminal cell width of s, ignoring ANSI CSI/OSC sequences.
func visibleWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipANSI(s, i)
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && sz == 1 {
			i++
			continue
		}
		w += runeWidth(r)
		i += sz
	}
	return w
}

// stripANSI removes ANSI CSI/OSC escape sequences from s.
func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipANSI(s, i)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func skipANSI(s string, i int) int {
	n := len(s)
	if i+1 >= n {
		return n
	}
	switch s[i+1] {
	case '[': // CSI
		j := i + 2
		for j < n && (s[j] < 0x40 || s[j] > 0x7e) {
			j++
		}
		if j < n {
			return j + 1
		}
		return n
	case ']': // OSC
		j := i + 2
		for j < n {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < n && s[j+1] == '\\' {
				return j + 2
			}
			j++
		}
		return n
	default:
		return i + 2
	}
}

func runeWidth(r rune) int {
	if r < 0x20 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	// Combining marks
	if (r >= 0x0300 && r <= 0x036f) || (r >= 0x1ab0 && r <= 0x1aff) ||
		(r >= 0x20d0 && r <= 0x20ff) || (r >= 0xfe00 && r <= 0xfe0f) {
		return 0
	}
	// Wide East Asian & emoji ranges
	if (r >= 0x1100 && r <= 0x115f) ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1f9ff) ||
		(r >= 0x20000 && r <= 0x2fffd) {
		return 2
	}
	return 1
}

// clipANSI truncates s to at most maxCols visible terminal cells, preserving ANSI
// sequences and appending ansiReset if truncated while styled.
func clipANSI(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if visibleWidth(s) <= maxCols {
		return s
	}
	var b strings.Builder
	w := 0
	hasANSI := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			next := skipANSI(s, i)
			b.WriteString(s[i:next])
			hasANSI = true
			i = next
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		rw := runeWidth(r)
		if w+rw > maxCols {
			break
		}
		b.WriteString(s[i : i+sz])
		w += rw
		i += sz
	}
	if hasANSI {
		b.WriteString(ansiReset)
	}
	return b.String()
}

// padRightANSI pads s with spaces on the right to reach width cells.
func padRightANSI(s string, width int) string {
	w := visibleWidth(s)
	if w >= width {
		return clipANSI(s, width)
	}
	return s + strings.Repeat(" ", width-w)
}

// padRightBg pads s with bg-colored spaces on the right to reach width cells.
func padRightBg(s, bg string, width int) string {
	clipped := clipANSI(s, width)
	w := visibleWidth(clipped)
	if w >= width {
		return clipped
	}
	return clipped + bgHex(bg) + strings.Repeat(" ", width-w) + ansiReset
}

// wrapPlain wraps plain text to maxCols per line, preserving explicit newlines.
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
		for len(line) > 0 {
			if visibleWidth(line) <= maxCols {
				out = append(out, line)
				break
			}
			// Find break point at or before maxCols.
			cut := 0
			lastSpace := -1
			w := 0
			for i := 0; i < len(line); {
				r, sz := utf8.DecodeRuneInString(line[i:])
				rw := runeWidth(r)
				if w+rw > maxCols {
					break
				}
				if r == ' ' || r == '\t' {
					lastSpace = i
				}
				w += rw
				i += sz
				cut = i
			}
			if cut == 0 {
				// Single wide rune wider than maxCols; advance at least one rune.
				_, sz := utf8.DecodeRuneInString(line)
				cut = sz
			}
			if lastSpace > 0 && lastSpace < cut {
				out = append(out, strings.TrimRight(line[:lastSpace], " \t"))
				line = strings.TrimLeft(line[lastSpace+1:], " \t")
			} else {
				out = append(out, line[:cut])
				line = line[cut:]
			}
		}
	}
	return out
}
