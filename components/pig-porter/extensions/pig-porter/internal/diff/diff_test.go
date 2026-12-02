package diff

import (
	"strings"
	"testing"
)

func TestExtractFromRawBodiesOpenAIAndCompare(t *testing.T) {
	req1 := `{
		"model": "porter-1",
		"messages": [
			{"role": "system", "content": "You are Hermes."},
			{"role": "user", "content": "Read hello.txt"}
		],
		"tools": [
			{"type": "function", "function": {"name": "read_file", "parameters": {"type": "object", "required": ["path"], "properties": {"path": {"type": "string"}, "offset": {"type": "integer"}}}}},
			{"type": "function", "function": {"name": "write_file", "parameters": {"type": "object", "required": ["path", "content"], "properties": {"path": {"type": "string"}, "content": {"type": "string"}}}}}
		]
	}`
	req2 := `{
		"model": "porter-1",
		"messages": [
			{"role": "system", "content": "You are Hermes."},
			{"role": "user", "content": "Read hello.txt"},
			{"role": "assistant", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "read_file", "arguments": "{\"path\":\"hello.txt\"}"}}]},
			{"role": "tool", "tool_call_id": "c1", "content": "1|hello world"}
		]
	}`

	tools, sys, results := ExtractFromRawBodies([]string{req1, req2})
	if !strings.Contains(sys, "You are Hermes.") {
		t.Fatalf("expected system prompt, got %q", sys)
	}
	if len(tools) != 2 || tools["read_file"].Properties["offset"] != "number" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if len(results) != 1 || results[0].Tool != "read_file" || !strings.Contains(results[0].Content, "hello world") {
		t.Fatalf("unexpected tool results: %+v", results)
	}

	up := LaneCapture{
		Label:       "upstream",
		ExitCode:    0,
		Turns:       2,
		Tools:       tools,
		ToolResults: results,
		Files:       map[string]string{"out.txt": "ok\n"},
		NetAttempts: 3, // upstream telemetry allowed
	}
	port := LaneCapture{
		Label:       "port",
		ExitCode:    0,
		Turns:       2,
		Tools:       tools,
		ToolResults: results,
		Files:       map[string]string{"out.txt": "ok\n"},
		NetAttempts: 0,
	}

	res := Compare(up, port, CompareOptions{
		RequiredSharedTools:  []string{"read_file", "write_file"},
		CompareSchemas:       true,
		RequireSameTurnCount: true,
		PortToolResultContains: map[string]string{
			"read_file": "hello world",
		},
	})
	if !res.OK() {
		t.Fatalf("expected PASS, got failures: %v", res.Failures)
	}
}

func TestCompareCatchesSchemaFileAndNetDrift(t *testing.T) {
	up := LaneCapture{
		Label:    "upstream",
		ExitCode: 0,
		Turns:    2,
		Tools: map[string]ToolSchema{
			"read_file": {Name: "read_file", Required: []string{"path"}, Properties: map[string]string{"path": "string", "limit": "number"}},
			"terminal":  {Name: "terminal", Required: []string{"command"}, Properties: map[string]string{"command": "string"}},
		},
		Files: map[string]string{"out.txt": "upstream\n"},
	}
	port := LaneCapture{
		Label:    "port",
		ExitCode: 0,
		Turns:    2,
		Tools: map[string]ToolSchema{
			// Port wrongly requires `limit` (optional in upstream) and changed its type to string; also dropped `terminal`.
			"read_file": {Name: "read_file", Required: []string{"path", "limit"}, Properties: map[string]string{"path": "string", "limit": "string"}},
		},
		Files:       map[string]string{"out.txt": "port-diff\n"},
		NetAttempts: 1,
	}

	res := Compare(up, port, CompareOptions{CompareSchemas: true})
	if res.OK() {
		t.Fatalf("expected Compare to fail on missing tool, schema drift, file diff, and net attempt")
	}
	joined := strings.Join(res.Failures, "\n")
	for _, want := range []string{"terminal", "schema drift", "out.txt", "external network"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected failure mentioning %q, got:\n%s", want, joined)
		}
	}
}
