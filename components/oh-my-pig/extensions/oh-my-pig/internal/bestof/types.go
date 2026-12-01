// Package bestof ports wolfiesch/omp-best-of in pure Go stdlib + PiG SDK:
// fan out N isolated git worktree candidate subagents for a coding task,
// filter failed/empty candidates, rank survivors via a position-bias-free
// sampled pairwise LLM verifier, persist inspectable artifacts under
// `<localRoot>/best-of/<runID>/`, and optionally `--apply` the winner only
// when the parent repository HEAD and working tree remain unchanged.
package bestof

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	DefaultCandidates  = 3
	MinCandidates      = 2
	MaxCandidates      = 8
	DefaultMaxPairs    = 12
	MaxDiffPromptChars = 24_000
	MaxTrajPromptChars = 6_000
	BestOfCommandUsage = "Usage: /best-of [--n N] [--apply] [--model M] [--thinking T] [--verifier-model VM] [--verifier-thinking VT] <task>"
)

// Cross-area hooks wired once by the integrator (wiring.go).
var (
	// Setting reads an extension setting key for ctx's session.
	Setting func(ctx sdk.Context, key string) any

	// ResolveModelRole resolves a model selector (e.g. "@slow", "anthropic/claude-sonnet-4-5:high")
	// to provider, model ID, and optional thinking level.
	ResolveModelRole func(ctx sdk.Context, selector string) (provider, id, thinking string, ok bool)

	// LocalRoot resolves the session's `local://` artifacts root directory.
	LocalRoot func(ctx sdk.Context) (string, bool)

	// SpawnCandidate executes one candidate subagent inside req.WorktreeDir.
	// Wired by the integrator to internal/agents.
	SpawnCandidate func(goCtx context.Context, sdkCtx sdk.Context, req CandidateRequest) (CandidateResult, error)

	// CompleteVerifier executes one pairwise verifier completion.
	// When nil, defaults to calling sdkCtx.Complete in a goroutine with goCtx cancellation select.
	CompleteVerifier func(goCtx context.Context, sdkCtx sdk.Context, modelObj, req, auth map[string]any) (json.RawMessage, error)
)

// Options holds parsed `/best-of` command arguments.
type Options struct {
	N                int
	Apply            bool
	Model            string
	Thinking         string
	VerifierModel    string
	VerifierThinking string
	Task             string
	Cancel           bool
}

// CandidateRequest is passed to SpawnCandidate for each isolated candidate worktree.
type CandidateRequest struct {
	RunID         string
	Index         int    // 1-based candidate index (1..N)
	Total         int    // total candidate count N
	WorktreeDir   string // isolated detached git worktree directory
	BaseHeadSHA   string // parent repo HEAD SHA at preflight
	Task          string // user task prompt
	Model         string // optional --model selector
	Thinking      string // optional --thinking level
	CandidateName string // e.g. "BestOfCand1"
}

// CandidateResult captures the subagent's execution outcome inside its isolated worktree.
type CandidateResult struct {
	AgentID    string `json:"agentId,omitempty"`
	ExitCode   int    `json:"exitCode"`
	Error      string `json:"error,omitempty"`
	Trajectory string `json:"trajectory,omitempty"` // concise summary of actions/output
	Output     string `json:"output,omitempty"`     // final assistant reply/report
	DurationMs int64  `json:"durationMs,omitempty"`
}

// CandidateOutcome records the complete post-execution state of one candidate.
type CandidateOutcome struct {
	Index           int             `json:"index"`
	CandidateID     string          `json:"candidateId"`
	Result          CandidateResult `json:"result"`
	Diff            string          `json:"-"`
	DiffBytes       int             `json:"diffBytes"`
	DiffFiles       []string        `json:"diffFiles,omitempty"`
	Survived        bool            `json:"survived"`
	ExclusionReason string          `json:"exclusionReason,omitempty"`
	PatchFile       string          `json:"patchFile,omitempty"`
	MetaFile        string          `json:"metaFile,omitempty"`
	DurationMs      int64           `json:"durationMs"`
}

// PairMatch records one pairwise LLM verifier comparison.
type PairMatch struct {
	MatchIndex int    `json:"matchIndex"`
	CandidateA int    `json:"candidateA"` // candidate index shown as slot A
	CandidateB int    `json:"candidateB"` // candidate index shown as slot B
	Swapped    bool   `json:"swapped"`    // true if canonical (low,high) was presented as (high,low)
	Winner     int    `json:"winner"`     // winning candidate index, or 0 for tie
	SlotWinner string `json:"slotWinner"` // "A", "B", or "TIE"
	Confidence string `json:"confidence,omitempty"`
	Rationale  string `json:"rationale,omitempty"`
	Decided    bool   `json:"decided"` // true when verifier returned a valid parsed verdict (A/B/TIE)
	Error      string `json:"error,omitempty"`
}

// RankedCandidate holds final leaderboard stats for one surviving candidate.
type RankedCandidate struct {
	Rank        int     `json:"rank"`
	Index       int     `json:"index"`
	CandidateID string  `json:"candidateId"`
	Wins        int     `json:"wins"`
	Losses      int     `json:"losses"`
	Ties        int     `json:"ties"`
	Comparisons int     `json:"comparisons"`
	Score       float64 `json:"score"` // wins + 0.5*ties
	WinRate     float64 `json:"winRate"`
	DiffBytes   int     `json:"diffBytes"`
	DiffFiles   int     `json:"diffFiles"`
	PatchFile   string  `json:"patchFile,omitempty"`
}

// VerifierReport captures the full pairwise tournament outcome.
type VerifierReport struct {
	Seed        int64             `json:"seed"`
	Model       string            `json:"model,omitempty"`
	Thinking    string            `json:"thinking,omitempty"`
	Skipped     bool              `json:"skipped"`
	SkipReason  string            `json:"skipReason,omitempty"`
	Matches     []PairMatch       `json:"matches,omitempty"`
	Leaderboard []RankedCandidate `json:"leaderboard,omitempty"`
	WinnerIndex int               `json:"winnerIndex"`
}

// RunReport summarizes an entire `/best-of` execution.
type RunReport struct {
	RunID        string             `json:"runId"`
	Task         string             `json:"task"`
	RepoRoot     string             `json:"repoRoot"`
	BaseHeadSHA  string             `json:"baseHeadSha"`
	StartedAt    time.Time          `json:"startedAt"`
	FinishedAt   time.Time          `json:"finishedAt"`
	Options      Options            `json:"options"`
	Candidates   []CandidateOutcome `json:"candidates"`
	Survivors    int                `json:"survivors"`
	Verifier     VerifierReport     `json:"verifier"`
	WinnerIndex  int                `json:"winnerIndex"`
	Applied      bool               `json:"applied"`
	ApplyRefused bool               `json:"applyRefused"`
	ApplyMessage string             `json:"applyMessage,omitempty"`
	ArtifactDir  string             `json:"artifactDir,omitempty"`
	SummaryFile  string             `json:"summaryFile,omitempty"`
	VerifierFile string             `json:"verifierFile,omitempty"`
}

// ParseArgs parses `/best-of` command arguments:
// `/best-of [--n N] [--apply] [--model M] [--thinking T] [--verifier-model VM] [--verifier-thinking VT] <task>`
// Also supports `/best-of cancel` to cancel an active run in the current session.
func ParseArgs(args string) (Options, error) {
	opts := Options{
		N: DefaultCandidates,
	}
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return opts, fmt.Errorf("%s", BestOfCommandUsage)
	}
	if strings.EqualFold(trimmed, "cancel") || trimmed == "--cancel" {
		opts.Cancel = true
		return opts, nil
	}

	pos := 0
	n := len(args)
	skipSpace := func() {
		for pos < n && (args[pos] == ' ' || args[pos] == '\t' || args[pos] == '\n' || args[pos] == '\r') {
			pos++
		}
	}
	// scanToken reads one leading flag/value token starting at pos, returning
	// its unquoted value and the new offset after the token.
	scanToken := func(start int) (val string, end int) {
		i := start
		var cur strings.Builder
		inSingle := false
		inDouble := false
		escaped := false
		for i < n {
			ch := args[i]
			if escaped {
				cur.WriteByte(ch)
				escaped = false
				i++
				continue
			}
			if ch == '\\' && !inSingle {
				escaped = true
				i++
				continue
			}
			if ch == '\'' && !inDouble {
				inSingle = !inSingle
				i++
				continue
			}
			if ch == '"' && !inSingle {
				inDouble = !inDouble
				i++
				continue
			}
			if !inSingle && !inDouble && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') {
				break
			}
			cur.WriteByte(ch)
			i++
		}
		if escaped {
			cur.WriteByte('\\')
		}
		return cur.String(), i
	}

	for {
		skipSpace()
		if pos >= n {
			break
		}
		// If the next character doesn't start a flag (or is a lone "-"), the
		// remainder of args is verbatim task text.
		if args[pos] != '-' {
			break
		}
		tok, nextPos := scanToken(pos)
		if tok == "-" {
			break
		}
		if tok == "--" {
			pos = nextPos
			break
		}

		flagName, inlineVal, hasInline := strings.Cut(tok, "=")
		nextVal := func(name string) (string, error) {
			if hasInline {
				v := strings.TrimSpace(inlineVal)
				if v == "" {
					return "", fmt.Errorf("missing value for %s\n%s", name, BestOfCommandUsage)
				}
				pos = nextPos
				return v, nil
			}
			pos = nextPos
			skipSpace()
			if pos >= n {
				return "", fmt.Errorf("missing value for %s\n%s", name, BestOfCommandUsage)
			}
			v, valEnd := scanToken(pos)
			v = strings.TrimSpace(v)
			if v == "" {
				return "", fmt.Errorf("missing value for %s\n%s", name, BestOfCommandUsage)
			}
			pos = valEnd
			return v, nil
		}

		switch flagName {
		case "--n", "-n":
			val, err := nextVal(flagName)
			if err != nil {
				return opts, err
			}
			cnt, err := strconv.Atoi(val)
			if err != nil || cnt < 1 {
				return opts, fmt.Errorf("invalid candidate count %q (expected integer %d..%d)\n%s", val, MinCandidates, MaxCandidates, BestOfCommandUsage)
			}
			opts.N = clampCandidates(cnt)
		case "--apply":
			if hasInline {
				b, err := strconv.ParseBool(inlineVal)
				if err != nil {
					return opts, fmt.Errorf("invalid boolean for --apply: %q\n%s", inlineVal, BestOfCommandUsage)
				}
				opts.Apply = b
			} else {
				opts.Apply = true
			}
			pos = nextPos
		case "--model", "-m":
			val, err := nextVal(flagName)
			if err != nil {
				return opts, err
			}
			opts.Model = val
		case "--thinking", "-t":
			val, err := nextVal(flagName)
			if err != nil {
				return opts, err
			}
			if !isValidThinkingLevel(val) {
				return opts, fmt.Errorf("invalid thinking level %q (allowed: off, minimal, low, medium, high, xhigh, max, auto)\n%s", val, BestOfCommandUsage)
			}
			opts.Thinking = strings.ToLower(val)
		case "--verifier-model":
			val, err := nextVal(flagName)
			if err != nil {
				return opts, err
			}
			opts.VerifierModel = val
		case "--verifier-thinking":
			val, err := nextVal(flagName)
			if err != nil {
				return opts, err
			}
			if !isValidThinkingLevel(val) {
				return opts, fmt.Errorf("invalid verifier thinking level %q (allowed: off, minimal, low, medium, high, xhigh, max, auto)\n%s", val, BestOfCommandUsage)
			}
			opts.VerifierThinking = strings.ToLower(val)
		default:
			return opts, fmt.Errorf("unknown flag %q\n%s", tok, BestOfCommandUsage)
		}
	}

	opts.Task = strings.TrimSpace(args[pos:])
	if opts.Task == "" {
		return opts, fmt.Errorf("task prompt is required\n%s", BestOfCommandUsage)
	}
	return opts, nil
}

func isValidThinkingLevel(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max", "auto", "lo", "med", "hi":
		return true
	default:
		return false
	}
}

func clampCandidates(n int) int {
	if n < MinCandidates {
		return MinCandidates
	}
	if n > MaxCandidates {
		return MaxCandidates
	}
	return n
}

// defaultComplete invokes sdkCtx.Complete in a goroutine so goCtx cancellation
// immediately unblocks the caller.
func defaultComplete(goCtx context.Context, sdkCtx sdk.Context, modelObj, req, auth map[string]any) (json.RawMessage, error) {
	if err := goCtx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan result, 1)
	go func() {
		raw, err := sdkCtx.Complete(modelObj, req, auth)
		ch <- result{raw: raw, err: err}
	}()
	select {
	case <-goCtx.Done():
		return nil, goCtx.Err()
	case r := <-ch:
		return r.raw, r.err
	}
}
