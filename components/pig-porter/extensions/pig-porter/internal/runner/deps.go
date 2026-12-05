package runner

import (
	"context"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/tern"
)

// NetAttempt records one blocked non-loopback network attempt captured by the refusing proxy.
type NetAttempt struct {
	Method string `json:"method"`
	Target string `json:"target"`
	Host   string `json:"host,omitempty"`
}

// CommandResult captures the exit status, streams, timing, and leak diagnostics of one binary run.
type CommandResult struct {
	ExitCode   int
	Stdout     string
	Stderr     string
	TimedOut   bool
	DurationMs int64
	LeakedPIDs []int
}

// RecordedLLMRequest captures one HTTP request observed by the deterministic mock LLM.
type RecordedLLMRequest struct {
	Role      string
	ToolNames []string
	RawBody   string
	Path      string
}

// SandboxEnv abstracts an isolated per-case execution sandbox (HOME, AgentDir, WorkDir,
// refusing proxy, and process-group/leak-tracked command execution).
type SandboxEnv interface {
	HomeDir() string
	PigHomeDir() string
	AgentDir() string
	WorkDir() string
	TmpDir() string
	ProxyURL() string
	RunTag() string

	WriteModelsAndConfig(llmURL, protocol string, model spec.ModelSpec, trustWorkspace bool) error
	SeedFiles(baseDir string, files map[string]string) error
	InitGitRepo() error
	CleanEnv(extra map[string]string) []string
	RunCmd(ctx context.Context, bin string, args []string, env []string, timeout time.Duration) (CommandResult, error)
	NetAttempts() []NetAttempt
	Close() error
}

// MockLLMConfig configures a deterministic loopback mock LLM instance for one case.
type MockLLMConfig struct {
	Protocol        string
	Model           spec.ModelSpec
	ParentMarker    string
	Turns           []spec.TurnSpec
	ChildTurns      []spec.TurnSpec
	PredictionReply string
}

// MockLLM abstracts the deterministic loopback mock LLM server.
type MockLLM interface {
	BaseURL(protocol string) string
	Snapshot() []RecordedLLMRequest
	WaitForTurns(target int, timeout time.Duration) error
	Close() error
}

// AllowlistVerifier optionally verifies citation references for a suite's allowlist file.
type AllowlistVerifier func(allowlistPath, repoRoot string) ([]string, error)

// TernDriverFactory constructs a Tern driver for one interactive TernScenario.
// When nil, runner uses tern.NewDriver directly.
type TernDriverFactory func(cfg tern.DriverConfig) (*tern.Driver, error)

// RunnerDeps injects external runtime factories so internal/runner compiles and tests
// cleanly with zero compile-time coupling to concrete sandbox/mockllm implementations.
type RunnerDeps struct {
	NewSandbox      func(baseDir, name string) (SandboxEnv, error)
	NewMockLLM      func(cfg MockLLMConfig) (MockLLM, error)
	VerifyAllowlist AllowlistVerifier
	// CheckAllowlistStale optionally checks non-optional allowlist entries against executed cases,
	// returning any stale/unmatched entries (for example entries referencing non-existent or unhit cases).
	CheckAllowlistStale func(allowlistPath string, executedCases map[string]string) ([]string, error)
	VerifyPortMap       func(portMapPath, repoRoot string, passedCases, declaredCases map[string]string) (summary string, violations []string, err error)
	NewTernDriver       TernDriverFactory
	// ReapTagged optionally reaps lingering child processes carrying PORTER_RUN_TAG after PTY/Tern runs.
	ReapTagged func(tag string) []int
	// TernBin optionally overrides the `tern` executable path used for TernSuites.
	TernBin string
}
