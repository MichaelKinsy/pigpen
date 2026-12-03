// SPDX-License-Identifier: MIT

package langfuse_observability_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	lf "github.com/MichaelKinsy/pigpen/components/langfuse-observability/extensions/langfuse-observability"
)

type capturedSpan struct {
	TraceID           string         `json:"traceId"`
	SpanID            string         `json:"spanId"`
	ParentSpanID      string         `json:"parentSpanId"`
	Name              string         `json:"name"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	EndTimeUnixNano   string         `json:"endTimeUnixNano"`
	Attributes        map[string]any `json:"-"`
	RawAttrs          []capturedKV   `json:"attributes"`
	Status            capturedStatus `json:"status"`
}

type capturedStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type capturedKV struct {
	Key   string           `json:"key"`
	Value capturedAnyValue `json:"value"`
}

type capturedAnyValue struct {
	StringValue *string           `json:"stringValue,omitempty"`
	BoolValue   *bool             `json:"boolValue,omitempty"`
	IntValue    *string           `json:"intValue,omitempty"`
	DoubleValue *float64          `json:"doubleValue,omitempty"`
	ArrayValue  *capturedArrayVal `json:"arrayValue,omitempty"`
}

type capturedArrayVal struct {
	Values []capturedAnyValue `json:"values"`
}

type otlpCollector struct {
	mu           sync.Mutex
	authHeaders  []string
	paths        []string
	spans        []capturedSpan
	failNextHTTP int
}

func newOTLPCollector(t *testing.T) (*httptest.Server, *otlpCollector) {
	t.Helper()
	col := &otlpCollector{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		col.mu.Lock()
		defer col.mu.Unlock()
		col.authHeaders = append(col.authHeaders, r.Header.Get("Authorization"))
		col.paths = append(col.paths, r.URL.Path)
		if col.failNextHTTP > 0 {
			code := col.failNextHTTP
			col.failNextHTTP = 0
			w.WriteHeader(code)
			return
		}
		var payload struct {
			ResourceSpans []struct {
				ScopeSpans []struct {
					Spans []capturedSpan `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, rs := range payload.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				for _, sp := range ss.Spans {
					sp.Attributes = make(map[string]any, len(sp.RawAttrs))
					for _, kv := range sp.RawAttrs {
						switch {
						case kv.Value.StringValue != nil:
							sp.Attributes[kv.Key] = *kv.Value.StringValue
						case kv.Value.BoolValue != nil:
							sp.Attributes[kv.Key] = *kv.Value.BoolValue
						case kv.Value.IntValue != nil:
							sp.Attributes[kv.Key] = *kv.Value.IntValue
						case kv.Value.DoubleValue != nil:
							sp.Attributes[kv.Key] = *kv.Value.DoubleValue
						case kv.Value.ArrayValue != nil:
							arr := make([]string, 0, len(kv.Value.ArrayValue.Values))
							for _, item := range kv.Value.ArrayValue.Values {
								if item.StringValue != nil {
									arr = append(arr, *item.StringValue)
								}
							}
							sp.Attributes[kv.Key] = arr
						}
					}
					col.spans = append(col.spans, sp)
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, col
}

func (c *otlpCollector) findSpan(name string) (capturedSpan, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.spans {
		if s.Name == name {
			return s, true
		}
	}
	return capturedSpan{}, false
}

func (c *otlpCollector) allSpans() []capturedSpan {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]capturedSpan, len(c.spans))
	copy(out, c.spans)
	return out
}

func langfuseHostOptions(sessionID, branch string) HostOptions {
	return HostOptions{
		Cwd: "/workspace/demo",
		OnCall: func(method string, _ map[string]any) (map[string]any, string) {
			switch method {
			case "exec":
				return map[string]any{"stdout": branch + "\n", "stderr": "", "code": float64(0), "killed": false}, ""
			case "getSessionID":
				return map[string]any{"sessionId": sessionID}, ""
			}
			return map[string]any{}, ""
		},
	}
}

func clearParentEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"LANGFUSE_PI_PARENT_TRACE_ID",
		"LANGFUSE_PI_PARENT_SPAN_ID",
		"LANGFUSE_PI_PARENT_SESSION_ID",
		"LANGFUSE_PI_PARENT_DEPTH",
	} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}

func TestDisabledWhenUnconfigured(t *testing.T) {
	clearParentEnv(t)
	h := StartHost(t, lf.NewExtension(nil), HostOptions{})
	if !h.Registered("session_start") {
		t.Fatalf("expected session_start handler when disabled")
	}
	if h.Registered("before_agent_start") {
		t.Fatalf("did not expect before_agent_start when disabled")
	}
	h.Fire("session_start", map[string]any{})
	calls := h.CallsTo("ui.setStatus")
	if len(calls) != 1 || calls[0].Args["text"] != "langfuse: off (no keys)" {
		t.Fatalf("unexpected setStatus calls: %+v", calls)
	}
}

func TestRegistersAllTwelveLifecycleHooks(t *testing.T) {
	clearParentEnv(t)
	srv, _ := newOTLPCollector(t)
	ext := lf.NewExtension(&lf.LangfuseConfig{
		PublicKey: "pk-lf-test",
		SecretKey: "sk-lf-test",
		BaseURL:   srv.URL,
	})
	h := StartHost(t, ext, HostOptions{})
	want := []string{
		"session_start",
		"before_agent_start",
		"before_provider_request",
		"message_update",
		"message_end",
		"tool_execution_start",
		"tool_execution_end",
		"session_before_compact",
		"session_compact",
		"session_tree",
		"agent_settled",
		"session_shutdown",
	}
	for _, ev := range want {
		if !h.Registered(ev) {
			t.Errorf("missing handler for %s", ev)
		}
	}
}

func TestFullTurnGenerationToolAndShutdown(t *testing.T) {
	clearParentEnv(t)
	srv, col := newOTLPCollector(t)
	ext := lf.NewExtension(&lf.LangfuseConfig{
		PublicKey:   "pk-lf-pub123",
		SecretKey:   "sk-lf-sec456",
		BaseURL:     srv.URL,
		UserID:      "alice",
		Environment: "staging",
		Release:     "v1.2.3",
	})
	h := StartHost(t, ext, langfuseHostOptions("sess-42", "feature/otel"))

	h.Fire("session_start", map[string]any{})
	h.Fire("before_agent_start", map[string]any{
		"prompt":              "Run ls with key sk-lf-sec456",
		"systemPromptOptions": map[string]any{},
	})

	// Verify parent trace env vars are published during active turn.
	if os.Getenv("LANGFUSE_PI_PARENT_TRACE_ID") == "" || os.Getenv("LANGFUSE_PI_PARENT_SPAN_ID") == "" {
		t.Fatalf("expected parent trace context env vars to be published during active turn")
	}

	h.Fire("before_provider_request", map[string]any{})
	h.Fire("message_update", map[string]any{
		"message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "text", "text": "Checking..."}},
		},
	})
	h.Fire("message_end", map[string]any{
		"message": map[string]any{
			"role":          "assistant",
			"model":         "claude-sonnet-4",
			"responseModel": "claude-sonnet-4-20250514",
			"responseId":    "resp-1",
			"api":           "anthropic-messages",
			"stopReason":    "toolUse",
			"content": []any{
				map[string]any{"type": "text", "text": "Let me run bash."},
				map[string]any{"type": "toolCall", "id": "call_1", "name": "bash", "arguments": map[string]any{"command": "ls"}},
			},
			"usage": map[string]any{
				"input":        100,
				"output":       50,
				"reasoning":    20,
				"cacheRead":    40,
				"cacheWrite":   10,
				"cacheWrite1h": 5,
				"cost": map[string]any{
					"input":      0.01,
					"output":     0.05,
					"cacheRead":  0.002,
					"cacheWrite": 0.003,
					"total":      0.065,
				},
			},
		},
	})

	h.Fire("tool_execution_start", map[string]any{
		"toolCallId": "call_1",
		"toolName":   "bash",
		"args":       map[string]any{"command": "echo sk-lf-sec456"},
	})
	h.Fire("tool_execution_end", map[string]any{
		"toolCallId": "call_1",
		"toolName":   "bash",
		"isError":    false,
		"result": map[string]any{
			"content": []any{map[string]any{"type": "text", "text": "README.md"}},
			"usage": map[string]any{
				"input":  12,
				"output": 8,
				"cost":   map[string]any{"total": 0.001, "input": 0.0004, "output": 0.0006},
			},
		},
	})

	// Second generation consuming pendingToolResults.
	h.Fire("before_provider_request", map[string]any{})
	h.Fire("message_end", map[string]any{
		"message": map[string]any{
			"role":       "assistant",
			"model":      "claude-sonnet-4",
			"stopReason": "stop",
			"content":    []any{map[string]any{"type": "text", "text": "Found README.md"}},
		},
	})

	h.Fire("agent_settled", map[string]any{})

	// Parent env vars must be withdrawn after turn settles.
	if os.Getenv("LANGFUSE_PI_PARENT_TRACE_ID") != "" {
		t.Fatalf("expected parent trace context to be withdrawn after agent_settled")
	}

	// Verify HTTP Basic auth & OTLP endpoint.
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("pk-lf-pub123:sk-lf-sec456"))
	if len(col.authHeaders) == 0 || col.authHeaders[0] != wantAuth {
		t.Fatalf("auth header = %v, want %q", col.authHeaders, wantAuth)
	}
	if col.paths[0] != "/api/public/otel/v1/traces" {
		t.Fatalf("path = %q, want /api/public/otel/v1/traces", col.paths[0])
	}

	root, ok := col.findSpan("Conversational Turn")
	if !ok {
		t.Fatalf("missing root span; got %+v", col.allSpans())
	}
	if root.Attributes[lf.AttrTraceSessionID] != "sess-42" {
		t.Errorf("session.id = %v, want sess-42", root.Attributes[lf.AttrTraceSessionID])
	}
	if root.Attributes[lf.AttrTraceUserID] != "alice" {
		t.Errorf("user.id = %v, want alice", root.Attributes[lf.AttrTraceUserID])
	}
	if root.Attributes[lf.AttrObservationMetaPrefix+"git_branch"] != "feature/otel" {
		t.Errorf("git_branch = %v, want feature/otel", root.Attributes[lf.AttrObservationMetaPrefix+"git_branch"])
	}
	// Secret redaction must have scrubbed sk-lf-sec456 from root input and tool input.
	if inp, _ := root.Attributes[lf.AttrObservationInput].(string); strings.Contains(inp, "sk-lf-sec456") || !strings.Contains(inp, "[redacted-langfuse-secret]") {
		t.Errorf("root input not redacted: %s", inp)
	}

	toolSpan, ok := col.findSpan("Tool: bash")
	if !ok {
		t.Fatalf("missing Tool: bash span")
	}
	if toolSpan.ParentSpanID != root.SpanID || toolSpan.TraceID != root.TraceID {
		t.Errorf("tool span not linked to root: parent=%s root=%s", toolSpan.ParentSpanID, root.SpanID)
	}
	if inp, _ := toolSpan.Attributes[lf.AttrObservationInput].(string); strings.Contains(inp, "sk-lf-sec456") {
		t.Errorf("tool input leaked secret: %s", inp)
	}

	toolUsage, ok := col.findSpan("Tool LLM Usage")
	if !ok {
		t.Fatalf("missing Tool LLM Usage span")
	}
	if toolUsage.ParentSpanID != toolSpan.SpanID {
		t.Errorf("tool usage parent = %s, want tool span %s", toolUsage.ParentSpanID, toolSpan.SpanID)
	}

	genSpan, ok := col.findSpan("LLM Call")
	if !ok {
		t.Fatalf("missing LLM Call span")
	}
	if genSpan.Attributes[lf.AttrObservationCompletion] == nil {
		t.Errorf("expected completion_start_time from message_update")
	}
	if genSpan.Attributes[lf.AttrObservationModel] != "claude-sonnet-4-20250514" {
		t.Errorf("model = %v, want responseModel", genSpan.Attributes[lf.AttrObservationModel])
	}
	usageJSON, _ := genSpan.Attributes[lf.AttrObservationUsage].(string)
	if !strings.Contains(usageJSON, `"output_reasoning_tokens":20`) || !strings.Contains(usageJSON, `"output":30`) {
		t.Errorf("unexpected usage_details: %s", usageJSON)
	}

	// Verify status line updated on session_start and agent_settled.
	statusCalls := h.CallsTo("ui.setStatus")
	if len(statusCalls) < 2 || statusCalls[len(statusCalls)-1].Args["text"] != "langfuse ✓ (trace sent)" {
		t.Errorf("unexpected status updates: %+v", statusCalls)
	}

	// Shutdown with quit must complete cleanly.
	h.Fire("session_shutdown", map[string]any{"reason": "quit"})
}

func TestCompactionAndBranchSummary(t *testing.T) {
	clearParentEnv(t)
	srv, col := newOTLPCollector(t)
	ext := lf.NewExtension(&lf.LangfuseConfig{
		PublicKey: "pk-lf-comp",
		SecretKey: "sk-lf-comp",
		BaseURL:   srv.URL,
	})
	h := StartHost(t, ext, langfuseHostOptions("sess-comp", "main"))

	// Idle compaction (no active turn).
	h.Fire("session_before_compact", map[string]any{})
	h.Fire("session_compact", map[string]any{
		"reason":        "manual",
		"willRetry":     false,
		"fromExtension": false,
		"compactionEntry": map[string]any{
			"summary":      "Compacted summary text",
			"tokensBefore": 12000,
			"fromHook":     true,
			"usage": map[string]any{
				"input":  500,
				"output": 120,
				"cost":   map[string]any{"total": 0.01, "input": 0.004, "output": 0.006},
			},
		},
	})

	compSpan, ok := col.findSpan("Compaction")
	if !ok {
		t.Fatalf("missing Compaction span; got %+v", col.allSpans())
	}
	if compSpan.Attributes[lf.AttrTraceName] != "Pi Compaction" {
		t.Errorf("compaction trace name = %v, want Pi Compaction", compSpan.Attributes[lf.AttrTraceName])
	}
	if compSpan.Attributes[lf.AttrObservationMetaPrefix+"compaction_reason"] != "manual" {
		t.Errorf("compaction_reason = %v, want manual", compSpan.Attributes[lf.AttrObservationMetaPrefix+"compaction_reason"])
	}

	// Plain session_tree without summaryEntry should emit nothing.
	beforeCount := len(col.allSpans())
	h.Fire("session_tree", map[string]any{})
	if len(col.allSpans()) != beforeCount {
		t.Errorf("plain session_tree should not emit a span")
	}

	// session_tree with summaryEntry emits Branch Summary.
	h.Fire("session_tree", map[string]any{
		"fromExtension": true,
		"summaryEntry": map[string]any{
			"summary": "Branch summary text",
			"usage":   map[string]any{"input": 200, "output": 50},
		},
	})
	branchSpan, ok := col.findSpan("Branch Summary")
	if !ok {
		t.Fatalf("missing Branch Summary span")
	}
	if branchSpan.Attributes[lf.AttrTraceName] != "Pi Branch Summary" {
		t.Errorf("branch summary trace name = %v, want Pi Branch Summary", branchSpan.Attributes[lf.AttrTraceName])
	}
}

func TestSubagentParentPropagationAndErrorHandling(t *testing.T) {
	clearParentEnv(t)
	parentTrace := "0123456789abcdef0123456789abcdef"
	parentSpan := "0123456789abcdef"
	t.Setenv("LANGFUSE_PI_PARENT_TRACE_ID", parentTrace)
	t.Setenv("LANGFUSE_PI_PARENT_SPAN_ID", parentSpan)
	t.Setenv("LANGFUSE_PI_PARENT_SESSION_ID", "parent-sess")
	t.Setenv("LANGFUSE_PI_PARENT_DEPTH", "2")

	srv, col := newOTLPCollector(t)
	ext := lf.NewExtension(&lf.LangfuseConfig{
		PublicKey: "pk-lf-sub",
		SecretKey: "sk-lf-sub",
		BaseURL:   srv.URL,
	})
	h := StartHost(t, ext, langfuseHostOptions("child-sess", "main"))

	h.Fire("before_agent_start", map[string]any{"prompt": "Subagent task", "systemPromptOptions": map[string]any{}})
	h.Fire("before_provider_request", map[string]any{})
	// Superseding retry closes previous generation with WARNING.
	h.Fire("before_provider_request", map[string]any{})
	h.Fire("message_end", map[string]any{
		"message": map[string]any{
			"role":         "assistant",
			"stopReason":   "error",
			"errorMessage": "rate limited",
			"content":      []any{},
		},
	})
	// Tool error also sets sawError.
	h.Fire("tool_execution_start", map[string]any{"toolCallId": "t1", "toolName": "read", "args": map[string]any{"path": "missing"}})
	h.Fire("tool_execution_end", map[string]any{"toolCallId": "t1", "toolName": "read", "isError": true, "result": map[string]any{"content": "ENOENT"}})

	// Simulate HTTP 500 on export: must never fail the PiG event handler.
	col.mu.Lock()
	col.failNextHTTP = http.StatusInternalServerError
	col.mu.Unlock()
	h.Fire("agent_settled", map[string]any{})

	// Run a second turn and settle normally to inspect subagent span linkage.
	h.Fire("before_agent_start", map[string]any{"prompt": "Subagent task 2", "systemPromptOptions": map[string]any{}})
	h.Fire("session_shutdown", map[string]any{"reason": "reload"})

	subSpan, ok := col.findSpan("Subagent Turn")
	if !ok {
		t.Fatalf("missing Subagent Turn span; got %+v", col.allSpans())
	}
	if subSpan.TraceID != parentTrace || subSpan.ParentSpanID != parentSpan {
		t.Errorf("subagent span not attached to parent: trace=%s parent=%s", subSpan.TraceID, subSpan.ParentSpanID)
	}
	if subSpan.Attributes[lf.AttrTraceSessionID] != "parent-sess" {
		t.Errorf("subagent session.id = %v, want parent-sess", subSpan.Attributes[lf.AttrTraceSessionID])
	}
	if subSpan.Attributes[lf.AttrObservationMetaPrefix+"cancelled"] != true {
		t.Errorf("expected cancelled=true on shutdown with active turn")
	}
}

func TestConfigLoadingAndKillSwitch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "langfuse.json")
	if err := os.WriteFile(cfgPath, []byte(`{"publicKey":"pk-lf-file","secretKey":"sk-lf-file","baseUrl":"https://us.cloud.langfuse.com/","userId":"file-user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("LANGFUSE_TRACING_ENABLED", "")
	t.Setenv("LANGFUSE_PUBLIC_KEY", "")
	t.Setenv("LANGFUSE_SECRET_KEY", "")
	t.Setenv("LANGFUSE_BASE_URL", "")
	t.Setenv("LANGFUSE_HOST", "")
	t.Setenv("LANGFUSE_USER_ID", "env-user")

	cfg := lf.LoadConfig()
	if cfg == nil {
		t.Fatalf("expected config from langfuse.json")
	}
	if cfg.PublicKey != "pk-lf-file" || cfg.BaseURL != "https://us.cloud.langfuse.com" || cfg.UserID != "env-user" {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	// Kill switch wins over both file and env.
	t.Setenv("LANGFUSE_TRACING_ENABLED", "false")
	if got := lf.LoadConfig(); got != nil {
		t.Fatalf("expected nil config when LANGFUSE_TRACING_ENABLED=false, got %+v", got)
	}
}

func TestPayloadHelpers(t *testing.T) {
	// TruncateText
	short, meta := lf.TruncateText("hello")
	if short != "hello" || meta.Truncated || meta.OrigLen != 5 {
		t.Fatalf("short truncate mismatch: %q %+v", short, meta)
	}
	longInput := strings.Repeat("x", 25000)
	trunc, longMeta := lf.TruncateText(longInput)
	if len(trunc) != 20000 || !longMeta.Truncated || longMeta.OrigLen != 25000 || longMeta.KeptLen != 20000 || len(longMeta.SHA256) != 64 {
		t.Fatalf("long truncate mismatch: len=%d meta=%+v", len(trunc), longMeta)
	}

	// CreateSecretRedactor including cycles and regex metacharacters
	redact := lf.CreateSecretRedactor("we+rd(secret)$")
	if got := redact("a sk-lf-123 b pk-lf-456 c we+rd(secret)$"); got != "a [redacted-langfuse-secret] b [redacted-langfuse-secret] c [redacted-langfuse-secret]" {
		t.Fatalf("redaction mismatch: %v", got)
	}
	cyc := map[string]any{"k": "sk-lf-cyc"}
	cyc["self"] = cyc
	redactedCyc := redact(cyc).(map[string]any)
	if redactedCyc["k"] != "[redacted-langfuse-secret]" || redactedCyc["self"] != "[circular-ref]" {
		t.Fatalf("cycle redaction mismatch: %+v", redactedCyc)
	}

	// Usage & Cost reasoning split + invalid reasoning > output fallback
	u := lf.PiUsage{
		Input:      100,
		Output:     80,
		Reasoning:  20,
		CacheRead:  10,
		CacheWrite: 5,
		Cost:       &lf.PiUsageCost{Input: 0.01, Output: 0.08, CacheRead: 0.001, CacheWrite: 0.002, Total: 0.093},
	}
	ud := lf.BuildUsageDetails(u)
	cd := lf.BuildCostDetails(u)
	if ud["output"] != 60 || ud["output_reasoning_tokens"] != 20 {
		t.Fatalf("usage split mismatch: %+v", ud)
	}
	if cd["output"] != 0.06 || cd["output_reasoning_tokens"] != 0.02 {
		t.Fatalf("cost split mismatch: %+v", cd)
	}

	bad := lf.PiUsage{Output: 10, Reasoning: 20, Cost: &lf.PiUsageCost{Output: 0.05, Total: 0.05}}
	if got := lf.BuildUsageDetails(bad); got["output"] != 10 || got["output_reasoning_tokens"] != 0 {
		t.Fatalf("invalid reasoning split should fall back to output: %+v", got)
	}
	if got := lf.BuildCostDetails(bad); got["output"] != 0.05 || got["output_reasoning_tokens"] != 0 {
		t.Fatalf("invalid reasoning cost should fall back to output: %+v", got)
	}

	// Multimodal & image helpers
	img := lf.PiImagePart{Type: "image", Data: "YWJjZA==", MimeType: "image/png"}
	if uri, ok := lf.ToDataURI(img); !ok || uri != "data:image/png;base64,YWJjZA==" {
		t.Fatalf("ToDataURI mismatch: %q %v", uri, ok)
	}
	parts, ok := lf.ToMultimodalContent("hi", []lf.PiImagePart{img}).([]map[string]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("ToMultimodalContent mismatch: %+v", parts)
	}

	// ReadInheritedParent rejects all-zero IDs
	if got := lf.ReadInheritedParent(func(k string) string {
		switch k {
		case "LANGFUSE_PI_PARENT_TRACE_ID":
			return strings.Repeat("0", 32)
		case "LANGFUSE_PI_PARENT_SPAN_ID":
			return "0123456789abcdef"
		}
		return ""
	}); got != nil {
		t.Fatalf("expected nil for all-zero traceId, got %+v", got)
	}
}
