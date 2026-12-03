package pi_subagents

// Async (background) runs and the control actions. `subagent({ agent, task, async: true })` detaches the child from the
// tool call: the call returns at once and the run lives on in the registry (the original's async runs, its
// async-execution.ts). `stop`, `interrupt`, `resume` and `steer` manage it (the original's control channel; here the
// run's own done channel and a session continuation child). `bg_wait` is not ported.

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// childSessionDir is the directory children pin their session files to (steer and resume continue them). The extension
// sets it at session start; without it a child has no session file and cannot be resumed.
var childSessionDir sync.Map // key "dir" -> string

func setChildSessionDir(dir string) {
	if dir == "" {
		childSessionDir.Delete("dir")
		return
	}
	childSessionDir.Store("dir", dir)
}

func childSessionDirFor() string {
	if v, ok := childSessionDir.Load("dir"); ok {
		s, _ := v.(string)
		return s
	}
	return ""
}

// sessionArgs pins a child's session file: the transcript lands in dir under id, so a later turn can continue it.
func sessionArgs(dir string) (args []string, id string) {
	if dir == "" {
		return nil, ""
	}
	id = uuidV4()
	return []string{"--session-dir", dir, "--session-id", id}, id
}

// continuationRequest is the child's request for a later turn on the same session: the message replaces the task. The
// system prompt flags stay — the session file does not store the prompt, so dropping them would lose the agent's
// persona on every resume and follow-up turn.
func continuationRequest(base childRequest, message string) childRequest {
	req := base
	req.Stdin = message
	return req
}

// startAsyncRun launches a child detached from the tool call (the original's async run). The child runs hidden (a pane
// is a foreground surface); its completion is delivered to the session as a completion notification that wakes the
// model (the original's tool guidance: "ordinary async subagent runs do not need a wait call because their completion
// is delivered natively").
func startAsyncRun(cwd string, a *AgentConfig, task, model string) *runRecord {
	run := fleet.beginRun("single", a.Name, task, cwd)
	startAsyncRunOn(run, cwd, a, task, model)
	return run
}

// startAsyncRunOn launches the caller's own run (the tool call resolves the run's deadline, checkpoint lead and
// output file before it exists, so the call registers the run itself).
func startAsyncRunOn(run *runRecord, cwd string, a *AgentConfig, task, model string) {
	run.setTurnNotice("Background task")
	go func() {
		_, _, _ = runAgent(nil, cwd, a, task, model, nil, run) // its drain runs queued steer turns and settles the run
		fleet.changed()
	}()
}

// notifyTurnEnd delivers the completion notification once the run has settled (every turn terminal): whichever turn's
// goroutine returns last sees the settled run and delivers the last turn's outcome exactly once (run.noticeSent). A
// turn that queued the next one stays quiet for it, and a steered turn's answer is delivered as its steer reply.
// Every turn end also repaints the widget: the ticker idles when nothing is live, so a settle that only woke the
// ticker would leave the finished run showing "active now".
func notifyTurnEnd(run *runRecord) {
	fleet.changed()
	fleet.mu.Lock()
	for _, s := range run.steps {
		if s.state == stateRunning || s.state == stateQueued {
			fleet.mu.Unlock()
			return // the run continues
		}
	}
	if run.noticeSent || len(run.steps) == 0 {
		fleet.mu.Unlock()
		return
	}
	last := *run.steps[len(run.steps)-1]
	if last.noticeKind == "" {
		fleet.mu.Unlock()
		return // a turn its tool call reports itself
	}
	run.noticeSent = true
	fleet.mu.Unlock()
	status := "stopped"
	switch last.state {
	case stateComplete:
		status = "completed"
	case stateFailed:
		status = "failed"
	case statePaused:
		status = "paused"
	}
	preview := last.output
	if last.err != "" {
		preview = last.err
		if strings.TrimSpace(last.output) != "" {
			preview += "\n\n" + last.output
		}
	}
	n := completionNotice{
		kind:    last.noticeKind,
		status:  status,
		agent:   last.agent,
		info:    last.noticeInfo,
		preview: completionPreview(preview),
		session: last.sessionPath(),
	}
	// The port renders every completion notice in the transcript (a divergence from the original's sendCompletion
	// display rule, which keeps a plain background success out of it): each background completion shows as the compact
	// ● line notifyRenderer draws.
	n.display = true
	completions.deliver(n)
}

// steerMessage delivers the model's message to a run's child (the original's steer action). A child reached over the
// parent link (link.go) receives it in its running turn — the host queues it at the next safe point, so the turn is
// never interrupted and nothing in flight is lost. mode "follow_up" always queues the message for the run's next turn
// instead; so does a steer the link cannot deliver. The receipt states which happened, as the original's does. A run
// that can neither be reached now nor continued later (no pinned session — a pane child, an in-memory run) is refused
// up front: a queued message there could only fail when it drained, overwriting the completion notice on the way.
func steerMessage(run *runRecord, message, mode string) (string, error) {
	var undelivered error
	if mode != "follow_up" {
		if sid := run.runningChildSession(); sid != "" {
			if err := sendToChild(sid, map[string]any{"op": "steer", "message": message}); err == nil {
				run.markSteerReply()
				return steeringReceipt(message, fmt.Sprintf("Steering delivered for run %s: the message joins its running turn at the next safe point; the turn is not interrupted.", run.id)), nil
			} else {
				undelivered = err // the queued receipt below says the link could not deliver it, and why
			}
		}
	}
	_, dir, id := run.getLaunch()
	if dir == "" || id == "" {
		if undelivered != nil {
			return "", fmt.Errorf("Run '%s' has no child session file to steer: the link could not deliver it: %v", run.id, undelivered)
		}
		return "", fmt.Errorf("Run '%s' has no child session file to steer.", run.id)
	}
	if run.queueSteer(message) {
		go drainSteers(run)
	}
	label := "Steering queued"
	if mode == "follow_up" {
		label = "Follow-up queued"
	}
	body := fmt.Sprintf("%s for run %s: its current turn continues undisturbed; the message runs as the next turn.", label, run.id)
	if undelivered != nil {
		body += fmt.Sprintf(" The link could not deliver it: %v.", undelivered)
	}
	return steeringReceipt(message, body), nil
}

// drainSteers runs steer messages queued behind the current turn as further turns (the original's follow-up turns) and
// settles the run when none remain. The queued turn is detached from whatever call queued it, so its answer is
// delivered as its steer reply.
func drainSteers(run *runRecord) {
	for {
		msg, ok := run.nextSteer()
		if !ok {
			notifyTurnEnd(run)
			return
		}
		st := run.addStep(run.name, msg, run.lastThinking())
		st.setNotice("Detached foreground task", " (steer reply)")
		base, dir, id := run.getLaunch()
		if dir == "" || id == "" {
			// no pinned session (a pane child, an in-memory run): a follow-up turn would be a fresh contextless child
			// with none of the run's context — say so instead of launching one
			st.finish(stateFailed, "", "this run has no child session file to continue, so its queued message cannot run as a follow-up turn", "", 0)
			fleet.changed()
			continue
		}
		runStep(run.currentDone(), run, st, continuationRequest(base, msg), nil)
	}
}

// steerMode is the original's normalizeSteerDeliveryMode: steer, follow_up or auto; anything else is its default.
func steerMode(params map[string]any) string {
	if s, _ := params["mode"].(string); s == "steer" || s == "follow_up" || s == "auto" {
		return s
	}
	return "steer"
}

// backtickRun matches the fenced runs steeringReceipt must out-fence.
var backtickRun = regexp.MustCompile("`{3,}")

// steeringReceipt is the original's steeringReceipt (its steering.ts): the receipt with the message sent under a text
// fence.
func steeringReceipt(message, receipt string) string {
	preview := truncateRunes(message, 160) // its STEERING_MESSAGE_PREVIEW_LIMIT
	longest := 2
	for _, run := range backtickRun.FindAllString(preview, -1) {
		if len(run) > longest {
			longest = len(run)
		}
	}
	fence := strings.Repeat("`", longest+1)
	return receipt + "\n\nMessage sent:\n" + fence + "text\n" + preview + "\n" + fence
}

// resumeRun starts a follow-up run on the stopped one's session (the original's resume: a new run id per pass).
// The call's deadline options arm as at launch, but with no default: the original's resume path resolves no launch
// timeout (it returns before resolveSingleAgentLaunchTimeout), so a resumed run without `timeoutMs` runs unbounded.
// The revived run keeps the old run's output file — the original's foregroundContract?.output ??
// recoveryDescriptor?.outputPath — so its answer persists where the original run's did.
func resumeRun(old *runRecord, message string, timeoutMs, checkpointMs int) *runRecord {
	base, dir, id := old.getLaunch()
	req := continuationRequest(base, message)
	run := fleet.beginRun("single", old.name, message, old.cwd)
	run.setResumedFrom(old.id)
	run.setLaunch(req, dir, id)
	run.setLaunchOptions(timeoutMs, checkpointMs, old.outputFile())
	run.setOutputMode(old.outputMode())
	run.setTurnNotice("Background task")
	run.armDeadline()
	run.beginSteerPump()
	st := run.addStep(old.name, message, old.lastThinking())
	go func() {
		defer run.stopDeadline() // a settled resumed run keeps no timer, as a launched run does not
		_, _ = runStep(run.currentDone(), run, st, req, nil)
		drainSteers(run)
	}()
	return run
}

// asyncStartedMessage is the original's formatAsyncStartedMessage for one launched child (its guidance, adapted to the
// port's completion reporting).
func asyncStartedMessage(agent, id string) string {
	return strings.Join([]string{
		fmt.Sprintf("Async: %s [%s]", agent, id),
		"",
		"The async run is detached. Return control to the user now: its completion notification wakes this session with the result when the subagent completes or needs attention. Do not run sleep timers or polling loops to wait for it.",
		fmt.Sprintf(`Use subagent({ action: "status", id: "%s" }) when you need a one-shot status/result or to inspect a stopped run; do not poll in a loop.`, id),
	}, "\n")
}

// followUpStartedMessage is the original's resume receipt (its subagent-executor.ts lines).
func followUpStartedMessage(id string) string {
	return strings.Join([]string{
		fmt.Sprintf("Follow-up run: %s", id),
		fmt.Sprintf(`Status if needed: subagent({ action: "status", id: "%s" })`, id),
		"",
		"The async run is detached. Its completion notification wakes this session with the result; do not run sleep timers or polling loops to wait for it.",
		fmt.Sprintf(`Use subagent({ action: "status", id: "%s" }) when you need a one-shot status/result or to inspect a stopped run; do not poll in a loop.`, id),
	}, "\n")
}

// controlTarget resolves the run a control action names, or returns the action's error text.
func controlTarget(params map[string]any, action string) (*runRecord, string) {
	id, _ := params["id"].(string)
	if id == "" {
		id, _ = params["runId"].(string)
	}
	if id == "" {
		return nil, fmt.Sprintf("Specify 'id' for %s.", action)
	}
	run := fleet.findLive(id)
	if run == nil {
		return nil, fmt.Sprintf("Async run '%s' was not found in the active session.", id)
	}
	return run, ""
}

func init() {
	// The control actions (the original's run-status and control channels). Each one refuses what it cannot run.
	registerAction("stop", []string{"id", "runId"}, func(_ sdk.Context, params map[string]any) (any, error) {
		run, msg := controlTarget(params, "stop")
		if msg != "" {
			return nil, sdk.NewToolError(msg)
		}
		if !run.isLive() {
			return nil, sdk.NewToolError(fmt.Sprintf("Run '%s' is %s and cannot be stopped.", run.id, run.state()))
		}
		run.terminate(stateStopped)
		return controlOK(fmt.Sprintf("Stop requested for run %s.", run.id)), nil
	})
	registerAction("interrupt", []string{"id", "runId"}, func(_ sdk.Context, params map[string]any) (any, error) {
		run, msg := controlTarget(params, "interrupt")
		if msg != "" {
			return nil, sdk.NewToolError(msg)
		}
		if !run.isLive() {
			return nil, sdk.NewToolError(fmt.Sprintf("Async run '%s' has no active child step to interrupt.", run.id))
		}
		run.terminate(statePaused)
		return controlOK(fmt.Sprintf("Interrupt requested for async run %s.", run.id)), nil
	})
	registerAction("steer", []string{"id", "runId", "message", "mode"}, func(_ sdk.Context, params map[string]any) (any, error) {
		run, msg := controlTarget(params, "steer")
		if msg != "" {
			return nil, sdk.NewToolError(msg)
		}
		message, _ := params["message"].(string)
		if jsTrim(message) == "" {
			return nil, sdk.NewToolError("Steer requires message.")
		}
		if !run.isLive() {
			return nil, sdk.NewToolError(fmt.Sprintf("Async run '%s' is not running or queued and cannot be steered.", run.id))
		}
		receipt, err := steerMessage(run, jsTrim(message), steerMode(params))
		if err != nil {
			return nil, sdk.NewToolError(err.Error())
		}
		return controlOK(receipt), nil
	})
	registerAction("resume", []string{"id", "runId", "message", "task", "timeoutMs", "maxRuntimeMs", "checkpointBeforeDeadlineMs", "model"}, func(_ sdk.Context, params map[string]any) (any, error) {
		// the original's order in resumeAsyncRun: the follow-up, then the deadline, then the model refusal, and only
		// then the run it resumes — its own test resumes a missing id with an over-long timeout and expects the
		// timeout error, so every input is read before the target is looked up.
		message, _ := params["message"].(string)
		if params["message"] == nil { // the original's message ?? task: a nullish message falls back, an empty one does not
			message, _ = params["task"].(string)
		}
		if jsTrim(message) == "" {
			return nil, sdk.NewToolError("action='resume' requires message.")
		}
		timeoutMs := 0 // no default: the original's resume path applies no launch timeout
		if has(params, "timeoutMs") || has(params, "maxRuntimeMs") {
			var msg string
			timeoutMs, msg = runTimeoutParam(params)
			if msg != "" {
				return nil, sdk.NewToolError(msg)
			}
		}
		checkpointMs, msg := checkpointParam(params)
		if msg != "" {
			return nil, sdk.NewToolError(msg)
		}
		outputMode := ""
		if has(params, "outputMode") { // validated with the other inputs, applied to the revived run below
			outputMode, msg = outputModeParam(params)
			if msg != "" {
				return nil, sdk.NewToolError(msg)
			}
		}
		if has(params, "model") { // the original refuses the override with this text, not with a port refusal
			return nil, sdk.NewToolError("action='resume' reuses the persisted child model and does not accept a model override.")
		}
		run, msg := controlTarget(params, "resume")
		if msg != "" {
			return nil, sdk.NewToolError(msg)
		}
		if run.isLive() {
			return nil, sdk.NewToolError(fmt.Sprintf("Async run '%s' is still running; steer it or stop it first.", run.id))
		}
		if run.state() == stateStopped {
			return nil, sdk.NewToolError(fmt.Sprintf("Run '%s' is stopped and cannot be resumed.", run.id))
		}
		_, dir, id := run.getLaunch()
		if dir == "" || id == "" {
			// Bin is always set (it is the binary we launch); the session dir/id is what a continuation needs, and
			// pane children and in-memory runs carry none
			return nil, sdk.NewToolError(fmt.Sprintf("Run '%s' has no child session file to resume.", run.id))
		}
		next := resumeRun(run, jsTrim(message), timeoutMs, checkpointMs)
		if outputMode != "" {
			next.setOutputMode(outputMode)
		}
		return controlOK(followUpStartedMessage(next.id)), nil
	})
}

// controlOK is a control action's result (the original's management detail shape).
func controlOK(text string) any {
	return explicitOK{Content: text, Details: map[string]any{"mode": "management", "results": []any{}}}
}

// asyncParam reads `async`: absent or false runs in the foreground, true detaches the child. The original defaults to
// async; the port keeps the foreground default (its README says so).
func asyncParam(params map[string]any) (bool, string) {
	v, ok := params["async"]
	if !ok || v == nil {
		return false, ""
	}
	if b, isBool := v.(bool); isBool {
		return b, ""
	}
	return false, "async must be a boolean when provided."
}
