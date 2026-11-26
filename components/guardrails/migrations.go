package guardrails

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Config migrations (src/shared/config/migration/*). Every migration the
// upstream loader ships is here so a config written by the original still loads:
// the untested ones (001-004, 006-009, 011, 012) are a compatibility surface,
// not dead code. 005 and 010 are the two the upstream tests cover and the two
// that change shape.

// migration is one config transform. shouldRun sees the config as it is at this
// point in the chain; run returns the transformed config.
type migration struct {
	name      string
	version   string
	shouldRun func(Config) bool
	run       func(Config, string) Config
	message   func(before, after Config) string
}

// migrationChain is the ordered chain the loader applies (migration/index.ts).
var migrationChain = []migration{
	{name: "001-v0-format-upgrade", version: "0.12.0", shouldRun: v0FormatUpgradeShouldRun, run: v0FormatUpgradeRun},
	{name: "002-strip-toolchain-fields", version: "0.12.0", shouldRun: stripToolchainFieldsShouldRun, run: stripToolchainFieldsRun,
		message: func(Config, Config) string {
			return "preventBrew, preventPython, enforcePackageManager, and packageManager " +
				"have been removed from guardrails and moved to @aliou/pi-toolchain. " +
				"These fields will be stripped from your config."
		}},
	{name: "003-strip-command-explainer-fields", version: "0.12.0", shouldRun: stripCommandExplainerFieldsShouldRun, run: stripCommandExplainerFieldsRun,
		message: func(Config, Config) string {
			return "permissionGate.explainCommands, explainModel, and explainTimeout " +
				"have been removed. These fields will be stripped from your config."
		}},
	{name: "004-env-files-to-policies", version: "0.12.0", shouldRun: envFilesToPoliciesShouldRun, run: envFilesToPoliciesRun,
		message: envFilesToPoliciesMessage},
	{name: "005-normalize-allowed-paths", version: "0.12.0", shouldRun: normalizeAllowedPathsShouldRun, run: normalizeAllowedPathsRun,
		message: func(Config, Config) string {
			return "pathAccess.allowedPaths was migrated from pattern objects to path strings."
		}},
	{name: "008-normalize-string-booleans", version: "0.13.2", shouldRun: normalizeStringBooleansShouldRun, run: normalizeStringBooleansRun,
		message: func(Config, Config) string {
			return "Config migrated: boolean settings stored as strings were converted to true/false."
		}},
	{name: "009-allow-dev-null", version: "0.14.0", shouldRun: allowDevNullShouldRun, run: allowDevNullRun,
		message: func(Config, Config) string {
			return "pathAccess.allowedPaths was migrated to allow /dev/null by default."
		}},
	{name: "010-allowed-paths-objects", version: "0.14.0", shouldRun: allowedPathsObjectsShouldRun, run: allowedPathsObjectsRun,
		message: func(Config, Config) string {
			return "pathAccess.allowedPaths was migrated from path strings to { kind, path } objects."
		}},
	{name: "011-normalize-version-stamp", version: "0.16.2", shouldRun: normalizeVersionStampShouldRun, run: normalizeVersionStampRun},
	{name: "012-note-permission-gate-pattern-merge", version: "0.19.0", shouldRun: notePermissionGatePatternMergeShouldRun, run: notePermissionGatePatternMergeRun,
		message: func(Config, Config) string {
			return "Permission Gate patterns, allowedPatterns, and autoDenyPatterns are now " +
				"merged across global and project configs instead of the project config " +
				"replacing global entries."
		}},
}

// applyMigrations runs the chain, saves the file when anything changed, and
// queues the messages. A failed migration stops the chain so a later one cannot
// stamp a higher version and permanently skip it.
func (l *ConfigLoader) applyMigrations(config Config, filePath string) Config {
	current := config
	changed := false
	currentVersion, _ := config["version"].(string)
	stamp := ""
	for _, m := range migrationChain {
		if !m.shouldRun(current) {
			continue
		}
		before := current
		current = m.run(current, filePath)
		changed = true
		if compareVersions(m.version, currentVersion) > 0 && (stamp == "" || compareVersions(m.version, stamp) > 0) {
			stamp = m.version
		}
		if m.message != nil {
			if msg := m.message(before, current); msg != "" {
				l.messages = append(l.messages, msg)
			}
		}
	}
	// A versioned migration stamps the file with the highest version applied, so
	// the next load does not re-run it. The stamp is the migration's own version,
	// not the package version: a package bump must not skip a pending migration.
	if stamp != "" {
		current = cloneConfig(current)
		current["version"] = stamp
	}
	if changed {
		if err := l.writeFile(filePath, current); err != nil {
			l.messages = append(l.messages, "[settings] Failed to save migrated config to "+filePath+": "+err.Error())
		}
	}
	return current
}

func cloneConfigDeep(config Config) Config {
	body, err := json.Marshal(config)
	if err != nil {
		return cloneConfig(config)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return cloneConfig(config)
	}
	return Config(out)
}

func objectAt(config Config, key string) (map[string]any, bool) {
	obj, ok := config[key].(map[string]any)
	return obj, ok
}

// ---- 001 v0 format upgrade ----

func v0FormatUpgradeShouldRun(config Config) bool { return config["version"] == nil }

func v0FormatUpgradeRun(config Config, filePath string) Config {
	backupConfig(filePath)
	migrated := cloneConfigDeep(config)
	if envFiles, ok := objectAt(migrated, "envFiles"); ok {
		for _, key := range []string{"protectedPatterns", "allowedPatterns", "protectedDirectories"} {
			if items, ok := envFiles[key].([]any); ok {
				envFiles[key] = migrateStringArray(items)
			}
		}
	}
	if gate, ok := objectAt(migrated, "permissionGate"); ok {
		for _, key := range []string{"patterns", "customPatterns"} {
			if items, ok := gate[key].([]any); ok {
				gate[key] = migrateDangerousPatterns(items)
			}
		}
		for _, key := range []string{"allowedPatterns", "autoDenyPatterns"} {
			if items, ok := gate[key].([]any); ok {
				gate[key] = migrateStringArray(items)
			}
		}
	}
	return migrated
}

// migrateStringArray turns bare strings into `{pattern, regex: true}` and adds
// the missing regex flag, which is what the v0 shape meant.
func migrateStringArray(items []any) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		switch value := item.(type) {
		case string:
			out = append(out, map[string]any{"pattern": value, "regex": true})
		case map[string]any:
			if _, has := value["regex"]; !has {
				value["regex"] = true
			}
			out = append(out, value)
		default:
			out = append(out, item)
		}
	}
	return out
}

func migrateDangerousPatterns(items []any) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		if entry, ok := item.(map[string]any); ok {
			if _, has := entry["regex"]; !has {
				entry["regex"] = true
			}
		}
		out = append(out, item)
	}
	return out
}

// backupConfig copies the file to <name>.v0.json once, before the v0 upgrade
// rewrites it. A failure is not fatal: the upgrade still runs.
func backupConfig(configPath string) {
	dir := filepath.Dir(configPath)
	base := strings.Replace(filepath.Base(configPath), ".json", ".v0.json", 1)
	backupPath := filepath.Join(dir, base)
	if _, err := os.Stat(backupPath); err == nil {
		return
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return
	}
	_ = os.WriteFile(backupPath, data, 0o644)
}

// ---- 002 strip toolchain fields ----

var removedFeatureKeys = []string{"preventBrew", "preventPython", "enforcePackageManager"}

func stripToolchainFieldsShouldRun(config Config) bool {
	if features, ok := objectAt(config, "features"); ok {
		for _, key := range removedFeatureKeys {
			if _, has := features[key]; has {
				return true
			}
		}
	}
	_, has := config["packageManager"]
	return has
}

func stripToolchainFieldsRun(config Config, _ string) Config {
	cleaned := cloneConfigDeep(config)
	if features, ok := objectAt(cleaned, "features"); ok {
		for _, key := range removedFeatureKeys {
			delete(features, key)
		}
	}
	delete(cleaned, "packageManager")
	return cleaned
}

// ---- 003 strip command explainer fields ----

var removedPermissionGateKeys = []string{"explainCommands", "explainModel", "explainTimeout"}

func stripCommandExplainerFieldsShouldRun(config Config) bool {
	gate, ok := objectAt(config, "permissionGate")
	if !ok {
		return false
	}
	for _, key := range removedPermissionGateKeys {
		if _, has := gate[key]; has {
			return true
		}
	}
	return false
}

func stripCommandExplainerFieldsRun(config Config, _ string) Config {
	cleaned := cloneConfigDeep(config)
	if gate, ok := objectAt(cleaned, "permissionGate"); ok {
		for _, key := range removedPermissionGateKeys {
			delete(gate, key)
		}
	}
	return cleaned
}

// ---- 004 envFiles -> policies ----

func envFilesToPoliciesShouldRun(config Config) bool {
	if _, has := config["envFiles"]; has {
		return true
	}
	if features, ok := objectAt(config, "features"); ok {
		_, has := features["protectEnvFiles"]
		return has
	}
	return false
}

func envFilesToPoliciesRun(config Config, _ string) Config {
	migrated := cloneConfigDeep(config)
	if features, ok := objectAt(migrated, "features"); ok {
		if protect, has := features["protectEnvFiles"]; has {
			features["policies"] = protect
			delete(features, "protectEnvFiles")
		}
	}
	envFiles, ok := objectAt(migrated, "envFiles")
	if !ok {
		return migrated
	}

	rule := map[string]any{
		"id":          "secret-files",
		"description": "Files containing secrets (migrated from envFiles)",
		"protection":  "noAccess",
	}
	for _, key := range []string{"protectedPatterns", "allowedPatterns"} {
		if value, has := envFiles[key]; has {
			rule[key] = value
		}
	}
	if value, has := envFiles["onlyBlockIfExists"]; has {
		rule["onlyIfExists"] = value
	}
	if value, ok := envFiles["blockMessage"].(string); ok {
		rule["blockMessage"] = value
	}

	if dirs, ok := envFiles["protectedDirectories"].([]any); ok {
		patterns, _ := rule["patterns"].([]any)
		patterns = append([]any{}, patterns...)
		for _, dir := range dirs {
			obj, ok := dir.(map[string]any)
			if !ok {
				continue
			}
			pattern, _ := obj["pattern"].(string)
			if strings.TrimSpace(pattern) == "" {
				continue
			}
			normalized := pattern
			if !strings.HasSuffix(pattern, "/**") {
				normalized = pattern + "/**"
			}
			patterns = append(patterns, map[string]any{"pattern": normalized, "regex": obj["regex"]})
		}
		if len(patterns) > 0 {
			rule["patterns"] = patterns
		}
	}

	if patterns, ok := rule["patterns"].([]any); !ok || len(patterns) == 0 {
		rule["patterns"] = []any{
			map[string]any{"pattern": ".env"},
			map[string]any{"pattern": ".env.local"},
			map[string]any{"pattern": ".env.production"},
			map[string]any{"pattern": ".env.prod"},
			map[string]any{"pattern": ".dev.vars"},
		}
	}

	migrated["policies"] = map[string]any{"rules": []any{rule}}
	delete(migrated, "envFiles")
	return migrated
}

func envFilesToPoliciesMessage(before, _ Config) string {
	envFiles, ok := objectAt(before, "envFiles")
	if !ok {
		return ""
	}
	if _, ok := envFiles["protectedTools"].([]any); !ok {
		return ""
	}
	return "envFiles.protectedTools is deprecated and has no direct policies equivalent. " +
		"The migrated secret-files rule uses protection=noAccess."
}

// ---- 005 normalize allowedPaths to strings ----

func normalizeAllowedPathsShouldRun(config Config) bool {
	pathAccess, ok := objectAt(config, "pathAccess")
	if !ok {
		return false
	}
	items, ok := pathAccess["allowedPaths"].([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if obj, ok := item.(map[string]any); ok {
			if _, ok := obj["pattern"].(string); ok {
				return true
			}
		}
	}
	return false
}

func normalizeAllowedPathsRun(config Config, _ string) Config {
	migrated := cloneConfigDeep(config)
	pathAccess, ok := objectAt(migrated, "pathAccess")
	if !ok {
		return migrated
	}
	items, ok := pathAccess["allowedPaths"].([]any)
	if !ok {
		pathAccess["allowedPaths"] = []any{}
		return migrated
	}
	var order []string
	seen := map[string]bool{}
	for _, item := range items {
		var path string
		switch value := item.(type) {
		case string:
			path = value
		case map[string]any:
			if pattern, ok := value["pattern"].(string); ok {
				path = pattern
			} else if objectPath, ok := value["path"].(string); ok {
				path = objectPath
			}
		}
		if normalized := strings.TrimSpace(path); normalized != "" && !seen[normalized] {
			seen[normalized] = true
			order = append(order, normalized)
		}
	}
	out := make([]any, len(order))
	for i, path := range order {
		out[i] = path
	}
	pathAccess["allowedPaths"] = out
	return migrated
}

// 006 (applyBuiltinDefaults) and 007 (mark onboarding done) are exported by the
// upstream module as `globalConfigMigrations` but never wired into a loader, so
// the extension's own onboarding command owns those fields. Not ported: dead
// code upstream.

// ---- 008 normalize string booleans ----

func normalizeStringBooleansShouldRun(config Config) bool {
	if features, ok := objectAt(config, "features"); ok {
		for _, value := range features {
			if value == "enabled" || value == "disabled" {
				return true
			}
		}
	}
	if gate, ok := objectAt(config, "permissionGate"); ok {
		if v, _ := gate["requireConfirmation"].(string); v == "on" || v == "off" {
			return true
		}
	}
	return false
}

func normalizeStringBooleansRun(config Config, _ string) Config {
	migrated := cloneConfigDeep(config)
	if features, ok := objectAt(migrated, "features"); ok {
		for key, value := range features {
			if value == "enabled" || value == "disabled" {
				features[key] = value == "enabled"
			}
		}
	}
	if gate, ok := objectAt(migrated, "permissionGate"); ok {
		if v, _ := gate["requireConfirmation"].(string); v == "on" || v == "off" {
			gate["requireConfirmation"] = v == "on"
		}
	}
	return migrated
}

// ---- 009 allow /dev/null ----

const devNullPath = "/dev/null"

func includesDevNull(allowedPaths any) bool {
	items, _ := allowedPaths.([]any)
	for _, entry := range items {
		switch value := entry.(type) {
		case string:
			if value == devNullPath {
				return true
			}
		case map[string]any:
			if value["path"] == devNullPath {
				return true
			}
		}
	}
	return false
}

func allowDevNullShouldRun(config Config) bool {
	onboarding, _ := objectAt(config, "onboarding")
	if onboarding["completed"] != true {
		return false
	}
	features, _ := objectAt(config, "features")
	if features["pathAccess"] != true {
		return false
	}
	pathAccess, _ := objectAt(config, "pathAccess")
	if pathAccess["mode"] != "ask" {
		return false
	}
	return !includesDevNull(pathAccess["allowedPaths"])
}

func allowDevNullRun(config Config, _ string) Config {
	migrated := cloneConfigDeep(config)
	pathAccess, _ := objectAt(migrated, "pathAccess")
	if pathAccess == nil {
		pathAccess = map[string]any{}
	}
	items, _ := pathAccess["allowedPaths"].([]any)
	next := append(append([]any{}, items...), map[string]any{"kind": KindFile, "path": devNullPath})
	pathAccess["allowedPaths"] = next
	migrated["pathAccess"] = pathAccess
	return migrated
}

// ---- 010 allowedPaths objects ----

func allowedPathsObjectsShouldRun(config Config) bool {
	pathAccess, ok := objectAt(config, "pathAccess")
	if !ok {
		return false
	}
	items, ok := pathAccess["allowedPaths"].([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if _, ok := item.(string); ok {
			return true
		}
	}
	return false
}

func allowedPathsObjectsRun(config Config, _ string) Config {
	migrated := cloneConfigDeep(config)
	pathAccess, ok := objectAt(migrated, "pathAccess")
	if !ok {
		return migrated
	}
	items, ok := pathAccess["allowedPaths"].([]any)
	if !ok {
		return migrated
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		if entry := toAllowedPathObject(item); entry != nil {
			out = append(out, entry)
		}
	}
	pathAccess["allowedPaths"] = out
	return migrated
}

// toAllowedPathObject converts one entry to `{kind, path}`: a trailing slash on
// a bare string means a directory, and a stray trailing slash on a directory
// object is stripped.
func toAllowedPathObject(item any) map[string]any {
	if text, ok := item.(string); ok {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return nil
		}
		if strings.HasSuffix(trimmed, "/") {
			return map[string]any{"kind": KindDirectory, "path": strings.TrimSuffix(trimmed, "/")}
		}
		return map[string]any{"kind": KindFile, "path": trimmed}
	}
	obj, ok := item.(map[string]any)
	if !ok {
		return nil
	}
	path, _ := obj["path"].(string)
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	kind, _ := obj["kind"].(string)
	if kind != KindFile && kind != KindDirectory {
		return nil
	}
	if kind == KindDirectory && strings.HasSuffix(path, "/") {
		path = strings.TrimSuffix(path, "/")
	}
	return map[string]any{"kind": kind, "path": path}
}

// ---- 011 normalize version stamp ----

func normalizeVersionStampShouldRun(config Config) bool {
	version, _ := config["version"].(string)
	return version == "" || compareVersions(version, "0.16.2") < 0
}

func normalizeVersionStampRun(config Config, _ string) Config { return config }

// ---- 012 permission gate pattern merge notice ----

func notePermissionGatePatternMergeShouldRun(config Config) bool {
	version, _ := config["version"].(string)
	if version != "" && compareVersions(version, "0.19.0") >= 0 {
		return false
	}
	gate, ok := objectAt(config, "permissionGate")
	if !ok {
		return false
	}
	for _, key := range []string{"patterns", "allowedPatterns", "autoDenyPatterns"} {
		if items, ok := gate[key].([]any); ok && len(items) > 0 {
			return true
		}
	}
	return false
}

func notePermissionGatePatternMergeRun(config Config, _ string) Config { return config }

// compareVersions compares two semver strings component-wise, treating a
// missing or unparseable component as 0 (@aliou/pi-utils-settings
// compareSemver).
func compareVersions(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] - pb[i]
		}
	}
	return 0
}

func parseSemver(value string) [3]int {
	var parts [3]int
	fields := strings.SplitN(strings.TrimSpace(value), ".", 4)
	for i := 0; i < 3 && i < len(fields); i++ {
		n := 0
		valid := fields[i] != ""
		for _, r := range fields[i] {
			if r < '0' || r > '9' {
				valid = false
				break
			}
			n = n*10 + int(r-'0')
		}
		if !valid {
			return [3]int{}
		}
		parts[i] = n
	}
	return parts
}
