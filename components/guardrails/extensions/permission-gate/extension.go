// Package permissiongate is the permission-gate extension of
// @aliou/pi-guardrails: it asks before a dangerous bash command runs, and
// records the answer (once, for the session, always, deny, stop).
package permissiongate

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

// Extension returns the permission-gate extension.
func Extension() *sdk.Extension {
	e := sdk.New("permission-gate")
	e.EntryRenderer(core.DELEGATION_ENTRY_TYPE, renderDecisionEntry)
	loader := core.NewConfigLoader()
	bus := eventBus{e: e}
	// recorder holds the request the current tool call runs in, so a delegation
	// entry lands in the right session.
	recorder := &ctxRecorder{}

	gate := core.NewPermissionGate(core.PermissionGateOptions{
		Config:   loader.Config,
		Recorder: recorder,
		Bus:      bus,
		Save: func(command string) error {
			return core.SaveCommandSessionGrant(loader, command)
		},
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

	e.OnEvent(sdk.EventToolCall, func(ctx sdk.Context, data map[string]any) (any, error) {
		recorder.ctx = ctx
		toolName, _ := data["toolName"].(string)
		if toolName != "bash" && toolName != "powershell" {
			return nil, nil
		}
		input, _ := data["input"].(map[string]any)
		result, err := gate.HandleToolCall(core.ToolCallEvent{ToolName: toolName, Input: input}, gateUI{ctx: ctx})
		if err != nil || result == nil || !result.Block {
			return nil, err
		}
		reply := map[string]any{"block": true, "reason": result.Reason}
		if result.Terminate {
			reply["terminate"] = true
		}
		return reply, nil
	})

	return e
}

// gateUI adapts sdk.Context to the gate's UI.
type gateUI struct{ ctx sdk.Context }

func (u gateUI) HasUI() bool { return u.ctx.HasUI() }

func (u gateUI) Confirm(command, reason string, inputGuardMs int) (string, error) {
	component := &promptComponent{component: core.NewPermissionPromptComponent(command, reason, inputGuardMs)}
	answer, err := u.ctx.Custom(component, nil)
	if err != nil {
		return "", err
	}
	result, _ := answer.(string)
	return result, nil
}

func (u gateUI) Select(title string, options []string) (string, bool, error) {
	value, ok, err := u.ctx.Select(title, options)
	if err != nil || !ok {
		return "", ok, err
	}
	text, _ := value.(string)
	return text, true, nil
}

func (u gateUI) Notify(message, level string) { u.ctx.Notify(message, level) }

func (u gateUI) Abort() { u.ctx.Abort() }

func (u gateUI) Delegation() core.DelegationContext {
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

// ctxRecorder records a delegation decision as a session entry, in the request
// the current tool call runs in.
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
