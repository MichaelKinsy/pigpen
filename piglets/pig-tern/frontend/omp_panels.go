package frontend

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// PanelKind identifies which native Tern overlay sheet to show.
type PanelKind string

const (
	PanelContext    PanelKind = "context"
	PanelUsage      PanelKind = "usage"
	PanelJobs       PanelKind = "jobs"
	PanelPause      PanelKind = "pause"
	PanelBtwHistory PanelKind = "btw-history"
	PanelPlanReview PanelKind = "plan-review"
)

// ContextCategoryData is one category row in `/context`.
type ContextCategoryData struct {
	ID     string
	Label  string
	Tokens int
	Color  string
}

// ContextPanelData carries the breakdown for the native `/context` sheet.
type ContextPanelData struct {
	ModelName       string
	ContextWindow   int
	UsedTokens      int
	FreeTokens      int
	AutoCompactBuf  int
	ThresholdTokens int
	Categories      []ContextCategoryData
}

// UsagePanelData carries session token and cost metrics for the native `/usage` sheet.
type UsagePanelData struct {
	ModelName        string
	Provider         string
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	TotalTokens      int
	Cost             float64
	UsingSub         bool
	Turns            int
	SubagentCost     float64
	AdvisorCost      float64
}

// JobPanelItem describes one background job in the native `/jobs` sheet.
type JobPanelItem struct {
	ID        string
	Kind      string
	Label     string
	Status    string
	StartedMs int64
	Output    string
	Result    string
}

// JobsPanelData carries the live snapshot loader and cancel callback for `/jobs`.
type JobsPanelData struct {
	Load   func() []JobPanelItem
	Cancel func(id string) bool
}

// PausePanelData carries hold metadata for the native `/pause` sheet.
type PausePanelData struct {
	SessionName string
	StartedAtMs int64
	Summary     string
}

// BtwHistoryItem is one side-question record for the native `/btw` history sheet.
type BtwHistoryItem struct {
	ID          string
	Question    string
	Answer      string
	CreatedAtMs int64
}

// BtwHistoryPanelData carries records for the native `/btw` history sheet.
type BtwHistoryPanelData struct {
	Items []BtwHistoryItem
}

// PlanReviewPanelData carries the plan document and choices for `/plan-review`.
type PlanReviewPanelData struct {
	Title    string
	FilePath string
	Content  string
	Options  []string
}

// PanelRequest describes one native Tern overlay sheet request.
type PanelRequest struct {
	Kind       PanelKind
	Context    *ContextPanelData
	Usage      *UsagePanelData
	Jobs       *JobsPanelData
	Pause      *PausePanelData
	BtwHistory *BtwHistoryPanelData
	PlanReview *PlanReviewPanelData
}

// PanelResult reports how the user dismissed or acted in a native Tern panel.
type PanelResult struct {
	Action string // "close" | "resume" | "choice"
	Choice string
}

type ompPanelOutcome struct {
	res     PanelResult
	handled bool
}

type ompPlanSection struct {
	Heading string
	Depth   int
	Body    string
}

// ompPanelState holds one active native Tern overlay sheet (/context, /usage,
// /jobs, /pause, /btw-history, /plan-review). Guarded by session.mu.
type ompPanelState struct {
	req        PanelRequest
	done       chan ompPanelOutcome
	settled    bool
	keyDecoder tern.KeyDecoder

	// /usage view tab: "overview" | "detail"
	usageTab string

	// /jobs state
	jobs           []JobPanelItem
	selectedJobID  string
	jobsRefreshTmr *time.Timer

	// /btw-history state
	selectedBtwID string
	btwCopiedID   string

	// /plan-review state
	planSections    []ompPlanSection
	planFocus       string // "actions" | "toc" | "body"
	planTocIdx      int
	planOptionIdx   int
	planCopied      bool
	planJumpSection int
	planJumpSeq     int
}

const ompPanelLayerKey = "omp-panel"

// runPanel presents req as a native Tern modal overlay sheet in `layer` and
// blocks until the user dismisses or chooses an action (or the session closes).
func (s *session) runPanel(req PanelRequest) (PanelResult, bool) {
	s.mu.Lock()
	if !s.ompRoles || s.closed || s.fellBack || !s.live || s.sf == nil || s.panel != nil || s.textDialog != nil || s.hasBlockingLayerLocked() {
		s.mu.Unlock()
		return PanelResult{}, false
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

	st := &ompPanelState{
		req:       req,
		done:      make(chan ompPanelOutcome, 1),
		usageTab:  "overview",
		planFocus: "actions",
	}
	switch req.Kind {
	case PanelJobs:
		if req.Jobs != nil && req.Jobs.Load != nil {
			st.jobs = req.Jobs.Load()
			if len(st.jobs) > 0 {
				st.selectedJobID = st.jobs[0].ID
			}
		}
		st.jobsRefreshTmr = time.AfterFunc(time.Second, func() {
			s.refreshJobsPanel(st)
		})
	case PanelBtwHistory:
		if req.BtwHistory != nil && len(req.BtwHistory.Items) > 0 {
			st.selectedBtwID = req.BtwHistory.Items[0].ID
		}
	case PanelPlanReview:
		if req.PlanReview != nil {
			st.planSections = parsePlanMarkdownSections(req.PlanReview.Content)
		}
	}

	s.panel = st
	s.dirty = true
	s.queue(tern.OpFocus(""))
	_ = s.flushLocked()
	if req.Kind == PanelPause {
		s.emitBlockedProgramStatusLocked("question", "Paused")
	} else if req.Kind == PanelPlanReview && req.PlanReview != nil {
		s.emitBlockedProgramStatusLocked("question", "Plan review: "+req.PlanReview.Title)
	}
	s.mu.Unlock()

	out := <-st.done
	return out.res, out.handled
}

func (s *session) refreshJobsPanel(st *ompPanelState) {
	s.mu.Lock()
	if s.panel != st || st.settled || s.closed || s.fellBack || st.req.Jobs == nil || st.req.Jobs.Load == nil {
		s.mu.Unlock()
		return
	}
	load := st.req.Jobs.Load
	s.mu.Unlock()

	next := load()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.panel != st || st.settled || s.closed || s.fellBack {
		return
	}
	st.jobs = next
	if len(st.jobs) == 0 {
		st.selectedJobID = ""
	} else {
		found := false
		for _, j := range st.jobs {
			if j.ID == st.selectedJobID {
				found = true
				break
			}
		}
		if !found {
			st.selectedJobID = st.jobs[0].ID
		}
	}
	s.dirty = true
	_ = s.flushLocked()
	st.jobsRefreshTmr = time.AfterFunc(time.Second, func() {
		s.refreshJobsPanel(st)
	})
}

func (s *session) settlePanelLocked(st *ompPanelState, res PanelResult, handled bool) {
	if st == nil || st.settled {
		return
	}
	st.settled = true
	if st.jobsRefreshTmr != nil {
		st.jobsRefreshTmr.Stop()
		st.jobsRefreshTmr = nil
	}
	wasBlocked := st.req.Kind == PanelPause || st.req.Kind == PanelPlanReview
	if s.panel == st {
		s.panel = nil
		s.dropPending("layer." + ompPanelLayerKey)
		s.dirty = true
		if !s.closed && !s.fellBack {
			if s.hasEditor && !s.hasBlockingLayerLocked() && s.textDialog == nil && (s.agentHubUI == nil || !s.agentHubUI.open) {
				s.queue(tern.OpFocus(s.editorInputID(nil)))
			} else {
				s.queue(tern.OpFocus(""))
			}
			_ = s.flushLocked()
			if wasBlocked {
				s.restoreProgramStatusLocked()
			}
		}
	}
	st.done <- ompPanelOutcome{res: res, handled: handled}
}

func (s *session) cancelActivePanelLocked(handled bool) {
	if s.panel != nil {
		s.settlePanelLocked(s.panel, PanelResult{Action: "close"}, handled)
	}
}

func (s *session) ompPanelLayerNodeLocked() (tern.Node, bool) {
	st := s.panel
	if st == nil || st.settled {
		return tern.Node{}, false
	}
	switch st.req.Kind {
	case PanelContext:
		return s.ompContextPanelNodeLocked(st), true
	case PanelUsage:
		return s.ompUsagePanelNodeLocked(st), true
	case PanelJobs:
		return s.ompJobsPanelNodeLocked(st), true
	case PanelPause:
		return s.ompPausePanelNodeLocked(st), true
	case PanelBtwHistory:
		return s.ompBtwHistoryPanelNodeLocked(st), true
	case PanelPlanReview:
		return s.ompPlanReviewPanelNodeLocked(st), true
	default:
		return tern.Node{}, false
	}
}

// -----------------------------------------------------------------------------
// 1. /context -> overlay[omp.overlay.report] > col[omp.report.body] > col[omp.context]
// upstream: packages/tui/src/status-line/context-usage.ts:753-926 + overlays/report-panel.ts:76-144
// -----------------------------------------------------------------------------

func (s *session) ompContextPanelNodeLocked(st *ompPanelState) tern.Node {
	data := st.req.Context
	var head ui.Rich
	if data == nil || data.ContextWindow <= 0 {
		head = ui.Spans(ui.Span{T: "Context usage", S: "strong"})
	} else {
		modelName := strings.TrimSpace(data.ModelName)
		if modelName == "" {
			modelName = "no model"
		}
		head = ui.Spans(
			ui.Span{T: "Context", S: "strong"},
			ui.Span{T: " · " + modelName, S: "muted"},
		)
	}

	var bodyChild tern.Element
	if data == nil || data.ContextWindow <= 0 {
		bodyChild = ui.Text{
			Common: ui.Common{Key: "empty"},
			Spans:  []ui.Span{{T: "Context usage is unavailable: no model is selected for this session.", S: "muted"}},
			Wrap:   ui.WrapWord,
		}
	} else {
		win := data.ContextWindow
		used := data.UsedTokens
		if used > win {
			used = win
		}
		free := data.FreeTokens
		if free < 0 {
			free = 0
		}
		usedFrac := math.Min(1, float64(used)/float64(win))
		room := fmt.Sprintf("%s free", ompFormatNumber(free))
		if data.ThresholdTokens > 0 {
			if used >= data.ThresholdTokens {
				room = fmt.Sprintf("Past auto-compaction at %s", ompContextPct(data.ThresholdTokens, win, 0))
			} else {
				room = fmt.Sprintf("%s left before auto-compaction at %s",
					ompFormatNumber(data.ThresholdTokens-used), ompContextPct(data.ThresholdTokens, win, 0))
			}
		}

		summary := ui.Row{
			Common: ui.Common{Key: "summary", Role: "omp.context.summary"},
			Align:  ui.AlignBaseline,
			Wrap:   true,
			Children: []tern.Element{
				ui.Text{
					Common: ui.Common{Key: "used", Role: "omp.context.used", Grow: 1},
					Spans: []ui.Span{
						{T: ompFormatNumber(used), S: "strong"},
						{T: fmt.Sprintf(" of %s tokens · %s", ompFormatNumber(win), ompContextPct(used, win, 0)), S: "dim"},
					},
					Wrap: ui.WrapNone,
				},
				ui.Text{
					Common: ui.Common{Key: "room", Role: "omp.context.room"},
					Text:   room,
					Wrap:   ui.WrapNone,
				},
			},
		}

		parts := make([]ui.Part, 0, len(data.Categories)+2)
		for _, cat := range data.Categories {
			if cat.Tokens <= 0 {
				continue
			}
			parts = append(parts, ui.Part{
				Value: float64(cat.Tokens) / float64(win),
				Token: cat.Color,
				Label: fmt.Sprintf("%s · %s tokens (%s)", cat.Label, ompFormatNumber(cat.Tokens), ompContextPct(cat.Tokens, win, 1)),
			})
		}
		parts = append(parts, ui.Part{
			Value: float64(free) / float64(win),
			Token: "track",
			Label: fmt.Sprintf("Free space · %s tokens (%s)", ompFormatNumber(free), ompContextPct(free, win, 1)),
		})
		if data.AutoCompactBuf > 0 {
			parts = append(parts, ui.Part{
				Value: float64(data.AutoCompactBuf) / float64(win),
				Token: "warning",
				Hatch: true,
				Label: fmt.Sprintf("Autocompact buffer · %s tokens (%s)", ompFormatNumber(data.AutoCompactBuf), ompContextPct(data.AutoCompactBuf, win, 1)),
			})
		}

		var marks []ui.MeterMark
		if data.ThresholdTokens > 0 && data.ThresholdTokens < win {
			marks = append(marks, ui.MeterMark{
				At:    float64(data.ThresholdTokens) / float64(win),
				Tone:  ui.ToneWarning,
				Title: fmt.Sprintf("Auto-compaction at %s · %s tokens", ompContextPct(data.ThresholdTokens, win, 0), ompFormatNumber(data.ThresholdTokens)),
			})
		}
		bar := ui.Meter{
			Common: ui.Common{Key: "bar", Aria: "Context usage by category"},
			Value:  &usedFrac,
			Style:  ui.MeterBar,
			Size:   ui.SizeLG,
			Parts:  parts,
			Marks:  marks,
		}

		rows := make([]tern.Element, 0, len(data.Categories)+2)
		for _, cat := range data.Categories {
			rows = append(rows, ompContextShareRow(cat.ID, "omp.context.cat", ui.Span{T: "■", S: cat.Color}, cat.Label, cat.Tokens, win))
		}
		rows = append(rows, ompContextShareRow("free", "omp.context.cat.free", ui.Span{T: "□", S: "dim"}, "Free space", free, win))
		if data.AutoCompactBuf > 0 {
			rows = append(rows, ompContextShareRow("buffer", "omp.context.cat.buffer", ui.Span{T: "▨", S: "warning"}, "Autocompact buffer", data.AutoCompactBuf, win))
		}

		bodyChild = ui.Col{
			Common: ui.Common{Key: "context", Role: "omp.context"},
			Children: []tern.Element{
				summary,
				bar,
				ui.Col{
					Common:   ui.Common{Key: "cats", Role: "omp.context.cats"},
					Children: rows,
				},
			},
		}
	}

	closeBtn := s.ompActionButton("Close", "close", "escape", "", "Close  "+formatDialogTooltipKey("escape"), func() {
		s.mu.Lock()
		s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		s.mu.Unlock()
	})
	overlay := ui.Overlay{
		Common: ui.Common{Key: ompPanelLayerKey, Role: "omp.overlay.report"},
		Size:   ui.SizeLG,
		Anchor: ui.AnchorCenter,
		Modal:  true,
		Head:   head,
		Children: []tern.Element{
			ui.Col{
				Common: ui.Common{Key: "wrap"},
				Gap:    ui.GapMD,
				Children: []tern.Element{
					ui.Col{
						Common:   ui.Common{Key: "body", Role: "omp.report.body"},
						Children: []tern.Element{bodyChild},
					},
					ui.Row{
						Common:   ui.Common{Key: "actions", Role: "omp.actions"},
						Gap:      ui.GapSM,
						Align:    ui.AlignCenter,
						Children: []tern.Element{ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}}, closeBtn},
					},
				},
			},
		},
	}
	return buildNode(overlay)
}

func ompContextShareRow(key, role string, swatch ui.Span, label string, tokens, window int) tern.Element {
	return ui.Row{
		Common: ui.Common{
			Key:   key,
			Role:  role,
			Title: fmt.Sprintf("%s · %s tokens", label, formatCommaIntUI(tokens)),
		},
		Align: ui.AlignCenter,
		Children: []tern.Element{
			ui.Text{Common: ui.Common{Key: "sw", Role: "omp.context.swatch"}, Spans: []ui.Span{swatch}, Wrap: ui.WrapNone},
			ui.Text{Common: ui.Common{Key: "lb", Role: "omp.context.label", Grow: 1}, Text: label, Wrap: ui.WrapNone, Truncate: ui.TruncateEnd},
			ui.Text{Common: ui.Common{Key: "tk", Role: "omp.context.tokens"}, Text: ompFormatNumber(tokens), Wrap: ui.WrapNone},
			ui.Text{Common: ui.Common{Key: "sh", Role: "omp.context.share"}, Text: ompContextPct(tokens, window, 1), Wrap: ui.WrapNone},
		},
	}
}

func ompContextPct(tokens, window, decimals int) string {
	if window <= 0 {
		return "0%"
	}
	pct := (float64(tokens) / float64(window)) * 100
	if decimals == 0 {
		return fmt.Sprintf("%d%%", int(math.Round(pct)))
	}
	if pct > 0 && pct < 0.1 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

// -----------------------------------------------------------------------------
// 2. /usage -> overlay[omp.overlay.usage]
// upstream: packages/tui/src/overlays/usage-dashboard.ts:673, 1116-1350
// -----------------------------------------------------------------------------

func (s *session) ompUsagePanelNodeLocked(st *ompPanelState) tern.Node {
	d := st.req.Usage
	if d == nil {
		d = &UsagePanelData{}
	}
	tabs := ui.Tabs{
		Common: ui.Common{
			Key: "tabs",
			OnSelect: func(ev *tern.Select) {
				s.mu.Lock()
				if s.panel == st && !st.settled && (ev.Item == "overview" || ev.Item == "detail") {
					st.usageTab = ev.Item
					s.dirty = true
					_ = s.flushLocked()
				}
				s.mu.Unlock()
			},
		},
		Items: []ui.Tab{
			{ID: "overview", Label: ui.T("Overview")},
			{ID: "detail", Label: ui.T("Details")},
		},
		Active: st.usageTab,
	}
	headRow := ui.Row{
		Common: ui.Common{Key: "head", Role: "omp.usage.head"},
		Gap:    ui.GapMD,
		Align:  ui.AlignCenter,
		Children: []tern.Element{
			tabs,
			ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}},
			ui.Text{
				Common: ui.Common{Key: "model"},
				Spans:  []ui.Span{{T: joinNonEmpty(" · ", d.Provider, d.ModelName), S: "dim"}},
				Wrap:   ui.WrapNone,
			},
		},
	}

	var bodyChildren []tern.Element
	if st.usageTab == "detail" {
		cacheHit := "—"
		if denom := d.InputTokens + d.CacheReadTokens; denom > 0 {
			cacheHit = fmt.Sprintf("%.1f%%", float64(d.CacheReadTokens)*100/float64(denom))
		}
		pairs := []ui.Pair{
			{K: ui.T("Model"), V: ui.Spans(ui.Span{T: joinNonEmpty(" / ", d.Provider, d.ModelName), S: "mono"})},
			{K: ui.T("Input tokens"), V: ui.Spans(ui.Span{T: formatCommaIntUI(d.InputTokens), S: "num"})},
			{K: ui.T("Output tokens"), V: ui.Spans(ui.Span{T: formatCommaIntUI(d.OutputTokens), S: "num"})},
			{K: ui.T("Cache read"), V: ui.Spans(ui.Span{T: formatCommaIntUI(d.CacheReadTokens), S: "num"})},
			{K: ui.T("Cache write"), V: ui.Spans(ui.Span{T: formatCommaIntUI(d.CacheWriteTokens), S: "num"})},
			{K: ui.T("Cache hit rate"), V: ui.Spans(ui.Span{T: cacheHit, S: "num"})},
			{K: ui.T("Total tokens"), V: ui.Spans(ui.Span{T: formatCommaIntUI(d.TotalTokens), S: "strong num"})},
			{K: ui.T("Session cost"), V: ui.Spans(ui.Span{T: ompFormatUsageCost(d.Cost, d.UsingSub), S: "strong"})},
		}
		if d.SubagentCost > 0 {
			pairs = append(pairs, ui.Pair{K: ui.T("Subagent spend"), V: ui.Spans(ui.Span{T: ompFormatHubCost(d.SubagentCost), S: "num"})})
		}
		if d.AdvisorCost > 0 {
			pairs = append(pairs, ui.Pair{K: ui.T("Advisor spend"), V: ui.Spans(ui.Span{T: ompFormatHubCost(d.AdvisorCost), S: "num"})})
		}
		bodyChildren = append(bodyChildren, ui.KV{
			Common: ui.Common{Key: "kv", Role: "omp.usage.report"},
			Items:  pairs,
		})
	} else {
		totalSpend := d.Cost + d.SubagentCost + d.AdvisorCost
		costSub := "this session"
		if d.UsingSub {
			costSub = "subscription"
		}
		if d.SubagentCost > 0 {
			costSub += fmt.Sprintf(" (+%s subagents)", ompFormatHubCost(d.SubagentCost))
		}
		cacheSub := "no cache reads yet"
		if denom := d.InputTokens + d.CacheReadTokens; denom > 0 {
			cacheSub = fmt.Sprintf("%.0f%% cache hit rate", float64(d.CacheReadTokens)*100/float64(denom))
		}
		statsRow := ui.Row{
			Common: ui.Common{Key: "stats", Role: "omp.usage.stats"},
			Wrap:   true,
			Children: []tern.Element{
				ompUsageStatTile("cost", "Session spend", ompFormatUsageCost(totalSpend, d.UsingSub), costSub),
				ompUsageStatTile("tokens", "Total tokens", ompFormatNumber(d.TotalTokens), fmt.Sprintf("%s in · %s out", ompFormatNumber(d.InputTokens), ompFormatNumber(d.OutputTokens))),
				ompUsageStatTile("cache", "Cache read", ompFormatNumber(d.CacheReadTokens), cacheSub),
				ompUsageStatTile("turns", "Turns", fmt.Sprintf("%d", d.Turns), joinNonEmpty(" · ", d.Provider, d.ModelName)),
			},
		}
		bodyChildren = append(bodyChildren, statsRow)

		// Token share bar across input / cache read / cache write / output.
		if d.TotalTokens > 0 {
			totalF := float64(d.TotalTokens)
			one := 1.0
			var parts []ui.Part
			if d.InputTokens > 0 {
				parts = append(parts, ui.Part{Value: float64(d.InputTokens) / totalF, Token: "accent", Label: fmt.Sprintf("Input · %s", ompFormatNumber(d.InputTokens))})
			}
			if d.CacheReadTokens > 0 {
				parts = append(parts, ui.Part{Value: float64(d.CacheReadTokens) / totalF, Token: "success", Label: fmt.Sprintf("Cache read · %s", ompFormatNumber(d.CacheReadTokens))})
			}
			if d.CacheWriteTokens > 0 {
				parts = append(parts, ui.Part{Value: float64(d.CacheWriteTokens) / totalF, Token: "info", Label: fmt.Sprintf("Cache write · %s", ompFormatNumber(d.CacheWriteTokens))})
			}
			if d.OutputTokens > 0 {
				parts = append(parts, ui.Part{Value: float64(d.OutputTokens) / totalF, Token: "warning", Label: fmt.Sprintf("Output · %s", ompFormatNumber(d.OutputTokens))})
			}
			bodyChildren = append(bodyChildren, ui.Col{
				Common: ui.Common{Key: "breakdown", Role: "omp.usage.quotas"},
				Gap:    ui.GapSM,
				Children: []tern.Element{
					ui.Row{
						Common: ui.Common{Key: "sec", Role: "omp.usage.section"},
						Gap:    ui.GapSM,
						Align:  ui.AlignCenter,
						Children: []tern.Element{
							ui.Text{Common: ui.Common{Key: "t", Role: "omp.usage.section.title"}, Text: "Token distribution"},
							ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}},
							ui.Text{Common: ui.Common{Key: "m", Role: "omp.usage.section.meta"}, Spans: []ui.Span{{T: formatCommaIntUI(d.TotalTokens) + " tokens", S: "dim"}}},
						},
					},
					ui.Meter{
						Common: ui.Common{Key: "bar"},
						Value:  &one,
						Style:  ui.MeterBar,
						Size:   ui.SizeLG,
						Parts:  parts,
					},
				},
			})
		} else {
			bodyChildren = append(bodyChildren, ui.Col{
				Common: ui.Common{Key: "empty", Role: "omp.usage.empty"},
				Gap:    ui.GapSM,
				Align:  ui.AlignCenter,
				Children: []tern.Element{
					ui.Icon{Common: ui.Common{Key: "ic"}, Name: ui.IconName("gauge")},
					ui.Text{Common: ui.Common{Key: "t", Role: "omp.usage.empty.title"}, Text: "No usage yet"},
					ui.Text{
						Common: ui.Common{Key: "b", Role: "omp.usage.empty.body"},
						Spans:  []ui.Span{{T: "Token and cost metrics populate here once the session completes a turn.", S: "muted"}},
						Wrap:   ui.WrapWord,
					},
				},
			})
		}
	}

	closeBtn := s.ompActionButton("Close", "close", "escape", "", "Close  "+formatDialogTooltipKey("escape"), func() {
		s.mu.Lock()
		s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		s.mu.Unlock()
	})
	children := make([]tern.Element, 0, len(bodyChildren)+2)
	children = append(children, headRow)
	children = append(children, bodyChildren...)
	children = append(children, ui.Row{
		Common:   ui.Common{Key: "actions", Role: "omp.actions"},
		Gap:      ui.GapSM,
		Align:    ui.AlignCenter,
		Children: []tern.Element{ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}}, closeBtn},
	})

	overlay := ui.Overlay{
		Common: ui.Common{Key: ompPanelLayerKey, Role: "omp.overlay.usage"},
		Size:   ui.SizeLG,
		Anchor: ui.AnchorCenter,
		Modal:  true,
		Head:   ui.T("Usage"),
		Children: []tern.Element{
			ui.Col{
				Common:   ui.Common{Key: "body", Role: "omp.usage.body"},
				Gap:      ui.GapMD,
				Children: children,
			},
		},
	}
	return buildNode(overlay)
}

func ompUsageStatTile(key, label, value, sub string) tern.Element {
	return ui.Col{
		Common: ui.Common{Key: key, Role: "omp.usage.stat"},
		Gap:    ui.GapXS,
		Children: []tern.Element{
			ui.Text{Common: ui.Common{Key: "l", Role: "omp.usage.stat.label"}, Text: label, Truncate: ui.TruncateEnd},
			ui.Text{Common: ui.Common{Key: "v", Role: "omp.usage.stat.value"}, Text: value, Truncate: ui.TruncateEnd},
			ui.Text{Common: ui.Common{Key: "s", Role: "omp.usage.stat.sub"}, Spans: []ui.Span{{T: sub, S: "dim"}}, Truncate: ui.TruncateEnd},
		},
	}
}

func ompFormatUsageCost(cost float64, sub bool) string {
	if cost <= 0 {
		if sub {
			return ompSubscriptionIcon + " 0.00"
		}
		return "$0.00"
	}
	if sub {
		return ompSubscriptionIcon + " " + strings.TrimPrefix(ompFormatHubCost(cost), "$")
	}
	return ompFormatHubCost(cost)
}

// -----------------------------------------------------------------------------
// 3. /jobs -> overlay[omp.overlay.jobs]
// upstream: packages/tui/src/overlays/jobs-panel.ts:118-173, 301-429
// -----------------------------------------------------------------------------

func (s *session) ompJobsPanelNodeLocked(st *ompPanelState) tern.Node {
	nowMs := s.now().UnixMilli()
	closeBtn := s.ompActionButton("Close", "close", "escape", "", "Close  "+formatDialogTooltipKey("escape"), func() {
		s.mu.Lock()
		s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		s.mu.Unlock()
	})

	var rootChildren []tern.Element
	if len(st.jobs) == 0 {
		empty := ui.Col{
			Common: ui.Common{Key: "empty", Role: "omp.jobs.empty"},
			Align:  ui.AlignCenter,
			Children: []tern.Element{
				ui.Icon{Common: ui.Common{Key: "ic"}, Name: ui.IconName("jobs")},
				ui.Text{Common: ui.Common{Key: "t", Role: "omp.jobs.empty.title"}, Text: "No background jobs"},
				ui.Text{
					Common: ui.Common{Key: "n", Role: "omp.jobs.empty.note"},
					Text:   "Commands and subagent tasks started in the background show up here while they run.",
					Wrap:   ui.WrapWord,
				},
			},
		}
		rootChildren = []tern.Element{
			empty,
			ui.Row{
				Common:   ui.Common{Key: "actions", Role: "omp.actions"},
				Gap:      ui.GapSM,
				Align:    ui.AlignCenter,
				Children: []tern.Element{ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}}, closeBtn},
			},
		}
	} else {
		var selected *JobPanelItem
		runningCount := 0
		items := make([]tern.Element, 0, len(st.jobs))
		for i := range st.jobs {
			j := &st.jobs[i]
			if j.Status == "running" {
				runningCount++
			}
			if j.ID == st.selectedJobID || selected == nil {
				selected = j
			}
			ageMs := max(int64(0), nowMs-j.StartedMs)
			if j.StartedMs <= 0 {
				ageMs = 0
			}
			iconName := ui.IconName("job")
			switch j.Kind {
			case "bash", "service":
				iconName = ui.IconName("bash")
			case "agent", "task":
				iconName = ui.IconName("agent")
			}
			lbl := j.Label
			if lbl == "" {
				lbl = j.ID
			}
			items = append(items, ui.Item{
				Common: ui.Common{Key: j.ID, Tone: jobStatusTone(j.Status), Title: fmt.Sprintf("%s\n%s · %s · %s", lbl, jobStatusLabel(j.Status), j.Kind, j.ID)},
				Label:  ui.Spans(ui.Span{T: oneLineTrim(lbl, 80), S: "mono"}),
				Value:  ui.Spans(ui.Span{T: ompFormatHubDuration(ageMs), S: "mono"}),
				Icon:   iconName,
			})
		}
		if selected != nil && st.selectedJobID == "" {
			st.selectedJobID = selected.ID
		}
		listNode := ui.List{
			CommonWithoutMax: ui.CommonWithoutMax{
				Key:     "jobs",
				Actions: &ui.Actions{Click: "select", DblClick: "activate"},
				OnSelect: func(ev *tern.Select) {
					s.mu.Lock()
					if s.panel == st && !st.settled {
						st.selectedJobID = ev.Item
						s.dirty = true
						_ = s.flushLocked()
					}
					s.mu.Unlock()
				},
			},
			Selected: st.selectedJobID,
			Max:      ui.MaxLines(12),
			Children: items,
		}
		master := ui.Col{
			Common:   ui.Common{Key: "master", Role: "omp.jobs.master"},
			Children: []tern.Element{listNode},
		}
		detail := s.ompJobDetailNodeLocked(st, selected, nowMs)
		split := ui.Row{
			Common:   ui.Common{Key: "split", Role: "omp.jobs.split"},
			Children: []tern.Element{master, detail},
		}

		var summaryParts []string
		if runningCount > 0 {
			summaryParts = append(summaryParts, fmt.Sprintf("%d running", runningCount))
		}
		if recent := len(st.jobs) - runningCount; recent > 0 {
			summaryParts = append(summaryParts, fmt.Sprintf("%d recent", recent))
		}
		summary := ui.Text{
			Common: ui.Common{Key: "summary", Role: "omp.jobs.summary"},
			Text:   strings.Join(summaryParts, " · "),
			Wrap:   ui.WrapNone,
		}
		rootChildren = []tern.Element{
			split,
			ui.Row{
				Common:   ui.Common{Key: "actions", Role: "omp.actions"},
				Gap:      ui.GapSM,
				Align:    ui.AlignCenter,
				Children: []tern.Element{summary, ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}}, closeBtn},
			},
		}
	}

	overlay := ui.Overlay{
		Common:   ui.Common{Key: ompPanelLayerKey, Role: "omp.overlay.jobs"},
		Size:     ui.SizeLG,
		Anchor:   ui.AnchorCenter,
		Modal:    true,
		Head:     ui.T("Background jobs"),
		Children: []tern.Element{ui.Col{Common: ui.Common{Key: "root"}, Children: rootChildren}},
	}
	return buildNode(overlay)
}

func (s *session) ompJobDetailNodeLocked(st *ompPanelState, j *JobPanelItem, nowMs int64) tern.Element {
	if j == nil {
		return ui.Col{Common: ui.Common{Key: "detail", Role: "omp.jobs.detail"}}
	}
	settled := j.Status != "running"
	ageMs := float64(max(int64(0), nowMs-j.StartedMs))
	if j.StartedMs <= 0 {
		ageMs = 0
	}
	elapsedNode := ui.Elapsed{
		Common: ui.Common{Key: "age", Role: "omp.jobs.age", Title: map[bool]string{true: "Ran for", false: "Running for"}[settled]},
		Age:    ageMs,
		Format: ui.ElapsedShort,
	}
	if settled {
		stopped := ageMs
		elapsedNode.Stopped = &stopped
	}
	statusChildren := []tern.Element{
		ui.Text{
			Common: ui.Common{Key: "state", Role: "omp.jobs.state", Tone: jobStatusTone(j.Status)},
			Spans:  []ui.Span{jobStatusGlyph(j.Status), {T: " " + jobStatusLabel(j.Status)}},
			Wrap:   ui.WrapNone,
		},
		elapsedNode,
		ui.Text{
			Common:   ui.Common{Key: "id", Role: "omp.jobs.id"},
			Spans:    []ui.Span{{T: fmt.Sprintf("%s · %s", j.Kind, j.ID), S: "mono"}},
			Wrap:     ui.WrapNone,
			Truncate: ui.TruncateEnd,
		},
		ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}},
	}
	if !settled && st.req.Jobs != nil && st.req.Jobs.Cancel != nil {
		jobID := j.ID
		cancelFn := st.req.Jobs.Cancel
		statusChildren = append(statusChildren, s.ompActionButton("Cancel job", "cancel", "x", ui.ToneError, "Cancel job  x", func() {
			cancelFn(jobID)
			s.refreshJobsPanel(st)
		}))
	}

	outText := j.Output
	if outText == "" {
		outText = j.Result
	}
	var outEl tern.Element
	if strings.TrimSpace(outText) != "" {
		outEl = ui.Ansi{
			Common: ui.Common{Key: "output", Role: "omp.jobs.output", Max: &ui.Bounds{H: ui.Lines(16)}},
			Text:   outText,
			Follow: !settled,
		}
	} else {
		msg := "No output yet"
		if settled {
			msg = "No output"
		}
		outEl = ui.Text{Common: ui.Common{Key: "noout", Role: "omp.jobs.nooutput"}, Text: msg}
	}

	lbl := j.Label
	if lbl == "" {
		lbl = j.ID
	}
	var cmdEl tern.Element
	if j.Kind == "bash" || j.Kind == "service" {
		cmdEl = ui.Code{
			Common: ui.Common{Key: "cmd", Role: "omp.jobs.command"},
			Text:   lbl,
			Lang:   "bash",
		}
	} else {
		cmdEl = ui.Text{Common: ui.Common{Key: "title", Role: "omp.jobs.title"}, Text: lbl, Wrap: ui.WrapWord}
	}

	return ui.Col{
		Common: ui.Common{Key: "detail", Role: "omp.jobs.detail"},
		Children: []tern.Element{
			ui.Row{
				Common:   ui.Common{Key: "status", Role: "omp.jobs.status"},
				Gap:      ui.GapSM,
				Align:    ui.AlignCenter,
				Children: statusChildren,
			},
			cmdEl,
			ui.Col{
				Common: ui.Common{Key: "out", Role: "omp.jobs.out"},
				Gap:    ui.GapSM,
				Children: []tern.Element{
					ui.Text{Common: ui.Common{Key: "label", Role: "omp.jobs.label"}, Text: "Output"},
					outEl,
				},
			},
		},
	}
}

func jobStatusLabel(st string) string {
	switch st {
	case "running":
		return "Running"
	case "completed":
		return "Done"
	case "failed":
		return "Failed"
	case "cancelled":
		return "Cancelled"
	default:
		return st
	}
}

func jobStatusTone(st string) ui.Tone {
	switch st {
	case "running":
		return ui.TonePending
	case "completed":
		return ui.ToneSuccess
	case "failed":
		return ui.ToneError
	default:
		return ui.ToneMuted
	}
}

func jobStatusGlyph(st string) ui.Span {
	switch st {
	case "running":
		return ui.Span{T: "●", Fx: ui.FxPulse}
	case "completed":
		return ui.Span{T: "✓"}
	case "failed":
		return ui.Span{T: "✕"}
	default:
		return ui.Span{T: "⊘"}
	}
}

// -----------------------------------------------------------------------------
// 4. /pause -> overlay[omp.overlay.pause]
// upstream: packages/tui/src/overlays/pause-screen.ts:185-265
// -----------------------------------------------------------------------------

func (s *session) ompPausePanelNodeLocked(st *ompPanelState) tern.Node {
	d := st.req.Pause
	if d == nil {
		d = &PausePanelData{}
	}
	ageMs := float64(0)
	if d.StartedAtMs > 0 {
		if delta := s.now().UnixMilli() - d.StartedAtMs; delta > 0 {
			ageMs = float64(delta)
		}
	}
	sessionLabel := strings.TrimSpace(d.SessionName)
	if sessionLabel == "" {
		sessionLabel = "Every agent in this session"
	}
	if d.Summary != "" {
		sessionLabel = sessionLabel + " · " + d.Summary
	}

	hero := ui.Row{
		Common: ui.Common{Key: "hero", Role: "omp.pause.hero"},
		Gap:    ui.GapMD,
		Align:  ui.AlignCenter,
		Children: []tern.Element{
			ui.Icon{Common: ui.Common{Key: "glyph", Role: "omp.pause.glyph"}, Name: ui.IconName("pause")},
			ui.Col{
				Common: ui.Common{Key: "meta", Grow: 1},
				Gap:    ui.GapNone,
				Children: []tern.Element{
					ui.Elapsed{
						Common: ui.Common{Key: "clock", Role: "omp.pause.clock", Title: "Paused for"},
						Age:    ageMs,
						Format: ui.ElapsedClock,
					},
					ui.Text{
						Common:   ui.Common{Key: "session", Role: "omp.pause.session"},
						Spans:    []ui.Span{{T: sessionLabel, S: "muted"}},
						Wrap:     ui.WrapNone,
						Truncate: ui.TruncateEnd,
					},
				},
			},
		},
	}

	holdFacts := [][3]string{
		{"users", "Every agent holds", "Main agent, subagents and advisor stop at their next step."},
		{"activity", "Running calls finish", "A reply or tool already under way completes; nothing new starts."},
		{"message", "Queued messages wait", "Steering and follow-ups already queued send after you resume."},
		{"pen", "The repo is yours", "Edit files freely, then tell the agent what changed."},
	}
	factNodes := make([]tern.Element, 0, len(holdFacts))
	for i, f := range holdFacts {
		factNodes = append(factNodes, ui.Row{
			Common: ui.Common{Key: fmt.Sprintf("fact-%d", i), Role: "omp.pause.fact"},
			Gap:    ui.GapMD,
			Align:  ui.AlignStart,
			Children: []tern.Element{
				ui.Icon{Common: ui.Common{Key: "ic"}, Name: ui.IconName(f[0])},
				ui.Col{
					Common: ui.Common{Key: "txt", Grow: 1},
					Gap:    ui.GapNone,
					Children: []tern.Element{
						ui.Text{Common: ui.Common{Key: "h"}, Spans: []ui.Span{{T: f[1], S: "strong"}}},
						ui.Text{Common: ui.Common{Key: "d"}, Spans: []ui.Span{{T: f[2], S: "muted"}}, Wrap: ui.WrapWord},
					},
				},
			},
		})
	}
	facts := ui.Col{
		Common:   ui.Common{Key: "facts", Role: "omp.pause.facts"},
		Gap:      ui.GapMD,
		Children: factNodes,
	}

	resumeBtn := s.ompActionButton("Resume", "resume", "escape", ui.ToneAccent, "Resume  ⎋ ·   ↵ ·   Space", func() {
		s.mu.Lock()
		s.settlePanelLocked(st, PanelResult{Action: "resume"}, true)
		s.mu.Unlock()
	})
	actions := ui.Row{
		Common: ui.Common{Key: "actions", Role: "omp.actions"},
		Gap:    ui.GapSM,
		Align:  ui.AlignCenter,
		Children: []tern.Element{
			ui.Text{Common: ui.Common{Key: "note", Role: "omp.pause.note"}, Spans: []ui.Span{{T: "Each agent continues where it stopped.", S: "muted"}}},
			ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}},
			resumeBtn,
		},
	}

	overlay := ui.Overlay{
		Common: ui.Common{Key: ompPanelLayerKey, Role: "omp.overlay.pause"},
		Size:   ui.SizeMD,
		Anchor: ui.AnchorCenter,
		Modal:  true,
		Head:   ui.T("Paused"),
		Children: []tern.Element{
			ui.Col{
				Common:   ui.Common{Key: "root"},
				Gap:      ui.GapMD,
				Children: []tern.Element{hero, facts, actions},
			},
		},
	}
	return buildNode(overlay)
}

// -----------------------------------------------------------------------------
// 5. /btw history -> overlay[omp.overlay.btwHistory]
// upstream: packages/tui/src/overlays/btw-history-panel.ts:100, 560-679
// -----------------------------------------------------------------------------

func (s *session) ompBtwHistoryPanelNodeLocked(st *ompPanelState) tern.Node {
	var items []BtwHistoryItem
	if st.req.BtwHistory != nil {
		items = st.req.BtwHistory.Items
	}
	closeBtn := s.ompActionButton("Close", "close", "escape", "", "Close  "+formatDialogTooltipKey("escape"), func() {
		s.mu.Lock()
		s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		s.mu.Unlock()
	})

	size := ui.SizeLG
	var rootChildren []tern.Element
	if len(items) == 0 {
		size = ui.SizeMD
		rootChildren = []tern.Element{
			ui.Col{
				Common: ui.Common{Key: "empty", Role: "omp.btw.empty"},
				Align:  ui.AlignCenter,
				Gap:    ui.GapSM,
				Children: []tern.Element{
					ui.Text{Common: ui.Common{Key: "t", Role: "omp.btw.empty.title"}, Text: "No side questions yet"},
					ui.Text{
						Common: ui.Common{Key: "h", Role: "omp.btw.empty.hint"},
						Spans: []ui.Span{
							{T: "Ask one with "},
							{T: "/btw <question>", S: "code"},
							{T: ". The answer stays out of the main conversation."},
						},
						Wrap: ui.WrapWord,
					},
				},
			},
			ui.Row{
				Common:   ui.Common{Key: "actions", Role: "omp.actions"},
				Gap:      ui.GapSM,
				Align:    ui.AlignCenter,
				Children: []tern.Element{ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}}, closeBtn},
			},
		}
	} else {
		var selected *BtwHistoryItem
		listItems := make([]tern.Element, 0, len(items))
		for i := range items {
			rec := &items[i]
			if rec.ID == st.selectedBtwID || selected == nil {
				selected = rec
			}
			ts := ""
			if rec.CreatedAtMs > 0 {
				ts = time.UnixMilli(rec.CreatedAtMs).Format("15:04")
			}
			listItems = append(listItems, ui.Item{
				Common: ui.Common{Key: rec.ID},
				Label:  ui.T(oneLineTrim(rec.Question, 100)),
				Detail: ui.Spans(ui.Span{T: ts, S: "mono"}),
			})
		}
		if selected != nil && st.selectedBtwID == "" {
			st.selectedBtwID = selected.ID
		}
		listCol := ui.Col{
			Common: ui.Common{Key: "history", Role: "omp.btw.history"},
			Children: []tern.Element{
				ui.List{
					CommonWithoutMax: ui.CommonWithoutMax{
						Key:     "records",
						Role:    "omp.btw.list",
						Actions: &ui.Actions{Click: "select"},
						OnSelect: func(ev *tern.Select) {
							s.mu.Lock()
							if s.panel == st && !st.settled {
								st.selectedBtwID = ev.Item
								s.dirty = true
								_ = s.flushLocked()
							}
							s.mu.Unlock()
						},
					},
					Selected: st.selectedBtwID,
					Children: listItems,
				},
			},
		}

		dateStr := ""
		if selected != nil && selected.CreatedAtMs > 0 {
			dateStr = time.UnixMilli(selected.CreatedAtMs).Format("Jan 2, 2006 15:04")
		}
		turnChildren := []tern.Element{}
		if selected != nil {
			turnChildren = append(turnChildren,
				ui.Md{Common: ui.Common{Key: "q", Role: "omp.btw.question"}, Text: selected.Question},
				ui.Text{Common: ui.Common{Key: "meta", Role: "omp.btw.meta"}, Text: dateStr, Lines: 1, Truncate: ui.TruncateEnd},
				ui.Col{
					Common:   ui.Common{Key: "answer", Role: "omp.btw.answer"},
					Children: []tern.Element{ui.Md{Common: ui.Common{Key: "md"}, Text: selected.Answer}},
				},
			)
		}
		readerCol := ui.Col{
			Common: ui.Common{Key: "reader", Role: "omp.btw.reader", Grow: 1},
			Children: []tern.Element{
				ui.Col{
					Common: ui.Common{Key: "thread", Role: "omp.btw.thread"},
					Children: []tern.Element{
						ui.Col{Common: ui.Common{Key: "turn-0", Role: "omp.btw.turn"}, Children: turnChildren},
					},
				},
			},
		}

		actionChildren := []tern.Element{}
		if selected != nil && strings.TrimSpace(selected.Answer) != "" {
			copied := st.btwCopiedID == selected.ID
			copyLabel := "Copy answer"
			if copied {
				copyLabel = "Copy again"
			}
			recID := selected.ID
			ans := selected.Answer
			actionChildren = append(actionChildren, s.ompActionButton(copyLabel, "copy-answer", "c", "", copyLabel+"  c", func() {
				s.mu.Lock()
				s.writeClipboardOSC52Locked(ans)
				if s.panel == st && !st.settled {
					st.btwCopiedID = recID
					s.dirty = true
					_ = s.flushLocked()
				}
				s.mu.Unlock()
			}))
			if copied {
				actionChildren = append(actionChildren, ui.Text{
					Common: ui.Common{Key: "copied", Role: "omp.btw.copied"},
					Spans:  []ui.Span{{T: "✓ Copied", S: "success"}},
				})
			}
		}
		actionChildren = append(actionChildren, ui.Spacer{Common: ui.Common{Key: "sp", Grow: 1}}, closeBtn)

		rootChildren = []tern.Element{
			ui.Row{
				Common:   ui.Common{Key: "body", Role: "omp.btw.body"},
				Children: []tern.Element{listCol, readerCol},
			},
			ui.Row{
				Common:   ui.Common{Key: "actions", Role: "omp.actions"},
				Gap:      ui.GapSM,
				Align:    ui.AlignCenter,
				Children: actionChildren,
			},
		}
	}

	overlay := ui.Overlay{
		Common:   ui.Common{Key: ompPanelLayerKey, Role: "omp.overlay.btwHistory"},
		Size:     size,
		Anchor:   ui.AnchorCenter,
		Modal:    true,
		Head:     ui.T("BTW history"),
		Children: []tern.Element{ui.Col{Common: ui.Common{Key: "root"}, Children: rootChildren}},
	}
	return buildNode(overlay)
}

// -----------------------------------------------------------------------------
// 6. /plan-review -> overlay[omp.overlay.planReview]
// upstream: packages/tui/src/overlays/plan-review-overlay.ts:1521-1699
// -----------------------------------------------------------------------------

func (s *session) ompPlanReviewPanelNodeLocked(st *ompPanelState) tern.Node {
	d := st.req.PlanReview
	if d == nil {
		d = &PlanReviewPanelData{Title: "Plan review"}
	}
	title := strings.TrimSpace(d.Title)
	if title == "" {
		title = "Plan review"
	}

	copyLabel := "Copy"
	if st.planCopied {
		copyLabel = "Copied ✓"
	}
	tools := ui.Row{
		Common:  ui.Common{Key: "tools", Role: "omp.plan.tools"},
		Gap:     ui.GapSM,
		Align:   ui.AlignCenter,
		Justify: ui.JustifyEnd,
		Children: []tern.Element{
			s.ompActionButton(copyLabel, "copyPlan", "c", "", "Copy plan  c", func() {
				s.mu.Lock()
				s.writeClipboardOSC52Locked(d.Content)
				if s.panel == st && !st.settled {
					st.planCopied = true
					s.dirty = true
					_ = s.flushLocked()
				}
				s.mu.Unlock()
			}),
			s.ompActionButton("Cancel", "cancel", "escape", "", "Cancel  "+formatDialogTooltipKey("escape"), func() {
				s.mu.Lock()
				s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
				s.mu.Unlock()
			}),
		},
	}

	sections := st.planSections
	bodyEls := make([]tern.Element, 0, max(1, len(sections)))
	if len(sections) == 0 {
		bodyEls = append(bodyEls, ui.Md{Common: ui.Common{Key: "s0"}, Text: d.Content})
	} else {
		for i, sec := range sections {
			mdText := sec.Body
			if sec.Heading != "" {
				hashes := strings.Repeat("#", max(1, min(sec.Depth, 4)))
				mdText = hashes + " " + sec.Heading + "\n\n" + sec.Body
			}
			secNode := ui.Md{Common: ui.Common{Key: fmt.Sprintf("s%d", i)}, Text: strings.TrimSpace(mdText)}.Node()
			if st.planJumpSeq > 0 && st.planJumpSection == i {
				if secNode.Props == nil {
					secNode.Props = map[string]any{}
				}
				secNode.Props["reveal"] = map[string]any{"at": "start", "n": st.planJumpSeq}
			}
			bodyEls = append(bodyEls, secNode)
		}
	}

	bodyTone := ui.Tone("")
	if st.planFocus == "body" {
		bodyTone = ui.ToneAccent
	}
	bodyCol := ui.Col{
		Common:   ui.Common{Key: "body", Role: "omp.plan.body", Grow: 1, Tone: bodyTone},
		Gap:      ui.GapMD,
		Children: bodyEls,
	}

	var mainContent tern.Element = bodyCol
	tocItems := make([]tern.Element, 0, len(sections))
	for i, sec := range sections {
		if sec.Heading == "" {
			continue
		}
		depthRole := fmt.Sprintf("omp.plan.toc.depth%d", max(1, min(sec.Depth, 3)))
		tocItems = append(tocItems, ui.Item{
			Common: ui.Common{Key: fmt.Sprintf("h%d", i), Role: depthRole},
			Label:  ui.T(sec.Heading),
		})
	}
	if len(tocItems) >= 2 {
		tocTone := ui.Tone("")
		if st.planFocus == "toc" {
			tocTone = ui.ToneAccent
		}
		selKey := fmt.Sprintf("h%d", st.planTocIdx)
		tocList := ui.List{
			CommonWithoutMax: ui.CommonWithoutMax{
				Key:     "toc",
				Role:    "omp.plan.toc",
				Tone:    tocTone,
				Actions: &ui.Actions{Click: "select", DblClick: "activate"},
				OnSelect: func(ev *tern.Select) {
					s.mu.Lock()
					if s.panel == st && !st.settled {
						if idx, ok := parsePrefixIndex(ev.Item, "h"); ok {
							st.planTocIdx = idx
							st.planJumpSection = idx
							st.planJumpSeq++
							st.planFocus = "toc"
							s.dirty = true
							_ = s.flushLocked()
						}
					}
					s.mu.Unlock()
				},
			},
			Selected: selKey,
			Children: tocItems,
		}
		sidebar := ui.Col{
			Common:   ui.Common{Key: "sidebar", Max: &ui.Bounds{W: ui.Ch(32)}},
			Children: []tern.Element{tocList},
		}
		mainContent = ui.Row{
			Common:   ui.Common{Key: "split"},
			Gap:      ui.GapLG,
			Align:    ui.AlignStart,
			Children: []tern.Element{sidebar, bodyCol},
		}
	}

	optItems := make([]tern.Element, 0, len(d.Options))
	for i, label := range d.Options {
		var hint []string
		if i == st.planOptionIdx {
			hint = []string{"enter"}
		}
		optItems = append(optItems, ui.Item{
			Common: ui.Common{Key: fmt.Sprintf("o%d", i)},
			Label:  ui.T(label),
			Hint:   hint,
		})
	}
	optTone := ui.Tone("")
	if st.planFocus == "actions" {
		optTone = ui.ToneAccent
	}
	optionsList := ui.List{
		CommonWithoutMax: ui.CommonWithoutMax{
			Key:     "options",
			Role:    "omp.plan.options",
			Tone:    optTone,
			Actions: &ui.Actions{Click: "select", DblClick: "activate"},
			OnSelect: func(ev *tern.Select) {
				s.mu.Lock()
				if s.panel == st && !st.settled {
					if idx, ok := parsePrefixIndex(ev.Item, "o"); ok && idx >= 0 && idx < len(d.Options) {
						st.planOptionIdx = idx
						st.planFocus = "actions"
						// Single click picks the highlighted action immediately in Tern's decision bar.
						s.settlePanelLocked(st, PanelResult{Action: "choice", Choice: d.Options[idx]}, true)
					}
				}
				s.mu.Unlock()
			},
			OnActivate: func(ev *tern.Activate) {
				s.mu.Lock()
				if s.panel == st && !st.settled {
					if idx, ok := parsePrefixIndex(ev.Item, "o"); ok && idx >= 0 && idx < len(d.Options) {
						s.settlePanelLocked(st, PanelResult{Action: "choice", Choice: d.Options[idx]}, true)
					}
				}
				s.mu.Unlock()
			},
		},
		Selected: fmt.Sprintf("o%d", clampInt(st.planOptionIdx, 0, max(0, len(d.Options)-1))),
		Children: optItems,
	}

	promptText := "Choose next step"
	if d.FilePath != "" {
		promptText = d.FilePath
	}
	overlay := ui.Overlay{
		Common: ui.Common{Key: ompPanelLayerKey, Role: "omp.overlay.planReview"},
		Size:   ui.SizeLG,
		Anchor: ui.AnchorCenter,
		Modal:  true,
		Head:   ui.T(title),
		Children: []tern.Element{
			ui.Col{
				Common: ui.Common{Key: "root"},
				Gap:    ui.GapMD,
				Children: []tern.Element{
					tools,
					mainContent,
					ui.Text{Common: ui.Common{Key: "prompt", Role: "omp.plan.prompt"}, Spans: []ui.Span{{T: promptText, S: "muted"}}},
					optionsList,
				},
			},
		},
	}
	return buildNode(overlay)
}

// -----------------------------------------------------------------------------
// Keyboard handling for all native panels
// -----------------------------------------------------------------------------

func (s *session) handlePanelKeyLocked(keys string) bool {
	st := s.panel
	if st == nil || st.settled {
		return false
	}
	decoded := st.keyDecoder.Feed([]byte(keys))
	decoded = append(decoded, st.keyDecoder.Flush()...)
	if len(decoded) == 0 {
		return true
	}
	for _, k := range decoded {
		s.applyPanelKeyLocked(st, k)
		if st.settled {
			break
		}
	}
	return true
}

func (s *session) applyPanelKeyLocked(st *ompPanelState, k tern.Key) {
	if st.settled {
		return
	}
	switch st.req.Kind {
	case PanelPause:
		if k.Is("escape") || k.Is("enter") || k.Is("space") || k.Is("ctrl+c") {
			s.settlePanelLocked(st, PanelResult{Action: "resume"}, true)
		}
		return

	case PanelContext:
		if k.Is("escape") || k.Is("enter") || k.Is("q") || k.Is("ctrl+c") {
			s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		}
		return

	case PanelUsage:
		switch {
		case k.Is("escape") || k.Is("q") || k.Is("ctrl+c"):
			s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		case k.Is("tab") || k.Is("enter") || k.Is("left") || k.Is("right"):
			if st.usageTab == "overview" {
				st.usageTab = "detail"
			} else {
				st.usageTab = "overview"
			}
			s.dirty = true
			_ = s.flushLocked()
		}
		return

	case PanelJobs:
		switch {
		case k.Is("escape") || k.Is("q") || k.Is("ctrl+c"):
			s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		case k.Is("up") || k.Text == "k":
			if len(st.jobs) > 1 {
				idx := findJobIndex(st.jobs, st.selectedJobID)
				if idx > 0 {
					st.selectedJobID = st.jobs[idx-1].ID
					s.dirty = true
					_ = s.flushLocked()
				}
			}
		case k.Is("down") || k.Text == "j":
			if len(st.jobs) > 1 {
				idx := findJobIndex(st.jobs, st.selectedJobID)
				if idx >= 0 && idx+1 < len(st.jobs) {
					st.selectedJobID = st.jobs[idx+1].ID
					s.dirty = true
					_ = s.flushLocked()
				}
			}
		case k.Text == "x" && !k.Ctrl && !k.Alt && !k.Meta:
			if st.req.Jobs != nil && st.req.Jobs.Cancel != nil && st.selectedJobID != "" {
				idx := findJobIndex(st.jobs, st.selectedJobID)
				if idx >= 0 && st.jobs[idx].Status == "running" {
					jobID := st.jobs[idx].ID
					cancelFn := st.req.Jobs.Cancel
					s.mu.Unlock()
					cancelFn(jobID)
					s.refreshJobsPanel(st)
					s.mu.Lock()
				}
			}
		}
		return

	case PanelBtwHistory:
		var items []BtwHistoryItem
		if st.req.BtwHistory != nil {
			items = st.req.BtwHistory.Items
		}
		switch {
		case k.Is("escape") || k.Is("q") || k.Is("ctrl+c"):
			s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		case k.Is("up") || k.Text == "k":
			if len(items) > 1 {
				idx := findBtwIndex(items, st.selectedBtwID)
				if idx > 0 {
					st.selectedBtwID = items[idx-1].ID
					s.dirty = true
					_ = s.flushLocked()
				}
			}
		case k.Is("down") || k.Text == "j":
			if len(items) > 1 {
				idx := findBtwIndex(items, st.selectedBtwID)
				if idx >= 0 && idx+1 < len(items) {
					st.selectedBtwID = items[idx+1].ID
					s.dirty = true
					_ = s.flushLocked()
				}
			}
		case k.Text == "c" && !k.Ctrl && !k.Alt && !k.Meta:
			idx := findBtwIndex(items, st.selectedBtwID)
			if idx >= 0 && strings.TrimSpace(items[idx].Answer) != "" {
				s.writeClipboardOSC52Locked(items[idx].Answer)
				st.btwCopiedID = items[idx].ID
				s.dirty = true
				_ = s.flushLocked()
			}
		}
		return

	case PanelPlanReview:
		d := st.req.PlanReview
		if d == nil {
			s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
			return
		}
		switch {
		case k.Is("escape") || k.Is("ctrl+c"):
			s.settlePanelLocked(st, PanelResult{Action: "close"}, true)
		case k.Text == "c" && !k.Ctrl && !k.Alt && !k.Meta:
			s.writeClipboardOSC52Locked(d.Content)
			st.planCopied = true
			s.dirty = true
			_ = s.flushLocked()
		case k.Is("tab"):
			if len(st.planSections) >= 2 && st.planFocus == "actions" {
				st.planFocus = "toc"
			} else {
				st.planFocus = "actions"
			}
			s.dirty = true
			_ = s.flushLocked()
		case k.Is("left") || k.Is("up") || k.Text == "k":
			if st.planFocus == "toc" && len(st.planSections) > 1 {
				if st.planTocIdx > 0 {
					st.planTocIdx--
					st.planJumpSection = st.planTocIdx
					st.planJumpSeq++
					s.dirty = true
					_ = s.flushLocked()
				}
			} else if len(d.Options) > 0 && st.planOptionIdx > 0 {
				st.planOptionIdx--
				s.dirty = true
				_ = s.flushLocked()
			}
		case k.Is("right") || k.Is("down") || k.Text == "j":
			if st.planFocus == "toc" && len(st.planSections) > 1 {
				if st.planTocIdx+1 < len(st.planSections) {
					st.planTocIdx++
					st.planJumpSection = st.planTocIdx
					st.planJumpSeq++
					s.dirty = true
					_ = s.flushLocked()
				}
			} else if len(d.Options) > 0 && st.planOptionIdx+1 < len(d.Options) {
				st.planOptionIdx++
				s.dirty = true
				_ = s.flushLocked()
			}
		case k.Is("enter"):
			if st.planFocus == "toc" {
				st.planFocus = "actions"
				s.dirty = true
				_ = s.flushLocked()
				return
			}
			if len(d.Options) > 0 {
				idx := clampInt(st.planOptionIdx, 0, len(d.Options)-1)
				s.settlePanelLocked(st, PanelResult{Action: "choice", Choice: d.Options[idx]}, true)
			}
		}
	}
}

func findJobIndex(items []JobPanelItem, id string) int {
	for i := range items {
		if items[i].ID == id {
			return i
		}
	}
	return 0
}

func findBtwIndex(items []BtwHistoryItem, id string) int {
	for i := range items {
		if items[i].ID == id {
			return i
		}
	}
	return 0
}

func parsePrefixIndex(s, prefix string) (int, bool) {
	if !strings.HasPrefix(s, prefix) {
		return 0, false
	}
	rest := s[len(prefix):]
	if rest == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

func parsePlanMarkdownSections(md string) []ompPlanSection {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n"), "\n")
	var sections []ompPlanSection
	var cur *ompPlanSection
	var body []string
	inFence := false
	flush := func() {
		if cur != nil {
			cur.Body = strings.TrimSpace(strings.Join(body, "\n"))
			sections = append(sections, *cur)
		} else if trimmed := strings.TrimSpace(strings.Join(body, "\n")); trimmed != "" {
			sections = append(sections, ompPlanSection{Heading: "Overview", Depth: 1, Body: trimmed})
		}
		body = nil
	}
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(trim, "#") {
			depth := 0
			for depth < len(trim) && trim[depth] == '#' {
				depth++
			}
			if depth >= 1 && depth <= 3 && depth < len(trim) && trim[depth] == ' ' {
				heading := strings.TrimSpace(trim[depth+1:])
				if heading != "" {
					flush()
					cur = &ompPlanSection{Heading: heading, Depth: depth}
					continue
				}
			}
		}
		body = append(body, line)
	}
	flush()
	return sections
}

func formatCommaIntUI(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
