package pislate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	SlateVersion         = "0.4.2"
	SurfaceConfigVersion = 1
	SlateIssuesURL       = "https://github.com/GaganSD/coding-agent-toolkit/issues"
	SlateNativeTheme     = "system"
	SlateDefaultTheme    = "tokyo-night"
	SlateUsage           = "Usage: /slate diagnostics | surfaces [set <names...>|full|none] | density [comfortable|compact] | footer [standard|minimal] | width [default|narrow|medium|wide|<percent>] | focused [on|off] | pid [on|off] | effort-border [on|off] | progress [waves|dna-helix|snake|cylon-scanner] | message-length [default|all|<count>] | theme | bug"
	LogoUsage            = "Usage: /logo [original|minimal]"
)

// AllSurfaces is the closed set of independent surfaces pi-slate can own.
var AllSurfaces = []string{"header", "footer", "editor", "sidebar", "tool-cards", "transcript"}

// FreshSurfaces is the default surface selection on a fresh install.
var FreshSurfaces = []string{"editor", "sidebar", "tool-cards"}

// ProgressStyles are the four composer working indicators in picker order.
var ProgressStyles = []string{"waves", "dna-helix", "snake", "cylon-scanner"}

var ProgressLabels = map[string]string{
	"waves":         "Waves",
	"dna-helix":     "DNA helix",
	"snake":         "Snake",
	"cylon-scanner": "Cylon scanner",
}

// LogoStyles are the header logo mark variants.
var LogoStyles = []string{"original", "minimal"}

type SidebarFolds struct {
	MCP     bool `json:"mcp"`
	Skills  bool `json:"skills"`
	Prompts bool `json:"prompts"`
}

type ModelDisplay struct {
	StripPrefixes   []string          `json:"stripPrefixes,omitempty"`
	ProviderAliases map[string]string `json:"providerAliases,omitempty"`
	ProviderSuffix  bool              `json:"providerSuffix,omitempty"`
}

type SlateConfig struct {
	Version           int
	Surfaces          []string
	ComposerMetadata  string // "standard" | "minimal"
	Density           string // "comfortable" | "compact"
	SidebarPercent    *int
	Focused           bool
	MessageLength     *int // nil = default (100), -1 = "all"
	MessageLengthAll  bool
	ModelDisplay      *ModelDisplay
	ShowPID           bool
	EffortBorderColor bool
	Logo              string // "minimal" | "original"
	Progress          string // "waves" | "dna-helix" | "snake" | "cylon-scanner"
	ToolStyle         string // "" (claudecode) | "default"
	Shortcuts         map[string]any
	SidebarSections   SidebarFolds
}

type ParsedConfig struct {
	Config SlateConfig
	Raw    map[string]any
	Error  string
}

func IsValidSurface(s string) bool {
	return slices.Contains(AllSurfaces, s)
}

func ParseSurfaces(values []string) ([]string, bool) {
	for _, v := range values {
		if !IsValidSurface(v) {
			return nil, false
		}
	}
	out := make([]string, 0, len(values))
	for _, s := range AllSurfaces {
		if slices.Contains(values, s) {
			out = append(out, s)
		}
	}
	return out, true
}

func HasSurface(surfaces []string, target string) bool {
	return slices.Contains(surfaces, target)
}

func FormatSurfaces(surfaces []string) string {
	if len(surfaces) == 0 {
		return "none"
	}
	return strings.Join(surfaces, " ")
}

func IsProgressStyle(s string) bool {
	return slices.Contains(ProgressStyles, s)
}

func defaultFreshConfig() ParsedConfig {
	raw := map[string]any{
		"version":          SurfaceConfigVersion,
		"surfaces":         toAnySlice(FreshSurfaces),
		"composerMetadata": "standard",
		"focused":          true,
	}
	return ParsedConfig{
		Raw: raw,
		Config: SlateConfig{
			Version:          SurfaceConfigVersion,
			Surfaces:         slices.Clone(FreshSurfaces),
			ComposerMetadata: "standard",
			Density:          "comfortable",
			Focused:          true,
			Logo:             "minimal",
			Progress:         "waves",
		},
	}
}

func toAnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// ParseConfig parses pi-slate.json text. A nil pointer means ENOENT (fresh install defaults).
func ParseConfig(text *string) ParsedConfig {
	if text == nil {
		return defaultFreshConfig()
	}
	fail := func(msg string) ParsedConfig {
		return ParsedConfig{
			Raw: map[string]any{
				"version":          SurfaceConfigVersion,
				"surfaces":         []any{},
				"composerMetadata": "standard",
			},
			Config: SlateConfig{
				Version:          SurfaceConfigVersion,
				Surfaces:         nil,
				ComposerMetadata: "standard",
				Density:          "comfortable",
				Focused:          true,
				Logo:             "minimal",
				Progress:         "waves",
			},
			Error: fmt.Sprintf("Slate surfaces unavailable: %s. Settings file preserved; repair pi-slate.json and /reload.", msg),
		}
	}

	var decoded any
	if err := json.Unmarshal([]byte(*text), &decoded); err != nil {
		return fail(err.Error())
	}
	raw, ok := decoded.(map[string]any)
	if !ok || raw == nil {
		return fail("expected a settings object")
	}

	if v, exists := raw["version"]; exists && v != nil {
		num, ok := v.(float64)
		if !ok || num != SurfaceConfigVersion {
			return fail("unsupported version")
		}
	}

	var surfaces []string
	if rawSurfaces, exists := raw["surfaces"]; !exists || rawSurfaces == nil {
		surfaces = slices.Clone(AllSurfaces)
	} else {
		arr, ok := rawSurfaces.([]any)
		if !ok {
			return fail("unknown surface or invalid surfaces array")
		}
		strs := make([]string, 0, len(arr))
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return fail("unknown surface or invalid surfaces array")
			}
			strs = append(strs, s)
		}
		parsed, ok := ParseSurfaces(strs)
		if !ok {
			return fail("unknown surface or invalid surfaces array")
		}
		surfaces = parsed
	}

	meta := "standard"
	if m, ok := raw["composerMetadata"].(string); ok {
		if m == "minimal" {
			meta = "minimal"
		}
	} else if f, ok := raw["footer"].(string); ok && f == "minimal" {
		meta = "minimal"
	}

	density := "comfortable"
	if d, ok := raw["density"].(string); ok && d == "compact" {
		density = "compact"
	}

	cfg := SlateConfig{
		Version:           SurfaceConfigVersion,
		Surfaces:          surfaces,
		ComposerMetadata:  meta,
		Density:           density,
		Focused:           raw["focused"] != false,
		ShowPID:           raw["showPid"] == true,
		EffortBorderColor: raw["effortBorderColor"] == true,
		Logo:              "minimal",
		Progress:          "waves",
	}

	if sp, ok := parseSidebarPercentAny(raw["sidebarPercent"]); ok {
		cfg.SidebarPercent = &sp
	}
	if ml := raw["messageLength"]; ml == "all" {
		cfg.MessageLengthAll = true
	} else if n, ok := parseMessageLengthAny(ml); ok {
		cfg.MessageLength = &n
	}
	if md := parseModelDisplay(raw["modelDisplay"]); md != nil {
		cfg.ModelDisplay = md
	}
	if logo, ok := raw["logo"].(string); ok && (logo == "original" || logo == "minimal") {
		cfg.Logo = logo
	}
	if ts, ok := raw["toolStyle"].(string); ok && ts == "default" {
		cfg.ToolStyle = "default"
	}
	if prog, ok := raw["progress"].(string); ok && IsProgressStyle(prog) {
		cfg.Progress = prog
	}
	if sc, ok := raw["shortcuts"].(map[string]any); ok {
		cfg.Shortcuts = sc
	}
	if folds, ok := raw["sidebarSections"].(map[string]any); ok {
		cfg.SidebarSections = SidebarFolds{
			MCP:     folds["mcp"] == true,
			Skills:  folds["skills"] == true,
			Prompts: folds["prompts"] == true,
		}
	}

	return ParsedConfig{Config: cfg, Raw: raw}
}

func parseSidebarPercentAny(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	n := int(f + 0.5)
	if f < 0 {
		return 0, false
	}
	if n < 0 || n > SidebarPercentMax {
		return 0, false
	}
	return n, true
}

func parseMessageLengthAny(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 {
		return 0, false
	}
	n := int(f + 0.5)
	if n < MessageLengthMin || n > MessageLengthMax {
		return 0, false
	}
	return n, true
}

func parseModelDisplay(v any) *ModelDisplay {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	md := &ModelDisplay{}
	if arr, ok := m["stripPrefixes"].([]any); ok {
		for _, item := range arr {
			if s, ok := item.(string); ok && s != "" {
				md.StripPrefixes = append(md.StripPrefixes, s)
			}
		}
	}
	if aliases, ok := m["providerAliases"].(map[string]any); ok {
		for k, val := range aliases {
			if s, ok := val.(string); ok && s != "" {
				if md.ProviderAliases == nil {
					md.ProviderAliases = map[string]string{}
				}
				md.ProviderAliases[k] = s
			}
		}
	}
	if suffix, ok := m["providerSuffix"].(bool); ok && suffix {
		md.ProviderSuffix = true
	}
	if len(md.StripPrefixes) == 0 && len(md.ProviderAliases) == 0 && !md.ProviderSuffix {
		return nil
	}
	return md
}

// LoadConfig reads pi-slate.json from configPath; ENOENT yields fresh defaults.
func LoadConfig(configPath string) ParsedConfig {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ParseConfig(nil)
		}
		empty := ""
		return ParseConfig(&empty)
	}
	s := string(data)
	return ParseConfig(&s)
}

// SaveConfigPatch atomically merges patch into pi-slate.json while preserving
// unknown keys and mirroring composerMetadata <-> footer.
func SaveConfigPatch(configPath string, patch map[string]any) (SlateConfig, string, error) {
	latest := LoadConfig(configPath)
	if latest.Error != "" {
		return latest.Config, latest.Error, nil
	}
	merged := make(map[string]any, len(latest.Raw)+len(patch)+2)
	for k, v := range latest.Raw {
		merged[k] = v
	}
	for k, v := range patch {
		if v == nil {
			delete(merged, k)
		} else {
			merged[k] = v
		}
	}
	merged["version"] = SurfaceConfigVersion
	if m, ok := merged["composerMetadata"]; ok && m != nil {
		val := "standard"
		if m == "minimal" {
			val = "minimal"
		}
		merged["composerMetadata"] = val
		merged["footer"] = val
	} else if f, ok := merged["footer"]; ok && f != nil {
		val := "standard"
		if f == "minimal" {
			val = "minimal"
		}
		merged["composerMetadata"] = val
		merged["footer"] = val
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return latest.Config, "", err
	}
	rawJSON, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return latest.Config, "", err
	}
	rawJSON = append(rawJSON, '\n')
	tmp := fmt.Sprintf("%s.%d.tmp", configPath, os.Getpid())
	if err := os.WriteFile(tmp, rawJSON, 0o644); err != nil {
		return latest.Config, "", err
	}
	if err := os.Rename(tmp, configPath); err != nil {
		_ = os.Remove(tmp)
		return latest.Config, "", err
	}
	s := string(rawJSON)
	reloaded := ParseConfig(&s)
	return reloaded.Config, reloaded.Error, nil
}
