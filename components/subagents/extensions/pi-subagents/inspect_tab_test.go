package pi_subagents

// The Windows Terminal inspector plugin end to end: the argv, the snapshot copy (torn tail, naming), the
// read-only hold's lifecycle, the precondition texts through the dispatcher, and the inspector's Enter key.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubInspect replaces the inspect seams for one test and cleans every copy it makes.
func stubInspect(t *testing.T, wtSession string) *[][]string {
	t.Helper()
	prevEnv, prevFind, prevSpawn := inspectEnv, inspectFindWT, inspectSpawn
	t.Cleanup(func() {
		inspectEnv, inspectFindWT, inspectSpawn = prevEnv, prevFind, prevSpawn
		closeInspectTempFiles()
	})
	inspectEnv = func(string) string { return wtSession }
	inspectFindWT = func() (string, error) { return `C:\wt\wt.exe`, nil }
	var spawned [][]string
	inspectSpawn = func(argv []string) error {
		spawned = append(spawned, argv)
		return nil
	}
	return &spawned
}

// writeSessionFile is a child transcript at an arbitrary path.
func writeSessionFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "child.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// openInspector runs the inspector.open action and unwraps its text or error.
func openInspector(params map[string]any) (string, error) {
	out, err := handleInspectorAction("inspector.open", params)
	if err != nil {
		return "", err
	}
	if ok, isOK := out.(explicitOK); isOK {
		return ok.Content, nil
	}
	return "", errors.New("unexpected inspector result")
}

// inspectRun puts a run whose selected child has the given session into the registry.
func inspectRun(t *testing.T, session string, state runState) *runRecord {
	t.Helper()
	fleet.reset()
	t.Cleanup(fleet.reset)
	run := fleet.beginRun("single", "scout", "t", "/work")
	s := run.addStep("scout", "t", "")
	s.state = state
	s.session = session
	return run
}

func TestWtTabArgs(t *testing.T) {
	got := wtTabArgs(`C:\wt\wt.exe`, `C:\Temp\subagent-inspect-42.jsonl`, "/work", "subagent run-1 · scout", "pig")
	eq(t, got, []string{
		`C:\wt\wt.exe`,
		"-w", "0", "new-tab",
		"-d", "/work",
		"--title", "subagent run-1 · scout",
		"--suppressApplicationTitle",
		"pig", "--session", `C:\Temp\subagent-inspect-42.jsonl`,
	}, "argv")
}

func TestTrimInspectTail(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"complete lines", "{\"a\":1}\n{\"b\":2}\n", "{\"a\":1}\n{\"b\":2}\n"},
		{"a torn tail is cut", "{\"a\":1}\n{\"b\":", "{\"a\":1}\n"},
		{"an unterminated record is kept and terminated", "{\"a\":1}\n{\"b\":2}", "{\"a\":1}\n{\"b\":2}\n"},
		{"one torn record and nothing before it", "{\"b\":", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			eq(t, string(trimInspectTail([]byte(c.in))), c.want, "trim")
		})
	}
}

func TestSnapshotSessionForInspect(t *testing.T) {
	t.Cleanup(closeInspectTempFiles)
	body := "{\"type\":\"session\",\"id\":\"x\"}\n{\"type\":\"message\",\"id\":\"m1\"}\n"
	src := writeSessionFile(t, body)

	copyPath, err := snapshotSessionForInspect(src)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(copyPath)
	if !strings.HasPrefix(base, "subagent-inspect-") || !strings.HasSuffix(base, ".jsonl") {
		t.Errorf("the copy's name: %q", base)
	}
	if copyPath == src {
		t.Fatal("the copy must be a different file: the original is never written")
	}
	data, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, string(data), body, "the copy holds the transcript")
	inspectMu.Lock()
	_, held := inspectHeld[copyPath]
	inspectMu.Unlock()
	if !held {
		t.Error("the copy is not held open")
	}
	original, _ := os.ReadFile(src)
	if string(original) != body {
		t.Error("the original changed")
	}
}

func TestCloseInspectTempFilesRemovesTheCopies(t *testing.T) {
	t.Cleanup(closeInspectTempFiles)
	src := writeSessionFile(t, "{\"a\":1}\n")
	first, err := snapshotSessionForInspect(src)
	if err != nil {
		t.Fatal(err)
	}
	second, err := snapshotSessionForInspect(src)
	if err != nil {
		t.Fatal(err)
	}
	closeInspectTempFiles()
	for _, path := range []string{first, second} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the copy was not removed: %s", path)
		}
	}
	inspectMu.Lock()
	remaining := len(inspectHeld)
	inspectMu.Unlock()
	eq(t, remaining, 0, "the registry is empty")
	closeInspectTempFiles() // idempotent
}

func TestInspectOpenPreconditions(t *testing.T) {
	noPlugin := "No inspector plugin is available. Start a supported inspector host, or use inspector.command for a standalone command."

	t.Run("outside Windows Terminal no plugin is available", func(t *testing.T) {
		stubInspect(t, "")
		run := inspectRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"), stateComplete)
		_, err := openInspector(map[string]any{"id": run.id, "index": 0})
		if err == nil || err.Error() != noPlugin {
			t.Errorf("the dispatcher's text: %v", err)
		}
	})
	t.Run("without wt.exe anywhere", func(t *testing.T) {
		stubInspect(t, "wt-session")
		inspectFindWT = func() (string, error) {
			return "", errors.New("wt.exe was not found (PATH, the WindowsApps alias and the installed package)")
		}
		run := inspectRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"), stateComplete)
		_, err := openInspector(map[string]any{"id": run.id, "index": 0})
		if err == nil || !strings.Contains(err.Error(), "was not found") {
			t.Errorf("the discovery text: %v", err)
		}
	})
	t.Run("without a child session", func(t *testing.T) {
		stubInspect(t, "wt-session")
		run := inspectRun(t, "", stateComplete)
		_, err := openInspector(map[string]any{"id": run.id, "index": 0})
		if err == nil || err.Error() != run.id+" has no child session to open." {
			t.Errorf("text: %v", err)
		}
	})
	t.Run("with a session file that is gone", func(t *testing.T) {
		stubInspect(t, "wt-session")
		run := inspectRun(t, filepath.Join(t.TempDir(), "gone.jsonl"), stateComplete)
		_, err := openInspector(map[string]any{"id": run.id, "index": 0})
		if err == nil || err.Error() != run.id+" has no child session to open." {
			t.Errorf("text: %v", err)
		}
	})
}

func TestInspectOpensATabOnTheCopy(t *testing.T) {
	spawned := stubInspect(t, "wt-session")
	body := "{\"type\":\"session\",\"id\":\"child-1\"}\n{\"type\":\"message\",\"id\":\"m1\"}\n"
	run := inspectRun(t, writeSessionFile(t, body), stateComplete)

	note, err := openInspector(map[string]any{"id": run.id, "index": 0})
	if err != nil {
		t.Fatalf("notice: %v", err)
	}
	if note != "Opened "+run.id+" (scout) in a new Windows Terminal tab." {
		t.Errorf("notice: %q", note)
	}
	if len(*spawned) != 1 {
		t.Fatalf("spawned %d times", len(*spawned))
	}
	argv := (*spawned)[0]
	if argv[0] != `C:\wt\wt.exe` {
		t.Errorf("wt is launched by its full path: %v", argv)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "-w 0 new-tab") || !strings.Contains(joined, "--title subagent "+run.id+" · scout") {
		t.Errorf("argv: %v", argv)
	}
	if !strings.Contains(joined, "-d /work") {
		t.Errorf("the tab starts in the run's cwd: %v", argv)
	}
	// --session names the copy, never the original
	var sessionArg string
	for i, a := range argv {
		if a == "--session" && i+1 < len(argv) {
			sessionArg = argv[i+1]
		}
	}
	src := runInspectorSession(run, 0)
	if sessionArg == "" || sessionArg == src {
		t.Errorf("--session must name the copy, not the original: %v", argv)
	}
	data, err := os.ReadFile(sessionArg)
	if err != nil || string(data) != body {
		t.Errorf("the copy at --session (%q): %v", sessionArg, err)
	}
}

func TestInspectKeepsLiveRunsOpenable(t *testing.T) {
	// the copy makes a live child safe to inspect: the original is only read, and a torn tail is trimmed
	spawned := stubInspect(t, "wt-session")
	run := inspectRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n{\"type\":\"message\",\"id\":\"partial"), stateRunning)

	if _, err := openInspector(map[string]any{"id": run.id, "index": 0}); err != nil {
		t.Fatalf("a live run must be inspectable: %v", err)
	}
	if len(*spawned) != 1 {
		t.Fatal("no tab")
	}
}

func TestInspectReportsASpawnFailure(t *testing.T) {
	spawned := stubInspect(t, "wt-session")
	inspectSpawn = func([]string) error { return os.ErrPermission }
	run := inspectRun(t, writeSessionFile(t, "{\"type\":\"session\"}\n"), stateComplete)

	_, err := openInspector(map[string]any{"id": run.id, "index": 0})
	if err == nil {
		t.Fatal("a failed spawn must report")
	}
	if !strings.Contains(err.Error(), "could not open") {
		t.Errorf("text: %v", err)
	}
	if len(*spawned) != 0 {
		t.Error("the spawn error path must not record a spawn")
	}
	inspectMu.Lock()
	remaining := len(inspectHeld)
	inspectMu.Unlock()
	eq(t, remaining, 0, "the copy is discarded when the tab never opened")
}

func TestEnterOpensTheTabAndClosesTheOverlay(t *testing.T) {
	spawned := stubInspect(t, "wt-session")
	fleet.reset()
	t.Cleanup(fleet.reset)
	body := "{\"type\":\"session\",\"id\":\"child-1\"}\n"
	run := fleet.beginRun("single", "scout", "t", "/work")
	s := run.addStep("scout", "t", "")
	s.state = stateComplete
	s.session = writeSessionFile(t, body)
	c := inspectorFor(t, 10)

	res, err := c.HandleInput("\r")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Done {
		t.Errorf("the overlay closes with the tab; notice: %q", c.notice)
	}
	if len(*spawned) != 1 {
		t.Fatalf("spawned %d times", len(*spawned))
	}
}

func TestEnterShowsTheDispatcherTextOutsideWindowsTerminal(t *testing.T) {
	stubInspect(t, "")
	fleet.reset()
	t.Cleanup(fleet.reset)
	run := fleet.beginRun("single", "scout", "t", "/work")
	s := run.addStep("scout", "t", "")
	s.state = stateComplete
	s.session = writeSessionFile(t, "{\"type\":\"session\"}\n")
	c := inspectorFor(t, 10)

	res, err := c.HandleInput("\r")
	if err != nil {
		t.Fatal(err)
	}
	if res.Done {
		t.Error("the overlay stays open")
	}
	want := "No inspector plugin is available. Start a supported inspector host, or use inspector.command for a standalone command."
	if c.notice != want {
		t.Errorf("notice: %q", c.notice)
	}
}
