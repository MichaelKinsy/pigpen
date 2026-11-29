package diff

import (
	"fmt"
	"strings"
	"testing"
)

func buildRealisticDiffBodies() []string {
	// Simulate a 4-turn agent conversation carrying 20 tool schemas (each with properties/required)
	// and accumulating assistant tool_calls + tool results across turns.
	var toolsJSON strings.Builder
	toolsJSON.WriteByte('[')
	for i := 0; i < 20; i++ {
		if i > 0 {
			toolsJSON.WriteByte(',')
		}
		fmt.Fprintf(&toolsJSON,
			`{"type":"function","function":{"name":"tool_%02d","description":"Tool %d description text for realistic payload sizing","parameters":{"type":"object","required":["path","mode"],"properties":{"path":{"type":"string"},"mode":{"type":"string"},"limit":{"type":"integer"},"verbose":{"type":"boolean"}}}}}`,
			i, i)
	}
	toolsJSON.WriteByte(']')

	sys := `{"role":"system","content":"You are a coding agent with 20 tools and strict workspace safety rules."}`
	u1 := `{"role":"user","content":"Read alpha.txt, write beta.txt, search gamma, run tests."}`
	a1 := `{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"tool_00","arguments":"{\"path\":\"alpha.txt\",\"mode\":\"r\"}"}},{"id":"c2","type":"function","function":{"name":"tool_01","arguments":"{\"path\":\"beta.txt\",\"mode\":\"w\"}"}}]}`
	t1 := `{"role":"tool","tool_call_id":"c1","content":"1|line one\n2|line two\n3|line three"}`
	t2 := `{"role":"tool","tool_call_id":"c2","content":"wrote beta.txt (42 bytes)"}`
	a2 := `{"role":"assistant","tool_calls":[{"id":"c3","type":"function","function":{"name":"tool_02","arguments":"{\"path\":\".\",\"mode\":\"search\"}"}}]}`
	t3 := `{"role":"tool","tool_call_id":"c3","content":"beta.txt:1:created by porter"}`

	makeBody := func(msgs ...string) string {
		return fmt.Sprintf(`{"model":"porter-1","tools":%s,"messages":[%s]}`, toolsJSON.String(), strings.Join(msgs, ","))
	}
	return []string{
		makeBody(sys, u1),
		makeBody(sys, u1, a1, t1, t2),
		makeBody(sys, u1, a1, t1, t2, a2, t3),
		makeBody(sys, u1, a1, t1, t2, a2, t3),
	}
}

func BenchmarkExtractFromRawBodies(b *testing.B) {
	bodies := buildRealisticDiffBodies()
	var total int64
	for _, s := range bodies {
		total += int64(len(s))
	}
	b.SetBytes(total)
	b.ReportAllocs()
	for b.Loop() {
		tools, sys, results := ExtractFromRawBodies(bodies)
		if len(tools) != 20 || sys == "" || len(results) != 3 {
			b.Fatalf("unexpected extract: tools=%d sys=%d results=%d", len(tools), len(sys), len(results))
		}
	}
}
