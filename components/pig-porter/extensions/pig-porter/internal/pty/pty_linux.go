//go:build linux

package pty

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

const supported = true

const (
	tiocgptn   = 0x80045430 // _IOR('T', 0x30, unsigned int)
	tiocsptlck = 0x40045431 // _IOW('T', 0x31, int)
)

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

	var ptn uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), tiocgptn, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		_ = master.Close()
		return nil, nil, &os.PathError{Op: "ioctl(TIOCGPTN)", Path: "/dev/ptmx", Err: errno}
	}
	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), tiocsptlck, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = master.Close()
		return nil, nil, &os.PathError{Op: "ioctl(TIOCSPTLCK)", Path: "/dev/ptmx", Err: errno}
	}

	slavePath := "/dev/pts/" + strconv.FormatUint(uint64(ptn), 10)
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
