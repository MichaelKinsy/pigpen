package pi_subagents

// The built-in inspector plugin: Enter/H (the original's Inspect) opens the selected child's session in a NEW
// WINDOWS TERMINAL TAB when pig runs inside Windows Terminal. The transcript is copied to a named temp file (the
// original is never written), the copy is held open against writes (inspect_windows.go: the tab can read the
// history but every append it makes is refused, so an inspection can never persist anything), and `wt` starts
// `pig --session <copy>` in the run's cwd. The copies are removed when the session shuts down (extension.go).
// The plugin answers only `available` and `open` — a tab cannot be statused or closed through the port — and the
// dispatcher (inspectors.go) carries the original's texts when no plugin applies.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
)

// inspectTempPattern names the snapshots: a random middle (os.CreateTemp) and the .jsonl suffix pig's path
// detection keys on (a separator or .jsonl makes --session treat the argument as a path).
const inspectTempPattern = "subagent-inspect-*.jsonl"

var (
	// the seams the tests replace: the environment, the wt discovery and the spawn.
	inspectEnv      = os.Getenv
	inspectLookPath = exec.LookPath
	inspectFindWT   = findWindowsTerminal // wt.exe: PATH, then the WindowsApps alias, then the installed package
	inspectSpawn    = spawnWindowsTerminalTab
)

// terminalInspector is the built-in plugin (the original's roster holds Herdr and Ghostty; this is the port's).
type terminalInspector struct{}

func (terminalInspector) Name() string { return "windows-terminal" }

// Available reads the environment only: pig runs inside Windows Terminal. The wt.exe discovery happens in Open so
// a missing wt keeps its specific diagnostic instead of the generic no-plugin text.
func (terminalInspector) Available(InspectorContext) bool { return inspectEnv("WT_SESSION") != "" }

// Owns is false: the port does not track open tabs, so status and close answer with the original's
// no-owner text (a Herdr plugin would answer from its pane).
func (terminalInspector) Owns(InspectorContext) bool { return false }

// Open snapshots the child's transcript and starts the tab on the copy.
func (terminalInspector) Open(ctx InspectorContext, launch InspectorLaunch, _ map[string]any) (string, error) {
	target := ctx.Target
	wt, err := inspectFindWT()
	if err != nil {
		return "", err
	}
	if target.Session == "" {
		return "", fmt.Errorf("%s has no child session to open.", target.RunID)
	}
	if _, err := os.Stat(target.Session); err != nil {
		return "", fmt.Errorf("%s has no child session to open.", target.RunID)
	}
	copyPath, err := snapshotSessionForInspect(target.Session)
	if err != nil {
		return "", errors.New("The session could not be copied: " + err.Error())
	}
	title := fmt.Sprintf("subagent %s · %s", target.RunID, target.Agent)
	if err := inspectSpawn(wtTabArgs(wt, copyPath, target.Cwd, title, launch.Executable)); err != nil {
		discardInspectCopy(copyPath)
		return "", errors.New("The Windows Terminal tab could not open: " + err.Error())
	}
	return fmt.Sprintf("Opened %s (%s) in a new Windows Terminal tab.", target.RunID, target.Agent), nil
}

// wtTabArgs is the wt command: a new tab in this window (-w 0), starting in the run's cwd, titled after the run,
// running pig on the snapshot copy. The resolved wt executable is argv[0]: the tab is launched by full path.
func wtTabArgs(wt, sessionPath, cwd, title, pig string) []string {
	return []string{
		wt,
		"-w", "0", "new-tab",
		"-d", cwd,
		"--title", title,
		"--suppressApplicationTitle",
		pig, "--session", sessionPath,
	}
}

// runByID is the registry's run for an id (the inspector's items are built from a snapshot; this reads a fresh one).
func runByID(id string) *runRecord {
	for _, r := range fleet.snapshot() {
		if r.id == id {
			return r
		}
	}
	return nil
}

// snapshotSessionForInspect copies src to a named temp .jsonl, trims a torn tail a live child may have left, and
// holds the copy open against writes. The original is only read.
func snapshotSessionForInspect(src string) (string, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	data = trimInspectTail(data)
	f, err := os.CreateTemp("", inspectTempPattern)
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	if err := holdInspectCopy(path); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// trimInspectTail keeps only complete records: a live child can be appended to mid-line, and a file that does not
// end in a newline would be glued to pig's next append (it writes "record\n").
func trimInspectTail(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	if data[len(data)-1] == '\n' {
		return data
	}
	if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		if json.Valid(data[i+1:]) {
			return append(append([]byte(nil), data...), '\n') // a whole record that simply lacks its newline
		}
		return data[:i+1]
	}
	if json.Valid(data) {
		return append(append([]byte(nil), data...), '\n')
	}
	return nil // one torn record and nothing before it
}

// holdInspectCopy opens the blocking handle on a finished copy (inspect_windows.go).
func holdInspectCopy(path string) error {
	h, err := openInspectHold(path)
	if err != nil {
		return err
	}
	inspectMu.Lock()
	inspectHeld[path] = h
	inspectMu.Unlock()
	return nil
}

// discardInspectCopy closes and removes one copy whose tab never opened.
func discardInspectCopy(path string) {
	inspectMu.Lock()
	h := inspectHeld[path]
	delete(inspectHeld, path)
	inspectMu.Unlock()
	if h != nil {
		_ = h.Close()
	}
	_ = os.Remove(path)
}

// closeInspectTempFiles releases every snapshot: the handles close, then the files go. A tab that still holds one
// open fails the remove and leaves it for the OS temp cleanup — nothing here may fail the shutdown.
func closeInspectTempFiles() {
	inspectMu.Lock()
	held := inspectHeld
	inspectHeld = map[string]*os.File{}
	inspectMu.Unlock()
	for path, h := range held {
		_ = h.Close()
		_ = os.Remove(path)
	}
}

// inspectMu guards inspectHeld.
var inspectMu sync.Mutex

// inspectHeld is every snapshot copy and its blocking handle, closed and removed at session shutdown.
var inspectHeld = map[string]*os.File{}
