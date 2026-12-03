//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/vt100"
)

// Session owns a live child process attached to a pseudo-terminal plus a
// synchronized VT100 virtual terminal screen fed continuously by a reader goroutine.
type Session struct {
	cmd    *exec.Cmd
	master *os.File
	screen *vt100.Screen

	mu       sync.Mutex
	rawLog   []byte
	lastData time.Time
	version  uint64
	exited   bool
	exitCode int
	exitErr  error
	closed   bool

	doneCh chan struct{}
	readCh chan struct{}
}

// Start spawns binary with args/env/workDir attached to a new PTY of size rows x cols.
func Start(ctx context.Context, cfg StartConfig) (*Session, error) {
	if strings.TrimSpace(cfg.Binary) == "" {
		return nil, errors.New("pty: binary is required")
	}
	rows := cfg.Rows
	cols := cfg.Cols
	if rows <= 0 {
		rows = 36
	}
	if cols <= 0 {
		cols = 120
	}

	master, slave, err := openPTYPair()
	if err != nil {
		return nil, fmt.Errorf("pty open: %w", err)
	}
	if err := setWinsize(slave, uint16(rows), uint16(cols)); err != nil {
		_ = master.Close()
		_ = slave.Close()
		return nil, fmt.Errorf("pty set initial winsize: %w", err)
	}

	cmd := exec.CommandContext(ctx, cfg.Binary, cfg.Args...)
	cmd.Dir = cfg.WorkDir
	cmd.Env = cfg.Env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = master.Close()
		_ = slave.Close()
		return nil, fmt.Errorf("pty start %s: %w", cfg.Binary, err)
	}
	// Parent closes slave immediately so EOF is observed on master when the child exits.
	_ = slave.Close()

	sess := &Session{
		cmd:      cmd,
		master:   master,
		screen:   vt100.New(rows, cols),
		lastData: time.Now(),
		doneCh:   make(chan struct{}),
		readCh:   make(chan struct{}),
	}

	go sess.readLoop()
	go sess.waitLoop()
	return sess, nil
}

func (s *Session) readLoop() {
	defer close(s.readCh)
	buf := make([]byte, 8192)
	for {
		n, err := s.master.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			s.mu.Lock()
			s.rawLog = append(s.rawLog, chunk...)
			_, _ = s.screen.Write(chunk)
			s.lastData = time.Now()
			s.version++
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) waitLoop() {
	err := s.cmd.Wait()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	s.mu.Lock()
	s.exited = true
	s.exitCode = code
	s.exitErr = err
	s.mu.Unlock()
	close(s.doneCh)
}

// Write sends raw bytes (text or escape key sequences) to the PTY master.
func (s *Session) Write(data []byte) error {
	if s == nil || s.master == nil {
		return errors.New("pty: session closed")
	}
	_, err := s.master.Write(data)
	return err
}

// Resize updates the PTY window size (TIOCSWINSZ), updates the VT100 grid, and
// sends SIGWINCH to the child process group.
func (s *Session) Resize(rows, cols int) error {
	if rows <= 0 || cols <= 0 {
		return fmt.Errorf("pty: invalid resize %dx%d", rows, cols)
	}
	if err := setWinsize(s.master, uint16(rows), uint16(cols)); err != nil {
		return fmt.Errorf("pty TIOCSWINSZ %dx%d: %w", rows, cols, err)
	}
	s.mu.Lock()
	s.screen.Resize(rows, cols)
	s.version++
	s.mu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		// Signal the child's session/process group (created via Setsid).
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGWINCH)
	}
	return nil
}

// Snapshot returns a thread-safe point-in-time snapshot of the VT100 grid & metrics.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, c := s.screen.Cursor()
	return Snapshot{
		Rows:          s.screen.Rows(),
		Cols:          s.screen.Cols(),
		CursorRow:     r,
		CursorCol:     c,
		Lines:         s.screen.Lines(),
		Text:          s.screen.Text(),
		Metrics:       s.screen.Metrics(),
		HasTrueColor:  s.screen.HasTrueColorCells(),
		HasColor:      s.screen.HasColorCells(),
		AltScreen:     s.screen.AltScreenActive(),
		Exited:        s.exited,
		ExitCode:      s.exitCode,
		RawBytesCount: len(s.rawLog),
	}
}

// RawOutput returns a copy of all raw PTY bytes captured so far.
func (s *Session) RawOutput() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, len(s.rawLog))
	copy(out, s.rawLog)
	return out
}

// WaitUntilSettled waits until either (a) all requiredSubstrings appear on the
// rendered VT100 screen and output has been quiet for settleQuiet, or (b) output
// has been quiet for settleQuiet after minWait, or (c) maxWait elapses.
func (s *Session) WaitUntilSettled(maxWait, settleQuiet, minWait time.Duration, requiredSubstrings []string) Snapshot {
	if maxWait <= 0 {
		maxWait = 3 * time.Second
	}
	if settleQuiet <= 0 {
		settleQuiet = 350 * time.Millisecond
	}
	if minWait < 0 {
		minWait = 0
	}
	start := time.Now()
	deadline := start.Add(maxWait)
	lowerNeedles := make([]string, len(requiredSubstrings))
	for i, sub := range requiredSubstrings {
		lowerNeedles[i] = strings.ToLower(sub)
	}

	var cachedVersion uint64
	var hasCached bool
	var cachedSnap Snapshot
	var cachedMatched bool

	for {
		now := time.Now()
		s.mu.Lock()
		ver := s.version
		quietFor := now.Sub(s.lastData)
		exited := s.exited
		s.mu.Unlock()

		// Only materialize a full Snapshot when the screen version changed (or exiting/deadline).
		if !hasCached || ver != cachedVersion || exited {
			cachedSnap = s.Snapshot()
			cachedVersion = ver
			hasCached = true
			cachedMatched = true
			if len(lowerNeedles) > 0 {
				lowerText := strings.ToLower(cachedSnap.Text)
				for _, sub := range lowerNeedles {
					if !strings.Contains(lowerText, sub) {
						cachedMatched = false
						break
					}
				}
			}
		}

		elapsed := now.Sub(start)
		if cachedSnap.Exited {
			return cachedSnap
		}
		if len(lowerNeedles) > 0 {
			if cachedMatched && quietFor >= 120*time.Millisecond && elapsed >= minWait {
				return cachedSnap
			}
		} else if elapsed >= minWait && quietFor >= settleQuiet {
			return cachedSnap
		}
		if now.After(deadline) {
			return cachedSnap
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// WaitExit waits up to timeout for the child process to exit cleanly.
func (s *Session) WaitExit(timeout time.Duration) (int, bool) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	select {
	case <-s.doneCh:
		s.mu.Lock()
		code := s.exitCode
		s.mu.Unlock()
		return code, true
	case <-time.After(timeout):
		return -1, false
	}
}

// Close terminates the process group (SIGTERM -> SIGKILL if needed) and closes the PTY master.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	exited := s.exited
	s.mu.Unlock()

	if !exited && s.cmd != nil && s.cmd.Process != nil {
		pid := s.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		select {
		case <-s.doneCh:
		case <-time.After(750 * time.Millisecond):
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			select {
			case <-s.doneCh:
			case <-time.After(750 * time.Millisecond):
			}
		}
	}
	err := s.master.Close()
	select {
	case <-s.readCh:
	case <-time.After(300 * time.Millisecond):
	}
	return err
}
