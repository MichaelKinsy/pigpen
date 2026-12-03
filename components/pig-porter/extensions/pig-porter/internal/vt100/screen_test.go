package vt100

import "testing"

func TestScreenBasicCursorAndSpatialOrdering(t *testing.T) {
	s := New(12, 40)
	// Simulate Hermes rendering a FloatBox above a ❯ composer line using CUP + SGR truecolor.
	_, _ = s.Write([]byte(
		"\x1b[2J\x1b[H" +
			"\x1b[3;1H\x1b[38;2;255;215;0m╔══════════════════╗\x1b[0m" +
			"\x1b[4;1H║ /model  switch   ║" +
			"\x1b[5;1H╚══════════════════╝" +
			"\x1b[6;1H❯ /mo",
	))

	topRow := s.FindRow("╔")
	botRow := s.FindRow("╚")
	modelRow := s.FindRow("/model")
	promptRow := s.FindRow("❯ /mo")

	if topRow != 2 || modelRow != 3 || botRow != 4 || promptRow != 5 {
		t.Fatalf("unexpected rows: top=%d model=%d bot=%d prompt=%d\nscreen:\n%s",
			topRow, modelRow, botRow, promptRow, s.Text())
	}
	if !(topRow < modelRow && modelRow < botRow && botRow < promptRow) {
		t.Fatalf("expected FloatBox strictly above prompt")
	}
	if !s.HasTrueColorCells() {
		t.Fatalf("expected truecolor cells")
	}
	if m := s.Metrics(); m.TrueColorHits == 0 || m.SGRCount < 2 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	cell := s.CellAt(2, 0)
	if cell.Rune != '╔' || cell.Style.FG.Kind != ColorRGB || cell.Style.FG.R != 255 || cell.Style.FG.G != 215 {
		t.Fatalf("unexpected cell(2,0): %+v", cell)
	}
}

func TestScreenSplitUTF8AndSplitCSI(t *testing.T) {
	s := New(6, 30)
	// Feed a CSI sequence and multi-byte UTF-8 rune split across byte-by-byte writes.
	payload := []byte("\x1b[2;3H\x1b[38;2;10;20;30m☤ ❯ /mo\x1b[0m")
	for i := range payload {
		_, _ = s.Write(payload[i : i+1])
	}
	if got := s.RowText(1); got != "  ☤ ❯ /mo" {
		t.Fatalf("RowText(1) = %q, want %q", got, "  ☤ ❯ /mo")
	}
}

func TestScreenEraseScrollResizeAndAltScreen(t *testing.T) {
	s := New(4, 20)
	_, _ = s.Write([]byte("line1\r\nline2\r\nline3\r\nline4\r\nline5"))
	// After scrolling up 1 line, line1 scrolled off; visible rows are line2..line5.
	if s.RowText(0) != "line2" || s.RowText(3) != "line5" {
		t.Fatalf("scroll failed:\n%s", s.Text())
	}

	// Enter alt screen, write overlay, then leave alt screen and verify main restored.
	_, _ = s.Write([]byte("\x1b[?1049h\x1b[1;1HALT_OVERLAY"))
	if !s.AltScreenActive() || s.RowText(0) != "ALT_OVERLAY" {
		t.Fatalf("alt screen failed: active=%v row0=%q", s.AltScreenActive(), s.RowText(0))
	}
	_, _ = s.Write([]byte("\x1b[?1049l"))
	if s.AltScreenActive() || s.RowText(0) != "line2" {
		t.Fatalf("main screen restore failed: active=%v row0=%q", s.AltScreenActive(), s.RowText(0))
	}

	// Resize shrinks safely without panic and preserves top-left cells.
	s.Resize(2, 4)
	if s.Rows() != 2 || s.Cols() != 4 || s.RowText(0) != "line" {
		t.Fatalf("resize failed: %dx%d row0=%q", s.Rows(), s.Cols(), s.RowText(0))
	}
	if s.Metrics().ResizeCount != 1 {
		t.Fatalf("ResizeCount = %d, want 1", s.Metrics().ResizeCount)
	}
}

func TestScreenColorSGRTracking(t *testing.T) {
	// Non-color SGR attributes (bold, dim, underline, reset, default FG/BG 39/49) must NOT count as color.
	s := New(4, 30)
	_, _ = s.Write([]byte("\x1b[1m\x1b[2m\x1b[4m\x1b[39;49mplain text\x1b[0m"))
	if s.HasColorCells() {
		t.Fatalf("expected HasColorCells()=false for non-color SGR")
	}
	if m := s.Metrics(); m.ColorSGRHits != 0 || m.TrueColorHits != 0 || m.SGRCount == 0 {
		t.Fatalf("expected 0 ColorSGRHits and >0 SGRCount, got %+v", m)
	}

	cases := []struct {
		name string
		seq  string
		rgb  bool
	}{
		{name: "fg-30-37", seq: "\x1b[31mred\x1b[0m"},
		{name: "bg-40-47", seq: "\x1b[44mbluebg\x1b[0m"},
		{name: "bright-fg-90-97", seq: "\x1b[92mgreen\x1b[0m"},
		{name: "bright-bg-100-107", seq: "\x1b[101mbg\x1b[0m"},
		{name: "256-fg-38", seq: "\x1b[38;5;196m256\x1b[0m"},
		{name: "256-bg-48", seq: "\x1b[48;5;21m256bg\x1b[0m"},
		{name: "rgb-fg-38", seq: "\x1b[38;2;12;34;56mrgb\x1b[0m", rgb: true},
		{name: "rgb-bg-48", seq: "\x1b[48;2;12;34;56mrgbbg\x1b[0m", rgb: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := New(4, 30)
			_, _ = sc.Write([]byte(tc.seq))
			m := sc.Metrics()
			if m.ColorSGRHits == 0 {
				t.Fatalf("expected ColorSGRHits > 0 for %q, got %+v", tc.seq, m)
			}
			if !sc.HasColorCells() {
				t.Fatalf("expected HasColorCells()=true for %q", tc.seq)
			}
			if tc.rgb && (m.TrueColorHits == 0 || !sc.HasTrueColorCells()) {
				t.Fatalf("expected truecolor hits for %q, got %+v", tc.seq, m)
			}
		})
	}
}
