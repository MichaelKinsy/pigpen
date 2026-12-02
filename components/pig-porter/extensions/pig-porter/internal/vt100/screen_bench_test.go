package vt100

import (
	"bytes"
	"testing"
)

func buildRealisticTUIStream() []byte {
	var b bytes.Buffer
	// Simulate 60 full-screen frames of a 120x36 truecolor TUI with box drawing,
	// status rules, scrolling transcript lines, and SGR resets (~200 KB).
	for f := 0; f < 60; f++ {
		b.WriteString("\x1b[2J\x1b[H")
		b.WriteString("\x1b[38;2;255;215;0m╔══════════════════════════════════════════════════════════════╗\x1b[0m\r\n")
		for row := 0; row < 30; row++ {
			b.WriteString("\x1b[38;2;180;190;254;48;2;30;30;46m")
			b.WriteString("║ [tool] read_file path=internal/runner/runner.go lines=1-120  ║")
			b.WriteString("\x1b[0m\r\n")
		}
		b.WriteString("\x1b[38;2;166;227;161m╚══════════════════════════════════════════════════════════════╝\x1b[0m\r\n")
		b.WriteString("\x1b[1;38;2;137;180;250m❯ /status\x1b[0m\r\n")
		// Trigger 10 lines of scrolling per frame.
		for s := 0; s < 10; s++ {
			b.WriteString("scrolled transcript output line with plain ascii text and \x1b[38;5;214mcolor\x1b[0m\r\n")
		}
	}
	return b.Bytes()
}
func BenchmarkScreenWriteTUIFrames(b *testing.B) {
	stream := buildRealisticTUIStream()
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for b.Loop() {
		s := New(36, 120)
		_, _ = s.Write(stream)
	}
}

func BenchmarkScreenWriteReuse(b *testing.B) {
	stream := buildRealisticTUIStream()
	s := New(36, 120)
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for b.Loop() {
		_, _ = s.Write(stream)
	}
}
