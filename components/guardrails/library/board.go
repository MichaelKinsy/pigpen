package guardrails

import (
	"fmt"
	"math"
	"sync"
)

// The delegation board: one live widget for every concurrent decision
// (src/shared/delegation/board.ts). PiG widgets are lines pushed to the host
// (Context.SetWidget), not a Pi TUI Component, so the Loader frame is not
// ported; the summary the Loader rendered is.

const DELEGATION_WIDGET_KEY = "guardrails:delegation"

// WidgetUI is the widget surface the board paints on.
type WidgetUI interface {
	SetWidget(key string, lines []string)
}

// DelegationBoard tracks the decisions in flight and paints their summary.
type DelegationBoard struct {
	mu        sync.Mutex
	decisions map[string]*DelegationProgress
	order     []string
	ui        WidgetUI
}

// NewDelegationBoard returns an empty board.
func NewDelegationBoard() *DelegationBoard {
	return &DelegationBoard{decisions: map[string]*DelegationProgress{}}
}

var (
	boardOnce     sync.Once
	sharedBoard   *DelegationBoard
)

// DelegationBoardSingleton is the process-wide board: concurrent decisions from
// any feature share one widget.
func DelegationBoardSingleton() *DelegationBoard {
	boardOnce.Do(func() { sharedBoard = NewDelegationBoard() })
	return sharedBoard
}

func (b *DelegationBoard) Size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.decisions)
}

// Add mounts the widget on the first decision and records the UI.
func (b *DelegationBoard) Add(id string, progress *DelegationProgress, ui WidgetUI) {
	b.mu.Lock()
	if _, exists := b.decisions[id]; !exists {
		b.order = append(b.order, id)
	}
	b.decisions[id] = progress
	b.ui = ui
	first := len(b.decisions) == 1
	b.mu.Unlock()
	if first {
		b.paint(ui)
	}
}

// Remove unmounts the widget after the last decision. An unknown id is a no-op.
func (b *DelegationBoard) Remove(id string) {
	b.mu.Lock()
	if _, exists := b.decisions[id]; !exists {
		b.mu.Unlock()
		return
	}
	delete(b.decisions, id)
	for i, key := range b.order {
		if key == id {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
	ui := b.ui
	last := len(b.decisions) == 0
	b.mu.Unlock()
	if last {
		b.clear(ui)
	}
}

// paint pushes the current summary; a UI that throws is ignored, because a
// widget must never fail a decision. The board paints when a decision mounts
// and clears when the last one finishes, as upstream's single Loader widget
// does.
// ponytail: the pushed lines are a snapshot, so the countdown does not tick
// between those two moments (upstream's Loader re-rendered every frame). Paint
// on each progress update when a live countdown is wanted.
func (b *DelegationBoard) paint(ui WidgetUI) {
	if ui == nil {
		return
	}
	lines := b.Lines(Theme{Fg: func(_, text string) string { return text }}, monotonicNow())
	safeSetWidget(ui, lines)
}

func (b *DelegationBoard) clear(ui WidgetUI) {
	if ui == nil {
		return
	}
	safeSetWidget(ui, nil)
}

func safeSetWidget(ui WidgetUI, lines []string) {
	defer func() { _ = recover() }()
	ui.SetWidget(DELEGATION_WIDGET_KEY, lines)
}

// Summary is the widget's text at now: the one decision's action and progress,
// or a count with the soonest timeout.
func (b *DelegationBoard) Summary(theme Theme, now int64) string {
	return joinNonEmpty(b.summaryParts(theme, now), " ")
}

func (b *DelegationBoard) summaryParts(theme Theme, now int64) []string {
	b.mu.Lock()
	all := make([]*DelegationProgress, 0, len(b.order))
	for _, id := range b.order {
		if progress, ok := b.decisions[id]; ok {
			all = append(all, progress)
		}
	}
	b.mu.Unlock()
	if len(all) == 0 {
		return nil
	}
	left := math.MaxInt64
	for _, progress := range all {
		if remaining := progress.RemainingMs(now); remaining < left {
			left = remaining
		}
	}
	leftText := theme.Fg("dim", fmt.Sprintf("%.1fs left", float64(left)/1000))
	if len(all) == 1 {
		only := all[0]
		action := ActionLabel(only.Request.Action, only.Request.ToolName)
		return []string{
			"deciding " + action,
			theme.Fg("dim", fmt.Sprintf("· %d/%d answered ·", only.Answered(), only.Total())),
			leftText,
		}
	}
	return []string{fmt.Sprintf("%d decisions in progress", len(all)), theme.Fg("dim", "·"), leftText}
}

// Lines is the widget's lines: the summary, one per line.
func (b *DelegationBoard) Lines(theme Theme, now int64) []string {
	summary := b.Summary(theme, now)
	if summary == "" {
		return nil
	}
	return []string{entryTag + " " + summary}
}

func joinNonEmpty(parts []string, sep string) string {
	out := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if out != "" {
			out += sep
		}
		out += part
	}
	return out
}
