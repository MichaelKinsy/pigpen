package mockllm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type anthropicRequest struct {
	Model    string             `json:"model"`
	Stream   bool               `json:"stream"`
	System   any                `json:"system"`
	Messages []anthropicMessage `json:"messages"`
	Tools    []anthropicTool    `json:"tools"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicTool struct {
	Name string `json:"name"`
}

func parseAnthropicMeta(raw []byte) (parsedMeta, error) {
	var req anthropicRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return parsedMeta{}, err
		}
	}

	toolNames := make([]string, 0, len(req.Tools))
	for _, t := range req.Tools {
		if t.Name != "" {
			toolNames = append(toolNames, t.Name)
		}
	}

	sysPrompt := extractContentText(req.System)
	var userTexts []string
	var lastUser string
	for _, m := range req.Messages {
		txt := extractContentText(m.Content)
		if m.Role == "user" {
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
		systemPrompt:  strings.TrimSpace(sysPrompt),
		userTexts:     userTexts,
		lastUserText:  lastUser,
		messagesCount: len(req.Messages),
	}, nil
}

func (s *Server) handleAnthropic(w http.ResponseWriter, r *http.Request, rawBytes []byte) {
	meta, err := parseAnthropicMeta(rawBytes)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "invalid_request_error", "message": fmt.Sprintf("invalid json: %v", err)},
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

	msgID := fmt.Sprintf("msg_%s_%d", routed.role, routed.turnSeq)
	if meta.stream {
		writeAnthropicSSE(w, msgID, routed)
		return
	}
	writeAnthropicJSON(w, msgID, routed)
}

func writeAnthropicJSON(w http.ResponseWriter, msgID string, routed routedTurn) {
	content := make([]map[string]any, 0, 2+len(routed.turn.ToolCalls))
	if routed.turn.Thinking != "" {
		content = append(content, map[string]any{
			"type":      "thinking",
			"thinking":  routed.turn.Thinking,
			"signature": "porter-sig",
		})
	}
	if routed.turn.Text != "" || (len(routed.turn.ToolCalls) == 0 && routed.turn.Thinking == "") {
		content = append(content, map[string]any{
			"type": "text",
			"text": routed.turn.Text,
		})
	}

	stopReason := "end_turn"
	if len(routed.turn.ToolCalls) > 0 {
		stopReason = "tool_use"
		for _, tc := range routed.turn.ToolCalls {
			input := tc.Arguments
			if input == nil {
				input = map[string]any{}
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Name,
				"input": input,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"model":         routed.model,
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  64,
			"output_tokens": 16,
		},
	})
}

func writeAnthropicSSE(w http.ResponseWriter, msgID string, routed routedTurn) {
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusOK)

	emit := func(eventName string, payload map[string]any) bool {
		raw, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !emit("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         routed.model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  64,
				"output_tokens": 1,
			},
		},
	}) {
		return
	}

	blockIdx := 0

	if routed.turn.Thinking != "" {
		if !emit("content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": blockIdx,
			"content_block": map[string]any{
				"type":     "thinking",
				"thinking": "",
			},
		}) {
			return
		}
		if !emit("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": blockIdx,
			"delta": map[string]any{
				"type":     "thinking_delta",
				"thinking": routed.turn.Thinking,
			},
		}) {
			return
		}
		if !emit("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": blockIdx,
			"delta": map[string]any{
				"type":      "signature_delta",
				"signature": "porter-sig",
			},
		}) {
			return
		}
		if !emit("content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": blockIdx,
		}) {
			return
		}
		blockIdx++
	}

	if routed.turn.Text != "" || (len(routed.turn.ToolCalls) == 0 && routed.turn.Thinking == "") {
		if !emit("content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": blockIdx,
			"content_block": map[string]any{
				"type": "text",
				"text": "",
			},
		}) {
			return
		}
		if routed.turn.Text != "" {
			if !emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": blockIdx,
				"delta": map[string]any{
					"type": "text_delta",
					"text": routed.turn.Text,
				},
			}) {
				return
			}
		}
		if !emit("content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": blockIdx,
		}) {
			return
		}
		blockIdx++
	}

	stopReason := "end_turn"
	if len(routed.turn.ToolCalls) > 0 {
		stopReason = "tool_use"
		for _, tc := range routed.turn.ToolCalls {
			if !emit("content_block_start", map[string]any{
				"type":  "content_block_start",
				"index": blockIdx,
				"content_block": map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": map[string]any{},
				},
			}) {
				return
			}
			if !emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": blockIdx,
				"delta": map[string]any{
					"type":         "input_json_delta",
					"partial_json": marshalArgsJSON(tc.Arguments),
				},
			}) {
				return
			}
			if !emit("content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": blockIdx,
			}) {
				return
			}
			blockIdx++
		}
	}

	if !emit("message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": map[string]any{
			"output_tokens": 16,
		},
	}) {
		return
	}

	_ = emit("message_stop", map[string]any{
		"type": "message_stop",
	})
}
