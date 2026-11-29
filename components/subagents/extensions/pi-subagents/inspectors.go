package pi_subagents

// The original's inspector dispatcher (port/oracle/src/inspectors/actions.ts and types.ts), ported as a shape so a
// real inspector plugin — the original's Herdr or Ghostty hosts — can be added without touching the dispatcher or
// its callers: the model's `inspector.*` actions and the fleet's Enter/H both resolve an InspectorTarget, build
// the default InspectorLaunch, and hand it to the first plugin that is available (open) or owns the run (status,
// close). The four actions are the original's INSPECTOR_ACTIONS; the texts are its resolveTarget and dispatcher
// errors. Divergences: the port has no authority policy (AllowSteer/AllowStop are always true), no async-dir
// lifecycle status (a `dir` parameter answers with the original's no-status text), and one built-in plugin —
// the Windows Terminal tab (inspect_tab.go); the original's Herdr and Ghostty built-ins and its external
// registration event are not ported.

import (
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// InspectorTarget is the resolved subject of an inspector action (the original's InspectorTarget: a run, optionally
// one of its children, with what a plugin needs to open it).
type InspectorTarget struct {
	RunID   string
	Index   int // 0-based child of the run; -1 for the run itself
	Agent   string
	Cwd     string
	State   runState
	Steps   int
	Session string // the child's transcript, "" when the run persisted none
}

// InspectorContext is what every plugin call receives (the original's InspectorContext, minus its signal/env/now:
// a Go plugin reads the environment itself when it needs it).
type InspectorContext struct {
	Cwd    string
	Target InspectorTarget
}

// InspectorLaunch is how a plugin opens the target: an executable and its arguments, the display form of the same
// command, and what the authority policy allows (the original's InspectorLaunch; the port always allows steer and
// stop — its steer and stop actions exist).
type InspectorLaunch struct {
	Executable     string
	Argv           []string
	DisplayCommand string
	AllowSteer     bool
	AllowStop      bool
	SessionRoots   []string
}

// InspectorPlugin is the original's InspectorPlugin: available decides who opens, owns decides who answers status
// and close; status and close are optional (the dispatcher answers with the original's does-not-support text).
type InspectorPlugin interface {
	Name() string
	Available(InspectorContext) bool
	Owns(InspectorContext) bool
	Open(InspectorContext, InspectorLaunch, map[string]any) (string, error)
}

// inspectorStatus and inspectorClose are the original's optional plugin methods.
type inspectorStatus interface {
	Status(InspectorContext) (string, error)
}

type inspectorClose interface {
	Close(InspectorContext) (string, error)
}

// inspectorPlugins is the roster in registration order — the original puts its built-ins (Herdr, Ghostty) first
// and follows with externally registered plugins; the port registers its built-ins the way slices register their
// hooks (an init() in the plugin's own file).
var inspectorPlugins []InspectorPlugin

func registerInspectorPlugin(p InspectorPlugin) {
	inspectorPlugins = append(inspectorPlugins, p)
}

// resolveInspectorTarget is the original's resolveTarget over the fleet: id (or runId) names the run, index picks
// one of its children, and every error text is the original's.
func resolveInspectorTarget(params map[string]any) (InspectorTarget, string) {
	requested, _ := params["id"].(string)
	if requested == "" {
		requested, _ = params["runId"].(string)
	}
	if dir, _ := params["dir"].(string); dir != "" {
		// the port keeps no async-dir lifecycle status to read: the original's dir branch cannot resolve here
		return InspectorTarget{}, fmt.Sprintf("No async run status found in '%s'.", dir)
	}
	if requested == "" {
		return InspectorTarget{}, "Inspector actions require id or dir."
	}
	run := runByID(requested)
	if run == nil {
		return InspectorTarget{}, fmt.Sprintf("No subagent run found for '%s'.", requested)
	}
	index := -1
	if v, ok := params["index"]; ok && v != nil {
		n, isInteger := jsInteger(v)
		if !isInteger || n < 0 || n >= int64(len(run.steps)) {
			return InspectorTarget{}, fmt.Sprintf("Async run '%s' has %d children. Index %v is out of range.", run.id, len(run.steps), v)
		}
		index = int(n)
	}
	agent := run.name
	if index >= 0 && index < len(run.steps) {
		agent = run.steps[index].agent
	}
	return InspectorTarget{
		RunID:   run.id,
		Index:   index,
		Agent:   agent,
		Cwd:     run.cwd,
		State:   run.state(),
		Steps:   len(run.steps),
		Session: runInspectorSession(run, index),
	}, ""
}

// runInspectorSession is the transcript an inspector opens: the selected child's when index names one, else the
// launch's session, else the first child that persisted one.
func runInspectorSession(run *runRecord, index int) string {
	if index >= 0 && index < len(run.steps) {
		if p := run.steps[index].sessionPath(); p != "" {
			return p
		}
	}
	if _, dir, id := run.getLaunch(); dir != "" && id != "" {
		return sessionFile(dir, id)
	}
	for _, s := range run.steps {
		if p := s.sessionPath(); p != "" {
			return p
		}
	}
	return ""
}

// inspectorLaunchFor is the original's launchFor: the default standalone way to open the target — here the pig
// that continues the child's session, with the display command a user can paste into any terminal (the original
// formats its node inspector-runner the same way).
func inspectorLaunchFor(t InspectorTarget) InspectorLaunch {
	pig := pigBinary()
	argv := []string{"--session", t.Session}
	return InspectorLaunch{
		Executable:     pig,
		Argv:           argv,
		DisplayCommand: shellJoin(append([]string{pig}, argv...)),
		AllowSteer:     true,
		AllowStop:      true,
		SessionRoots:   inspectorSessionRoots(),
	}
}

// inspectorSessionRoots are the directories a plugin may read sessions from (the original passes its trusted
// session roots): the child session directory this session pins.
func inspectorSessionRoots() []string {
	if dir := childSessionDirFor(); dir != "" {
		return []string{dir}
	}
	return nil
}

// shellJoin is the display form of a command: each argument quoted when it needs it (the original's
// formatShellCommand; double quotes read in both cmd and sh).
func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\"") {
			parts[i] = strconv.Quote(a)
		} else {
			parts[i] = a
		}
	}
	return strings.Join(parts, " ")
}

// handleInspectorAction is the original's dispatcher: command returns the display command without consulting any
// plugin, open goes to the first available plugin, and status/close to the plugin that owns the run — with the
// original's texts at every miss.
func handleInspectorAction(action string, params map[string]any) (any, error) {
	target, errMsg := resolveInspectorTarget(params)
	if errMsg != "" {
		return nil, sdk.NewToolError(errMsg)
	}
	ctx := InspectorContext{Cwd: target.Cwd, Target: target}
	switch action {
	case "inspector.command":
		return controlOK(inspectorLaunchFor(target).DisplayCommand), nil
	case "inspector.open":
		launch := inspectorLaunchFor(target)
		for _, p := range inspectorPlugins {
			if p.Available(ctx) {
				text, err := p.Open(ctx, launch, params)
				if err != nil {
					return nil, sdk.NewToolError(err.Error())
				}
				return controlOK(text), nil
			}
		}
		return nil, sdk.NewToolError("No inspector plugin is available. Start a supported inspector host, or use inspector.command for a standalone command.")
	}
	var owner InspectorPlugin
	for _, p := range inspectorPlugins {
		if p.Owns(ctx) {
			owner = p
			break
		}
	}
	if owner == nil {
		return nil, sdk.NewToolError(fmt.Sprintf("No inspector plugin owns this binding for async run %s.", target.RunID))
	}
	switch action {
	case "inspector.status":
		if s, ok := owner.(inspectorStatus); ok {
			text, err := s.Status(ctx)
			if err != nil {
				return nil, sdk.NewToolError(err.Error())
			}
			return controlOK(text), nil
		}
		return nil, sdk.NewToolError(fmt.Sprintf("Inspector plugin '%s' does not support status for async run %s.", owner.Name(), target.RunID))
	case "inspector.close":
		if c, ok := owner.(inspectorClose); ok {
			text, err := c.Close(ctx)
			if err != nil {
				return nil, sdk.NewToolError(err.Error())
			}
			return controlOK(text), nil
		}
		return nil, sdk.NewToolError(fmt.Sprintf("Inspector plugin '%s' does not support close for async run %s.", owner.Name(), target.RunID))
	}
	return nil, sdk.NewToolError(fmt.Sprintf("unknown inspector action %q", action))
}

func init() {
	// the original's INSPECTOR_ACTIONS, over its InspectorParams (id/runId, dir, index, focus)
	for _, name := range []string{"inspector.open", "inspector.command", "inspector.status", "inspector.close"} {
		name := name
		registerAction(name, []string{"id", "runId", "dir", "index", "focus"}, func(_ sdk.Context, params map[string]any) (any, error) {
			return handleInspectorAction(name, params)
		})
	}
	registerInspectorPlugin(terminalInspector{})
}
