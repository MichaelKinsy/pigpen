package pislate

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	SidebarMinTerminalWidth = 60
	SidebarMinWidth         = 28
	SidebarEditorReserve    = 5
	SidebarDefaultRatio     = 0.2
	SidebarDefaultMaxWidth  = 40
	SidebarPercentDefault   = 20
	SidebarMainMinWidth     = SidebarMinTerminalWidth - SidebarMinWidth
	SidebarPercentMax       = 80
	SidebarPercentNarrow    = 0
	SidebarPercentMedium    = 30
	SidebarPercentWide      = 40
	SidebarHidden           = -1

	MessageLengthDefault = 100
	MessageLengthMin     = 1
	MessageLengthMax     = 2000
	MessageLengthShort   = 50
	MessageLengthLong    = 200
)

func CompactPath(cwd, home string) string {
	if cwd == "" {
		return ""
	}
	if home != "" && (cwd == home || strings.HasPrefix(cwd, home+"/")) {
		return "~" + cwd[len(home):]
	}
	return cwd
}

func ModelLabel(id, name string, display *ModelDisplay) string {
	if id == "" && name == "" {
		return "no model"
	}
	base := id
	if base == "" {
		base = name
	}
	if base == "" {
		base = "unknown model"
	}
	if display != nil && len(display.StripPrefixes) > 0 {
		for {
			stripped := false
			for _, prefix := range display.StripPrefixes {
				if prefix != "" && strings.HasPrefix(base, prefix) && len(base) > len(prefix) {
					base = base[len(prefix):]
					stripped = true
				}
			}
			if !stripped {
				break
			}
		}
	}
	return base
}

func ModelStatusLabel(id, name, provider string, display *ModelDisplay) string {
	if id == "" && name == "" && provider == "" {
		return "no model"
	}
	base := ModelLabel(id, name, display)
	prov := provider
	if display != nil && display.ProviderAliases != nil {
		if alias, ok := display.ProviderAliases[provider]; ok && alias != "" {
			prov = alias
		}
	}
	if display != nil && display.ProviderSuffix && prov != "" {
		return fmt.Sprintf("%s (%s)", base, prov)
	}
	return base
}

func FormatPercent(percent *float64) string {
	if percent == nil || math.IsNaN(*percent) || math.IsInf(*percent, 0) {
		return "—%"
	}
	return fmt.Sprintf("%d%%", int(math.Round(*percent)))
}

func FormatCompactTokenCount(tokens *float64) string {
	if tokens == nil || math.IsNaN(*tokens) || math.IsInf(*tokens, 0) {
		return "—"
	}
	n := math.Max(0, math.Round(*tokens))
	if n < 1000 {
		return strconv.Itoa(int(n))
	}
	if math.Round(n/1000) < 1000 {
		k := n / 1000
		if k >= 100 {
			return fmt.Sprintf("%dk", int(math.Round(k)))
		}
		v := math.Round(k*10) / 10
		return formatTrimFloat(v) + "k"
	}
	if n >= 1e15 {
		return fmt.Sprintf("%.1e", n)
	}
	unit := 1e6
	suffix := "M"
	if n >= 1e12 {
		unit = 1e12
		suffix = "T"
	} else if n >= 1e9 {
		unit = 1e9
		suffix = "B"
	}
	val := n / unit
	if val >= 100 {
		return fmt.Sprintf("%d%s", int(math.Round(val)), suffix)
	}
	return formatTrimFloat(math.Round(val*10)/10) + suffix
}

func formatTrimFloat(v float64) string {
	if v == math.Trunc(v) {
		return strconv.Itoa(int(v))
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func FormatFocusedContextTokens(percent, rate, contextWindow *float64) string {
	return fmt.Sprintf("%s/%s tokens · ↑↓%s", FormatPercent(percent), FormatCompactTokenCount(contextWindow), FormatCompactTokenCount(rate))
}

func FormatFocusedContextResources(percent *float64, estimated bool, mcpCount int) string {
	tilde := ""
	if estimated && percent != nil {
		tilde = "~"
	}
	parts := []string{fmt.Sprintf("ctx %s%s", tilde, FormatPercent(percent))}
	if mcpCount > 0 {
		parts = append(parts, fmt.Sprintf("%d mcp", mcpCount))
	}
	return strings.Join(parts, " · ")
}

type FooterVis struct {
	ShowBranch   bool
	ShowModel    bool
	ShowThinking bool
	ShowTokens   bool
}

func FooterVisibility(width int) FooterVis {
	return FooterVis{
		ShowBranch:   width >= 42,
		ShowModel:    width >= 66,
		ShowThinking: width >= 80,
		ShowTokens:   width >= 110,
	}
}

func MaxSidebarWidth(totalWidth int) int {
	return max(0, totalWidth-SidebarMainMinWidth)
}

func ClampSidebarColumns(totalWidth, columns int) int {
	if totalWidth < SidebarMinTerminalWidth {
		return 0
	}
	return max(SidebarMinWidth, min(MaxSidebarWidth(totalWidth), columns))
}

func WorkspaceColumnWidth(totalWidth int, preferredPercent *int) int {
	if preferredPercent != nil {
		if *preferredPercent == SidebarHidden {
			return 0
		}
		if *preferredPercent == SidebarPercentNarrow {
			return ClampSidebarColumns(totalWidth, SidebarMinWidth)
		}
		return ClampSidebarColumns(totalWidth, (totalWidth*(*preferredPercent))/100)
	}
	return ClampSidebarColumns(totalWidth, min(SidebarDefaultMaxWidth, int(float64(totalWidth)*SidebarDefaultRatio)))
}

func DashboardColumnWidth(totalWidth, rows int, preferred *int) int {
	if totalWidth < 100 || rows < 30 {
		return 0
	}
	return WorkspaceColumnWidth(totalWidth, preferred)
}

func ParseSidebarWidthArg(raw string) (percent *int, ok bool) {
	v := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), "%")
	switch v {
	case "default":
		return nil, true
	case "narrow":
		p := SidebarPercentNarrow
		return &p, true
	case "medium":
		p := SidebarPercentMedium
		return &p, true
	case "wide":
		p := SidebarPercentWide
		return &p, true
	}
	if v == "" {
		return nil, false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return nil, false
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > SidebarPercentMax {
		return nil, false
	}
	return &n, true
}

func WidthMessage(percent *int) string {
	if percent == nil {
		return "Sidebar width reset to default"
	}
	if *percent == SidebarPercentNarrow {
		return "Sidebar width set to minimum"
	}
	return fmt.Sprintf("Sidebar width set to %d%%", *percent)
}

func ParseMessageLengthArg(raw string) (value *int, all bool, ok bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "default":
		return nil, false, true
	case "all", "unlimited":
		return nil, true, true
	}
	if v == "" {
		return nil, false, false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return nil, false, false
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < MessageLengthMin || n > MessageLengthMax {
		return nil, false, false
	}
	return &n, false, true
}

func MessageLengthMessage(value *int, all bool) string {
	if all {
		return "Message length set to all"
	}
	if value == nil {
		return "Message length reset to default"
	}
	return fmt.Sprintf("Message length set to %d", *value)
}

func WithCurrent(label string, current bool) string {
	if current {
		return label + " (current)"
	}
	return label
}

func WithoutCurrent(label string) string {
	return strings.TrimSuffix(label, " (current)")
}

type SlateParsedArgs struct {
	OK               bool
	Kind             string
	Surfaces         []string
	HasSurfaces      bool
	Density          string
	Footer           string
	Progress         string
	Width            *int
	HasWidth         bool
	BoolVal          *bool
	MessageLength    *int
	MessageLengthAll bool
}

func ParseSlateArgs(raw string) SlateParsedArgs {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	if len(words) == 0 {
		return SlateParsedArgs{OK: true, Kind: "menu"}
	}
	head := words[0]
	tail := ""
	if len(words) > 1 {
		tail = words[1]
	}

	switch head {
	case "diagnostics":
		if len(words) == 1 {
			return SlateParsedArgs{OK: true, Kind: "diagnostics"}
		}
		return SlateParsedArgs{}
	case "surfaces":
		if len(words) == 1 {
			return SlateParsedArgs{OK: true, Kind: "surfaces"}
		}
		if len(words) == 2 && tail == "full" {
			return SlateParsedArgs{OK: true, Kind: "surfaces", Surfaces: slices.Clone(AllSurfaces), HasSurfaces: true}
		}
		if len(words) == 2 && tail == "none" {
			return SlateParsedArgs{OK: true, Kind: "surfaces", Surfaces: []string{}, HasSurfaces: true}
		}
		if tail == "set" && len(words) > 2 {
			parsed, ok := ParseSurfaces(words[2:])
			if !ok {
				return SlateParsedArgs{}
			}
			return SlateParsedArgs{OK: true, Kind: "surfaces", Surfaces: parsed, HasSurfaces: true}
		}
		return SlateParsedArgs{}
	case "theme":
		if len(words) == 1 {
			return SlateParsedArgs{OK: true, Kind: "theme-menu"}
		}
		return SlateParsedArgs{}
	case "bug":
		if len(words) == 1 {
			return SlateParsedArgs{OK: true, Kind: "bug"}
		}
		return SlateParsedArgs{}
	}

	if len(words) > 2 {
		return SlateParsedArgs{}
	}

	switch head {
	case "density":
		if tail == "" {
			return SlateParsedArgs{OK: true, Kind: "density"}
		}
		if tail == "comfortable" || tail == "compact" {
			return SlateParsedArgs{OK: true, Kind: "density", Density: tail}
		}
		return SlateParsedArgs{}
	case "footer":
		if tail == "" {
			return SlateParsedArgs{OK: true, Kind: "footer"}
		}
		if tail == "standard" || tail == "minimal" {
			return SlateParsedArgs{OK: true, Kind: "footer", Footer: tail}
		}
		return SlateParsedArgs{}
	case "width":
		if tail == "" {
			return SlateParsedArgs{OK: true, Kind: "width-menu"}
		}
		p, ok := ParseSidebarWidthArg(tail)
		if !ok {
			return SlateParsedArgs{}
		}
		return SlateParsedArgs{OK: true, Kind: "width", Width: p, HasWidth: true}
	case "focused", "pid", "effort-border":
		if tail == "" {
			return SlateParsedArgs{OK: true, Kind: head}
		}
		if tail == "on" || tail == "off" {
			b := tail == "on"
			return SlateParsedArgs{OK: true, Kind: head, BoolVal: &b}
		}
		return SlateParsedArgs{}
	case "progress":
		if tail == "" {
			return SlateParsedArgs{OK: true, Kind: "progress"}
		}
		if IsProgressStyle(tail) {
			return SlateParsedArgs{OK: true, Kind: "progress", Progress: tail}
		}
		return SlateParsedArgs{}
	case "message-length":
		if tail == "" {
			return SlateParsedArgs{OK: true, Kind: "message-length-menu"}
		}
		val, all, ok := ParseMessageLengthArg(tail)
		if !ok {
			return SlateParsedArgs{}
		}
		return SlateParsedArgs{OK: true, Kind: "message-length", MessageLength: val, MessageLengthAll: all}
	}
	return SlateParsedArgs{}
}

func ParseLogoArgs(raw string) (value string, ok bool) {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	if len(words) == 0 {
		return "", true
	}
	if len(words) == 1 && slices.Contains(LogoStyles, words[0]) {
		return words[0], true
	}
	return "", false
}

var slateCompletions = []string{
	"diagnostics",
	"surfaces",
	"surfaces set",
	"surfaces set header",
	"surfaces set footer",
	"surfaces set editor",
	"surfaces set sidebar",
	"surfaces set tool-cards",
	"surfaces set transcript",
	"surfaces full",
	"surfaces none",
	"density",
	"density comfortable",
	"density compact",
	"footer",
	"footer standard",
	"footer minimal",
	"width",
	"width default",
	"width narrow",
	"width medium",
	"width wide",
	"focused",
	"focused on",
	"focused off",
	"pid",
	"pid on",
	"pid off",
	"effort-border",
	"effort-border on",
	"effort-border off",
	"progress",
	"progress waves",
	"progress dna-helix",
	"progress snake",
	"progress cylon-scanner",
	"message-length",
	"message-length default",
	"message-length all",
	"theme",
	"bug",
}

func SlateArgumentCompletions(prefix string) []string {
	norm := strings.ToLower(strings.TrimLeft(prefix, " \t"))
	var candidates []string
	if strings.HasPrefix(norm, "surfaces set ") {
		rest := norm[len("surfaces set "):]
		lastSpace := strings.LastIndexAny(rest, " \t")
		if lastSpace >= 0 {
			head := norm[:len("surfaces set ")+lastSpace+1]
			used := strings.Fields(rest[:lastSpace])
			for _, name := range AllSurfaces {
				if !slices.Contains(used, name) {
					candidates = append(candidates, head+name)
				}
			}
		} else {
			candidates = slateCompletions
		}
	} else {
		candidates = slateCompletions
	}
	var out []string
	for _, c := range candidates {
		if strings.HasPrefix(c, norm) {
			out = append(out, c)
		}
	}
	return out
}

func LogoArgumentCompletions(prefix string) []string {
	norm := strings.ToLower(strings.TrimLeft(prefix, " \t"))
	var out []string
	for _, s := range LogoStyles {
		if strings.HasPrefix(s, norm) {
			out = append(out, s)
		}
	}
	return out
}

func SidebarDuration(ms *int64) string {
	if ms == nil {
		return "—"
	}
	secs := *ms / 1000
	if secs < 0 {
		secs = 0
	}
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	if secs < 3600 {
		return fmt.Sprintf("%dm %ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%dh %dm", secs/3600, (secs%3600)/60)
}

func SidebarCost(cost *float64) string {
	if cost == nil || math.IsNaN(*cost) || math.IsInf(*cost, 0) || *cost < 0 {
		return "—"
	}
	c := *cost
	if c < 1_000_000 {
		return fmt.Sprintf("$%.2f", c)
	}
	if c >= 1e15 {
		return fmt.Sprintf("$%.1e", c)
	}
	unit := 1e6
	suffix := "M"
	if c >= 1e12 {
		unit = 1e12
		suffix = "T"
	} else if c >= 1e9 {
		unit = 1e9
		suffix = "B"
	}
	return fmt.Sprintf("$%.1f%s", c/unit, suffix)
}

func SidebarText(s string, maxLen int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if maxLen > 0 && len([]rune(s)) > maxLen {
		rs := []rune(s)
		return string(rs[:maxLen])
	}
	return s
}
