package guardrails

import (
	"sort"
	"strings"
)

// The guardrails extension's commands: onboarding, settings and examples
// (extensions/guardrails/commands/*). Their UI is PiG-native — a sequence of
// dialogs instead of upstream's @aliou/pi-utils-settings wizard and settings
// panel — so the behaviour the commands own (which scope is written, what the
// untrusted notice says, what a preset adds) is ported and the panel layout is
// not.
//
// ponytail: the panel layout, the fuzzy selectors and the detail editors are
// skipped; add them only if a scenario needs the layout itself.

// CommandUI is what a guardrails command needs from its host.
type CommandUI interface {
	HasUI() bool
	Select(title string, options []string) (string, bool, error)
	Notify(message, level string)
}

// OnboardingResult is what the onboarding wizard reports (onboarding-types.ts).
type OnboardingResult struct {
	Completed            bool
	ApplyBuiltinDefaults *bool
	PathAccessEnabled    *bool
}

// Onboarding texts, verbatim from the upstream steps.
const (
	onboardingIntro = "Welcome to Guardrails\n\n" +
		"Guardrails helps prevent accidental exposure of secrets and risky actions.\n\n" +
		"It gives you two protections:\n" +
		"- Policies: file access rules (`noAccess` or `readOnly`)\n" +
		"- Permission gate: confirmation before dangerous commands run\n\n" +
		"You are choosing the starting defaults now. You can change them later in `/guardrails:settings`."

	onboardingDefaultsTitle = "Pick how much built-in protection to start with."
	onboardingPathTitle     = "Restrict access to your project directory?"

	onboardingDefaultsRecommended = "Recommended defaults"
	onboardingDefaultsMinimal     = "Minimal setup"
	onboardingPathAsk             = "Ask before accessing outside files"
	onboardingPathNone            = "No restrictions"
)

// IsOnboardingPending reports whether the global config still needs a run.
func IsOnboardingPending(config Config) bool {
	if config == nil {
		return true
	}
	onboarding, _ := config["onboarding"].(map[string]any)
	if onboarding == nil {
		return true
	}
	completed, _ := onboarding["completed"].(bool)
	return !completed
}

// BuildOnboardedConfig is the config a completed run writes.
func BuildOnboardedConfig(applyBuiltinDefaults bool, pathAccessEnabled *bool, completedAt string) Config {
	config := Config{
		"version":              PackageVersion,
		"applyBuiltinDefaults": applyBuiltinDefaults,
		"onboarding": map[string]any{
			"completed":   true,
			"completedAt": completedAt,
			"version":     PackageVersion,
		},
	}
	if pathAccessEnabled != nil && *pathAccessEnabled {
		config["features"] = map[string]any{"pathAccess": true}
		config["pathAccess"] = map[string]any{
			"mode":         "ask",
			"allowedPaths": cloneValue(nested(defaultConfig(), "pathAccess")["allowedPaths"]),
		}
	}
	return config
}

// MergeOnboardingConfig overlays a completed run onto the existing global config,
// leaving every key the run does not own alone.
func MergeOnboardingConfig(base Config, applyBuiltinDefaults bool, pathAccessEnabled *bool, completedAt string) Config {
	next := cloneConfigDeep(base)
	if next == nil {
		next = Config{}
	}
	onboarded := BuildOnboardedConfig(applyBuiltinDefaults, pathAccessEnabled, completedAt)

	next["applyBuiltinDefaults"] = onboarded["applyBuiltinDefaults"]
	next["version"] = onboarded["version"]
	next["onboarding"] = onboarded["onboarding"]
	if features, ok := onboarded["features"].(map[string]any); ok {
		merged, _ := next["features"].(map[string]any)
		if merged == nil {
			merged = map[string]any{}
		}
		for key, value := range features {
			merged[key] = value
		}
		next["features"] = merged
	}
	if pathAccess, ok := onboarded["pathAccess"].(map[string]any); ok {
		next["pathAccess"] = pathAccess
	}
	return next
}

// RunOnboarding runs the onboarding command: four dialogs, then the global save.
func RunOnboarding(loader *ConfigLoader, ui CommandUI) error {
	if !ui.HasUI() {
		return nil
	}
	global := loader.RawConfig("global")
	if !IsOnboardingPending(global) {
		ui.Notify("[Guardrails] onboarding already completed. Use /guardrails:settings to update behavior.", "info")
		return nil
	}

	result, err := runOnboardingDialogs(ui)
	if err != nil {
		return err
	}
	if !result.Completed || result.ApplyBuiltinDefaults == nil {
		ui.Notify("[Guardrails] onboarding cancelled.", "warning")
		return nil
	}

	merged := MergeOnboardingConfig(global, *result.ApplyBuiltinDefaults, result.PathAccessEnabled, isoNow())
	if err := loader.Save("global", merged); err != nil {
		return err
	}
	ui.Notify("[Guardrails] onboarding completed.", "info")
	return nil
}

// runOnboardingDialogs walks the wizard's four steps as dialogs, keeping the
// upstream step titles and options.
func runOnboardingDialogs(ui CommandUI) (OnboardingResult, error) {
	cancelled := OnboardingResult{}

	if _, ok, err := ui.Select(onboardingIntro, []string{"Continue"}); err != nil || !ok {
		return cancelled, err
	}

	defaults, ok, err := ui.Select(onboardingDefaultsTitle, []string{
		onboardingDefaultsRecommended,
		onboardingDefaultsMinimal,
	})
	if err != nil || !ok {
		return cancelled, err
	}
	applyBuiltinDefaults := defaults == onboardingDefaultsRecommended

	pathAccess, ok, err := ui.Select(onboardingPathTitle, []string{
		onboardingPathAsk,
		onboardingPathNone,
	})
	if err != nil || !ok {
		return cancelled, err
	}
	pathAccessEnabled := pathAccess == onboardingPathAsk

	applyBuiltinDefaultsCopy, pathAccessEnabledCopy := applyBuiltinDefaults, pathAccessEnabled
	result := OnboardingResult{
		Completed:            true,
		ApplyBuiltinDefaults: &applyBuiltinDefaultsCopy,
		PathAccessEnabled:    &pathAccessEnabledCopy,
	}
	if _, ok, err := ui.Select(onboardingRecap(result), []string{"Apply"}); err != nil || !ok {
		return cancelled, err
	}
	return result, nil
}

// onboardingRecap is the finish step's summary.
func onboardingRecap(result OnboardingResult) string {
	defaults := "You selected **Minimal setup**.\n\n" +
		"No built-in file policy defaults will be applied.\n\n" +
		"You can configure policies later with `/guardrails:settings`."
	if result.ApplyBuiltinDefaults != nil && *result.ApplyBuiltinDefaults {
		defaults = "You selected **Recommended defaults**.\n\n" +
			"Guardrails will start with built-in protection, including:\n" +
			"- secret files like `.env`, `.env.local`, `.env.production`, `.dev.vars`\n" +
			"- safe exceptions like `.env.example` and `*.sample.env`\n" +
			"- confirmation before running dangerous commands like `rm -rf`, `sudo`, `dd of=`"
	}
	pathAccess := "\n\n**Path access**: disabled. No path restrictions."
	if result.PathAccessEnabled != nil && *result.PathAccessEnabled {
		pathAccess = "\n\n**Path access**: enabled (ask mode). The agent will prompt before accessing files outside the working directory."
	}
	return defaults + pathAccess
}

// LocalScopeNotice is the lines the settings panel shows instead of the Local
// tab's fields when the project is not trusted. Nil when the tab is editable.
func LocalScopeNotice(loader *ConfigLoader) []string {
	switch loader.ProjectState() {
	case "trusted":
		return nil
	case "pending":
		return []string{"Project settings are not loaded."}
	}
	path := loader.ScopePath("local")
	ignored := "Project settings are ignored."
	if path != "" {
		ignored = "Settings in " + path + " are ignored."
	}
	return []string{
		"Project not trusted",
		ignored,
		"Use /trust and restart Pi to apply them.",
	}
}

// RunSettings opens the settings command. The port edits the same fields, one
// dialog per section, and refuses the Local scope while the project is
// untrusted.
func RunSettings(loader *ConfigLoader, ui CommandUI) error {
	if !ui.HasUI() {
		return nil
	}
	if notice := LocalScopeNotice(loader); notice != nil {
		// The untrusted project's file stays untouched: the panel only shows
		// the notice and never reaches a save.
		ui.Notify(strings.Join(notice, "\n"), "warning")
		return nil
	}
	return runSettingsSections(loader, ui)
}

// RunExamples is the examples command: pick a scope, pick presets, save.
func RunExamples(loader *ConfigLoader, ui CommandUI) error {
	if !ui.HasUI() {
		return nil
	}
	scopes := ExampleScopes(loader)
	if len(scopes) == 0 {
		ui.Notify("[Guardrails] no config scopes available.", "error")
		return nil
	}

	labels := make([]string, 0, len(scopes)+1)
	for _, scope := range scopes {
		labels = append(labels, exampleScopeLabel(scope)+" ("+exampleScopePath(loader, scope)+")")
	}
	chosen, ok, err := ui.Select(examplesWelcomeText(scopes, loader), labels)
	if err != nil || !ok {
		ui.Notify("[Guardrails] no examples applied.", "warning")
		return err
	}
	scope := scopes[optionIndex(labels, chosen)]
	if scope == "" {
		ui.Notify("[Guardrails] no examples applied.", "warning")
		return nil
	}

	example, applied, err := pickExamples(ui)
	if err != nil || !applied {
		ui.Notify("[Guardrails] no examples applied.", "warning")
		return err
	}

	base := loader.RawConfig(scope)
	updated := cloneConfigDeep(base)
	if updated == nil {
		updated = Config{}
	}
	for _, rule := range example.policies {
		updated = AppendPolicyRule(updated, rule)
	}
	for _, pattern := range example.patterns {
		updated = AppendDangerousPattern(updated, pattern)
	}
	if err := loader.Save(scope, updated); err != nil {
		return err
	}
	ui.Notify("[Guardrails] examples applied to "+scope+".", "info")
	return nil
}

// ExampleScopes is the scopes the examples command may write: global, plus
// local when it is enabled and the project is trusted.
func ExampleScopes(loader *ConfigLoader) []string {
	enabled := map[string]bool{}
	for _, scope := range loader.EnabledScopes() {
		enabled[scope] = true
	}
	out := []string{}
	for _, scope := range []string{"local", "global"} {
		if !enabled[scope] {
			continue
		}
		if scope == "local" && loader.ProjectState() != "trusted" {
			continue
		}
		out = append(out, scope)
	}
	return out
}

func exampleScopeLabel(scope string) string {
	if scope == "local" {
		return "Project"
	}
	return "System"
}

func exampleScopePath(loader *ConfigLoader, scope string) string {
	if scope == "local" {
		return ".pig/extensions/guardrails.json"
	}
	if path := loader.ScopePath("global"); path != "" {
		return path
	}
	return "extensions/guardrails.json"
}

func examplesWelcomeText(scopes []string, loader *ConfigLoader) string {
	lines := []string{
		"Example presets help you quickly add common guardrails. File policy presets add named rules for protected files, such as dotenv files, SSH keys, database files, and certificates.",
		"",
		"Dangerous command presets add command patterns that require confirmation, such as terraform destroy or npm publish.",
		"",
		"This command adds selected presets to one config scope. It does not replace existing config.",
		"",
		"Save examples to",
	}
	if loader.ProjectState() != "trusted" && loader.ScopePath("local") != "" {
		lines = append(lines,
			"Project (.pig/extensions/guardrails.json) (project not trusted)",
			"Use /trust and restart Pi to enable project settings.",
		)
	}
	for _, scope := range scopes {
		lines = append(lines, exampleScopeLabel(scope)+" ("+exampleScopePath(loader, scope)+")")
	}
	return strings.Join(lines, "\n")
}

// selectedExamples is the presets one run applies.
type selectedExamples struct {
	policies []PolicyRule
	patterns []PatternConfig
}

// pickExamples asks for the file presets and the command presets, in the
// wizard's two multi-select steps.
func pickExamples(ui CommandUI) (selectedExamples, bool, error) {
	out := selectedExamples{}

	policyLabels := make([]string, len(POLICY_EXAMPLES))
	for i, example := range POLICY_EXAMPLES {
		policyLabels[i] = example.Label + " — " + example.Description
	}
	picked, ok, err := ui.Select("File policy presets", policyLabels)
	if err != nil || !ok {
		return out, false, err
	}
	if i := optionIndex(policyLabels, picked); i >= 0 {
		out.policies = append(out.policies, POLICY_EXAMPLES[i].Rule)
	}

	commandLabels := make([]string, len(COMMAND_EXAMPLES))
	for i, example := range COMMAND_EXAMPLES {
		commandLabels[i] = example.Label + " — " + example.Description
	}
	picked, ok, err = ui.Select("Dangerous command presets", commandLabels)
	if err != nil || !ok {
		return out, false, err
	}
	if i := optionIndex(commandLabels, picked); i >= 0 {
		out.patterns = append(out.patterns, COMMAND_EXAMPLES[i].Pattern)
	}

	return out, len(out.policies)+len(out.patterns) > 0, nil
}

// AppendPolicyRule adds a rule, replacing one with the same id so applying a
// preset twice is idempotent.
func AppendPolicyRule(config Config, rule PolicyRule) Config {
	updated := cloneConfigDeep(config)
	if updated == nil {
		updated = Config{}
	}
	rules := policyRules(updated)
	replaced := false
	for i, existing := range rules {
		if existing.ID == rule.ID {
			rules[i] = rule
			replaced = true
			break
		}
	}
	if !replaced {
		rules = append(rules, rule)
	}
	updated["policies"] = map[string]any{"rules": rules}
	return updated
}

// AppendDangerousPattern adds a command pattern, replacing one with the same
// pattern so applying a preset twice is idempotent.
func AppendDangerousPattern(config Config, pattern PatternConfig) Config {
	updated := cloneConfigDeep(config)
	if updated == nil {
		updated = Config{}
	}
	gate := nested(updated, "permissionGate")
	patterns := patternConfigs(gate["patterns"])
	replaced := false
	for i, existing := range patterns {
		if existing.Pattern == pattern.Pattern {
			patterns[i] = pattern
			replaced = true
			break
		}
	}
	if !replaced {
		patterns = append(patterns, pattern)
	}
	gate["patterns"] = patterns
	updated["permissionGate"] = gate
	return updated
}

func policyRules(config Config) []PolicyRule {
	raw, _ := nested(config, "policies")["rules"].([]any)
	out := make([]PolicyRule, 0, len(raw))
	for _, item := range raw {
		if rule, ok := decodePolicyRule(item); ok {
			out = append(out, rule)
		}
	}
	return out
}

func patternConfigs(value any) []PatternConfig {
	list, _ := value.([]any)
	out := make([]PatternConfig, 0, len(list))
	for _, item := range list {
		if pattern, ok := decodePatternConfig(item); ok {
			out = append(out, pattern)
		}
	}
	return out
}

func optionIndex(options []string, chosen string) int {
	for i, option := range options {
		if option == chosen {
			return i
		}
	}
	return -1
}

// sortedIndexes keeps the wizard's "sort the selected indexes" order.
func sortedIndexes(indexes []int) []int {
	out := append([]int(nil), indexes...)
	sort.Ints(out)
	return out
}
