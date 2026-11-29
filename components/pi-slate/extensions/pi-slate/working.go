package pislate

import (
	"fmt"
	"math"
	"strings"
)

const (
	WavePeriod   = 8
	HelixPeriod  = 8
	CylonPeriod  = 16
	CylonColumns = 12
	SnakeColumns = 24
	SnakeHold    = 2
	SnakePeriod  = 1056
	WaveStepMs   = 120
)

var (
	waveBlocks = []rune("▁▂▃▄▅▆▇█")
	snakeScale = []string{"-", "~", "*", "'", "*", "~", "-", ".", ",", "_", ","}
)

// WaveFrame returns a 7-column sine-wave animation frame matching working-wave.ts.
func WaveFrame(tick int) string {
	if tick < 0 {
		tick = 0
	}
	step := tick % WavePeriod
	var b strings.Builder
	for x := 0; x < 7; x++ {
		idx := int(math.Round(3.5 + 3.5*math.Sin(float64(x-step)*math.Pi/4.0)))
		if idx < 0 {
			idx = 0
		} else if idx >= len(waveBlocks) {
			idx = len(waveBlocks) - 1
		}
		b.WriteRune(waveBlocks[idx])
	}
	return b.String()
}

// HelixFrame returns a 7-column B-DNA double-helix animation frame matching working-helix.ts.
func HelixFrame(tick int) string {
	if tick < 0 {
		tick = 0
	}
	const (
		columns = 7
		pitch   = 6.0
		k       = (2 * math.Pi) / pitch
		groove  = 0.64 * math.Pi
		cross   = 0.75
		crest   = 0.45
	)
	a := float64(tick%HelixPeriod) * ((2 * math.Pi) / float64(HelixPeriod))
	var b strings.Builder
	for col := 0; col < columns; col++ {
		lead := k*(float64(col)+0.5) - a
		trail := lead - groove
		leadHeight := math.Cos(lead)
		leadDepth := -math.Sin(lead)
		trailHeight := math.Cos(trail)
		trailDepth := -math.Sin(trail)
		if math.Abs(leadHeight-trailHeight) < cross {
			b.WriteRune('╳')
			continue
		}
		h := trailHeight
		if leadDepth >= trailDepth {
			h = leadHeight
		}
		if h > crest {
			b.WriteRune('▔')
		} else if h < -crest {
			b.WriteRune('▁')
		} else {
			b.WriteByte('\\')
		}
	}
	return b.String()
}

// CylonFrame returns a bracketed sweeping Cylon scanner frame matching working-cylon.ts.
func CylonFrame(tick, columns int) string {
	if tick < 0 {
		tick = 0
	}
	if columns <= 0 {
		columns = CylonColumns
	}
	width := max(4, min(CylonColumns, columns))
	inner := width - 2
	period := 2 * (inner - 2)
	if period <= 0 {
		return "[==]"
	}
	step := tick % period
	at := step
	if step > inner-2 {
		at = period - step
	}
	return "[" + strings.Repeat(" ", at) + "==" + strings.Repeat(" ", inner-2-at) + "]"
}

// SnakeFrame returns a gliding diamondback snake frame matching working-snake.ts.
func SnakeFrame(tick, columns int) string {
	if tick < 0 {
		tick = 0
	}
	if columns <= 0 {
		columns = SnakeColumns
	}
	width := max(3, min(SnakeColumns, columns))
	step := (tick % SnakePeriod) / SnakeHold
	headCol := (step / 2) % width
	shift := step % len(snakeScale)
	bodyLen := max(2, width-5)
	var b strings.Builder
	b.Grow(width)
	for col := 0; col < width; col++ {
		d := (((headCol - col) % width) + width) % width
		switch {
		case d > bodyLen:
			b.WriteByte(' ')
		case d == 0:
			b.WriteByte('>')
		case d == 1:
			b.WriteByte('@')
		default:
			b.WriteString(snakeScale[(d-2+shift)%len(snakeScale)])
		}
	}
	return b.String()
}

// ProgressFrame dispatches to the active working animation style.
func ProgressFrame(style string, tick, width int) string {
	switch style {
	case "dna-helix":
		return HelixFrame(tick)
	case "snake":
		return SnakeFrame(tick, width)
	case "cylon-scanner":
		return CylonFrame(tick, width)
	default:
		return WaveFrame(tick)
	}
}

var WorkingWords = []string{
	"Crafting",
	"Mining",
	"Farming",
	"Building",
	"Pondering",
	"Yeeting",
	"Manifesting",
	"Transmuting",
}

func FormatLiveThinking(word string, elapsedMs int64, rate *float64) string {
	parts := []string{word}
	if elapsedMs >= 1000 {
		parts = append(parts, fmt.Sprintf("%ds", elapsedMs/1000))
	}
	if rate != nil && !math.IsNaN(*rate) && !math.IsInf(*rate, 0) && *rate >= 0 {
		parts = append(parts, fmt.Sprintf("↑↓%d", int(math.Round(*rate))))
	}
	return strings.Join(parts, " · ")
}
