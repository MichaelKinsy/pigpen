// Package pathaccess is the path-access extension of @aliou/pi-guardrails: it
// blocks, asks about or allows tool calls that reach outside the working
// directory, and saves the grants the user makes.
package pathaccess

import (
	"context"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	core "github.com/MichaelKinsy/pigpen/components/guardrails/library"
)

// renderDecisionEntry is upstream's registerDecisionEntryRenderer: the
// delegation entries both gates append (guardrails:decision) are rendered by the
// shared library, at the host's theme and the host's width.
func renderDecisionEntry(ctx sdk.Context, entry map[string]any, options sdk.EntryRenderOptions, _ int) ([]string, error) {
	theme := ctx.UITheme()
	return core.RenderDecisionEntry(entry["data"], core.Theme{Fg: theme.Fg}, options.Expanded), nil
}

// Extension returns the path-access extension.
func Extension() *sdk.Extension {
	e := sdk.New("path-access")
	e.EntryRenderer(core.DELEGATION_ENTRY_TYPE, renderDecisionEntry)
	loader := core.NewConfigLoader()
	bus := eventBus{e: e}

	var skillPaths []core.AllowedPath
	docsPaths := core.PiDocumentationPaths(sdkPackageDir())
	// recorder holds the request the current tool call runs in, so a delegation
	// entry lands in the right session.
	recorder := &ctxRecorder{}

	gate := core.NewPathAccessGate(core.PathAccessOptions{
		Config:       loader.Config,
		Recorder:     recorder,
		Bus:          bus,
		Store:        fileGrantStore{loader: loader},
		ProjectState: loader.ProjectState,
		DocsPaths:    docsPaths,
		SkillPaths:   skillPaths,
	})

	e.OnEvent(sdk.EventSessionStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		if err := loader.Load(); err != nil {
			return nil, err
		}
		trusted := true
		if value, err := ctx.IsProjectTrusted(); err == nil {
			trusted = value
		}
		if err := loader.LoadProject(ctx.Cwd(), func() bool { return trusted }); err != nil {
			return nil, err
		}
		gate.Register()
		return nil, nil
	})

	e.OnEvent(sdk.EventBeforeAgentStart, func(ctx sdk.Context, data map[string]any) (any, error) {
		gate.SetSkillPaths(skillPathsFromEvent(data))
		return nil, nil
	})

	e.OnEvent(sdk.EventToolCall, func(ctx sdk.Context, data map[string]any) (any, error) {
		recorder.ctx = ctx
		toolName, _ := data["toolName"].(string)
		input, _ := data["input"].(map[string]any)
		result, err := gate.HandleToolCall(core.ToolCallEvent{ToolName: toolName, Input: input}, pathUI{ctx: ctx})
		if err != nil || result == nil || !result.Block {
			return nil, err
		}
		return map[string]any{"block": true, "reason": result.Reason}, nil
	})

	return e
}

// sdkPackageDir is the package root the docs paths are built from, "" when the
// host does not report one.
func sdkPackageDir() string {
	dir, err := sdk.PackageDir()
	if err != nil {
		return ""
	}
	return dir
}

// skillPathsFromEvent is the prompt's skill list as allowed paths: each skill's
// file and its base directory.
func skillPathsFromEvent(data map[string]any) []core.AllowedPath {
	options, _ := data["systemPromptOptions"].(map[string]any)
	skills, _ := options["skills"].([]any)
	out := []core.AllowedPath{}
	for _, item := range skills {
		skill, _ := item.(map[string]any)
		if filePath, _ := skill["filePath"].(string); filePath != "" {
			out = append(out, core.AllowedPath{Kind: core.KindFile, Path: filePath})
		}
		if baseDir, _ := skill["baseDir"].(string); baseDir != "" {
			out = append(out, core.AllowedPath{Kind: core.KindDirectory, Path: baseDir})
		}
	}
	return out
}

// pathUI adapts sdk.Context to the gate's UI.
type pathUI struct{ ctx sdk.Context }

func (u pathUI) HasUI() bool { return u.ctx.HasUI() }

func (u pathUI) Cwd() string { return u.ctx.Cwd() }

func (u pathUI) Custom(component *core.PathAccessPromptComponent) (any, error) {
	return u.ctx.Custom(&promptComponent{component: component}, nil)
}

func (u pathUI) Select(title string, options []string) (string, bool, error) {
	value, ok, err := u.ctx.Select(title, options)
	if err != nil || !ok {
		return "", ok, err
	}
	text, _ := value.(string)
	return text, true, nil
}

func (u pathUI) Notify(message, level string) { u.ctx.Notify(message, level) }

func (u pathUI) Delegation() core.DelegationContext {
	mode := u.ctx.Mode()
	delegation := core.DelegationContext{Cwd: u.ctx.Cwd(), Mode: mode}
	if id, err := u.ctx.SessionManager().GetSessionID(); err == nil {
		delegation.SessionID = id
	}
	if mode == "tui" {
		delegation.Widget = widgetUI{ctx: u.ctx}
	}
	delegation.Signal = context.Background()
	return delegation
}

// widgetUI adapts sdk.Context to the delegation progress widget.
type widgetUI struct{ ctx sdk.Context }

func (w widgetUI) SetWidget(key string, lines []string) { _ = w.ctx.SetWidget(key, lines) }

// entryRecorder records a delegation decision as a session entry.
type ctxRecorder struct{ ctx sdk.Context }

func (r *ctxRecorder) AppendEntry(customType string, data any) error {
	return r.ctx.AppendEntry(customType, data)
}

func (r *ctxRecorder) Events() core.EventBus { return requestBus{ctx: r.ctx} }

// requestBus is a request-scoped bus, so a nested emit stays ordered with the
// request that caused it.
type requestBus struct{ ctx sdk.Context }

func (b requestBus) On(channel string, handler func(data any)) func() {
	unsubscribe, _ := b.ctx.Events().On(channel, func(_ sdk.Context, data any) error {
		handler(data)
		return nil
	})
	return unsubscribe
}

func (b requestBus) Emit(channel string, data any) { _ = b.ctx.Events().Emit(channel, data) }

// eventBus is the extension-scoped bus, used before any request exists.
type eventBus struct{ e *sdk.Extension }

func (b eventBus) On(channel string, handler func(data any)) func() {
	unsubscribe, _ := b.e.Events().On(channel, func(_ sdk.Context, data any) error {
		handler(data)
		return nil
	})
	return unsubscribe
}

func (b eventBus) Emit(channel string, data any) { _ = b.e.Events().Emit(channel, data) }

// fileGrantStore persists grants through the shared config loader.
type fileGrantStore struct{ loader *core.ConfigLoader }

func (s fileGrantStore) Save(scope string, config core.Config) error {
	return s.loader.Save(scope, config)
}

func (s fileGrantStore) RawConfig(scope string) core.Config { return s.loader.RawConfig(scope) }
