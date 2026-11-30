//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !windows

package frontend

func queryTerminalSize() (cols, rows int, ok bool) {
	return 0, 0, false
}

func watchResize(onResize func()) func() {
	return func() {}
}
