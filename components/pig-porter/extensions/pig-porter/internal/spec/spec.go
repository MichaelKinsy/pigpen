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
	// PTYSuites are interactive POSIX PTY + VT100 2D cell-grid scenarios (keystrokes, SIGWINCH resize, spatial assertions).
	PTYSuites []PTYScenario `json:"ptySuites,omitempty"`
	// DiffSuites are dual-lane upstream-vs-port differential verification scenarios.
	DiffSuites []DiffScenario `json:"diffSuites,omitempty"`
	// AllowlistFile optionally points to a classified monotonic 0-stale allowlist JSON file.
	AllowlistFile string `json:"allowlistFile,omitempty"`
	// PortMapFile optionally points to a derived completeness portmap JSON file.
	PortMapFile string `json:"portMapFile,omitempty"`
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
	MockHeader    string `json:"apiKey,omitempty"`        // default "porter-test-key"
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
	if m.MockHeader == "" {
		m.MockHeader = "porter-test-key"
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
	// AllowModifiedFiles lists upstream file paths (relative to sandbox HOME) that are permitted to be modified.
	AllowModifiedFiles []string `json:"allowModifiedFiles,omitempty"`
	// ExpectAppendOnly lists upstream file paths (relative to sandbox HOME) that MUST preserve their
	// exact pre-run bytes as a prefix and be strictly longer after execution (append-only session write-back).
	ExpectAppendOnly []string `json:"expectAppendOnly,omitempty"`
	// AllowNewFiles lists file paths (relative to sandbox HOME) permitted to be newly created inside seeded upstream directories.
	AllowNewFiles []string `json:"allowNewFiles,omitempty"`
	// PigFiles are optional Piglet-side files seeded relative to the isolated sandbox HOME (or PIG_CODING_AGENT_DIR via {{AGENT_DIR}}).
	PigFiles map[string]string `json:"pigFiles,omitempty"`
	// WorkspaceFiles are optional repo files seeded relative to the sandbox workspace (e.g. ".omp/config.yml", ".pig/config.yml").
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
	TrustWorkspace *bool             `json:"trustWorkspace,omitempty"`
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

// PTYScenario drives a real Piglet binary inside a real POSIX pseudo-terminal
// coupled with a 2D VT100/ANSI cell grid, supporting live keystrokes, TIOCSWINSZ +
// SIGWINCH resizes, spatial row-ordering assertions, truecolor/SGR verification,
// clean exit checks, 0-network egress, and 0 leaked PIDs.
type PTYScenario struct {
	ID             string            `json:"id"`
	Description    string            `json:"description,omitempty"`
	Rows           int               `json:"rows,omitempty"` // default 36
	Cols           int               `json:"cols,omitempty"` // default 120
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
	HomeFiles      map[string]string `json:"homeFiles,omitempty"`
	AgentFiles     map[string]string `json:"agentFiles,omitempty"`
	ExtraArgs      []string          `json:"extraArgs,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Turns          []TurnSpec        `json:"turns,omitempty"`
	ChildTurns     []TurnSpec        `json:"childTurns,omitempty"`
	TimeoutSec     int               `json:"timeoutSec,omitempty"`
	Steps          []PTYStep         `json:"steps"`
	// ExpectExitCode verifies the child's exit code if the steps close the process
	// (e.g. via `/quit` or `Ctrl+C`); if nil, clean teardown is performed automatically.
	ExpectExitCode   *int  `json:"expectExitCode,omitempty"`
	RequireZeroNet   *bool `json:"requireZeroNet,omitempty"`
	RequireZeroLeaks *bool `json:"requireZeroLeaks,omitempty"`
}

// PTYStep is one interactive action or VT100 grid assertion inside a PTYScenario.
type PTYStep struct {
	Name string `json:"name"`
	// Action: "wait_settle" | "type" | "key" | "sleep" | "resize" | "assert_grid" | "wait_exit"
	Action string `json:"action"`
	// Text is used by "type", "key" (e.g. "Enter", "Esc", "Backspace", "Ctrl+C"), or "wait_settle".
	Text string `json:"text,omitempty"`
	// Repeat repeats a "key" action N times (default 1).
	Repeat int `json:"repeat,omitempty"`
	// Ms is used by "sleep" or as timeout for "wait_settle" / "wait_exit".
	Ms int `json:"ms,omitempty"`
	// SettleQuietMs and MinWaitMs tune "wait_settle" quiescence detection.
	SettleQuietMs int `json:"settleQuietMs,omitempty"`
	MinWaitMs     int `json:"minWaitMs,omitempty"`
	// WaitFor lists substrings that "wait_settle" waits to see on the rendered VT100 grid.
	WaitFor []string `json:"waitFor,omitempty"`
	// Rows and Cols are used by "resize" (TIOCSWINSZ + SIGWINCH).
	Rows int `json:"rows,omitempty"`
	Cols int `json:"cols,omitempty"`
	// GridAssertions run spatial/text/SGR checks against the current VT100 cell grid.
	Contains               []string           `json:"contains,omitempty"`
	ContainsAny            []string           `json:"containsAny,omitempty"`
	NotContains            []string           `json:"notContains,omitempty"`
	CaseInsensitive        bool               `json:"caseInsensitive,omitempty"`
	Above                  []PTYRowOrderCheck `json:"above,omitempty"`
	RequireTrueColor       bool               `json:"requireTrueColor,omitempty"`
	MinSGRCount            int                `json:"minSGRCount,omitempty"`
	RequireAlive           bool               `json:"requireAlive,omitempty"`
	RequireNoColor         bool               `json:"requireNoColor,omitempty"`
	RequireBoxSymmetry     bool               `json:"requireBoxSymmetry,omitempty"`
	ForbidDoubleBox        bool               `json:"forbidDoubleBox,omitempty"`
	ForbidStockFooter      bool               `json:"forbidStockFooter,omitempty"`
	RequireComposerVisible bool               `json:"requireComposerVisible,omitempty"`
}

// PTYRowOrderCheck asserts that the row containing Upper renders strictly above
// (smaller 0-based row index) the row containing Lower on the VT100 cell grid.
type PTYRowOrderCheck struct {
	Upper           string `json:"upper"`
	Lower           string `json:"lower"`
	CaseInsensitive bool   `json:"caseInsensitive,omitempty"`
	// UseLastLower compares against FindLastRow(Lower) instead of FindRow(Lower).
	UseLastLower bool `json:"useLastLower,omitempty"`
}

// DiffScenario executes an identical scripted conversation against BOTH a pinned
// upstream binary (e.g. `hermes`, `omp`, `copilot`, `codex`, `claude`) and the
// compiled Piglet port, comparing advertised tools, tool JSON schemas, workspace
// files byte-for-byte, tool results, turn counts, and port 0-network hygiene.
type DiffScenario struct {
	ID             string            `json:"id"`
	Description    string            `json:"description,omitempty"`
	Protocol       string            `json:"protocol,omitempty"`
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
	Prompt         string            `json:"prompt"`
	Turns          []TurnSpec        `json:"turns"`
	ChildTurns     []TurnSpec        `json:"childTurns,omitempty"`
	TimeoutSec     int               `json:"timeoutSec,omitempty"`

	// Upstream configures how to launch the reference upstream binary.
	// Supported templates in Upstream.Args, Upstream.Env, Upstream.HomeFiles, Upstream.WorkspaceFiles:
	//   {{LLM_URL}}, {{HOME}}, {{WORK}}, {{WORK_DIR}}, {{TMP}}, {{TMP_DIR}}, {{PIG_HOME}}, {{AGENT_DIR}}, {{PROXY}}, {{PROXY_URL}}, {{PROMPT}}, {{MODEL_ID}}, {{API_KEY}}
	Upstream DiffLaneSpec `json:"upstream"`
	// Port optionally customizes the Piglet port lane (extra args, env, homeFiles).
	Port DiffPortSpec `json:"port,omitempty"`

	// SkipIfUpstreamMissing skips this diff case instead of failing when Upstream.Binary does not exist on disk.
	SkipIfUpstreamMissing bool `json:"skipIfUpstreamMissing,omitempty"`

	// Comparison policy.
	ToolAliases                map[string]string `json:"toolAliases,omitempty"`
	RequiredSharedTools        []string          `json:"requiredSharedTools,omitempty"`
	IgnoreUpstreamOnlyTools    []string          `json:"ignoreUpstreamOnlyTools,omitempty"`
	IgnorePortOnlyTools        []string          `json:"ignorePortOnlyTools,omitempty"`
	CompareSchemas             bool              `json:"compareSchemas,omitempty"`
	IgnoreSchemaTools          []string          `json:"ignoreSchemaTools,omitempty"`
	CompareFiles               *bool             `json:"compareFiles,omitempty"`
	IgnoreFilePaths            []string          `json:"ignoreFilePaths,omitempty"`
	RequireSameTurnCount       bool              `json:"requireSameTurnCount,omitempty"`
	RequirePortZeroNet         *bool             `json:"requirePortZeroNet,omitempty"`
	PortToolResultContains     map[string]string `json:"portToolResultContains,omitempty"`
	UpstreamToolResultContains map[string]string `json:"upstreamToolResultContains,omitempty"`
}

// DiffLaneSpec configures how to invoke the reference upstream binary inside its isolated sandbox.
type DiffLaneSpec struct {
	Binary         string            `json:"binary"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env,omitempty"`
	HomeFiles      map[string]string `json:"homeFiles,omitempty"`
	WorkspaceFiles map[string]string `json:"workspaceFiles,omitempty"`
}

// DiffPortSpec holds optional Piglet-lane overrides inside a DiffScenario.
type DiffPortSpec struct {
	ExtraArgs []string          `json:"extraArgs,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	HomeFiles map[string]string `json:"homeFiles,omitempty"`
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
	if err := validateSuiteIDs(&s, abs); err != nil {
		return nil, err
	}
	return &s, nil
}

// ValidateCaseID enforces that a scenario/contract/suite ID is a safe single path segment
// matching [A-Za-z0-9._-]+ (never ".", "..", or containing path separators).
func ValidateCaseID(kind, id string) error {
	if id == "" || id == "." || id == ".." {
		return fmt.Errorf("%s id %q is invalid (must match [A-Za-z0-9._-]+)", kind, id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("%s id %q contains invalid character %q (must match [A-Za-z0-9._-]+)", kind, id, c)
		}
	}
	return nil
}

func validateSuiteIDs(s *Suite, path string) error {
	for _, c := range s.DropIn {
		if err := ValidateCaseID("dropIn", c.ID); err != nil {
			return fmt.Errorf("suite %s: %w", path, err)
		}
	}
	for _, sc := range s.Scenarios {
		if err := ValidateCaseID("scenario", sc.ID); err != nil {
			return fmt.Errorf("suite %s: %w", path, err)
		}
	}
	for _, ts := range s.TernSuites {
		if err := ValidateCaseID("ternSuite", ts.ID); err != nil {
			return fmt.Errorf("suite %s: %w", path, err)
		}
	}
	for _, ps := range s.PTYSuites {
		if err := ValidateCaseID("ptySuite", ps.ID); err != nil {
			return fmt.Errorf("suite %s: %w", path, err)
		}
	}
	for _, ds := range s.DiffSuites {
		if err := ValidateCaseID("diffSuite", ds.ID); err != nil {
			return fmt.Errorf("suite %s: %w", path, err)
		}
	}
	return nil
}
