package pigopencode

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	defaultSubagentDepth = 1
	maxSubagentDepthCap  = 3
	maxSubagentSteps     = 8
)

type subagentSession struct {
	ID       string
	Agent    string
	Child    *sdk.AgentSession
	Messages []map[string]any
}

// handleTask is a backward-compatible v1 alias that delegates to handleSubagent.
func (s *runtimeState) handleTask(ctx sdk.Context, params map[string]any) (any, error) {
	normalized := make(map[string]any, len(params))
	for k, v := range params {
		normalized[k] = v
	}
	if _, ok := normalized["agent"]; !ok {
		if st, ok := params["subagent_type"]; ok {
			normalized["agent"] = st
		}
	}
	if _, ok := normalized["sessionID"]; !ok {
		if tid, ok := params["task_id"]; ok {
			normalized["sessionID"] = tid
		}
	}
	return s.handleSubagent(ctx, normalized)
}

// handleSubagent implements OpenCode v2.4.3's `subagent` tool using PiG v0.9.0's
// real ctx.CreateAgentSession(...) with custom OpenCode tools, falling back cleanly
// to authenticated ctx.Complete when CreateAgentSession is unavailable (e.g. unit tests).
func (s *runtimeState) handleSubagent(ctx sdk.Context, params map[string]any) (any, error) {
	agentName := strings.TrimSpace(sdk.Param[string](params, "agent"))
	if agentName == "" {
		agentName = strings.TrimSpace(sdk.Param[string](params, "subagent_type"))
	}
	description := strings.TrimSpace(sdk.Param[string](params, "description"))
	prompt := strings.TrimSpace(sdk.Param[string](params, "prompt"))
	modelSpecArg := strings.TrimSpace(sdk.Param[string](params, "model"))
	sessionID := strings.TrimSpace(sdk.Param[string](params, "sessionID"))
	if sessionID == "" {
		sessionID = strings.TrimSpace(sdk.Param[string](params, "task_id"))
	}

	if agentName == "" || description == "" || prompt == "" {
		return nil, sdk.NewToolError("agent, description, and prompt are required")
	}

	cfg := s.getConfig()
	if err := s.validateSubagentTarget(agentName, cfg); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}
	if err := s.checkPermission(ctx, "subagent", agentName); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	depthLimit := cfg.ExperimentalInt("subagent_depth", defaultSubagentDepth)
	if depthLimit < 1 {
		depthLimit = defaultSubagentDepth
	}
	if depthLimit > maxSubagentDepthCap {
		depthLimit = maxSubagentDepthCap
	}

	s.mu.Lock()
	if s.subagentDepth >= depthLimit {
		s.mu.Unlock()
		return nil, sdk.NewToolError(fmt.Sprintf("maximum subagent recursion depth (%d) exceeded", depthLimit))
	}
	s.subagentDepth++
	var sess *subagentSession
	if sessionID != "" {
		sess = s.subagentSessions[sessionID]
	}
	if sess == nil {
		if sessionID == "" {
			sessionID = newSubagentSessionID()
		}
		sess = &subagentSession{
			ID:    sessionID,
			Agent: agentName,
		}
		s.subagentSessions[sessionID] = sess
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if s.subagentDepth > 0 {
			s.subagentDepth--
		}
		s.mu.Unlock()
	}()

	cwd := s.effectiveCwd(ctx)
	providerID, modelID, thinkingVariant := resolveSubagentModel(ctx, agentName, modelSpecArg, cfg)

	// Resolve model object from PiG's ModelRegistry.
	var resolvedModel map[string]any
	if providerID != "" && modelID != "" {
		if m, err := safeFindModel(ctx, providerID, modelID); err == nil && m != nil {
			resolvedModel = m
		}
	}

	systemPrompt := BuildSystemPromptWithModel(cwd, providerID, modelID, agentName, false, cfg)

	// Primary path: PiG v0.9.0 real child agent session.
	output, status, childErr := s.runWithChildSession(ctx, sess, cwd, agentName, systemPrompt, prompt, resolvedModel, thinkingVariant)
	if childErr != nil {
		// Fallback path for hostless/unit-test environments: authenticated ctx.Complete loop.
		output, status = s.runWithCompleteFallback(ctx, sess, agentName, systemPrompt, prompt, resolvedModel, providerID, modelID)
	}

	if strings.TrimSpace(output) == "" {
		output = "(subagent returned no text output)"
	}

	formatted := fmt.Sprintf("<task id=%q status=%q agent=%q>\n<task_result>\n%s\n</task_result>\n</task>",
		sessionID, status, agentName, output)
	return sdk.ToolResult{
		Content: formatted,
		Preview: fmt.Sprintf("%s (%s: %s)", description, agentName, status),
		Details: map[string]any{
			"sessionID": sessionID,
			"task_id":   sessionID,
			"agent":     agentName,
			"status":    status,
			"output":    output,
		},
	}, nil
}

func (s *runtimeState) validateSubagentTarget(agentName string, cfg *OpenCodeConfig) error {
	if bi, ok := BuiltinAgents()[agentName]; ok {
		if bi.Mode == "primary" {
			return fmt.Errorf("agent %q is a primary agent and cannot be invoked as a subagent", agentName)
		}
		return nil
	}
	if cfg != nil {
		if custom, ok := cfg.CustomAgents[agentName]; ok {
			if strings.EqualFold(custom.Mode, "primary") {
				return fmt.Errorf("agent %q is a primary agent and cannot be invoked as a subagent", agentName)
			}
			return nil
		}
	}
	return fmt.Errorf("unknown subagent %q", agentName)
}

func resolveSubagentModel(ctx sdk.Context, agentName, override string, cfg *OpenCodeConfig) (providerID, modelID, variant string) {
	spec := strings.TrimSpace(override)
	if spec == "" && cfg != nil {
		if custom, ok := cfg.CustomAgents[agentName]; ok && strings.TrimSpace(custom.Model) != "" {
			spec = strings.TrimSpace(custom.Model)
		}
	}
	if spec != "" {
		if hash := strings.IndexByte(spec, '#'); hash >= 0 {
			variant = strings.TrimSpace(spec[hash+1:])
			spec = strings.TrimSpace(spec[:hash])
		}
		if slash := strings.IndexByte(spec, '/'); slash >= 0 {
			providerID = strings.TrimSpace(spec[:slash])
			modelID = strings.TrimSpace(spec[slash+1:])
		} else {
			modelID = spec
		}
	}
	if providerID == "" {
		providerID = safeModelProvider(ctx)
	}
	if modelID == "" {
		modelID = safeModelID(ctx)
	}
	return providerID, modelID, variant
}

func (s *runtimeState) runWithChildSession(
	ctx sdk.Context,
	sess *subagentSession,
	cwd, agentName, systemPrompt, prompt string,
	resolvedModel map[string]any,
	thinkingVariant string,
) (string, string, error) {
	s.mu.RLock()
	child := sess.Child
	s.mu.RUnlock()

	if child == nil {
		sp := systemPrompt
		opts := sdk.CreateAgentSessionOptions{
			Cwd:           cwd,
			Model:         resolvedModel,
			ThinkingLevel: thinkingVariant,
			NoTools:       "builtin",
			InMemory:      true,
			CustomTools:   s.buildSubagentCustomTools(agentName),
			Settings: map[string]any{
				"compaction": map[string]any{"enabled": false},
			},
			Resources: sdk.ResourceOptions{
				NoExtensions:      true,
				NoSkills:          true,
				NoPromptTemplates: true,
				NoThemes:          true,
				NoContextFiles:    true,
				SystemPrompt:      &sp,
			},
		}
		var err error
		child, err = safeCreateAgentSession(ctx, opts)
		if err != nil {
			return "", "error", err
		}
		s.mu.Lock()
		sess.Child = child
		s.mu.Unlock()
	}

	if err := child.Prompt(context.Background(), prompt); err != nil {
		return fmt.Sprintf("subagent prompt failed: %v", err), "error", nil
	}

	msgs, err := child.Messages()
	if err != nil {
		return fmt.Sprintf("subagent finished but failed to read messages: %v", err), "error", nil
	}

	out := extractLastAssistantText(msgs)
	return out, "completed", nil
}

func (s *runtimeState) buildSubagentCustomTools(agentName string) []sdk.ToolDefinition {
	readTool := sdk.ToolDefinition{
		Name:        "read",
		Label:       "Read",
		Description: "Read the contents of a file or directory.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "File or directory to read"},
				"offset": map[string]any{"type": "integer", "description": "1-based line offset"},
				"limit":  map[string]any{"type": "integer", "description": "Max lines to read"},
			},
			"required": []string{"path"},
		},
		Execute: s.handleRead,
	}
	globTool := sdk.ToolDefinition{
		Name:        "glob",
		Label:       "Glob",
		Description: "Search file paths using a glob pattern.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string"},
				"path":    map[string]any{"type": "string"},
				"hidden":  map[string]any{"type": "boolean"},
				"limit":   map[string]any{"type": "integer"},
			},
			"required": []string{"pattern"},
		},
		Execute: s.handleGlob,
	}
	grepTool := sdk.ToolDefinition{
		Name:        "grep",
		Label:       "Grep",
		Description: "Search file contents using regular expressions or literal text.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"pattern":       map[string]any{"type": "string"},
				"path":          map[string]any{"type": "string"},
				"include":       map[string]any{"type": "string"},
				"literal":       map[string]any{"type": "boolean"},
				"caseSensitive": map[string]any{"type": "boolean"},
				"limit":         map[string]any{"type": "integer"},
			},
			"required": []string{"pattern"},
		},
		Execute: s.handleGrep,
	}
	shellTool := sdk.ToolDefinition{
		Name:        "shell",
		Label:       "Shell",
		Description: "Execute a shell command.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"command":     map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"timeout":     map[string]any{"type": "number"},
				"workdir":     map[string]any{"type": "string"},
			},
			"required": []string{"command"},
		},
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			if agentName == "explore" {
				cmd := sdk.Param[string](params, "command")
				if isMutatingBashCommand(cmd) {
					return nil, sdk.NewToolError("explore subagent may only run read-only shell commands")
				}
			}
			return s.handleShell(ctx, params)
		},
	}
	webfetchTool := sdk.ToolDefinition{
		Name:        "webfetch",
		Label:       "WebFetch",
		Description: "Fetch content from a URL.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"url":     map[string]any{"type": "string"},
				"format":  map[string]any{"type": "string"},
				"timeout": map[string]any{"type": "number"},
			},
			"required": []string{"url"},
		},
		Execute: s.handleWebFetch,
	}

	tools := []sdk.ToolDefinition{readTool, globTool, grepTool, shellTool, webfetchTool}
	if agentName != "explore" {
		tools = append(tools,
			sdk.ToolDefinition{
				Name:        "edit",
				Label:       "Edit",
				Description: "Edit a file by replacing exact text.",
				Parameters: sdk.Schema{
					"type": "object",
					"properties": map[string]any{
						"path":       map[string]any{"type": "string"},
						"oldString":  map[string]any{"type": "string"},
						"newString":  map[string]any{"type": "string"},
						"replaceAll": map[string]any{"type": "boolean"},
					},
					"required": []string{"path", "oldString", "newString"},
				},
				Execute: s.handleEdit,
			},
			sdk.ToolDefinition{
				Name:        "write",
				Label:       "Write",
				Description: "Write a file to the filesystem.",
				Parameters: sdk.Schema{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string"},
						"content": map[string]any{"type": "string"},
					},
					"required": []string{"path", "content"},
				},
				Execute: s.handleWrite,
			},
		)
	}
	return tools
}

func (s *runtimeState) runWithCompleteFallback(
	ctx sdk.Context,
	sess *subagentSession,
	agentName, systemPrompt, prompt string,
	resolvedModel map[string]any,
	providerID, modelID string,
) (string, string) {
	s.mu.Lock()
	sess.Messages = append(sess.Messages, map[string]any{
		"role":    "user",
		"content": prompt,
	})
	messagesCopy := make([]map[string]any, len(sess.Messages))
	copy(messagesCopy, sess.Messages)
	s.mu.Unlock()

	modelSpec := resolvedModel
	if modelSpec == nil {
		modelSpec = map[string]any{
			"id":       modelID,
			"provider": providerID,
		}
	}

	var auth map[string]any
	if a, err := safeGetModelAuth(ctx, modelSpec); err == nil && a != nil {
		auth = a
	}

	var finalText string
	status := "completed"

	for range maxSubagentSteps {
		req := map[string]any{
			"systemPrompt": systemPrompt,
			"messages":     messagesCopy,
		}
		raw, err := ctx.Complete(modelSpec, req, auth)
		if err != nil {
			status = "error"
			finalText = fmt.Sprintf("subagent completion failed: %v", err)
			break
		}

		text, toolCalls := extractCompletionResult(raw)
		if text != "" {
			finalText = text
		}
		if len(toolCalls) == 0 {
			messagesCopy = append(messagesCopy, map[string]any{
				"role":    "assistant",
				"content": finalText,
			})
			break
		}

		messagesCopy = append(messagesCopy, map[string]any{
			"role":    "assistant",
			"content": finalText,
		})
		for _, tc := range toolCalls {
			toolOut := s.runSubagentTool(ctx, agentName, tc.Name, tc.Args)
			messagesCopy = append(messagesCopy, map[string]any{
				"role":    "user",
				"content": fmt.Sprintf("Tool %s result:\n%s", tc.Name, toolOut),
			})
		}
	}

	s.mu.Lock()
	sess.Messages = messagesCopy
	s.mu.Unlock()
	return finalText, status
}

func extractLastAssistantText(msgs []map[string]any) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		role, _ := m["role"].(string)
		if role != "assistant" {
			continue
		}
		if s, ok := m["content"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		if blocks, ok := m["content"].([]any); ok {
			var parts []string
			for _, b := range blocks {
				bm, ok := b.(map[string]any)
				if !ok {
					continue
				}
				if bm["type"] == "text" {
					if t, ok := bm["text"].(string); ok && t != "" {
						parts = append(parts, t)
					}
				}
			}
			if len(parts) > 0 {
				return strings.TrimSpace(strings.Join(parts, "\n"))
			}
		}
	}
	return ""
}

func safeCreateAgentSession(ctx sdk.Context, opts sdk.CreateAgentSessionOptions) (sess *sdk.AgentSession, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("host unavailable: %v", r)
		}
	}()
	return ctx.CreateAgentSession(opts)
}

func safeFindModel(ctx sdk.Context, providerID, modelID string) (m map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("host unavailable: %v", r)
		}
	}()
	return ctx.ModelRegistry().Find(providerID, modelID)
}

func safeGetModelAuth(ctx sdk.Context, model map[string]any) (a map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("host unavailable: %v", r)
		}
	}()
	return ctx.ModelRegistry().GetApiKeyAndHeaders(model)
}

func safeModelID(ctx sdk.Context) string {
	defer func() { _ = recover() }()
	return ctx.Model()
}

type parsedToolCall struct {
	Name string
	Args map[string]any
}

func extractCompletionResult(raw json.RawMessage) (string, []parsedToolCall) {
	if len(raw) == 0 {
		return "", nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return strings.TrimSpace(string(raw)), nil
	}

	var texts []string
	var calls []parsedToolCall

	if s, ok := obj["text"].(string); ok && s != "" {
		texts = append(texts, s)
	}
	if content, ok := obj["content"].(string); ok && content != "" {
		texts = append(texts, content)
	}
	if blocks, ok := obj["content"].([]any); ok {
		for _, b := range blocks {
			m, ok := b.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "text":
				if t, ok := m["text"].(string); ok && t != "" {
					texts = append(texts, t)
				}
			case "toolCall", "tool_use":
				name, _ := m["name"].(string)
				args, _ := m["arguments"].(map[string]any)
				if args == nil {
					args, _ = m["input"].(map[string]any)
				}
				if name != "" {
					calls = append(calls, parsedToolCall{Name: name, Args: args})
				}
			}
		}
	}
	return strings.Join(texts, "\n"), calls
}

func (s *runtimeState) runSubagentTool(ctx sdk.Context, subagentType, toolName string, args map[string]any) string {
	if subagentType == "explore" {
		switch toolName {
		case "edit", "write", "patch", "todowrite", "task", "subagent":
			return fmt.Sprintf("error: tool %q is not allowed in explore subagent", toolName)
		}
	}

	var (
		res any
		err error
	)
	switch toolName {
	case "read":
		res, err = s.handleRead(ctx, args)
	case "glob":
		res, err = s.handleGlob(ctx, args)
	case "grep":
		res, err = s.handleGrep(ctx, args)
	case "bash", "shell":
		res, err = s.handleShell(ctx, args)
	case "webfetch":
		res, err = s.handleWebFetch(ctx, args)
	case "edit":
		res, err = s.handleEdit(ctx, args)
	case "write":
		res, err = s.handleWrite(ctx, args)
	case "skill":
		res, err = s.handleSkill(ctx, args)
	default:
		return fmt.Sprintf("error: unknown subagent tool %q", toolName)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	if tr, ok := res.(sdk.ToolResult); ok {
		return tr.Content
	}
	return fmt.Sprint(res)
}

func newSubagentSessionID() string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return "ses_" + hex.EncodeToString(buf[:])
}
