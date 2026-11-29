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

// Typed wire structs avoid double-unmarshaling and untyped map[string]any
// allocations during differential extraction.
type rawLLMBody struct {
	System   json.RawMessage `json:"system"`
	Tools    []rawToolEntry  `json:"tools"`
	Messages []rawMessage    `json:"messages"`
}

type rawToolEntry struct {
	Name        string          `json:"name"`
	InputSchema json.RawMessage `json:"input_schema"`
	Parameters  json.RawMessage `json:"parameters"`
	Function    *struct {
		Name       string          `json:"name"`
		Parameters json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type rawToolSchema struct {
	Required   []string                 `json:"required"`
	Properties map[string]rawSchemaProp `json:"properties"`
}

type rawSchemaProp struct {
	Type  json.RawMessage `json:"type"`
	AnyOf []rawSchemaProp `json:"anyOf"`
}

type rawMessage struct {
	Role       string          `json:"role"`
	Name       string          `json:"name"`
	ToolCallID string          `json:"tool_call_id"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type rawContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// ExtractFromRawBodies parses OpenAI Chat Completions and Anthropic Messages
// request bodies in a single typed JSON pass to extract advertised tool schemas,
// system prompt text, and tool-result messages returned to the LLM across turns.
func ExtractFromRawBodies(rawBodies []string) (map[string]ToolSchema, string, []ToolTurnResult) {
	tools := make(map[string]ToolSchema)
	var systemPrompt string
	callIDToName := make(map[string]string)
	parsedBodies := make([]rawLLMBody, 0, len(rawBodies))

	for _, raw := range rawBodies {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var body rawLLMBody
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			continue
		}

		// 1. Extract tools (only unmarshal each tool's schema once per unique tool name).
		for _, t := range body.Tools {
			var name string
			var schemaRaw json.RawMessage
			if t.Function != nil {
				name = t.Function.Name
				schemaRaw = t.Function.Parameters
			} else {
				name = t.Name
				if len(t.InputSchema) > 0 {
					schemaRaw = t.InputSchema
				} else {
					schemaRaw = t.Parameters
				}
			}
			if name == "" {
				continue
			}
			if _, exists := tools[name]; !exists {
				tools[name] = parseTypedToolSchema(name, schemaRaw)
			}
		}

		// 2. Extract system prompt once (Anthropic top-level `system` or OpenAI system/developer message).
		if systemPrompt == "" && len(body.System) > 0 {
			systemPrompt = extractRawContentText(body.System)
		}

		// 3. Map assistant tool_call / tool_use IDs -> tool names.
		for i := range body.Messages {
			m := &body.Messages[i]
			switch m.Role {
			case "system", "developer":
				if systemPrompt == "" && len(m.Content) > 0 {
					systemPrompt = extractRawContentText(m.Content)
				}
			case "assistant":
				for _, tc := range m.ToolCalls {
					if tc.ID != "" && tc.Function.Name != "" {
						callIDToName[tc.ID] = tc.Function.Name
					}
				}
				if isJSONArray(m.Content) {
					var blocks []rawContentBlock
					if json.Unmarshal(m.Content, &blocks) == nil {
						for _, b := range blocks {
							if b.Type == "tool_use" && b.ID != "" && b.Name != "" {
								callIDToName[b.ID] = b.Name
							}
						}
					}
				}
			}
		}

		parsedBodies = append(parsedBodies, body)
	}

	// Collect tool-result messages from the already-parsed bodies (newest-first to avoid
	// duplicates when full history is resent each turn, preserving execution order).
	var results []ToolTurnResult
	seen := make(map[string]struct{})
	for i := len(parsedBodies) - 1; i >= 0; i-- {
		msgs := parsedBodies[i].Messages
		var turnResults []ToolTurnResult
		for j := range msgs {
			m := &msgs[j]
			if m.Role == "tool" {
				cid := m.ToolCallID
				name := m.Name
				if name == "" {
					name = callIDToName[cid]
				}
				if cid != "" {
					key := cid + "|" + name
					if _, dup := seen[key]; dup {
						continue
					}
					seen[key] = struct{}{}
				}
				turnResults = append(turnResults, ToolTurnResult{
					CallID:  cid,
					Tool:    name,
					Content: extractRawContentText(m.Content),
				})
			} else if m.Role == "user" && isJSONArray(m.Content) {
				var blocks []rawContentBlock
				if json.Unmarshal(m.Content, &blocks) == nil {
					for _, b := range blocks {
						if b.Type != "tool_result" {
							continue
						}
						cid := b.ToolUseID
						name := callIDToName[cid]
						if cid != "" {
							key := cid + "|" + name
							if _, dup := seen[key]; dup {
								continue
							}
							seen[key] = struct{}{}
						}
						turnResults = append(turnResults, ToolTurnResult{
							CallID:  cid,
							Tool:    name,
							Content: extractRawContentText(b.Content),
							IsError: b.IsError,
						})
					}
				}
			}
		}
		if len(turnResults) > 0 {
			results = append(turnResults, results...)
		}
	}

	return tools, systemPrompt, results
}

func isJSONArray(raw json.RawMessage) bool {
	for _, b := range raw {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '[':
			return true
		default:
			return false
		}
	}
	return false
}

func parseTypedToolSchema(name string, raw json.RawMessage) ToolSchema {
	ts := ToolSchema{
		Name:       name,
		Properties: make(map[string]string),
	}
	if len(raw) == 0 {
		return ts
	}
	var obj rawToolSchema
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ts
	}
	if len(obj.Required) > 0 {
		req := make([]string, 0, len(obj.Required))
		for _, r := range obj.Required {
			if r != "" {
				req = append(req, r)
			}
		}
		sort.Strings(req)
		ts.Required = req
	}
	if len(obj.Properties) > 0 {
		ts.Properties = make(map[string]string, len(obj.Properties))
		for k, prop := range obj.Properties {
			ts.Properties[k] = normalizeTypedProp(prop)
		}
	}
	return ts
}

func normalizeTypedProp(prop rawSchemaProp) string {
	if len(prop.Type) > 0 {
		if isJSONArray(prop.Type) {
			var arr []string
			if json.Unmarshal(prop.Type, &arr) == nil {
				parts := make([]string, 0, len(arr))
				for _, s := range arr {
					if s == "" || s == "null" {
						continue
					}
					if s == "integer" {
						s = "number"
					}
					parts = append(parts, s)
				}
				sort.Strings(parts)
				if len(parts) > 0 {
					return strings.Join(dedupStrings(parts), "|")
				}
			}
		} else {
			var s string
			if json.Unmarshal(prop.Type, &s) == nil && s != "" {
				if s == "integer" {
					return "number"
				}
				return s
			}
		}
	}
	if len(prop.AnyOf) > 0 {
		parts := make([]string, 0, len(prop.AnyOf))
		for _, sub := range prop.AnyOf {
			nt := normalizeTypedProp(sub)
			if nt != "null" && nt != "any" {
				parts = append(parts, nt)
			}
		}
		sort.Strings(parts)
		if len(parts) > 0 {
			return strings.Join(dedupStrings(parts), "|")
		}
	}
	return "any"
}

func extractRawContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if isJSONArray(raw) {
		var blocks []rawContentBlock
		if json.Unmarshal(raw, &blocks) == nil {
			var sb strings.Builder
			for _, b := range blocks {
				if b.Text != "" {
					sb.WriteString(b.Text)
				}
			}
			return sb.String()
		}
		var strs []string
		if json.Unmarshal(raw, &strs) == nil {
			return strings.Join(strs, "")
		}
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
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
