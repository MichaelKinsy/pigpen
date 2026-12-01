//go:build !unix

package frontend

func detectTerminalRows() int { return 0 }
