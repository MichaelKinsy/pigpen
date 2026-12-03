package modes

import (
	"fmt"
	"strings"
	"sync/atomic"
	"unicode"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/tern"
)

// Port of wolfiesch/omp-side (agent-side): `/side <question>` forks the current
// conversation context into a parallel side session with full conversational
// continuity (unlike `/tan`, which instructs the child to ignore prior parent
// work), without polluting the parent session's working context.

const (
	sideLabelPreviewLen = 80
	sideNameMaxChars    = 32
	sideBranchMaxChars  = 32_000
)

var sideSeq atomic.Int64

// SidePaneRequest is passed to OpenSidePane if a Tern pane opener hook is wired.
type SidePaneRequest struct {
	Name            string
	Question        string
	ContextSnapshot string
	Cwd             string
	SessionID       string
}

// SidePaneResult describes a newly opened native Tern side pane.
type SidePaneResult struct {
	PaneID  string
	AgentID string
}

// OpenSidePane optionally opens a native Tern side pane when running inside Tern.
// When nil (or when Tern pane opening is unavailable), `/side` transparently
// spawns a detached side subagent via `SpawnDetachedTask` and surfaces its exact
// `agent://<id>` and `history://<id>` handles.
var OpenSidePane func(ctx sdk.Context, req SidePaneRequest) (SidePaneResult, error)

// sideNameFromQuestion builds a clean PascalCase agent name (<= 32 chars) from
// the user's side question, falling back to `Side<N>`.
func sideNameFromQuestion(question string) string {
	var b strings.Builder
	inWord := false
	wordStart := true
	for _, r := range question {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if !inWord {
				inWord = true
				wordStart = true
			}
			next := r
			if wordStart {
				next = unicode.ToUpper(r)
				wordStart = false
			}
			if b.Len()+len(string(next)) > sideNameMaxChars {
				break
			}
			b.WriteRune(next)
		} else {
			inWord = false
		}
	}
	name := b.String()
	if name == "" {
		return fmt.Sprintf("Side%d", sideSeq.Add(1))
	}
	return name
}

func previewSideQuestion(question string) string {
	single := strings.Join(strings.Fields(question), " ")
	runes := []rune(single)
	if len(runes) <= sideLabelPreviewLen {
		return single
	}
	return string(runes[:sideLabelPreviewLen-1]) + "…"
}

// buildSideContextSnapshot formats the full parent conversation branch
// (including compaction summaries, user/assistant turns, tool calls, and tool
// results) with continuity-preserving `<system-notice cause="side-fork">`
// framing so the side session can answer deep architectural or debugging
// follow-up questions in parallel without polluting the parent session.
func buildSideContextSnapshot(branch []sdk.BranchEntry) string {
	var b strings.Builder
	if len(branch) > 0 {
		var turns []string
		for _, e := range branch {
			switch e.Type {
			case "compaction", "branch_summary":
				if txt := strings.TrimSpace(e.Content); txt != "" {
					turns = append(turns, fmt.Sprintf("### SUMMARY (%s)\n%s", strings.ToUpper(e.Type), txt))
				}
			case "message":
				switch e.Role {
				case "user":
					if txt := strings.TrimSpace(e.Content); txt != "" {
						turns = append(turns, "### USER\n"+txt)
					}
				case "assistant":
					var parts []string
					if txt := strings.TrimSpace(e.Content); txt != "" {
						parts = append(parts, txt)
					}
					for _, tc := range e.ToolCalls {
						parts = append(parts, fmt.Sprintf("[tool_call %s(%s)]", tc.Name, sanitizeSingleLine(tc.Args, 200)))
					}
					if len(parts) > 0 {
						turns = append(turns, "### ASSISTANT\n"+strings.Join(parts, "\n"))
					}
				case "toolResult":
					if txt := strings.TrimSpace(e.Content); txt != "" {
						header := fmt.Sprintf("### TOOL_RESULT (%s)", e.ToolName)
						if e.IsError {
							header = fmt.Sprintf("### TOOL_RESULT (%s error)", e.ToolName)
						}
						turns = append(turns, header+"\n"+txt)
					}
				default:
					if txt := strings.TrimSpace(e.Content); txt != "" {
						turns = append(turns, fmt.Sprintf("### %s\n%s", strings.ToUpper(e.Role), txt))
					}
				}
			}
		}
		if len(turns) > 0 {
			joined := strings.Join(turns, "\n\n")
			if runes := []rune(joined); len(runes) > sideBranchMaxChars {
				joined = "…(earlier turns truncated)…\n\n" + string(runes[len(runes)-sideBranchMaxChars:])
			}
			b.WriteString(joined)
			b.WriteString("\n\n")
		}
	}

	b.WriteString(`<system-notice cause="side-fork">
Above conversation: full context inherited from the parent session.
This is a parallel side session (/side) opened so the user can explore architectural, debugging, or follow-up questions alongside their main session.

- PRESERVE full conversational continuity with the parent context above — build directly on the files, symbols, decisions, and findings already discussed.
- Answer the user's side question thoroughly and directly without mutating or disrupting the parent session's active edits unless explicitly instructed.
- Keep your response self-contained and actionable so it can be read via agent:// or history:// without polluting the parent's working context.
</system-notice>`)
	return b.String()
}

// handleSideCommand implements `/side <question>`: forks the current
// conversation context cleanly into a detached parallel side session preserving
// full parent conversational continuity without polluting the parent's context.
func (m *manager) handleSideCommand(ctx sdk.Context, args string) error {
	question := strings.TrimSpace(args)
	if question == "" {
		notifyInfo(ctx, "Usage: /side <question>")
		return nil
	}

	branch, _ := ctx.GetBranch()
	name := sideNameFromQuestion(question)
	label := "/side " + previewSideQuestion(question)
	sideCtx := buildSideContextSnapshot(branch)

	// If running inside Tern and a native pane opener hook is wired, prefer it;
	// if unavailable or it fails, seamlessly fall back to a detached side agent.
	inTern := tern.IsTernProgram()
	if !inTern {
		_, _, inTern = tern.Pane()
	}
	if inTern && OpenSidePane != nil {
		paneRes, err := OpenSidePane(ctx, SidePaneRequest{
			Name:            name,
			Question:        question,
			ContextSnapshot: sideCtx,
			Cwd:             ctx.Cwd(),
			SessionID:       strictSessionID(ctx),
		})
		if err == nil {
			agentID := strings.TrimSpace(paneRes.AgentID)
			if agentID == "" {
				agentID = name
			}
			paneNote := ""
			if strings.TrimSpace(paneRes.PaneID) != "" {
				paneNote = fmt.Sprintf(" in Tern pane %s", strings.TrimSpace(paneRes.PaneID))
			}
			notifyInfo(ctx, fmt.Sprintf("Opened side session %s%s (agent://%s, history://%s): %s",
				name, paneNote, agentID, agentID, previewSideQuestion(question)))
			return nil
		}
	}

	if SpawnDetachedTask == nil {
		notifyError(ctx, "Background jobs are disabled; detached side session spawning is unavailable for /side.")
		return nil
	}

	res, err := SpawnDetachedTask(ctx, DetachedTaskRequest{
		Name:             name,
		AgentDisplayName: "side",
		AgentType:        "task",
		Label:            label,
		Context:          sideCtx,
		Task:             question,
		SolutionSpace:    "parallel side conversation preserving parent conversational continuity",
		ShareParentLocal: true,
		SkipDelivery:     true,
	})
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Failed to start /side: %v", err))
		return nil
	}

	agentID := strings.TrimSpace(res.AgentID)
	jobID := strings.TrimSpace(res.JobID)
	if agentID == "" {
		agentID = name
	}
	if jobID == "" {
		jobID = agentID
	}

	// Surface exact agent:// and history:// (plus proc://) handles cleanly
	// via notification ONLY — never send a message into the parent's working context.
	notifyInfo(ctx, fmt.Sprintf("Started side session %s (agent://%s, history://%s, proc://%s): %s",
		name, agentID, agentID, jobID, previewSideQuestion(question)))
	return nil
}
