package diff

import (
	"strings"
	"testing"
)

func TestExtractFromRawBodiesAnthropicToolUseAndResult(t *testing.T) {
	req1 := `{
		"model": "porter-1",
		"system": [{"type": "text", "text": "You are Claude Code."}],
		"messages": [{"role": "user", "content": "Inspect alpha.txt"}],
		"tools": [
			{
				"name": "read",
				"input_schema": {
					"type": "object",
					"required": ["path"],
					"properties": {
						"path": {"type": "string"},
						"limit": {"anyOf": [{"type": "integer"}, {"type": "null"}]}
					}
				}
			}
		]
	}`
	req2 := `{
		"model": "porter-1",
		"system": "You are Claude Code.",
		"messages": [
			{"role": "user", "content": "Inspect alpha.txt"},
			{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_1", "name": "read", "input": {"path": "alpha.txt"}}]},
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": false, "content": [{"type": "text", "text": "ALPHA_CONTENT_42"}]}]}
		]
	}`

	tools, sys, results := ExtractFromRawBodies([]string{req1, req2})
	if !strings.Contains(sys, "You are Claude Code.") {
		t.Fatalf("expected Anthropic system prompt, got %q", sys)
	}
	readSchema, ok := tools["read"]
	if !ok {
		t.Fatalf("expected read tool extracted, got %+v", tools)
	}
	if readSchema.Properties["limit"] != "number" {
		t.Fatalf("expected anyOf[integer,null] normalized to number, got %q", readSchema.Properties["limit"])
	}
	if len(results) != 1 || results[0].Tool != "read" || results[0].CallID != "toolu_1" || results[0].Content != "ALPHA_CONTENT_42" {
		t.Fatalf("unexpected Anthropic tool results: %+v", results)
	}
}

func TestCompareToolAliasesAndIgnores(t *testing.T) {
	up := LaneCapture{
		Label:    "upstream",
		ExitCode: 0,
		Turns:    3,
		Tools: map[string]ToolSchema{
			"todo":       {Name: "todo", Required: []string{"items"}, Properties: map[string]string{"items": "array"}},
			"only_in_up": {Name: "only_in_up", Required: []string{"x"}, Properties: map[string]string{"x": "string"}},
		},
		Files: map[string]string{
			"kept.txt":   "same\n",
			"ignore.log": "upstream-ts\n",
		},
	}
	port := LaneCapture{
		Label:    "port",
		ExitCode: 0,
		Turns:    3,
		Tools: map[string]ToolSchema{
			"todo_list":    {Name: "todo_list", Required: []string{"items"}, Properties: map[string]string{"items": "array"}},
			"only_in_port": {Name: "only_in_port"},
		},
		Files: map[string]string{
			"kept.txt":   "same\n",
			"ignore.log": "port-ts\n",
		},
	}

	res := Compare(up, port, CompareOptions{
		ToolAliases:             map[string]string{"todo": "todo_list"},
		RequiredSharedTools:     []string{"todo_list"},
		IgnoreUpstreamOnlyTools: []string{"only_in_up"},
		IgnorePortOnlyTools:     []string{"only_in_port"},
		IgnoreFilePaths:         []string{"ignore.log"},
		CompareSchemas:          true,
		RequireSameTurnCount:    true,
	})
	if !res.OK() {
		t.Fatalf("expected PASS with aliases & ignores, got failures: %v", res.Failures)
	}
	if len(res.SharedTools) != 1 || res.SharedTools[0] != "todo_list" {
		t.Fatalf("unexpected SharedTools: %v", res.SharedTools)
	}
	if len(res.MissingInPort) != 0 || len(res.ExtraInPort) != 0 {
		t.Fatalf("expected 0 missing/extra, got missing=%v extra=%v", res.MissingInPort, res.ExtraInPort)
	}
}
