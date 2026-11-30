package pigopencode

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	maxSubagentDepth = 3
	maxSubagentSteps = 8
)

type subagentSession struct {
	ID       string
	Agent    string
	Messages []map[string]any
}

func (s *runtimeState) handleTask(ctx sdk.Context, params map[string]any) (any, error) {
	description := strings.TrimSpace(sdk.Param[string](params, "description"))
	prompt := strings.TrimSpace(sdk.Param[string](params, "prompt"))
	subagentType := strings.TrimSpace(sdk.Param[string](params, "subagent_type"))
	taskID := strings.TrimSpace(sdk.Param[string](params, "task_id"))

	if description == "" || prompt == "" || subagentType == "" {
		return nil, sdk.NewToolError("description, prompt, and subagent_type are required")
	}
	if err := s.checkPermission(ctx, "task", subagentType); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	s.mu.Lock()
	if s.subagentDepth >= maxSubagentDepth {
		s.mu.Unlock()
		return nil, sdk.NewToolError(fmt.Sprintf("maximum subagent recursion depth (%d) exceeded", maxSubagentDepth))
	}
	s.subagentDepth++
	var sess *subagentSession
	if taskID != "" {
		sess = s.subagentSessions[taskID]
	}
	if sess == nil {
		if taskID == "" {
			taskID = newTaskID()
		}
		sess = &subagentSession{
			ID:    taskID,
			Agent: subagentType,
		}
		s.subagentSessions[taskID] = sess
	}
	sess.Messages = append(sess.Messages, map[string]any{
		"role":    "user",
		"content": prompt,
	})
	messagesCopy := make([]map[string]any, len(sess.Messages))
	copy(messagesCopy, sess.Messages)
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if s.subagentDepth > 0 {
			s.subagentDepth--
		}
		s.mu.Unlock()
	}()

	cwd := s.effectiveCwd(ctx)
	cfg := s.getConfig()
	modelID := ctx.Model()
	providerID := ctx.ModelProvider()
	if custom, ok := cfg.CustomAgents[subagentType]; ok && custom.Model != "" {
		modelID = custom.Model
	}

	systemPrompt := BuildSystemPrompt(cwd, modelID, subagentType, cfg)
	if subagentType == "explore" {
		systemPrompt += "\n\nYou are running as a read-only explore subagent. Do not modify files."
	}

	modelSpec := map[string]any{
		"id":       modelID,
		"provider": providerID,
	}

	var finalText string
	state := "completed"

	for step := 0; step < maxSubagentSteps; step++ {
		req := map[string]any{
			"systemPrompt": systemPrompt,
			"messages":     messagesCopy,
		}
		raw, err := ctx.Complete(modelSpec, req, nil)
		if err != nil {
			state = "error"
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

		// Execute requested tools within subagent permissions and continue loop.
		messagesCopy = append(messagesCopy, map[string]any{
			"role":    "assistant",
			"content": finalText,
		})
		for _, tc := range toolCalls {
			toolOut := s.runSubagentTool(ctx, subagentType, tc.Name, tc.Args)
			messagesCopy = append(messagesCopy, map[string]any{
				"role":    "user",
				"content": fmt.Sprintf("Tool %s result:\n%s", tc.Name, toolOut),
			})
		}
	}

	s.mu.Lock()
	sess.Messages = messagesCopy
	s.mu.Unlock()

	if strings.TrimSpace(finalText) == "" {
		finalText = "(subagent returned no text output)"
	}

	formatted := fmt.Sprintf("<task id=%q state=%q>\n<task_result>\n%s\n</task_result>\n</task>", taskID, state, finalText)
	return sdk.ToolResult{
		Content: formatted,
		Preview: fmt.Sprintf("%s (%s: %s)", description, subagentType, state),
		Details: map[string]any{
			"task_id":       taskID,
			"subagent_type": subagentType,
			"state":         state,
		},
	}, nil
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
	// Explore subagent is strictly read-only.
	if subagentType == "explore" {
		switch toolName {
		case "edit", "write", "todowrite", "task":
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
	case "bash":
		res, err = s.handleBash(ctx, args)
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

func newTaskID() string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return "task_" + hex.EncodeToString(buf[:])
}
