// Package guardrails is the guardrails extension of @aliou/pi-guardrails: the
// file-protection policies hook, the feature registry, the onboarding/settings/
// examples commands, and the session-start warnings.
//
// It is the extension that owns the shared config loader; path-access and
// permission-gate are separate extensions that read the same files.
package guardrails

import (
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	core "github.com/MichaelKinsy/pigpen/components/guardrails/library"
)

// Extension returns the guardrails extension.
func Extension() *sdk.Extension {
	e := sdk.New("guardrails")
	loader := core.NewConfigLoader()
	policies := core.NewGuardrailsPolicies(core.GuardrailsOptions{
		Config: loader.Config,
		Bus:    sdkBus{e: e},
	})

	loadedFeatures := map[string]bool{"policies": true}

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

		loadedFeatures["policies"] = true
		sdkBus{e: e}.Emit(core.GUARDRAILS_FEATURE_REQUEST_EVENT, core.CreateFeatureRequestPayload())

		if warnings := loader.DrainMessages(); len(warnings) == 1 {
			ctx.Notify(warnings[0], "warning")
		} else if len(warnings) > 1 {
			ctx.Notify("Guardrails warnings:\n- "+strings.Join(warnings, "\n- "), "warning")
		}
		return nil, nil
	})

	// Other extensions announce their features when the request fires.
	sdkBus{e: e}.On(core.GUARDRAILS_FEATURE_REGISTER_EVENT, func(data any) {
		payload, ok := data.(map[string]any)
		if !ok {
			return
		}
		feature, _ := payload["feature"].(map[string]any)
		if id, _ := feature["id"].(string); id != "" {
			loadedFeatures[id] = true
		}
	})

	e.OnEvent(sdk.EventToolCall, func(ctx sdk.Context, data map[string]any) (any, error) {
		toolName, _ := data["toolName"].(string)
		input, _ := data["input"].(map[string]any)
		result := policies.HandleToolCall(core.ToolCallEvent{ToolName: toolName, Input: input}, ctx.Cwd())
		return blockReply(result), nil
	})

	e.Command("guardrails:onboarding", "Run guardrails onboarding", func(ctx sdk.Context, _ string) error {
		return core.RunOnboarding(loader, commandUI{ctx: ctx})
	})
	e.Command("guardrails:settings", "Open guardrails settings", func(ctx sdk.Context, _ string) error {
		return core.RunSettings(loader, commandUI{ctx: ctx})
	})
	e.Command("guardrails:examples", "Apply guardrails example presets", func(ctx sdk.Context, _ string) error {
		return core.RunExamples(loader, commandUI{ctx: ctx})
	})

	return e
}

// blockReply turns a gate result into the tool_call handler's reply.
func blockReply(result *core.ToolCallResult) any {
	if result == nil || !result.Block {
		return nil
	}
	reply := map[string]any{"block": true, "reason": result.Reason}
	if result.Terminate {
		reply["terminate"] = true
	}
	return reply
}
