package frontend

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	ansiReset     = "\x1b[0m"
	ansiBold      = "\x1b[1m"
	ansiDim       = "\x1b[2m"
	ansiItalic    = "\x1b[3m"
	ansiUnderline = "\x1b[4m"
	ansiReverse   = "\x1b[7m"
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
	PopupBg           string
	SelectionBg       string
	SelectionBorder   string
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

func (t ThemePalette) popupBg() string {
	if t.PopupBg != "" {
		return t.PopupBg
	}
	return t.BackgroundElement
}

func (t ThemePalette) selectionBg() string {
	if t.SelectionBg != "" {
		return t.SelectionBg
	}
	return tint(t.BackgroundElement, t.Secondary, 0.25)
}

func (t ThemePalette) selectionBorder() string {
	if t.SelectionBorder != "" {
		return t.SelectionBorder
	}
	return t.Secondary
}

var builtinThemes = map[string]ThemePalette{
	"alabaster": {
		Name:              "alabaster",
		Primary:           "#71ade7",
		Secondary:         "#71ade7",
		Accent:            "#cc8bc9",
		Background:        "#090d0e",
		BackgroundPanel:   "#0e1415",
		BackgroundElement: "#1d2324",
		Text:              "#cecece",
		TextMuted:         "#787a7b",
		Border:            "#3e4243",
		BorderActive:      "#5f6263",
		BorderSubtle:      "#2d3233",
		DiffAdded:         "#6abf40",
		DiffRemoved:       "#e06c65",
		DiffAddedBg:       "#1f331d",
		DiffRemovedBg:     "#342423",
		Error:             "#e06c65",
		Warning:           "#dfdf8e",
		Success:           "#95cb82",
		Info:              "#71ade7",
	},
	"amoled": {
		Name:              "amoled",
		Primary:           "#b388ff",
		Secondary:         "#18ffff",
		Accent:            "#ff4081",
		Background:        "#000000",
		BackgroundPanel:   "#000000",
		BackgroundElement: "#141414",
		Text:              "#ffffff",
		TextMuted:         "#8c8c8c",
		Border:            "#404040",
		BorderActive:      "#6b6b6b",
		BorderSubtle:      "#292929",
		DiffAdded:         "#00ff88",
		DiffRemoved:       "#ff1744",
		DiffAddedBg:       "#002e18",
		DiffRemovedBg:     "#2e040c",
		Error:             "#ff1744",
		Warning:           "#ffea00",
		Success:           "#00ff88",
		Info:              "#18ffff",
	},
	"aura": {
		Name:              "aura",
		Primary:           "#a277ff",
		Secondary:         "#82e2ff",
		Accent:            "#ff6767",
		Background:        "#0e0d12",
		BackgroundPanel:   "#15141b",
		BackgroundElement: "#26252c",
		Text:              "#edecee",
		TextMuted:         "#8c8b8f",
		Border:            "#4b4a50",
		BorderActive:      "#706f74",
		BorderSubtle:      "#38373d",
		DiffAdded:         "#61ffca",
		DiffRemoved:       "#ff6767",
		DiffAddedBg:       "#233e3a",
		DiffRemovedBg:     "#3f2329",
		Error:             "#ff6767",
		Warning:           "#ffca85",
		Success:           "#61ffca",
		Info:              "#82e2ff",
	},
	"ayu": {
		Name:              "ayu",
		Primary:           "#3fb7e3",
		Secondary:         "#66c6f1",
		Accent:            "#f2856f",
		Background:        "#0a0d10",
		BackgroundPanel:   "#0f1419",
		BackgroundElement: "#1f2429",
		Text:              "#d6dae0",
		TextMuted:         "#7c8186",
		Border:            "#41464b",
		BorderActive:      "#63676d",
		BorderSubtle:      "#2f3439",
		DiffAdded:         "#59c57c",
		DiffRemoved:       "#f58572",
		DiffAddedBg:       "#1c342b",
		DiffRemovedBg:     "#382829",
		Error:             "#f58572",
		Warning:           "#e4a75c",
		Success:           "#78d05c",
		Info:              "#66c6f1",
	},
	"carbonfox": {
		Name:              "carbonfox",
		Primary:           "#33b1ff",
		Secondary:         "#4589ff",
		Accent:            "#ff8389",
		Background:        "#252525",
		BackgroundPanel:   "#393939",
		BackgroundElement: "#484848",
		Text:              "#f2f4f8",
		TextMuted:         "#9fa0a2",
		Border:            "#676869",
		BorderActive:      "#878889",
		BorderSubtle:      "#575758",
		DiffAdded:         "#42be65",
		DiffRemoved:       "#ff8389",
		DiffAddedBg:       "#3b5141",
		DiffRemovedBg:     "#5d4647",
		Error:             "#ff8389",
		Warning:           "#f1c21b",
		Success:           "#42be65",
		Info:              "#78a9ff",
	},
	"catppuccin": {
		Name:              "catppuccin",
		Primary:           "#b4befe",
		Secondary:         "#89dceb",
		Accent:            "#f38ba8",
		Background:        "#14141e",
		BackgroundPanel:   "#1e1e2e",
		BackgroundElement: "#2c2d3e",
		Text:              "#cdd6f4",
		TextMuted:         "#7e839b",
		Border:            "#4a4c60",
		BorderActive:      "#686b81",
		BorderSubtle:      "#3a3b4e",
		DiffAdded:         "#94e2d5",
		DiffRemoved:       "#f38ba8",
		DiffAddedBg:       "#33414c",
		DiffRemovedBg:     "#443244",
		Error:             "#f38ba8",
		Warning:           "#f9e2af",
		Success:           "#a6e3a1",
		Info:              "#89dceb",
	},
	"catppuccin-frappe": {
		Name:              "catppuccin-frappe",
		Primary:           "#8caaee",
		Secondary:         "#81c8be",
		Accent:            "#f4b8e4",
		Background:        "#1f222e",
		BackgroundPanel:   "#303446",
		BackgroundElement: "#3c4054",
		Text:              "#c6d0f5",
		TextMuted:         "#828aa6",
		Border:            "#565b72",
		BorderActive:      "#6f7690",
		BorderSubtle:      "#484d62",
		DiffAdded:         "#a6d189",
		DiffRemoved:       "#e78284",
		DiffAddedBg:       "#455052",
		DiffRemovedBg:     "#514251",
		Error:             "#e78284",
		Warning:           "#e5c890",
		Success:           "#a6d189",
		Info:              "#81c8be",
	},
	"catppuccin-macchiato": {
		Name:              "catppuccin-macchiato",
		Primary:           "#8aadf4",
		Secondary:         "#8bd5ca",
		Accent:            "#f5bde6",
		Background:        "#171926",
		BackgroundPanel:   "#24273a",
		BackgroundElement: "#313549",
		Text:              "#cad3f5",
		TextMuted:         "#7f86a1",
		Border:            "#4e5269",
		BorderActive:      "#6a6f89",
		BorderSubtle:      "#3f4358",
		DiffAdded:         "#a6da95",
		DiffRemoved:       "#ed8796",
		DiffAddedBg:       "#3b474a",
		DiffRemovedBg:     "#48384b",
		Error:             "#ed8796",
		Warning:           "#eed49f",
		Success:           "#a6da95",
		Info:              "#8bd5ca",
	},
	"cobalt2": {
		Name:              "cobalt2",
		Primary:           "#0088ff",
		Secondary:         "#ff9d00",
		Accent:            "#2affdf",
		Background:        "#10222f",
		BackgroundPanel:   "#193549",
		BackgroundElement: "#2b4558",
		Text:              "#ffffff",
		TextMuted:         "#98a4ad",
		Border:            "#526876",
		BorderActive:      "#7a8a95",
		BorderSubtle:      "#3e5566",
		DiffAdded:         "#b9ff9f",
		DiffRemoved:       "#ff5fb3",
		DiffAddedBg:       "#365958",
		DiffRemovedBg:     "#423d5c",
		Error:             "#ff0088",
		Warning:           "#ffc600",
		Success:           "#9eff80",
		Info:              "#ff9d00",
	},
	"cursor": {
		Name:              "cursor",
		Primary:           "#88c0d0",
		Secondary:         "#82D2CE",
		Accent:            "#88c0d0",
		Background:        "#101010",
		BackgroundPanel:   "#181818",
		BackgroundElement: "#282828",
		Text:              "#e4e4e4",
		TextMuted:         "#888888",
		Border:            "#4b4b4b",
		BorderActive:      "#6e6e6e",
		BorderSubtle:      "#393939",
		DiffAdded:         "#70b489",
		DiffRemoved:       "#fc6b83",
		DiffAddedBg:       "#28342c",
		DiffRemovedBg:     "#41272b",
		Error:             "#e34671",
		Warning:           "#f1b467",
		Success:           "#3fa266",
		Info:              "#81a1c1",
	},
	"cyberdream": {
		Name:              "cyberdream",
		Primary:           "#5ea1ff",
		Secondary:         "#5ea1ff",
		Accent:            "#bd5eff",
		Background:        "#0e1011",
		BackgroundPanel:   "#16181a",
		BackgroundElement: "#292a2c",
		Text:              "#ffffff",
		TextMuted:         "#969798",
		Border:            "#505253",
		BorderActive:      "#78797a",
		BorderSubtle:      "#3b3d3f",
		DiffAdded:         "#5eff6c",
		DiffRemoved:       "#ff6e5e",
		DiffAddedBg:       "#234229",
		DiffRemovedBg:     "#402726",
		Error:             "#ff6e5e",
		Warning:           "#f1ff5e",
		Success:           "#5eff6c",
		Info:              "#5ef1ff",
	},
	"dracula": {
		Name:              "dracula",
		Primary:           "#bd93f9",
		Secondary:         "#8be9fd",
		Accent:            "#ff79c6",
		Background:        "#13141a",
		BackgroundPanel:   "#1d1e28",
		BackgroundElement: "#2f2f38",
		Text:              "#f8f8f2",
		TextMuted:         "#959697",
		Border:            "#54545a",
		BorderActive:      "#797a7d",
		BorderSubtle:      "#404148",
		DiffAdded:         "#2fb27d",
		DiffRemoved:       "#ff6b81",
		DiffAddedBg:       "#203937",
		DiffRemovedBg:     "#462c38",
		Error:             "#ff5555",
		Warning:           "#ffb86c",
		Success:           "#50fa7b",
		Info:              "#8be9fd",
	},
	"dune": {
		Name:              "dune",
		Primary:           "#e6b450",
		Secondary:         "#e6b450",
		Accent:            "#e8835c",
		Background:        "#12100b",
		BackgroundPanel:   "#1b1811",
		BackgroundElement: "#2c2921",
		Text:              "#f0e9d6",
		TextMuted:         "#908b7d",
		Border:            "#504c42",
		BorderActive:      "#747064",
		BorderSubtle:      "#3d3931",
		DiffAdded:         "#95c76f",
		DiffRemoved:       "#eb6b5e",
		DiffAddedBg:       "#313822",
		DiffRemovedBg:     "#40271f",
		Error:             "#eb6b5e",
		Warning:           "#f2c45a",
		Success:           "#95c76f",
		Info:              "#73c4c9",
	},
	"eink": {
		Name:              "eink",
		Primary:           "#a8a8ad",
		Secondary:         "#a8a8ad",
		Accent:            "#c2c2c7",
		Background:        "#0f0f0e",
		BackgroundPanel:   "#171716",
		BackgroundElement: "#282726",
		Text:              "#e6e5e0",
		TextMuted:         "#898885",
		Border:            "#4b4a48",
		BorderActive:      "#6e6e6b",
		BorderSubtle:      "#383836",
		DiffAdded:         "#8ab89a",
		DiffRemoved:       "#cf8a8a",
		DiffAddedBg:       "#2c342e",
		DiffRemovedBg:     "#382c2b",
		Error:             "#cf8a8a",
		Warning:           "#c9b382",
		Success:           "#8ab89a",
		Info:              "#a8a8ad",
	},
	"espresso": {
		Name:              "espresso",
		Primary:           "#e09052",
		Secondary:         "#e09052",
		Accent:            "#d98ca3",
		Background:        "#140e0c",
		BackgroundPanel:   "#1e1612",
		BackgroundElement: "#2f2622",
		Text:              "#efe1d4",
		TextMuted:         "#91867d",
		Border:            "#524942",
		BorderActive:      "#766b63",
		BorderSubtle:      "#3f3631",
		DiffAdded:         "#8ec479",
		DiffRemoved:       "#e86f61",
		DiffAddedBg:       "#323525",
		DiffRemovedBg:     "#422620",
		Error:             "#e86f61",
		Warning:           "#e8bd70",
		Success:           "#8ec479",
		Info:              "#7ec2cf",
	},
	"everforest": {
		Name:              "everforest",
		Primary:           "#a7c080",
		Secondary:         "#83c092",
		Accent:            "#d699b6",
		Background:        "#1d2226",
		BackgroundPanel:   "#2d353b",
		BackgroundElement: "#3a4144",
		Text:              "#d3c6aa",
		TextMuted:         "#888578",
		Border:            "#565957",
		BorderActive:      "#73726a",
		BorderSubtle:      "#484c4d",
		DiffAdded:         "#b8db87",
		DiffRemoved:       "#e26a75",
		DiffAddedBg:       "#465349",
		DiffRemovedBg:     "#4e3f45",
		Error:             "#e67e80",
		Warning:           "#e69875",
		Success:           "#a7c080",
		Info:              "#83c092",
	},
	"flexoki": {
		Name:              "flexoki",
		Primary:           "#DA702C",
		Secondary:         "#4385BE",
		Accent:            "#8B7EC8",
		Background:        "#0a0a0a",
		BackgroundPanel:   "#100F0F",
		BackgroundElement: "#1f1e1d",
		Text:              "#CECDC3",
		TextMuted:         "#797872",
		Border:            "#403e3c",
		BorderActive:      "#605f5b",
		BorderSubtle:      "#2e2d2c",
		DiffAdded:         "#879A39",
		DiffRemoved:       "#D14D41",
		DiffAddedBg:       "#252817",
		DiffRemovedBg:     "#331a18",
		Error:             "#D14D41",
		Warning:           "#DA702C",
		Success:           "#879A39",
		Info:              "#3AA99F",
	},
	"github": {
		Name:              "github",
		Primary:           "#58a6ff",
		Secondary:         "#d29922",
		Accent:            "#39c5cf",
		Background:        "#080b0f",
		BackgroundPanel:   "#0d1117",
		BackgroundElement: "#1c2027",
		Text:              "#c9d1d9",
		TextMuted:         "#747b82",
		Border:            "#3c4148",
		BorderActive:      "#5c6268",
		BorderSubtle:      "#2b3036",
		DiffAdded:         "#3fb950",
		DiffRemoved:       "#f85149",
		DiffAddedBg:       "#162f21",
		DiffRemovedBg:     "#371d20",
		Error:             "#f85149",
		Warning:           "#e3b341",
		Success:           "#3fb950",
		Info:              "#d29922",
	},
	"gruvbox": {
		Name:              "gruvbox",
		Primary:           "#83a598",
		Secondary:         "#d3869b",
		Accent:            "#fb4934",
		Background:        "#1a1a1a",
		BackgroundPanel:   "#282828",
		BackgroundElement: "#383633",
		Text:              "#ebdbb2",
		TextMuted:         "#938a74",
		Border:            "#59554a",
		BorderActive:      "#7a7362",
		BorderSubtle:      "#47453e",
		DiffAdded:         "#b8bb26",
		DiffRemoved:       "#fb4934",
		DiffAddedBg:       "#424228",
		DiffRemovedBg:     "#4e2e2a",
		Error:             "#fb4934",
		Warning:           "#fabd2f",
		Success:           "#b8bb26",
		Info:              "#d3869b",
	},
	"kanagawa": {
		Name:              "kanagawa",
		Primary:           "#7E9CD8",
		Secondary:         "#76946A",
		Accent:            "#D27E99",
		Background:        "#14141a",
		BackgroundPanel:   "#1F1F28",
		BackgroundElement: "#2e2e34",
		Text:              "#DCD7BA",
		TextMuted:         "#878478",
		Border:            "#4e4d4c",
		BorderActive:      "#6e6c65",
		BorderSubtle:      "#3d3c3f",
		DiffAdded:         "#A9D977",
		DiffRemoved:       "#F24A4A",
		DiffAddedBg:       "#384036",
		DiffRemovedBg:     "#45272e",
		Error:             "#E82424",
		Warning:           "#D7A657",
		Success:           "#98BB6C",
		Info:              "#76946A",
	},
	"lucent-orng": {
		Name:              "lucent-orng",
		Primary:           "#EC5B2B",
		Secondary:         "#56b6c2",
		Accent:            "#FFF7F1",
		Background:        "#1b110e",
		BackgroundPanel:   "#2a1a15",
		BackgroundElement: "#3a2b26",
		Text:              "#eeeeee",
		TextMuted:         "#968f8c",
		Border:            "#5b4f4b",
		BorderActive:      "#7c7370",
		BorderSubtle:      "#493c38",
		DiffAdded:         "#6ba1e6",
		DiffRemoved:       "#e26a75",
		DiffAddedBg:       "#36323b",
		DiffRemovedBg:     "#4b2826",
		Error:             "#e06c75",
		Warning:           "#EC5B2B",
		Success:           "#6ba1e6",
		Info:              "#56b6c2",
	},
	"material": {
		Name:              "material",
		Primary:           "#82aaff",
		Secondary:         "#89ddff",
		Accent:            "#89ddff",
		Background:        "#192024",
		BackgroundPanel:   "#263238",
		BackgroundElement: "#364248",
		Text:              "#eeffff",
		TextMuted:         "#94a3a5",
		Border:            "#58656a",
		BorderActive:      "#7a888c",
		BorderSubtle:      "#465358",
		DiffAdded:         "#c3e88d",
		DiffRemoved:       "#f07178",
		DiffAddedBg:       "#425347",
		DiffRemovedBg:     "#4a3d44",
		Error:             "#f07178",
		Warning:           "#ffcb6b",
		Success:           "#c3e88d",
		Info:              "#ffcb6b",
	},
	"matrix": {
		Name:              "matrix",
		Primary:           "#2eff6a",
		Secondary:         "#30b3ff",
		Accent:            "#c770ff",
		Background:        "#060906",
		BackgroundPanel:   "#0a0e0a",
		BackgroundElement: "#112115",
		Text:              "#62ff94",
		TextMuted:         "#3a9356",
		Border:            "#204a2c",
		BorderActive:      "#2f7344",
		BorderSubtle:      "#183520",
		DiffAdded:         "#77ffaf",
		DiffRemoved:       "#ff7171",
		DiffAddedBg:       "#1e3928",
		DiffRemovedBg:     "#36201d",
		Error:             "#ff4b4b",
		Warning:           "#e6ff57",
		Success:           "#62ff94",
		Info:              "#30b3ff",
	},
	"mercury": {
		Name:              "mercury",
		Primary:           "#8da4f5",
		Secondary:         "#77becf",
		Accent:            "#8da4f5",
		Background:        "#0f0f15",
		BackgroundPanel:   "#171721",
		BackgroundElement: "#272731",
		Text:              "#dddde5",
		TextMuted:         "#84848d",
		Border:            "#484852",
		BorderActive:      "#6a6a73",
		BorderSubtle:      "#373740",
		DiffAdded:         "#77c599",
		DiffRemoved:       "#fc92b4",
		DiffAddedBg:       "#283637",
		DiffRemovedBg:     "#402d3b",
		Error:             "#fc92b4",
		Warning:           "#fc9b6f",
		Success:           "#77c599",
		Info:              "#77becf",
	},
	"modus": {
		Name:              "modus",
		Primary:           "#2fafff",
		Secondary:         "#2fafff",
		Accent:            "#b6a0ff",
		Background:        "#000000",
		BackgroundPanel:   "#000000",
		BackgroundElement: "#141414",
		Text:              "#ffffff",
		TextMuted:         "#8c8c8c",
		Border:            "#404040",
		BorderActive:      "#6b6b6b",
		BorderSubtle:      "#292929",
		DiffAdded:         "#44bc44",
		DiffRemoved:       "#ff5f59",
		DiffAddedBg:       "#0c220c",
		DiffRemovedBg:     "#2e1110",
		Error:             "#ff5f59",
		Warning:           "#d0bc00",
		Success:           "#44bc44",
		Info:              "#00d3d0",
	},
	"monokai": {
		Name:              "monokai",
		Primary:           "#ae81ff",
		Secondary:         "#66d9ef",
		Accent:            "#f92672",
		Background:        "#191a16",
		BackgroundPanel:   "#272822",
		BackgroundElement: "#383933",
		Text:              "#f8f8f2",
		TextMuted:         "#9a9a94",
		Border:            "#5b5c56",
		BorderActive:      "#7f7f79",
		BorderSubtle:      "#484943",
		DiffAdded:         "#4d7f2a",
		DiffRemoved:       "#f4477c",
		DiffAddedBg:       "#2e3823",
		DiffRemovedBg:     "#4c2e32",
		Error:             "#f92672",
		Warning:           "#fd971f",
		Success:           "#a6e22e",
		Info:              "#66d9ef",
	},
	"nightowl": {
		Name:              "nightowl",
		Primary:           "#82aaff",
		Secondary:         "#82aaff",
		Accent:            "#f78c6c",
		Background:        "#010e19",
		BackgroundPanel:   "#011627",
		BackgroundElement: "#122637",
		Text:              "#d6deeb",
		TextMuted:         "#768493",
		Border:            "#364858",
		BorderActive:      "#5a6a79",
		BorderSubtle:      "#233646",
		DiffAdded:         "#c5e478",
		DiffRemoved:       "#ef5350",
		DiffAddedBg:       "#243b36",
		DiffRemovedBg:     "#2c212e",
		Error:             "#ef5350",
		Warning:           "#ecc48d",
		Success:           "#c5e478",
		Info:              "#82aaff",
	},
	"nord": {
		Name:              "nord",
		Primary:           "#88c0d0",
		Secondary:         "#81a1c1",
		Accent:            "#d57780",
		Background:        "#1e222a",
		BackgroundPanel:   "#2e3440",
		BackgroundElement: "#3d424e",
		Text:              "#e5e9f0",
		TextMuted:         "#9398a1",
		Border:            "#5c616c",
		BorderActive:      "#7b808a",
		BorderSubtle:      "#4b515c",
		DiffAdded:         "#81a1c1",
		DiffRemoved:       "#bf616a",
		DiffAddedBg:       "#3d4857",
		DiffRemovedBg:     "#483c48",
		Error:             "#bf616a",
		Warning:           "#d08770",
		Success:           "#a3be8c",
		Info:              "#81a1c1",
	},
	"oc-2": {
		Name:              "oc-2",
		Primary:           "#fab283",
		Secondary:         "#7699fe",
		Accent:            "#a383e2",
		Background:        "#080808",
		BackgroundPanel:   "#141414",
		BackgroundElement: "#181818",
		PopupBg:           "#202020",
		SelectionBg:       "#23344b",
		SelectionBorder:   "#7699fe",
		Text:              "#ffffff",
		TextMuted:         "#808080",
		Border:            "#484848",
		BorderActive:      "#7699fe",
		BorderSubtle:      "#303030",
		DiffAdded:         "#c8ffc4",
		DiffRemoved:       "#fc533a",
		DiffAddedBg:       "#3d473d",
		DiffRemovedBg:     "#472824",
		Error:             "#ef6c6c",
		Warning:           "#f5a742",
		Success:           "#9ee77a",
		Info:              "#7699fe",
	},
	"one-dark": {
		Name:              "one-dark",
		Primary:           "#61afef",
		Secondary:         "#d19a66",
		Accent:            "#56b6c2",
		Background:        "#1a1d22",
		BackgroundPanel:   "#282c34",
		BackgroundElement: "#32373f",
		Text:              "#abb2bf",
		TextMuted:         "#707680",
		Border:            "#494e57",
		BorderActive:      "#5f646e",
		BorderSubtle:      "#3d414a",
		DiffAdded:         "#aad482",
		DiffRemoved:       "#e8828b",
		DiffAddedBg:       "#3f4a42",
		DiffRemovedBg:     "#4b3b44",
		Error:             "#e06c75",
		Warning:           "#e5c07b",
		Success:           "#98c379",
		Info:              "#d19a66",
	},
	"onedark": {
		Name:              "onedark",
		Primary:           "#61afef",
		Secondary:         "#d19a66",
		Accent:            "#56b6c2",
		Background:        "#1a1d22",
		BackgroundPanel:   "#282c34",
		BackgroundElement: "#32373f",
		Text:              "#abb2bf",
		TextMuted:         "#707680",
		Border:            "#494e57",
		BorderActive:      "#5f646e",
		BorderSubtle:      "#3d414a",
		DiffAdded:         "#aad482",
		DiffRemoved:       "#e8828b",
		DiffAddedBg:       "#3f4a42",
		DiffRemovedBg:     "#4b3b44",
		Error:             "#e06c75",
		Warning:           "#e5c07b",
		Success:           "#98c379",
		Info:              "#d19a66",
	},
	"onedarkpro": {
		Name:              "onedarkpro",
		Primary:           "#61afef",
		Secondary:         "#56b6c2",
		Accent:            "#e06c75",
		Background:        "#14161b",
		BackgroundPanel:   "#1e222a",
		BackgroundElement: "#292e36",
		Text:              "#abb2bf",
		TextMuted:         "#6c717c",
		Border:            "#41464f",
		BorderActive:      "#595e69",
		BorderSubtle:      "#353942",
		DiffAdded:         "#4b815a",
		DiffRemoved:       "#b2555f",
		DiffAddedBg:       "#263333",
		DiffRemovedBg:     "#392b34",
		Error:             "#e06c75",
		Warning:           "#e5c07b",
		Success:           "#98c379",
		Info:              "#56b6c2",
	},
	"opencode": {
		Name:              "opencode",
		Primary:           "#fab283",
		Secondary:         "#7699fe",
		Accent:            "#a383e2",
		Background:        "#080808",
		BackgroundPanel:   "#141414",
		BackgroundElement: "#181818",
		PopupBg:           "#202020",
		SelectionBg:       "#23344b",
		SelectionBorder:   "#7699fe",
		Text:              "#ffffff",
		TextMuted:         "#808080",
		Border:            "#484848",
		BorderActive:      "#7699fe",
		BorderSubtle:      "#303030",
		DiffAdded:         "#c8ffc4",
		DiffRemoved:       "#fc533a",
		DiffAddedBg:       "#3d473d",
		DiffRemovedBg:     "#472824",
		Error:             "#ef6c6c",
		Warning:           "#f5a742",
		Success:           "#9ee77a",
		Info:              "#7699fe",
	},
	"opencode-classic": {
		Name:              "opencode-classic",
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
		Info:              "#2b6cb0",
	},
	"orng": {
		Name:              "orng",
		Primary:           "#EC5B2B",
		Secondary:         "#56b6c2",
		Accent:            "#FFF7F1",
		Background:        "#060606",
		BackgroundPanel:   "#0a0a0a",
		BackgroundElement: "#1c1c1c",
		Text:              "#eeeeee",
		TextMuted:         "#878787",
		Border:            "#434343",
		BorderActive:      "#6a6a6a",
		BorderSubtle:      "#2e2e2e",
		DiffAdded:         "#6ba1e6",
		DiffRemoved:       "#e26a75",
		DiffAddedBg:       "#1b2532",
		DiffRemovedBg:     "#311b1d",
		Error:             "#e06c75",
		Warning:           "#EC5B2B",
		Success:           "#6ba1e6",
		Info:              "#56b6c2",
	},
	"osaka-jade": {
		Name:              "osaka-jade",
		Primary:           "#2DD5B7",
		Secondary:         "#8CD3CB",
		Accent:            "#549e6a",
		Background:        "#0b1210",
		BackgroundPanel:   "#111c18",
		BackgroundElement: "#1f2922",
		Text:              "#C1C497",
		TextMuted:         "#72785e",
		Border:            "#3d4638",
		BorderActive:      "#5b634d",
		BorderSubtle:      "#2d372c",
		DiffAdded:         "#63b07a",
		DiffRemoved:       "#db9f9c",
		DiffAddedBg:       "#20372a",
		DiffRemovedBg:     "#353430",
		Error:             "#FF5345",
		Warning:           "#E5C736",
		Success:           "#549e6a",
		Info:              "#2DD5B7",
	},
	"oxocarbon": {
		Name:              "oxocarbon",
		Primary:           "#33b1ff",
		Secondary:         "#33b1ff",
		Accent:            "#be95ff",
		Background:        "#0e0e0e",
		BackgroundPanel:   "#161616",
		BackgroundElement: "#282828",
		Text:              "#f2f4f8",
		TextMuted:         "#8f9092",
		Border:            "#4d4e4e",
		BorderActive:      "#727375",
		BorderSubtle:      "#393a3a",
		DiffAdded:         "#42be65",
		DiffRemoved:       "#ee5396",
		DiffAddedBg:       "#1e3424",
		DiffRemovedBg:     "#3d212d",
		Error:             "#ee5396",
		Warning:           "#f1c21b",
		Success:           "#42be65",
		Info:              "#3ddbd9",
	},
	"palenight": {
		Name:              "palenight",
		Primary:           "#82aaff",
		Secondary:         "#f78c6c",
		Accent:            "#89ddff",
		Background:        "#1b1d28",
		BackgroundPanel:   "#292d3e",
		BackgroundElement: "#333749",
		Text:              "#a6accd",
		TextMuted:         "#6e738d",
		Border:            "#484d62",
		BorderActive:      "#5e627a",
		BorderSubtle:      "#3d4155",
		DiffAdded:         "#c3e88d",
		DiffRemoved:       "#f07178",
		DiffAddedBg:       "#454f4c",
		DiffRemovedBg:     "#4d3948",
		Error:             "#f07178",
		Warning:           "#ffcb6b",
		Success:           "#c3e88d",
		Info:              "#f78c6c",
	},
	"poimandres": {
		Name:              "poimandres",
		Primary:           "#5de4c7",
		Secondary:         "#5de4c7",
		Accent:            "#add7ff",
		Background:        "#12141a",
		BackgroundPanel:   "#1b1e28",
		BackgroundElement: "#2b2f39",
		Text:              "#e4f0fb",
		TextMuted:         "#8a929c",
		Border:            "#4d525d",
		BorderActive:      "#6f7681",
		BorderSubtle:      "#3b404a",
		DiffAdded:         "#5de4c7",
		DiffRemoved:       "#d0679d",
		DiffAddedBg:       "#274245",
		DiffRemovedBg:     "#3c2b3d",
		Error:             "#d0679d",
		Warning:           "#fffac2",
		Success:           "#5de4c7",
		Info:              "#89ddff",
	},
	"rosepine": {
		Name:              "rosepine",
		Primary:           "#9ccfd8",
		Secondary:         "#9ccfd8",
		Accent:            "#ebbcba",
		Background:        "#100f17",
		BackgroundPanel:   "#191724",
		BackgroundElement: "#292735",
		Text:              "#e0def4",
		TextMuted:         "#868496",
		Border:            "#4b4958",
		BorderActive:      "#6d6b7b",
		BorderSubtle:      "#393745",
		DiffAdded:         "#31748f",
		DiffRemoved:       "#eb6f92",
		DiffAddedBg:       "#1d2837",
		DiffRemovedBg:     "#3f2738",
		Error:             "#eb6f92",
		Warning:           "#f6c177",
		Success:           "#31748f",
		Info:              "#9ccfd8",
	},
	"sakura": {
		Name:              "sakura",
		Primary:           "#f26cb2",
		Secondary:         "#f26cb2",
		Accent:            "#d58cff",
		Background:        "#170d14",
		BackgroundPanel:   "#24141f",
		BackgroundElement: "#352530",
		Text:              "#f9e8f1",
		TextMuted:         "#998992",
		Border:            "#594954",
		BorderActive:      "#7d6d77",
		BorderSubtle:      "#463641",
		DiffAdded:         "#7ddba6",
		DiffRemoved:       "#ff6b8b",
		DiffAddedBg:       "#343837",
		DiffRemovedBg:     "#4b2432",
		Error:             "#ff6b8b",
		Warning:           "#f5c77e",
		Success:           "#7ddba6",
		Info:              "#ffa6d8",
	},
	"shadesofpurple": {
		Name:              "shadesofpurple",
		Primary:           "#c792ff",
		Secondary:         "#7dd4ff",
		Accent:            "#ff7ac6",
		Background:        "#110a1c",
		BackgroundPanel:   "#1a102b",
		BackgroundElement: "#2c223c",
		Text:              "#f5f0ff",
		TextMuted:         "#928ba0",
		Border:            "#514860",
		BorderActive:      "#766e84",
		BorderSubtle:      "#3d344d",
		DiffAdded:         "#53c39f",
		DiffRemoved:       "#d85aa0",
		DiffAddedBg:       "#243040",
		DiffRemovedBg:     "#3c1d40",
		Error:             "#ff7ac6",
		Warning:           "#ffd580",
		Success:           "#7be0b0",
		Info:              "#7dd4ff",
	},
	"solarized": {
		Name:              "solarized",
		Primary:           "#6c71c4",
		Secondary:         "#2aa198",
		Accent:            "#d33682",
		Background:        "#001c23",
		BackgroundPanel:   "#002b36",
		BackgroundElement: "#0c343f",
		Text:              "#93a1a1",
		TextMuted:         "#516c71",
		Border:            "#254851",
		BorderActive:      "#3e5d63",
		BorderSubtle:      "#183e47",
		DiffAdded:         "#4c7654",
		DiffRemoved:       "#c34b4b",
		DiffAddedBg:       "#0e383b",
		DiffRemovedBg:     "#23313a",
		Error:             "#dc322f",
		Warning:           "#b58900",
		Success:           "#859900",
		Info:              "#2aa198",
	},
	"synthwave84": {
		Name:              "synthwave84",
		Primary:           "#36f9f6",
		Secondary:         "#ff8b39",
		Accent:            "#b084eb",
		Background:        "#191722",
		BackgroundPanel:   "#262335",
		BackgroundElement: "#373545",
		Text:              "#ffffff",
		TextMuted:         "#9d9ca4",
		Border:            "#5c5a68",
		BorderActive:      "#817f8a",
		BorderSubtle:      "#494655",
		DiffAdded:         "#97f1d8",
		DiffRemoved:       "#ff5e5b",
		DiffAddedBg:       "#3a4852",
		DiffRemovedBg:     "#4d2e3c",
		Error:             "#fe4450",
		Warning:           "#fede5d",
		Success:           "#72f1b8",
		Info:              "#ff8b39",
	},
	"tokyonight": {
		Name:              "tokyonight",
		Primary:           "#7aa2f7",
		Secondary:         "#7dcfff",
		Accent:            "#ff9e64",
		Background:        "#111219",
		BackgroundPanel:   "#1a1b26",
		BackgroundElement: "#272937",
		Text:              "#c0caf5",
		TextMuted:         "#757b98",
		Border:            "#44475a",
		BorderActive:      "#60647d",
		BorderSubtle:      "#353747",
		DiffAdded:         "#41a6b5",
		DiffRemoved:       "#c34043",
		DiffAddedBg:       "#213440",
		DiffRemovedBg:     "#38222b",
		Error:             "#f7768e",
		Warning:           "#e0af68",
		Success:           "#9ece6a",
		Info:              "#7dcfff",
	},
	"vercel": {
		Name:              "vercel",
		Primary:           "#0070F3",
		Secondary:         "#52A8FF",
		Accent:            "#8E4EC6",
		Background:        "#000000",
		BackgroundPanel:   "#000000",
		BackgroundElement: "#131313",
		Text:              "#EDEDED",
		TextMuted:         "#828282",
		Border:            "#3b3b3b",
		BorderActive:      "#646464",
		BorderSubtle:      "#262626",
		DiffAdded:         "#63C46D",
		DiffRemoved:       "#FF6166",
		DiffAddedBg:       "#122314",
		DiffRemovedBg:     "#2e1112",
		Error:             "#E5484D",
		Warning:           "#FFB224",
		Success:           "#46A758",
		Info:              "#52A8FF",
	},
	"vesper": {
		Name:              "vesper",
		Primary:           "#FFC799",
		Secondary:         "#FFC799",
		Accent:            "#FF8080",
		Background:        "#0a0a0a",
		BackgroundPanel:   "#101010",
		BackgroundElement: "#232323",
		Text:              "#ffffff",
		TextMuted:         "#939393",
		Border:            "#4c4c4c",
		BorderActive:      "#747474",
		BorderSubtle:      "#363636",
		DiffAdded:         "#99FFE4",
		DiffRemoved:       "#FF8080",
		DiffAddedBg:       "#293b36",
		DiffRemovedBg:     "#3b2424",
		Error:             "#FF8080",
		Warning:           "#FFC799",
		Success:           "#99FFE4",
		Info:              "#FFC799",
	},
	"vscode": {
		Name:              "vscode",
		Primary:           "#0078d4",
		Secondary:         "#0078d4",
		Accent:            "#c586c0",
		Background:        "#141414",
		BackgroundPanel:   "#1f1f1f",
		BackgroundElement: "#2d2d2d",
		Text:              "#cccccc",
		TextMuted:         "#7e7e7e",
		Border:            "#4a4a4a",
		BorderActive:      "#686868",
		BorderSubtle:      "#3b3b3b",
		DiffAdded:         "#2ea043",
		DiffRemoved:       "#f14c4c",
		DiffAddedBg:       "#223625",
		DiffRemovedBg:     "#452727",
		Error:             "#f14c4c",
		Warning:           "#cca700",
		Success:           "#4ec9b0",
		Info:              "#3794ff",
	},
	"witchhazel": {
		Name:              "witchhazel",
		Primary:           "#ceb1ff",
		Secondary:         "#ceb1ff",
		Accent:            "#ffb8d1",
		Background:        "#1a1623",
		BackgroundPanel:   "#282236",
		BackgroundElement: "#393345",
		Text:              "#f8f8f2",
		TextMuted:         "#9a989d",
		Border:            "#5c5865",
		BorderActive:      "#7f7c85",
		BorderSubtle:      "#494454",
		DiffAdded:         "#c2ffdf",
		DiffRemoved:       "#ff6e8e",
		DiffAddedBg:       "#444a54",
		DiffRemovedBg:     "#4f3046",
		Error:             "#ff6e8e",
		Warning:           "#fff352",
		Success:           "#c2ffdf",
		Info:              "#1bc5e0",
	},
	"zenburn": {
		Name:              "zenburn",
		Primary:           "#8cd0d3",
		Secondary:         "#dfaf8f",
		Accent:            "#93e0e3",
		Background:        "#292929",
		BackgroundPanel:   "#3f3f3f",
		BackgroundElement: "#4c4c4a",
		Text:              "#dcdccc",
		TextMuted:         "#95958d",
		Border:            "#666662",
		BorderActive:      "#81817a",
		BorderSubtle:      "#585856",
		DiffAdded:         "#8fb28f",
		DiffRemoved:       "#dca3a3",
		DiffAddedBg:       "#4d544d",
		DiffRemovedBg:     "#5b5151",
		Error:             "#cc9393",
		Warning:           "#f0dfaf",
		Success:           "#7f9f7f",
		Info:              "#dfaf8f",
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

// paintRowOnBg paints line across the full cols width on the given background hex,
// ensuring internal ANSI resets restore bg instead of bleeding the terminal default.
func paintRowOnBg(line, bg string, cols int) string {
	if cols <= 0 {
		return ""
	}
	clipped := clipANSI(line, cols)
	w := visibleWidth(clipped)
	bgSeq := bgHex(bg)
	if bgSeq == "" {
		if w < cols {
			return clipped + strings.Repeat(" ", cols-w)
		}
		return clipped
	}
	if clipped == "" {
		return bgSeq + strings.Repeat(" ", cols) + ansiReset
	}
	body := strings.ReplaceAll(clipped, ansiReset, ansiReset+bgSeq)
	var b strings.Builder
	b.Grow(len(bgSeq) + len(body) + (cols - w) + 2*len(ansiReset) + len(bgSeq))
	b.WriteString(bgSeq)
	b.WriteString(body)
	if w < cols {
		b.WriteString(ansiReset)
		b.WriteString(bgSeq)
		b.WriteString(strings.Repeat(" ", cols-w))
	}
	b.WriteString(ansiReset)
	return b.String()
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
