package pi_subagents

// Enter/H's Windows Terminal tab: the argv, the snapshot copy (torn tail, naming), the read-only hold's lifecycle,
// and the precondition matrix through inspectNotice and the inspector's Enter key.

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

func TestInspectNoticePreconditions(t *testing.T) {
	t.Run("outside Windows Terminal the refusal stands", func(t *testing.T) {
		stubInspect(t, "")
		note, done := inspectNotice(fleetItem{runID: "run-1", agent: "scout"})
		if note != refusal("the Inspect plugin (`Enter`/`H`)") {
			t.Errorf("notice: %q", note)
		}
		if done {
			t.Error("the overlay stays open")
		}
	})
	t.Run("without wt.exe anywhere", func(t *testing.T) {
		stubInspect(t, "wt-session")
		inspectFindWT = func() (string, error) { return "", errors.New("wt.exe was not found") }
		note, _ := inspectNotice(fleetItem{runID: "run-1", agent: "scout"})
		if !strings.Contains(note, "was not found") {
			t.Errorf("notice: %q", note)
		}
	})
	t.Run("without a child session", func(t *testing.T) {
		stubInspect(t, "wt-session")
		note, _ := inspectNotice(fleetItem{runID: "run-9", agent: "scout"})
		if note != "run-9 has no child session to open." {
			t.Errorf("notice: %q", note)
		}
	})
	t.Run("with a session file that is gone", func(t *testing.T) {
		stubInspect(t, "wt-session")
		note, _ := inspectNotice(fleetItem{runID: "run-9", agent: "scout", session: filepath.Join(t.TempDir(), "gone.jsonl")})
		if note != "run-9 has no child session to open." {
			t.Errorf("notice: %q", note)
		}
	})
}

func TestInspectNoticeOpensATabOnTheCopy(t *testing.T) {
	spawned := stubInspect(t, "wt-session")
	fleet.reset()
	t.Cleanup(fleet.reset)
	run := fleet.beginRun("single", "scout", "t", "/work")
	run.setLaunch(childRequest{}, "dir", "child-1")
	body := "{\"type\":\"session\",\"id\":\"child-1\"}\n{\"type\":\"message\",\"id\":\"m1\"}\n"
	src := writeSessionFile(t, body)

	note, done := inspectNotice(fleetItem{runID: run.id, agent: "scout", session: src, state: stateComplete})
	if !done {
		t.Fatalf("notice: %q", note)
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
	if sessionArg == "" || sessionArg == src {
		t.Errorf("--session must name the copy, not the original: %v", argv)
	}
	data, err := os.ReadFile(sessionArg)
	if err != nil || string(data) != body {
		t.Errorf("the copy at --session (%q): %v", sessionArg, err)
	}
}

func TestInspectNoticeKeepsLiveRunsOpenable(t *testing.T) {
	// the copy makes a live child safe to inspect: the original is only read, and a torn tail is trimmed
	spawned := stubInspect(t, "wt-session")
	fleet.reset()
	t.Cleanup(fleet.reset)
	run := fleet.beginRun("single", "worker", "t", "/work")
	s := run.addStep("worker", "t", "")
	s.state = stateRunning
	src := writeSessionFile(t, "{\"type\":\"session\"}\n{\"type\":\"message\",\"id\":\"partial")

	note, done := inspectNotice(fleetItem{runID: run.id, agent: "worker", session: src, state: stateRunning})
	if !done {
		t.Fatalf("a live run must be inspectable: %q", note)
	}
	if len(*spawned) != 1 {
		t.Fatal("no tab")
	}
}

func TestInspectNoticeReportsASpawnFailure(t *testing.T) {
	spawned := stubInspect(t, "wt-session")
	inspectSpawn = func([]string) error { return os.ErrPermission }
	fleet.reset()
	t.Cleanup(fleet.reset)
	run := fleet.beginRun("single", "scout", "t", "/work")
	src := writeSessionFile(t, "{\"type\":\"session\"}\n")

	note, done := inspectNotice(fleetItem{runID: run.id, agent: "scout", session: src})
	if done {
		t.Error("a failed spawn keeps the overlay open")
	}
	if !strings.Contains(note, "could not open") {
		t.Errorf("notice: %q", note)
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

func TestEnterKeepsTheRefusalOutsideWindowsTerminal(t *testing.T) {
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
	if c.notice != refusal("the Inspect plugin (`Enter`/`H`)") {
		t.Errorf("notice: %q", c.notice)
	}
}
