package mockllm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

func postJSON(t *testing.T, url string, payload any) (int, string, http.Header) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, string(body), resp.Header
}

func TestOpenAIStreamingToolCallsAndFinalReply(t *testing.T) {
	srv, err := NewServer(Config{
		ModelID: "porter-1",
		Turns: []spec.TurnSpec{
			{
				Thinking: "checking workspace",
				ToolCalls: []spec.ToolCallSpec{
					{
						Name:      "read",
						Arguments: map[string]any{"path": "README.md"},
					},
				},
			},
			{
				Text: "ALL_DONE_OPENAI",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	req1 := map[string]any{
		"model":  "porter-1",
		"stream": true,
		"messages": []map[string]any{
			{"role": "system", "content": "sys prompt"},
			{"role": "user", "content": "inspect README"},
		},
		"tools": []map[string]any{
			{"type": "function", "function": map[string]any{"name": "read"}},
		},
	}

	code, body, hdr := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", req1)
	if code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, body = %s", code, body)
	}
	if !strings.Contains(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", hdr.Get("Content-Type"))
	}
	if !strings.Contains(body, `"reasoning_content":"checking workspace"`) {
		t.Fatalf("expected reasoning_content in SSE stream:\n%s", body)
	}
	if !strings.Contains(body, `"name":"read"`) || !strings.Contains(body, `\"path\":\"README.md\"`) {
		t.Fatalf("expected tool call function+arguments in SSE stream:\n%s", body)
	}
	if !strings.Contains(body, `"finish_reason":"tool_calls"`) || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("expected finish_reason tool_calls and [DONE]:\n%s", body)
	}

	// Non-streaming turn 2 via /chat/completions alias.
	req2 := map[string]any{
		"model":  "porter-1",
		"stream": false,
		"messages": []map[string]any{
			{"role": "system", "content": "sys prompt"},
			{"role": "user", "content": "inspect README"},
			{"role": "tool", "content": "readme body"},
		},
	}
	code2, body2, _ := postJSON(t, srv.URL()+"/chat/completions", req2)
	if code2 != http.StatusOK {
		t.Fatalf("turn 2 status = %d, body = %s", code2, body2)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(body2), &parsed); err != nil {
		t.Fatalf("unmarshal non-streaming response: %v", err)
	}
	choices := parsed["choices"].([]any)
	choice0 := choices[0].(map[string]any)
	msg := choice0["message"].(map[string]any)
	if msg["content"] != "ALL_DONE_OPENAI" || choice0["finish_reason"] != "stop" {
		t.Fatalf("unexpected non-streaming response: %+v", parsed)
	}

	if srv.CompletedTurns() != 2 || srv.InFlight() != 0 {
		t.Fatalf("expected completed=2 inFlight=0, got %d/%d", srv.CompletedTurns(), srv.InFlight())
	}
	snap := srv.Snapshot()
	if len(snap) != 2 || snap[0].Role != "parent" || snap[0].SystemPrompt != "sys prompt" || len(snap[0].ToolNames) != 1 || snap[0].ToolNames[0] != "read" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestAnthropicStreamingToolUseAndFinalReply(t *testing.T) {
	srv, err := NewServer(Config{
		ModelID: "claude-porter",
		Turns: []spec.TurnSpec{
			{
				Thinking: "plan tool call",
				ToolCalls: []spec.ToolCallSpec{
					{
						ID:        "toolu_custom_1",
						Name:      "bash",
						Arguments: map[string]any{"command": "echo hi"},
					},
				},
			},
			{
				Thinking: "summarize",
				Text:     "ALL_DONE_ANTHROPIC",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	req1 := map[string]any{
		"model":  "claude-porter",
		"stream": true,
		"system": "anthropic sys",
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{{"type": "text", "text": "run echo"}}},
		},
		"tools": []map[string]any{
			{"name": "bash"},
		},
	}
	code, body, hdr := postJSON(t, srv.URL()+"/v1/messages", req1)
	if code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, body = %s", code, body)
	}
	if !strings.Contains(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", hdr.Get("Content-Type"))
	}
	for _, needle := range []string{
		"event: message_start",
		"event: content_block_start",
		`"type":"thinking"`,
		`"type":"thinking_delta"`,
		`"type":"tool_use"`,
		`"id":"toolu_custom_1"`,
		`"name":"bash"`,
		`"type":"input_json_delta"`,
		"event: content_block_stop",
		"event: message_delta",
		`"stop_reason":"tool_use"`,
		"event: message_stop",
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("expected Anthropic SSE to contain %q:\n%s", needle, body)
		}
	}

	// Non-streaming turn 2 via /messages alias.
	req2 := map[string]any{
		"model":  "claude-porter",
		"stream": false,
		"system": "anthropic sys",
		"messages": []map[string]any{
			{"role": "user", "content": "continue"},
		},
	}
	code2, body2, _ := postJSON(t, srv.URL()+"/messages", req2)
	if code2 != http.StatusOK {
		t.Fatalf("turn 2 status = %d, body = %s", code2, body2)
	}
	var respDoc map[string]any
	if err := json.Unmarshal([]byte(body2), &respDoc); err != nil {
		t.Fatalf("unmarshal anthropic JSON: %v", err)
	}
	if respDoc["stop_reason"] != "end_turn" {
		t.Fatalf("expected stop_reason=end_turn, got %v", respDoc["stop_reason"])
	}
	blocks := respDoc["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("expected thinking + text blocks, got %+v", blocks)
	}
	if blocks[0].(map[string]any)["type"] != "thinking" || blocks[1].(map[string]any)["text"] != "ALL_DONE_ANTHROPIC" {
		t.Fatalf("unexpected anthropic blocks: %+v", blocks)
	}
}

func TestComposerPredictionDoesNotConsumeParentTurns(t *testing.T) {
	srv, err := NewServer(Config{
		Turns: []spec.TurnSpec{
			{Text: "PARENT_TURN_0"},
			{Text: "PARENT_TURN_1"},
		},
		PredictionReply: "predicted follow-up",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	// Interleave a <composer-prediction> request before and between parent turns.
	predReq := map[string]any{
		"model":  "porter-1",
		"stream": false,
		"messages": []map[string]any{
			{"role": "user", "content": "<composer-prediction>suggest next prompt</composer-prediction>"},
		},
	}
	code, body, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", predReq)
	if code != http.StatusOK || !strings.Contains(body, "predicted follow-up") {
		t.Fatalf("unexpected prediction reply: code=%d body=%s", code, body)
	}
	if srv.CompletedTurns() != 0 {
		t.Fatalf("prediction turn must not increment CompletedTurns, got %d", srv.CompletedTurns())
	}

	parentReq := map[string]any{
		"model":  "porter-1",
		"stream": false,
		"messages": []map[string]any{
			{"role": "user", "content": "real user turn"},
		},
	}
	_, body1, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", parentReq)
	if !strings.Contains(body1, "PARENT_TURN_0") {
		t.Fatalf("expected PARENT_TURN_0, got %s", body1)
	}

	_, bodyPred2, _ := postJSON(t, srv.URL()+"/v1/messages", predReq)
	if !strings.Contains(bodyPred2, "predicted follow-up") {
		t.Fatalf("expected prediction reply on Anthropic path too, got %s", bodyPred2)
	}

	_, body2, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", parentReq)
	if !strings.Contains(body2, "PARENT_TURN_1") {
		t.Fatalf("expected PARENT_TURN_1, got %s", body2)
	}

	if srv.CompletedTurns() != 2 {
		t.Fatalf("expected 2 completed parent turns, got %d", srv.CompletedTurns())
	}

	// Verify default NO_PREDICTION when PredictionReply is empty.
	srv.SetConfig(Config{Turns: []spec.TurnSpec{{Text: "OK"}}})
	_, defaultPredBody, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", predReq)
	if !strings.Contains(defaultPredBody, "NO_PREDICTION") {
		t.Fatalf("expected default NO_PREDICTION, got %s", defaultPredBody)
	}
}

func TestChildTurnRoutingAndErrorInjection(t *testing.T) {
	srv, err := NewServer(Config{
		ParentMarker: "[PARENT_SESSION]",
		Turns: []spec.TurnSpec{
			{Text: "PARENT_OK"},
			{StatusCode: http.StatusBadRequest, ErrorBody: `{"error":{"message":"bad request injected"}}`},
		},
		ChildTurns: []spec.TurnSpec{
			{ToolCalls: []spec.ToolCallSpec{{Name: "double_num", Arguments: map[string]any{"n": 21}}}},
			{Text: "CHILD_RESULT_42"},
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	parentReq := map[string]any{
		"model":  "porter-1",
		"stream": false,
		"messages": []map[string]any{
			{"role": "user", "content": "[PARENT_SESSION] spawn child"},
		},
		"tools": []map[string]any{
			{"type": "function", "function": map[string]any{"name": "task"}},
		},
	}
	childReq := map[string]any{
		"model":  "porter-1",
		"stream": false,
		"messages": []map[string]any{
			{"role": "user", "content": "compute double_num(21)"},
		},
		"tools": []map[string]any{
			{"type": "function", "function": map[string]any{"name": "double_num"}},
		},
	}

	codeP1, bodyP1, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", parentReq)
	if codeP1 != http.StatusOK || !strings.Contains(bodyP1, "PARENT_OK") {
		t.Fatalf("unexpected parent turn 1: %d %s", codeP1, bodyP1)
	}

	codeC1, bodyC1, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", childReq)
	if codeC1 != http.StatusOK || !strings.Contains(bodyC1, `"name":"double_num"`) {
		t.Fatalf("unexpected child turn 1: %d %s", codeC1, bodyC1)
	}

	codeC2, bodyC2, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", childReq)
	if codeC2 != http.StatusOK || !strings.Contains(bodyC2, "CHILD_RESULT_42") {
		t.Fatalf("unexpected child turn 2: %d %s", codeC2, bodyC2)
	}

	// Second parent turn injects HTTP 400.
	codeP2, bodyP2, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", parentReq)
	if codeP2 != http.StatusBadRequest || !strings.Contains(bodyP2, "bad request injected") {
		t.Fatalf("expected HTTP 400 error injection, got %d %s", codeP2, bodyP2)
	}

	snap := srv.Snapshot()
	if len(snap) != 4 {
		t.Fatalf("expected 4 recorded requests, got %d", len(snap))
	}
	if snap[0].Role != "parent" || snap[1].Role != "child" || snap[2].Role != "child" || snap[3].Role != "parent" {
		t.Fatalf("unexpected recorded roles: %+v", snap)
	}
}

func TestWaitForTurnsAndReset(t *testing.T) {
	srv, err := NewServer(Config{
		Turns: []spec.TurnSpec{
			{Text: "SLOW_1", DelayMs: 120},
			{Text: "FAST_2"},
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	req := map[string]any{
		"model":  "porter-1",
		"stream": false,
		"messages": []map[string]any{
			{"role": "user", "content": "hello"},
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			code, _, _ := postJSON(t, srv.OpenAIBaseURL()+"/chat/completions", req)
			if code != http.StatusOK {
				t.Errorf("unexpected status %d", code)
			}
		}()
	}

	if err := srv.WaitForTurns(2, 2*time.Second); err != nil {
		t.Fatalf("WaitForTurns(2): %v", err)
	}
	wg.Wait()

	if srv.CompletedTurns() != 2 || srv.InFlight() != 0 {
		t.Fatalf("expected completed=2 inFlight=0, got %d/%d", srv.CompletedTurns(), srv.InFlight())
	}

	// Timeout case when waiting for a turn that never arrives.
	if err := srv.WaitForTurns(3, 50*time.Millisecond); err == nil {
		t.Fatal("expected timeout waiting for turn 3")
	}

	srv.Reset()
	if srv.CompletedTurns() != 0 || len(srv.Snapshot()) != 0 {
		t.Fatalf("expected clean state after Reset: completed=%d snap=%d", srv.CompletedTurns(), len(srv.Snapshot()))
	}
}
