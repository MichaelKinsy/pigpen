package frontend

import (
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// The session is the terminal PiG reports its program status to (OSC 7501,
// fe.ProgramStatusSession). Tern reads the report on any pane: its pane
// icon shows working, waiting on the user, done or failed, its inbox and
// banners carry a blocked report's question, a finished turn can post a
// system notification, and closing the pane asks first only while the
// last state is working or blocked.
var _ fe.ProgramStatusSession = (*session)(nil)

// ProgramStatus writes PiG's report to the terminal as PiG would write it
// itself, through the terminal writer, so it stays whole between the SDK's
// messages. Under the session lock, it keeps its place among the frames.
// After a fallback PiG's own renderer owns the terminal and reports there,
// so the member writes nothing.
func (s *session) ProgramStatus(report string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastProgramStatus = report
	if s.closed || s.fellBack {
		return
	}
	_, _ = io.WriteString(s.out, report)
}

// emitBlockedProgramStatusLocked writes an OSC 7501 blocked status report for a
// native Tern dialog that bypassed PiG's host dialog stack. Caller holds s.mu.
func (s *session) emitBlockedProgramStatusLocked(kind, message string) {
	if s.closed || s.fellBack || s.suspended {
		return
	}
	app := s.env.AppName
	if app == "" {
		app = "pig"
	}
	if kind == "" {
		kind = "question"
	}
	firstLine := strings.TrimSpace(strings.SplitN(strings.ReplaceAll(message, "\r", ""), "\n", 2)[0])
	var report string
	if firstLine != "" {
		encoded := base64.StdEncoding.EncodeToString([]byte(firstLine))
		report = fmt.Sprintf("\x1b]7501;state=blocked:app=%s:kind=%s:msg=%s\x1b\\", app, kind, encoded)
	} else {
		report = fmt.Sprintf("\x1b]7501;state=blocked:app=%s:kind=%s\x1b\\", app, kind)
	}
	_, _ = io.WriteString(s.out, report)
}

// restoreProgramStatusLocked restores the last host-reported OSC 7501 status
// (or clears it when idle) after a native Tern dialog closes. Caller holds s.mu.
func (s *session) restoreProgramStatusLocked() {
	if s.closed || s.fellBack || s.suspended {
		return
	}
	if s.lastProgramStatus != "" {
		_, _ = io.WriteString(s.out, s.lastProgramStatus)
		return
	}
	_, _ = io.WriteString(s.out, "\x1b]7501;state=clear\x1b\\")
}
