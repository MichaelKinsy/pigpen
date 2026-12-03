package frontend

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// Native Tern 0.9.37 `omp.tray` (agents/jobs cards docked above the composer).
//
// Upstream: packages/coding-agent/src/modes/tray.ts (omp v19.1.1).
// Activated only when Tern advertises the `"tray"` surface feature in its
// hello reply or subsequent `*tern.Features` event (`s.hasTray`). When
// `"tray"` is absent (older Tern builds or `agents_tray: false` in Tern's
// settings), oh-my-pig falls back to `ompHudPillsNode()` (`omp.hud`).
//
// Dock placement (matching omp's nativeDock):
//   - When `s.hasTray` is true, `omp.hud` is emitted as a hidden placeholder
//     (`row[omp.hud]{justify:"end", hidden:true}`) and `col[omp.tray]` sits in
//     its dedicated slot directly before `pending`/`editor`.
//   - When no cards are visible, `col[omp.tray]` carries `hidden: true`.
//   - When at least one card is visible, `col[omp.tray]` carries:
//       - `main`: `"idle"` or `"working"` (from `s.progress`)
//       - `quiet`: `true` when no card is running/queued/failed
//       - `peek`: currently peeked ref (if any)

const (
	termFeatureTray = "tray"
	ompTrayMaxCards = 48
	ompTrayMaxLines = 2
	ompTrayDoneMax  = 50
)

type ompTrayState struct {
	peekRef   string
	dismissed map[string]bool
}

func (s *session) ensureTrayStateLocked() *ompTrayState {
	if s.trayUI == nil {
		s.trayUI = &ompTrayState{
			dismissed: make(map[string]bool),
		}
	}
	if s.trayUI.dismissed == nil {
		s.trayUI.dismissed = make(map[string]bool)
	}
	return s.trayUI
}

// ompTrayStatus maps AgentHubItem.Status to omp.tray's status vocabulary
// ("running" | "done" | "failed" | "stopped").
func ompTrayAgentStatus(status string) string {
	switch status {
	case "running":
		return "running"
	case "aborted":
		return "stopped"
	case "failed", "error":
		return "failed"
	default:
		return "done"
	}
}

func ompTrayJobStatus(status string) string {
	switch status {
	case "running":
		return "running"
	case "failed", "error":
		return "failed"
	case "cancelled", "aborted":
		return "stopped"
	default:
		return "done"
	}
}

func ompTrayTone(status string) string {
	switch status {
	case "running":
		return "accent"
	case "done":
		return "success"
	case "failed":
		return "error"
	default:
		return "muted"
	}
}

func ompTrayDotNode(status string) tern.Element {
	span := map[string]any{"t": "\u25cf", "s": ompTrayTone(status)}
	if status == "running" {
		span["fx"] = "pulse"
	}
	return tern.Node{
		Kind: tern.KindText,
		Props: map[string]any{
			"key":   "dot",
			"role":  "omp.tray.dot",
			"spans": []any{span},
			"wrap":  "none",
		},
	}
}

func ompTrayTimeNode(ageMs int64, running bool) tern.Element {
	if ageMs < 0 {
		ageMs = 0
	}
	p := map[string]any{
		"key":    "time",
		"role":   "omp.tray.time",
		"age":    ageMs,
		"format": "short",
	}
	if !running {
		p["stopped"] = ageMs
	}
	return tern.Node{Kind: tern.KindElapsed, Props: p}
}

func ompTrayAgentModelText(a AgentHubItem) string {
	model := strings.TrimSpace(a.Model)
	if idx := strings.LastIndex(model, "/"); idx >= 0 && idx+1 < len(model) {
		model = model[idx+1:]
	}
	level := strings.TrimSpace(a.ThinkingLevel)
	if level != "" && level != "off" && level != "inherit" {
		if model != "" {
			return model + " \u00b7 " + level
		}
		return level
	}
	return model
}

func ompTrayAgentStatsText(a AgentHubItem) string {
	if a.ContextWindow > 0 && a.ContextTokens > 0 {
		pct := int((float64(a.ContextTokens) / float64(a.ContextWindow) * 100) + 0.5)
		return fmt.Sprintf("%d%%", pct)
	}
	if a.Tokens > 0 {
		return ompFormatNumber(a.Tokens) + " tok"
	}
	return ""
}

func ompTrayAgentDoingText(a AgentHubItem, status string) string {
	act := oneLineTrim(a.Activity, 120)
	if status == "running" {
		if act != "" {
			return act
		}
		return "Thinking"
	}
	if act != "" {
		return act
	}
	if task := oneLineTrim(a.Task, 120); task != "" {
		return task
	}
	switch status {
	case "failed":
		return "Failed"
	case "stopped":
		return "Stopped"
	default:
		return "Done"
	}
}

func ompTrayAgentCardNode(a AgentHubItem, nowMs int64) tern.Node {
	status := ompTrayAgentStatus(a.Status)
	running := status == "running"
	name := strings.TrimSpace(a.ID)
	if name == "" {
		name = strings.TrimSpace(a.DisplayName)
	}
	doing := ompTrayAgentDoingText(a, status)
	modelText := ompTrayAgentModelText(a)
	statsText := ompTrayAgentStatsText(a)

	ageMs := a.DurationMs
	if running {
		if ageMs > 0 {
			if a.LastActiveMs > 0 && nowMs > a.LastActiveMs {
				ageMs += nowMs - a.LastActiveMs
			}
		} else if a.StartedAtMs > 0 && nowMs > a.StartedAtMs {
			ageMs = nowMs - a.StartedAtMs
		}
	}
	if ageMs < 0 {
		ageMs = 0
	}

	acted := a.LastActiveMs
	if acted <= 0 {
		acted = a.StartedAtMs
	}
	if acted <= 0 {
		acted = a.CreatedAtMs
	}

	headChildren := []tern.Element{
		ompTrayDotNode(status),
		tern.Node{
			Kind: tern.KindText,
			Props: map[string]any{
				"key":      "name",
				"role":     "omp.tray.name",
				"text":     name,
				"wrap":     "none",
				"truncate": "end",
				"grow":     1,
			},
		},
		ompTrayTimeNode(ageMs, running),
	}
	if running {
		headChildren = append(headChildren, tern.Node{
			Kind: tern.KindRow,
			Props: map[string]any{
				"key":   "tools",
				"role":  "omp.tray.tools",
				"align": "center",
			},
			Children: []tern.Element{
				tern.Node{
					Kind: tern.KindText,
					Props: map[string]any{
						"key": "count",
						"spans": []any{
							map[string]any{"t": "/", "s": "dim"},
							map[string]any{"t": strconv.Itoa(a.Tools)},
						},
						"wrap": "none",
					},
				},
				tern.Node{
					Kind: tern.KindIcon,
					Props: map[string]any{
						"key":  "icon",
						"name": "gear",
						"tone": "muted",
					},
				},
			},
		})
	}
	head := tern.Node{
		Kind: tern.KindRow,
		Props: map[string]any{
			"key":   "head",
			"role":  "omp.tray.head",
			"gap":   "xs",
			"align": "center",
		},
		Children: headChildren,
	}

	doingProps := map[string]any{
		"key":      "doing",
		"role":     "omp.tray.doing",
		"spans":    []any{map[string]any{"t": doing}},
		"wrap":     "none",
		"truncate": "end",
	}
	if status == "failed" {
		doingProps["tone"] = "error"
	}
	doingNode := tern.Node{Kind: tern.KindText, Props: doingProps}

	metaChildren := make([]tern.Element, 0, 2)
	if modelText != "" {
		metaChildren = append(metaChildren, tern.Node{
			Kind: tern.KindText,
			Props: map[string]any{
				"key":      "model",
				"role":     "omp.tray.model",
				"text":     modelText,
				"wrap":     "none",
				"truncate": "end",
				"grow":     1,
				"shrink":   1,
			},
		})
	}
	if statsText != "" {
		metaChildren = append(metaChildren, tern.Node{
			Kind: tern.KindText,
			Props: map[string]any{
				"key":  "stats",
				"role": "omp.tray.stats",
				"text": statsText,
				"wrap": "none",
			},
		})
	}
	meta := tern.Node{
		Kind: tern.KindRow,
		Props: map[string]any{
			"key":   "meta",
			"role":  "omp.tray.meta",
			"gap":   "sm",
			"align": "center",
		},
		Children: metaChildren,
	}

	agentType := strings.TrimSpace(a.AgentType)
	if agentType == "" {
		agentType = "task"
	}
	ariaParts := []string{name, agentType, status, doing}
	if running {
		ariaParts = append(ariaParts, fmt.Sprintf("%d tools", a.Tools))
	}
	cardProps := map[string]any{
		"key":    "agent." + a.ID,
		"role":   "omp.tray.card",
		"item":   "agent",
		"ref":    a.ID,
		"status": status,
		"tone":   ompTrayTone(status),
		"aria":   strings.Join(ariaParts, ", "),
	}
	if acted > 0 {
		cardProps["acted"] = acted
	}
	return tern.Node{
		Kind:     tern.KindCol,
		Props:    cardProps,
		Children: []tern.Element{head, doingNode, meta},
	}
}

func ompTrayJobCardNode(job JobHudItem, nowMs int64) tern.Node {
	status := ompTrayJobStatus(job.Status)
	running := status == "running"
	name := oneLineTrim(job.Label, 80)
	if name == "" {
		name = job.ID
	}
	ageMs := int64(0)
	if job.StartedMs > 0 && nowMs > job.StartedMs {
		ageMs = nowMs - job.StartedMs
	}
	head := tern.Node{
		Kind: tern.KindRow,
		Props: map[string]any{
			"key":   "head",
			"role":  "omp.tray.head",
			"gap":   "xs",
			"align": "center",
		},
		Children: []tern.Element{
			ompTrayDotNode(status),
			tern.Node{
				Kind: tern.KindText,
				Props: map[string]any{
					"key":      "name",
					"role":     "omp.tray.name",
					"text":     name,
					"wrap":     "none",
					"truncate": "end",
					"grow":     1,
				},
			},
			tern.Node{
				Kind: tern.KindText,
				Props: map[string]any{
					"key":  "id",
					"role": "omp.tray.id",
					"text": job.ID,
					"wrap": "none",
				},
			},
			ompTrayTimeNode(ageMs, running),
		},
	}

	outText := oneLineTrim(job.Summary, 160)
	if outText == "" {
		outText = oneLineTrim(job.GlanceText, 160)
	}
	outProps := map[string]any{
		"key":  "out",
		"role": "omp.tray.out",
		"text": outText,
		"wrap": "none",
	}
	if status == "failed" {
		outProps["tone"] = "error"
	}
	outNode := tern.Node{Kind: tern.KindText, Props: outProps}

	aria := fmt.Sprintf("%s, %s", name, status)
	if outText != "" {
		aria += ", " + outText
	}
	return tern.Node{
		Kind: tern.KindCol,
		Props: map[string]any{
			"key":    "job." + job.ID,
			"role":   "omp.tray.card",
			"item":   "job",
			"ref":    job.ID,
			"status": status,
			"tone":   ompTrayTone(status),
			"aria":   aria,
		},
		Children: []tern.Element{head, outNode},
	}
}

func (s *session) ompTrayPeekNodeLocked(ref string) (tern.Node, bool) {
	if ref == "" {
		return tern.Node{}, false
	}
	if a := s.findAgentHubItemLocked(ref); a != nil {
		status := ompTrayAgentStatus(a.Status)
		running := status == "running"
		name := strings.TrimSpace(a.ID)
		if name == "" {
			name = strings.TrimSpace(a.DisplayName)
		}
		metaParts := make([]string, 0, 4)
		if a.AgentType != "" {
			metaParts = append(metaParts, a.AgentType)
		}
		if m := ompTrayAgentModelText(*a); m != "" {
			metaParts = append(metaParts, m)
		}
		if a.Tools > 0 {
			noun := "tools"
			if a.Tools == 1 {
				noun = "tool"
			}
			metaParts = append(metaParts, fmt.Sprintf("%d %s", a.Tools, noun))
		}
		if st := ompTrayAgentStatsText(*a); st != "" {
			metaParts = append(metaParts, st)
		}

		btnChildren := make([]tern.Element, 0, 3)
		btnChildren = append(btnChildren, buildNode(ui.Button{
			Common: ui.Common{
				Key:     "open",
				Actions: &ui.Actions{Click: "tray.open=" + a.ID},
			},
			Text: "Open",
			Size: ui.SizeSM,
		}))
		if running {
			btnChildren = append(btnChildren, buildNode(ui.Button{
				Common: ui.Common{
					Key:     "stop",
					Tone:    ui.ToneError,
					Actions: &ui.Actions{Click: "tray.stop=" + a.ID},
				},
				Text: "Stop",
				Size: ui.SizeSM,
			}))
		} else {
			btnChildren = append(btnChildren, buildNode(ui.Button{
				Common: ui.Common{
					Key:     "dismiss",
					Actions: &ui.Actions{Click: "tray.dismiss=" + a.ID},
				},
				Text: "Dismiss",
				Size: ui.SizeSM,
			}))
		}
		btnChildren = append(btnChildren, buildNode(ui.Button{
			Common: ui.Common{
				Key:     "close",
				Aria:    "Close",
				Title:   "Close",
				Actions: &ui.Actions{Click: "tray.peek="},
			},
			Icon: ui.IconName("x"),
			Size: ui.SizeSM,
		}))

		headChildren := []tern.Element{
			ompTrayDotNode(status),
			tern.Node{
				Kind: tern.KindText,
				Props: map[string]any{
					"key":      "name",
					"role":     "omp.tray.name",
					"text":     name,
					"wrap":     "none",
					"truncate": "end",
				},
			},
		}
		if len(metaParts) > 0 {
			headChildren = append(headChildren, tern.Node{
				Kind: tern.KindText,
				Props: map[string]any{
					"key":      "meta",
					"role":     "omp.tray.peek.meta",
					"spans":    []any{map[string]any{"t": strings.Join(metaParts, " \u00b7 "), "s": "dim"}},
					"wrap":     "none",
					"truncate": "end",
					"grow":     1,
					"shrink":   1,
				},
			})
		}
		headChildren = append(headChildren, btnChildren...)

		peekChildren := []tern.Element{
			tern.Node{
				Kind: tern.KindRow,
				Props: map[string]any{
					"key":   "head",
					"role":  "omp.tray.peek.head",
					"gap":   "xs",
					"align": "center",
				},
				Children: headChildren,
			},
		}
		if task := oneLineTrim(a.Task, 180); task != "" {
			peekChildren = append(peekChildren, tern.Node{
				Kind: tern.KindText,
				Props: map[string]any{
					"key":      "task",
					"role":     "omp.tray.peek.task",
					"spans":    []any{map[string]any{"t": task, "s": "muted"}},
					"wrap":     "none",
					"truncate": "end",
				},
			})
		}
		return tern.Node{
			Kind: tern.KindCol,
			Props: map[string]any{
				"key":  "peek",
				"role": "omp.tray.peek",
			},
			Children: peekChildren,
		}, true
	}
	return tern.Node{}, false
}

// ompTrayNode builds Tern 0.9.37's `col[omp.tray]` dock slot when `s.hasTray`
// is true. Returns a hidden `col[omp.tray]` when no subagents/jobs are active
// or retained in the tray.
func (s *session) ompTrayNode() tern.Node {
	nowMs := s.now().UnixMilli()
	var dismissed map[string]bool
	peekRef := ""
	if s.trayUI != nil {
		dismissed = s.trayUI.dismissed
		peekRef = s.trayUI.peekRef
	}

	// Collect non-dismissed subagents ordered by creation time.
	agents := make([]AgentHubItem, 0, len(s.agentHub.Agents))
	for _, a := range s.agentHub.Agents {
		if a.ID == "" {
			continue
		}
		status := ompTrayAgentStatus(a.Status)
		if status != "running" && dismissed["agent:"+a.ID] {
			continue
		}
		agents = append(agents, a)
	}
	sort.SliceStable(agents, func(i, j int) bool {
		if agents[i].CreatedAtMs != agents[j].CreatedAtMs {
			return agents[i].CreatedAtMs < agents[j].CreatedAtMs
		}
		return agents[i].ID < agents[j].ID
	})
	if len(agents) > ompTrayMaxCards {
		agents = agents[len(agents)-ompTrayMaxCards:]
	}

	// Collect running non-agent jobs.
	jobs := make([]JobHudItem, 0, len(s.progressHud.Jobs))
	for _, j := range s.progressHud.Jobs {
		if j.ID == "" {
			continue
		}
		status := ompTrayJobStatus(j.Status)
		if status != "running" && dismissed["job:"+j.ID] {
			continue
		}
		jobs = append(jobs, j)
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].StartedMs != jobs[j].StartedMs {
			return jobs[i].StartedMs < jobs[j].StartedMs
		}
		return jobs[i].ID < jobs[j].ID
	})

	children := make([]tern.Element, 0, len(agents)+len(jobs)+1)
	quiet := true
	for _, a := range agents {
		st := ompTrayAgentStatus(a.Status)
		if st == "running" || st == "failed" {
			quiet = false
		}
		children = append(children, ompTrayAgentCardNode(a, nowMs))
	}
	for _, j := range jobs {
		st := ompTrayJobStatus(j.Status)
		if st == "running" || st == "failed" {
			quiet = false
		}
		children = append(children, ompTrayJobCardNode(j, nowMs))
	}

	props := map[string]any{
		"key":  "tray",
		"role": "omp.tray",
	}
	if len(children) == 0 {
		props["hidden"] = true
		return tern.Node{Kind: tern.KindCol, Props: props}
	}

	mainState := "idle"
	if s.progress {
		mainState = "working"
	}
	props["main"] = mainState
	if quiet {
		props["quiet"] = true
	}
	if peekRef != "" {
		if peekNode, ok := s.ompTrayPeekNodeLocked(peekRef); ok {
			props["peek"] = peekRef
			children = append(children, peekNode)
		}
	}

	return tern.Node{
		Kind:     tern.KindCol,
		Props:    props,
		Children: children,
	}
}

// handleOmpTrayAction handles Tern 0.9.37's tray actions:
// `tray.peek`, `tray.open`, `tray.stop`, `tray.dismiss`, and `jobs.open`.
func (s *session) handleOmpTrayAction(act *tern.Action) bool {
	if act == nil || !s.ompRoles {
		return false
	}
	name := act.Act
	val, _ := act.Value.(string)
	if idx := strings.IndexByte(name, '='); idx >= 0 {
		if val == "" {
			val = name[idx+1:]
		}
		name = name[:idx]
	}
	switch name {
	case "tray.peek":
		s.mu.Lock()
		st := s.ensureTrayStateLocked()
		st.peekRef = strings.TrimSpace(val)
		s.dirty = true
		_ = s.flushLocked()
		s.mu.Unlock()
		return true
	case "tray.open":
		ref := strings.TrimSpace(val)
		if ref == "" {
			return true
		}
		s.mu.Lock()
		if s.trayUI != nil {
			s.trayUI.peekRef = ""
		}
		isAgent := s.findAgentHubItemLocked(ref) != nil
		s.mu.Unlock()
		if isAgent {
			s.openAgentHubForAgent(ref)
		} else {
			s.runCommand("/jobs")
		}
		return true
	case "tray.stop":
		ref := strings.TrimSpace(val)
		if ref == "" {
			return true
		}
		s.mu.Lock()
		killFn := s.killAgentFn
		isAgent := s.findAgentHubItemLocked(ref) != nil
		s.mu.Unlock()
		if isAgent && killFn != nil {
			go func() {
				_, _ = killFn(ref)
			}()
		} else {
			s.runCommand("/jobs")
		}
		return true
	case "tray.dismiss":
		ref := strings.TrimSpace(val)
		if ref == "" {
			return true
		}
		s.mu.Lock()
		st := s.ensureTrayStateLocked()
		if s.findAgentHubItemLocked(ref) != nil {
			st.dismissed["agent:"+ref] = true
		} else {
			st.dismissed["job:"+ref] = true
		}
		if st.peekRef == ref {
			st.peekRef = ""
		}
		s.dirty = true
		_ = s.flushLocked()
		s.mu.Unlock()
		return true
	case "jobs.open":
		s.runCommand("/jobs")
		return true
	default:
		return false
	}
}

// openAgentHubForAgent opens the Agent Hub focused directly on agentID (used by
// clicking Open on a tray card).
func (s *session) openAgentHubForAgent(agentID string) {
	s.openAgentHub()
	s.mu.Lock()
	if s.agentHubUI != nil && s.agentHubUI.open && agentID != "" {
		s.agentHubUI.tab = "agents"
		s.agentHubUI.scope = "all"
		s.agentHubUI.selectedID = agentID
		s.dirty = true
		_ = s.flushLocked()
	}
	s.mu.Unlock()
}
