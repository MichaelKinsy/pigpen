package permissiongate

import (
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	core "github.com/MichaelKinsy/pigpen/components/guardrails/library"
)

// promptComponent runs a core prompt component as the SDK's remote component:
// the component answers (value, done) and the overlay closes with the value.
type promptComponent struct {
	component *core.PermissionPromptComponent
	answer    string
	done      bool
}

func (p *promptComponent) Render(width int) []string { return p.component.Render(width) }

func (p *promptComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	answer, done := p.component.HandleInput(data)
	if done {
		p.answer, p.done = answer, true
	}
	return sdk.RemoteComponentResult{Done: p.done, Value: p.answer}, nil
}
