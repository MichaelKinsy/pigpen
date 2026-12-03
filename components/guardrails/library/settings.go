package guardrails

// The settings command's sections, one dialog per section (commands/settings).
// The panel layout is PiG-native; the field ids, labels, values and the
// onSettingChange rules are the upstream ones.

import (
	"encoding/json"
	"strconv"
	"strings"
)

// SettingSection is one section of the settings command.
type SettingSection struct {
	Label string
	Items []SettingItem
}

// SettingItem is one editable setting. Values is empty for an item that opens a
// submenu instead of cycling a value.
type SettingItem struct {
	ID           string
	Label        string
	Description  string
	CurrentValue string
	Values       []string
}

var featureUI = []struct{ Key, Label, Description string }{
	{"policies", "Policies", "Block or limit file access using named policy rules"},
	{"permissionGate", "Permission gate", "Prompt for confirmation on dangerous commands (rm -rf, sudo, etc.)"},
	{"pathAccess", "Path access", "Restrict tool access to the current working directory"},
}

var (
	delegationTimeoutsMs = []string{"5000", "10000", "20000", "30000"}
	inputGuardMsOptions  = []string{"0", "500", "1000", "2000"}
)

// SettingsSections is the sections one scope's tab shows.
func SettingsSections(scoped Config, resolved ResolvedConfig, scope string, loadedFeatures map[string]bool) []SettingSection {
	featureItems := []SettingItem{}
	for _, feature := range featureUI {
		if feature.Key == "policies" {
			continue
		}
		scopedValue, hasScoped := nested(scoped, "features")[feature.Key]
		loaded := true
		if loadedFeatures != nil {
			loaded = loadedFeatures[feature.Key]
		}
		description := feature.Description
		currentValue := "unavailable"
		values := []string{}
		if loaded {
			if !hasScoped {
				currentValue = "inherited: " + enabledWord(resolved.Features[feature.Key])
			} else {
				on, _ := scopedValue.(bool)
				currentValue = enabledWord(on)
			}
			values = []string{"enabled", "disabled"}
		} else {
			description += " (Not loaded by Pi)"
		}
		featureItems = append(featureItems, SettingItem{
			ID:           "features." + feature.Key,
			Label:        feature.Label,
			Description:  description,
			CurrentValue: currentValue,
			Values:       values,
		})
	}
	if scope == "global" {
		onboarding, _ := nested(scoped, "onboarding")["completed"].(bool)
		currentValue := "pending"
		if onboarding {
			currentValue = "completed"
		}
		featureItems = append(featureItems, SettingItem{
			ID:           "onboarding.completed",
			Label:        "Onboarding status",
			Description:  "Reset to pending to re-run onboarding (takes effect after reload)",
			CurrentValue: currentValue,
			Values:       []string{"completed", "pending"},
		})
	}

	rules := policyRules(scoped)
	policyItems := []SettingItem{{
		ID:           "features.policies",
		Label:        "  Enabled",
		Description:  featureDescription("policies"),
		CurrentValue: inheritedOr(nested(scoped, "features")["policies"], resolved.Features["policies"]),
		Values:       []string{"enabled", "disabled"},
	}}
	for index, rule := range rules {
		label := rule.Name
		if strings.TrimSpace(label) == "" {
			label = rule.ID
		}
		if label == "" {
			label = "Policy " + strconv.Itoa(index+1)
		}
		description := strings.TrimSpace(rule.Description)
		if description == "" {
			description = "No description"
		}
		state := "enabled"
		if rule.Enabled != nil && !*rule.Enabled {
			state = "disabled"
		}
		policyItems = append(policyItems, SettingItem{
			ID:           "policies.rules." + strconv.Itoa(index),
			Label:        "  " + label,
			Description:  description,
			CurrentValue: rule.Protection + ", " + state,
		})
	}
	policyItems = append(policyItems, SettingItem{
		ID:          "policies.addRule",
		Label:       "  + Add policy",
		Description: "Open wizard to create policy",
	})

	pathAccess := nested(scoped, "pathAccess")
	permissionGate := nested(scoped, "permissionGate")
	delegation := nested(scoped, "delegation")
	prompts := nested(scoped, "prompts")

	return []SettingSection{
		{Label: "Features", Items: featureItems},
		{Label: "Policies (" + strconv.Itoa(len(rules)) + ")", Items: policyItems},
		{Label: "Path Access", Items: []SettingItem{
			{
				ID:           "pathAccess.mode",
				Label:        "Mode",
				Description:  "allow: no restrictions, ask: prompt for outside paths, block: deny all outside paths",
				CurrentValue: scopedOr(pathAccess["mode"], "inherited: "+resolved.PathAccess.Mode),
				Values:       []string{"allow", "ask", "block"},
			},
			{
				ID:           "pathAccess.applyTo",
				Label:        "Applies to",
				Description:  "all: gate reads and writes outside cwd, write: gate writes only (reads pass freely; bash is still gated)",
				CurrentValue: scopedOr(pathAccess["applyTo"], "inherited: "+resolved.PathAccess.ApplyTo),
				Values:       []string{"all", "write"},
			},
			{
				ID:           "pathAccess.allowedPaths",
				Label:        "Allowed paths",
				Description:  "Paths always allowed outside cwd. Each entry is { kind, path }: file matches exactly, directory matches the tree. Supports ~/",
				CurrentValue: itemCount(pathAccess["allowedPaths"]),
			},
			{
				ID:           "pathAccess.alwaysScope",
				Label:        "Always-grant scope",
				Description:  "Where 'Allow … always' grants are saved. local: this project only, global: every project",
				CurrentValue: scopedOr(pathAccess["alwaysScope"], "inherited: "+resolved.PathAccess.AlwaysScope),
				Values:       []string{"local", "global"},
			},
		}},
		{Label: "Delegation", Items: []SettingItem{{
			ID:           "delegation.timeoutMs",
			Label:        "Decision timeout (ms)",
			Description:  "How long delegates get to decide before the action escalates to you",
			CurrentValue: scopedNumber(delegation["timeoutMs"], resolved.Delegation.TimeoutMs),
			Values:       delegationTimeoutsMs,
		}}},
		{Label: "Prompts", Items: []SettingItem{{
			ID:           "prompts.inputGuardMs",
			Label:        "Input guard (ms)",
			Description:  "How long input must be quiet before a prompt accepts an answer (0 disables)",
			CurrentValue: scopedNumber(prompts["inputGuardMs"], resolved.Prompts.InputGuardMs),
			Values:       inputGuardMsOptions,
		}}},
		{Label: "Permission Gate", Items: []SettingItem{
			{
				ID:           "permissionGate.requireConfirmation",
				Label:        "Require confirmation",
				Description:  "Show confirmation dialog for dangerous commands (if off, just warns)",
				CurrentValue: inheritedOnOff(permissionGate["requireConfirmation"], resolved.PermissionGate.RequireConfirmation),
				Values:       []string{"on", "off"},
			},
			{
				ID:           "permissionGate.patterns",
				Label:        "Dangerous patterns",
				Description:  "Command patterns that trigger the permission gate",
				CurrentValue: itemCount(permissionGate["patterns"]),
			},
			{
				ID:           "permissionGate.allowedPatterns",
				Label:        "Allowed commands",
				Description:  "Patterns that bypass the permission gate entirely",
				CurrentValue: itemCount(permissionGate["allowedPatterns"]),
			},
			{
				ID:           "permissionGate.autoDenyPatterns",
				Label:        "Auto-deny patterns",
				Description:  "Patterns that block commands immediately without dialog",
				CurrentValue: itemCount(permissionGate["autoDenyPatterns"]),
			},
		}},
	}
}

// ApplySettingChange is the panel's onSettingChange: nil means "keep the draft
// unchanged", which is how upstream rejects an out-of-range number.
func ApplySettingChange(config Config, id string, newValue string) Config {
	updated := cloneConfigDeep(config)
	if updated == nil {
		updated = Config{}
	}

	if strings.HasPrefix(id, "features.") {
		features := nested(updated, "features")
		features[strings.TrimPrefix(id, "features.")] = newValue == "enabled"
		updated["features"] = features
		return updated
	}

	switch id {
	case "delegation.timeoutMs":
		ms, err := strconv.ParseFloat(newValue, 64)
		if err != nil || ms <= 0 {
			return nil
		}
		delegation := nested(updated, "delegation")
		delegation["timeoutMs"] = ms
		updated["delegation"] = delegation
		return updated
	case "prompts.inputGuardMs":
		ms, err := strconv.ParseFloat(newValue, 64)
		if err != nil || ms < 0 {
			return nil
		}
		prompts := nested(updated, "prompts")
		prompts["inputGuardMs"] = ms
		updated["prompts"] = prompts
		return updated
	case "permissionGate.requireConfirmation":
		gate := nested(updated, "permissionGate")
		gate["requireConfirmation"] = newValue == "on"
		updated["permissionGate"] = gate
		return updated
	case "onboarding.completed":
		onboarding := nested(updated, "onboarding")
		completed := newValue == "completed"
		onboarding["completed"] = completed
		if completed {
			if _, ok := onboarding["completedAt"]; !ok {
				onboarding["completedAt"] = isoNow()
			}
		} else {
			delete(onboarding, "completedAt")
			delete(onboarding, "version")
		}
		updated["onboarding"] = onboarding
		return updated
	}
	return nil
}

// runSettingsSections is the PiG-native settings command: a section list, then
// one value pick per item.
func runSettingsSections(loader *ConfigLoader, ui CommandUI) error {
	scope := "global"
	sections := SettingsSections(loader.RawConfig(scope), loader.Config(), scope, nil)

	labels := make([]string, len(sections))
	for i, section := range sections {
		labels[i] = section.Label
	}
	chosen, ok, err := ui.Select("Guardrails Settings", labels)
	if err != nil || !ok {
		return err
	}
	index := optionIndex(labels, chosen)
	if index < 0 {
		return nil
	}

	items := sections[index].Items
	itemLabels := make([]string, 0, len(items))
	for _, item := range items {
		itemLabels = append(itemLabels, item.Label+" — "+item.CurrentValue)
	}
	if len(itemLabels) == 0 {
		return nil
	}
	picked, ok, err := ui.Select(sections[index].Label, itemLabels)
	if err != nil || !ok {
		return err
	}
	item := items[optionIndex(itemLabels, picked)]
	if len(item.Values) == 0 {
		return nil
	}
	value, ok, err := ui.Select(item.Label, item.Values)
	if err != nil || !ok {
		return err
	}
	updated := ApplySettingChange(loader.RawConfig(scope), item.ID, value)
	if updated == nil {
		return nil
	}
	return loader.Save(scope, updated)
}

func enabledWord(on bool) string {
	if on {
		return "enabled"
	}
	return "disabled"
}

func featureDescription(key string) string {
	for _, feature := range featureUI {
		if feature.Key == key {
			return feature.Description
		}
	}
	return ""
}

// inheritedOr renders a scoped value, or "inherited: <resolved>" when absent.
func inheritedOr(scoped any, resolved bool) string {
	if on, ok := scoped.(bool); ok {
		return enabledWord(on)
	}
	return "inherited: " + enabledWord(resolved)
}

func inheritedOnOff(scoped any, resolved bool) string {
	word := "off"
	if resolved {
		word = "on"
	}
	if on, ok := scoped.(bool); ok {
		if on {
			return "on"
		}
		return "off"
	}
	return "inherited: " + word
}

func scopedOr(scoped any, fallback string) string {
	if text, ok := scoped.(string); ok {
		return text
	}
	return fallback
}

func scopedNumber(scoped any, resolved int) string {
	if _, ok := scoped.(float64); ok {
		return trimFloat(scoped)
	}
	return "inherited: " + strconv.Itoa(resolved)
}

func trimFloat(value any) string {
	n, _ := value.(float64)
	return strconv.FormatFloat(n, 'f', -1, 64)
}

func itemCount(value any) string {
	list, _ := value.([]any)
	return strconv.Itoa(len(list)) + " items"
}

// decodePolicyRule reads one raw policy rule object.
func decodePolicyRule(value any) (PolicyRule, bool) {
	body, err := json.Marshal(value)
	if err != nil {
		return PolicyRule{}, false
	}
	var rule PolicyRule
	if err := json.Unmarshal(body, &rule); err != nil {
		return PolicyRule{}, false
	}
	return rule, true
}

// decodePatternConfig reads one raw pattern object.
func decodePatternConfig(value any) (PatternConfig, bool) {
	body, err := json.Marshal(value)
	if err != nil {
		return PatternConfig{}, false
	}
	var pattern PatternConfig
	if err := json.Unmarshal(body, &pattern); err != nil {
		return PatternConfig{}, false
	}
	return pattern, true
}

// cloneValue deep-copies a JSON-shaped value.
func cloneValue(value any) any {
	body, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var out any
	if err := json.Unmarshal(body, &out); err != nil {
		return value
	}
	return out
}
