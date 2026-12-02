//go:build !windows

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func configureProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func exitCodeFromErr(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// LeakCheckSupported reports whether tagged process-leak detection is available on this OS.
const LeakCheckSupported = true

// FindTaggedPIDs returns all live PIDs (excluding the current process) whose
// environment contains PORTER_RUN_TAG=<tag>, plus their live descendant PIDs.
func FindTaggedPIDs(tag string) []int {
	if strings.TrimSpace(tag) == "" {
		return nil
	}
	needle := RunTagEnvKey + "=" + tag
	myPID := os.Getpid()
	found := make(map[int]struct{})

	var parents map[int]int
	if st, err := os.Stat("/proc"); err == nil && st.IsDir() {
		findTaggedPIDsProcFS([]byte(needle), myPID, found)
		if len(found) == 0 {
			return nil
		}
		parents = allProcessParents()
	} else {
		// Single `ps` invocation captures pid, ppid, and environ together (eliminating
		// a second `ps` fork/exec on macOS/BSD when descendants must be traversed).
		parents = findTaggedPIDsAndParentsPS([]byte(needle), myPID, found)
		if len(found) == 0 {
			return nil
		}
	}

	// Include live descendants (covers processes whose environ `ps eww` cannot read,
	// e.g. SIP-protected binaries on macOS).
	changed := true
	for changed {
		changed = false
		for pid, ppid := range parents {
			if pid == myPID {
				continue
			}
			if _, ok := found[ppid]; ok {
				if _, exists := found[pid]; !exists {
					found[pid] = struct{}{}
					changed = true
				}
			}
		}
	}

	pids := make([]int, 0, len(found))
	for pid := range found {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	return pids
}

func findTaggedPIDsProcFS(needle []byte, myPID int, found map[int]struct{}) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == myPID {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if err != nil {
			continue
		}
		// Exact NUL-delimited byte scan avoids allocating strings.Split slices per process.
		if !bytes.Contains(raw, needle) {
			continue
		}
		for len(raw) > 0 {
			idx := bytes.IndexByte(raw, 0)
			var item []byte
			if idx < 0 {
				item = raw
				raw = nil
			} else {
				item = raw[:idx]
				raw = raw[idx+1:]
			}
			if bytes.Equal(item, needle) {
				found[pid] = struct{}{}
				break
			}
		}
	}
}

func findTaggedPIDsAndParentsPS(needle []byte, myPID int, found map[int]struct{}) map[int]int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "eww", "-ax", "-o", "pid=,ppid=,command=")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	// Fast-path: if needle does not appear anywhere in `ps` output, skip line/parent parsing completely.
	if !bytes.Contains(out, needle) {
		return nil
	}
	parents := make(map[int]int, 128)
	for len(out) > 0 {
		nl := bytes.IndexByte(out, '\n')
		var line []byte
		if nl < 0 {
			line = out
			out = nil
		} else {
			line = out[:nl]
			out = out[nl+1:]
		}
		pid, rest, ok1 := parseLeadingInt(line)
		if !ok1 || pid <= 0 {
			continue
		}
		ppid, _, ok2 := parseLeadingInt(rest)
		if ok2 {
			parents[pid] = ppid
		}
		if pid != myPID && bytes.Contains(line, needle) {
			found[pid] = struct{}{}
		}
	}
	return parents
}

func parseLeadingInt(b []byte) (int, []byte, bool) {
	i := 0
	for i < len(b) && (b[i] == ' ' || b[i] == '\t') {
		i++
	}
	start := i
	val := 0
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		val = val*10 + int(b[i]-'0')
		i++
	}
	if i == start {
		return 0, b[i:], false
	}
	return val, b[i:], true
}

func allProcessParents() map[int]int {
	parents := make(map[int]int, 128)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-ax", "-o", "pid=,ppid=")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return parents
	}
	for len(out) > 0 {
		nl := bytes.IndexByte(out, '\n')
		var line []byte
		if nl < 0 {
			line = out
			out = nil
		} else {
			line = out[:nl]
			out = out[nl+1:]
		}
		pid, rest, ok1 := parseLeadingInt(line)
		ppid, _, ok2 := parseLeadingInt(rest)
		if ok1 && ok2 && pid > 0 {
			parents[pid] = ppid
		}
	}
	return parents
}

// ReapTagged finds every live process carrying PORTER_RUN_TAG=<tag> (and their
// descendants), terminates them (SIGTERM -> SIGKILL), and returns the PIDs that
// were initially leaked so callers can both clean up and fail leak assertions.
func ReapTagged(tag string) []int {
	initial := FindTaggedPIDs(tag)
	if len(initial) == 0 {
		return nil
	}

	for _, pid := range initial {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}

	termDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(termDeadline) {
		remaining := FindTaggedPIDs(tag)
		if len(remaining) == 0 {
			return initial
		}
		time.Sleep(50 * time.Millisecond)
	}

	remaining := FindTaggedPIDs(tag)
	for _, pid := range remaining {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}

	killDeadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(killDeadline) {
		still := FindTaggedPIDs(tag)
		if len(still) == 0 {
			return initial
		}
		time.Sleep(50 * time.Millisecond)
	}
	return initial
}
