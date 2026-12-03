// Package pty provides a zero-dependency, cgo-free interactive pseudo-terminal
// driver coupled with internal/vt100's 2D virtual terminal cell grid.
package pty

import (
	"fmt"
	"strings"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/vt100"
)

// Supported reports whether interactive PTY sessions are supported on the current OS.
func Supported() bool { return supported }

// StartConfig configures a PTY child process launch.
type StartConfig struct {
	Binary  string
	Args    []string
	WorkDir string
	Env     []string
	Rows    int
	Cols    int
}

// Snapshot is an immutable view of the VT100 terminal screen at a point in time.
type Snapshot struct {
	Rows          int           `json:"rows"`
	Cols          int           `json:"cols"`
	CursorRow     int           `json:"cursorRow"`
	CursorCol     int           `json:"cursorCol"`
	Lines         []string      `json:"lines"`
	Text          string        `json:"text"`
	Metrics       vt100.Metrics `json:"metrics"`
	HasTrueColor  bool          `json:"hasTrueColor"`
	HasColor      bool          `json:"hasColor"`
	AltScreen     bool          `json:"altScreen"`
	Exited        bool          `json:"exited"`
	ExitCode      int           `json:"exitCode"`
	RawBytesCount int           `json:"rawBytesCount"`
}

// FindRow returns the first 0-indexed row whose rendered text contains needle, or -1.
func (s Snapshot) FindRow(needle string, caseInsensitive bool) int {
	if needle == "" {
		return -1
	}
	if caseInsensitive {
		needle = strings.ToLower(needle)
	}
	for r, line := range s.Lines {
		hay := line
		if caseInsensitive {
			hay = strings.ToLower(hay)
		}
		if strings.Contains(hay, needle) {
			return r
		}
	}
	return -1
}

// FindLastRow returns the last 0-indexed row whose rendered text contains needle, or -1.
func (s Snapshot) FindLastRow(needle string, caseInsensitive bool) int {
	if needle == "" {
		return -1
	}
	if caseInsensitive {
		needle = strings.ToLower(needle)
	}
	for r := len(s.Lines) - 1; r >= 0; r-- {
		hay := s.Lines[r]
		if caseInsensitive {
			hay = strings.ToLower(hay)
		}
		if strings.Contains(hay, needle) {
			return r
		}
	}
	return -1
}

// KeyBytes maps a friendly key name (e.g. "Enter", "Esc", "Tab", "Backspace",
// "Ctrl+C", "Ctrl+U", "Up", "Down", "Left", "Right") to terminal bytes.
func KeyBytes(name string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "enter", "return", "cr":
		return []byte("\r"), nil
	case "lf", "newline":
		return []byte("\n"), nil
	case "esc", "escape":
		return []byte("\x1b"), nil
	case "tab":
		return []byte("\t"), nil
	case "shift+tab", "backtab":
		return []byte("\x1b[Z"), nil
	case "backspace", "bs":
		return []byte{0x7f}, nil
	case "space":
		return []byte(" "), nil
	case "up", "arrowup":
		return []byte("\x1b[A"), nil
	case "down", "arrowdown":
		return []byte("\x1b[B"), nil
	case "right", "arrowright":
		return []byte("\x1b[C"), nil
	case "left", "arrowleft":
		return []byte("\x1b[D"), nil
	case "ctrl+c":
		return []byte{0x03}, nil
	case "ctrl+d":
		return []byte{0x04}, nil
	case "ctrl+u":
		return []byte{0x15}, nil
	case "ctrl+l":
		return []byte{0x0c}, nil
	case "ctrl+a":
		return []byte{0x01}, nil
	case "ctrl+e":
		return []byte{0x05}, nil
	default:
		if strings.HasPrefix(strings.ToLower(name), "ctrl+") && len(name) == 6 {
			ch := strings.ToLower(name)[5]
			if ch >= 'a' && ch <= 'z' {
				return []byte{ch - 'a' + 1}, nil
			}
		}
		return nil, fmt.Errorf("pty: unknown key %q", name)
	}
}
