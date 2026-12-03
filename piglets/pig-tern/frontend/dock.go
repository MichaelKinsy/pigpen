package frontend

import (
	"math"
	"slices"
	"strings"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// The dock and the overlays are small, so their structure is rendered whole
// with Surface.Render: the SDK diffs the view against the last one, with ids
// derived from keys (PiG's ids, so the editor is "dock.editor"), and routes
// Tern's events on a node to its handlers. A selector or the settings that
// take the editor's place in the dock draw as a sheet in the layer, over
// the transcript, after the overlays.
//
// A node's view is built when it is added, with every prop, and again only
// when its structure (its kind, children and fixed props) changes. The props
// that change while the structure stays travel as raw ops on the rendered
// nodes, like the transcript's: the editor's text and cursor, a picker's
// catalog, order, query and selection, the dock lines' text, the working
// indicator's label and tone, and the footer's texts, tones, meter and
// effort glyph. Their values in the view stay as the node was added, so the
// reconciler, which diffs only views, never sends them again, and an update
// that keeps the structure costs a few small ops and no render.

// entry is one dock or overlay node in PiG's order.
type entry struct {
	// id is PiG's id, and tid the node's TSP id.
	id, tid string
	node    fe.Node
	// view is the node's view as last built, its children built too, so a
	// render runs no builder, with the node's handlers. tree reports a
	// picker view laid out as a tree. unsent reports a fresh view no render
	// took yet, which a change builds again whole.
	view           tern.Node
	ompDockWidgets *ompDockWidgets
	handlers       tern.Handlers
	tree           bool
	unsent         bool
	raw            rawProps
	// startedAt is when a dock working indicator started (ompRoles elapsed timer).
	startedAt time.Time
	// A sheet's state: the picker's catalog, omp model picker state, and the
	// prefs row whose choice menu is open, or "".
	catalog  pickerCatalog
	ompModel *ompModelPickerState
	editing  string
}

// rawProps are the props of a dock node sent as raw ops.
type rawProps struct {
	// text is the editor's, the dock lines' or a spinnerless indicator's
	// text, cursor the editor's cursor, and ghost the editor's inline ghost.
	text   string
	cursor int
	ghost  string
	// hot are the dock lines' or the spinner's other props.
	hot             hot
	items           []any
	order, current  []string
	selected, query string
	searchable      bool
	footer          footerProps
}

// hot are a dock node's raw props besides a text node's text: a text
// sent under the name the node's kind gives it (text, label or level), a
// tone, whether the node hides, and a meter's value as float64 bits.
type hot struct {
	text     string
	tone     ui.Tone
	hidden   bool
	hasValue bool
	value    uint64
}

// setProps queues one set of the props in next that differ from old, with
// the text under textKey, and keeps next as sent. A prop at its zero value
// is removed.
func (s *session) setProps(id, textKey string, old *hot, next hot) {
	if *old == next {
		return
	}
	set := make(map[string]any, 2)
	if next.text != old.text {
		set[textKey] = nullable(next.text)
	}
	if next.tone != old.tone {
		set["tone"] = nullable(string(next.tone))
	}
	if next.hidden != old.hidden {
		set["hidden"] = nil
		if next.hidden {
			set["hidden"] = true
		}
	}
	if next.hasValue != old.hasValue || next.value != old.value {
		set["value"] = nil
		if next.hasValue {
			set["value"] = math.Float64frombits(next.value)
		}
	}
	s.queue(tern.OpSet(id, set))
	*old = next
}

// dropPending drops the raw ops still pending on node id and on its
// children: the render that deletes the node goes out before them, and Tern
// rejects an op on an unknown id. Another dock node whose id extends id is
// not a child.
func (s *session) dropPending(id string) {
	s.pending = slices.DeleteFunc(s.pending, func(op tern.Op) bool {
		if len(op) < 2 {
			return false
		}
		target, ok := op[1].(string)
		if !ok || target != id && !strings.HasPrefix(target, id+".") {
			return false
		}
		return target == id || !slices.ContainsFunc(s.dock, func(e *entry) bool { return e.tid == target })
	})
}

// applyDock applies an op on the dock, which a fullscreen overlay's screen
// mirrors.
func (s *session) applyDock(op fe.Op) {
	if s.screen != nil {
		s.screen.dirty = true
	}
	at := slices.IndexFunc(s.dock, func(e *entry) bool { return e.id == op.ID })
	if op.Kind == fe.Remove {
		if at >= 0 {
			e := s.dock[at]
			s.dock = slices.Delete(s.dock, at, at+1)
			s.dirty = true
			s.dockNodeChanged(e, e.node, nil)
			s.dropViewRules(e.tid)
			if s.ompRoles {
				if e.id == "dock" {
					s.setOmpPredictions(nil)
				}
				if e.id == "dock.below" && s.autocomplete != nil {
					s.autocomplete = nil
					s.syncOmpEditorGhost()
				}
			}
		}
		return
	}
	if at < 0 {
		at = min(max(op.Index, 0), len(s.dock))
		s.dock = slices.Insert(s.dock, at, &entry{id: op.ID})
		s.dirty = true
	}
	e := s.dock[at]
	prev := e.node
	e.node = op.Node
	s.dockNodeChanged(e, prev, op.Node)
	s.rebuild(e, prev, false)
}

// kindOf numbers the node kinds of the dock and the layer; 0 is no node.
func kindOf(node fe.Node) int {
	switch node.(type) {
	case nil:
		return 0
	case fe.Editor:
		return 1
	case fe.Working:
		return 2
	case fe.Footer:
		return 3
	case fe.Lines:
		return 4
	case fe.Selector:
		return 5
	case fe.Settings:
		return 6
	case fe.Overlay:
		return 7
	}
	return -1
}

// dockNodeChanged starts and ends what a node kind brings along: the
// editor's actions act on the editor shown, a Working node reports terminal
// progress, a sheet's state lives as long as its kind, and the raw ops on a
// node removed or replaced by another kind are dropped.
func (s *session) dockNodeChanged(e *entry, prev, next fe.Node) {
	_, wasEditor := prev.(fe.Editor)
	editorToggled := false
	if editor, ok := next.(fe.Editor); ok {
		if !s.hasEditor {
			editorToggled = true
		}
		s.editor, s.hasEditor = editor, true
		if s.ompRoles {
			if editor.Text != s.insertedPrediction {
				s.insertedPrediction = ""
			}
			s.reconcilePredictionListLocked(editor)
		}
	} else if wasEditor {
		s.editor, s.hasEditor = fe.Editor{}, false
		editorToggled = true
		if s.ompRoles {
			if s.autocomplete != nil {
				s.autocomplete = nil
				s.dirty = true
			}
			if s.predictionListOpen {
				s.predictionListOpen = false
				s.dirty = true
			}
		}
	}
	if sel, isSel := next.(fe.Selector); isSel && kindOf(prev) != kindOf(next) && s.ompRoles && ompIsModelPicker(sel, rowsOf(sel, &e.raw).tree) && s.lastEditorView != nil {
		// Clear any slash-command draft (e.g. "/model") from the retained
		// composer backdrop so it shows clean placeholder behind the picker.
		s.queue(tern.OpText("dock.editor.editor.line.input", "replace", ""))
	}
	if editorToggled && s.ompRoles {
		s.syncOmpFooterMount()
	}
	_, wasFooter := prev.(fe.Footer)
	footerChanged := false
	if footer, ok := next.(fe.Footer); ok {
		if !s.hasFooter || !sameFooterComposerData(s.footer, footer) {
			footerChanged = true
		}
		s.footer, s.hasFooter = footer, true
	} else if wasFooter {
		s.footer, s.hasFooter = fe.Footer{}, false
		footerChanged = true
	}
	_, wasWorking := prev.(fe.Working)
	_, isWorking := next.(fe.Working)
	if isWorking != wasWorking {
		s.setProgress(isWorking)
		if isWorking {
			e.startedAt = s.now()
		} else {
			e.startedAt = time.Time{}
		}
		if s.ompRoles {
			s.rebuildOmpEditor()
		}
	}
	if footerChanged && s.ompRoles {
		s.rebuildOmpEditor()
	}
	if kindOf(prev) == kindOf(next) {
		return
	}
	if prev != nil {
		s.dropPending(e.tid)
	}
	if next != nil {
		e.catalog, e.ompModel, e.editing = pickerCatalog{}, nil, ""
		e.handlers = s.handlers(e, next)
		e.tid = "dock." + e.id
		if s.ompRoles {
			switch next.(type) {
			case fe.Working:
				e.tid = "dock.activity.status." + e.id
			case fe.Editor:
				e.tid = "dock.editor." + e.id
			case fe.Lines:
				if e.id == "dock.below" {
					e.tid = "dock.below.dock.below"
				} else {
					e.tid = "dock.above." + e.id
				}
			}
		}
		if isLayerNode(next) {
			e.tid = "layer." + e.id
			if s.textDialog != nil {
				s.cancelActiveTextDialogLocked(true)
			}
			if s.panel != nil {
				s.cancelActivePanelLocked(true)
			}
			if s.agentHubUI != nil && s.agentHubUI.open {
				s.closeAgentHubLocked(false)
			}
			if s.predictionListOpen {
				s.predictionListOpen = false
				s.dirty = true
			}
		}
	}
}

// restructured reports whether next needs another view than prev, the node
// e's view was last made for: another kind, or other fixed props. rows are
// a selector's rows.
func (s *session) restructured(e *entry, prev, next fe.Node, rows pickerRows) bool {
	switch n := next.(type) {
	case fe.Editor:
		p, ok := prev.(fe.Editor)
		return !ok || p.Placeholder != n.Placeholder || p.Sendable != n.Sendable
	case fe.Working:
		p, ok := prev.(fe.Working)
		if !ok || spinnerless(p) != spinnerless(n) {
			return true
		}
		return s.ompRoles && (p.Kind == fe.WorkingCompaction) != (n.Kind == fe.WorkingCompaction)
	case fe.Footer:
		p, ok := prev.(fe.Footer)
		return !ok || len(p.ExtensionStatuses) != len(n.ExtensionStatuses)
	case fe.Lines:
		p, ok := prev.(fe.Lines)
		if !ok {
			return true
		}
		view := validView(n.View, n.Lines)
		if view != validView(p.View, p.Lines) || view && (!sameView(p.View, n.View) || !slices.Equal(p.Lines, n.Lines)) {
			return true
		}
		// Under ompRoles, blank dock Lines nodes are omitted from slot("above")
		// so they add zero height. When a dock blob transitions between blank
		// and non-blank (e.g. ctx.Editor() / ctx.Input() taking the dock slot
		// for /goal, /plan refine, /todo edit, or /ask), restructure so ompView
		// mounts or unmounts the node cleanly instead of patching an unmounted TID.
		if s.ompRoles && e.id != "dock.below" && !view {
			wasHidden := e.raw.hot.hidden || e.view.Kind == ""
			nowHidden := blank(linesText(n.Lines))
			if wasHidden != nowHidden {
				return true
			}
		}
		return false
	case fe.Selector:
		p, ok := prev.(fe.Selector)
		return !ok || rows.tree != e.tree || !samePickerShell(p, n)
	case fe.Settings:
		p, ok := prev.(fe.Settings)
		return !ok || !sameSettings(p, n)
	case fe.Overlay:
		p, ok := prev.(fe.Overlay)
		return !ok || !sameOverlay(p, n)
	}
	return true
}

// rebuild brings e up to date after its node changed from prev (nil for a
// new node), or after the inputs of its view did (restructure): a changed
// structure builds the view again for the next render, and the raw props
// queue what changed. A node the next render adds anew (new, or of another
// kind) is fresh: its view holds its props, and an editor or a sheet takes
// the keys: an editor so Tern shows its caret and takes IME composition
// there, a sheet from any field, so they reach PiG's selector. The editor's
// text and cursor and a picker's rows still follow as raw ops.
func (s *session) rebuild(e *entry, prev fe.Node, restructure bool) {
	var rows pickerRows
	sel, isSelector := e.node.(fe.Selector)
	if isSelector {
		rows = rowsOf(sel, &e.raw)
	}
	fresh := false
	if e.unsent || restructure || s.restructured(e, prev, e.node, rows) {
		e.tree = rows.tree
		if _, isFooter := e.node.(fe.Footer); isFooter && s.ompFooterSuppressed() {
			// Under ompRoles, the composer carries the footer's facts, so
			// dock.footer is not mounted while the editor is shown.
			s.dropPending(e.tid)
			e.view, e.unsent, e.raw = tern.Node{}, true, rawProps{}
			s.dirty = true
			ft := e.node.(fe.Footer)
			s.reportCwd(ft.Cwd)
			s.reportOmpTabTitle(ft.SessionName)
			return
		}
		if s.ompRoles && e.id == "dock" {
			if lines, ok := e.node.(fe.Lines); ok && validView(lines.View, lines.Lines) {
				if widgets, matched := s.ompDockWidgetParts(e.tid, lines.View, lines.Lines); matched {
					hadOther := e.ompDockWidgets != nil && len(e.ompDockWidgets.other) > 0
					s.dropPending(e.tid)
					e.ompDockWidgets = &widgets
					e.view, e.unsent = tern.Node{}, false
					s.dirty = true
					s.setOmpPredictions(widgets.predictions)
					// When an inline dialog (e.g. /todo edit or /goal ctx.Editor while
					// omp.hud.todo or predictions are mounted) replaces the editor,
					// release Tern editor focus so keystrokes route to PiG's dialog.
					if !s.hasEditor && len(widgets.other) > 0 && !hadOther {
						s.queue(tern.OpFocus(""))
					}
					return
				}
			}
			s.setOmpPredictions(nil)
		}
		if s.ompRoles && e.id == "dock.below" {
			if lines, ok := e.node.(fe.Lines); ok && !validView(lines.View, lines.Lines) {
				if ac := parseOmpAutocomplete(s.editor, lines.Lines); ac != nil {
					if !ac.equal(s.autocomplete) {
						s.autocomplete = ac
						s.dirty = true
					}
					s.dropPending(e.tid)
					e.view, e.unsent = tern.Node{}, false
					s.syncOmpEditorGhost()
					return
				}
			}
			if s.autocomplete != nil {
				s.autocomplete = nil
				s.dirty = true
				s.syncOmpEditorGhost()
			}
		}
		e.ompDockWidgets = nil
		view := buildNode(s.element(e, true))
		if _, isEditor := e.node.(fe.Editor); !isEditor || !s.ompRoles {
			view.Handlers = e.handlers
		}
		if _, isEditor := e.node.(fe.Editor); isEditor && s.ompRoles {
			cp := view
			s.lastEditorView = &cp
		}
		nextBlankDock := s.ompRoles && e.id != "dock.below" && kindOf(e.node) == 4 && !validView(e.node.(fe.Lines).View, e.node.(fe.Lines).Lines) && blank(linesText(e.node.(fe.Lines).Lines))
		fresh = e.unsent || e.view.Kind != view.Kind || (s.ompRoles && e.id != "dock.below" && (e.raw.hot.hidden || nextBlankDock))
		if _, ok := e.node.(fe.Footer); ok && !fresh {
			// The segments kept show their raw props; their views stay
			// as they were added.
			view.Children = keepChildren(e.view.Children, view.Children)
		}
		e.view, e.unsent = view, fresh
		s.dirty = true
	}
	if fresh {
		s.dropPending(e.tid)
		e.raw = rawProps{}
	}
	switch n := e.node.(type) {
	case fe.Editor:
		if s.textDialog != nil {
			// Native hook-editor/hook-input owns the editor slot and focus.
			break
		}
		s.queueEditor(e, n, fresh)
		if fresh {
			s.queue(tern.OpFocus(s.editorInputID(e)))
		}
	case fe.Working:
		s.queueWorking(e, n, fresh)
	case fe.Footer:
		p, _ := prev.(fe.Footer)
		s.queueFooter(e, p, n, fresh)
	case fe.Lines:
		if s.ompRoles && e.id == "dock.below" && !validView(n.View, n.Lines) {
			ac := parseOmpAutocomplete(s.editor, n.Lines)
			if ac != nil {
				if !ac.equal(s.autocomplete) {
					s.autocomplete = ac
					s.dirty = true
				}
				s.dropPending(e.tid)
				e.view, e.unsent = tern.Node{}, false
				s.syncOmpEditorGhost()
				return
			}
			if s.autocomplete != nil {
				s.autocomplete = nil
				s.dirty = true
				e.unsent = true
				s.rebuild(e, prev, true)
				s.syncOmpEditorGhost()
				return
			}
		}
		wasHidden := e.raw.hot.hidden
		s.queueLines(e, prev, n, fresh)
		if s.ompRoles && e.id == "dock" && !s.hasEditor && !e.raw.hot.hidden && (fresh || wasHidden) {
			s.queue(tern.OpFocus(""))
		}
	case fe.Selector:
		s.queuePicker(e, sel, rows, fresh)
		if fresh {
			s.queue(tern.OpFocus(""))
		}
	case fe.Settings:
		if fresh {
			s.queue(tern.OpFocus(""))
		}
	case fe.Overlay:
		if fresh && !n.NonCapturing && s.hasEditor {
			s.queue(tern.OpFocus(""))
		}
	}
}

// buildNode builds el and its children into nodes, which a render takes as
// they are.
func buildNode(el tern.Element) tern.Node {
	node := el.Node()
	if len(node.Children) > 0 {
		children := make([]tern.Element, len(node.Children))
		for i, child := range node.Children {
			children[i] = buildNode(child)
		}
		node.Children = children
	}
	return node
}

// keepChildren returns next's children with each one old has under the same
// key replaced by old's.
func keepChildren(old, next []tern.Element) []tern.Element {
	for i, child := range next {
		key := child.(tern.Node).Props["key"]
		for _, kept := range old {
			if kept.(tern.Node).Props["key"] == key {
				next[i] = kept
				break
			}
		}
	}
	return next
}

// applyOverlay applies an op on PiG's overlays.
func (s *session) applyOverlay(op fe.Op) {
	at := slices.IndexFunc(s.overlays, func(e *entry) bool { return e.id == op.ID })
	switch {
	case op.Kind == fe.Remove:
		if at >= 0 {
			removed := s.overlays[at]
			s.dropViewRules(removed.tid)
			s.overlays = slices.Delete(s.overlays, at, at+1)
			s.dirty = true
			// Restore editor focus when the last capturing overlay closes while
			// the editor is still mounted and no selector/settings/hub holds keys.
			if ov, ok := removed.node.(fe.Overlay); ok && !ov.NonCapturing && s.hasEditor && !s.hasBlockingLayerLocked() {
				if edIdx := slices.IndexFunc(s.dock, func(e *entry) bool { _, ok := e.node.(fe.Editor); return ok }); edIdx >= 0 {
					s.queue(tern.OpFocus(s.editorInputID(s.dock[edIdx])))
				}
			}
		}
		return
	case at < 0:
		at = min(max(op.Index, 0), len(s.overlays))
		s.overlays = slices.Insert(s.overlays, at, &entry{id: op.ID, tid: "layer." + op.ID})
	}
	if s.predictionListOpen {
		s.predictionListOpen = false
		s.dirty = true
	}
	e := s.overlays[at]
	prev := e.node
	e.node = op.Node
	s.rebuild(e, prev, false)
}

// view is the surface's view: main is an empty list, so the reconciler adds
// the region root and never touches the transcript's raw nodes under it.
func (s *session) view() tern.View {
	if s.ompRoles {
		return s.ompView()
	}
	dock := make(tern.Nodes, 0, len(s.dock))
	layer := make(tern.Nodes, 0, len(s.overlays)+1)
	for _, e := range s.overlays {
		layer = append(layer, e.view)
	}
	for _, e := range s.dock {
		if isLayerNode(e.node) {
			layer = append(layer, e.view)
			continue
		}
		dock = append(dock, e.view)
	}
	return tern.View{Main: tern.Nodes{}, Dock: dock, Layer: layer}
}

// ompView lays out RegionDock in omp's fixed `nativeDock` slot order
// (upstream: packages/coding-agent/src/modes/interactive-mode.ts:2820-2835,
// 1772-1805):
//
//	btw, omfg, cleanse, errorBanner, modelCycle, deferred, above,
//	activity (col[omp.hud.status](row[omp.working]) + checklist[omp.hud.todo]),
//	pending, editor, below.
//
// Each slot is an anonymous `col` container (empty when unused, rendered as
// `sf-void` by Tern so it adds zero height), except `activity` which becomes
// `row[omp.hud.activity]` whenever working or todo is present (and an empty
// `col` otherwise, matching `EMPTY_HUD`).
func (s *session) ompView() tern.View {
	layer := make(tern.Nodes, 0, len(s.overlays)+3)
	for _, e := range s.overlays {
		layer = append(layer, e.view)
	}
	if s.textDialog == nil && s.panel == nil && s.hasEditor && s.autocomplete != nil {
		layer = append(layer, s.ompAutocompleteOverlay(s.autocomplete))
	} else if s.textDialog == nil && s.panel == nil && s.hasEditor && s.predictionListOpen && len(s.predictions) > 1 && !s.hasBlockingLayerLocked() && (s.agentHubUI == nil || !s.agentHubUI.open) {
		layer = append(layer, s.ompPredictionAlternativesOverlay())
	}
	if s.agentHubUI != nil && s.agentHubUI.open {
		if hubNode, ok := s.ompAgentHubLayerNode(); ok {
			layer = append(layer, hubNode)
		}
	}
	if s.panel != nil && !s.panel.settled {
		if panelNode, ok := s.ompPanelLayerNodeLocked(); ok {
			layer = append(layer, panelNode)
		}
	}
	var (
		errorBannerChildren []tern.Element
		aboveChildren       []tern.Element
		workingNode         *tern.Node
		todoNode            *tern.Node
		editorChildren      []tern.Element
		belowChildren       []tern.Element
	)
	for _, e := range s.dock {
		if _, isFooter := e.node.(fe.Footer); isFooter && s.ompFooterSuppressed() {
			continue
		}
		if isLayerNode(e.node) {
			layer = append(layer, e.view)
			continue
		}
		if e.id == "dock" && e.ompDockWidgets != nil {
			if e.ompDockWidgets.errorBanner != nil {
				errorBannerChildren = append(errorBannerChildren, *e.ompDockWidgets.errorBanner)
			}
			for _, n := range e.ompDockWidgets.other {
				aboveChildren = append(aboveChildren, n)
			}
			if e.ompDockWidgets.todo != nil {
				todoNode = e.ompDockWidgets.todo
			}
			continue
		}
		switch e.node.(type) {
		case fe.Working:
			n := e.view
			workingNode = &n
		case fe.Editor:
			editorChildren = append(editorChildren, e.view)
		case fe.Lines:
			if e.id == "dock.below" {
				if e.view.Kind != "" && s.autocomplete == nil {
					belowChildren = append(belowChildren, e.view)
				}
			} else if e.view.Kind != "" {
				ln := e.node.(fe.Lines)
				if validView(ln.View, ln.Lines) || (!e.raw.hot.hidden && !blank(linesText(ln.Lines))) {
					aboveChildren = append(aboveChildren, e.view)
				}
			}
		default:
			if e.view.Kind != "" {
				aboveChildren = append(aboveChildren, e.view)
			}
		}
	}
	if dialogNode, ok := s.ompTextDialogNodeLocked(); ok {
		editorChildren = []tern.Element{dialogNode}
	} else if len(editorChildren) == 0 && s.lastEditorView != nil {
		// When PiG replaces the dock editor with a composer-anchored model picker,
		// keep the last rendered composer visible in the editor slot (non-interactive
		// behind the modal picker) so Tern can anchor `.sf-picker.at-composer`
		// directly above `[data-role='omp.editor']` just like omp.
		for _, e := range s.dock {
			if sel, ok := e.node.(fe.Selector); ok && ompIsModelPicker(sel, e.tree) {
				editorChildren = append(editorChildren, *s.lastEditorView)
				break
			}
		}
	}
	slot := func(key string, children ...tern.Element) tern.Node {
		return tern.Node{Kind: tern.KindCol, Props: map[string]any{"key": key}, Children: children}
	}

	var activitySlot tern.Node
	if workingNode != nil || todoNode != nil {
		parts := make([]tern.Element, 0, 2)
		if workingNode != nil {
			parts = append(parts, tern.Node{
				Kind:     tern.KindCol,
				Props:    map[string]any{"key": "status", "role": "omp.hud.status"},
				Children: []tern.Element{*workingNode},
			})
		}
		if todoNode != nil {
			parts = append(parts, *todoNode)
		}
		activitySlot = tern.Node{
			Kind: tern.KindRow,
			Props: map[string]any{
				"key":   "activity",
				"role":  "omp.hud.activity",
				"align": "center",
				"gap":   "sm",
			},
			Children: parts,
		}
	} else {
		activitySlot = slot("activity")
	}

	dock := make(tern.Nodes, 0, 14)
	if s.hasTray {
		dock = append(dock, tern.Node{
			Kind: tern.KindRow,
			Props: map[string]any{
				"key":     "hud",
				"role":    "omp.hud",
				"justify": "end",
				"hidden":  true,
			},
		})
	} else if hudNode, ok := s.ompHudPillsNode(); ok {
		dock = append(dock, hudNode)
	}
	dock = append(dock,
		slot("btw"),
		slot("omfg"),
		slot("cleanse"),
		slot("errorBanner", errorBannerChildren...),
		slot("modelCycle"),
		slot("deferred"),
		slot("progressHud", s.ompJudgeHudNode(), s.ompDownloadsHudNode(), s.ompCompactionHudNode()),
		slot("above", aboveChildren...),
		activitySlot,
	)
	if s.hasTray {
		dock = append(dock, s.ompTrayNode())
	}
	dock = append(dock,
		slot("pending"),
		slot("editor", editorChildren...),
		slot("below", belowChildren...),
	)
	return tern.View{Main: tern.Nodes{}, Dock: dock, Layer: layer}
}

// setCols keeps the pane's width in cells and rebuilds overlays or an open
// tall-pane Agent Hub card when the narrow-sheet breakpoint is crossed.
func (s *session) setCols(cols int) bool {
	if cols == s.cols {
		return false
	}
	prevSize := s.ompAgentHubCardSizeLocked()
	s.cols = cols
	changed := false
	for _, e := range s.overlays {
		s.rebuild(e, e.node, true)
		changed = true
	}
	if s.ompRoles && s.agentHubUI != nil && s.agentHubUI.open && s.ompAgentHubUsesTallCardLocked() && prevSize != s.ompAgentHubCardSizeLocked() {
		s.dirty = true
		changed = true
	}
	return changed
}

// setRows keeps the pane's height in cells and marks the view dirty when an
// open Agent Hub crosses the tall-pane floating card threshold (60 rows).
func (s *session) setRows(rows int) bool {
	if rows == s.rows {
		return false
	}
	prevTall := s.ompAgentHubUsesTallCardLocked()
	s.rows = rows
	if s.ompRoles && s.agentHubUI != nil && s.agentHubUI.open && prevTall != s.ompAgentHubUsesTallCardLocked() {
		s.dirty = true
		return true
	}
	return false
}

// element describes a node's view, without handlers. clicks reports whether
// the elements of the node's view take clicks, as PiG's clicks on the node.
func (s *session) element(e *entry, clicks bool) tern.Element {
	var node string
	if clicks {
		node = e.id
	}
	switch n := e.node.(type) {
	case fe.Editor:
		if s.ompRoles {
			return s.ompComposerElement(e, n, clicks)
		}
		return ui.Editor{Common: ui.Common{Key: e.id}, Field: ui.Field{Placeholder: ui.T(n.Placeholder), Sendable: n.Sendable}}
	case fe.Working:
		if s.ompRoles {
			return s.ompWorkingElement(e.id, n, e.startedAt)
		}
		return workingElement(e.id, n)
	case fe.Footer:
		if s.ompRoles {
			return ompFooterElement(e.id, n, s.runCommand)
		}
		return footerElement(e.id, n, false, s.runCommand)
	case fe.Selector:
		if s.ompRoles {
			return s.ompPickerElement(e.id, n, e.tree)
		}
		return pickerElement(e.id, n, e.tree)
	case fe.Settings:
		if s.ompRoles {
			return ompPrefsElement(e.id, n, e.editing)
		}
		return prefsElement(e.id, n, e.editing)
	case fe.Overlay:
		var body tern.Element
		if validView(n.View, n.Lines) {
			body = s.viewElement("view", e.tid+".view", n.View, n.Lines, node)
		} else {
			s.dropViewRules(e.tid)
		}
		return overlayElement(e.id, n, s.cols, body)
	case fe.Lines:
		if validView(n.View, n.Lines) {
			return s.viewElement(e.id, e.tid, n.View, n.Lines, node)
		}
		s.dropViewRules(e.tid)
		text := linesText(n.Lines)
		return ui.Ansi{Common: ui.Common{Key: e.id, Hidden: blank(text)}, Text: text}
	}
	return ui.Ansi{Common: ui.Common{Key: e.id, Hidden: true}}
}

// runCommand runs one of PiG's slash commands from a click, through the
// path Enter takes (Env.Send), as if typed into an empty editor; the draft
// stays. While PiG works, only safe slash commands are allowed under ompRoles:
// PiG builtins (/model, /thinking) always, plus /context and /usage when
// running as a derived Piglet (ompDerived / Options.Omp).
func (s *session) runCommand(command string) {
	s.mu.Lock()
	allowWhileWorking := false
	if s.ompRoles {
		switch command {
		case "/model", "/thinking":
			allowWhileWorking = true
		case "/context", "/usage", "/jobs":
			allowWhileWorking = s.ompDerived
		}
	}
	ok := s.sendable() && (!s.progress || allowWhileWorking) && !s.closed && !s.fellBack
	s.mu.Unlock()
	if ok && s.env.Send != nil {
		s.env.Send(command)
	}
}

// handlers are a node's handlers, made once for its kind.
func (s *session) handlers(e *entry, node fe.Node) tern.Handlers {
	switch node.(type) {
	case fe.Editor:
		return s.editorHandlers(e)
	case fe.Selector:
		return s.pickerHandlers(e.id)
	case fe.Settings:
		return s.prefsHandlers(e.id)
	}
	return tern.Handlers{}
}

// queueLines queues a change of the dock lines' text and of whether they
// hide. Fresh lines' view holds them.
func (s *session) queueLines(e *entry, prev fe.Node, lines fe.Lines, fresh bool) {
	if validView(lines.View, lines.Lines) {
		// The view's elements hold the lines; a change renders them.
		return
	}
	if p, ok := prev.(fe.Lines); ok && !fresh && slices.Equal(p.Lines, lines.Lines) {
		return
	}
	text := linesText(lines.Lines)
	if fresh || (s.ompRoles && e.id != "dock.below" && blank(text)) {
		e.raw.text, e.raw.hot = text, hot{hidden: blank(text)}
		return
	}
	s.patchText(e.tid, e.raw.text, text)
	e.raw.text = text
	s.setProps(e.tid, "text", &e.raw.hot, hot{hidden: blank(text)})
}

// queueEditor queues the editor's text and cursor. PiG's editor owns them:
// keys still reach PiG on the pty and come back as new text and cursor.
func (s *session) queueEditor(e *entry, editor fe.Editor, fresh bool) {
	tid := s.editorInputID(e)
	if fresh {
		if editor.Text != "" {
			s.queue(tern.OpText(tid, "replace", editor.Text))
		}
	} else {
		s.patchText(tid, e.raw.text, editor.Text)
	}
	if fresh || editor.Cursor != e.raw.cursor {
		s.queue(tern.OpSet(tid, map[string]any{"cursor": editor.Cursor}))
	}
	e.raw.text, e.raw.cursor = editor.Text, editor.Cursor
	if s.ompRoles {
		nextGhost := s.ompPredictionSuffix(editor)
		if fresh {
			// Fresh view already carries Field.Ghost; record it so subsequent
			// updates only send a raw op when it changes.
			e.raw.ghost = nextGhost
		} else if nextGhost != e.raw.ghost {
			if nextGhost == "" {
				s.queue(tern.OpSet(tid, map[string]any{"ghost": nil}))
			} else {
				s.queue(tern.OpSet(tid, map[string]any{"ghost": nextGhost}))
			}
			e.raw.ghost = nextGhost
		}
		if !fresh {
			s.syncOmpPredictionBarLocked(editor)
		}
	}
}

// editorHandlers turn Tern's native editing, undo key and sends on the
// editor into PiG's editor actions. An edit computed against other text than
// the editor's is dropped. A click that asks for the keys gets them back,
// since the editor is the only field.
func (s *session) editorHandlers(e *entry) tern.Handlers {
	return tern.Handlers{
		OnEdit: func(ev *tern.Edit) {
			s.mu.Lock()
			current := s.hasEditor && ev.Len == utf16Len(s.editor.Text)
			s.mu.Unlock()
			if current && s.env.Edit != nil {
				s.env.Edit(fe.Edit{From: ev.From, To: ev.To, Text: ev.Text, Cursor: ev.Cursor, Len: ev.Len})
			}
		},
		OnUndo: func(*tern.Undo) {
			if s.env.Undo != nil {
				s.env.Undo()
			}
		},
		OnSend: func(ev *tern.Send) {
			if s.env.Send != nil {
				s.env.Send(ev.Text)
			}
		},
		OnFocus: func(*tern.Focus) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.queue(tern.OpFocus(s.editorInputID(e)))
			_ = s.flushLocked()
		},
	}
}
