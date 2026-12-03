package pi_subagents

// The inspector dispatcher (inspectors.go): target resolution with the original's texts, the default launch, the
// plugin roster's open/available and status/close routing, and the four registered actions.

import (
	"path/filepath"
	"strings"
	"testing"
)

// stubPlugins swaps the roster for one test.
func stubPlugins(t *testing.T, plugins ...InspectorPlugin) {
	t.Helper()
	prev := inspectorPlugins
	t.Cleanup(func() { inspectorPlugins = prev })
	inspectorPlugins = plugins
}

// fakeInspector answers available/owns/open; it has no status or close (the dispatcher's does-not-support path).
type fakeInspector struct {
	name      string
	available bool
	owns      bool
	opened    *int
}

func (f *fakeInspector) Name() string                    { return f.name }
func (f *fakeInspector) Available(InspectorContext) bool { return f.available }
func (f *fakeInspector) Owns(InspectorContext) bool      { return f.owns }
func (f *fakeInspector) Open(InspectorContext, InspectorLaunch, map[string]any) (string, error) {
	if f.opened != nil {
		*f.opened++
	}
	return "opened by " + f.name, nil
}

// fakeFullInspector also answers status and close.
type fakeFullInspector struct {
	fakeInspector
	statusText string
	closeText  string
}

func (f *fakeFullInspector) Status(InspectorContext) (string, error) { return f.statusText, nil }
func (f *fakeFullInspector) Close(InspectorContext) (string, error)  { return f.closeText, nil }

// inspectorRun puts a run with one step and a session into the registry.
func inspectorRun(t *testing.T, session string) *runRecord {
	t.Helper()
	fleet.reset()
	t.Cleanup(fleet.reset)
	run := fleet.beginRun("single", "scout", "t", "/work")
	s := run.addStep("scout", "t", "")
	s.state = stateComplete
	s.session = session
	return run
}

func TestResolveInspectorTargetErrors(t *testing.T) {
	run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))

	_, msg := resolveInspectorTarget(map[string]any{})
	eq(t, msg, "Inspector actions require id or dir.", "no id")

	_, msg = resolveInspectorTarget(map[string]any{"id": "ghost"})
	eq(t, msg, "No subagent run found for 'ghost'.", "unknown id")

	dir := filepath.Join(t.TempDir(), "run-x")
	_, msg = resolveInspectorTarget(map[string]any{"dir": dir})
	eq(t, msg, "No async run status found in '"+dir+"'.", "dir cannot resolve here")

	_, msg = resolveInspectorTarget(map[string]any{"id": run.id, "index": 1})
	eq(t, msg, "Async run '"+run.id+"' has 1 children. Index 1 is out of range.", "index range")

	target, msg := resolveInspectorTarget(map[string]any{"id": run.id, "index": 0})
	eq(t, msg, "", "resolves")
	if target.RunID != run.id || target.Index != 0 || target.Agent != "scout" || target.Cwd != "/work" {
		t.Errorf("target: %+v", target)
	}
	if target.Session == "" {
		t.Error("the target carries the session")
	}
}

func TestInspectorCommandNeedsNoPlugin(t *testing.T) {
	stubPlugins(t) // empty roster: command must still answer
	run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))

	out, err := handleInspectorAction("inspector.command", map[string]any{"id": run.id})
	if err != nil {
		t.Fatal(err)
	}
	text := out.(explicitOK).Content
	if !strings.Contains(text, "--session") || !strings.Contains(text, "pig") {
		t.Errorf("the display command: %q", text)
	}
}

func TestInspectorOpenWithoutAPlugin(t *testing.T) {
	stubPlugins(t)
	run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))

	_, err := handleInspectorAction("inspector.open", map[string]any{"id": run.id})
	if err == nil {
		t.Fatal("open without a plugin must fail")
	}
	want := "No inspector plugin is available. Start a supported inspector host, or use inspector.command for a standalone command."
	if err.Error() != want {
		t.Errorf("the original's text: %q", err.Error())
	}
}

func TestInspectorOpenGoesToTheFirstAvailablePlugin(t *testing.T) {
	var first, second int
	stubPlugins(t,
		&fakeInspector{name: "asleep", available: false},
		&fakeInspector{name: "first", available: true, opened: &first},
		&fakeInspector{name: "second", available: true, opened: &second},
	)
	run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))

	out, err := handleInspectorAction("inspector.open", map[string]any{"id": run.id})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out.(explicitOK).Content, "opened by first", "the first available plugin opens")
	if first != 1 || second != 0 {
		t.Errorf("opened first=%d second=%d", first, second)
	}
}

func TestInspectorStatusAndCloseRouteToTheOwner(t *testing.T) {
	t.Run("the owner answers", func(t *testing.T) {
		stubPlugins(t, &fakeFullInspector{
			fakeInspector: fakeInspector{name: "host", owns: true},
			statusText:    "the pane is open",
			closeText:     "the pane closed",
		})
		run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))

		out, err := handleInspectorAction("inspector.status", map[string]any{"id": run.id})
		if err != nil {
			t.Fatal(err)
		}
		eq(t, out.(explicitOK).Content, "the pane is open", "status")
		out, err = handleInspectorAction("inspector.close", map[string]any{"id": run.id})
		if err != nil {
			t.Fatal(err)
		}
		eq(t, out.(explicitOK).Content, "the pane closed", "close")
	})
	t.Run("an owner without status says so", func(t *testing.T) {
		stubPlugins(t, &fakeInspector{name: "viewer", owns: true})
		run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))
		_, err := handleInspectorAction("inspector.status", map[string]any{"id": run.id})
		if err == nil || err.Error() != "Inspector plugin 'viewer' does not support status for async run "+run.id+"." {
			t.Errorf("text: %v", err)
		}
	})
	t.Run("no owner", func(t *testing.T) {
		stubPlugins(t, &fakeInspector{name: "viewer", owns: false})
		run := inspectorRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"))
		_, err := handleInspectorAction("inspector.close", map[string]any{"id": run.id})
		if err == nil || err.Error() != "No inspector plugin owns this binding for async run "+run.id+"." {
			t.Errorf("text: %v", err)
		}
	})
}

func TestInspectorActionsAreRegisteredAndNotRefused(t *testing.T) {
	for _, name := range []string{"inspector.open", "inspector.command", "inspector.status", "inspector.close"} {
		if actions[name] == nil {
			t.Errorf("%s is not registered", name)
		}
		if msg := refuseUnsupported(map[string]any{"action": name}, name); msg != "" {
			t.Errorf("%s is refused: %s", name, msg)
		}
	}
	// the params the original's InspectorParams carries are tolerated
	if msg := refuseUnsupported(map[string]any{"action": "inspector.open", "id": "x", "index": 0, "focus": true, "dir": "/d"}, "inspector.open"); msg != "" {
		t.Errorf("inspector params refused: %s", msg)
	}
}

func TestTerminalInspectorAvailabilityFollowsTheEnvironment(t *testing.T) {
	stubInspect(t, "")
	if (terminalInspector{}).Available(InspectorContext{}) {
		t.Error("outside Windows Terminal the plugin is not available")
	}
	stubInspect(t, "wt-session")
	if !(terminalInspector{}).Available(InspectorContext{}) {
		t.Error("inside Windows Terminal the plugin is available")
	}
}
