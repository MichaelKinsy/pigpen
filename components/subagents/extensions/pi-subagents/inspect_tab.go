package pi_subagents

// Enter/H (the original's Inspect) opens the selected child's session in a NEW WINDOWS TERMINAL TAB when pig runs
// inside Windows Terminal: the child's transcript is copied to a named temp file (the original is never written),
// the copy is held open against writes (inspect_windows.go: the tab can read the history but every append it makes
// is refused, so an inspection can never persist anything), and `wt` starts `pig --session <copy>` in the run's
// cwd. The copies are removed when the session shuts down (extension.go). Outside Windows Terminal, or without a
// persisted child session, Enter keeps the original's refusal text — the original's Inspect plugin is not ported.

import (
	"bytes"
	"encoding/json"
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

// inspectHeld is every snapshot copy and its blocking handle, closed and removed at session shutdown.
var (
	inspectMu   sync.Mutex
	inspectHeld = map[string]*os.File{}
)

// inspectNotice is what Enter does for the selected item: the notice to show and whether the overlay should close
// (it closes once the tab is open — the user has moved there).
func inspectNotice(item fleetItem) (string, bool) {
	if inspectEnv("WT_SESSION") == "" {
		return refusal("the Inspect plugin (`Enter`/`H`)"), false // not Windows Terminal: unchanged behavior
	}
	wt, err := inspectFindWT()
	if err != nil {
		return "Windows Terminal (wt.exe) was not found; the tab cannot open.", false
	}
	session := item.session
	run := runByID(item.runID)
	if session == "" && run != nil {
		if _, dir, id := run.getLaunch(); dir != "" && id != "" {
			session = sessionFile(dir, id)
		}
	}
	if session == "" {
		return fmt.Sprintf("%s has no child session to open.", item.runID), false
	}
	if _, err := os.Stat(session); err != nil {
		return fmt.Sprintf("%s has no child session to open.", item.runID), false
	}
	cwd := ""
	if run != nil {
		cwd = run.cwd
	}
	copyPath, err := snapshotSessionForInspect(session)
	if err != nil {
		return "The session could not be copied: " + err.Error(), false
	}
	title := fmt.Sprintf("subagent %s · %s", item.runID, item.agent)
	if err := inspectSpawn(wtTabArgs(wt, copyPath, cwd, title, pigBinary())); err != nil {
		discardInspectCopy(copyPath)
		return "The Windows Terminal tab could not open: " + err.Error(), false
	}
	return fmt.Sprintf("Opened %s (%s) in a new Windows Terminal tab.", item.runID, item.agent), true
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
