package frontend

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// TextDialogKind identifies which native Tern dock sheet to present in place
// of the composer.
type TextDialogKind string

const (
	TextDialogEditor TextDialogKind = "editor"
	TextDialogInput  TextDialogKind = "input"
)

// TextDialogRequest describes a native Tern `omp.overlay.hook-editor` or
// `omp.overlay.hook-input` dock sheet opened in the composer slot.
type TextDialogRequest struct {
	Kind        TextDialogKind
	Title       string
	Placeholder string
	Prefill     string
	PromptStyle bool
	TimeoutMs   int
}

const (
	ompTextDialogKey            = "hook-dialog"
	ompTextDialogEditorInputTID = "dock.editor.hook-dialog.field.input"
	ompTextDialogInputFieldTID  = "dock.editor.hook-dialog.field.form.input"
)

type ompTextDialogUndoEntry struct {
	text   string
	cursor int
}

type ompTextDialogResult struct {
	value   string
	ok      bool
	handled bool
}

// ompTextDialogState owns one active native Tern hook-editor / hook-input dock
// sheet in the composer slot. All fields are guarded by session.mu.
type ompTextDialogState struct {
	req        TextDialogRequest
	text       string
	cursor     int // UTF-16 offset into text
	undo       []ompTextDialogUndoEntry
	done       chan ompTextDialogResult
	settled    bool
	keyDecoder tern.KeyDecoder
	deadline   time.Time
	timer      *time.Timer
	tickTimer  *time.Timer
	remSec     int
}

// runTextDialog presents req as a native Tern dock sheet (`omp.overlay.hook-editor`
// or `omp.overlay.hook-input`) in the composer slot and blocks until the user
// submits, cancels, times out, or the session closes/falls back.
//
// Safe to call from any extension goroutine (slash command handler or tool
// execution). Returns handled=false when the session is not in ompRoles mode,
// is not live, is closed/fallen back, or another native dialog/overlay already
// owns the surface.
func (s *session) runTextDialog(req TextDialogRequest) (value string, ok bool, handled bool) {
	s.mu.Lock()
	if !s.ompRoles || s.closed || s.fellBack || !s.live || s.sf == nil || s.textDialog != nil || s.hasBlockingLayerLocked() {
		s.mu.Unlock()
		return "", false, false
	}
	if s.agentHubUI != nil && s.agentHubUI.open {
		s.closeAgentHubLocked(false)
	}
	if s.predictionListOpen {
		s.predictionListOpen = false
	}
	if s.autocomplete != nil {
		s.autocomplete = nil
	}

	initial := req.Prefill
	if req.Kind == TextDialogInput {
		initial = toSingleLineDialogText(initial)
	}
	st := &ompTextDialogState{
		req:    req,
		text:   initial,
		cursor: utf16Len(initial),
		done:   make(chan ompTextDialogResult, 1),
	}
	if req.TimeoutMs > 0 {
		s.armTextDialogTimeoutLocked(st)
	}
	s.textDialog = st
	// Drop any stale raw ops targeting the composer while the sheet takes its slot.
	if s.hasEditor {
		for _, e := range s.dock {
			if e.id == "editor" {
				s.dropPending(e.tid)
				break
			}
		}
	}
	s.dirty = true
	s.queue(tern.OpFocus(st.focusTID()))
	_ = s.flushLocked()
	s.emitBlockedProgramStatusLocked("question", st.req.Title)
	s.mu.Unlock()

	res := <-st.done
	return res.value, res.ok, res.handled
}

func (st *ompTextDialogState) focusTID() string {
	if st.req.Kind == TextDialogInput {
		return ompTextDialogInputFieldTID
	}
	return ompTextDialogEditorInputTID
}

func (s *session) armTextDialogTimeoutLocked(st *ompTextDialogState) {
	if st.req.TimeoutMs <= 0 {
		return
	}
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.tickTimer != nil {
		st.tickTimer.Stop()
		st.tickTimer = nil
	}
	dur := time.Duration(st.req.TimeoutMs) * time.Millisecond
	st.deadline = s.now().Add(dur)
	st.remSec = max(1, int(math.Ceil(dur.Seconds())))
	st.timer = time.AfterFunc(dur, func() {
		s.mu.Lock()
		if s.textDialog == st {
			s.settleTextDialogLocked(st, "", false, true)
		}
		s.mu.Unlock()
	})
	st.tickTimer = time.AfterFunc(time.Second, func() {
		s.tickTextDialogCountdown(st)
	})
}

func (s *session) resetTextDialogTimeoutLocked(st *ompTextDialogState) {
	if st == nil || st.settled || st.req.TimeoutMs <= 0 {
		return
	}
	s.armTextDialogTimeoutLocked(st)
}

func (s *session) tickTextDialogCountdown(st *ompTextDialogState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.textDialog != st || st.settled || s.closed || s.fellBack {
		return
	}
	rem := st.deadline.Sub(s.now())
	if rem <= 0 {
		s.settleTextDialogLocked(st, "", false, true)
		return
	}
	nextSec := max(1, int(math.Ceil(rem.Seconds())))
	if nextSec != st.remSec {
		st.remSec = nextSec
		s.dirty = true
		_ = s.flushLocked()
	}
	st.tickTimer = time.AfterFunc(time.Second, func() {
		s.tickTextDialogCountdown(st)
	})
}

// settleTextDialogLocked closes st, restores the composer slot and focus, and
// unblocks runTextDialog. Caller holds s.mu.
func (s *session) settleTextDialogLocked(st *ompTextDialogState, value string, ok, handled bool) {
	if st == nil || st.settled {
		return
	}
	st.settled = true
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.tickTimer != nil {
		st.tickTimer.Stop()
		st.tickTimer = nil
	}
	if s.textDialog == st {
		s.textDialog = nil
		s.dropPending("dock.editor." + ompTextDialogKey)
		// Force the composer entry to render fresh when it returns to slot("editor").
		for _, e := range s.dock {
			if _, isEditor := e.node.(fe.Editor); isEditor {
				e.unsent = true
				s.rebuild(e, e.node, false)
				break
			}
		}
		s.dirty = true
		if !s.closed && !s.fellBack {
			if s.hasEditor && !s.hasBlockingLayerLocked() && (s.agentHubUI == nil || !s.agentHubUI.open) {
				s.queue(tern.OpFocus(s.editorInputID(nil)))
			} else {
				s.queue(tern.OpFocus(""))
			}
			_ = s.flushLocked()
			s.restoreProgramStatusLocked()
		}
	}
	st.done <- ompTextDialogResult{value: value, ok: ok, handled: handled}
}

// cancelActiveTextDialogLocked cancels any open native text dialog (called on
// Close, Fallback, or when a host layer sheet displaces the dock). Caller holds s.mu.
func (s *session) cancelActiveTextDialogLocked(handled bool) {
	if s.textDialog != nil {
		s.settleTextDialogLocked(s.textDialog, "", false, handled)
	}
}

// ompTextDialogNodeLocked builds omp's exact native Tern dock sheet for the
// active text dialog (`omp.overlay.hook-editor` or `omp.overlay.hook-input`).
// Caller holds s.mu.
func (s *session) ompTextDialogNodeLocked() (tern.Node, bool) {
	st := s.textDialog
	if st == nil || st.settled {
		return tern.Node{}, false
	}
	if st.req.Kind == TextDialogInput {
		return s.ompHookInputNodeLocked(st), true
	}
	return s.ompHookEditorNodeLocked(st), true
}

// ompHookEditorNodeLocked mirrors upstream `HookEditorComponent.describe()`
// (packages/tui/src/overlays/hook-editor.ts:188-266):
//
//	col[omp.overlay.hook-editor] (key="hook-dialog"):
//	  - col[omp.hook-editor.head] (key="head", gap="xs"):
//	      - text[omp.hook-editor.title] (key="title", wrap="word")
//	      - text[omp.hook-editor.detail] (key="detail", wrap="word") [when multiline title]
//	  - col[omp.hook-editor.line|field] (key="field"):
//	      - editor (key="input", placeholder="Type your answer"|"Type here", sendable=false, maxLines)
//	  - row[omp.actions] (key="actions", gap="sm", align="center"):
//	      - spacer (grow=1)
//	      - row[omp.btn] (key="cancel", actions.click="cancel")
//	      - row[omp.btn] (key="submit", tone="accent", actions.click="submit")
func (s *session) ompHookEditorNodeLocked(st *ompTextDialogState) tern.Node {
	titleLine, detailText := splitDialogTitle(st.req.Title)
	headChildren := []tern.Element{
		ui.Text{
			Common: ui.Common{Key: "title", Role: "omp.hook-editor.title"},
			Spans:  []ui.Span{{T: titleLine}},
			Wrap:   ui.WrapWord,
		},
	}
	if detailText != "" {
		headChildren = append(headChildren, ui.Text{
			Common: ui.Common{Key: "detail", Role: "omp.hook-editor.detail"},
			Spans:  []ui.Span{{T: detailText}},
			Wrap:   ui.WrapWord,
		})
	}
	head := ui.Col{
		Common:   ui.Common{Key: "head", Role: "omp.hook-editor.head"},
		Gap:      ui.GapXS,
		Children: headChildren,
	}

	placeholder := strings.TrimSpace(st.req.Placeholder)
	if placeholder == "" {
		if st.req.PromptStyle {
			placeholder = "Type your answer"
		} else {
			placeholder = "Type here"
		}
	}
	fieldRole := "omp.hook-editor.field"
	if st.req.PromptStyle {
		fieldRole = "omp.hook-editor.line"
	}
	cursor := st.cursor
	maxLines := 12
	if s.rows > 15 {
		maxLines = max(3, s.rows-12)
	}
	editorNode := ui.Editor{
		Common: ui.Common{Key: "input"},
		Field: ui.Field{
			Text:        st.text,
			Cursor:      &cursor,
			Placeholder: ui.Spans(ui.Span{T: placeholder}),
			Sendable:    false,
		},
		MaxLines: maxLines,
	}.Node()
	editorNode.Handlers = s.ompTextDialogFieldHandlers(st)

	field := ui.Col{
		Common:   ui.Common{Key: "field", Role: fieldRole},
		Children: []tern.Element{editorNode},
	}

	submitKey := "ctrl+q"
	newlineKey := "enter"
	if st.req.PromptStyle {
		submitKey = "enter"
		newlineKey = "shift+enter"
	}
	cancelKey := "escape"
	actions := ui.Row{
		Common: ui.Common{Key: "actions", Role: "omp.actions"},
		Gap:    ui.GapSM,
		Align:  ui.AlignCenter,
		Children: []tern.Element{
			ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}},
			s.ompActionButton("Cancel", "cancel", cancelKey, "", fmt.Sprintf("Cancel  %s", formatDialogTooltipKey(cancelKey)), func() {
				s.mu.Lock()
				s.settleTextDialogLocked(st, "", false, true)
				s.mu.Unlock()
			}),
			s.ompActionButton("Submit", "submit", submitKey, ui.ToneAccent,
				fmt.Sprintf("Submit  %s · New line  %s", formatDialogTooltipKey(submitKey), formatDialogTooltipKey(newlineKey)),
				func() {
					s.mu.Lock()
					s.settleTextDialogLocked(st, st.text, true, true)
					s.mu.Unlock()
				}),
		},
	}

	root := ui.Col{
		Common:   ui.Common{Key: ompTextDialogKey, Role: "omp.overlay.hook-editor"},
		Children: []tern.Element{head, field, actions},
	}
	return buildNode(root)
}

// ompHookInputNodeLocked mirrors upstream `HookInputComponent.describe()`
// (packages/tui/src/overlays/hook-input.ts:140-191):
//
//	col[omp.overlay.hook-input] (key="hook-dialog"):
//	  - col[omp.hook-input.head] (key="head", gap="xs"):
//	      - row (key="line", gap="md", align="baseline"):
//	          - text[omp.hook-input.title] (key="title", wrap="word", grow=1)
//	          - row[omp.hook-input.timer] (key="timer") [when timeout active]
//	      - text[omp.hook-input.detail] (key="detail", wrap="word") [when multiline title]
//	  - col[omp.hook-input.field] (key="field"):
//	      - col (key="form"):
//	          - input (key="input", placeholder, sendable=false)
//	  - row[omp.actions] (key="actions", gap="sm", align="center"):
//	      - spacer (grow=1)
//	      - row[omp.btn] (key="cancel")
//	      - row[omp.btn] (key="submit", tone="accent")
func (s *session) ompHookInputNodeLocked(st *ompTextDialogState) tern.Node {
	titleLine, detailText := splitDialogTitle(st.req.Title)
	titleRowChildren := []tern.Element{
		ui.Text{
			Common: ui.Common{Key: "title", Role: "omp.hook-input.title", Grow: 1},
			Spans:  []ui.Span{{T: titleLine}},
			Wrap:   ui.WrapWord,
		},
	}
	if st.req.TimeoutMs > 0 && st.remSec > 0 {
		titleRowChildren = append(titleRowChildren, ui.Row{
			Common: ui.Common{
				Key:   "timer",
				Role:  "omp.hook-input.timer",
				Title: "Cancels when the time runs out; typing restarts it",
			},
			Children: []tern.Element{
				ui.Text{
					Common: ui.Common{Key: "sec"},
					Spans:  []ui.Span{{T: fmt.Sprintf("%ds", st.remSec), S: "muted"}},
					Wrap:   ui.WrapNone,
				},
			},
		})
	}
	headChildren := []tern.Element{
		ui.Row{
			Common:   ui.Common{Key: "line"},
			Gap:      ui.GapMD,
			Align:    ui.AlignBaseline,
			Children: titleRowChildren,
		},
	}
	if detailText != "" {
		headChildren = append(headChildren, ui.Text{
			Common: ui.Common{Key: "detail", Role: "omp.hook-input.detail"},
			Spans:  []ui.Span{{T: detailText}},
			Wrap:   ui.WrapWord,
		})
	}
	head := ui.Col{
		Common:   ui.Common{Key: "head", Role: "omp.hook-input.head"},
		Gap:      ui.GapXS,
		Children: headChildren,
	}

	placeholder := strings.TrimSpace(st.req.Placeholder)
	if placeholder == "" {
		placeholder = "Type your answer"
	}
	cursor := st.cursor
	inputNode := ui.Input{
		Common: ui.Common{Key: "input"},
		Field: ui.Field{
			Text:        st.text,
			Cursor:      &cursor,
			Placeholder: ui.T(placeholder),
			Sendable:    false,
		},
	}.Node()
	inputNode.Handlers = s.ompTextDialogFieldHandlers(st)

	field := ui.Col{
		Common: ui.Common{Key: "field", Role: "omp.hook-input.field"},
		Children: []tern.Element{
			ui.Col{
				Common:   ui.Common{Key: "form"},
				Children: []tern.Element{inputNode},
			},
		},
	}

	actions := ui.Row{
		Common: ui.Common{Key: "actions", Role: "omp.actions"},
		Gap:    ui.GapSM,
		Align:  ui.AlignCenter,
		Children: []tern.Element{
			ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}},
			s.ompActionButton("Cancel", "cancel", "escape", "", fmt.Sprintf("Cancel  %s", formatDialogTooltipKey("escape")), func() {
				s.mu.Lock()
				s.settleTextDialogLocked(st, "", false, true)
				s.mu.Unlock()
			}),
			s.ompActionButton("Submit", "submit", "enter", ui.ToneAccent, fmt.Sprintf("Submit  %s", formatDialogTooltipKey("enter")), func() {
				s.mu.Lock()
				s.settleTextDialogLocked(st, st.text, true, true)
				s.mu.Unlock()
			}),
		},
	}

	root := ui.Col{
		Common:   ui.Common{Key: ompTextDialogKey, Role: "omp.overlay.hook-input"},
		Children: []tern.Element{head, field, actions},
	}
	return buildNode(root)
}

// ompActionButton builds upstream's `actionButton` node (`row[omp.btn]` with
// label + hidden-on-desktop kbd child so Tern's `omp.btn` CSS applies verbatim).
func (s *session) ompActionButton(label, act, keyName string, tone ui.Tone, title string, onClick func()) tern.Element {
	children := []tern.Element{
		ui.Text{Common: ui.Common{Key: "label"}, Text: label},
	}
	if keyName != "" {
		children = append(children, ui.Kbd{Common: ui.Common{Key: "kbd"}, Keys: []string{keyName}})
	}
	return ui.Row{
		Common: ui.Common{
			Key:     act,
			Role:    "omp.btn",
			Tone:    tone,
			Title:   title,
			Actions: &ui.Actions{Click: act},
			OnClick: func(*tern.Action) {
				if onClick != nil {
					onClick()
				}
			},
		},
		Gap:      ui.GapXS,
		Align:    ui.AlignCenter,
		Children: children,
	}
}

func (s *session) ompTextDialogFieldHandlers(st *ompTextDialogState) tern.Handlers {
	return tern.Handlers{
		OnFocus: func(*tern.Focus) {
			s.mu.Lock()
			if s.textDialog == st && !st.settled {
				s.queue(tern.OpFocus(st.focusTID()))
				_ = s.flushLocked()
			}
			s.mu.Unlock()
		},
		OnEdit: func(ev *tern.Edit) {
			s.mu.Lock()
			if s.textDialog == st && !st.settled && ev.Len == utf16Len(st.text) {
				s.resetTextDialogTimeoutLocked(st)
				rep := ev.Text
				if st.req.Kind == TextDialogInput {
					rep = toSingleLineDialogText(rep)
				}
				next := applyUTF16Edit(st.text, ev.From, ev.To, rep)
				if next != st.text {
					st.pushUndo()
					st.text = next
				}
				cur := ev.Cursor
				if st.req.Kind == TextDialogInput {
					// Adjust cursor if newlines were stripped from replacement.
					delta := utf16Len(ev.Text) - utf16Len(rep)
					if delta > 0 && cur >= delta {
						cur -= delta
					}
				}
				st.cursor = clampInt(cur, 0, utf16Len(st.text))
				s.dirty = true
				_ = s.flushLocked()
			}
			s.mu.Unlock()
		},
		OnUndo: func(*tern.Undo) {
			s.mu.Lock()
			if s.textDialog == st && !st.settled && len(st.undo) > 0 {
				s.resetTextDialogTimeoutLocked(st)
				last := st.undo[len(st.undo)-1]
				st.undo = st.undo[:len(st.undo)-1]
				st.text = last.text
				st.cursor = clampInt(last.cursor, 0, utf16Len(st.text))
				s.dirty = true
				_ = s.flushLocked()
			}
			s.mu.Unlock()
		},
		OnSend: func(ev *tern.Send) {
			s.mu.Lock()
			if s.textDialog == st && !st.settled {
				val := st.text
				if ev.Text != "" {
					val = ev.Text
				}
				s.settleTextDialogLocked(st, val, true, true)
			}
			s.mu.Unlock()
		},
	}
}

// handleTextDialogKeyLocked handles terminal keystrokes while a native Tern
// hook-editor / hook-input sheet is open so keys never leak to PiG's editor.
// Caller holds s.mu.
func (s *session) handleTextDialogKeyLocked(keys string) bool {
	st := s.textDialog
	if st == nil || st.settled {
		return false
	}
	decoded := st.keyDecoder.Feed([]byte(keys))
	decoded = append(decoded, st.keyDecoder.Flush()...)
	if len(decoded) == 0 {
		return true
	}
	for _, k := range decoded {
		s.applyTextDialogKeyLocked(st, k)
		if st.settled {
			break
		}
	}
	return true
}

func (s *session) applyTextDialogKeyLocked(st *ompTextDialogState, k tern.Key) {
	if st.settled {
		return
	}
	// Cancel: Escape or Ctrl+C.
	if k.Is("escape") || k.Is("ctrl+c") {
		s.settleTextDialogLocked(st, "", false, true)
		return
	}
	s.resetTextDialogTimeoutLocked(st)

	// Submit / newline semantics:
	// - Input or PromptStyle editor: plain Enter submits; Shift+Enter / Alt+Enter / Ctrl+J inserts newline (editor only).
	// - HookStyle editor (!PromptStyle): Ctrl+Q / Ctrl+Enter submits; plain Enter inserts newline.
	isSubmitChord := k.Is("ctrl+q") || k.Is("ctrl+enter")
	if isSubmitChord {
		s.settleTextDialogLocked(st, st.text, true, true)
		return
	}
	if k.Name == "enter" {
		if st.req.Kind == TextDialogInput {
			s.settleTextDialogLocked(st, st.text, true, true)
			return
		}
		if st.req.PromptStyle && !k.Shift && !k.Alt && !k.Ctrl && !k.Meta {
			s.settleTextDialogLocked(st, st.text, true, true)
			return
		}
		st.insertText("\n")
		s.dirty = true
		_ = s.flushLocked()
		return
	}
	if k.Is("ctrl+j") && st.req.Kind == TextDialogEditor {
		st.insertText("\n")
		s.dirty = true
		_ = s.flushLocked()
		return
	}

	changed := false
	switch {
	case k.Name == "paste":
		text := strings.ReplaceAll(strings.ReplaceAll(k.Text, "\r\n", "\n"), "\r", "\n")
		if st.req.Kind == TextDialogInput {
			text = toSingleLineDialogText(text)
		}
		if text != "" {
			st.insertText(text)
			changed = true
		}
	case k.Is("ctrl+z") || k.Is("ctrl+-") || k.Is("ctrl+_"):
		if len(st.undo) > 0 {
			last := st.undo[len(st.undo)-1]
			st.undo = st.undo[:len(st.undo)-1]
			st.text = last.text
			st.cursor = clampInt(last.cursor, 0, utf16Len(st.text))
			changed = true
		}
	case k.Name == "backspace" && (k.Alt || k.Ctrl):
		changed = st.deleteWordBackward()
	case k.Is("ctrl+w"):
		changed = st.deleteWordBackward()
	case k.Is("ctrl+u"):
		changed = st.deleteToLineStart()
	case k.Is("ctrl+k"):
		changed = st.deleteToLineEnd()
	case k.Name == "backspace":
		changed = st.deleteBackward()
	case k.Name == "delete" || k.Is("ctrl+d"):
		changed = st.deleteForward()
	case k.Name == "left" && (k.Alt || k.Ctrl):
		changed = st.moveWordLeft()
	case k.Name == "right" && (k.Alt || k.Ctrl):
		changed = st.moveWordRight()
	case k.Name == "left" || k.Is("ctrl+b"):
		changed = st.moveLeft()
	case k.Name == "right" || k.Is("ctrl+f"):
		changed = st.moveRight()
	case k.Name == "up" && st.req.Kind == TextDialogEditor:
		changed = st.moveVertical(-1)
	case k.Name == "down" && st.req.Kind == TextDialogEditor:
		changed = st.moveVertical(1)
	case k.Name == "home" || k.Is("ctrl+a"):
		changed = st.moveLineStart()
	case k.Name == "end" || k.Is("ctrl+e"):
		changed = st.moveLineEnd()
	case k.Name == "tab":
		st.insertText("    ")
		changed = true
	case k.Text != "" && !k.Ctrl && !k.Alt && !k.Meta:
		text := k.Text
		if st.req.Kind == TextDialogInput {
			text = toSingleLineDialogText(text)
		}
		if text != "" {
			st.insertText(text)
			changed = true
		}
	}
	if changed {
		s.dirty = true
		_ = s.flushLocked()
	}
}

func (st *ompTextDialogState) pushUndo() {
	const maxUndo = 64
	if len(st.undo) >= maxUndo {
		copy(st.undo, st.undo[1:])
		st.undo = st.undo[:maxUndo-1]
	}
	st.undo = append(st.undo, ompTextDialogUndoEntry{text: st.text, cursor: st.cursor})
}

func (st *ompTextDialogState) insertText(s string) {
	st.pushUndo()
	b := utf16OffsetToByte(st.text, st.cursor)
	st.text = st.text[:b] + s + st.text[b:]
	st.cursor += utf16Len(s)
}

func (st *ompTextDialogState) deleteBackward() bool {
	if st.cursor <= 0 {
		return false
	}
	b := utf16OffsetToByte(st.text, st.cursor)
	r, size := utf8.DecodeLastRuneInString(st.text[:b])
	if size <= 0 {
		return false
	}
	st.pushUndo()
	st.text = st.text[:b-size] + st.text[b:]
	if r > 0xFFFF {
		st.cursor -= 2
	} else {
		st.cursor--
	}
	return true
}

func (st *ompTextDialogState) deleteForward() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	if b >= len(st.text) {
		return false
	}
	_, size := utf8.DecodeRuneInString(st.text[b:])
	if size <= 0 {
		return false
	}
	st.pushUndo()
	st.text = st.text[:b] + st.text[b+size:]
	return true
}

func (st *ompTextDialogState) deleteWordBackward() bool {
	if st.cursor <= 0 {
		return false
	}
	orig := st.cursor
	if !st.moveWordLeft() {
		return false
	}
	from := st.cursor
	st.cursor = orig
	st.pushUndo()
	bFrom := utf16OffsetToByte(st.text, from)
	bTo := utf16OffsetToByte(st.text, orig)
	st.text = st.text[:bFrom] + st.text[bTo:]
	st.cursor = from
	return true
}

func (st *ompTextDialogState) deleteToLineStart() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	lineStart := strings.LastIndexByte(st.text[:b], '\n') + 1
	if lineStart == b {
		return false
	}
	st.pushUndo()
	st.text = st.text[:lineStart] + st.text[b:]
	st.cursor = utf16Len(st.text[:lineStart])
	return true
}

func (st *ompTextDialogState) deleteToLineEnd() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	relEnd := strings.IndexByte(st.text[b:], '\n')
	lineEnd := len(st.text)
	if relEnd >= 0 {
		lineEnd = b + relEnd
	}
	if lineEnd == b {
		return false
	}
	st.pushUndo()
	st.text = st.text[:b] + st.text[lineEnd:]
	return true
}

func (st *ompTextDialogState) moveLeft() bool {
	if st.cursor <= 0 {
		return false
	}
	b := utf16OffsetToByte(st.text, st.cursor)
	r, size := utf8.DecodeLastRuneInString(st.text[:b])
	if size <= 0 {
		return false
	}
	if r > 0xFFFF {
		st.cursor -= 2
	} else {
		st.cursor--
	}
	return true
}

func (st *ompTextDialogState) moveRight() bool {
	total := utf16Len(st.text)
	if st.cursor >= total {
		return false
	}
	b := utf16OffsetToByte(st.text, st.cursor)
	r, size := utf8.DecodeRuneInString(st.text[b:])
	if size <= 0 {
		return false
	}
	if r > 0xFFFF {
		st.cursor += 2
	} else {
		st.cursor++
	}
	return true
}

func (st *ompTextDialogState) moveWordLeft() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	if b <= 0 {
		return false
	}
	i := b
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(st.text[:i])
		if !unicode.IsSpace(r) {
			break
		}
		i -= size
	}
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(st.text[:i])
		if unicode.IsSpace(r) {
			break
		}
		i -= size
	}
	next := utf16Len(st.text[:i])
	if next == st.cursor {
		return false
	}
	st.cursor = next
	return true
}

func (st *ompTextDialogState) moveWordRight() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	if b >= len(st.text) {
		return false
	}
	i := b
	for i < len(st.text) {
		r, size := utf8.DecodeRuneInString(st.text[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += size
	}
	for i < len(st.text) {
		r, size := utf8.DecodeRuneInString(st.text[i:])
		if unicode.IsSpace(r) {
			break
		}
		i += size
	}
	next := utf16Len(st.text[:i])
	if next == st.cursor {
		return false
	}
	st.cursor = next
	return true
}

func (st *ompTextDialogState) moveLineStart() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	lineStart := strings.LastIndexByte(st.text[:b], '\n') + 1
	next := utf16Len(st.text[:lineStart])
	if next == st.cursor {
		return false
	}
	st.cursor = next
	return true
}

func (st *ompTextDialogState) moveLineEnd() bool {
	b := utf16OffsetToByte(st.text, st.cursor)
	relEnd := strings.IndexByte(st.text[b:], '\n')
	lineEnd := len(st.text)
	if relEnd >= 0 {
		lineEnd = b + relEnd
	}
	next := utf16Len(st.text[:lineEnd])
	if next == st.cursor {
		return false
	}
	st.cursor = next
	return true
}

func (st *ompTextDialogState) moveVertical(delta int) bool {
	lines := strings.Split(st.text, "\n")
	if len(lines) <= 1 {
		return false
	}
	row, col := 0, st.cursor
	for i, line := range lines {
		l := utf16Len(line)
		if col <= l {
			row = i
			break
		}
		col -= l + 1
	}
	target := row + delta
	if target < 0 || target >= len(lines) {
		return false
	}
	targetCol := min(col, utf16Len(lines[target]))
	offset := 0
	for i := range target {
		offset += utf16Len(lines[i]) + 1
	}
	st.cursor = offset + targetCol
	return true
}

func splitDialogTitle(raw string) (title, detail string) {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	cleaned = strings.TrimSpace(cleaned)
	lines := strings.Split(cleaned, "\n")
	if len(lines) == 0 {
		return "", ""
	}
	title = strings.TrimSpace(lines[0])
	if len(lines) > 1 {
		detail = strings.TrimSpace(strings.Join(lines[1:], "\n"))
	}
	return title, detail
}

func toSingleLineDialogText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func formatDialogTooltipKey(key string) string {
	isMac := runtime.GOOS == "darwin"
	switch key {
	case "enter":
		return "↵"
	case "shift+enter":
		return "⇧↵"
	case "escape":
		return "⎋"
	case "ctrl+q":
		if isMac {
			return "⌃Q"
		}
		return "Ctrl+Q"
	case "ctrl+g":
		if isMac {
			return "⌃G"
		}
		return "Ctrl+G"
	default:
		return key
	}
}
