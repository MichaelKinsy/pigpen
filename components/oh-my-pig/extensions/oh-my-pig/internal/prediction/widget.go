package prediction

import (
	"fmt"
	"os"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/kit"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/surface"
)

const (
	// WidgetKey is the SDK widget key and root kit.View ID used to bridge
	// composer prediction choices to `piglets/pig-tern/frontend`.
	WidgetKey = "omp.composer.prediction"
	// ChoiceIDPrefix is the ID prefix for each choice child node (`omp.composer.prediction.choice#<i>`).
	ChoiceIDPrefix = "omp.composer.prediction.choice#"
	// StatusKey is the optional plain-PTY status bar key emitted only when
	// opt-in env var `PIG_PREDICTION_PTY_HINT` is enabled on non-Tern surfaces.
	StatusKey = "omp:prediction"
	// EnvPlainPTYHint opts plain-terminal sessions into a compact status-bar
	// prediction hint. Off by default so plain-terminal ANSI proofs are never
	// altered.
	EnvPlainPTYHint = "PIG_PREDICTION_PTY_HINT"
	// maxPlainPTYHintRunes caps the single-line status-bar hint width.
	maxPlainPTYHintRunes = 64
)

// BuildNativeWidgetView constructs the structured `kit.View` carrying the
// prediction choices (most likely first) for Tern's native frontend.
// `pig-tern/frontend` extracts this node in `ompDockWidgetParts`, never draws
// it as visible dock text, and feeds `Field.Ghost` from its children.
// Returns (zero, false) when choices is empty.
func BuildNativeWidgetView(choices []string) (kit.View, bool) {
	if len(choices) == 0 {
		return kit.View{}, false
	}
	children := make([]kit.StackChild, 0, len(choices))
	for i, choice := range choices {
		text := strings.TrimSpace(choice)
		if text == "" {
			continue
		}
		children = append(children, &kit.Text{
			ID:   fmt.Sprintf("%s%d", ChoiceIDPrefix, i),
			Text: text,
		})
	}
	if len(children) == 0 {
		return kit.View{}, false
	}
	root := &kit.VStack{
		ID:       WidgetKey,
		Gap:      0,
		Children: children,
	}
	return kit.View{Root: root}, true
}

// FormatPlainPTYHint formats a compact single-line prediction hint suitable for
// a plain-PTY status slot when opt-in plain-terminal hints are enabled.
func FormatPlainPTYHint(choices []string) string {
	if len(choices) == 0 {
		return ""
	}
	first := strings.TrimSpace(choices[0])
	if first == "" {
		return ""
	}
	runes := []rune(first)
	if len(runes) > maxPlainPTYHintRunes {
		first = string(runes[:maxPlainPTYHintRunes-1]) + "…"
	}
	if len(choices) > 1 {
		return fmt.Sprintf("Next: %s (+%d)", first, len(choices)-1)
	}
	return "Next: " + first
}

func plainPTYHintEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvPlainPTYHint))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// publishWidget emits the hidden prediction widget on Tern's native surface.
// On plain-terminal (non-Tern) surfaces it is a no-op by default so
// plain-terminal scrollback and ANSI proofs are never polluted; when
// `PIG_PREDICTION_PTY_HINT` is explicitly enabled, it publishes a compact
// single-line hint to the status bar (`StatusKey`).
func publishWidget(ctx sdk.Context, choices []string) {
	if !ctx.HasUI() {
		return
	}
	if !surface.Native() {
		if plainPTYHintEnabled() {
			if hint := FormatPlainPTYHint(choices); hint != "" {
				ctx.SetStatus(StatusKey, hint)
			} else {
				ctx.ClearStatus(StatusKey)
			}
		}
		return
	}
	view, ok := BuildNativeWidgetView(choices)
	if !ok {
		_ = ctx.SetWidget(WidgetKey, nil)
		return
	}
	_ = ctx.SetWidget(WidgetKey, view)
}

// clearWidget removes any published prediction widget unconditionally (not
// gated on `surface.Native()`) so a Tern->terminal fallback never leaves a
// stale widget behind, and clears any optional plain-PTY status hint.
func clearWidget(ctx sdk.Context) {
	if !ctx.HasUI() {
		return
	}
	_ = ctx.SetWidget(WidgetKey, nil)
	if plainPTYHintEnabled() {
		ctx.ClearStatus(StatusKey)
	}
}
