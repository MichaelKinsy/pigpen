package pislate

import (
	"fmt"
	"math"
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
