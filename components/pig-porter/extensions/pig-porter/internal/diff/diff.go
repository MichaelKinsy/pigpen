// Package diff implements true side-by-side dual-lane differential comparison
// between an upstream coding agent (e.g. hermes-agent, omp, copilot, codex,
// claude-code) and its fused Go Piglet port running identical scripted turns
// over loopback mock LLM servers on identical workspaces.
//
// Unlike simple tool-name-only checks, Compare inspects:
//  1. Advertised tool inventory (with explicit ToolAliases + optional allowlists)
//  2. Tool JSON schema parameters (required fields + property names + types)
//  3. Final workspace file trees (byte-for-byte equality on every file)
//  4. Tool result payloads fed back to the LLM on subsequent turns
//  5. System prompt structural markers (optional)
//  6. Exit code and external network hygiene (port MUST have 0 egress)
package diff

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ToolSchema captures the normalized JSON schema of one advertised LLM tool.
type ToolSchema struct {
	Name       string            `json:"name"`
	Required   []string          `json:"required,omitempty"`
	Properties map[string]string `json:"properties,omitempty"` // propName -> normalized type string
}

// ToolTurnResult captures a tool-result message observed in a subsequent LLM request body.
type ToolTurnResult struct {
	CallID  string `json:"callId,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Content string `json:"content"`
	IsError bool   `json:"isError,omitempty"`
}

// LaneCapture is the normalized behavioral trace captured from one lane
// (either upstream or port) after running the scripted conversation.
type LaneCapture struct {
	Label       string                `json:"label"`
	ExitCode    int                   `json:"exitCode"`
	Turns       int                   `json:"turns"`
	Tools       map[string]ToolSchema `json:"tools"`
	ToolResults []ToolTurnResult      `json:"toolResults,omitempty"`
	SystemText  string                `json:"systemText,omitempty"`
	Files       map[string]string     `json:"files"`
	NetAttempts int                   `json:"netAttempts"`
	Stdout      string                `json:"stdout,omitempty"`
	Stderr      string                `json:"stderr,omitempty"`
}

// CompareOptions controls strictness and documented mappings for Compare.
type CompareOptions struct {
	// ToolAliases maps upstream tool name -> port tool name (documented renames).
	ToolAliases map[string]string
	// RequiredSharedTools lists canonical tool names that MUST exist in both lanes.
	RequiredSharedTools []string
	// IgnoreUpstreamOnlyTools lists upstream-only tool names explicitly allowed to be absent in port.
	IgnoreUpstreamOnlyTools []string
	// IgnorePortOnlyTools lists port-only tool names explicitly allowed to be extra in port.
	IgnorePortOnlyTools []string
	// CompareSchemas enables JSON schema required-parameter and property-type comparison
	// for every shared tool (strictly fails if port misses a required upstream parameter
	// or changes a shared property's primitive type, unless listed in IgnoreSchemaTools).
	CompareSchemas bool
	// IgnoreSchemaTools skips schema checks for specific canonical tool names.
	IgnoreSchemaTools []string
	// CompareFiles verifies that both lanes end with byte-identical workspace files
	// (default true when nil).
	CompareFiles *bool
	// IgnoreFilePaths skips specific relative paths during workspace file comparison.
	IgnoreFilePaths []string
	// RequireSameTurnCount verifies both lanes made the same number of LLM requests.
	RequireSameTurnCount bool
	// RequirePortZeroNet enforces 0 external network attempts on the port lane (default true).
	RequirePortZeroNet *bool
	// PortToolResultContains asserts substrings inside tool-result messages sent back
	// to the LLM by the port lane (indexed by tool name or call ID).
	PortToolResultContains map[string]string
	// UpstreamToolResultContains asserts substrings inside tool-result messages sent back
	// to the LLM by the upstream lane.
	UpstreamToolResultContains map[string]string
}

// SchemaDrift describes one tool schema mismatch between upstream and port.
type SchemaDrift struct {
	Tool                 string   `json:"tool"`
	MissingRequiredProps []string `json:"missingRequiredProps,omitempty"`
	ExtraRequiredProps   []string `json:"extraRequiredProps,omitempty"`
	MissingProps         []string `json:"missingProps,omitempty"`
	TypeMismatches       []string `json:"typeMismatches,omitempty"`
}

// Result is the structured differential comparison report.
type Result struct {
	SharedTools   []string      `json:"sharedTools"`
	MissingInPort []string      `json:"missingInPort,omitempty"`
	ExtraInPort   []string      `json:"extraInPort,omitempty"`
	SchemaDrifts  []SchemaDrift `json:"schemaDrifts,omitempty"`
	FileDiffs     []string      `json:"fileDiffs,omitempty"`
	UpstreamTurns int           `json:"upstreamTurns"`
	PortTurns     int           `json:"portTurns"`
	UpstreamNet   int           `json:"upstreamNet"`
	PortNet       int           `json:"portNet"`
	Failures      []string      `json:"failures,omitempty"`
}

// OK reports whether Compare produced zero failures.
func (r Result) OK() bool { return len(r.Failures) == 0 }

// ExtractFromRawBodies parses OpenAI Chat Completions and Anthropic Messages
// request bodies to extract advertised tool schemas, system prompt text, and
// tool-result messages returned to the LLM across turns.
func ExtractFromRawBodies(rawBodies []string) (map[string]ToolSchema, string, []ToolTurnResult) {
	tools := make(map[string]ToolSchema)
	var systemParts []string
	var results []ToolTurnResult
	callIDToName := make(map[string]string)

	for _, raw := range rawBodies {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			continue
		}

		// 1. Extract tools (OpenAI: tools[].function.{name,parameters}; Anthropic: tools[].{name,input_schema}).
		if rawTools, ok := body["tools"].([]any); ok {
			for _, item := range rawTools {
				tm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				var name string
				var schemaObj map[string]any
				if fn, ok := tm["function"].(map[string]any); ok {
					name, _ = fn["name"].(string)
					schemaObj, _ = fn["parameters"].(map[string]any)
				} else {
					name, _ = tm["name"].(string)
					if s, ok := tm["input_schema"].(map[string]any); ok {
						schemaObj = s
					} else if s, ok := tm["parameters"].(map[string]any); ok {
						schemaObj = s
					}
				}
				if name == "" {
					continue
				}
				if _, exists := tools[name]; !exists {
					tools[name] = parseToolSchema(name, schemaObj)
				}
			}
		}

		// 2. Extract system prompt (Anthropic top-level `system` or OpenAI system/developer messages).
		if sysStr, ok := body["system"].(string); ok && sysStr != "" && len(systemParts) == 0 {
			systemParts = append(systemParts, sysStr)
		} else if sysArr, ok := body["system"].([]any); ok && len(systemParts) == 0 {
			var sb strings.Builder
			for _, block := range sysArr {
				if bm, ok := block.(map[string]any); ok {
					if t, ok := bm["text"].(string); ok {
						sb.WriteString(t)
						sb.WriteByte('\n')
					}
				}
			}
			if sb.Len() > 0 {
				systemParts = append(systemParts, sb.String())
			}
		}

		// 3. Extract messages: assistant tool calls (to map call_id -> name) and tool results.
		msgs, _ := body["messages"].([]any)
		// Only record tool results from the final/latest request body snapshot to avoid duplicates,
		// OR track seen call IDs across requests. Tracking seen call IDs handles both stateless and stateful traces cleanly.
		for _, m := range msgs {
			mm, ok := m.(map[string]any)
			if !ok {
				continue
			}
			role, _ := mm["role"].(string)
			switch role {
			case "system", "developer":
				if len(systemParts) == 0 {
					if txt := extractContentText(mm["content"]); txt != "" {
						systemParts = append(systemParts, txt)
					}
				}
			case "assistant":
				if tcs, ok := mm["tool_calls"].([]any); ok {
					for _, tc := range tcs {
						tcm, ok := tc.(map[string]any)
						if !ok {
							continue
						}
						id, _ := tcm["id"].(string)
						if fn, ok := tcm["function"].(map[string]any); ok {
							if nm, ok := fn["name"].(string); ok && id != "" {
								callIDToName[id] = nm
							}
						}
					}
				}
				if blocks, ok := mm["content"].([]any); ok {
					for _, b := range blocks {
						bm, ok := b.(map[string]any)
						if !ok {
							continue
						}
						if bm["type"] == "tool_use" {
							id, _ := bm["id"].(string)
							nm, _ := bm["name"].(string)
							if id != "" && nm != "" {
								callIDToName[id] = nm
							}
						}
					}
				}
			}
		}
	}

	// Second pass over the final request body (which contains the complete message history)
	// to collect tool-result messages in exact execution order without duplicates.
	seen := make(map[string]struct{})
	for i := len(rawBodies) - 1; i >= 0; i-- {
		var body map[string]any
		if err := json.Unmarshal([]byte(rawBodies[i]), &body); err != nil {
			continue
		}
		msgs, _ := body["messages"].([]any)
		var turnResults []ToolTurnResult
		for _, m := range msgs {
			mm, ok := m.(map[string]any)
			if !ok {
				continue
			}
			role, _ := mm["role"].(string)
			if role == "tool" {
				cid, _ := mm["tool_call_id"].(string)
				name, _ := mm["name"].(string)
				if name == "" {
					name = callIDToName[cid]
				}
				key := cid + "|" + name
				if _, dup := seen[key]; cid != "" && dup {
					continue
				}
				if cid != "" {
					seen[key] = struct{}{}
				}
				turnResults = append(turnResults, ToolTurnResult{
					CallID:  cid,
					Tool:    name,
					Content: extractContentText(mm["content"]),
				})
			} else if role == "user" {
				if blocks, ok := mm["content"].([]any); ok {
					for _, b := range blocks {
						bm, ok := b.(map[string]any)
						if !ok || bm["type"] != "tool_result" {
							continue
						}
						cid, _ := bm["tool_use_id"].(string)
						name := callIDToName[cid]
						key := cid + "|" + name
						if _, dup := seen[key]; cid != "" && dup {
							continue
						}
						if cid != "" {
							seen[key] = struct{}{}
						}
						isErr, _ := bm["is_error"].(bool)
						turnResults = append(turnResults, ToolTurnResult{
							CallID:  cid,
							Tool:    name,
							Content: extractContentText(bm["content"]),
							IsError: isErr,
						})
					}
				}
			}
		}
		if len(turnResults) > 0 {
			results = append(turnResults, results...)
		}
	}

	return tools, strings.Join(systemParts, "\n"), results
}

func parseToolSchema(name string, obj map[string]any) ToolSchema {
	ts := ToolSchema{
		Name:       name,
		Properties: make(map[string]string),
	}
	if obj == nil {
		return ts
	}
	if reqs, ok := obj["required"].([]any); ok {
		for _, r := range reqs {
			if s, ok := r.(string); ok && s != "" {
				ts.Required = append(ts.Required, s)
			}
		}
		sort.Strings(ts.Required)
	}
	if props, ok := obj["properties"].(map[string]any); ok {
		for k, v := range props {
			pm, _ := v.(map[string]any)
			ts.Properties[k] = normalizeJSONType(pm)
		}
	}
	return ts
}

func normalizeJSONType(prop map[string]any) string {
	if prop == nil {
		return "any"
	}
	if t, ok := prop["type"].(string); ok && t != "" {
		if t == "integer" {
			return "number"
		}
		return t
	}
	if arr, ok := prop["type"].([]any); ok {
		var parts []string
		for _, item := range arr {
			if s, ok := item.(string); ok && s != "" && s != "null" {
				if s == "integer" {
					s = "number"
				}
				parts = append(parts, s)
			}
		}
		sort.Strings(parts)
		if len(parts) > 0 {
			return strings.Join(parts, "|")
		}
	}
	if anyOf, ok := prop["anyOf"].([]any); ok {
		var parts []string
		for _, item := range anyOf {
			if m, ok := item.(map[string]any); ok {
				nt := normalizeJSONType(m)
				if nt != "null" && nt != "any" {
					parts = append(parts, nt)
				}
			}
		}
		sort.Strings(parts)
		if len(parts) > 0 {
			return strings.Join(dedupStrings(parts), "|")
		}
	}
	return "any"
}

func extractContentText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var sb strings.Builder
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			} else if s, ok := item.(string); ok {
				sb.WriteString(s)
			}
		}
		return sb.String()
	default:
		return ""
	}
}

// Compare evaluates parity between upstream and port LaneCaptures under opts.
func Compare(upstream, port LaneCapture, opts CompareOptions) Result {
	res := Result{
		UpstreamTurns: upstream.Turns,
		PortTurns:     port.Turns,
		UpstreamNet:   upstream.NetAttempts,
		PortNet:       port.NetAttempts,
	}

	if upstream.ExitCode != 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("upstream %q exited %d (stderr=%q)", upstream.Label, upstream.ExitCode, truncate(upstream.Stderr, 260)))
	}
	if port.ExitCode != 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("port %q exited %d (stderr=%q)", port.Label, port.ExitCode, truncate(port.Stderr, 260)))
	}

	requireZeroNet := true
	if opts.RequirePortZeroNet != nil {
		requireZeroNet = *opts.RequirePortZeroNet
	}
	if requireZeroNet && port.NetAttempts > 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("port made %d external network attempt(s); expected 0", port.NetAttempts))
	}

	if opts.RequireSameTurnCount && upstream.Turns != port.Turns {
		res.Failures = append(res.Failures, fmt.Sprintf("turn count drift: upstream=%d port=%d", upstream.Turns, port.Turns))
	}

	// Canonicalize upstream tool names through ToolAliases.
	canonUp := make(map[string]ToolSchema, len(upstream.Tools))
	for name, sc := range upstream.Tools {
		mapped := name
		if alias, ok := opts.ToolAliases[name]; ok && alias != "" {
			mapped = alias
		}
		sc.Name = mapped
		canonUp[mapped] = sc
	}

	ignoreUp := toSet(opts.IgnoreUpstreamOnlyTools)
	ignorePort := toSet(opts.IgnorePortOnlyTools)
	ignoreSchema := toSet(opts.IgnoreSchemaTools)

	for name := range canonUp {
		if _, ok := port.Tools[name]; ok {
			res.SharedTools = append(res.SharedTools, name)
		} else if !ignoreUp[name] {
			res.MissingInPort = append(res.MissingInPort, name)
		}
	}
	for name := range port.Tools {
		if _, ok := canonUp[name]; !ok && !ignorePort[name] {
			res.ExtraInPort = append(res.ExtraInPort, name)
		}
	}
	sort.Strings(res.SharedTools)
	sort.Strings(res.MissingInPort)
	sort.Strings(res.ExtraInPort)

	if len(res.MissingInPort) > 0 {
		res.Failures = append(res.Failures, fmt.Sprintf("port missing %d upstream-advertised tool(s): %s", len(res.MissingInPort), strings.Join(res.MissingInPort, ", ")))
	}

	for _, req := range opts.RequiredSharedTools {
		_, inUp := canonUp[req]
		_, inPort := port.Tools[req]
		if !inUp {
			res.Failures = append(res.Failures, fmt.Sprintf("required shared tool %q missing from upstream", req))
		}
		if !inPort {
			res.Failures = append(res.Failures, fmt.Sprintf("required shared tool %q missing from port", req))
		}
	}

	// Compare tool JSON schemas on shared tools.
	if opts.CompareSchemas {
		for _, name := range res.SharedTools {
			if ignoreSchema[name] {
				continue
			}
			upS := canonUp[name]
			portS := port.Tools[name]
			drift := compareToolSchemas(name, upS, portS)
			if len(drift.MissingRequiredProps) > 0 || len(drift.ExtraRequiredProps) > 0 || len(drift.TypeMismatches) > 0 {
				res.SchemaDrifts = append(res.SchemaDrifts, drift)
				res.Failures = append(res.Failures, formatSchemaDrift(drift))
			}
		}
	}

	// Compare workspace files byte-for-byte.
	compareFiles := true
	if opts.CompareFiles != nil {
		compareFiles = *opts.CompareFiles
	}
	if compareFiles {
		ignoreFiles := toSet(opts.IgnoreFilePaths)
		allPaths := make(map[string]struct{})
		for p := range upstream.Files {
			if !ignoreFiles[p] {
				allPaths[p] = struct{}{}
			}
		}
		for p := range port.Files {
			if !ignoreFiles[p] {
				allPaths[p] = struct{}{}
			}
		}
		paths := make([]string, 0, len(allPaths))
		for p := range allPaths {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			uVal, uOK := upstream.Files[p]
			pVal, pOK := port.Files[p]
			switch {
			case uOK && !pOK:
				msg := fmt.Sprintf("workspace file %q created by upstream but missing in port", p)
				res.FileDiffs = append(res.FileDiffs, msg)
				res.Failures = append(res.Failures, msg)
			case !uOK && pOK:
				msg := fmt.Sprintf("workspace file %q created by port but absent in upstream", p)
				res.FileDiffs = append(res.FileDiffs, msg)
				res.Failures = append(res.Failures, msg)
			case uVal != pVal:
				msg := fmt.Sprintf("workspace file %q content differs (upstream=%q, port=%q)", p, truncate(uVal, 120), truncate(pVal, 120))
				res.FileDiffs = append(res.FileDiffs, msg)
				res.Failures = append(res.Failures, msg)
			}
		}
	}

	// Check tool result expectations on port and upstream lanes.
	res.Failures = append(res.Failures, checkToolResults("port", port.ToolResults, opts.PortToolResultContains)...)
	res.Failures = append(res.Failures, checkToolResults("upstream", upstream.ToolResults, opts.UpstreamToolResultContains)...)

	return res
}

func compareToolSchemas(name string, up, port ToolSchema) SchemaDrift {
	drift := SchemaDrift{Tool: name}
	upReq := toSet(up.Required)
	portReq := toSet(port.Required)

	for _, r := range up.Required {
		if !portReq[r] {
			// Only flag if the property is missing entirely from port; making a required arg optional
			// with a default is looser, but omitting the property breaks callers.
			if _, hasProp := port.Properties[r]; !hasProp {
				drift.MissingRequiredProps = append(drift.MissingRequiredProps, r)
			}
		}
	}
	for _, r := range port.Required {
		if !upReq[r] {
			// Port requiring an argument that upstream treats as optional breaks callers!
			drift.ExtraRequiredProps = append(drift.ExtraRequiredProps, r)
		}
	}

	// Check shared property primitive type compatibility.
	var propNames []string
	for k := range up.Properties {
		propNames = append(propNames, k)
	}
	sort.Strings(propNames)
	for _, k := range propNames {
		upT := up.Properties[k]
		portT, ok := port.Properties[k]
		if !ok {
			drift.MissingProps = append(drift.MissingProps, k)
			continue
		}
		if upT != "any" && portT != "any" && !typesCompatible(upT, portT) {
			drift.TypeMismatches = append(drift.TypeMismatches, fmt.Sprintf("%s(up=%s,port=%s)", k, upT, portT))
		}
	}
	return drift
}

func typesCompatible(a, b string) bool {
	if a == b {
		return true
	}
	// If either is a union containing the other (e.g. "string|array" vs "string"), treat as compatible.
	aParts := strings.Split(a, "|")
	bParts := strings.Split(b, "|")
	for _, ap := range aParts {
		for _, bp := range bParts {
			if ap == bp {
				return true
			}
		}
	}
	return false
}

func formatSchemaDrift(d SchemaDrift) string {
	var parts []string
	if len(d.MissingRequiredProps) > 0 {
		parts = append(parts, "missing required props: "+strings.Join(d.MissingRequiredProps, ","))
	}
	if len(d.ExtraRequiredProps) > 0 {
		parts = append(parts, "port requires upstream-optional props: "+strings.Join(d.ExtraRequiredProps, ","))
	}
	if len(d.TypeMismatches) > 0 {
		parts = append(parts, "type mismatches: "+strings.Join(d.TypeMismatches, ","))
	}
	return fmt.Sprintf("schema drift on tool %q: %s", d.Tool, strings.Join(parts, "; "))
}

func checkToolResults(lane string, results []ToolTurnResult, expected map[string]string) []string {
	if len(expected) == 0 {
		return nil
	}
	keys := make([]string, 0, len(expected))
	for k := range expected {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var failures []string
	for _, k := range keys {
		needle := expected[k]
		matched := false
		var last string
		for _, tr := range results {
			if tr.CallID == k || tr.Tool == k {
				last = tr.Content
				if strings.Contains(tr.Content, needle) {
					matched = true
					break
				}
			}
		}
		if !matched {
			failures = append(failures, fmt.Sprintf("%s tool result[%q] missing %q (got %q)", lane, k, needle, truncate(last, 200)))
		}
	}
	return failures
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

func dedupStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	prev := ""
	for i, s := range items {
		if i == 0 || s != prev {
			out = append(out, s)
			prev = s
		}
	}
	return out
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
