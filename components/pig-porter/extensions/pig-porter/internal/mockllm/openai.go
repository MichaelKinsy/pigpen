package mockllm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type openAIRequest struct {
	Model    string          `json:"model"`
	Stream   bool            `json:"stream"`
	Messages []openAIMessage `json:"messages"`
	Tools    []openAITool    `json:"tools"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function *struct {
		Name string `json:"name"`
	} `json:"function"`
	Name string `json:"name"`
}

func parseOpenAIMeta(raw []byte) (parsedMeta, error) {
	var req openAIRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return parsedMeta{}, err
		}
	}

	toolNames := make([]string, 0, len(req.Tools))
	for _, t := range req.Tools {
		if t.Function != nil && t.Function.Name != "" {
			toolNames = append(toolNames, t.Function.Name)
		} else if t.Name != "" {
			toolNames = append(toolNames, t.Name)
		}
	}

	var sysParts []string
	var userTexts []string
	var lastUser string
	for _, m := range req.Messages {
		txt := extractContentText(m.Content)
		switch m.Role {
		case "system", "developer":
			if txt != "" {
				sysParts = append(sysParts, txt)
			}
		case "user":
			userTexts = append(userTexts, txt)
			lastUser = txt
		}
	}
	if lastUser == "" && len(req.Messages) > 0 {
		lastUser = extractContentText(req.Messages[len(req.Messages)-1].Content)
	}

	return parsedMeta{
		model:         req.Model,
		stream:        req.Stream,
		toolNames:     toolNames,
		systemPrompt:  strings.Join(sysParts, "\n\n"),
		userTexts:     userTexts,
		lastUserText:  lastUser,
		messagesCount: len(req.Messages),
	}, nil
}

func (s *Server) handleOpenAI(w http.ResponseWriter, r *http.Request, rawBytes []byte) {
	meta, err := parseOpenAIMeta(rawBytes)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"message": fmt.Sprintf("invalid json: %v", err)},
		})
		return
	}

	routed, done := s.routeAndBegin(r.URL.Path, string(rawBytes), meta)
	defer done()

	applyTurnDelay(r.Context(), routed.turn.DelayMs)

	if routed.turn.StatusCode >= 400 {
		writeInjectedError(w, routed.turn.StatusCode, routed.turn.ErrorBody)
		return
	}

	chunkID := fmt.Sprintf("chatcmpl-%s-%d", routed.role, routed.turnSeq)
	if meta.stream {
		writeOpenAISSE(w, chunkID, routed)
		return
	}
	writeOpenAIJSON(w, chunkID, routed)
}

func writeOpenAIJSON(w http.ResponseWriter, id string, routed routedTurn) {
	msg := map[string]any{
		"role": "assistant",
	}
	if routed.turn.Text != "" || len(routed.turn.ToolCalls) == 0 {
		msg["content"] = routed.turn.Text
	} else {
		msg["content"] = nil
	}
	if routed.turn.Thinking != "" {
		msg["reasoning_content"] = routed.turn.Thinking
	}

	finishReason := "stop"
	if len(routed.turn.ToolCalls) > 0 {
		finishReason = "tool_calls"
		tcList := make([]map[string]any, 0, len(routed.turn.ToolCalls))
		for _, tc := range routed.turn.ToolCalls {
			tcList = append(tcList, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": marshalArgsJSON(tc.Arguments),
				},
			})
		}
		msg["tool_calls"] = tcList
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": 1,
		"model":   routed.model,
		"choices": []map[string]any{
			{
				"index":         0,
				"message":       msg,
				"finish_reason": finishReason,
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     64,
			"completion_tokens": 16,
			"total_tokens":      80,
		},
	})
}

func writeOpenAISSE(w http.ResponseWriter, id string, routed routedTurn) {
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusOK)

	emit := func(delta map[string]any, finishReason any) bool {
		chunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   routed.model,
			"choices": []map[string]any{
				{
					"index":         0,
					"delta":         delta,
					"finish_reason": finishReason,
				},
			},
		}
		raw, err := json.Marshal(chunk)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !emit(map[string]any{"role": "assistant", "content": ""}, nil) {
		return
	}
	if routed.turn.Thinking != "" {
		if !emit(map[string]any{"reasoning_content": routed.turn.Thinking}, nil) {
			return
		}
	}
	if routed.turn.Text != "" {
		if !emit(map[string]any{"content": routed.turn.Text}, nil) {
			return
		}
	}

	finishReason := "stop"
	if len(routed.turn.ToolCalls) > 0 {
		finishReason = "tool_calls"
		for i, tc := range routed.turn.ToolCalls {
			argsStr := marshalArgsJSON(tc.Arguments)
			if !emit(map[string]any{
				"tool_calls": []map[string]any{
					{
						"index": i,
						"id":    tc.ID,
						"type":  "function",
						"function": map[string]any{
							"name":      tc.Name,
							"arguments": argsStr,
						},
					},
				},
			}, nil) {
				return
			}
		}
	}

	if !emit(map[string]any{}, finishReason) {
		return
	}

	usageChunk := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": 1,
		"model":   routed.model,
		"choices": []any{},
		"usage": map[string]any{
			"prompt_tokens":     64,
			"completion_tokens": 16,
			"total_tokens":      80,
		},
	}
	if raw, err := json.Marshal(usageChunk); err == nil {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}
