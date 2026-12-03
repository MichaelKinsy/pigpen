package guardrails

import (
	"encoding/json"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	core "github.com/MichaelKinsy/pigpen/components/guardrails/library"
)

// sdkBus adapts the SDK event bus to the core's EventBus. Payloads cross as
// JSON, so a Go struct arrives as a map and must be decoded again.
type sdkBus struct{ e *sdk.Extension }

func (b sdkBus) On(channel string, handler func(data any)) func() {
	unsubscribe, _ := b.e.Events().On(channel, func(_ sdk.Context, data any) error {
		handler(data)
		return nil
	})
	return unsubscribe
}

func (b sdkBus) Emit(channel string, data any) {
	// A failed emit reaches neither the emitter nor later listeners; there is
	// nobody above an event emission to report it to.
	_ = b.e.Events().Emit(channel, data)
}

// decodePayload re-decodes a JSON-shaped payload into a typed value.
func decodePayload[T any](data any) (T, bool) {
	var out T
	body, err := json.Marshal(data)
	if err != nil {
		return out, false
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, false
	}
	return out, true
}

// commandUI adapts sdk.Context to the commands' dialogs.
type commandUI struct{ ctx sdk.Context }

func (u commandUI) HasUI() bool { return u.ctx.HasUI() }

func (u commandUI) Select(title string, options []string) (string, bool, error) {
	value, ok, err := u.ctx.Select(title, options)
	if err != nil || !ok {
		return "", ok, err
	}
	text, _ := value.(string)
	return text, true, nil
}

func (u commandUI) Notify(message, level string) { u.ctx.Notify(message, level) }

// recorder adapts sdk.Context to the delegation entry recorder.
type recorder struct{ ctx sdk.Context }

func (r recorder) AppendEntry(customType string, data any) error {
	return r.ctx.AppendEntry(customType, data)
}

func (r recorder) Events() core.EventBus { return sdkBusFor{ctx: r.ctx} }

// sdkBusFor is the request-scoped bus: a nested emit stays ordered with the
// request that caused it.
type sdkBusFor struct{ ctx sdk.Context }

func (b sdkBusFor) On(channel string, handler func(data any)) func() {
	unsubscribe, _ := b.ctx.Events().On(channel, func(_ sdk.Context, data any) error {
		handler(data)
		return nil
	})
	return unsubscribe
}

func (b sdkBusFor) Emit(channel string, data any) { _ = b.ctx.Events().Emit(channel, data) }
