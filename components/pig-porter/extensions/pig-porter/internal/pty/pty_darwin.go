//go:build darwin

package pty

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

const supported = true

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func openPTYPair() (master, slave *os.File, err error) {
	fd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, &os.PathError{Op: "open", Path: "/dev/ptmx", Err: err}
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")

	var name [128]byte
	for _, step := range []struct {
		req uintptr
		arg unsafe.Pointer
	}{
		{syscall.TIOCPTYGRANT, nil},
		{syscall.TIOCPTYUNLK, nil},
		{syscall.TIOCPTYGNAME, unsafe.Pointer(&name[0])},
	} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), step.req, uintptr(step.arg)); errno != 0 {
			_ = master.Close()
			return nil, nil, &os.PathError{Op: "ioctl", Path: "/dev/ptmx", Err: errno}
		}
	}

	end := bytes.IndexByte(name[:], 0)
	if end < 0 {
		end = len(name)
	}
	slavePath := string(name[:end])

	slaveFD, err := syscall.Open(slavePath, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, &os.PathError{Op: "open", Path: slavePath, Err: err}
	}
	return master, os.NewFile(uintptr(slaveFD), slavePath), nil
}

func setWinsize(f *os.File, rows, cols uint16) error {
	ws := winsize{Row: rows, Col: cols}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return errno
	}
	return nil
}
