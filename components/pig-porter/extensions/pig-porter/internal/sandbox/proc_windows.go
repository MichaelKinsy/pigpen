//go:build windows

package sandbox

import (
	"errors"
	"os/exec"
	"syscall"
)

const createNewProcessGroup = 0x00000200

func configureProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewProcessGroup,
	}
}

func terminateProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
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
const LeakCheckSupported = false

// FindTaggedPIDs is a safe no-op stub on Windows.
func FindTaggedPIDs(tag string) []int {
	return nil
}

// ReapTagged is a safe no-op stub on Windows.
func ReapTagged(tag string) []int {
	return nil
}
