package pislate

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const ThemeSchemaURL = "https://raw.githubusercontent.com/earendil-works/pi/main/packages/coding-agent/src/modes/interactive/theme/theme-schema.json"

type ThemeVariant struct {
	Name  string
	Label string
	Color string
}

type ThemeChoice struct {
	Label    string
	Family   string
	Section  string
	Variants []ThemeVariant
}

type CatppuccinPalette struct {
	Flavor  string
	Label   string
	Section string
	Colors  map[string]string
}

var CatppuccinFlavors = []string{"latte", "frappe", "macchiato", "mocha"}

var CatppuccinAccentStyles = []string{
	"rosewater", "flamingo", "pink", "mauve", "red", "maroon", "peach", "yellow",
	"green", "teal", "sky", "sapphire", "blue", "lavender",
}

var CatppuccinStyleLabels = map[string]string{
	"rosewater": "Rosewater",
	"flamingo":  "Flamingo",
	"pink":      "Pink",
	"mauve":     "Mauve",
	"red":       "Red",
	"maroon":    "Maroon",
	"peach":     "Peach",
	"yellow":    "Yellow",
	"green":     "Green",
	"teal":      "Teal",
	"sky":       "Sky",
	"sapphire":  "Sapphire",
	"blue":      "Blue",
	"lavender":  "Lavender",
	"default":   "Default",
	"quiet":     "Quiet",
}

var catppuccinPalettes = map[string]CatppuccinPalette{
	"latte": {
		Flavor: "latte", Label: "Latte", Section: "Light",
		Colors: map[string]string{
			"rosewater": "#dc8a78", "flamingo": "#dd7878", "pink": "#ea76cb", "mauve": "#8839ef",
			"red": "#d20f39", "maroon": "#e64553", "peach": "#fe640b", "yellow": "#df8e1d",
			"green": "#40a02b", "teal": "#179299", "sky": "#04a5e5", "sapphire": "#209fb5",
			"blue": "#1e66f5", "lavender": "#7287fd", "text": "#4c4f69", "subtext1": "#5c5f77",
			"subtext0": "#6c6f85", "overlay2": "#7c7f93", "overlay1": "#8c8fa1", "overlay0": "#9ca0b0",
			"surface2": "#acb0be", "surface1": "#bcc0cc", "surface0": "#ccd0da",
			"base": "#eff1f5", "mantle": "#e6e9ef", "crust": "#dce0e8",
		},
	},
	"frappe": {
		Flavor: "frappe", Label: "Frappé", Section: "Light",
		Colors: map[string]string{
			"rosewater": "#f2d5cf", "flamingo": "#eebebe", "pink": "#f4b8e4", "mauve": "#ca9ee6",
			"red": "#e78284", "maroon": "#ea999c", "peach": "#ef9f76", "yellow": "#e5c890",
			"green": "#a6d189", "teal": "#81c8be", "sky": "#99d1db", "sapphire": "#85c1dc",
			"blue": "#8caaee", "lavender": "#babbf1", "text": "#c6d0f5", "subtext1": "#b5bfe2",
			"subtext0": "#a5adce", "overlay2": "#949cbb", "overlay1": "#838ba7", "overlay0": "#737994",
			"surface2": "#626880", "surface1": "#51576d", "surface0": "#414559",
			"base": "#303446", "mantle": "#292c3c", "crust": "#232634",
		},
	},
	"macchiato": {
		Flavor: "macchiato", Label: "Macchiato", Section: "Dark",
		Colors: map[string]string{
			"rosewater": "#f4dbd6", "flamingo": "#f0c6c6", "pink": "#f5bde6", "mauve": "#c6a0f6",
			"red": "#ed8796", "maroon": "#ee99a0", "peach": "#f5a97f", "yellow": "#eed49f",
			"green": "#a6da95", "teal": "#8bd5ca", "sky": "#91d7e3", "sapphire": "#7dc4e4",
			"blue": "#8aadf4", "lavender": "#b7bdf8", "text": "#cad3f5", "subtext1": "#b8c0e0",
			"subtext0": "#a5adcb", "overlay2": "#939ab7", "overlay1": "#8087a2", "overlay0": "#6e738d",
			"surface2": "#5b6078", "surface1": "#494d64", "surface0": "#363a4f",
			"base": "#24273a", "mantle": "#1e2030", "crust": "#181926",
		},
	},
	"mocha": {
		Flavor: "mocha", Label: "Mocha", Section: "Dark",
		Colors: map[string]string{
			"rosewater": "#f5e0dc", "flamingo": "#f2cdcd", "pink": "#f5c2e7", "mauve": "#cba6f7",
			"red": "#f38ba8", "maroon": "#eba0ac", "peach": "#fab387", "yellow": "#f9e2af",
			"green": "#a6e3a1", "teal": "#94e2d5", "sky": "#89dceb", "sapphire": "#74c7ec",
			"blue": "#89b4fa", "lavender": "#b4befe", "text": "#cdd6f4", "subtext1": "#bac2de",
			"subtext0": "#a6adc8", "overlay2": "#9399b2", "overlay1": "#7f849c", "overlay0": "#6c7086",
			"surface2": "#585b70", "surface1": "#45475a", "surface0": "#313244",
			"base": "#1e1e2e", "mantle": "#181825", "crust": "#11111b",
		},
	},
}

// MixHex blends fg over bg at alpha, matching theme-palette.ts.
func MixHex(fg, bg string, alpha float64) string {
	fr, fgC, fb := parseHexRGB(fg)
	br, bgC, bb := parseHexRGB(bg)
	r := int(math.Round(float64(br) + float64(fr-br)*alpha))
	g := int(math.Round(float64(bgC) + float64(fgC-bgC)*alpha))
	b := int(math.Round(float64(bb) + float64(fb-bb)*alpha))
	return fmt.Sprintf("#%02x%02x%02x", clampByte(r), clampByte(g), clampByte(b))
}

func parseHexRGB(hex string) (int, int, int) {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return 0, 0, 0
	}
	r, _ := strconv.ParseInt(hex[0:2], 16, 32)
	g, _ := strconv.ParseInt(hex[2:4], 16, 32)
	b, _ := strconv.ParseInt(hex[4:6], 16, 32)
	return int(r), int(g), int(b)
}

func clampByte(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func AnsiColor(hex string, bg bool) string {
	r, g, b := parseHexRGB(hex)
	if bg {
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

func StylesForFlavor(flavor string) []string {
	out := make([]string, 0, len(CatppuccinAccentStyles)+2)
	out = append(out, CatppuccinAccentStyles...)
	out = append(out, "default")
	if flavor == "mocha" {
		out = append(out, "quiet")
	}
	return out
}

func SlateThemeChoices(initial string) []ThemeChoice {
	choices := []ThemeChoice{
		{
			Label:    "System default",
			Variants: []ThemeVariant{{Name: SlateNativeTheme, Label: "Terminal palette"}},
		},
	}
	for _, flavor := range CatppuccinFlavors {
		pal := catppuccinPalettes[flavor]
		styles := StylesForFlavor(flavor)
		variants := make([]ThemeVariant, 0, len(styles))
		for _, style := range styles {
			accentKey := style
			if style == "default" {
				accentKey = "lavender"
			} else if style == "quiet" {
				accentKey = "subtext1"
			}
			variants = append(variants, ThemeVariant{
				Name:  fmt.Sprintf("catppuccin-%s-%s", flavor, style),
				Label: CatppuccinStyleLabels[style],
				Color: pal.Colors[accentKey],
			})
		}
		choices = append(choices, ThemeChoice{
			Label:    pal.Label,
			Family:   "Catppuccin",
			Section:  fmt.Sprintf("Catppuccin · %s", pal.Section),
			Variants: variants,
		})
	}
	choices = append(choices,
		ThemeChoice{
			Label:   "Tokyo Night",
			Section: "Other",
			Variants: []ThemeVariant{
				{Name: "tokyo-night", Label: "Default", Color: "#7aa2f7"},
			},
		},
		ThemeChoice{
			Label:   "Black Metal",
			Section: "Other",
			Variants: []ThemeVariant{
				{Name: "black-metal", Label: "Default", Color: "#dd9999"},
			},
		},
	)
	if initial != "" && !hasThemeVariant(choices, initial) {
		choices = append([]ThemeChoice{{
			Label:    initial,
			Variants: []ThemeVariant{{Name: initial, Label: "Current palette"}},
		}}, choices...)
	}
	return choices
}

func hasThemeVariant(choices []ThemeChoice, name string) bool {
	for _, c := range choices {
		for _, v := range c.Variants {
			if v.Name == name {
				return true
			}
		}
	}
	return false
}

// DiffColors holds theme-derived RGB hex colors for Slate diff cards.
type DiffColors struct {
	FG           string
	ContextBG    string
	AddBG        string
	RemoveBG     string
	AddWordBG    string
	RemoveWordBG string
	LineNumberFG string
	BorderFG     string
	HeaderFG     string
}

func DiffColorsForTheme(themeName string) DiffColors {
	if themeName == "black-metal" {
		bg := "#0d0d0d"
		return DiffColors{
			FG:           "#c1c1c1",
			ContextBG:    bg,
			AddBG:        MixHex("#486e6f", bg, 0.10),
			RemoveBG:     MixHex("#a06666", bg, 0.12),
			AddWordBG:    MixHex("#486e6f", bg, 0.25),
			RemoveWordBG: MixHex("#a06666", bg, 0.30),
			LineNumberFG: "#888888",
			BorderFG:     "#404040",
			HeaderFG:     "#dd9999",
		}
	}
	if strings.HasPrefix(themeName, "catppuccin-") {
		parts := strings.SplitN(strings.TrimPrefix(themeName, "catppuccin-"), "-", 2)
		if len(parts) == 2 {
			if pal, ok := catppuccinPalettes[parts[0]]; ok {
				accentKey := parts[1]
				if accentKey == "default" {
					accentKey = "lavender"
				} else if accentKey == "quiet" {
					accentKey = "subtext1"
				}
				bg := pal.Colors["mantle"]
				green := pal.Colors["green"]
				red := pal.Colors["red"]
				accent := pal.Colors[accentKey]
				if accent == "" {
					accent = pal.Colors["lavender"]
				}
				return DiffColors{
					FG:           pal.Colors["text"],
					ContextBG:    bg,
					AddBG:        MixHex(green, bg, 0.10),
					RemoveBG:     MixHex(red, bg, 0.12),
					AddWordBG:    MixHex(green, bg, 0.25),
					RemoveWordBG: MixHex(red, bg, 0.30),
					LineNumberFG: pal.Colors["overlay1"],
					BorderFG:     pal.Colors["overlay0"],
					HeaderFG:     accent,
				}
			}
		}
	}
	// Default: tokyo-night
	bg := "#1f2335"
	return DiffColors{
		FG:           "#c0caf5",
		ContextBG:    bg,
		AddBG:        MixHex("#9ece6a", bg, 0.10),
		RemoveBG:     MixHex("#f7768e", bg, 0.12),
		AddWordBG:    MixHex("#9ece6a", bg, 0.25),
		RemoveWordBG: MixHex("#f7768e", bg, 0.30),
		LineNumberFG: "#737aa2",
		BorderFG:     "#3b4261",
		HeaderFG:     "#7aa2f7",
	}
}

// AllShippedThemeNames returns the sorted list of all 63 Slate theme names.
func AllShippedThemeNames() []string {
	var names []string
	for _, flavor := range CatppuccinFlavors {
		for _, style := range StylesForFlavor(flavor) {
			names = append(names, fmt.Sprintf("catppuccin-%s-%s", flavor, style))
		}
	}
	names = append(names, "tokyo-night", "black-metal")
	sort.Strings(names)
	return names
}

func effortVarsAndColors(borderHex, accentHex string) (map[string]string, map[string]string) {
	stops := []struct {
		role  string
		alpha float64
	}{
		{"thinkingOff", 0},
		{"thinkingMinimal", 0.10},
		{"thinkingLow", 0.20},
		{"thinkingMedium", 0.32},
		{"thinkingHigh", 0.44},
		{"thinkingXhigh", 0.57},
		{"thinkingMax", 0.70},
	}
	vars := make(map[string]string, len(stops))
	cols := make(map[string]string, len(stops))
	for _, st := range stops {
		vars[st.role] = MixHex(accentHex, borderHex, st.alpha)
		cols[st.role] = st.role
	}
	return vars, cols
}

// GenerateSlateThemeJSON builds the exact Pi theme JSON for any of the 63 shipped Slate themes.
func GenerateSlateThemeJSON(name string) ([]byte, bool) {
	var vars map[string]string
	var colors map[string]string
	var exp map[string]string

	switch name {
	case "tokyo-night":
		vars = map[string]string{
			"bg": "#1a1b26", "panel": "#1f2335", "surface": "#24283b", "text": "#c0caf5",
			"muted": "#9aa5ce", "dim": "#737aa2", "border": "#3b4261", "accent": "#7aa2f7",
			"green": "#9ece6a", "red": "#f7768e", "yellow": "#e0af68", "orange": "#ff9e64",
			"purple": "#bb9af7", "cyan": "#7dcfff",
		}
		colors = map[string]string{
			"accent": "accent", "border": "border", "borderAccent": "accent", "borderMuted": "border",
			"success": "green", "error": "red", "warning": "yellow", "muted": "muted", "dim": "dim",
			"text": "text", "thinkingText": "muted", "selectedBg": "surface", "scrollbarTrack": "bg",
			"scrollbarThumb": "border", "searchMatchBg": "surface", "searchMatchText": "text",
			"userMessageBg": "bg", "userMessageText": "text", "customMessageBg": "panel",
			"customMessageText": "text", "customMessageLabel": "accent", "toolPendingBg": "bg",
			"toolSuccessBg": "bg", "toolErrorBg": "panel", "toolTitle": "text", "toolOutput": "muted",
			"mdHeading": "text", "mdLink": "accent", "mdLinkUrl": "dim", "mdCode": "accent",
			"mdCodeBlock": "text", "mdCodeBlockBorder": "border", "mdQuote": "muted",
			"mdQuoteBorder": "border", "mdHr": "border", "mdListBullet": "accent",
			"toolDiffAdded": "green", "toolDiffRemoved": "red", "toolDiffContext": "muted",
			"syntaxComment": "dim", "syntaxKeyword": "purple", "syntaxFunction": "accent",
			"syntaxVariable": "text", "syntaxString": "green", "syntaxNumber": "orange",
			"syntaxType": "yellow", "syntaxOperator": "cyan", "syntaxPunctuation": "muted",
			"bashMode": "green",
		}
		exp = map[string]string{"pageBg": "#1a1b26", "cardBg": "#1a1b26", "infoBg": "#1f2335"}
		ev, ec := effortVarsAndColors(vars["border"], vars["accent"])
		for k, v := range ev {
			vars[k] = v
		}
		for k, v := range ec {
			colors[k] = v
		}
	case "black-metal":
		vars = map[string]string{
			"text": "#c1c1c1", "muted": "#999999", "dim": "#888888", "border": "#404040",
			"borderAccent": "#aaaaaa", "accent": "#dd9999", "panel": "#141414", "panelSoft": "#0d0d0d",
			"green": "#486e6f", "red": "#a06666", "yellow": "#dd9999", "orange": "#a06666",
			"purple": "#999999", "errorBg": "#1a0d0d", "comment": "#666666", "string": "#a0b4b5",
		}
		colors = map[string]string{
			"accent": "accent", "border": "border", "borderAccent": "borderAccent", "borderMuted": "border",
			"success": "green", "error": "red", "warning": "yellow", "muted": "muted", "dim": "dim",
			"text": "text", "thinkingText": "muted", "selectedBg": "panel", "scrollbarTrack": "panelSoft",
			"scrollbarThumb": "border", "searchMatchBg": "panel", "searchMatchText": "text",
			"userMessageBg": "panelSoft", "userMessageText": "text", "customMessageBg": "panel",
			"customMessageText": "text", "customMessageLabel": "accent", "toolPendingBg": "panelSoft",
			"toolSuccessBg": "panelSoft", "toolErrorBg": "errorBg", "toolTitle": "text", "toolOutput": "muted",
			"mdHeading": "text", "mdLink": "accent", "mdLinkUrl": "dim", "mdCode": "accent",
			"mdCodeBlock": "text", "mdCodeBlockBorder": "border", "mdQuote": "muted",
			"mdQuoteBorder": "border", "mdHr": "border", "mdListBullet": "accent",
			"toolDiffAdded": "green", "toolDiffRemoved": "red", "toolDiffContext": "muted",
			"syntaxComment": "comment", "syntaxKeyword": "purple", "syntaxFunction": "accent",
			"syntaxVariable": "text", "syntaxString": "string", "syntaxNumber": "orange",
			"syntaxType": "yellow", "syntaxOperator": "muted", "syntaxPunctuation": "dim",
			"bashMode": "green",
		}
		exp = map[string]string{"pageBg": "#0d0d0d", "cardBg": "#0d0d0d", "infoBg": "#141414"}
		ev, ec := effortVarsAndColors(vars["border"], vars["borderAccent"])
		for k, v := range ev {
			vars[k] = v
		}
		for k, v := range ec {
			colors[k] = v
		}
	default:
		if !strings.HasPrefix(name, "catppuccin-") {
			return nil, false
		}
		parts := strings.SplitN(strings.TrimPrefix(name, "catppuccin-"), "-", 2)
		if len(parts) != 2 {
			return nil, false
		}
		pal, ok := catppuccinPalettes[parts[0]]
		if !ok {
			return nil, false
		}
		style := parts[1]
		accentKey := style
		borderKey := "overlay0"
		headingKey := style
		switch style {
		case "default":
			accentKey, borderKey, headingKey = "lavender", "overlay0", "text"
		case "quiet":
			accentKey, borderKey, headingKey = "subtext1", "surface2", "subtext1"
		}
		if pal.Colors[accentKey] == "" {
			return nil, false
		}
		vars = make(map[string]string, len(pal.Colors)+12)
		for k, v := range pal.Colors {
			vars[k] = v
		}
		vars["accent"] = pal.Colors[accentKey]
		vars["border"] = pal.Colors[borderKey]
		vars["heading"] = pal.Colors[headingKey]
		vars["panel"] = pal.Colors["mantle"]
		vars["surface"] = pal.Colors["surface0"]
		target := vars["accent"]
		if pal.Flavor == "latte" {
			target = MixHex(vars["accent"], pal.Colors["text"], 0.5)
		}
		ev, ec := effortVarsAndColors(vars["border"], target)
		for k, v := range ev {
			vars[k] = v
		}
		colors = map[string]string{
			"accent": "accent", "border": "border", "borderAccent": "accent", "borderMuted": "surface1",
			"success": "green", "error": "red", "warning": "yellow", "muted": "subtext0", "dim": "overlay1",
			"text": "text", "thinkingText": "overlay2", "selectedBg": "surface1", "scrollbarTrack": "surface0",
			"scrollbarThumb": "overlay1", "searchMatchBg": "teal", "searchMatchText": "text",
			"userMessageBg": "surface", "userMessageText": "text", "customMessageBg": "panel",
			"customMessageText": "text", "customMessageLabel": "accent", "toolPendingBg": "panel",
			"toolSuccessBg": "panel", "toolErrorBg": "surface0", "toolTitle": "text", "toolOutput": "subtext1",
			"mdHeading": "heading", "mdLink": "accent", "mdLinkUrl": "overlay1", "mdCode": "accent",
			"mdCodeBlock": "text", "mdCodeBlockBorder": "border", "mdQuote": "subtext0",
			"mdQuoteBorder": "border", "mdHr": "surface1", "mdListBullet": "accent",
			"toolDiffAdded": "green", "toolDiffRemoved": "red", "toolDiffContext": "subtext0",
			"syntaxComment": "overlay1", "syntaxKeyword": "mauve", "syntaxFunction": "blue",
			"syntaxVariable": "text", "syntaxString": "green", "syntaxNumber": "peach",
			"syntaxType": "yellow", "syntaxOperator": "sky", "syntaxPunctuation": "overlay2",
			"bashMode": "green",
		}
		for k, v := range ec {
			colors[k] = v
		}
		exp = map[string]string{"pageBg": pal.Colors["base"], "cardBg": pal.Colors["mantle"], "infoBg": pal.Colors["surface0"]}
	}

	doc := map[string]any{
		"$schema": ThemeSchemaURL,
		"name":    name,
		"vars":    vars,
		"colors":  colors,
		"export":  exp,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, false
	}
	return append(data, '\n'), true
}

// EnsureInstalledThemes writes any missing Slate themes into `<agentDir>/themes/`
// so fused Piglet binaries (which do not unpack npm theme globs) have all 63 Slate
// themes available immediately to PiG's theme loader and `/theme` live preview.
func EnsureInstalledThemes(agentDir string) (installed int) {
	if strings.TrimSpace(agentDir) == "" {
		return 0
	}
	themesDir := filepath.Join(agentDir, "themes")
	if err := os.MkdirAll(themesDir, 0o755); err != nil {
		return 0
	}
	for _, name := range AllShippedThemeNames() {
		dst := filepath.Join(themesDir, name+".json")
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if data, ok := GenerateSlateThemeJSON(name); ok {
			if err := os.WriteFile(dst, data, 0o644); err == nil {
				installed++
			}
		}
	}
	return installed
}
