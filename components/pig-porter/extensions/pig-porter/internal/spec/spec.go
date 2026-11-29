// Package spec defines the shared declarative contract for pig-porter suites.
// Any coding-agent Piglet (oh-my-pig, pig-hermes, copiglet, codex, claude-code)
// writes one JSON suite file describing its binary, upstream drop-in layout,
// real-binary E2E scenarios, interactive Tern visual/DOM checks, and allowlists.
package spec

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Suite is the top-level declarative verification specification for a Piglet port.
type Suite struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	// Agent identifies the target Piglet (e.g. "oh-my-pig", "pig-hermes", "copiglet", "codex", "claude-code").
	Agent string `json:"agent"`
	// Binary is the default path to the compiled Piglet binary (overridable via --bin or PORTER_BIN).
	Binary string `json:"binary,omitempty"`
	// UpstreamRef optionally pins the reference upstream binary & version for differential checks.
	UpstreamRef *UpstreamRef `json:"upstreamRef,omitempty"`
	// Protocol selects the mock LLM wire format: "openai" (default) or "anthropic".
	Protocol string `json:"protocol,omitempty"`
	// Model configures the deterministic loopback mock model (provider, id, name, reasoning).
	Model ModelSpec `json:"model,omitempty"`
	// DropIn declares read-only upstream coexistence contracts (~/.omp, ~/.hermes, ~/.copilot, ~/.codex, ~/.claude).
	DropIn []DropInContract `json:"dropIn,omitempty"`
	// Scenarios are headless real-binary E2E cases exercising tools, slash commands, modes, and settings.
	Scenarios []Scenario `json:"scenarios,omitempty"`
	// TernSuites are interactive real-Tern (`tern serve`) visual + DOM + keystroke/action scenarios.
	TernSuites []TernScenario `json:"ternSuites,omitempty"`
	// AllowlistFile optionally points to a classified monotonic 0-stale allowlist JSON file.
	AllowlistFile string `json:"allowlistFile,omitempty"`
	// BaseDir is populated by LoadSuite with the directory containing the suite file.
	BaseDir string `json:"-"`
}

// UpstreamRef identifies a pinned reference binary outside auto-updating caches.
type UpstreamRef struct {
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	BinaryPath string   `json:"binaryPath,omitempty"`
	VersionCmd []string `json:"versionCmd,omitempty"`
	SHA256     string   `json:"sha256,omitempty"`
}

// ModelSpec defines the deterministic mock model registered in the isolated sandbox.
type ModelSpec struct {
	Provider      string `json:"provider,omitempty"`      // default "porter"
	ID            string `json:"id,omitempty"`            // default "porter-1"
	Name          string `json:"name,omitempty"`          // default "Porter 1"
	APIKey        string `json:"apiKey,omitempty"`        // default "porter-test-key"
	Reasoning     bool   `json:"reasoning,omitempty"`     // default true
	ContextWindow int    `json:"contextWindow,omitempty"` // default 128000
	MaxTokens     int    `json:"maxTokens,omitempty"`     // default 4096
}

// Defaults fills zero values on ModelSpec.
func (m ModelSpec) Defaults() ModelSpec {
	if m.Provider == "" {
		m.Provider = "porter"
	}
	if m.ID == "" {
		m.ID = "porter-1"
	}
	if m.Name == "" {
		m.Name = "Porter 1"
	}
	if m.APIKey == "" {
		m.APIKey = "porter-test-key"
	}
	if m.ContextWindow <= 0 {
		m.ContextWindow = 128000
	}
	if m.MaxTokens <= 0 {
		m.MaxTokens = 4096
	}
	return m
}

// DropInContract verifies that a Piglet reads an upstream tool's config/session
// directory read-only, lets Piglet-owned files win on conflict, survives
// malformed upstream files non-fatally, and NEVER mutates upstream files.
type DropInContract struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	// UpstreamFiles are seeded relative to the isolated sandbox HOME before launch.
	// Every seeded upstream file is hashed before and after execution and MUST stay byte-identical.
	UpstreamFiles map[string]string `json:"upstreamFiles"`
	// PigFiles are optional Piglet-side files seeded relative to the isolated sandbox HOME (or PIG_CODING_AGENT_DIR via {{AGENT_DIR}}).
	PigFiles map[string]string `json:"pigFiles,omitempty"`
	// WorkspaceFiles are optional repo files seeded relative to the sandbox workspace (e.g. ".omp/config.yml", ".pig/config.yml").
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
	// TrustWorkspace controls whether the sandbox workspace is marked trusted in trust.json (default true).
	TrustWorkspace *bool `json:"trustWorkspace,omitempty"`
	// ExtraArgs are extra CLI flags passed to the Piglet binary (e.g. ["--continue"]).
	ExtraArgs []string `json:"extraArgs,omitempty"`
	// Env adds scenario-specific environment variables.
	Env map[string]string `json:"env,omitempty"`
	// Turns scripts the deterministic mock LLM conversation.
	Turns []TurnSpec `json:"turns"`
	// Prompt is the user prompt passed to print mode (`-p`).
	Prompt string `json:"prompt,omitempty"`
	// Expect validates tool results, final text, requests sent to the mock LLM, and filesystem invariants.
	Expect ExpectSpec `json:"expect"`
}

// Scenario describes one offline real-binary E2E test case.
type Scenario struct {
	ID             string            `json:"id"`
	Description    string            `json:"description,omitempty"`
	Protocol       string            `json:"protocol,omitempty"` // overrides Suite.Protocol
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
	HomeFiles      map[string]string `json:"homeFiles,omitempty"`
	AgentFiles     map[string]string `json:"agentFiles,omitempty"`
	InitGit        bool              `json:"initGit,omitempty"`
	TrustWorkspace *bool             `json:"trustWorkspace,omitempty"`
	ExtraArgs      []string          `json:"extraArgs,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Prompt         string            `json:"prompt,omitempty"`
	TimeoutSec     int               `json:"timeoutSec,omitempty"`
	Turns          []TurnSpec        `json:"turns"`
	// ChildTurns optionally scripts responses for subagent/background child LLM calls.
	ChildTurns []TurnSpec `json:"childTurns,omitempty"`
	// PredictionReply optionally scripts responses for ephemeral side turns (e.g. <composer-prediction>).
	PredictionReply string     `json:"predictionReply,omitempty"`
	Expect          ExpectSpec `json:"expect"`
}

// TurnSpec scripts one assistant turn returned by the deterministic mock LLM.
type TurnSpec struct {
	ToolCalls []ToolCallSpec `json:"toolCalls,omitempty"`
	Text      string         `json:"text,omitempty"`
	Thinking  string         `json:"thinking,omitempty"`
	DelayMs   int            `json:"delayMs,omitempty"`
	// StatusCode optionally injects an HTTP error (e.g. 400) for error-banner testing.
	StatusCode int    `json:"statusCode,omitempty"`
	ErrorBody  string `json:"errorBody,omitempty"`
}

// ToolCallSpec is one scripted tool call emitted by the mock LLM.
type ToolCallSpec struct {
	ID        string         `json:"id,omitempty"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// ExpectSpec declares observable assertions for a Scenario or DropInContract.
type ExpectSpec struct {
	ExitCode             *int              `json:"exitCode,omitempty"`
	ToolsPresent         []string          `json:"toolsPresent,omitempty"`
	ToolsAbsent          []string          `json:"toolsAbsent,omitempty"`
	ChildToolsPresent    []string          `json:"childToolsPresent,omitempty"`
	FinalTextContains    []string          `json:"finalTextContains,omitempty"`
	FinalTextNotContains []string          `json:"finalTextNotContains,omitempty"`
	ToolResultContains   map[string]string `json:"toolResultContains,omitempty"`
	ToolResultIsError    map[string]bool   `json:"toolResultIsError,omitempty"`
	RequestBodyContains  []string          `json:"requestBodyContains,omitempty"`
	FilesExist           []string          `json:"filesExist,omitempty"`
	FilesAbsent          []string          `json:"filesAbsent,omitempty"`
	FilesContain         map[string]string `json:"filesContain,omitempty"`
	RequireZeroNet       *bool             `json:"requireZeroNet,omitempty"`
	RequireZeroLeaks     *bool             `json:"requireZeroLeaks,omitempty"`
}

// TernScenario drives a real Piglet binary inside real headless `tern serve`
// (without `sf-still` when testing post-animation visuals!) and asserts live
// TSP wire nodes, layout computed styles (`opacity`, `rect`), PNG non-empty
// renders, and interactive keystrokes/actions.
type TernScenario struct {
	ID             string            `json:"id"`
	Description    string            `json:"description,omitempty"`
	Theme          string            `json:"theme,omitempty"` // "dark" (default) or "light"
	Width          int               `json:"width,omitempty"` // default 1280
	Height         int               `json:"height,omitempty"`
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
	HomeFiles      map[string]string `json:"homeFiles,omitempty"`
	AgentFiles     map[string]string `json:"agentFiles,omitempty"`
	ExtraArgs      []string          `json:"extraArgs,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Turns          []TurnSpec        `json:"turns,omitempty"`
	ChildTurns     []TurnSpec        `json:"childTurns,omitempty"`
	// PredictionReply scripts the reply for `<composer-prediction>` side turns.
	PredictionReply string `json:"predictionReply,omitempty"`
	// WaitReadyNeedle waits until the TSP log contains this substring (default `"omp.welcome"`).
	WaitReadyNeedle string     `json:"waitReadyNeedle,omitempty"`
	TimeoutSec      int        `json:"timeoutSec,omitempty"`
	Steps           []TernStep `json:"steps"`
}

// TernStep is one interactive action or assertion inside a TernScenario.
type TernStep struct {
	Name string `json:"name"`
	// Action: "sleep" | "type" | "key" | "click" | "shot" | "wait_tsp" | "wait_turn" | "assert_layout" | "assert_tsp"
	Action string `json:"action"`
	// Text is used by "type", "key", "wait_tsp", "shot" (shot name).
	Text string `json:"text,omitempty"`
	// Ms is used by "sleep" or as timeout for "wait_tsp" / "wait_turn".
	Ms int `json:"ms,omitempty"`
	// TurnTarget is used by "wait_turn" (wait until mock LLM completed >= TurnTarget turns with 0 in-flight).
	TurnTarget int `json:"turnTarget,omitempty"`
	// LayoutChecks runs computed-style / bounding-box assertions against the latest `shot` layout.json.
	LayoutChecks []LayoutAssertion `json:"layoutChecks,omitempty"`
	// TspContains / TspNotContains assert substrings in the recorded TSP wire log.
	TspContains    []string `json:"tspContains,omitempty"`
	TspNotContains []string `json:"tspNotContains,omitempty"`
	// RequireZeroStylesheetErrors fails if Tern emitted any stylesheet error event on the TSP wire.
	RequireZeroStylesheetErrors bool `json:"requireZeroStylesheetErrors,omitempty"`
}

// LayoutAssertion checks computed style/geometry of elements in Tern's `<shot>.layout.json`.
// This catches visual regressions invisible to TSP wire diffs — e.g. Tern 0.9.37's CSS
// shader setting `.sf-img-svg { opacity: 0 }` over `omp.welcome.logo`.
type LayoutAssertion struct {
	// PathContains matches any element whose `path` contains this substring.
	PathContains string `json:"pathContains"`
	// PathExcludes optionally skips elements whose `path` contains this substring (e.g. "rect").
	PathExcludes string   `json:"pathExcludes,omitempty"`
	MinMatches   int      `json:"minMatches,omitempty"`
	MaxMatches   *int     `json:"maxMatches,omitempty"`
	MinOpacity   *float64 `json:"minOpacity,omitempty"`
	MaxOpacity   *float64 `json:"maxOpacity,omitempty"`
	MinWidth     *float64 `json:"minWidth,omitempty"`
	MinHeight    *float64 `json:"minHeight,omitempty"`
}

// LoadSuite parses a JSON suite file and validates required fields.
func LoadSuite(path string) (*Suite, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve suite path: %w", err)
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read suite %s: %w", abs, err)
	}
	var s Suite
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("parse suite %s: %w", abs, err)
	}
	if s.Version == 0 {
		s.Version = 1
	}
	if strings.TrimSpace(s.Name) == "" {
		s.Name = strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	}
	if s.Protocol == "" {
		s.Protocol = "openai"
	}
	if s.Protocol != "openai" && s.Protocol != "anthropic" {
		return nil, fmt.Errorf("suite %s: unsupported protocol %q (want openai or anthropic)", abs, s.Protocol)
	}
	s.Model = s.Model.Defaults()
	s.BaseDir = filepath.Dir(abs)
	return &s, nil
}
