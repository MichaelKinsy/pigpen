package pislate

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const (
	DiffMaxBytes = 256 * 1024
	DiffMaxRows  = 2000
	ansiReset    = "\x1b[0m"
)

type DiffRow struct {
	Kind      string // "context" | "add" | "remove" | "meta"
	Text      string
	OldLine   int
	NewLine   int
	NoNewline bool
	Emphasis  [][2]int // rune index spans [start, end)
}

type DiffPair struct {
	Left  *DiffRow
	Right *DiffRow
	Meta  *DiffRow
}

// DiffText sanitizes untrusted file text so it cannot inject terminal escapes.
func DiffText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			fmt.Fprintf(&b, "\\x%02x", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var reHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$`)

// PatchRows parses a standard unified patch into DiffRows (bounded at DiffMaxRows).
func PatchRows(patch string) []DiffRow {
	if len(patch) > DiffMaxBytes {
		return []DiffRow{{Kind: "meta", Text: "Diff preview omitted: patch exceeds 256 KiB."}}
	}
	lines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	var rows []DiffRow
	oldLine, newLine := 0, 0
	inHunk := false

	for _, line := range lines {
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "Index:") || strings.HasPrefix(line, "===") {
			continue
		}
		if m := reHunkHeader.FindStringSubmatch(line); m != nil {
			oldLine, _ = strconv.Atoi(m[1])
			newLine, _ = strconv.Atoi(m[3])
			oldCount := m[2]
			if oldCount == "" {
				oldCount = "1"
			}
			newCount := m[4]
			if newCount == "" {
				newCount = "1"
			}
			rows = append(rows, DiffRow{
				Kind: "meta",
				Text: fmt.Sprintf("@@ -%s,%s +%s,%s @@", m[1], oldCount, m[3], newCount),
			})
			inHunk = true
			continue
		}
		if !inHunk {
			continue
		}
		if len(rows) >= DiffMaxRows {
			rows = append(rows, DiffRow{Kind: "meta", Text: "Remaining diff omitted: 2000-line preview limit."})
			return rows
		}
		if len(line) == 0 {
			continue
		}
		switch line[0] {
		case '+':
			rows = append(rows, DiffRow{Kind: "add", Text: DiffText(line[1:]), NewLine: newLine})
			newLine++
		case '-':
			rows = append(rows, DiffRow{Kind: "remove", Text: DiffText(line[1:]), OldLine: oldLine})
			oldLine++
		case ' ':
			rows = append(rows, DiffRow{Kind: "context", Text: DiffText(line[1:]), OldLine: oldLine, NewLine: newLine})
			oldLine++
			newLine++
		case '\\':
			if len(rows) > 0 && rows[len(rows)-1].Kind != "meta" {
				rows[len(rows)-1].NoNewline = true
			}
		}
	}
	if len(rows) == 0 {
		return []DiffRow{{Kind: "meta", Text: "No content changes."}}
	}
	return rows
}

// PairRows pairs adjacent remove/add blocks for split diff rendering and word emphasis.
func PairRows(rows []DiffRow) []DiffPair {
	pairs := make([]DiffPair, 0, len(rows))
	for i := 0; i < len(rows); {
		r := &rows[i]
		switch r.Kind {
		case "meta":
			pairs = append(pairs, DiffPair{Meta: r})
			i++
		case "context":
			pairs = append(pairs, DiffPair{Left: r, Right: r})
			i++
		default:
			var removed, added []*DiffRow
			for i < len(rows) && rows[i].Kind == "remove" {
				removed = append(removed, &rows[i])
				i++
			}
			for i < len(rows) && rows[i].Kind == "add" {
				added = append(added, &rows[i])
				i++
			}
			n := max(len(removed), len(added))
			for j := 0; j < n; j++ {
				var l, rr *DiffRow
				if j < len(removed) {
					l = removed[j]
				}
				if j < len(added) {
					rr = added[j]
				}
				pairs = append(pairs, DiffPair{Left: l, Right: rr})
			}
		}
	}
	return pairs
}

// EmphasizeRows computes common-prefix/suffix inline word-level emphasis for paired remove/add lines.
func EmphasizeRows(rows []DiffRow) {
	for _, p := range PairRows(rows) {
		if p.Left == nil || p.Right == nil || p.Left.Kind != "remove" || p.Right.Kind != "add" {
			continue
		}
		if len(p.Left.Text)+len(p.Right.Text) > 4000 {
			continue
		}
		a := []rune(p.Left.Text)
		b := []rune(p.Right.Text)
		pref := 0
		for pref < len(a) && pref < len(b) && a[pref] == b[pref] {
			pref++
		}
		suff := 0
		for suff < len(a)-pref && suff < len(b)-pref && a[len(a)-1-suff] == b[len(b)-1-suff] {
			suff++
		}
		if pref < len(a)-suff {
			p.Left.Emphasis = [][2]int{{pref, len(a) - suff}}
		}
		if pref < len(b)-suff {
			p.Right.Emphasis = [][2]int{{pref, len(b) - suff}}
		}
	}
}

func splitMinWidthFromEnv() int {
	if raw := os.Getenv("SLATE_DIFF_SPLIT_MIN_WIDTH"); raw != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 60 && n <= 500 {
			return n
		}
	}
	return 100
}

// RenderDiffCard renders a Slate split or unified diff card with theme-derived RGB tints
// and word-level emphasis, matching diff-renderer.ts.
func RenderDiffCard(patch, kind string, expanded bool, width int, themeName string) []string {
	if width <= 0 {
		return nil
	}
	rows := PatchRows(patch)
	EmphasizeRows(rows)
	colors := DiffColorsForTheme(themeName)
	splitMin := splitMinWidthFromEnv()
	split := kind == "edit" && width >= splitMin

	adds, removes, maxLine := 0, 0, 1
	for _, r := range rows {
		if r.Kind == "add" {
			adds++
		} else if r.Kind == "remove" {
			removes++
		}
		if r.OldLine > maxLine {
			maxLine = r.OldLine
		}
		if r.NewLine > maxLine {
			maxLine = r.NewLine
		}
	}
	digits := len(strconv.Itoa(maxLine))
	limit := 16
	if expanded {
		limit = 400
	}

	fit := func(text string, w int, bg string) string {
		ellipsis := AnsiColor(bg, true) + AnsiColor(colors.FG, false) + "…"
		clipped := tui.TruncateToWidth(text, w, ellipsis, false)
		pad := max(0, w-tui.VisibleWidth(clipped))
		return AnsiColor(bg, true) + clipped + ansiReset + AnsiColor(bg, true) + strings.Repeat(" ", pad) + ansiReset
	}

	rowBG := func(r *DiffRow) string {
		if r == nil {
			return colors.ContextBG
		}
		switch r.Kind {
		case "add":
			return colors.AddBG
		case "remove":
			return colors.RemoveBG
		default:
			return colors.ContextBG
		}
	}

	paintCode := func(r *DiffRow) string {
		baseBG := rowBG(r)
		wordBG := colors.AddWordBG
		if r.Kind == "remove" {
			wordBG = colors.RemoveWordBG
		}
		if len(r.Emphasis) == 0 {
			return AnsiColor(baseBG, true) + AnsiColor(colors.FG, false) + r.Text
		}
		runes := []rune(r.Text)
		var out strings.Builder
		pos := 0
		for _, span := range r.Emphasis {
			s, e := span[0], span[1]
			if s < pos {
				s = pos
			}
			if e > len(runes) {
				e = len(runes)
			}
			if s > pos {
				out.WriteString(AnsiColor(baseBG, true) + AnsiColor(colors.FG, false) + string(runes[pos:s]))
			}
			if e > s {
				out.WriteString(AnsiColor(wordBG, true) + AnsiColor(colors.FG, false) + string(runes[s:e]))
			}
			pos = e
		}
		if pos < len(runes) {
			out.WriteString(AnsiColor(baseBG, true) + AnsiColor(colors.FG, false) + string(runes[pos:]))
		}
		return out.String()
	}

	cell := func(r *DiffRow, w int, side string) string {
		if r == nil {
			return fit("", w, colors.ContextBG)
		}
		sign := " "
		if r.Kind == "add" {
			sign = "+"
		} else if r.Kind == "remove" {
			sign = "-"
		}
		fmtNum := func(n int) string {
			if n <= 0 {
				return strings.Repeat(" ", digits)
			}
			return fmt.Sprintf("%*d", digits, n)
		}
		var gutter string
		switch side {
		case "old":
			gutter = fmtNum(r.OldLine)
		case "new":
			gutter = fmtNum(r.NewLine)
		default:
			gutter = fmtNum(r.OldLine) + " " + fmtNum(r.NewLine)
		}
		nl := ""
		if r.NoNewline {
			nl = ansiReset + AnsiColor(rowBG(r), true) + AnsiColor(colors.LineNumberFG, false) + " ⏎ no newline"
		}
		return fit(AnsiColor(colors.LineNumberFG, false)+gutter+" "+sign+" "+paintCode(r)+nl, w, rowBG(r))
	}

	mode := "unified"
	if split {
		mode = "split"
	}
	title := fmt.Sprintf("diff · %s · +%d -%d", mode, adds, removes)
	out := []string{fit(AnsiColor(colors.HeaderFG, false)+title, width, colors.ContextBG)}

	metaRow := func(text string) string {
		return fit(AnsiColor(colors.HeaderFG, false)+text, width, colors.ContextBG)
	}

	var total int
	if split {
		leftW := (width - 3) / 2
		rightW := width - leftW - 3
		border := AnsiColor(colors.ContextBG, true) + AnsiColor(colors.BorderFG, false) + " │ " + ansiReset
		out = append(out,
			fit(AnsiColor(colors.LineNumberFG, false)+"Before", leftW, colors.ContextBG)+
				border+
				fit(AnsiColor(colors.LineNumberFG, false)+"After", rightW, colors.ContextBG),
		)
		pairs := PairRows(rows)
		total = len(pairs)
		shown := pairs
		if len(shown) > limit {
			shown = shown[:limit]
		}
		for _, p := range shown {
			if p.Meta != nil {
				out = append(out, metaRow(p.Meta.Text))
			} else {
				out = append(out, cell(p.Left, leftW, "old")+border+cell(p.Right, rightW, "new"))
			}
		}
	} else {
		total = len(rows)
		shown := rows
		if len(shown) > limit {
			shown = shown[:limit]
		}
		for _, r := range shown {
			rr := r
			if rr.Kind == "meta" {
				out = append(out, metaRow(rr.Text))
			} else {
				out = append(out, cell(&rr, width, ""))
			}
		}
	}
	if total > limit {
		more := " · expand tool output to show more"
		if expanded {
			more = " (preview limit)"
		}
		out = append(out, metaRow(fmt.Sprintf("… %d more rows%s", total-limit, more)))
	}
	return out
}

// --- Claude Code Tool Style Renderer (port of tool-style.ts) ---

var claudeToolNames = map[string]string{
	"read":     "Read",
	"bash":     "Bash",
	"grep":     "Grep",
	"find":     "Find",
	"ls":       "Ls",
	"write":    "Write",
	"edit":     "Edit",
	"codemode": "Codemode",
	"recall":   "Recall",
}

func cleanToolText(v any) string {
	s := fmt.Sprint(v)
	if v == nil {
		s = ""
	}
	s = tui.StripTerminalSequences(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func compactArg(v any) string {
	if s, ok := v.(string); ok && len(s) > 2048 {
		return cleanToolText(s[:2048]) + "…"
	}
	return cleanToolText(v)
}

func formatToolArgs(name string, args map[string]any) string {
	if args == nil {
		return ""
	}
	pathVal := args["file_path"]
	if pathVal == nil {
		pathVal = args["path"]
	}
	switch name {
	case "read":
		out := compactArg(pathVal)
		if args["offset"] != nil || args["limit"] != nil {
			off := args["offset"]
			if off == nil {
				off = 1
			}
			out += ", offset=" + compactArg(off)
			if args["limit"] != nil {
				out += ", limit=" + compactArg(args["limit"])
			}
		}
		return out
	case "bash":
		return compactArg(args["command"])
	case "grep", "find":
		var parts []string
		if args["pattern"] != nil {
			parts = append(parts, compactArg(args["pattern"]))
		}
		if pathVal != nil {
			parts = append(parts, compactArg(pathVal))
		}
		return strings.Join(parts, ", ")
	case "ls", "write", "edit":
		return compactArg(pathVal)
	case "codemode":
		if args["title"] != nil {
			return compactArg(args["title"])
		}
		if args["description"] != nil {
			return compactArg(args["description"])
		}
		return "script"
	case "recall":
		for _, k := range []string{"query", "topic", "input"} {
			if args[k] != nil {
				return compactArg(args[k])
			}
		}
	}
	return ""
}

type ToolSummary struct {
	Lines     int
	DataLines int
	Images    int
	First     string
	Added     int
	Removed   int
	HasDiff   bool
	Patch     string
	Limited   bool
	Truncated bool
}

func SummarizeToolResult(res sdk.ToolRenderResult) ToolSummary {
	var s ToolSummary
	if res.Details != nil {
		if m, ok := res.Details.(map[string]any); ok {
			if b, _ := m["matchLimitReached"].(bool); b {
				s.Limited = true
			}
			if b, _ := m["resultLimitReached"].(bool); b {
				s.Limited = true
			}
			if b, _ := m["entryLimitReached"].(bool); b {
				s.Limited = true
			}
			if b, _ := m["linesTruncated"].(bool); b {
				s.Truncated = true
			}
			if tr, ok := m["truncation"].(map[string]any); ok {
				if b, _ := tr["truncated"].(bool); b {
					s.Truncated = true
				}
			}
			if sd, ok := m["slateDiff"].(map[string]any); ok {
				if p, ok := sd["patch"].(string); ok && p != "" {
					s.Patch = p
				}
			}
			if s.Patch == "" {
				if p, ok := m["patch"].(string); ok && p != "" {
					s.Patch = p
				} else if d, ok := m["diff"].(string); ok && d != "" {
					s.Patch = d
				}
			}
		}
	}
	for _, block := range res.Content {
		t, _ := block["type"].(string)
		if t == "image" {
			s.Images++
			continue
		}
		if t != "text" {
			continue
		}
		text, _ := block["text"].(string)
		if text == "" {
			continue
		}
		end := len(text)
		if s.Limited || s.Truncated {
			if idx := strings.LastIndex(text, "\n\n["); idx >= 0 && strings.HasSuffix(text, "]") {
				end = idx
			}
		}
		lines := strings.Count(text, "\n")
		if !strings.HasSuffix(text, "\n") {
			lines++
		}
		dataText := text[:end]
		dataLines := 0
		if len(dataText) > 0 {
			dataLines = strings.Count(dataText, "\n")
			if !strings.HasSuffix(dataText, "\n") {
				dataLines++
			}
		}
		s.Lines += lines
		s.DataLines += dataLines
		if s.First == "" {
			firstLine := text
			if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
				firstLine = firstLine[:nl]
			}
			if len(firstLine) > 240 {
				firstLine = firstLine[:240]
			}
			s.First = cleanToolText(firstLine)
		}
	}
	if s.Patch != "" {
		s.HasDiff = true
		for _, r := range PatchRows(s.Patch) {
			if r.Kind == "add" {
				s.Added++
			} else if r.Kind == "remove" {
				s.Removed++
			}
		}
	}
	return s
}

var claudeSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// InstallClaudeToolStyle registers Slate's Claude Code tool card style for
// read/bash/grep/find/ls/write/edit/codemode/recall using PiG's ToolRenderer API.
func InstallClaudeToolStyle(ext *sdk.Extension) {
	ext.ToolRenderer(func(toolName string, next func() *sdk.ToolRenderers) *sdk.ToolRenderers {
		display, ok := claudeToolNames[toolName]
		if !ok {
			return next()
		}
		isDiffTool := toolName == "write" || toolName == "edit"
		return &sdk.ToolRenderers{
			Shell: sdk.ToolRenderShellSelf,
			Call: func(ctx sdk.Context, args map[string]any, rc sdk.ToolRenderContext, width int) ([]string, error) {
				if width <= 0 {
					return nil, nil
				}
				theme := ctx.UITheme()
				if rc.Expanded {
					var raw string
					if src := args["code"]; src != nil {
						raw = fmt.Sprint(src)
					} else if src := args["source"]; src != nil {
						raw = fmt.Sprint(src)
					} else {
						raw = fmt.Sprintf("%s (%s)", display, formatToolArgs(toolName, args))
					}
					var out []string
					for _, ln := range strings.Split(raw, "\n") {
						out = append(out, tui.TruncateToWidth(cleanToolText(ln), width, "…", false))
					}
					return out, nil
				}
				status := "✓"
				color := "success"
				if rc.IsError {
					status = "✗"
					color = "error"
				} else if rc.IsPartial {
					color = "muted"
					if rc.ExecutionStarted {
						status = claudeSpinner[(time.Now().UnixMilli()/100)%int64(len(claudeSpinner))]
					} else {
						status = "·"
					}
				}
				heading := theme.Fg("toolTitle", theme.Bold(display)) + theme.Fg("muted", " ("+formatToolArgs(toolName, args)+")")
				line := theme.Fg(color, status) + " " + heading
				return []string{tui.TruncateToWidth(line, width, "…", false)}, nil
			},
			Result: func(ctx sdk.Context, res sdk.ToolRenderResult, opts sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, width int) ([]string, error) {
				if width <= 0 {
					return nil, nil
				}
				theme := ctx.UITheme()
				sum := SummarizeToolResult(res)
				terminal := !opts.IsPartial || rc.IsError
				if terminal && !rc.IsError && isDiffTool && sum.HasDiff {
					themeName := theme.Name
					if themeName == "" {
						themeName = SlateDefaultTheme
					}
					return RenderDiffCard(sum.Patch, toolName, opts.Expanded, width, themeName), nil
				}
				if opts.Expanded {
					var parts []string
					for _, block := range res.Content {
						if t, _ := block["type"].(string); t == "text" {
							if txt, _ := block["text"].(string); txt != "" {
								parts = append(parts, txt)
							}
						}
					}
					var out []string
					for _, ln := range strings.Split(strings.Join(parts, "\n"), "\n") {
						out = append(out, tui.TruncateToWidth(cleanToolText(ln), width, "…", false))
					}
					return out, nil
				}
				var text string
				switch {
				case rc.IsError:
					text = sum.First
					if text == "" {
						text = "Failed"
					}
				case opts.IsPartial:
					if rc.ExecutionStarted {
						text = "Running…"
					} else {
						text = "Pending…"
					}
				case sum.HasDiff:
					text = fmt.Sprintf("+%d -%d", sum.Added, sum.Removed)
				case toolName == "grep":
					low := strings.ToLower(sum.First)
					if strings.HasPrefix(low, "no matches") || strings.HasPrefix(low, "no results") {
						text = "No matches"
					} else {
						unit := "lines"
						if sum.DataLines == 1 {
							unit = "line"
						}
						text = fmt.Sprintf("%d %s", sum.DataLines, unit)
					}
				case toolName == "find" || toolName == "ls":
					low := strings.ToLower(sum.First)
					if strings.HasPrefix(low, "no files") || strings.HasPrefix(low, "no entries") {
						text = sum.First
					} else if sum.First == "(empty directory)" {
						text = "0 entries"
					} else if toolName == "find" {
						unit := "files"
						if sum.DataLines == 1 {
							unit = "file"
						}
						text = fmt.Sprintf("%d %s", sum.DataLines, unit)
					} else {
						unit := "entries"
						if sum.DataLines == 1 {
							unit = "entry"
						}
						text = fmt.Sprintf("%d %s", sum.DataLines, unit)
					}
				case isDiffTool:
					text = sum.First
					if text == "" {
						text = "Done"
					}
				default:
					if sum.Images > 0 && sum.Lines == 0 {
						if sum.Images == 1 {
							text = "image"
						} else {
							text = fmt.Sprintf("%d images", sum.Images)
						}
					} else {
						unit := "lines"
						if sum.Lines == 1 {
							unit = "line"
						}
						text = fmt.Sprintf("%d %s", sum.Lines, unit)
					}
				}
				var suffix strings.Builder
				if sum.Limited {
					suffix.WriteString(" · limited")
				}
				if sum.Truncated {
					suffix.WriteString(" · truncated")
				}
				if toolName == "bash" && rc.Args != nil && rc.Args["timeout"] != nil {
					fmt.Fprintf(&suffix, " · timeout=%ss", cleanToolText(rc.Args["timeout"]))
				}
				if rc.DurationMs != nil {
					fmt.Fprintf(&suffix, " · %dms", *rc.DurationMs)
				}
				var line string
				if sum.HasDiff && !rc.IsError && !opts.IsPartial {
					line = theme.Fg("muted", "└ ") + theme.Fg("success", fmt.Sprintf("+%d", sum.Added)) + " " + theme.Fg("error", fmt.Sprintf("-%d", sum.Removed)) + theme.Fg("muted", suffix.String())
				} else {
					tone := "muted"
					if rc.IsError {
						tone = "error"
					}
					line = theme.Fg(tone, "└ "+text+suffix.String())
				}
				return []string{tui.TruncateToWidth(line, width, "…", false)}, nil
			},
		}
	})
}

// --- Read Grouper (port of read-group.ts) ---

type ReadItem struct {
	ID    string
	Path  string
	Range string
}

type ReadGroup struct {
	LeadID        string
	LeadMessageID string
	Items         []ReadItem
}

type ReadGrouper struct {
	mu   sync.Mutex
	last *ReadGroup
	byID map[string]*ReadGroup
}

func NewReadGrouper() *ReadGrouper {
	return &ReadGrouper{byID: make(map[string]*ReadGroup)}
}

func (g *ReadGrouper) Reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.last = nil
	clear(g.byID)
}

func (g *ReadGrouper) SeeOther() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.last = nil
}

func (g *ReadGrouper) SeeText(msgID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last != nil && g.last.LeadMessageID == msgID {
		return
	}
	g.last = nil
}

func (g *ReadGrouper) SeeRead(item ReadItem, msgID string) *ReadGroup {
	g.mu.Lock()
	defer g.mu.Unlock()
	if existing, ok := g.byID[item.ID]; ok {
		return existing
	}
	if g.last != nil {
		g.last.Items = append(g.last.Items, item)
		g.byID[item.ID] = g.last
		return g.last
	}
	grp := &ReadGroup{LeadID: item.ID, LeadMessageID: msgID, Items: []ReadItem{item}}
	g.last = grp
	g.byID[item.ID] = grp
	return grp
}

func (g *ReadGrouper) GroupFor(id string) *ReadGroup {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.byID[id]
}

func ReadCallText(group *ReadGroup, fallback ReadItem) string {
	if group != nil && len(group.Items) > 1 {
		return fmt.Sprintf("read %d files", len(group.Items))
	}
	item := fallback
	if group != nil && len(group.Items) == 1 {
		item = group.Items[0]
	}
	return strings.TrimRight("read "+item.Path+item.Range, " ")
}

func ReadResultLines(group *ReadGroup, expanded bool) []string {
	if !expanded || group == nil || len(group.Items) < 2 {
		return nil
	}
	out := make([]string, len(group.Items))
	for i, it := range group.Items {
		out[i] = "  " + it.Path + it.Range
	}
	return out
}
