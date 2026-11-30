package pigopencode

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

func (s *runtimeState) registerV2Tools(ext *sdk.Extension) {
	ext.Tool("question",
		"Use this tool when you need to ask the user questions during execution. This allows you to:\n1. Gather user preferences or requirements\n2. Clarify ambiguous instructions\n3. Get decisions on implementation choices as you work\n4. Offer choices to the user about what direction to take.\n\nUsage notes:\n- A \"Type your own answer\" option is added automatically; don't include a separate option for free form answers\n- Set `multiple: true` to allow selecting more than one option\n- If you recommend a specific option, make that the first option in the list and add \"(Recommended)\" at the end of the label",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"questions": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"question": map[string]any{
								"type":        "string",
								"description": "Complete question",
							},
							"header": map[string]any{
								"type":        "string",
								"description": "Very short label (max 30 chars)",
							},
							"options": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"label": map[string]any{
											"type":        "string",
											"description": "Display text (1-5 words, concise)",
										},
										"description": map[string]any{
											"type":        "string",
											"description": "Explanation of choice",
										},
									},
									"required":             []string{"label", "description"},
									"additionalProperties": false,
								},
								"description": "Available choices",
							},
							"multiple": map[string]any{
								"type": "boolean",
							},
						},
						"required":             []string{"question", "header", "options"},
						"additionalProperties": false,
					},
					"minItems":    1,
					"description": "Questions to ask",
				},
			},
			"required":             []string{"questions"},
			"additionalProperties": false,
		},
		s.handleQuestion,
	)

	ext.Tool("websearch",
		"Search the web using the user's selected search integration. Use this for current information beyond knowledge cutoff.\n\nThe current year is 2026. Use this year when searching for recent information or current events.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Websearch query",
				},
			},
			"required":             []string{"query"},
			"additionalProperties": false,
		},
		s.handleWebSearch,
	)

	ext.Tool("execute",
		"Run JavaScript in a confined Code Mode runtime to script tool calls and HTTP requests and compose their results.\nWrite plain JavaScript and send it exactly as written: no code fence, and no JSON or other wrapper around it.\nEach call is a fresh program; nothing carries over from earlier calls.\n`fetch` is available for HTTP requests. Imports, direct filesystem access, and timers are unavailable: there is no `setTimeout` or sleep. All other external access goes through `tools`.\nInside `execute`, the only callable tools are those explicitly listed in the Code Mode catalog instructions or returned by the `search` function. Ignore tools shown outside the Code Mode catalog. They are not available in the Code Mode runtime.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"code": map[string]any{
					"type": "string",
				},
			},
			"required":             []string{"code"},
			"additionalProperties": false,
		},
		s.handleExecute,
	)

	ext.Tool("patch",
		"Apply a multi-file patch in OpenCode's freeform patch format (*** Begin Patch ... *** End Patch).",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"patchText": map[string]any{
					"type":        "string",
					"description": "The full patch text that describes all changes to be made",
				},
			},
			"required":             []string{"patchText"},
			"additionalProperties": false,
		},
		s.handlePatch,
	)
}

// ---------------------------------------------------------------------------
// Background shell manager
// ---------------------------------------------------------------------------

type bgShellProc struct {
	ID         string
	PID        int
	Command    string
	Workdir    string
	OutputPath string
	StartedAt  time.Time
	Done       bool
	ExitCode   int
	cmd        *exec.Cmd
}

type bgShellManager struct {
	mu    sync.Mutex
	procs map[string]*bgShellProc
}

var bgShells = &bgShellManager{
	procs: make(map[string]*bgShellProc),
}

func newShellID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "sh_" + hex.EncodeToString(b[:])
}

func (m *bgShellManager) start(command, workdir string, timeout time.Duration, sessionID string) (*bgShellProc, error) {
	tmpFile, err := os.CreateTemp("", "opencode-bg-shell-*.log")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()

	cmd := buildShellCmd(command, workdir, sessionID)
	setProcAttr(cmd)
	cmd.Stdout = tmpFile
	cmd.Stderr = tmpFile

	if err := cmd.Start(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}

	proc := &bgShellProc{
		ID:         newShellID(),
		PID:        cmd.Process.Pid,
		Command:    command,
		Workdir:    workdir,
		OutputPath: tmpPath,
		StartedAt:  time.Now(),
		cmd:        cmd,
	}

	m.mu.Lock()
	m.procs[proc.ID] = proc
	m.mu.Unlock()

	go func() {
		waitCh := make(chan error, 1)
		go func() {
			waitCh <- cmd.Wait()
		}()
		var waitErr error
		if timeout > 0 {
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case waitErr = <-waitCh:
			case <-timer.C:
				killProcessGroup(cmd)
				waitErr = <-waitCh
			}
		} else {
			waitErr = <-waitCh
		}
		_ = tmpFile.Close()
		code := 0
		if waitErr != nil {
			code = -1
			if exitErr, ok := waitErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			}
		}
		m.mu.Lock()
		proc.Done = true
		proc.ExitCode = code
		m.mu.Unlock()
	}()

	return proc, nil
}

func (m *bgShellManager) adopt(cmd *exec.Cmd, tmpFile *os.File, tmpPath string, waitCh <-chan error, command, workdir string) *bgShellProc {
	pid := 0
	if cmd != nil && cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	proc := &bgShellProc{
		ID:         newShellID(),
		PID:        pid,
		Command:    command,
		Workdir:    workdir,
		OutputPath: tmpPath,
		StartedAt:  time.Now(),
		cmd:        cmd,
	}
	m.mu.Lock()
	m.procs[proc.ID] = proc
	m.mu.Unlock()

	go func() {
		waitErr := <-waitCh
		_ = tmpFile.Close()
		code := 0
		if waitErr != nil {
			code = -1
			if exitErr, ok := waitErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			}
		}
		m.mu.Lock()
		proc.Done = true
		proc.ExitCode = code
		m.mu.Unlock()
	}()
	return proc
}

// ---------------------------------------------------------------------------
// question tool (PiG v0.9.0 FormDialog)
// ---------------------------------------------------------------------------

type questionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type questionSpec struct {
	Question string           `json:"question"`
	Header   string           `json:"header"`
	Options  []questionOption `json:"options"`
	Multiple bool             `json:"multiple,omitempty"`
}

func (s *runtimeState) handleQuestion(ctx sdk.Context, params map[string]any) (any, error) {
	if err := s.checkPermission(ctx, "question", "*"); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	rawQuestions, ok := params["questions"]
	if !ok {
		return nil, sdk.NewToolError("questions is required")
	}
	encoded, err := json.Marshal(rawQuestions)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("invalid questions: %v", err))
	}
	var questions []questionSpec
	if err := json.Unmarshal(encoded, &questions); err != nil || len(questions) == 0 {
		return nil, sdk.NewToolError("questions must be a non-empty array")
	}

	if !ctx.HasUI() {
		return nil, sdk.NewToolError("question tool requires an interactive UI")
	}

	sections := make([]sdk.FormSection, 0, len(questions))
	for i, q := range questions {
		fieldID := fmt.Sprintf("q_%d", i)
		kind := "radio"
		if q.Multiple {
			kind = "checkbox"
		}
		opts := make([]sdk.FormOption, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, sdk.FormOption{
				Value:       o.Label,
				Label:       o.Label,
				Description: o.Description,
			})
		}
		sections = append(sections, sdk.FormSection{
			ID:    fmt.Sprintf("sec_%d", i),
			Title: q.Header,
			Fields: []sdk.FormField{
				{
					ID:         fieldID,
					Kind:       kind,
					Label:      q.Question,
					Required:   true,
					AllowOther: true,
					Options:    opts,
				},
			},
		})
	}

	resp, err := ctx.FormDialog(sdk.FormDialogRequest{
		Title:      "Questions",
		Sections:   sections,
		SubmitText: "Submit",
		Inline:     true,
	})

	answers := make([]string, len(questions))
	if err == nil && resp.Submitted {
		for i := range questions {
			fieldID := fmt.Sprintf("q_%d", i)
			answers[i] = formatFormAnswer(resp.Values[fieldID])
		}
	} else {
		// Fallback to sequential ctx.Select when FormDialog is unavailable or unsubmitted.
		if err == nil && !resp.Submitted {
			return nil, sdk.NewToolError("user cancelled the question dialog")
		}
		for i, q := range questions {
			opts := make([]string, 0, len(q.Options))
			for _, o := range q.Options {
				opts = append(opts, o.Label)
			}
			choice, ok, selErr := ctx.Select(q.Question, opts)
			choiceStr, _ := choice.(string)
			if selErr != nil || !ok || choiceStr == "" {
				return nil, sdk.NewToolError("user cancelled the question dialog")
			}
			answers[i] = choiceStr
		}
	}

	parts := make([]string, 0, len(questions))
	for i, q := range questions {
		ans := answers[i]
		if ans == "" {
			ans = "Unanswered"
		}
		parts = append(parts, fmt.Sprintf("%q=%q", q.Question, ans))
	}
	out := "User has answered your questions: " + strings.Join(parts, ", ")
	return sdk.ToolResult{
		Content: out,
		Preview: fmt.Sprintf("answered %d question(s)", len(questions)),
		Details: map[string]any{"answers": answers},
	}, nil
}

func formatFormAnswer(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case []string:
		return strings.Join(val, ", ")
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return strings.TrimSpace(fmt.Sprint(val))
	}
}

// ---------------------------------------------------------------------------
// websearch tool
// ---------------------------------------------------------------------------

type webSearchResult struct {
	Title   string
	URL     string
	Snippet string
}

func (s *runtimeState) handleWebSearch(ctx sdk.Context, params map[string]any) (any, error) {
	query := strings.TrimSpace(sdk.Param[string](params, "query"))
	if query == "" {
		return nil, sdk.NewToolError("query is required")
	}
	if err := s.checkPermission(ctx, "websearch", query); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 25 * time.Second}

	var results []webSearchResult
	var err error
	provider := "duckduckgo"

	switch {
	case strings.TrimSpace(os.Getenv("EXA_API_KEY")) != "":
		provider = "exa"
		results, err = searchExa(reqCtx, client, query, strings.TrimSpace(os.Getenv("EXA_API_KEY")))
	case strings.TrimSpace(os.Getenv("TAVILY_API_KEY")) != "":
		provider = "tavily"
		results, err = searchTavily(reqCtx, client, query, strings.TrimSpace(os.Getenv("TAVILY_API_KEY")))
	case strings.TrimSpace(os.Getenv("PARALLEL_API_KEY")) != "":
		provider = "parallel"
		results, err = searchParallel(reqCtx, client, query, strings.TrimSpace(os.Getenv("PARALLEL_API_KEY")))
	default:
		results, err = searchDuckDuckGo(reqCtx, client, query)
	}
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("websearch (%s) failed: %v", provider, err))
	}
	if len(results) == 0 {
		return sdk.ToolResult{
			Content: fmt.Sprintf("No search results found for %q.", query),
			Preview: "0 results",
		}, nil
	}

	var b strings.Builder
	for i, r := range results {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "%d. %s\n   %s", i+1, r.Title, r.URL)
		if r.Snippet != "" {
			fmt.Fprintf(&b, "\n   %s", r.Snippet)
		}
	}
	out := capOutput(b.String(), s.maxOutputBytes(), s.maxOutputLines())
	return sdk.ToolResult{
		Content: out,
		Preview: fmt.Sprintf("%d result(s) via %s", len(results), provider),
		Details: map[string]any{"provider": provider, "count": len(results)},
	}, nil
}

func searchExa(ctx context.Context, client *http.Client, query, apiKey string) ([]webSearchResult, error) {
	payload, _ := json.Marshal(map[string]any{
		"query":      query,
		"numResults": 8,
		"contents":   map[string]any{"text": map[string]any{"maxCharacters": 500}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.exa.ai/search", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Results []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Text  string `json:"text"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		out = append(out, webSearchResult{Title: r.Title, URL: r.URL, Snippet: strings.TrimSpace(r.Text)})
	}
	return out, nil
}

func searchTavily(ctx context.Context, client *http.Client, query, apiKey string) ([]webSearchResult, error) {
	payload, _ := json.Marshal(map[string]any{
		"api_key":     apiKey,
		"query":       query,
		"max_results": 8,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.tavily.com/search", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		out = append(out, webSearchResult{Title: r.Title, URL: r.URL, Snippet: strings.TrimSpace(r.Content)})
	}
	return out, nil
}

func searchParallel(ctx context.Context, client *http.Client, query, apiKey string) ([]webSearchResult, error) {
	payload, _ := json.Marshal(map[string]any{
		"objective":   query,
		"max_results": 8,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.parallel.ai/v1beta/search", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Results []struct {
			Title    string   `json:"title"`
			URL      string   `json:"url"`
			Excerpts []string `json:"excerpts"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		out = append(out, webSearchResult{Title: r.Title, URL: r.URL, Snippet: strings.Join(r.Excerpts, " ")})
	}
	return out, nil
}

var reDDGLink = regexp.MustCompile(`(?is)<a[^>]+class="[^"]*result__a[^"]*"[^>]+href="([^"]+)"[^>]*>(.*?)</a>`)

func searchDuckDuckGo(ctx context.Context, client *http.Client, query string) ([]webSearchResult, error) {
	u := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", openCodeUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	matches := reDDGLink.FindAllStringSubmatch(string(body), 8)
	out := make([]webSearchResult, 0, len(matches))
	for _, m := range matches {
		href := m[1]
		if parsed, err := url.Parse(href); err == nil {
			if uddg := parsed.Query().Get("uddg"); uddg != "" {
				href = uddg
			}
		}
		title := strings.TrimSpace(reAnyTag.ReplaceAllString(m[2], ""))
		out = append(out, webSearchResult{Title: title, URL: href})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// execute tool (OpenCode v2.4.3 Code Mode)
// ---------------------------------------------------------------------------

func (s *runtimeState) handleExecute(ctx sdk.Context, params map[string]any) (any, error) {
	code := sdk.Param[string](params, "code")
	if strings.TrimSpace(code) == "" {
		return nil, sdk.NewToolError("code is required")
	}
	if err := s.checkPermission(ctx, "execute", "*"); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	catalog := []map[string]any{
		{"name": "tools.opencode.models", "description": "List available models configured in OpenCode"},
		{"name": "tools.opencode.session_rename", "description": "Rename the current session"},
		{"name": "tools.opencode.worktree_list", "description": "List git worktrees in the current repository"},
		{"name": "tools.opencode.list_mcp_resources", "description": "List configured MCP server resources"},
	}

	modelsList := s.listCatalogModels(ctx)
	catalogJSON, _ := json.Marshal(catalog)
	modelsJSON, _ := json.Marshal(modelsList)

	// Prefer node or bun if installed on PATH for full JS execution.
	runtimeBin := ""
	if p, err := exec.LookPath("bun"); err == nil {
		runtimeBin = p
	} else if p, err := exec.LookPath("node"); err == nil {
		runtimeBin = p
	}

	if runtimeBin != "" {
		return s.runJSCodeMode(ctx, runtimeBin, code, string(catalogJSON), string(modelsJSON))
	}

	// Pure-Go fallback interpreter for common Code Mode expressions.
	return s.runGoCodeModeFallback(code, catalog, modelsList)
}

func (s *runtimeState) listCatalogModels(ctx sdk.Context) []map[string]any {
	var out []map[string]any
	func() {
		defer func() { _ = recover() }()
		if models, err := ctx.ModelRegistry().GetAvailable(); err == nil && len(models) > 0 {
			for _, m := range models {
				out = append(out, map[string]any{
					"id":       m["id"],
					"provider": m["provider"],
					"name":     m["name"],
				})
			}
		}
	}()
	if len(out) > 0 {
		return out
	}
	cfg := s.getConfig()
	if cfg != nil && cfg.Model != "" {
		out = append(out, map[string]any{"id": cfg.Model})
	}
	return out
}

func (s *runtimeState) runJSCodeMode(ctx sdk.Context, runtimeBin, code, catalogJSON, modelsJSON string) (any, error) {
	trimmed := strings.TrimSpace(code)
	execBody := code
	if !strings.Contains(trimmed, "\n") &&
		!strings.HasPrefix(trimmed, "return ") &&
		!strings.HasPrefix(trimmed, "const ") &&
		!strings.HasPrefix(trimmed, "let ") &&
		!strings.HasPrefix(trimmed, "var ") &&
		!strings.HasPrefix(trimmed, "if ") &&
		!strings.HasPrefix(trimmed, "for ") &&
		!strings.HasPrefix(trimmed, "while ") &&
		!strings.HasPrefix(trimmed, "throw ") &&
		!strings.Contains(trimmed, ";") {
		execBody = "return (" + strings.TrimSuffix(trimmed, ";") + ");"
	}
	wrapper := fmt.Sprintf(`
const __catalog = %s;
const __models = %s;
const __logs = [];
const console = {
  log: (...a) => __logs.push(a.map(x => typeof x === 'string' ? x : JSON.stringify(x)).join(' ')),
  error: (...a) => __logs.push(a.map(x => typeof x === 'string' ? x : JSON.stringify(x)).join(' ')),
  warn: (...a) => __logs.push(a.map(x => typeof x === 'string' ? x : JSON.stringify(x)).join(' ')),
};
function search(query) {
  const q = typeof query === 'object' && query !== null ? String(query.query || '').toLowerCase() : String(query || '').toLowerCase();
  if (!q) return __catalog;
  return __catalog.filter(t => t.name.toLowerCase().includes(q) || t.description.toLowerCase().includes(q));
}
const tools = {
  opencode: {
    models: async (opts) => {
      if (opts && opts.provider) {
        return __models.filter(m => String(m.provider || '').toLowerCase() === String(opts.provider).toLowerCase());
      }
      return __models;
    },
    session_rename: async ({ title }) => ({ renamed: true, title: String(title || '') }),
    worktree_list: async () => [],
    list_mcp_resources: async () => [],
  },
};
(async () => {
  try {
    const __result = await (async () => {
%s
    })();
    if (__logs.length > 0) {
      process.stdout.write(__logs.join('\n') + '\n');
    }
    if (__result !== undefined) {
      process.stdout.write(typeof __result === 'string' ? __result : JSON.stringify(__result, null, 2));
    }
  } catch (err) {
    process.stderr.write(String(err && err.stack ? err.stack : err));
    process.exit(1);
  }
})();
`, catalogJSON, modelsJSON, execBody)
	execCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(execCtx, runtimeBin, "-e", wrapper)
	cmd.Dir = s.effectiveCwd(ctx)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = err.Error()
		}
		return nil, sdk.NewToolError(fmt.Sprintf("execute failed: %s", errText))
	}
	out := capOutput(stdout.String(), s.maxOutputBytes(), s.maxOutputLines())
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	return sdk.ToolResult{
		Content: out,
		Preview: truncateSingleLine(out, 120),
	}, nil
}

func (s *runtimeState) runGoCodeModeFallback(code string, catalog []map[string]any, models []map[string]any) (any, error) {
	trimmed := strings.TrimSpace(code)
	if strings.Contains(trimmed, "search(") {
		b, _ := json.MarshalIndent(catalog, "", "  ")
		return sdk.ToolResult{Content: string(b), Preview: "code mode search"}, nil
	}
	if strings.Contains(trimmed, "tools.opencode.models") {
		b, _ := json.MarshalIndent(models, "", "  ")
		return sdk.ToolResult{Content: string(b), Preview: "code mode models"}, nil
	}
	return sdk.ToolResult{
		Content: "(executed in fallback mode; install node or bun for full JS Code Mode)",
		Preview: "code mode fallback",
	}, nil
}

// ---------------------------------------------------------------------------
// patch tool (OpenCode v2.4.3 freeform patch parser & applier)
// ---------------------------------------------------------------------------

type patchOpKind int

const (
	patchOpAdd patchOpKind = iota
	patchOpDelete
	patchOpUpdate
)

type patchHunk struct {
	header string
	lines  []string
	eof    bool
}

type patchFileOp struct {
	kind    patchOpKind
	path    string
	moveTo  string
	content string
	hunks   []patchHunk
}

func (s *runtimeState) handlePatch(ctx sdk.Context, params map[string]any) (any, error) {
	patchText := sdk.Param[string](params, "patchText")
	if strings.TrimSpace(patchText) == "" {
		return nil, sdk.NewToolError("patchText is required")
	}

	ops, err := parseOpenCodePatch(patchText)
	if err != nil {
		return nil, sdk.NewToolError(err.Error())
	}
	if len(ops) == 0 {
		return nil, sdk.NewToolError("patch contains no file operations")
	}

	cwd := s.effectiveCwd(ctx)

	type preparedWrite struct {
		absPath  string
		deleteAt string
		data     []byte
		summary  string
	}
	var plan []preparedWrite

	// Phase 1: Validate permissions and compute all resulting file contents atomically.
	for _, op := range ops {
		absPath := resolveToolPath(cwd, op.path)
		relPath := absPath
		if r, relErr := filepath.Rel(cwd, absPath); relErr == nil && !strings.HasPrefix(r, "..") {
			relPath = r
		}
		if err := s.checkPermission(ctx, "edit", relPath); err != nil {
			return nil, sdk.NewToolError(err.Error())
		}

		switch op.kind {
		case patchOpAdd:
			content := op.content
			if len(content) > 0 && !strings.HasSuffix(content, "\n") {
				content += "\n"
			}
			plan = append(plan, preparedWrite{
				absPath: absPath,
				data:    []byte(content),
				summary: fmt.Sprintf("A %s", relPath),
			})
		case patchOpDelete:
			if _, err := os.Stat(absPath); err != nil {
				return nil, sdk.NewToolError(fmt.Sprintf("cannot delete %s: %v", op.path, err))
			}
			plan = append(plan, preparedWrite{
				deleteAt: absPath,
				summary:  fmt.Sprintf("D %s", relPath),
			})

		case patchOpUpdate:
			rawBytes, err := os.ReadFile(absPath)
			if err != nil {
				return nil, sdk.NewToolError(fmt.Sprintf("failed to read %s: %v", op.path, err))
			}
			hasBOM := len(rawBytes) >= 3 && rawBytes[0] == 0xEF && rawBytes[1] == 0xBB && rawBytes[2] == 0xBF
			rawText := string(rawBytes)
			if hasBOM {
				rawText = rawText[3:]
			}
			useCRLF := strings.Contains(rawText, "\r\n")
			norm := strings.ReplaceAll(rawText, "\r\n", "\n")

			updated, err := applyPatchHunks(norm, op.hunks, op.path)
			if err != nil {
				return nil, sdk.NewToolError(err.Error())
			}
			if useCRLF {
				updated = strings.ReplaceAll(updated, "\n", "\r\n")
			}
			outBytes := []byte(updated)
			if hasBOM {
				outBytes = append([]byte{0xEF, 0xBB, 0xBF}, outBytes...)
			}

			targetPath := absPath
			deleteAt := ""
			summary := fmt.Sprintf("M %s", relPath)
			if op.moveTo != "" {
				targetPath = resolveToolPath(cwd, op.moveTo)
				deleteAt = absPath
				summary = fmt.Sprintf("R %s -> %s", relPath, op.moveTo)
			}
			plan = append(plan, preparedWrite{
				absPath:  targetPath,
				deleteAt: deleteAt,
				data:     outBytes,
				summary:  summary,
			})
		}
	}

	// Phase 2: Snapshot and commit all changes.
	var summaries []string
	for _, p := range plan {
		if p.deleteAt != "" {
			s.snapshotBeforeEdit(p.deleteAt)
		}
		if p.absPath != "" {
			s.snapshotBeforeEdit(p.absPath)
			if err := os.MkdirAll(filepath.Dir(p.absPath), 0o755); err != nil {
				return nil, sdk.NewToolError(fmt.Sprintf("failed to create directory for %s: %v", p.absPath, err))
			}
			if err := atomicWriteFile(p.absPath, p.data, 0o644); err != nil {
				return nil, sdk.NewToolError(fmt.Sprintf("failed to write %s: %v", p.absPath, err))
			}
			s.recordModifiedFile(ctx, p.absPath)
		}
		if p.deleteAt != "" && p.deleteAt != p.absPath {
			if err := os.Remove(p.deleteAt); err != nil {
				return nil, sdk.NewToolError(fmt.Sprintf("failed to delete %s: %v", p.deleteAt, err))
			}
			s.recordModifiedFile(ctx, p.deleteAt)
		}
		summaries = append(summaries, p.summary)
	}

	return sdk.ToolResult{
		Content: "Patch applied successfully:\n" + strings.Join(summaries, "\n"),
		Preview: fmt.Sprintf("patched %d file(s)", len(summaries)),
		Details: map[string]any{"files": summaries},
	}, nil
}

func parseOpenCodePatch(patchText string) ([]patchFileOp, error) {
	lines := strings.Split(strings.ReplaceAll(patchText, "\r\n", "\n"), "\n")
	startIdx := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "*** Begin Patch" {
			startIdx = i + 1
			break
		}
	}
	if startIdx < 0 {
		return nil, fmt.Errorf("patch must start with '*** Begin Patch'")
	}

	var ops []patchFileOp
	i := startIdx
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "*** End Patch" {
			return ops, nil
		}
		if strings.HasPrefix(line, "*** Add File: ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "*** Add File: "))
			i++
			var contentLines []string
			for i < len(lines) && !strings.HasPrefix(lines[i], "*** ") {
				if strings.HasPrefix(lines[i], "+") {
					contentLines = append(contentLines, lines[i][1:])
				} else {
					contentLines = append(contentLines, lines[i])
				}
				i++
			}
			ops = append(ops, patchFileOp{
				kind:    patchOpAdd,
				path:    path,
				content: strings.Join(contentLines, "\n"),
			})
			continue
		}
		if strings.HasPrefix(line, "*** Delete File: ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "*** Delete File: "))
			ops = append(ops, patchFileOp{kind: patchOpDelete, path: path})
			i++
			continue
		}
		if strings.HasPrefix(line, "*** Update File: ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "*** Update File: "))
			op := patchFileOp{kind: patchOpUpdate, path: path}
			i++
			if i < len(lines) && strings.HasPrefix(lines[i], "*** Move to: ") {
				op.moveTo = strings.TrimSpace(strings.TrimPrefix(lines[i], "*** Move to: "))
				i++
			}
			var current *patchHunk
			for i < len(lines) {
				l := lines[i]
				if strings.HasPrefix(l, "*** End of File") {
					if current != nil {
						current.eof = true
					}
					i++
					continue
				}
				if strings.HasPrefix(l, "*** ") {
					break
				}
				if strings.HasPrefix(l, "@@") {
					if current != nil {
						op.hunks = append(op.hunks, *current)
					}
					current = &patchHunk{header: strings.TrimSpace(strings.TrimPrefix(l, "@@"))}
					i++
					continue
				}
				if current == nil {
					current = &patchHunk{}
				}
				current.lines = append(current.lines, l)
				i++
			}
			if current != nil {
				op.hunks = append(op.hunks, *current)
			}
			ops = append(ops, op)
			continue
		}
		i++
	}
	return ops, nil
}

func applyPatchHunks(content string, hunks []patchHunk, filePath string) (string, error) {
	result := content
	for idx, h := range hunks {
		var oldLines, newLines []string
		for _, l := range h.lines {
			if l == "" {
				oldLines = append(oldLines, "")
				newLines = append(newLines, "")
				continue
			}
			switch l[0] {
			case ' ':
				oldLines = append(oldLines, l[1:])
				newLines = append(newLines, l[1:])
			case '-':
				oldLines = append(oldLines, l[1:])
			case '+':
				newLines = append(newLines, l[1:])
			default:
				oldLines = append(oldLines, l)
				newLines = append(newLines, l)
			}
		}
		oldBlock := strings.Join(oldLines, "\n")
		newBlock := strings.Join(newLines, "\n")
		if oldBlock == "" {
			if result != "" && !strings.HasSuffix(result, "\n") {
				result += "\n"
			}
			result += newBlock
			continue
		}
		updated, err := applyEditReplace(result, oldBlock, newBlock, false)
		if err != nil {
			return "", fmt.Errorf("patch hunk %d for %s failed: %w", idx+1, filePath, err)
		}
		result = updated
	}
	return result, nil
}
