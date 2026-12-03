package pi_subagents_test

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	sub "github.com/MichaelKinsy/pigpen/pi-subagents"
)

// Everything the port does not run is refused with one message that names the original (refuse.go), and nothing runs.
// These are the port's own tests: the original has no such refusals.

const refusalHead = "@pi-in-go/pigpen-subagents (Go port) does not support "
const refusalTail = " yet. Install the original extension, npm:pi-subagents@0.73.1, which runs unchanged in PiG."

func refusedHost(t *testing.T) (*Host, *[]sub.ChildRequest) {
	t.Helper()
	calls := fakeChildren(t, nil)
	cwd := tmp(t)
	withTempHome(t)
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "helper.md"), agentMD("helper", "Helps", "You help."))
	return StartHost(t, Extension(), HostOptions{Cwd: cwd}), calls
}

func wantRefusal(t *testing.T, failure, feature string) {
	t.Helper()
	eq(t, failure, refusalHead+feature+refusalTail, "refusal")
}

func TestRefusalMessage(t *testing.T) {
	eq(t, sub.Refusal("x"), refusalHead+"x"+refusalTail, "the exact text")
}

// every parameter of the original's schema that a run does not honor is refused, one test case each. The six the
// port honors (timeoutMs, maxRuntimeMs, checkpointBeforeDeadlineMs, output, context, outputMode) are checked by
// runopts_test.go instead: their values are validated, not refused.
func TestEveryUnportedParameterIsRefused(t *testing.T) {
	honored := map[string]bool{
		"agent": true, "task": true, "agentScope": true, "cwd": true, "model": true, "async": true, "includeProgress": true,
		"action": true, "timeoutMs": true, "maxRuntimeMs": true, "checkpointBeforeDeadlineMs": true, "output": true,
		"context": true, "outputMode": true,
	}
	special := map[string]bool{"workflow": true, "workflowScript": true, "workflowScriptPath": true}
	names := sub.ToolParamNames()
	sort.Strings(names)
	h, calls := refusedHost(t)
	checked := 0
	for _, name := range names {
		if honored[name] || special[name] {
			continue
		}
		checked++
		t.Run(name, func(t *testing.T) {
			_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", name: "x"})
			wantRefusal(t, failure, "the `"+name+"` option")
		})
	}
	if checked < 40 {
		t.Errorf("only %d parameters checked", checked)
	}
	eq(t, len(*calls), 0, "no child started")
}

func TestSeveralUnportedParametersAreNamedTogether(t *testing.T) {
	h, calls := refusedHost(t)
	// `outputMode` is ported: it is validated elsewhere and never joins a refusal
	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "outputMode": "file-only", "acceptance": "checked", "maxOutput": map[string]any{"lines": 10}})
	wantRefusal(t, failure, "the `acceptance`, `maxOutput` options")
	eq(t, len(*calls), 0, "no child started")
}

func TestPortedOptionsNeverTriggerTheInstallRefusal(t *testing.T) {
	h, calls := refusedHost(t)
	// an action that reads an execution option ignores it, as the original's actions ignore an extra key: the port
	// runs every one of them somewhere, so none may ever fall through to the install message — workflowScript and
	// the other unported inputs still do (their tests above). resume + async is the pfc session's case: the
	// original's resumeAsyncRun never reads `async` (a resume launches detached whatever the call says).
	_, failure := h.Tool("subagent", map[string]any{"action": "resume", "id": "missing-run", "message": "go", "async": true, "context": "fresh", "outputMode": "file-only"})
	if strings.Contains(failure, "Install the original extension") {
		t.Errorf("a ported option refused with the install message: %s", failure)
	}
	if !strings.Contains(failure, "was not found") {
		t.Errorf("resume still validates its target: %s", failure)
	}
	_, failure = h.Tool("subagent", map[string]any{"action": "status", "context": "fresh", "outputMode": "file-only"})
	if strings.Contains(failure, "Install the original extension") {
		t.Errorf("a ported option refused with the install message: %s", failure)
	}
	eq(t, len(*calls), 0, "no child started")
}

func TestAsyncRunsDetach(t *testing.T) {
	h, calls := refusedHost(t)
	raw, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "async": true})
	eq(t, failure, "", "async runs")
	if !strings.Contains(string(raw), "Async: helper [run-") {
		t.Errorf("receipt: %s", raw)
	}
	_, failure = h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "async": "yes"})
	eq(t, failure, "async must be a boolean when provided.", "async type")
	_, failure = h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "async": false})
	eq(t, failure, "", "async false is the port's foreground run")
	deadline := time.Now().Add(2 * time.Second)
	for len(*calls) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	eq(t, len(*calls) >= 2, true, "the detached child ran as well as the foreground one")
}

func TestWorkflowRunsAreRefused(t *testing.T) {
	h, calls := refusedHost(t)
	cases := []struct {
		params  map[string]any
		feature string
	}{
		{map[string]any{"workflowScript": "return 1", "async": true}, "workflow runs (`workflowScript`)"},
		{map[string]any{"workflowScriptPath": "w.js"}, "workflow runs (`workflowScriptPath`)"},
		{map[string]any{"workflow": "review", "args": map[string]any{"task": "x"}}, "workflow runs (`workflow`)"},
		{map[string]any{"workflowScript": "return 1", "workflowScriptPath": "w.js"}, "workflow runs (`workflowScript`, `workflowScriptPath`)"},
		{map[string]any{"action": "validate", "workflowScript": "return 1"}, "workflow runs (`workflowScript`)"},
		{map[string]any{"agent": "helper", "task": "t", "workflowScript": "return 1"}, "workflow runs (`workflowScript`)"},
	}
	for i, c := range cases {
		_, failure := h.Tool("subagent", c.params)
		t.Logf("case %d", i)
		wantRefusal(t, failure, c.feature)
	}
	eq(t, len(*calls), 0, "nothing ran")
}

func TestParallelAndChainRunsAreRefused(t *testing.T) {
	h, calls := refusedHost(t)
	for _, name := range []string{"tasks", "chain", "parallel", "concurrency", "chainDir", "chainName"} {
		t.Run(name, func(t *testing.T) {
			_, failure := h.Tool("subagent", map[string]any{name: []any{map[string]any{"agent": "helper", "task": "t"}}})
			wantRefusal(t, failure, "parallel and chain runs (`"+name+"`)")
		})
	}
	_, failure := h.Tool("subagent", map[string]any{"tasks": []any{map[string]any{"agent": "helper", "task": "t"}}, "async": true, "concurrency": 2})
	wantRefusal(t, failure, "parallel and chain runs (`tasks`, `concurrency`)")
	eq(t, len(*calls), 0, "nothing ran")
}

func TestUnportedManagementActionsAreRefused(t *testing.T) {
	h, _ := refusedHost(t)
	actions := []string{"create", "update", "delete", "eject", "disable", "enable", "reset", "models", "doctor", "guide", "debug.run", "validate", "schedule.create", "single", "append-step", "unheard-of"}
	for _, a := range actions {
		t.Run(a, func(t *testing.T) {
			_, failure := h.Tool("subagent", map[string]any{"action": a, "agent": "helper"})
			wantRefusal(t, failure, "the `"+a+"` action")
		})
	}
	raw, failure := h.Tool("subagent", map[string]any{"action": "list", "capabilities": true})
	eq(t, failure, "", "list with capabilities runs")
	if !strings.Contains(string(raw), "Executable agents (capabilities):") {
		t.Errorf("capabilities list: %s", raw)
	}
	_, failure = h.Tool("subagent", map[string]any{"action": "get", "agent": "helper", "config": map[string]any{}})
	wantRefusal(t, failure, "the `config` option")
	_, failure = h.Tool("subagent", map[string]any{"action": "list", "agent": "helper"})
	wantRefusal(t, failure, "the `agent` option")
	raw, failure = h.Tool("subagent", map[string]any{"action": "list", "agentScope": "both"})
	eq(t, failure, "", "list still works")
	if !strings.Contains(string(raw), "helper") {
		t.Errorf("list: %s", raw)
	}
	_, failure = h.Tool("subagent", map[string]any{"action": "get", "agent": "helper"})
	eq(t, failure, "", "get still works")
}

func TestResumeOptionsReachTheActionUnrefused(t *testing.T) {
	h, calls := refusedHost(t)
	// the original accepts the deadline options on resume (its resumeAsyncRun), so they must pass the refusal layer
	// and reach the action, which validates them in the original's order: before the run is looked up.
	_, failure := h.Tool("subagent", map[string]any{"action": "resume", "id": "missing-run", "message": "continue", "timeoutMs": 2_147_483_648})
	eq(t, failure, "timeoutMs must be a positive integer no larger than 2147483647.", "timeout validated before lookup, not refused")
	_, failure = h.Tool("subagent", map[string]any{"action": "resume", "id": "missing-run", "message": "continue", "maxRuntimeMs": 60_000})
	eq(t, failure, "Async run 'missing-run' was not found in the active session.", "alias reaches the action")
	_, failure = h.Tool("subagent", map[string]any{"action": "resume", "id": "missing-run", "message": "continue", "checkpointBeforeDeadlineMs": 30_000})
	eq(t, failure, "Async run 'missing-run' was not found in the active session.", "checkpoint reaches the action")
	// the original refuses a model override on resume with its own text, never with the port's install refusal
	_, failure = h.Tool("subagent", map[string]any{"action": "resume", "id": "missing-run", "message": "continue", "model": "provider/x"})
	eq(t, failure, "action='resume' reuses the persisted child model and does not accept a model override.", "model refusal is the original's")
	eq(t, len(*calls), 0, "nothing ran")
}

func TestTaskAndActionErrorsAreTheOriginals(t *testing.T) {
	h, calls := refusedHost(t)
	_, failure := h.Tool("subagent", map[string]any{})
	eq(t, failure, "Execution requires either { agent, task? } for one child, a named workflow resource, or a non-empty workflowScript or workflowScriptPath for orchestration.", "nothing to run")
	_, failure = h.Tool("subagent", map[string]any{"agent": "  ", "task": "t"})
	eq(t, failure, "Structured single-child execution requires agent to be a non-empty string.", "blank agent")
	_, failure = h.Tool("subagent", map[string]any{"agent": "helper", "task": 5})
	eq(t, failure, "Structured single-child task must be a string when provided.", "task type")
	_, failure = h.Tool("subagent", map[string]any{"action": "  "})
	eq(t, failure, "action must be a non-empty management/control action, or omit action and use workflowScript.", "blank action")
	_, failure = h.Tool("subagent", map[string]any{"agent": "helper"})
	wantRefusal(t, failure, "a run without `task`")
	eq(t, len(*calls), 0, "no child started")
}

func TestUnportedToolsRefuse(t *testing.T) {
	h, _ := refusedHost(t)
	_, failure := h.Tool("bg_wait", map[string]any{})
	wantRefusal(t, failure, "waiting for background work (`bg_wait`)")
	_, failure = h.Tool("subagent_supervisor", map[string]any{"action": "pending"})
	wantRefusal(t, failure, "the supervisor channel (`subagent_supervisor`)")
}

// The original's other slash commands are not registered: a command the port lacks is not offered, and the README says so.
// /subagents-fleet (the fleet inspector) and the port's own /run-chain are registered.
func TestTheOriginalsOtherCommandsAreNotRegistered(t *testing.T) {
	h, _ := refusedHost(t)
	for _, name := range []string{"subagents", "run", "subagent-cost", "subagents-doctor", "subagents-guide", "subagents-stop", "subagents-steer", "subagents-watchdog", "prompt-workflow"} {
		if h.cmds[name] {
			t.Errorf("/%s is registered", name)
		}
	}
	if !h.cmds["run-chain"] {
		t.Error("the port's own /run-chain is gone")
	}
	if !h.cmds["subagents-fleet"] {
		t.Error("the fleet inspector's /subagents-fleet is gone")
	}
}

// a JSON null is an unset parameter, not an option the port ignores
func TestNullParametersAreUnset(t *testing.T) {
	h, calls := refusedHost(t)
	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "output": nil, "acceptance": nil, "workflowScript": nil, "async": false})
	eq(t, failure, "", "nulls are ignored")
	eq(t, len(*calls), 1, "it ran")
}
