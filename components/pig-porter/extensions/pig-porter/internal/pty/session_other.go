//go:build !darwin && !linux

package pty

import (
	"context"
	"errors"
	"time"
)

const supported = false

// Session stub on platforms without POSIX PTY support (e.g. Windows).
type Session struct{}

func Start(_ context.Context, _ StartConfig) (*Session, error) {
	return nil, errors.New("pty: interactive POSIX PTY channel is only supported on darwin and linux")
}

func (s *Session) Write(_ []byte) error                                        { return errors.New("pty: unsupported platform") }
func (s *Session) Resize(_, _ int) error                                       { return errors.New("pty: unsupported platform") }
func (s *Session) Snapshot() Snapshot                                          { return Snapshot{} }
func (s *Session) RawOutput() []byte                                           { return nil }
func (s *Session) WaitUntilSettled(_, _, _ time.Duration, _ []string) Snapshot { return Snapshot{} }
func (s *Session) WaitExit(_ time.Duration) (int, bool)                        { return -1, false }
func (s *Session) Close() error                                                { return nil }
