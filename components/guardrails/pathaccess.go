package guardrails

import (
	"strings"
	"sync"
)

// The path-access gate (extensions/path-access): the rule, the tool targets, the
// grants it persists, and the tool_call handler that blocks or prompts for paths
// outside the working directory.

const pathAccessFeatureID = "pathAccess"

// PathAccessMeta is the metadata a match carries.
type PathAccessMeta struct {
	AbsolutePath string `json:"absolutePath"`
	DisplayPath  string `json:"displayPath"`
}

// CreatePathAccessRule is the rule that flags a file action outside the
// workspace. A bash command's process devices are never a prompt target.
func CreatePathAccessRule(state PathAccessState) Rule {
	return Rule{
		Key: "path-access.outside-workspace",
		Check: func(action Action) RuleResult {
			if action.Kind != "file" {
				return RuleResult{Kind: "pass"}
			}
			if action.Origin == "bash" && isProcessDevicePath(action.Path) {
				return RuleResult{Kind: "pass"}
			}
			displayPath := normalizeForDisplay(action.Path, state.Cwd)
			decision := checkPathAccess(action.Path, displayPath, state)
			if decision.Kind == "allow" {
				return RuleResult{Kind: "pass"}
			}
			reason := decision.Reason
			if decision.Kind != "deny" {
				reason = "Access to " + displayPath + " requires confirmation."
			}
			return RuleResult{
				Kind:     "match",
				Reason:   reason,
				Metadata: PathAccessMeta{AbsolutePath: action.Path, DisplayPath: displayPath},
			}
		},
	}
}

// readOnlyTools only read. Bash is never read-only: a command can write.
var readOnlyTools = map[string]bool{"read": true, "grep": true, "find": true, "ls": true}

// IsReadOnlyTool reports whether the tool only reads.
func IsReadOnlyTool(toolName string) bool { return readOnlyTools[toolName] }

// TargetsOptions carries the injectable probes of TargetsForTool.
type TargetsOptions struct {
	Exec       ExecFn
	PathExists func(string) bool
}

// TargetsForTool is the absolute path candidates of one tool call.
func TargetsForTool(toolName string, input map[string]any, cwd string, options TargetsOptions) []string {
	switch toolName {
	case "read", "write", "edit", "grep", "find", "ls":
		raw := strings.TrimSpace(inputString(input, "file_path"))
		if raw == "" {
			raw = strings.TrimSpace(inputString(input, "path"))
		}
		if raw == "" {
			return nil
		}
		return []string{resolveFromCwd(raw, cwd)}
	case "bash":
		return extractBashPathCandidates(inputString(input, "command"), cwd, ExtractOptions{
			Exec: options.Exec, PathExists: options.PathExists,
		})
	case "powershell":
		command := strings.ReplaceAll(inputString(input, "command"), "'", `'\''`)
		return extractBashPathCandidates(`pwsh -Command '`+command+`'`, cwd, ExtractOptions{
			Exec: options.Exec, PathExists: options.PathExists,
		})
	}
	return nil
}

func inputString(input map[string]any, key string) string {
	if input == nil {
		return ""
	}
	value, ok := input[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// PendingPathGrant is a grant the user just approved, before it is persisted.
type PendingPathGrant struct {
	Kind         string      `json:"kind"`
	StorageGrant AllowedPath `json:"storageGrant"`
	Scope        string      `json:"scope"`
	AbsolutePath string      `json:"absolutePath"`
}

// ResolveAllowedPaths resolves configured grants against the session's cwd.
func ResolveAllowedPaths(allowedPaths []AllowedPath, cwd string) []AllowedPath {
	out := make([]AllowedPath, len(allowedPaths))
	for i, entry := range allowedPaths {
		out[i] = AllowedPath{Kind: entry.Kind, Path: resolveFromCwd(entry.Path, cwd)}
	}
	return out
}

// PendingAllowedPaths is the accepted grants in the rule's form.
func PendingAllowedPaths(grants []PendingPathGrant) []AllowedPath {
	out := make([]AllowedPath, len(grants))
	for i, grant := range grants {
		out[i] = AllowedPath{Kind: grant.Kind, Path: grant.AbsolutePath}
	}
	return out
}

// IsGrantTooBroad refuses a grant of the filesystem root or the home directory:
// stripping trailing separators reduces "/" and "//" to the empty string, so
// that is checked after normalizing.
func IsGrantTooBroad(absPath string) bool {
	normalized := strings.TrimRight(absPath, `/\`)
	return normalized == "" || normalized == homeDir()
}

// CreatePendingGrant is one approved grant.
func CreatePendingGrant(absolutePath string, isDirectory bool, scope string) PendingPathGrant {
	kind := KindFile
	if isDirectory {
		kind = KindDirectory
	}
	return PendingPathGrant{
		Kind:         kind,
		AbsolutePath: absolutePath,
		Scope:        scope,
		StorageGrant: toStorageGrant(absolutePath, isDirectory),
	}
}

// GrantStore is the config surface a grant is written to.
type GrantStore interface {
	RawConfig(scope string) Config
	Save(scope string, config Config) error
}

// PersistGrant appends the grant to its scope, unless it is already there.
func PersistGrant(store GrantStore, grant PendingPathGrant) error {
	raw := store.RawConfig(grant.Scope)
	pathAccess, _ := raw["pathAccess"].(map[string]any)
	existing := []any{}
	if list, ok := pathAccess["allowedPaths"].([]any); ok {
		for _, entry := range list {
			record, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			kind, _ := record["kind"].(string)
			if kind != KindFile && kind != KindDirectory {
				continue
			}
			if _, ok := record["path"].(string); !ok {
				continue
			}
			existing = append(existing, entry)
		}
	}

	for _, entry := range existing {
		record, _ := entry.(map[string]any)
		if record["kind"] == grant.StorageGrant.Kind && record["path"] == grant.StorageGrant.Path {
			return nil
		}
	}

	merged := map[string]any{}
	for key, value := range pathAccess {
		merged[key] = value
	}
	merged["allowedPaths"] = append(existing, map[string]any{
		"kind": grant.StorageGrant.Kind,
		"path": grant.StorageGrant.Path,
	})

	saved := Config{}
	for key, value := range raw {
		saved[key] = value
	}
	saved["pathAccess"] = merged
	return store.Save(grant.Scope, saved)
}

// PiDocumentationPaths grants the running package's README, docs and examples.
// Pi bakes those paths into the system prompt at launch, and they change
// between versions, so they are resolved from the package directory instead of
// being persisted. An empty directory (no host answer) grants nothing.
func PiDocumentationPaths(packageDir string) []AllowedPath {
	if packageDir == "" {
		return nil
	}
	return []AllowedPath{
		{Kind: KindFile, Path: readmePath(packageDir)},
		{Kind: KindDirectory, Path: docsPath(packageDir)},
		{Kind: KindDirectory, Path: examplesPath(packageDir)},
	}
}

func readmePath(packageDir string) string { return cleanSlash(joinSlash(packageDir, "README.md")) }

func docsPath(packageDir string) string { return cleanSlash(joinSlash(packageDir, "docs")) }

func examplesPath(packageDir string) string { return cleanSlash(joinSlash(packageDir, "examples")) }

// PathAccessUI is the dialog surface the path gate drives.
type PathAccessUI interface {
	HasUI() bool
	Cwd() string
	// Custom opens the confirmation component. It returns (nil, nil) when the
	// host has no component UI (RPC mode), which is the fallback to Select.
	Custom(component *PathAccessPromptComponent) (any, error)
	Select(title string, options []string) (string, bool, error)
	Notify(message, level string)
	Delegation() DelegationContext
}

// PathAccessOptions is what the gate needs from its host.
type PathAccessOptions struct {
	Config   func() ResolvedConfig
	Recorder DecisionRecorder
	Bus      EventBus
	Store    GrantStore
	// ProjectState is "pending", "trusted" or "untrusted".
	ProjectState func() string
	// DocsPaths is the package's own documentation grants, resolved once.
	DocsPaths []AllowedPath
	// Targets is the path extraction; nil uses TargetsForTool with the real
	// filesystem and no glob expansion.
	Targets func(toolName string, input map[string]any, cwd string) []string
	// SkillPaths are the skills the system prompt listed this turn.
	SkillPaths []AllowedPath
}

// PathAccessGate is the path-access extension's logic.
type PathAccessGate struct {
	options PathAccessOptions
	roster  *DelegateRoster
}

// NewPathAccessGate returns the gate and starts listening for delegates.
func NewPathAccessGate(options PathAccessOptions) *PathAccessGate {
	return &PathAccessGate{options: options, roster: NewDelegateRoster(options.Bus)}
}

// Register subscribes the feature request and the deprecated prompt alias.
func (g *PathAccessGate) Register() {
	g.options.Bus.On(GUARDRAILS_FEATURE_REQUEST_EVENT, func(any) {
		g.options.Bus.Emit(GUARDRAILS_FEATURE_REGISTER_EVENT, CreateFeatureRegisterPayload(pathAccessFeatureID))
	})
	SetupLegacyPromptEventAlias(g.options.Bus, pathAccessFeatureID)
}

// SetSkillPaths records the skills the prompt listed, so their files pass.
func (g *PathAccessGate) SetSkillPaths(paths []AllowedPath) { g.options.SkillPaths = paths }

func (g *PathAccessGate) emitBlocked(action Action, reason, source string, metadata any, context *EventContext) {
	g.options.Bus.Emit(GUARDRAILS_ACTION_BLOCKED_EVENT, ActionBlockedPayload{
		EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()},
		Feature:   pathAccessFeatureID,
		Action:    action,
		Reason:    reason,
		Block:     BlockInfo{Source: source, Metadata: metadata},
		Context:   context,
	})
}

// HandleToolCall decides one tool call: nil lets it run, a result blocks it.
func (g *PathAccessGate) HandleToolCall(event ToolCallEvent, ui PathAccessUI) (*ToolCallResult, error) {
	config := g.options.Config()
	if !config.Enabled || !config.Features[pathAccessFeatureID] || config.PathAccess.Mode == "allow" {
		return nil, nil
	}
	if config.PathAccess.ApplyTo == "write" && IsReadOnlyTool(event.ToolName) {
		return nil, nil
	}

	input := event.Input
	shellCommand := ""
	if event.ToolName == "bash" || event.ToolName == "powershell" {
		shellCommand = inputString(input, "command")
	}
	cwd := ui.Cwd()
	targets := []string{}
	seen := map[string]bool{}
	for _, path := range g.targets(event.ToolName, input, cwd) {
		if !seen[path] {
			seen[path] = true
			targets = append(targets, path)
		}
	}

	eventContext := &EventContext{ToolName: event.ToolName, Input: input}
	var accepted []PendingPathGrant

	checkTarget := func(absolutePath string) Safety {
		allowedPaths := append([]AllowedPath{}, ResolveAllowedPaths(config.PathAccess.AllowedPaths, cwd)...)
		allowedPaths = append(allowedPaths, g.options.DocsPaths...)
		allowedPaths = append(allowedPaths, g.options.SkillPaths...)
		allowedPaths = append(allowedPaths, PendingAllowedPaths(accepted)...)
		state := PathAccessState{
			Cwd:          cwd,
			Mode:         config.PathAccess.Mode,
			AllowedPaths: allowedPaths,
			HasUI:        ui.HasUI(),
		}
		return CheckAction(Action{Kind: "file", Path: absolutePath, Origin: event.ToolName}, []Rule{CreatePathAccessRule(state)})
	}

	type flaggedPath struct {
		absolutePath string
		safety       Safety
	}
	var flagged []flaggedPath
	for _, absolutePath := range targets {
		safety := checkTarget(absolutePath)
		if safety.Kind == "safe" {
			continue
		}
		if config.PathAccess.Mode == "block" || !ui.HasUI() {
			source := "policy"
			if !ui.HasUI() {
				source = "nonInteractive"
			}
			g.emitBlocked(safety.Action, safety.Reason, source, safety.Metadata, eventContext)
			return &ToolCallResult{Block: true, Reason: safety.Reason}, nil
		}
		flagged = append(flagged, flaggedPath{absolutePath: absolutePath, safety: safety})
	}
	if len(flagged) == 0 {
		return nil, nil
	}

	// Every outside path is asked about at once, as upstream's Promise.all does.
	type delegationOutcome struct {
		absolutePath string
		safety       Safety
		delegated    *DelegatedDecision
	}
	delegations := make([]delegationOutcome, len(flagged))
	var wg sync.WaitGroup
	for i, entry := range flagged {
		wg.Add(1)
		go func(i int, entry flaggedPath) {
			defer wg.Done()
			delegations[i] = delegationOutcome{
				absolutePath: entry.absolutePath,
				safety:       entry.safety,
				delegated: DelegateDecision(g.options.Recorder, g.roster, DelegationRequest{
					Feature:  pathAccessFeatureID,
					Action:   entry.safety.Action,
					Reason:   entry.safety.Reason,
					Metadata: entry.safety.Metadata,
					ToolName: event.ToolName,
					Input:    input,
				}, ui.Delegation(), config.Delegation.TimeoutMs),
			}
		}(i, entry)
	}
	wg.Wait()

	for _, outcome := range delegations {
		if outcome.delegated != nil && outcome.delegated.Verdict == "block" {
			reason := "Blocked by decision delegate: " + outcome.delegated.Reason
			g.emitBlocked(outcome.safety.Action, reason, "delegate", map[string]any{
				"risk": outcome.safety.Metadata, "delegation": outcome.delegated,
			}, eventContext)
			return &ToolCallResult{Block: true, Reason: reason}, nil
		}
	}

	for _, outcome := range delegations {
		if outcome.delegated != nil && outcome.delegated.Verdict == "allow" {
			continue
		}
		// A grant accepted by an earlier prompt in this call covers this path.
		safety := checkTarget(outcome.absolutePath)
		if safety.Kind == "safe" {
			continue
		}
		result, err := g.promptForPath(ui, safety, outcome.absolutePath, event.ToolName, shellCommand, cwd, eventContext)
		if err != nil {
			return nil, err
		}
		switch result {
		case "allow-file-once", "allow-dir-once":
			continue
		case "allow-file-session", "allow-file-always":
			grant := CreatePendingGrant(outcome.absolutePath, false, scopeFor(result, config))
			accepted = append(accepted, grant)
			if err := PersistGrant(g.options.Store, grant); err != nil {
				return nil, err
			}
			continue
		case "allow-dir-session", "allow-dir-always":
			dirPath := dirOf(outcome.absolutePath)
			// Safety net: the prompt omits non-grantable directory options, but
			// a result can arrive through another path.
			if IsGrantTooBroad(dirPath) {
				ui.Notify("Cannot grant access to "+normalizeForDisplay(dirPath, cwd)+"/ — too broad. Treating as allow once.", "warning")
				continue
			}
			grant := CreatePendingGrant(dirPath, true, scopeFor(result, config))
			accepted = append(accepted, grant)
			if err := PersistGrant(g.options.Store, grant); err != nil {
				return nil, err
			}
			continue
		}
		reason := "User denied access outside working directory"
		g.emitBlocked(safety.Action, reason, "user", safety.Metadata, eventContext)
		return &ToolCallResult{Block: true, Reason: reason}, nil
	}
	return nil, nil
}

func (g *PathAccessGate) targets(toolName string, input map[string]any, cwd string) []string {
	if g.options.Targets != nil {
		return g.options.Targets(toolName, input, cwd)
	}
	return TargetsForTool(toolName, input, cwd, TargetsOptions{})
}

func scopeFor(result string, config ResolvedConfig) string {
	if strings.HasSuffix(result, "-session") {
		return "memory"
	}
	return config.PathAccess.AlwaysScope
}

// promptForPath runs one outside-path prompt and maps its answer to a result.
func (g *PathAccessGate) promptForPath(ui PathAccessUI, safety Safety, absolutePath, toolName, shellCommand, cwd string, eventContext *EventContext) (string, error) {
	meta, _ := safety.Metadata.(PathAccessMeta)
	parentDir := dirOf(absolutePath)
	showFileOptions := toolName != "ls" && toolName != "find"
	dirPath := absolutePath
	if showFileOptions {
		dirPath = parentDir
	}
	dirGrantable := !IsGrantTooBroad(dirPath)
	alwaysEnabled := g.options.Config().PathAccess.AlwaysScope == "global" || g.options.ProjectState() == "trusted"

	promptOpened := CreatePromptOpenedPayload(PromptEventDetails{
		Feature: pathAccessFeatureID,
		Action:  safety.Action,
		Reason:  safety.Reason,
		Prompt:  Prompt{Kind: "confirmation", Metadata: safety.Metadata},
		Context: eventContext,
	})
	g.options.Bus.Emit(GUARDRAILS_PROMPT_OPENED_EVENT, promptOpened)

	var result string
	err := func() error {
		defer func() {
			g.options.Bus.Emit(GUARDRAILS_PROMPT_CLOSED_EVENT, CreatePromptClosedPayload(promptOpened))
		}()
		component := NewPathAccessPromptComponent(toolName, meta.DisplayPath, normalizeForDisplay(parentDir, cwd), cwd, showFileOptions, PathAccessPromptOptions{
			Command:       shellCommand,
			DirGrantable:  &dirGrantable,
			AlwaysEnabled: &alwaysEnabled,
			InputGuardMs:  g.options.Config().Prompts.InputGuardMs,
		})
		answer, err := ui.Custom(component)
		if err != nil {
			return err
		}
		if answer != nil {
			result, _ = answer.(string)
			return nil
		}
		// RPC mode has no component UI: fall back to a plain select with the
		// same options the TUI prompt offers.
		options := PromptOptions(showFileOptions, dirGrantable, alwaysEnabled)
		labels := make([]string, 0, len(options))
		for _, option := range options {
			if !option.Disabled {
				labels = append(labels, option.Label)
			}
		}
		if !alwaysEnabled {
			ui.Notify(`"Always" grants are saved in this project's settings, which are ignored because this folder is not trusted. Use /trust and restart Pi to enable them.`, "warning")
		}
		dirNote := ""
		if showFileOptions {
			dirNote = "\nDirectory grants apply to the parent directory."
		}
		title := "Allow access to " + meta.DisplayPath + "? (outside " + cwd + ")" + dirNote
		selection, _, err := ui.Select(title, labels)
		if err != nil {
			return err
		}
		result = "deny"
		for _, option := range options {
			if option.Label == selection {
				result = option.Result
				break
			}
		}
		return nil
	}()
	if err != nil {
		return "", err
	}
	return result, nil
}

// dirOf is node's path.dirname for the POSIX-shaped paths the port uses.
func dirOf(p string) string {
	trimmed := strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(trimmed, '/'); i > 0 {
		return trimmed[:i]
	}
	if strings.HasPrefix(trimmed, "/") {
		return "/"
	}
	return "."
}
