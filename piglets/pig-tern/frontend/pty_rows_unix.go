//go:build unix

package frontend

import (
	"os"
	"syscall"
	"unsafe"
)

func detectTerminalRows() int {
	var ws struct {
		row, col, xpixel, ypixel uint16
	}
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		os.Stdout.Fd(),
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&ws)),
	)
	if errno != 0 || ws.row == 0 {
		return 0
	}
	return int(ws.row)
}
