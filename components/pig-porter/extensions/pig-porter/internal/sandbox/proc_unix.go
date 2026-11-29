//go:build !windows

package sandbox

import (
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

// FindTaggedPIDs returns all live PIDs (excluding the current process) whose
// environment contains PORTER_RUN_TAG=<tag>, plus their live descendant PIDs.
func FindTaggedPIDs(tag string) []int {
	if strings.TrimSpace(tag) == "" {
		return nil
	}
	needle := RunTagEnvKey + "=" + tag
	myPID := os.Getpid()
	found := make(map[int]struct{})

	if st, err := os.Stat("/proc"); err == nil && st.IsDir() {
		findTaggedPIDsProcFS(needle, myPID, found)
	} else {
		findTaggedPIDsPS(needle, myPID, found)
	}

	if len(found) == 0 {
		return nil
	}

	// Include live descendants (covers processes whose environ `ps eww` cannot read,
	// e.g. SIP-protected binaries on macOS).
	parents := allProcessParents()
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

func findTaggedPIDsProcFS(needle string, myPID int, found map[int]struct{}) {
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
		for _, item := range strings.Split(string(raw), "\x00") {
			if item == needle {
				found[pid] = struct{}{}
				break
			}
		}
	}
}

func findTaggedPIDsPS(needle string, myPID int, found map[int]struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "eww", "-ax", "-o", "pid=,command=")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, needle) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 || pid == myPID {
			continue
		}
		found[pid] = struct{}{}
	}
}

func allProcessParents() map[int]int {
	parents := make(map[int]int)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-ax", "-o", "pid=,ppid=")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return parents
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 == nil && err2 == nil && pid > 0 {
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
