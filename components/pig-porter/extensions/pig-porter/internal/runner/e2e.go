package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

// ToolEvent captures the parsed execution record for one tool call from PiG/omp `--mode json` output.
type ToolEvent struct {
	CallID   string
	ToolName string
	IsError  bool
	Text     string
	Details  any
}

// ParsedAgentEvents summarizes tool executions and final assistant text extracted from `--mode json` JSONL.
type ParsedAgentEvents struct {
	ByCallID  map[string]ToolEvent
	ByTool    map[string][]ToolEvent
	FinalText string
	AllEvents []map[string]any
}

// ParseAgentJSONEvents parses PiG/omp `--mode json` stdout lines, extracting `tool_execution_start`,
// `tool_execution_end` (indexed by call ID and tool name), and the final assistant message text.
func ParseAgentJSONEvents(stdout string) ParsedAgentEvents {
	parsed := ParsedAgentEvents{
		ByCallID: make(map[string]ToolEvent),
		ByTool:   make(map[string][]ToolEvent),
	}

	var streamedAssistant strings.Builder
	var lastAssistantText string

	for _, line := range strings.Split(stdout, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || !strings.HasPrefix(s, "{") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(s), &ev); err != nil {
			continue
		}
		parsed.AllEvents = append(parsed.AllEvents, ev)

		evType, _ := ev["type"].(string)
		switch evType {
		case "tool_execution_start":
			tcid := firstString(ev, "toolCallId", "tool_call_id")
			tname := firstString(ev, "toolName", "tool_name")
			if tcid != "" {
				rec := parsed.ByCallID[tcid]
				rec.CallID = tcid
				if tname != "" {
					rec.ToolName = tname
				}
				parsed.ByCallID[tcid] = rec
			}

		case "tool_execution_end":
			tcid := firstString(ev, "toolCallId", "tool_call_id")
			tname := firstString(ev, "toolName", "tool_name")
			isErr, _ := ev["isError"].(bool)
			if !isErr {
				isErr, _ = ev["is_error"].(bool)
			}
			var details any
			text := extractToolResultText(ev["result"], &details)

			rec := parsed.ByCallID[tcid]
			rec.CallID = tcid
			if tname != "" {
				rec.ToolName = tname
			}
			rec.IsError = isErr
			rec.Text = text
			rec.Details = details
			if tcid != "" {
				parsed.ByCallID[tcid] = rec
			}
			if rec.ToolName != "" {
				parsed.ByTool[rec.ToolName] = append(parsed.ByTool[rec.ToolName], rec)
			}

		case "message_update":
			if delta := extractAssistantDelta(ev); delta != "" {
				streamedAssistant.WriteString(delta)
			}

		case "message_end", "turn_end":
			if msg, ok := ev["message"].(map[string]any); ok {
				if role, _ := msg["role"].(string); role == "assistant" {
					if txt := extractMessageText(msg); txt != "" {
						lastAssistantText = txt
					}
				}
			}

		case "agent_end":
			if msgs, ok := ev["messages"].([]any); ok {
				for _, item := range msgs {
					m, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if role, _ := m["role"].(string); role == "assistant" {
						if txt := extractMessageText(m); txt != "" {
							lastAssistantText = txt
						}
					}
				}
			}
		}
	}

	if lastAssistantText != "" {
		parsed.FinalText = lastAssistantText
	} else if streamedAssistant.Len() > 0 {
		parsed.FinalText = streamedAssistant.String()
	} else {
		parsed.FinalText = strings.TrimSpace(stdout)
	}
	return parsed
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func extractToolResultText(raw any, detailsOut *any) string {
	switch v := raw.(type) {
	case string:
		return v
	case map[string]any:
		if detailsOut != nil {
			*detailsOut = v["details"]
		}
		if content, ok := v["content"].([]any); ok {
			var parts []string
			for _, item := range content {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if t, _ := m["type"].(string); t == "text" {
					if txt, ok := m["text"].(string); ok {
						parts = append(parts, txt)
					}
				}
			}
			return strings.Join(parts, "\n")
		}
		if txt, ok := v["text"].(string); ok {
			return txt
		}
	}
	return ""
}

func extractAssistantDelta(ev map[string]any) string {
	sub, ok := ev["assistantMessageEvent"].(map[string]any)
	if !ok {
		return ""
	}
	subType, _ := sub["type"].(string)
	if subType == "text_delta" {
		if delta, ok := sub["delta"].(string); ok {
			return delta
		}
	}
	return ""
}

func extractMessageText(msg map[string]any) string {
	switch c := msg["content"].(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if t, _ := m["type"].(string); t == "text" {
				if txt, ok := m["text"].(string); ok {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// RunScenario executes one offline real-binary E2E scenario in an isolated sandbox
// against a deterministic loopback mock LLM and evaluates all ExpectSpec assertions.
func RunScenario(ctx context.Context, binary string, suite *spec.Suite, sc spec.Scenario, deps RunnerDeps) CaseResult {
	return runScenarioWithBaseDir(ctx, "", false, binary, suite, sc, deps)
}

func runScenarioWithBaseDir(ctx context.Context, baseDir string, keep bool, binary string, suite *spec.Suite, sc spec.Scenario, deps RunnerDeps) CaseResult {
	start := time.Now()
	res := CaseResult{
		ID:          sc.ID,
		Kind:        "e2e",
		Description: sc.Description,
		Status:      StatusPass,
	}

	fail := func(msg string) CaseResult {
		res.Status = StatusFail
		res.Failures = append(res.Failures, msg)
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	if deps.NewSandbox == nil || deps.NewMockLLM == nil {
		return fail("runner deps incomplete: NewSandbox and NewMockLLM are required")
	}

	rootBase := baseDir
	ownsTemp := false
	if rootBase == "" {
		var err error
		rootBase, err = os.MkdirTemp("", "porter-e2e-*")
		if err != nil {
			return fail(fmt.Sprintf("create temp dir: %v", err))
		}
		ownsTemp = true
	}

	sb, err := deps.NewSandbox(rootBase, "e2e-"+sc.ID)
	if err != nil {
		if ownsTemp && !keep {
			_ = os.RemoveAll(rootBase)
		}
		return fail(fmt.Sprintf("create sandbox: %v", err))
	}
	res.SandboxDir = sb.WorkDir()
	defer func() {
		_ = sb.Close()
		if ownsTemp && !keep {
			_ = os.RemoveAll(rootBase)
		}
	}()

	protocol := sc.Protocol
	if protocol == "" && suite != nil {
		protocol = suite.Protocol
	}
	if protocol == "" {
		protocol = "openai"
	}

	model := spec.ModelSpec{}.Defaults()
	if suite != nil {
		model = suite.Model.Defaults()
	}

	marker := fmt.Sprintf("[PORTER_E2E_%s]", sc.ID)
	llm, err := deps.NewMockLLM(MockLLMConfig{
		Protocol:        protocol,
		Model:           model,
		ParentMarker:    marker,
		Turns:           sc.Turns,
		ChildTurns:      sc.ChildTurns,
		PredictionReply: sc.PredictionReply,
	})
	if err != nil {
		return fail(fmt.Sprintf("start mock LLM: %v", err))
	}
	defer func() { _ = llm.Close() }()

	trust := true
	if sc.TrustWorkspace != nil {
		trust = *sc.TrustWorkspace
	}

	if err := sb.WriteModelsAndConfig(llm.BaseURL(protocol), protocol, model, trust); err != nil {
		return fail(fmt.Sprintf("write models/config: %v", err))
	}
	if len(sc.HomeFiles) > 0 {
		if err := sb.SeedFiles(sb.HomeDir(), expandTemplateMap(sc.HomeFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed homeFiles: %v", err))
		}
	}
	if len(sc.AgentFiles) > 0 {
		if err := sb.SeedFiles(sb.AgentDir(), expandTemplateMap(sc.AgentFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed agentFiles: %v", err))
		}
	}
	if len(sc.WorkspaceFiles) > 0 {
		if err := sb.SeedFiles(sb.WorkDir(), expandTemplateMap(sc.WorkspaceFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed workspaceFiles: %v", err))
		}
	}
	if sc.InitGit {
		if err := sb.InitGitRepo(); err != nil {
			return fail(fmt.Sprintf("init git repo: %v", err))
		}
	}

	prompt := strings.TrimSpace(sc.Prompt)
	if prompt == "" {
		prompt = marker + " Execute scripted E2E scenario."
	} else if !strings.Contains(prompt, marker) {
		prompt = marker + " " + prompt
	}
	args := buildPrintArgs(model, sc.ExtraArgs, prompt)
	env := sb.CleanEnv(sc.Env)

	timeout := 60 * time.Second
	if sc.TimeoutSec > 0 {
		timeout = time.Duration(sc.TimeoutSec) * time.Second
	}

	cmdRes, runErr := sb.RunCmd(ctx, binary, args, env, timeout)
	res.ExitCode = cmdRes.ExitCode
	res.LeakedPIDs = append([]int(nil), cmdRes.LeakedPIDs...)
	res.NetAttempts = append([]NetAttempt(nil), sb.NetAttempts()...)

	if runErr != nil {
		res.Failures = append(res.Failures, fmt.Sprintf("execute binary: %v", runErr))
	}
	if cmdRes.TimedOut {
		res.Failures = append(res.Failures, fmt.Sprintf("command timed out after %s", timeout))
	}

	events := ParseAgentJSONEvents(cmdRes.Stdout)
	reqs := llm.Snapshot()

	expectFailures := evaluateExpect(sc.Expect, cmdRes, events, reqs, res.NetAttempts, sb)
	res.Failures = append(res.Failures, expectFailures...)

	if len(res.Failures) > 0 {
		res.Status = StatusFail
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res
}

func buildPrintArgs(model spec.ModelSpec, extraArgs []string, prompt string) []string {
	args := []string{
		"-p",
		"--mode", "json",
		"--model", fmt.Sprintf("%s/%s", model.Provider, model.ID),
		"--approve",
		"--no-extensions",
		"--no-context-files",
		"--no-skills",
	}
	hasSessionFlag := false
	for _, a := range extraArgs {
		if a == "--continue" || a == "-c" || a == "--session" || strings.HasPrefix(a, "--session=") || a == "--no-session" {
			hasSessionFlag = true
			break
		}
	}
	if !hasSessionFlag {
		args = append(args, "--no-session")
	}
	args = append(args, extraArgs...)
	args = append(args, prompt)
	return args
}

func evaluateExpect(
	exp spec.ExpectSpec,
	cmdRes CommandResult,
	events ParsedAgentEvents,
	reqs []RecordedLLMRequest,
	netAttempts []NetAttempt,
	sb SandboxEnv,
) []string {
	var failures []string

	wantExit := 0
	if exp.ExitCode != nil {
		wantExit = *exp.ExitCode
	}
	if cmdRes.ExitCode != wantExit {
		stderrPreview := strings.TrimSpace(cmdRes.Stderr)
		if len(stderrPreview) > 300 {
			stderrPreview = stderrPreview[:300] + "..."
		}
		failures = append(failures, fmt.Sprintf("exit code %d, want %d (stderr=%q)", cmdRes.ExitCode, wantExit, stderrPreview))
	}

	parentTools := make(map[string]struct{})
	childTools := make(map[string]struct{})
	var allRawBodies strings.Builder
	for _, r := range reqs {
		allRawBodies.WriteString(r.RawBody)
		allRawBodies.WriteByte('\n')
		if r.Role == "child" {
			for _, t := range r.ToolNames {
				childTools[t] = struct{}{}
			}
		} else {
			for _, t := range r.ToolNames {
				parentTools[t] = struct{}{}
			}
		}
	}

	for _, want := range exp.ToolsPresent {
		if _, ok := parentTools[want]; !ok {
			failures = append(failures, fmt.Sprintf("expected advertised tool %q not present in LLM request tools", want))
		}
	}
	for _, forbid := range exp.ToolsAbsent {
		if _, ok := parentTools[forbid]; ok {
			failures = append(failures, fmt.Sprintf("forbidden tool %q was advertised in LLM request tools", forbid))
		}
	}
	for _, want := range exp.ChildToolsPresent {
		if _, ok := childTools[want]; !ok {
			failures = append(failures, fmt.Sprintf("expected child advertised tool %q not present in child LLM request tools", want))
		}
	}

	for _, sub := range exp.FinalTextContains {
		if !strings.Contains(events.FinalText, sub) {
			failures = append(failures, fmt.Sprintf("final text missing %q (got %q)", sub, truncateText(events.FinalText, 240)))
		}
	}
	for _, sub := range exp.FinalTextNotContains {
		if sub != "" && strings.Contains(events.FinalText, sub) {
			failures = append(failures, fmt.Sprintf("final text contains forbidden substring %q", sub))
		}
	}

	// Deterministic order over map assertions.
	if len(exp.ToolResultContains) > 0 {
		keys := sortedMapKeys(exp.ToolResultContains)
		for _, k := range keys {
			needle := exp.ToolResultContains[k]
			matchedEvents := lookupToolEvents(events, k)
			if len(matchedEvents) == 0 {
				failures = append(failures, fmt.Sprintf("toolResultContains[%q]: no tool_execution_end recorded for %q", k, k))
				continue
			}
			found := false
			var lastText string
			for _, te := range matchedEvents {
				lastText = te.Text
				if strings.Contains(te.Text, needle) {
					found = true
					break
				}
			}
			if !found {
				failures = append(failures, fmt.Sprintf("toolResultContains[%q]: missing %q (got %q)", k, needle, truncateText(lastText, 240)))
			}
		}
	}

	if len(exp.ToolResultIsError) > 0 {
		keys := sortedBoolMapKeys(exp.ToolResultIsError)
		for _, k := range keys {
			wantErr := exp.ToolResultIsError[k]
			matchedEvents := lookupToolEvents(events, k)
			if len(matchedEvents) == 0 {
				failures = append(failures, fmt.Sprintf("toolResultIsError[%q]: no tool_execution_end recorded for %q", k, k))
				continue
			}
			matched := false
			for _, te := range matchedEvents {
				if te.IsError == wantErr {
					matched = true
					break
				}
			}
			if !matched {
				failures = append(failures, fmt.Sprintf("toolResultIsError[%q]: got isError=%v, want %v", k, matchedEvents[len(matchedEvents)-1].IsError, wantErr))
			}
		}
	}

	bodies := allRawBodies.String()
	for _, needle := range exp.RequestBodyContains {
		if !strings.Contains(bodies, needle) {
			failures = append(failures, fmt.Sprintf("LLM request bodies missing %q", needle))
		}
	}

	for _, rel := range exp.FilesExist {
		full := resolveExpectPath(rel, sb)
		if _, err := os.Stat(full); err != nil {
			failures = append(failures, fmt.Sprintf("filesExist %q: %v", rel, err))
		}
	}
	for _, rel := range exp.FilesAbsent {
		full := resolveExpectPath(rel, sb)
		if _, err := os.Stat(full); err == nil {
			failures = append(failures, fmt.Sprintf("filesAbsent %q: file unexpectedly exists at %s", rel, full))
		}
	}
	if len(exp.FilesContain) > 0 {
		keys := sortedMapKeys(exp.FilesContain)
		for _, rel := range keys {
			needle := exp.FilesContain[rel]
			full := resolveExpectPath(rel, sb)
			raw, err := os.ReadFile(full)
			if err != nil {
				failures = append(failures, fmt.Sprintf("filesContain %q: %v", rel, err))
				continue
			}
			if !strings.Contains(string(raw), needle) {
				failures = append(failures, fmt.Sprintf("filesContain %q: missing %q", rel, needle))
			}
		}
	}

	requireZeroNet := true
	if exp.RequireZeroNet != nil {
		requireZeroNet = *exp.RequireZeroNet
	}
	if requireZeroNet && len(netAttempts) > 0 {
		failures = append(failures, fmt.Sprintf("expected 0 external network attempts, observed %d (%+v)", len(netAttempts), netAttempts))
	}

	requireZeroLeaks := true
	if exp.RequireZeroLeaks != nil {
		requireZeroLeaks = *exp.RequireZeroLeaks
	}
	if requireZeroLeaks && len(cmdRes.LeakedPIDs) > 0 {
		failures = append(failures, fmt.Sprintf("expected 0 leaked PIDs, observed %v", cmdRes.LeakedPIDs))
	}

	return failures
}

func lookupToolEvents(events ParsedAgentEvents, key string) []ToolEvent {
	if ev, ok := events.ByCallID[key]; ok {
		return []ToolEvent{ev}
	}
	if list, ok := events.ByTool[key]; ok && len(list) > 0 {
		return list
	}
	return nil
}

func resolveExpectPath(p string, sb SandboxEnv) string {
	expanded := expandTemplateString(p, sb)
	if filepath.IsAbs(expanded) {
		return expanded
	}
	return filepath.Join(sb.WorkDir(), filepath.FromSlash(expanded))
}

func expandTemplateString(s string, sb SandboxEnv) string {
	repl := strings.NewReplacer(
		"{{HOME}}", sb.HomeDir(),
		"{{WORK}}", sb.WorkDir(),
		"{{WORK_DIR}}", sb.WorkDir(),
		"{{AGENT_DIR}}", sb.AgentDir(),
		"{{PIG_HOME}}", sb.PigHomeDir(),
		"{{TMP}}", sb.TmpDir(),
		"{{TMP_DIR}}", sb.TmpDir(),
		"{{PROXY}}", sb.ProxyURL(),
		"{{PROXY_URL}}", sb.ProxyURL(),
	)
	return repl.Replace(s)
}

func expandTemplateMap(in map[string]string, sb SandboxEnv) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[expandTemplateString(k, sb)] = expandTemplateString(v, sb)
	}
	return out
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedBoolMapKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
