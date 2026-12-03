// Package vt100 implements a zero-dependency VT100/ANSI/CSI virtual terminal
// cell grid for deterministic visual/layout testing of interactive TUI Piglets.
//
// Unlike raw regex/substring checks on PTY byte streams, Screen tracks the
// actual 2D cell grid (rows x cols), cursor position, foreground/background
// SGR attributes (including 256-color and 24-bit truecolor), alternate screen
// buffer (?1049h/?1049l), scrolling regions, wrap/overwrite semantics, and live
// Resize(), enabling spatial assertions (e.g. "FloatBox ╔═══╗ renders on a row
// strictly above ❯ /mo", "cursor sits on the composer row", "no line overflows
// after TIOCSWINSZ resize", "truecolor SGR present").
package vt100

import (
	"strings"
	"unicode/utf8"
)

// ColorKind distinguishes default, 16-color ANSI, 256-color indexed, and 24-bit RGB colors.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorANSI
	Color256
	ColorRGB
)

// Color represents a cell foreground or background color.
type Color struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

// Style holds the active SGR attributes for a cell.
type Style struct {
	FG        Color
	BG        Color
	Bold      bool
	Dim       bool
	Italic    bool
	Underline bool
	Reverse   bool
}

// Cell is a single character cell on the virtual terminal grid.
type Cell struct {
	Rune  rune
	Style Style
	// Width is 1 for normal cells, 2 for the leading cell of a wide rune,
	// or 0 for the trailing continuation cell of a wide rune.
	Width uint8
}

// Metrics captures stream-level ANSI statistics observed by the parser.
type Metrics struct {
	BytesFed      int
	SGRCount      int
	TrueColorHits int
	ColorSGRHits  int
	AltScreenUses int
	ResizeCount   int
}

type parseState uint8

const (
	stateGround parseState = iota
	stateESC
	stateCSI
	stateOSC
	stateOSCEsc
	stateDCS
	stateDCSEsc
	stateCharset
)

// Screen is a VT100/xterm-256color virtual terminal emulator.
type Screen struct {
	rows int
	cols int

	grid   [][]Cell
	curRow int
	curCol int
	// pendingWrap implements VT100 deferred wrap (cursor stays at cols-1 until
	// the next printable rune arrives).
	pendingWrap bool

	style Style

	savedRow   int
	savedCol   int
	savedStyle Style

	scrollTop    int
	scrollBottom int

	// Alternate screen buffer (?1049h / ?1047h).
	altActive   bool
	mainGrid    [][]Cell
	mainRow     int
	mainCol     int
	mainStyle   Style
	mainWrap    bool
	mainScrollT int
	mainScrollB int

	// Parser state (retained across Write calls so split escape sequences work).
	// Fixed arrays eliminate all heap allocations during CSI/SGR parsing.
	state     parseState
	csiBuf    [256]byte
	csiLen    int
	csiParams [32]int
	utf8Buf   [4]byte
	utf8Len   int

	metrics Metrics
}

// New creates a new virtual terminal screen of dimensions rows x cols.
func New(rows, cols int) *Screen {
	if rows <= 0 {
		rows = 24
	}
	if cols <= 0 {
		cols = 80
	}
	s := &Screen{
		rows:         rows,
		cols:         cols,
		scrollTop:    0,
		scrollBottom: rows - 1,
	}
	s.grid = makeGrid(rows, cols)
	return s
}

func blankCell(st Style) Cell {
	return Cell{Rune: ' ', Style: st, Width: 1}
}

func clearRow(row []Cell) {
	for i := range row {
		row[i] = Cell{Rune: ' ', Width: 1}
	}
}

func makeRow(cols int) []Cell {
	row := make([]Cell, cols)
	clearRow(row)
	return row
}

func makeGrid(rows, cols int) [][]Cell {
	backing := make([]Cell, rows*cols)
	clearRow(backing)
	g := make([][]Cell, rows)
	for r := 0; r < rows; r++ {
		g[r] = backing[r*cols : (r+1)*cols : (r+1)*cols]
	}
	return g
}

// Rows returns the current terminal height.
func (s *Screen) Rows() int { return s.rows }

// Cols returns the current terminal width.
func (s *Screen) Cols() int { return s.cols }

// Cursor returns the current 0-indexed (row, col) cursor position.
func (s *Screen) Cursor() (int, int) { return s.curRow, s.curCol }

// Metrics returns cumulative ANSI/truecolor/resize statistics.
func (s *Screen) Metrics() Metrics { return s.metrics }

// AltScreenActive reports whether the alternate screen buffer is currently active.
func (s *Screen) AltScreenActive() bool { return s.altActive }

// CellAt returns the cell at 0-indexed (row, col). Out-of-bounds returns a blank cell.
func (s *Screen) CellAt(row, col int) Cell {
	if row < 0 || row >= s.rows || col < 0 || col >= s.cols {
		return Cell{Rune: ' ', Width: 1}
	}
	return s.grid[row][col]
}

// Resize changes the screen dimensions, preserving existing content within the
// overlapping top-left region and clamping the cursor and scroll region.
func (s *Screen) Resize(rows, cols int) {
	if rows <= 0 || cols <= 0 {
		return
	}
	if rows == s.rows && cols == s.cols {
		return
	}
	newGrid := makeGrid(rows, cols)
	copyRows := min(rows, s.rows)
	copyCols := min(cols, s.cols)
	for r := 0; r < copyRows; r++ {
		copy(newGrid[r][:copyCols], s.grid[r][:copyCols])
	}
	s.grid = newGrid
	s.rows = rows
	s.cols = cols
	s.scrollTop = 0
	s.scrollBottom = rows - 1
	if s.curRow >= rows {
		s.curRow = rows - 1
	}
	if s.curCol >= cols {
		s.curCol = cols - 1
	}
	s.pendingWrap = false
	s.metrics.ResizeCount++
}

// RowText returns the rendered text of 0-indexed row r with trailing spaces trimmed.
func (s *Screen) RowText(r int) string {
	if r < 0 || r >= s.rows {
		return ""
	}
	var b strings.Builder
	b.Grow(s.cols)
	for _, c := range s.grid[r] {
		if c.Width == 0 {
			continue
		}
		if c.Rune == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.Rune)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// Lines returns all rows as trimmed strings (length == Rows()).
func (s *Screen) Lines() []string {
	out := make([]string, s.rows)
	for r := 0; r < s.rows; r++ {
		out[r] = s.RowText(r)
	}
	return out
}

// Text renders the entire viewport joined by newlines (trailing blank lines trimmed).
func (s *Screen) Text() string {
	lines := s.Lines()
	end := len(lines)
	for end > 0 && lines[end-1] == "" {
		end--
	}
	return strings.Join(lines[:end], "\n")
}

// FindRow returns the first 0-indexed row whose rendered text contains needle, or -1.
func (s *Screen) FindRow(needle string) int {
	if needle == "" {
		return -1
	}
	for r := 0; r < s.rows; r++ {
		if strings.Contains(s.RowText(r), needle) {
			return r
		}
	}
	return -1
}

// FindLastRow returns the last 0-indexed row whose rendered text contains needle, or -1.
func (s *Screen) FindLastRow(needle string) int {
	if needle == "" {
		return -1
	}
	for r := s.rows - 1; r >= 0; r-- {
		if strings.Contains(s.RowText(r), needle) {
			return r
		}
	}
	return -1
}

// FindRows returns all 0-indexed rows whose rendered text contains needle.
func (s *Screen) FindRows(needle string) []int {
	if needle == "" {
		return nil
	}
	var rows []int
	for r := 0; r < s.rows; r++ {
		if strings.Contains(s.RowText(r), needle) {
			rows = append(rows, r)
		}
	}
	return rows
}

// HasTrueColorCells reports whether any currently visible cell has a 24-bit RGB FG or BG.
func (s *Screen) HasTrueColorCells() bool {
	for r := 0; r < s.rows; r++ {
		for c := 0; c < s.cols; c++ {
			st := s.grid[r][c].Style
			if st.FG.Kind == ColorRGB || st.BG.Kind == ColorRGB {
				return true
			}
		}
	}
	return false
}

// HasColorCells reports whether any currently visible cell has a non-default FG or BG color.
func (s *Screen) HasColorCells() bool {
	for r := range s.rows {
		for c := range s.cols {
			st := s.grid[r][c].Style
			if st.FG.Kind != ColorDefault || st.BG.Kind != ColorDefault {
				return true
			}
		}
	}
	return false
}

// Write feeds raw PTY output bytes into the virtual terminal emulator.
func (s *Screen) Write(p []byte) (int, error) {
	s.metrics.BytesFed += len(p)
	for _, b := range p {
		s.feedByte(b)
	}
	return len(p), nil
}

func (s *Screen) feedByte(b byte) {
	// If we are accumulating a multi-byte UTF-8 sequence in ground state, finish it first.
	if s.state == stateGround && s.utf8Len > 0 {
		if b&0xC0 == 0x80 && s.utf8Len < len(s.utf8Buf) {
			s.utf8Buf[s.utf8Len] = b
			s.utf8Len++
			if utf8.FullRune(s.utf8Buf[:s.utf8Len]) {
				r, _ := utf8.DecodeRune(s.utf8Buf[:s.utf8Len])
				s.utf8Len = 0
				s.putRune(r)
			}
			return
		}
		// Malformed continuation: flush replacement rune and process current byte normally.
		s.utf8Len = 0
		s.putRune(utf8.RuneError)
	}

	switch s.state {
	case stateGround:
		s.handleGround(b)
	case stateESC:
		s.handleESC(b)
	case stateCSI:
		s.handleCSI(b)
	case stateOSC:
		if b == 0x07 { // BEL terminates OSC
			s.state = stateGround
		} else if b == 0x1b {
			s.state = stateOSCEsc
		}
	case stateOSCEsc:
		if b == '\\' { // ST terminates OSC
			s.state = stateGround
		} else if b != 0x1b {
			s.state = stateOSC
		}
	case stateDCS:
		if b == 0x1b {
			s.state = stateDCSEsc
		}
	case stateDCSEsc:
		if b == '\\' {
			s.state = stateGround
		} else if b != 0x1b {
			s.state = stateDCS
		}
	case stateCharset:
		// Consume single charset designator byte (e.g. 'B', '0') and return to ground.
		s.state = stateGround
	}
}

func (s *Screen) handleGround(b byte) {
	switch {
	case b == 0x1b:
		s.state = stateESC
	case b == '\r':
		s.curCol = 0
		s.pendingWrap = false
	case b == '\n', b == '\v', b == '\f':
		s.lineFeed()
	case b == '\b':
		s.pendingWrap = false
		if s.curCol > 0 {
			s.curCol--
		}
	case b == '\t':
		s.pendingWrap = false
		next := ((s.curCol / 8) + 1) * 8
		if next >= s.cols {
			next = s.cols - 1
		}
		s.curCol = next
	case b < 0x20 || b == 0x7f:
		// Ignore NUL, BEL, SI/SO, etc.
	case b < 0x80:
		s.putASCII(b)
	default:
		// Lead byte of UTF-8 sequence.
		if b&0xC0 == 0xC0 {
			s.utf8Buf[0] = b
			s.utf8Len = 1
		} else {
			s.putRune(utf8.RuneError)
		}
	}
}

func (s *Screen) putASCII(b byte) {
	if s.pendingWrap {
		s.curCol = 0
		s.lineFeed()
		s.pendingWrap = false
	}
	s.grid[s.curRow][s.curCol] = Cell{Rune: rune(b), Style: s.style, Width: 1}
	if s.curCol+1 >= s.cols {
		s.curCol = s.cols - 1
		s.pendingWrap = true
	} else {
		s.curCol++
	}
}

func (s *Screen) handleESC(b byte) {
	switch b {
	case '[':
		s.csiLen = 0
		s.state = stateCSI
	case ']':
		s.state = stateOSC
	case 'P', '^', '_': // DCS, PM, APC
		s.state = stateDCS
	case '(', ')', '*', '+':
		s.state = stateCharset
	case '7': // DECSC save cursor
		s.savedRow = s.curRow
		s.savedCol = s.curCol
		s.savedStyle = s.style
		s.state = stateGround
	case '8': // DECRC restore cursor
		s.curRow = clamp(s.savedRow, 0, s.rows-1)
		s.curCol = clamp(s.savedCol, 0, s.cols-1)
		s.style = s.savedStyle
		s.pendingWrap = false
		s.state = stateGround
	case 'D': // IND index (down one line)
		s.lineFeed()
		s.state = stateGround
	case 'E': // NEL next line
		s.curCol = 0
		s.lineFeed()
		s.state = stateGround
	case 'M': // RI reverse index
		s.reverseIndex()
		s.state = stateGround
	case 'c': // RIS full reset
		s.reset()
		s.state = stateGround
	default:
		s.state = stateGround
	}
}

func (s *Screen) handleCSI(b byte) {
	// C0 controls embedded inside CSI (rare, but standard VT100 allows them).
	if b < 0x20 {
		switch b {
		case 0x1b:
			s.state = stateESC
		case '\r':
			s.curCol = 0
			s.pendingWrap = false
		case '\n':
			s.lineFeed()
		case '\b':
			if s.curCol > 0 {
				s.curCol--
			}
		}
		return
	}
	if b >= 0x40 && b <= 0x7e {
		raw := s.csiBuf[:s.csiLen]
		s.csiLen = 0
		s.state = stateGround
		s.execCSI(raw, b)
		return
	}
	// Parameter or intermediate byte (0x20..0x3f).
	if s.csiLen < len(s.csiBuf) {
		s.csiBuf[s.csiLen] = b
		s.csiLen++
	}
}

func (s *Screen) execCSI(rawParams []byte, final byte) {
	privatePrefix := byte(0)
	paramsBytes := rawParams
	if len(paramsBytes) > 0 && (paramsBytes[0] == '?' || paramsBytes[0] == '>' || paramsBytes[0] == '<' || paramsBytes[0] == '=') {
		privatePrefix = paramsBytes[0]
		paramsBytes = paramsBytes[1:]
	}
	// Strip intermediate bytes (0x20..0x2f) at end of params.
	for len(paramsBytes) > 0 && paramsBytes[len(paramsBytes)-1] >= 0x20 && paramsBytes[len(paramsBytes)-1] <= 0x2f {
		paramsBytes = paramsBytes[:len(paramsBytes)-1]
	}

	params := parseCSIParamsInto(paramsBytes, s.csiParams[:0])
	p1 := func(def int) int {
		if len(params) == 0 || params[0] <= 0 {
			return def
		}
		return params[0]
	}
	pAt := func(idx, def int) int {
		if idx >= len(params) || params[idx] <= 0 {
			return def
		}
		return params[idx]
	}
	if privatePrefix == '?' {
		switch final {
		case 'h': // DECSET
			for _, p := range params {
				if p == 1049 || p == 1047 || p == 47 {
					s.enterAltScreen(p == 1049)
				}
			}
		case 'l': // DECRST
			for _, p := range params {
				if p == 1049 || p == 1047 || p == 47 {
					s.leaveAltScreen(p == 1049)
				}
			}
		}
		return
	}
	if privatePrefix != 0 {
		// Ignore kitty keyboard protocol (>u / <u), secondary DA, etc.
		return
	}

	switch final {
	case 'A': // CUU cursor up
		s.pendingWrap = false
		s.curRow = clamp(s.curRow-p1(1), 0, s.rows-1)
	case 'B', 'e': // CUD cursor down
		s.pendingWrap = false
		s.curRow = clamp(s.curRow+p1(1), 0, s.rows-1)
	case 'C', 'a': // CUF cursor forward
		s.pendingWrap = false
		s.curCol = clamp(s.curCol+p1(1), 0, s.cols-1)
	case 'D': // CUB cursor backward
		s.pendingWrap = false
		s.curCol = clamp(s.curCol-p1(1), 0, s.cols-1)
	case 'E': // CNL next line
		s.pendingWrap = false
		s.curRow = clamp(s.curRow+p1(1), 0, s.rows-1)
		s.curCol = 0
	case 'F': // CPL previous line
		s.pendingWrap = false
		s.curRow = clamp(s.curRow-p1(1), 0, s.rows-1)
		s.curCol = 0
	case 'G', '`': // CHA cursor horizontal absolute (1-based)
		s.pendingWrap = false
		s.curCol = clamp(p1(1)-1, 0, s.cols-1)
	case 'd': // VPA vertical position absolute (1-based)
		s.pendingWrap = false
		s.curRow = clamp(p1(1)-1, 0, s.rows-1)
	case 'H', 'f': // CUP / HVP cursor position (1-based row;col)
		s.pendingWrap = false
		r := pAt(0, 1) - 1
		c := pAt(1, 1) - 1
		s.curRow = clamp(r, 0, s.rows-1)
		s.curCol = clamp(c, 0, s.cols-1)
	case 'J': // ED erase in display
		mode := 0
		if len(params) > 0 && params[0] >= 0 {
			mode = params[0]
		}
		s.eraseDisplay(mode)
	case 'K': // EL erase in line
		mode := 0
		if len(params) > 0 && params[0] >= 0 {
			mode = params[0]
		}
		s.eraseLine(mode)
	case 'X': // ECH erase characters
		n := p1(1)
		blank := blankCell(s.style)
		for i := 0; i < n && s.curCol+i < s.cols; i++ {
			s.grid[s.curRow][s.curCol+i] = blank
		}
	case 'L': // IL insert lines
		s.insertLines(p1(1))
	case 'M': // DL delete lines
		s.deleteLines(p1(1))
	case 'P': // DCH delete characters
		s.deleteChars(p1(1))
	case '@': // ICH insert blank characters
		s.insertChars(p1(1))
	case 'S': // SU scroll up
		s.scrollUp(p1(1))
	case 'T': // SD scroll down
		s.scrollDown(p1(1))
	case 'r': // DECSTBM set scrolling region
		top := pAt(0, 1) - 1
		bot := pAt(1, s.rows) - 1
		top = clamp(top, 0, s.rows-1)
		bot = clamp(bot, 0, s.rows-1)
		if top < bot {
			s.scrollTop = top
			s.scrollBottom = bot
		} else {
			s.scrollTop = 0
			s.scrollBottom = s.rows - 1
		}
		s.curRow = 0
		s.curCol = 0
		s.pendingWrap = false
	case 's': // SCP save cursor
		s.savedRow = s.curRow
		s.savedCol = s.curCol
	case 'u': // RCP restore cursor
		s.curRow = clamp(s.savedRow, 0, s.rows-1)
		s.curCol = clamp(s.savedCol, 0, s.cols-1)
		s.pendingWrap = false
	case 'm': // SGR
		s.metrics.SGRCount++
		s.applySGR(params)
	}
}

func (s *Screen) applySGR(params []int) {
	if len(params) == 0 {
		s.style = Style{}
		return
	}
	for i := 0; i < len(params); i++ {
		p := params[i]
		if p < 0 {
			p = 0
		}
		switch {
		case p == 0:
			s.style = Style{}
		case p == 1:
			s.style.Bold = true
		case p == 2:
			s.style.Dim = true
		case p == 3:
			s.style.Italic = true
		case p == 4:
			s.style.Underline = true
		case p == 7:
			s.style.Reverse = true
		case p == 22:
			s.style.Bold = false
			s.style.Dim = false
		case p == 23:
			s.style.Italic = false
		case p == 24:
			s.style.Underline = false
		case p == 27:
			s.style.Reverse = false
		case p >= 30 && p <= 37:
			s.style.FG = Color{Kind: ColorANSI, Index: uint8(p - 30)}
			s.metrics.ColorSGRHits++
		case p == 39:
			s.style.FG = Color{}
		case p >= 40 && p <= 47:
			s.style.BG = Color{Kind: ColorANSI, Index: uint8(p - 40)}
			s.metrics.ColorSGRHits++
		case p == 49:
			s.style.BG = Color{}
		case p >= 90 && p <= 97:
			s.style.FG = Color{Kind: ColorANSI, Index: uint8(p - 90 + 8)}
			s.metrics.ColorSGRHits++
		case p >= 100 && p <= 107:
			s.style.BG = Color{Kind: ColorANSI, Index: uint8(p - 100 + 8)}
			s.metrics.ColorSGRHits++
		case p == 38 || p == 48:
			s.metrics.ColorSGRHits++
			isFG := p == 38
			if i+1 < len(params) {
				mode := params[i+1]
				if mode == 5 && i+2 < len(params) {
					c := Color{Kind: Color256, Index: clampByte(params[i+2])}
					if isFG {
						s.style.FG = c
					} else {
						s.style.BG = c
					}
					i += 2
				} else if mode == 2 && i+4 < len(params) {
					c := Color{
						Kind: ColorRGB,
						R:    clampByte(params[i+2]),
						G:    clampByte(params[i+3]),
						B:    clampByte(params[i+4]),
					}
					if isFG {
						s.style.FG = c
					} else {
						s.style.BG = c
					}
					s.metrics.TrueColorHits++
					i += 4
				}
			}
		}
	}
}

func (s *Screen) putRune(r rune) {
	w := runeWidth(r)
	if w == 0 {
		// Combining mark / zero-width joiner: ignore without advancing cursor.
		return
	}
	if s.pendingWrap {
		s.curCol = 0
		s.lineFeed()
		s.pendingWrap = false
	}
	if w == 2 && s.curCol == s.cols-1 {
		// Wide rune does not fit in the final column: clear final cell and wrap.
		s.grid[s.curRow][s.curCol] = blankCell(s.style)
		s.curCol = 0
		s.lineFeed()
	}

	s.grid[s.curRow][s.curCol] = Cell{Rune: r, Style: s.style, Width: uint8(w)}
	if w == 2 && s.curCol+1 < s.cols {
		s.grid[s.curRow][s.curCol+1] = Cell{Rune: 0, Style: s.style, Width: 0}
	}

	if s.curCol+w >= s.cols {
		s.curCol = s.cols - 1
		s.pendingWrap = true
	} else {
		s.curCol += w
	}
}

func (s *Screen) lineFeed() {
	s.pendingWrap = false
	if s.curRow == s.scrollBottom {
		s.scrollUp(1)
	} else if s.curRow < s.rows-1 {
		s.curRow++
	}
}

func (s *Screen) reverseIndex() {
	s.pendingWrap = false
	if s.curRow == s.scrollTop {
		s.scrollDown(1)
	} else if s.curRow > 0 {
		s.curRow--
	}
}

func (s *Screen) scrollUp(n int) {
	if n <= 0 {
		return
	}
	height := s.scrollBottom - s.scrollTop + 1
	if n >= height {
		for r := s.scrollTop; r <= s.scrollBottom; r++ {
			clearRow(s.grid[r])
		}
		return
	}
	// Rotate scrolled-off row slices to the bottom and clear in place (0 allocations).
	if n == 1 {
		recycled := s.grid[s.scrollTop]
		copy(s.grid[s.scrollTop:s.scrollBottom], s.grid[s.scrollTop+1:s.scrollBottom+1])
		clearRow(recycled)
		s.grid[s.scrollBottom] = recycled
		return
	}
	for step := 0; step < n; step++ {
		recycled := s.grid[s.scrollTop]
		copy(s.grid[s.scrollTop:s.scrollBottom], s.grid[s.scrollTop+1:s.scrollBottom+1])
		clearRow(recycled)
		s.grid[s.scrollBottom] = recycled
	}
}

func (s *Screen) scrollDown(n int) {
	if n <= 0 {
		return
	}
	height := s.scrollBottom - s.scrollTop + 1
	if n >= height {
		for r := s.scrollTop; r <= s.scrollBottom; r++ {
			clearRow(s.grid[r])
		}
		return
	}
	for step := 0; step < n; step++ {
		recycled := s.grid[s.scrollBottom]
		copy(s.grid[s.scrollTop+1:s.scrollBottom+1], s.grid[s.scrollTop:s.scrollBottom])
		clearRow(recycled)
		s.grid[s.scrollTop] = recycled
	}
}
func (s *Screen) eraseDisplay(mode int) {
	blank := blankCell(s.style)
	switch mode {
	case 0: // cursor to end of screen
		s.eraseLine(0)
		for r := s.curRow + 1; r < s.rows; r++ {
			for c := 0; c < s.cols; c++ {
				s.grid[r][c] = blank
			}
		}
	case 1: // start of screen to cursor
		for r := 0; r < s.curRow; r++ {
			for c := 0; c < s.cols; c++ {
				s.grid[r][c] = blank
			}
		}
		s.eraseLine(1)
	case 2, 3: // entire screen
		for r := 0; r < s.rows; r++ {
			for c := 0; c < s.cols; c++ {
				s.grid[r][c] = blank
			}
		}
	}
}

func (s *Screen) eraseLine(mode int) {
	blank := blankCell(s.style)
	switch mode {
	case 0: // cursor to end of line
		for c := s.curCol; c < s.cols; c++ {
			s.grid[s.curRow][c] = blank
		}
	case 1: // start of line to cursor
		for c := 0; c <= s.curCol && c < s.cols; c++ {
			s.grid[s.curRow][c] = blank
		}
	case 2: // entire line
		for c := 0; c < s.cols; c++ {
			s.grid[s.curRow][c] = blank
		}
	}
}

func (s *Screen) insertLines(n int) {
	if s.curRow < s.scrollTop || s.curRow > s.scrollBottom {
		return
	}
	savedTop := s.scrollTop
	s.scrollTop = s.curRow
	s.scrollDown(n)
	s.scrollTop = savedTop
}

func (s *Screen) deleteLines(n int) {
	if s.curRow < s.scrollTop || s.curRow > s.scrollBottom {
		return
	}
	savedTop := s.scrollTop
	s.scrollTop = s.curRow
	s.scrollUp(n)
	s.scrollTop = savedTop
}

func (s *Screen) deleteChars(n int) {
	row := s.grid[s.curRow]
	if n > s.cols-s.curCol {
		n = s.cols - s.curCol
	}
	copy(row[s.curCol:], row[s.curCol+n:])
	blank := blankCell(s.style)
	for c := s.cols - n; c < s.cols; c++ {
		row[c] = blank
	}
}

func (s *Screen) insertChars(n int) {
	row := s.grid[s.curRow]
	if n > s.cols-s.curCol {
		n = s.cols - s.curCol
	}
	copy(row[s.curCol+n:], row[s.curCol:s.cols-n])
	blank := blankCell(s.style)
	for c := s.curCol; c < s.curCol+n; c++ {
		row[c] = blank
	}
}

func (s *Screen) enterAltScreen(saveCursor bool) {
	s.metrics.AltScreenUses++
	if s.altActive {
		return
	}
	if saveCursor {
		s.savedRow = s.curRow
		s.savedCol = s.curCol
		s.savedStyle = s.style
	}
	s.mainGrid = s.grid
	s.mainRow = s.curRow
	s.mainCol = s.curCol
	s.mainStyle = s.style
	s.mainWrap = s.pendingWrap
	s.mainScrollT = s.scrollTop
	s.mainScrollB = s.scrollBottom

	s.altActive = true
	s.grid = makeGrid(s.rows, s.cols)
	s.curRow = 0
	s.curCol = 0
	s.pendingWrap = false
	s.scrollTop = 0
	s.scrollBottom = s.rows - 1
}

func (s *Screen) leaveAltScreen(restoreCursor bool) {
	if !s.altActive {
		return
	}
	s.altActive = false
	if s.mainGrid != nil {
		// Re-fit main grid if Resize occurred while in alt screen.
		if len(s.mainGrid) == s.rows && (s.rows == 0 || len(s.mainGrid[0]) == s.cols) {
			s.grid = s.mainGrid
		} else {
			resized := makeGrid(s.rows, s.cols)
			copyR := min(s.rows, len(s.mainGrid))
			for r := 0; r < copyR; r++ {
				copyC := min(s.cols, len(s.mainGrid[r]))
				copy(resized[r][:copyC], s.mainGrid[r][:copyC])
			}
			s.grid = resized
		}
		s.mainGrid = nil
	}
	if restoreCursor {
		s.curRow = clamp(s.savedRow, 0, s.rows-1)
		s.curCol = clamp(s.savedCol, 0, s.cols-1)
		s.style = s.savedStyle
	} else {
		s.curRow = clamp(s.mainRow, 0, s.rows-1)
		s.curCol = clamp(s.mainCol, 0, s.cols-1)
		s.style = s.mainStyle
	}
	s.pendingWrap = s.mainWrap
	s.scrollTop = clamp(s.mainScrollT, 0, s.rows-1)
	s.scrollBottom = clamp(s.mainScrollB, s.scrollTop, s.rows-1)
}

func (s *Screen) reset() {
	s.altActive = false
	s.mainGrid = nil
	s.grid = makeGrid(s.rows, s.cols)
	s.curRow = 0
	s.curCol = 0
	s.pendingWrap = false
	s.style = Style{}
	s.scrollTop = 0
	s.scrollBottom = s.rows - 1
}

// parseCSIParamsInto parses `;`/`:`-delimited non-negative integers directly into dst
// with zero heap allocations.
func parseCSIParamsInto(raw []byte, dst []int) []int {
	if len(raw) == 0 {
		return dst
	}
	val := 0
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b == ';' || b == ':' {
			if len(dst) < cap(dst) {
				dst = append(dst, val)
			}
			val = 0
			continue
		}
		if b >= '0' && b <= '9' {
			if val < 1000000 {
				val = val*10 + int(b-'0')
			}
		}
	}
	if len(dst) < cap(dst) {
		dst = append(dst, val)
	}
	return dst
}
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampByte(v int) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}

// runeWidth returns the terminal cell width (0, 1, or 2) for rune r.
func runeWidth(r rune) int {
	if r == 0 || r < 0x20 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	// Common zero-width combining marks and variation selectors.
	if (r >= 0x0300 && r <= 0x036f) ||
		(r >= 0xfe00 && r <= 0xfe0f) ||
		r == 0x200d || r == 0x200b || r == 0x200c || r == 0xfeff {
		return 0
	}
	// East Asian Wide / Fullwidth + common emoji blocks.
	if (r >= 0x1100 && r <= 0x115f) ||
		(r >= 0x2e80 && r <= 0xa4cf) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) {
		return 2
	}
	return 1
}
