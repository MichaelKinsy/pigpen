package frontend

import (
	"reflect"
	"strings"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func waitDialogDone(t *testing.T, ch <-chan ompTextDialogResult) ompTextDialogResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for native text dialog to settle")
		return ompTextDialogResult{}
	}
}

func waitForDialogOpen(t *testing.T, h *harness) []any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.session.mu.Lock()
		open := h.session.textDialog != nil
		h.session.mu.Unlock()
		if open {
			if ops := takeOps(h); len(ops) > 0 {
				return ops
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for native text dialog to open")
	return nil
}

func TestOmpTextDialogHookEditorPromptStyleLifecycle(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: sampleFooter()},
	)
	_ = takeOps(h)

	done := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{
			Kind:        TextDialogEditor,
			Title:       "Goal objective",
			PromptStyle: true,
		})
		done <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()

	ops := waitForDialogOpen(t, h)
	sheet := node(ops, "dock.editor.hook-dialog")
	if sheet == nil || sheet["k"] != "col" || props(sheet)["role"] != "omp.overlay.hook-editor" {
		t.Fatalf("sheet node = %#v", sheet)
	}
	title := node(ops, "dock.editor.hook-dialog.head.title")
	if title == nil || props(title)["role"] != "omp.hook-editor.title" {
		t.Fatalf("title node = %#v", title)
	}
	field := node(ops, "dock.editor.hook-dialog.field")
	if field == nil || props(field)["role"] != "omp.hook-editor.line" {
		t.Fatalf("field node = %#v", field)
	}
	ed := node(ops, ompTextDialogEditorInputTID)
	if ed == nil || ed["k"] != "editor" {
		t.Fatalf("editor input node = %#v", ed)
	}
	ph, _ := props(ed)["placeholder"].([]any)
	if len(ph) != 1 || ph[0].(map[string]any)["t"] != "Type your answer" {
		t.Fatalf("placeholder = %#v", props(ed)["placeholder"])
	}
	cancelBtn := node(ops, "dock.editor.hook-dialog.actions.cancel")
	submitBtn := node(ops, "dock.editor.hook-dialog.actions.submit")
	if cancelBtn == nil || props(cancelBtn)["role"] != "omp.btn" {
		t.Fatalf("cancelBtn = %#v", cancelBtn)
	}
	if submitBtn == nil || props(submitBtn)["role"] != "omp.btn" || props(submitBtn)["tone"] != "accent" {
		t.Fatalf("submitBtn = %#v", submitBtn)
	}
	// Focus must land on the dialog's editor input, and the main composer must be replaced.
	var focused string
	for _, raw := range ops {
		op, _ := raw.([]any)
		if len(op) >= 2 && op[0] == "focus" {
			focused, _ = op[1].(string)
		}
	}
	if focused != ompTextDialogEditorInputTID {
		t.Fatalf("focus = %q, want %q", focused, ompTextDialogEditorInputTID)
	}

	// Typing keys in HandleInput must be consumed by the dialog (never leak to PiG)
	// and update the editor text; Shift+Enter inserts newline; Enter submits.
	if !h.session.HandleInput("Ship") {
		t.Fatal("expected HandleInput to consume printable keys")
	}
	if !h.session.HandleInput("\x1b[13;2u") { // Kitty Shift+Enter
		t.Fatal("expected HandleInput to consume Shift+Enter")
	}
	if !h.session.HandleInput("v2") {
		t.Fatal("expected HandleInput to consume second line")
	}
	// Backspace + retype to exercise editing.
	if !h.session.HandleInput("\x7f3") {
		t.Fatal("expected HandleInput to consume backspace+char")
	}
	if !h.session.HandleInput("\r") {
		t.Fatal("expected HandleInput to consume Enter submit")
	}

	res := waitDialogDone(t, done)
	if !res.handled || !res.ok || res.value != "Ship\nv3" {
		t.Fatalf("result = %+v, want {value:\"Ship\\nv3\" ok:true handled:true}", res)
	}

	// Composer must be restored into dock.editor and receive focus back.
	closeOps := takeOps(h)
	if node(closeOps, "dock.editor.editor") == nil {
		t.Fatalf("composer not restored after dialog close: %#v", closeOps)
	}
	focused = ""
	for _, raw := range closeOps {
		op, _ := raw.([]any)
		if len(op) >= 2 && op[0] == "focus" {
			focused, _ = op[1].(string)
		}
	}
	if focused != "dock.editor.editor.line.input" {
		t.Fatalf("restored focus = %q, want dock.editor.editor.line.input", focused)
	}
}

func TestOmpTextDialogHookStyleButtonsEditAndUndo(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}},
	)
	_ = takeOps(h)

	done := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{
			Kind:        TextDialogEditor,
			Title:       "Edit todos (Markdown)\nLine 2 detail",
			Prefill:     "- [ ] first",
			PromptStyle: false,
		})
		done <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()

	ops := waitForDialogOpen(t, h)
	if field := node(ops, "dock.editor.hook-dialog.field"); field == nil || props(field)["role"] != "omp.hook-editor.field" {
		t.Fatalf("hook-style field = %#v", field)
	}
	if detail := node(ops, "dock.editor.hook-dialog.head.detail"); detail == nil || props(detail)["role"] != "omp.hook-editor.detail" {
		t.Fatalf("detail node = %#v", detail)
	}

	// Hook-style: Enter inserts a newline rather than submitting.
	if !h.session.HandleInput("\r- [ ] second") {
		t.Fatal("expected hook-style Enter+text consumed")
	}
	// Apply a native Tern edit event, then undo it, then click Submit button.
	wantLen := utf16Len("- [ ] first\n- [ ] second")
	h.event(`{"ev":"edit","sf":"pig","id":"` + ompTextDialogEditorInputTID + `","from":0,"to":5,"text":"- [x]","cursor":5,"len":` + intToASCII(wantLen) + `}`)
	h.synced()
	h.event(`{"ev":"undo","sf":"pig","id":"` + ompTextDialogEditorInputTID + `"}`)
	h.synced()
	h.event(`{"ev":"action","sf":"pig","id":"dock.editor.hook-dialog.actions.submit","act":"submit"}`)
	h.synced()

	res := waitDialogDone(t, done)
	if !res.handled || !res.ok || res.value != "- [ ] first\n- [ ] second" {
		t.Fatalf("result = %+v", res)
	}
}

func TestOmpTextDialogHookInputCancelAndTimeout(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Sendable: true}},
	)
	_ = takeOps(h)

	// 1. Cancel via button click.
	done := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{
			Kind:        TextDialogInput,
			Title:       "Save plan to path",
			Placeholder: "PLAN.md",
			Prefill:     "PLAN.md",
		})
		done <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()

	ops := waitForDialogOpen(t, h)
	if sheet := node(ops, "dock.editor.hook-dialog"); sheet == nil || props(sheet)["role"] != "omp.overlay.hook-input" {
		t.Fatalf("hook-input sheet = %#v", sheet)
	}
	if inp := node(ops, ompTextDialogInputFieldTID); inp == nil || inp["k"] != "input" || props(inp)["placeholder"] != "PLAN.md" {
		t.Fatalf("hook-input node = %#v", inp)
	}
	h.event(`{"ev":"action","sf":"pig","id":"dock.editor.hook-dialog.actions.cancel","act":"cancel"}`)
	h.synced()

	res := waitDialogDone(t, done)
	if !res.handled || res.ok || res.value != "" {
		t.Fatalf("cancel result = %+v", res)
	}

	// 2. Single-line paste strips newlines and Enter submits.
	done2 := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{
			Kind:        TextDialogInput,
			Title:       "Amend TTSR rule",
			Placeholder: "Describe how to change the generated rule:",
			TimeoutMs:   5000,
		})
		done2 <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()
	ops2 := waitForDialogOpen(t, h)
	if timer := node(ops2, "dock.editor.hook-dialog.head.line.timer"); timer == nil || props(timer)["role"] != "omp.hook-input.timer" {
		t.Fatalf("timer node = %#v", timer)
	}
	h.session.HandleInput("\x1b[200~line1\nline2\x1b[201~\r")
	res2 := waitDialogDone(t, done2)
	if !res2.handled || !res2.ok || res2.value != "line1 line2" {
		t.Fatalf("paste+submit result = %+v", res2)
	}

	// 3. Timeout expires and settles as cancelled.
	done3 := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{
			Kind:      TextDialogInput,
			Title:     "Quick answer",
			TimeoutMs: 40,
		})
		done3 <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()
	_ = waitForDialogOpen(t, h)
	res3 := waitDialogDone(t, done3)
	if !res3.handled || res3.ok {
		t.Fatalf("timeout result = %+v, want ok=false handled=true", res3)
	}
}

func TestOmpTextDialogEscapeAndEditorLeakPrevention(t *testing.T) {
	h := readyOmpRoles(t)
	h.applyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "keep", Cursor: 4, Sendable: true}},
	)
	_ = takeOps(h)

	done := make(chan ompTextDialogResult, 1)
	go func() {
		v, ok, handled := h.session.runTextDialog(TextDialogRequest{
			Kind:        TextDialogEditor,
			Title:       "Goal objective",
			PromptStyle: true,
		})
		done <- ompTextDialogResult{value: v, ok: ok, handled: handled}
	}()
	_ = waitForDialogOpen(t, h)

	// While dialog is open, host fe.Editor updates must NOT emit raw ops targeting
	// the unmounted composer input TID (would cause Tern "unknown id" errors).
	h.applyOps(fe.Op{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "keep2", Cursor: 5, Sendable: true}})
	duringOps := takeOps(h)
	for _, raw := range duringOps {
		op, _ := raw.([]any)
		if len(op) >= 2 {
			if id, ok := op[1].(string); ok && strings.HasPrefix(id, "dock.editor.editor") {
				t.Fatalf("unexpected op targeting unmounted composer while text dialog active: %#v", op)
			}
		}
	}

	// Escape cancels cleanly.
	if !h.session.HandleInput("\x1b") {
		t.Fatal("expected Escape consumed by text dialog")
	}
	res := waitDialogDone(t, done)
	if !res.handled || res.ok {
		t.Fatalf("escape result = %+v", res)
	}
	// Composer text "keep2" should now be cleanly re-synced on restoration.
	if len(h.edits) != 0 || len(h.sends) != 0 {
		t.Fatalf("dialog keys leaked into main editor: edits=%#v sends=%#v", h.edits, h.sends)
	}
}

func TestOmpTextDialogCursorEditingHelpers(t *testing.T) {
	st := &ompTextDialogState{text: "hello world", cursor: utf16Len("hello world")}
	st.moveWordLeft()
	if st.cursor != 6 {
		t.Fatalf("after moveWordLeft cursor=%d want 6", st.cursor)
	}
	st.deleteWordBackward()
	if st.text != "world" || st.cursor != 0 {
		t.Fatalf("after deleteWordBackward text=%q cursor=%d", st.text, st.cursor)
	}
	st.moveLineEnd()
	st.insertText("\nline two")
	st.moveVertical(-1)
	if st.cursor != 5 {
		t.Fatalf("after moveVertical(-1) cursor=%d want 5", st.cursor)
	}
	st.moveLineStart()
	if st.cursor != 0 {
		t.Fatalf("after moveLineStart cursor=%d want 0", st.cursor)
	}
	st.deleteToLineEnd()
	if st.text != "\nline two" {
		t.Fatalf("after deleteToLineEnd text=%q", st.text)
	}
	if !reflect.DeepEqual(toSingleLineDialogText("a\r\nb\tc\x01d"), "a b cd") {
		t.Fatalf("toSingleLineDialogText = %q", toSingleLineDialogText("a\r\nb\tc\x01d"))
	}
}

func intToASCII(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
