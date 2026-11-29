//go:build darwin || linux

package pty

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPTYInteractiveGridAndSIGWINCHResize(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Spawn a small sh script that prints a truecolor FloatBox above a composer
	// prompt, responds to SIGWINCH by printing the updated stty size, and exits on "quit".
	script := `
printf '\033[2J\033[H'
printf '\033[38;2;255;200;0m╔══════════════╗\033[0m\r\n'
printf '║ /model       ║\r\n'
printf '╚══════════════╝\r\n'
printf '❯ /mo\r\n'
trap 'sz=$(stty size 2>/dev/null || echo "0 0"); printf "RESIZED:%s\r\n" "$sz"' WINCH
while IFS= read -r line; do
  case "$line" in
    *quit*) printf 'BYE\r\n'; exit 0 ;;
    *) printf 'ECHO:%s\r\n' "$line" ;;
  esac
done
`
	sess, err := Start(ctx, StartConfig{
		Binary:  "/bin/sh",
		Args:    []string{"-c", script},
		WorkDir: t.TempDir(),
		Env:     []string{"PATH=/usr/bin:/bin", "TERM=xterm-256color"},
		Rows:    24,
		Cols:    80,
	})
	if err != nil {
		t.Fatalf("Start PTY: %v", err)
	}
	defer func() { _ = sess.Close() }()

	snap := sess.WaitUntilSettled(3*time.Second, 200*time.Millisecond, 100*time.Millisecond, []string{"❯ /mo"})
	if !snap.HasTrueColor {
		t.Fatalf("expected truecolor cells in VT100 grid, metrics=%+v", snap.Metrics)
	}
	topRow := snap.FindRow("╔", false)
	botRow := snap.FindRow("╚", false)
	promptRow := snap.FindRow("❯ /mo", false)
	if topRow < 0 || botRow < 0 || promptRow < 0 || !(topRow < botRow && botRow < promptRow) {
		t.Fatalf("expected FloatBox strictly above prompt: top=%d bot=%d prompt=%d\n%s",
			topRow, botRow, promptRow, snap.Text)
	}

	if err := sess.Resize(30, 100); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	snap = sess.WaitUntilSettled(2*time.Second, 200*time.Millisecond, 100*time.Millisecond, []string{"RESIZED:30 100"})
	if snap.Rows != 30 || snap.Cols != 100 {
		t.Fatalf("snapshot dimensions = %dx%d, want 30x100", snap.Rows, snap.Cols)
	}
	if !strings.Contains(snap.Text, "RESIZED:30 100") {
		t.Fatalf("expected SIGWINCH resize report, got:\n%s", snap.Text)
	}

	if err := sess.Write([]byte("quit\r")); err != nil {
		t.Fatalf("Write quit: %v", err)
	}
	code, ok := sess.WaitExit(2 * time.Second)
	if !ok || code != 0 {
		t.Fatalf("WaitExit = (%d, %v), want (0, true)", code, ok)
	}
}
