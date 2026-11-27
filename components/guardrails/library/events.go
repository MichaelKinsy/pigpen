package guardrails

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Event and payload shapes shared with other extensions
// (src/shared/events.ts). The channel names are the upstream ones: another
// extension (or a Pi one) listens on them, so they cannot be renamed.

const (
	GUARDRAILS_ACTION_BLOCKED_EVENT      = "guardrails:action:blocked"
	GUARDRAILS_RISK_DETECTED_EVENT       = "guardrails:risk:detected"
	GUARDRAILS_FEATURE_REQUEST_EVENT     = "guardrails:feature:request"
	GUARDRAILS_FEATURE_REGISTER_EVENT    = "guardrails:feature:register"
	GUARDRAILS_PROMPT_OPENED_EVENT       = "guardrails:prompt:opened"
	GUARDRAILS_PROMPT_CLOSED_EVENT       = "guardrails:prompt:closed"
	GUARDRAILS_ACTION_PROMPTED_EVENT     = "guardrails:action:prompted" // deprecated alias of PROMPT_OPENED
	GUARDRAILS_DELEGATE_REQUEST_EVENT    = "guardrails:delegate:request"
	GUARDRAILS_DELEGATE_REGISTER_EVENT   = "guardrails:delegate:register"
	GUARDRAILS_DECISION_DELEGATED_EVENT  = "guardrails:decision:delegated"
	guardrailsSource                     = "guardrails"
)

// EventBus is the part of pi.events the extensions use. The SDK's EventBus
// carries a Context and returns errors; the extension adapts it.
type EventBus interface {
	On(channel string, handler func(data any)) (unsubscribe func())
	Emit(channel string, data any)
}

// Action is what a guardrail judges: a file path or a bash command
// (src/core/types.ts).
type Action struct {
	Kind       string `json:"kind"` // "file" or "command"
	Path       string `json:"path,omitempty"`
	Command    string `json:"command,omitempty"`
	Origin     string `json:"origin,omitempty"`
	Unresolved bool   `json:"unresolved,omitempty"`
}

// Safety is a rule's verdict about an action.
type Safety struct {
	Kind     string `json:"kind"` // "safe" or "dangerous"
	Action   Action `json:"action,omitempty"`
	Key      string `json:"key,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Metadata any    `json:"metadata,omitempty"`
}

// EventContext is the tool call an event is about.
type EventContext struct {
	ToolName string         `json:"toolName,omitempty"`
	Input    map[string]any `json:"input,omitempty"`
}

type EventBase struct {
	Source    string `json:"source"`
	Timestamp string `json:"timestamp"`
}

type FeatureRequestPayload struct {
	EventBase
}

type FeatureRegisterPayload struct {
	EventBase
	Feature struct {
		ID string `json:"id"`
	} `json:"feature"`
}

type BlockInfo struct {
	Source   string `json:"source"`
	Metadata any    `json:"metadata,omitempty"`
}

type ActionBlockedPayload struct {
	EventBase
	Feature string        `json:"feature"`
	Action  Action        `json:"action"`
	Reason  string        `json:"reason"`
	Block   BlockInfo     `json:"block"`
	Context *EventContext `json:"context,omitempty"`
}

// Prompt is the dialog a guardrail raised. ID correlates a prompt with its
// close event; the deprecated alias payload omits it.
type Prompt struct {
	Kind     string `json:"kind"` // "confirmation" or "permission"
	Metadata any    `json:"metadata,omitempty"`
	ID       string `json:"id,omitempty"`
}

// PromptEventDetails is what a prompt event says about the flagged action.
type PromptEventDetails struct {
	Feature string        `json:"feature"`
	Action  Action        `json:"action"`
	Reason  string        `json:"reason"`
	Prompt  Prompt        `json:"prompt"`
	Context *EventContext `json:"context,omitempty"`
}

// ActionPromptedPayload is the deprecated shape: the prompt carries no ID.
type ActionPromptedPayload struct {
	EventBase
	PromptEventDetails
}

// PromptOpenedPayload is the current shape: the prompt carries an ID.
type PromptOpenedPayload struct {
	EventBase
	PromptEventDetails
}

type PromptClosedPayload struct {
	EventBase
	Feature string `json:"feature"`
	Prompt  struct {
		ID string `json:"id"`
	} `json:"prompt"`
}

type RiskDetectedPayload struct {
	EventBase
	Feature string        `json:"feature"`
	Risk    Safety        `json:"risk"`
	Context *EventContext `json:"context,omitempty"`
}

// isoNow is a JavaScript Date.toISOString value: millisecond precision, Z.
func isoNow() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// newUUID is a v4 UUID string (node:crypto randomUUID).
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func CreateFeatureRequestPayload() FeatureRequestPayload {
	return FeatureRequestPayload{EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()}}
}

func CreateFeatureRegisterPayload(feature string) FeatureRegisterPayload {
	payload := FeatureRegisterPayload{EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()}}
	payload.Feature.ID = feature
	return payload
}

func CreatePromptOpenedPayload(details PromptEventDetails) PromptOpenedPayload {
	details.Prompt.ID = newUUID()
	return PromptOpenedPayload{
		EventBase:          EventBase{Source: guardrailsSource, Timestamp: isoNow()},
		PromptEventDetails: details,
	}
}

func CreatePromptClosedPayload(opened PromptOpenedPayload) PromptClosedPayload {
	closed := PromptClosedPayload{
		EventBase: EventBase{Source: guardrailsSource, Timestamp: isoNow()},
		Feature:   opened.Feature,
	}
	closed.Prompt.ID = opened.Prompt.ID
	return closed
}

// SetupLegacyPromptEventAlias forwards every prompt-opened event of feature to
// the deprecated prompted channel, with the prompt ID dropped. The returned
// function unsubscribes; the extension calls it on session shutdown.
func SetupLegacyPromptEventAlias(bus EventBus, feature string) func() {
	return bus.On(GUARDRAILS_PROMPT_OPENED_EVENT, func(data any) {
		opened, ok := data.(PromptOpenedPayload)
		if !ok {
			return
		}
		if opened.Feature != feature || opened.Prompt.ID == "" {
			return
		}
		legacy := opened.PromptEventDetails
		legacy.Prompt.ID = ""
		bus.Emit(GUARDRAILS_ACTION_PROMPTED_EVENT, ActionPromptedPayload{
			EventBase:          EventBase{Source: guardrailsSource, Timestamp: isoNow()},
			PromptEventDetails: legacy,
		})
	})
}
