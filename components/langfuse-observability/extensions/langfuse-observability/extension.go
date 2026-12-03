// SPDX-License-Identifier: MIT

// Package langfuse_observability is a Go port of @langfuse/pi-observability-plugin
// (commit 801108fac709ee5e72aa57b5a03ab4bfb1d2195b, v0.1.2): it traces prompts,
// agent turns, model generations, tool executions, compactions, branch summaries,
// and subagent hierarchies to Langfuse over OTLP/HTTP JSON.
package langfuse_observability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	extensionName               = "@langfuse/pi-observability-plugin"
	extensionVersion            = "0.1.2"
	rootObservationName         = "Conversational Turn"
	subagentRootObservationName = "Subagent Turn"
	traceName                   = "Pi Turn"
	generationPrefix            = "LLM Call"
	toolPrefix                  = "Tool:"
	compactionObservationName   = "Compaction"
	branchSummaryObsName        = "Branch Summary"
	toolUsageObservationName    = "Tool LLM Usage"

	envParentTraceID   = "LANGFUSE_PI_PARENT_TRACE_ID"
	envParentSpanID    = "LANGFUSE_PI_PARENT_SPAN_ID"
	envParentSessionID = "LANGFUSE_PI_PARENT_SESSION_ID"
	envParentDepth     = "LANGFUSE_PI_PARENT_DEPTH"

	secretRedactionMark = "[redacted-langfuse-secret]"
	cycleMark           = "[circular-ref]"
	defaultMaxChars     = 20000

	flushTimeout            = 3000 * time.Millisecond
	exitFlushWithMediaLimit = 15000 * time.Millisecond
)

var (
	baseTags          = []string{"pi"}
	hexTraceIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hexSpanIDPattern  = regexp.MustCompile(`^[0-9a-f]{16}$`)
	allZerosPattern   = regexp.MustCompile(`^0+$`)
	langfuseKeyRegex  = `\b[sp]k-lf-[\w-]+\b`
	base64Pattern     = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
	whitespacePattern = regexp.MustCompile(`\s+`)
	dataURIDetect     = regexp.MustCompile(`data:[^;,]{0,100};base64,`)
	dataURIMark       = regexp.MustCompile(`data:[^;,]{0,100};base64,[A-Za-z0-9+/]+=*`)
)

// logWriter receives diagnostic messages when PI_LANGFUSE_DEBUG=true or on
// unreadable config / media flush timeout. Defaults to io.Discard so fused
// extension packages never touch process-global os.Stderr.
var logWriter io.Writer = io.Discard

// InheritedParent captures parent trace context propagated through process
// environment variables when Pi spawns subagents.
type InheritedParent struct {
	SpanContext SpanContext
	SessionID   string
	Depth       int
}

// ReadInheritedParent parses parent trace context from env (defaulting to
// os.Getenv when env is nil).
func ReadInheritedParent(env func(string) string) *InheritedParent {
	if env == nil {
		env = os.Getenv
	}
	traceID := strings.ToLower(strings.TrimSpace(env(envParentTraceID)))
	spanID := strings.ToLower(strings.TrimSpace(env(envParentSpanID)))
	if traceID == "" || spanID == "" {
		return nil
	}
	if !hexTraceIDPattern.MatchString(traceID) || !hexSpanIDPattern.MatchString(spanID) {
		return nil
	}
	if allZerosPattern.MatchString(traceID) || allZerosPattern.MatchString(spanID) {
		return nil
	}
	depth := 0
	if raw := strings.TrimSpace(env(envParentDepth)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			depth = parsed
		}
	}
	return &InheritedParent{
		SpanContext: SpanContext{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: 0x01,
			IsRemote:   true,
		},
		SessionID: strings.TrimSpace(env(envParentSessionID)),
		Depth:     depth,
	}
}

// LangfuseConfig holds credentials and metadata labels for exporting traces.
type LangfuseConfig struct {
	PublicKey   string `json:"publicKey"`
	SecretKey   string `json:"secretKey"`
	BaseURL     string `json:"baseUrl"`
	UserID      string `json:"userId,omitempty"`
	Environment string `json:"environment,omitempty"`
	Release     string `json:"release,omitempty"`
}

// LoadConfig resolves Langfuse configuration from environment variables and
// `<agentDir>/langfuse.json`. Returns nil when tracing is disabled or keys are
// absent.
func LoadConfig() *LangfuseConfig {
	return loadConfigFrom(os.Getenv, resolveAgentDir)
}

func resolveAgentDir() string {
	if dir, err := sdk.AgentDir(); err == nil && dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".pig", "agent")
}

func loadConfigFrom(getenv func(string) string, agentDirFn func() string) *LangfuseConfig {
	if strings.EqualFold(strings.TrimSpace(getenv("LANGFUSE_TRACING_ENABLED")), "false") {
		return nil
	}
	fileCfg := readConfigFile(agentDirFn)

	firstNonEmpty := func(vals ...string) string {
		for _, v := range vals {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
		return ""
	}

	publicKey := firstNonEmpty(getenv("LANGFUSE_PUBLIC_KEY"), fileCfg.PublicKey)
	secretKey := firstNonEmpty(getenv("LANGFUSE_SECRET_KEY"), fileCfg.SecretKey)
	if publicKey == "" || secretKey == "" {
		return nil
	}
	baseURL := firstNonEmpty(
		getenv("LANGFUSE_BASE_URL"),
		getenv("LANGFUSE_HOST"),
		fileCfg.BaseURL,
		"https://cloud.langfuse.com",
	)
	return &LangfuseConfig{
		PublicKey:   publicKey,
		SecretKey:   secretKey,
		BaseURL:     strings.TrimRight(baseURL, "/"),
		UserID:      firstNonEmpty(getenv("LANGFUSE_USER_ID"), fileCfg.UserID),
		Environment: firstNonEmpty(getenv("LANGFUSE_TRACING_ENVIRONMENT"), fileCfg.Environment),
		Release:     firstNonEmpty(getenv("LANGFUSE_RELEASE"), fileCfg.Release),
	}
}

func readConfigFile(agentDirFn func() string) LangfuseConfig {
	if agentDirFn == nil {
		return LangfuseConfig{}
	}
	dir := strings.TrimSpace(agentDirFn())
	if dir == "" {
		return LangfuseConfig{}
	}
	path := filepath.Join(dir, "langfuse.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(logWriter, "[pi-langfuse] Ignoring unreadable langfuse.json: %v\n", err)
		}
		return LangfuseConfig{}
	}
	var cfg LangfuseConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		fmt.Fprintf(logWriter, "[pi-langfuse] Ignoring unreadable langfuse.json: %v\n", err)
		return LangfuseConfig{}
	}
	return cfg
}

func maxCharsLimit() int {
	raw := strings.TrimSpace(os.Getenv("PI_LANGFUSE_MAX_CHARS"))
	if raw == "" {
		return defaultMaxChars
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultMaxChars
	}
	return n
}

func emitImageMediaEnabled() bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("LANGFUSE_MEDIA_UPLOAD_ENABLED")))
	if raw == "" {
		return true
	}
	return raw != "false" && raw != "0"
}

func debugLog(args ...any) {
	if os.Getenv("PI_LANGFUSE_DEBUG") == "true" {
		fmt.Fprintln(logWriter, append([]any{"[pi-langfuse]"}, args...)...)
	}
}

// ---------------------------------------------------------------------------
// Payload helpers
// ---------------------------------------------------------------------------

// TruncationMeta records whether text was truncated and its original length.
type TruncationMeta struct {
	Truncated bool   `json:"truncated"`
	OrigLen   int    `json:"orig_len"`
	KeptLen   int    `json:"kept_len,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// TruncateText head-truncates text beyond PI_LANGFUSE_MAX_CHARS (default 20000)
// and computes a SHA-256 digest of the full text when truncated.
func TruncateText(text string) (string, TruncationMeta) {
	limit := maxCharsLimit()
	runes := []rune(text)
	if len(runes) <= limit {
		return text, TruncationMeta{Truncated: false, OrigLen: len(runes)}
	}
	sum := sha256.Sum256([]byte(text))
	return string(runes[:limit]), TruncationMeta{
		Truncated: true,
		OrigLen:   len(runes),
		KeptLen:   limit,
		SHA256:    hex.EncodeToString(sum[:]),
	}
}

// CreateSecretRedactor returns a recursive redactor that replaces Langfuse API
// key tokens (`sk-lf-...`, `pk-lf-...`) and any extra literal secrets with
// `[redacted-langfuse-secret]`, collapsing circular references to
// `[circular-ref]`.
func CreateSecretRedactor(extraSecrets ...string) func(any) any {
	alts := make([]string, 0, len(extraSecrets)+1)
	for _, s := range extraSecrets {
		if s != "" {
			alts = append(alts, regexp.QuoteMeta(s))
		}
	}
	alts = append(alts, langfuseKeyRegex)
	pattern := regexp.MustCompile(strings.Join(alts, "|"))

	var walk func(value any, ancestors map[uintptr]bool) any
	walk = func(value any, ancestors map[uintptr]bool) any {
		if value == nil {
			return nil
		}
		switch v := value.(type) {
		case string:
			return pattern.ReplaceAllString(v, secretRedactionMark)
		case []string:
			out := make([]string, len(v))
			for i, item := range v {
				out[i] = pattern.ReplaceAllString(item, secretRedactionMark)
			}
			return out
		case []any:
			ptr := reflect.ValueOf(v).Pointer()
			if ptr != 0 && ancestors[ptr] {
				return cycleMark
			}
			next := copyAncestors(ancestors, ptr)
			out := make([]any, len(v))
			for i, item := range v {
				out[i] = walk(item, next)
			}
			return out
		case map[string]any:
			ptr := reflect.ValueOf(v).Pointer()
			if ptr != 0 && ancestors[ptr] {
				return cycleMark
			}
			next := copyAncestors(ancestors, ptr)
			out := make(map[string]any, len(v))
			for k, field := range v {
				out[k] = walk(field, next)
			}
			return out
		case map[string]string:
			out := make(map[string]string, len(v))
			for k, field := range v {
				out[k] = pattern.ReplaceAllString(field, secretRedactionMark)
			}
			return out
		default:
			return value
		}
	}

	return func(value any) any {
		return walk(value, nil)
	}
}

func copyAncestors(src map[uintptr]bool, add uintptr) map[uintptr]bool {
	dst := make(map[uintptr]bool, len(src)+1)
	for k, v := range src {
		dst[k] = v
	}
	if add != 0 {
		dst[add] = true
	}
	return dst
}

var redactLangfuseKeys = CreateSecretRedactor()

// ExtractText extracts concatenated plain text from a Pi message content value.
func ExtractText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, item := range c {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if typ, _ := m["type"].(string); typ == "text" {
				if text, ok := m["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String()
	default:
		return ""
	}
}

// ToolCallSummary is the {id, name} pair recorded on assistant generation output.
type ToolCallSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ExtractToolCalls returns {id, name} summaries for all toolCall content parts.
func ExtractToolCalls(content any) []ToolCallSummary {
	items, ok := content.([]any)
	if !ok {
		return nil
	}
	var out []ToolCallSummary
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if typ, _ := m["type"].(string); typ == "toolCall" {
			id, _ := m["id"].(string)
			name, _ := m["name"].(string)
			out = append(out, ToolCallSummary{ID: id, Name: name})
		}
	}
	return out
}

// PiImagePart represents a base64 image block in Pi message or tool content.
type PiImagePart struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// ExtractImages extracts valid image parts from a Pi content array.
func ExtractImages(content any) []PiImagePart {
	items, ok := content.([]any)
	if !ok {
		return nil
	}
	var out []PiImagePart
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["type"].(string)
		data, dataOK := m["data"].(string)
		mime, mimeOK := m["mimeType"].(string)
		if typ == "image" && dataOK && mimeOK {
			out = append(out, PiImagePart{Type: "image", Data: data, MimeType: mime})
		}
	}
	return out
}

// DescribeImage formats a compact human-readable placeholder for an image.
func DescribeImage(image PiImagePart) string {
	mime := image.MimeType
	if mime == "" {
		mime = "unknown type"
	}
	if image.Data == "" {
		return fmt.Sprintf("[image %s]", mime)
	}
	kb := (len(image.Data) * 3) / 4 / 1024
	return fmt.Sprintf("[image %s ~%dKB]", mime, kb)
}

// RenderContentWithImageMarkers renders text parts and image placeholders joined
// with newlines.
func RenderContentWithImageMarkers(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := m["type"].(string)
			switch typ {
			case "text":
				if text, ok := m["text"].(string); ok && text != "" {
					parts = append(parts, text)
				}
			case "image":
				data, _ := m["data"].(string)
				mime, _ := m["mimeType"].(string)
				parts = append(parts, DescribeImage(PiImagePart{Type: "image", Data: data, MimeType: mime}))
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

// ToDataURI validates raw base64 image data and formats an RFC 2397 data URI.
func ToDataURI(image PiImagePart) (string, bool) {
	data := whitespacePattern.ReplaceAllString(image.Data, "")
	if data == "" || !base64Pattern.MatchString(data) {
		return "", false
	}
	if image.MimeType == "" || strings.Contains(image.MimeType, ";") {
		return "", false
	}
	return fmt.Sprintf("data:%s;base64,%s", image.MimeType, data), true
}

// ToMultimodalContent returns text unchanged when there are no valid images, or
// OpenAI-style multimodal content parts when images are present.
func ToMultimodalContent(text string, images []PiImagePart) any {
	var urls []string
	for _, img := range images {
		if uri, ok := ToDataURI(img); ok {
			urls = append(urls, uri)
		}
	}
	if len(urls) == 0 {
		return text
	}
	parts := make([]map[string]any, 0, len(urls)+1)
	if text != "" {
		parts = append(parts, map[string]any{"type": "text", "text": text})
	}
	for _, u := range urls {
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": u},
		})
	}
	return parts
}

// PiUsageCost mirrors Pi's per-token cost breakdown.
type PiUsageCost struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
	Total      float64
}

// PiUsage mirrors Pi's token usage structure.
type PiUsage struct {
	Input        int
	Output       int
	CacheRead    int
	CacheWrite   int
	Reasoning    int
	CacheWrite1h int
	Cost         *PiUsageCost
}

func resolveReasoningSplit(usage PiUsage) (int, bool) {
	reasoning := usage.Reasoning
	return reasoning, reasoning > 0 && reasoning <= usage.Output
}

// BuildUsageDetails converts Pi usage counts into Langfuse's disjoint usage
// buckets, splitting reasoning tokens out of output when valid.
func BuildUsageDetails(usage PiUsage) map[string]int {
	details := map[string]int{}
	if usage.Input > 0 {
		details["input"] = usage.Input
	}
	reasoning, canSplit := resolveReasoningSplit(usage)
	output := usage.Output
	if canSplit {
		output = usage.Output - reasoning
	}
	if output > 0 {
		details["output"] = output
	}
	if canSplit {
		details["output_reasoning_tokens"] = reasoning
	}
	if usage.CacheRead > 0 {
		details["cache_read_input_tokens"] = usage.CacheRead
	}
	if usage.CacheWrite > 0 {
		details["cache_creation_input_tokens"] = usage.CacheWrite
	}
	if len(details) == 0 {
		return nil
	}
	return details
}

// BuildCostDetails converts Pi cost counts into Langfuse's cost buckets,
// mirroring BuildUsageDetails keys.
func BuildCostDetails(usage PiUsage) map[string]float64 {
	cost := usage.Cost
	if cost == nil || !(cost.Total > 0) {
		return nil
	}
	details := map[string]float64{"total": cost.Total}
	if cost.Input > 0 {
		details["input"] = cost.Input
	}
	if cost.Output > 0 {
		reasoning, canSplit := resolveReasoningSplit(usage)
		if canSplit {
			reasoningCost := cost.Output * (float64(reasoning) / float64(usage.Output))
			nonReasoningCost := cost.Output - reasoningCost
			if nonReasoningCost > 0 {
				details["output"] = nonReasoningCost
			}
			if reasoningCost > 0 {
				details["output_reasoning_tokens"] = reasoningCost
			}
		} else {
			details["output"] = cost.Output
		}
	}
	if cost.CacheRead > 0 {
		details["cache_read_input_tokens"] = cost.CacheRead
	}
	if cost.CacheWrite > 0 {
		details["cache_creation_input_tokens"] = cost.CacheWrite
	}
	return details
}

func parseUsage(raw any) *PiUsage {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	u := &PiUsage{
		Input:        asInt(m["input"]),
		Output:       asInt(m["output"]),
		CacheRead:    asInt(m["cacheRead"]),
		CacheWrite:   asInt(m["cacheWrite"]),
		Reasoning:    asInt(m["reasoning"]),
		CacheWrite1h: asInt(m["cacheWrite1h"]),
	}
	if cm, ok := m["cost"].(map[string]any); ok {
		u.Cost = &PiUsageCost{
			Input:      asFloat(cm["input"]),
			Output:     asFloat(cm["output"]),
			CacheRead:  asFloat(cm["cacheRead"]),
			CacheWrite: asFloat(cm["cacheWrite"]),
			Total:      asFloat(cm["total"]),
		}
	}
	return u
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return 0
}

func asFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	}
	return 0
}

func safeStringify(value any) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	b, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(b)
}

// ---------------------------------------------------------------------------
// Per-prompt trace state & Extension factory
// ---------------------------------------------------------------------------

type openGeneration struct {
	obs           *Span
	index         int
	sawFirstToken bool
	finished      bool
}

type openTool struct {
	obs       *Span
	name      string
	startedAt time.Time
}

type pendingToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
}

type promptState struct {
	root               *Span
	turnNumber         int
	generationCount    int
	openGen            *openGeneration
	openTools          map[string]*openTool
	pendingToolResults []pendingToolResult
	lastAssistantText  string
	sawError           bool
	userText           string
	turnImages         []PiImagePart
}

type tracer struct {
	mu                  sync.Mutex
	config              LangfuseConfig
	exporter            *OTLPExporter
	state               *promptState
	traceAttributes     map[string]any
	gitBranch           string
	sessionHadImages    bool
	fallbackTurnCounter int
	lastPromptText      string
	compactionStartedAt *time.Time
	inheritedParent     *InheritedParent
	inheritedParentEnv  map[string]envSnapshot
}

type envSnapshot struct {
	value string
	ok    bool
}

func newTracer(cfg LangfuseConfig) *tracer {
	snap := make(map[string]envSnapshot, 4)
	for _, key := range []string{envParentTraceID, envParentSpanID, envParentSessionID, envParentDepth} {
		v, ok := os.LookupEnv(key)
		snap[key] = envSnapshot{value: v, ok: ok}
	}
	return &tracer{
		config:             cfg,
		traceAttributes:    map[string]any{},
		inheritedParent:    ReadInheritedParent(nil),
		inheritedParentEnv: snap,
	}
}

func (tr *tracer) ensureExporterLocked() *OTLPExporter {
	if tr.exporter == nil || tr.exporter.IsShutdown() {
		tr.exporter = NewOTLPExporter(tr.config, func() map[string]any {
			out := make(map[string]any, len(tr.traceAttributes))
			for k, v := range tr.traceAttributes {
				out[k] = v
			}
			return out
		})
	}
	return tr.exporter
}

func (tr *tracer) resolveTurnNumberLocked(ctx sdk.Context, promptText string) int {
	entries, err := ctx.GetEntries()
	if err != nil {
		tr.fallbackTurnCounter++
		return tr.fallbackTurnCounter
	}
	type entryMsg struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	type sessionEntry struct {
		Type    string    `json:"type"`
		Message *entryMsg `json:"message"`
	}
	var userMsgs []entryMsg
	for _, raw := range entries {
		var e sessionEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			continue
		}
		if e.Type == "message" && e.Message != nil && e.Message.Role == "user" {
			userMsgs = append(userMsgs, *e.Message)
		}
	}
	count := len(userMsgs)
	if count > 0 {
		last := userMsgs[count-1]
		if ExtractText(last.Content) != promptText {
			count++
		}
	}
	if count < 1 {
		count = 1
	}
	tr.fallbackTurnCounter = count
	return count
}

func (tr *tracer) closeDanglingObservationsLocked(reason string) {
	if tr.state == nil {
		return
	}
	for _, tool := range tr.state.openTools {
		tool.obs.Update(ObservationUpdate{
			Level:         "WARNING",
			StatusMessage: "Tool run " + reason,
			Metadata:      map[string]any{reason: true},
		})
		tool.obs.End()
	}
	tr.state.openTools = map[string]*openTool{}

	if gen := tr.state.openGen; gen != nil && !gen.finished {
		gen.obs.Update(ObservationUpdate{
			Level:         "WARNING",
			StatusMessage: "Generation " + reason,
			Metadata:      map[string]any{reason: true},
		})
		gen.obs.End()
		gen.finished = true
	}
	tr.state.openGen = nil
}

func (tr *tracer) publishParentContextLocked(root *Span, sessionID string) {
	sc := root.Context()
	if !sc.IsSampled() {
		return
	}
	depth := 1
	if tr.inheritedParent != nil {
		depth = tr.inheritedParent.Depth + 1
	}
	_ = os.Setenv(envParentTraceID, sc.TraceID)
	_ = os.Setenv(envParentSpanID, sc.SpanID)
	_ = os.Setenv(envParentSessionID, sessionID)
	_ = os.Setenv(envParentDepth, strconv.Itoa(depth))
}

func (tr *tracer) withdrawParentContextLocked() {
	for key, snap := range tr.inheritedParentEnv {
		if !snap.ok {
			_ = os.Unsetenv(key)
		} else {
			_ = os.Setenv(key, snap.value)
		}
	}
}

func (tr *tracer) finalizeRootLocked(cancelled bool) {
	if tr.state == nil {
		return
	}
	tr.closeDanglingObservationsLocked("interrupted")
	outText, meta := TruncateText(tr.state.lastAssistantText)
	var media []PiImagePart
	if emitImageMediaEnabled() {
		media = tr.state.turnImages
	}
	if len(media) > 0 {
		tr.sessionHadImages = true
	}
	upd := ObservationUpdate{
		Metadata: map[string]any{
			"assistant_text_meta": meta,
		},
	}
	if len(media) > 0 {
		upd.HasInput = true
		upd.Input = map[string]any{
			"role":    "user",
			"content": ToMultimodalContent(tr.state.userText, media),
		}
	}
	if tr.state.lastAssistantText != "" {
		upd.HasOutput = true
		upd.Output = map[string]any{
			"role":    "assistant",
			"content": outText,
		}
	}
	if tr.state.sawError {
		upd.Level = "ERROR"
	}
	if len(tr.state.turnImages) > 0 {
		upd.Metadata["image_count"] = len(tr.state.turnImages)
	}
	if cancelled {
		upd.Metadata["cancelled"] = true
	}
	tr.state.root.Update(upd)
	tr.state.root.End()
	tr.withdrawParentContextLocked()
	tr.state = nil
}

func (tr *tracer) flush(budget time.Duration) {
	tr.mu.Lock()
	exp := tr.exporter
	hadImages := tr.sessionHadImages
	tr.mu.Unlock()
	if exp == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	if err := exp.ForceFlush(ctx); err != nil {
		if ctx.Err() == context.DeadlineExceeded && hadImages {
			fmt.Fprintf(logWriter, "[pi-langfuse] flush timed out after %dms with media pending — images may be missing from the trace\n", budget.Milliseconds())
		}
		// Tracing must never break the session.
	}
}

func (tr *tracer) emitSummarizationGeneration(name string, ctx sdk.Context, upd ObservationUpdate, startedAt *time.Time) {
	tr.mu.Lock()
	if tr.state != nil {
		parent := tr.state.root.Context()
		exp := tr.ensureExporterLocked()
		obs := exp.StartSpan(name, "generation", &parent, startedAt, upd)
		obs.End()
		tr.mu.Unlock()
		return
	}
	exp := tr.ensureExporterLocked()
	sessionID, _ := ctx.GetSessionID()
	traceAttrs := map[string]any{
		AttrTraceSessionID: sessionID,
		AttrTraceTags:      baseTags,
	}
	if tr.inheritedParent == nil {
		traceAttrs[AttrTraceName] = "Pi " + name
	} else if tr.inheritedParent.SessionID != "" {
		traceAttrs[AttrTraceSessionID] = tr.inheritedParent.SessionID
	}
	if tr.config.UserID != "" {
		traceAttrs[AttrTraceUserID] = tr.config.UserID
	}
	tr.traceAttributes = traceAttrs
	if upd.Metadata == nil {
		upd.Metadata = map[string]any{}
	}
	upd.Metadata["source"] = "pi"
	upd.Metadata["extension"] = extensionName
	upd.Metadata["extension_version"] = extensionVersion
	upd.Metadata["session_id"] = sessionID
	var parent *SpanContext
	if tr.inheritedParent != nil {
		sc := tr.inheritedParent.SpanContext
		parent = &sc
	}
	obs := exp.StartSpan(name, "generation", parent, startedAt, upd)
	obs.End()
	tr.mu.Unlock()

	tr.flush(flushTimeout)
}

// ---------------------------------------------------------------------------
// Lifecycle event handlers (12 upstream hooks)
// ---------------------------------------------------------------------------

func (tr *tracer) onSessionStart(ctx sdk.Context, _ map[string]any) (any, error) {
	debugLog("session_start")
	if ctx.HasUI() {
		ctx.SetStatus("langfuse", "langfuse ✓")
	}
	res, err := ctx.ExecWithOptions("git", []string{"rev-parse", "--abbrev-ref", "HEAD"}, sdk.ExecOptions{Timeout: 1000})
	branch := ""
	if err == nil && res != nil && res.ExitCode == 0 {
		branch = strings.TrimSpace(res.Stdout)
	}
	tr.mu.Lock()
	tr.gitBranch = branch
	tr.mu.Unlock()
	return nil, nil
}

func (tr *tracer) onBeforeAgentStart(ctx sdk.Context, data map[string]any) (any, error) {
	debugLog("before_agent_start")
	tr.mu.Lock()
	defer tr.mu.Unlock()

	exp := tr.ensureExporterLocked()
	if tr.state != nil {
		tr.finalizeRootLocked(true)
	}

	sessionID, _ := ctx.GetSessionID()
	prompt, _ := data["prompt"].(string)
	turnNumber := tr.resolveTurnNumberLocked(ctx, prompt)
	promptImages := ExtractImages(data["images"])
	promptText, userMeta := TruncateText(prompt)

	userParts := make([]string, 0, 1+len(promptImages))
	if promptText != "" {
		userParts = append(userParts, promptText)
	}
	for _, img := range promptImages {
		userParts = append(userParts, DescribeImage(img))
	}
	userText := strings.Join(userParts, "\n")
	tr.lastPromptText = userText

	isSubagent := tr.inheritedParent != nil
	traceAttrs := map[string]any{
		AttrTraceTags: baseTags,
	}
	if !isSubagent {
		traceAttrs[AttrTraceName] = traceName
		traceAttrs[AttrTraceSessionID] = sessionID
	} else {
		if tr.inheritedParent.SessionID != "" {
			traceAttrs[AttrTraceSessionID] = tr.inheritedParent.SessionID
		} else {
			traceAttrs[AttrTraceSessionID] = sessionID
		}
	}
	if tr.config.UserID != "" {
		traceAttrs[AttrTraceUserID] = tr.config.UserID
	}
	tr.traceAttributes = traceAttrs

	obsName := rootObservationName
	var parent *SpanContext
	if isSubagent {
		obsName = subagentRootObservationName
		sc := tr.inheritedParent.SpanContext
		parent = &sc
	}

	meta := map[string]any{
		"source":            "pi",
		"extension":         extensionName,
		"extension_version": extensionVersion,
		"session_id":        sessionID,
		"turn_number":       turnNumber,
		"cwd":               ctx.Cwd(),
		"user_text_meta":    userMeta,
	}
	if tr.gitBranch != "" {
		meta["git_branch"] = tr.gitBranch
	}
	if modelID := ctx.Model(); modelID != "" {
		meta["model"] = modelID
		if provider := ctx.ModelProvider(); provider != "" {
			meta["provider"] = provider
		}
	}
	if isSubagent {
		meta["pi_subagent"] = true
		meta["subagent_depth"] = tr.inheritedParent.Depth
		if tr.inheritedParent.SessionID != "" {
			meta["parent_session_id"] = tr.inheritedParent.SessionID
		}
	}

	root := exp.StartSpan(obsName, "span", parent, nil, ObservationUpdate{
		HasInput: true,
		Input:    map[string]any{"role": "user", "content": userText},
		Metadata: meta,
	})

	turnImages := make([]PiImagePart, len(promptImages))
	copy(turnImages, promptImages)
	tr.state = &promptState{
		root:       root,
		turnNumber: turnNumber,
		openTools:  map[string]*openTool{},
		userText:   userText,
		turnImages: turnImages,
	}
	tr.publishParentContextLocked(root, sessionID)
	debugLog("root created, turn", turnNumber)
	return nil, nil
}

func (tr *tracer) onBeforeProviderRequest(ctx sdk.Context, _ map[string]any) (any, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.state == nil {
		return nil, nil
	}
	if tr.state.openGen != nil && !tr.state.openGen.finished {
		gen := tr.state.openGen
		gen.obs.Update(ObservationUpdate{
			Level:         "WARNING",
			StatusMessage: "Superseded by provider retry",
			Metadata:      map[string]any{"superseded": true},
		})
		gen.obs.End()
		gen.finished = true
	}
	tr.state.generationCount++
	index := tr.state.generationCount

	upd := ObservationUpdate{
		Model: ctx.Model(),
		Metadata: map[string]any{
			"assistant_index": index - 1,
		},
	}
	if provider := ctx.ModelProvider(); provider != "" {
		upd.Metadata["provider"] = provider
	}
	if index == 1 {
		upd.HasInput = true
		upd.Input = map[string]any{"role": "user", "content": tr.lastPromptText}
	} else if len(tr.state.pendingToolResults) > 0 {
		results := make([]pendingToolResult, len(tr.state.pendingToolResults))
		copy(results, tr.state.pendingToolResults)
		upd.HasInput = true
		upd.Input = map[string]any{"role": "tool", "tool_results": results}
	}

	parent := tr.state.root.Context()
	exp := tr.ensureExporterLocked()
	obs := exp.StartSpan(generationPrefix, "generation", &parent, nil, upd)
	tr.state.openGen = &openGeneration{obs: obs, index: index}
	return nil, nil
}

func (tr *tracer) onMessageUpdate(_ sdk.Context, data map[string]any) (any, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.state == nil || tr.state.openGen == nil {
		return nil, nil
	}
	gen := tr.state.openGen
	if gen.finished || gen.sawFirstToken {
		return nil, nil
	}
	msg, _ := data["message"].(map[string]any)
	if len(ExtractText(msg["content"])) > 0 {
		gen.sawFirstToken = true
		now := time.Now().UTC()
		gen.obs.Update(ObservationUpdate{CompletionStartTime: &now})
	}
	return nil, nil
}

func (tr *tracer) onMessageEnd(_ sdk.Context, data map[string]any) (any, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.state == nil {
		return nil, nil
	}
	msg, _ := data["message"].(map[string]any)
	role, _ := msg["role"].(string)
	if role != "assistant" {
		return nil, nil
	}
	gen := tr.state.openGen
	if gen == nil || gen.finished {
		return nil, nil
	}

	text := ExtractText(msg["content"])
	tools := ExtractToolCalls(msg["content"])
	outText, outMeta := TruncateText(text)
	stopReason, _ := msg["stopReason"].(string)
	errorMessage, _ := msg["errorMessage"].(string)
	model, _ := msg["model"].(string)
	responseModel, _ := msg["responseModel"].(string)
	responseID, _ := msg["responseId"].(string)
	apiName, _ := msg["api"].(string)
	usage := parseUsage(msg["usage"])

	isError := stopReason == "error" || stopReason == "aborted"
	if stopReason == "error" {
		tr.state.sawError = true
	}

	output := map[string]any{"role": "assistant"}
	if outText != "" {
		output["content"] = outText
	}
	if len(tools) > 0 {
		output["tool_calls"] = tools
	}

	effectiveModel := responseModel
	if effectiveModel == "" {
		effectiveModel = model
	}

	meta := map[string]any{
		"assistant_text_meta": outMeta,
		"tool_count":          len(tools),
	}
	if stopReason != "" {
		meta["stop_reason"] = stopReason
	}
	if responseID != "" {
		meta["response_id"] = responseID
	}
	if apiName != "" {
		meta["api"] = apiName
	}
	if responseModel != "" && responseModel != model {
		meta["requested_model"] = model
	}
	if usage != nil && usage.CacheWrite1h > 0 {
		meta["cache_write_1h_tokens"] = usage.CacheWrite1h
	}

	upd := ObservationUpdate{
		HasOutput: true,
		Output:    output,
		Model:     effectiveModel,
		Metadata:  meta,
	}
	if usage != nil {
		upd.UsageDetails = BuildUsageDetails(*usage)
		upd.CostDetails = BuildCostDetails(*usage)
	}
	if isError {
		upd.Level = "ERROR"
		if errorMessage != "" {
			upd.StatusMessage = errorMessage
		} else {
			upd.StatusMessage = "stopReason: " + stopReason
		}
	}

	gen.obs.Update(upd)
	gen.obs.End()
	gen.finished = true
	tr.state.openGen = nil
	if text != "" {
		tr.state.lastAssistantText = text
	}
	tr.state.pendingToolResults = nil
	return nil, nil
}

func (tr *tracer) onToolExecutionStart(_ sdk.Context, data map[string]any) (any, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.state == nil {
		return nil, nil
	}
	toolName, _ := data["toolName"].(string)
	toolCallID, _ := data["toolCallId"].(string)

	redactedArgs := redactLangfuseKeys(data["args"])
	serializedArgs := safeStringify(redactedArgs)
	hasDataURI := dataURIDetect.MatchString(serializedArgs)

	var input any = redactedArgs
	var argsMeta *TruncationMeta
	if hasDataURI || len([]rune(serializedArgs)) > maxCharsLimit() {
		marked := dataURIMark.ReplaceAllStringFunc(serializedArgs, func(uri string) string {
			kb := (len(uri) * 3) / 4 / 1024
			return fmt.Sprintf("[data uri ~%dKB]", kb)
		})
		truncText, meta := TruncateText(marked)
		input = truncText
		argsMeta = &meta
	}

	meta := map[string]any{
		"tool_name": toolName,
		"tool_id":   toolCallID,
	}
	if argsMeta != nil {
		meta["args_meta"] = *argsMeta
	}

	parent := tr.state.root.Context()
	exp := tr.ensureExporterLocked()
	obs := exp.StartSpan(toolPrefix+" "+toolName, "tool", &parent, nil, ObservationUpdate{
		HasInput: true,
		Input:    input,
		Metadata: meta,
	})
	tr.state.openTools[toolCallID] = &openTool{obs: obs, name: toolName, startedAt: time.Now().UTC()}
	return nil, nil
}

func (tr *tracer) onToolExecutionEnd(ctx sdk.Context, data map[string]any) (any, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.state == nil {
		return nil, nil
	}
	toolCallID, _ := data["toolCallId"].(string)
	open, ok := tr.state.openTools[toolCallID]
	if !ok {
		return nil, nil
	}
	delete(tr.state.openTools, toolCallID)

	resultMap, _ := data["result"].(map[string]any)
	var content any
	var usage *PiUsage
	if resultMap != nil {
		content = resultMap["content"]
		usage = parseUsage(resultMap["usage"])
	}
	images := ExtractImages(content)
	rawOutput := RenderContentWithImageMarkers(content)
	if rawOutput == "" {
		rawOutput = safeStringify(content)
	}
	outText, outMeta := TruncateText(rawOutput)
	isError, _ := data["isError"].(bool)
	if isError {
		tr.state.sawError = true
	}
	tr.state.turnImages = append(tr.state.turnImages, images...)

	if usage != nil {
		usageMeta := map[string]any{
			"tool_call_id":           toolCallID,
			"tool_name":              open.name,
			"source":                 "tool_result_usage",
			"model_is_session_model": true,
		}
		if usage.CacheWrite1h > 0 {
			usageMeta["cache_write_1h_tokens"] = usage.CacheWrite1h
		}
		toolCtx := open.obs.Context()
		startedAt := open.startedAt
		exp := tr.ensureExporterLocked()
		usageObs := exp.StartSpan(toolUsageObservationName, "generation", &toolCtx, &startedAt, ObservationUpdate{
			UsageDetails: BuildUsageDetails(*usage),
			CostDetails:  BuildCostDetails(*usage),
			Model:        ctx.Model(),
			Metadata:     usageMeta,
		})
		usageObs.End()
		debugLog("tool result usage traced", open.name, usage.Input, usage.Output)
	}

	meta := map[string]any{
		"output_meta": outMeta,
		"is_error":    isError,
	}
	if len(images) > 0 {
		meta["image_count"] = len(images)
	}
	upd := ObservationUpdate{Metadata: meta}
	if outText != "" {
		upd.HasOutput = true
		upd.Output = outText
	}
	if isError {
		upd.Level = "ERROR"
		upd.StatusMessage = "Tool execution failed"
	}
	open.obs.Update(upd)
	open.obs.End()

	preview := outText
	if runes := []rune(preview); len(runes) > 4000 {
		preview = string(runes[:4000])
	}
	tr.state.pendingToolResults = append(tr.state.pendingToolResults, pendingToolResult{
		ToolCallID: toolCallID,
		Name:       open.name,
		Content:    preview,
	})
	return nil, nil
}

func (tr *tracer) onSessionBeforeCompact(_ sdk.Context, _ map[string]any) (any, error) {
	tr.mu.Lock()
	now := time.Now().UTC()
	tr.compactionStartedAt = &now
	tr.mu.Unlock()
	return nil, nil
}

func (tr *tracer) onSessionCompact(ctx sdk.Context, data map[string]any) (any, error) {
	tr.mu.Lock()
	startedAt := tr.compactionStartedAt
	tr.compactionStartedAt = nil
	tr.mu.Unlock()

	entry, _ := data["compactionEntry"].(map[string]any)
	var summary string
	var usage *PiUsage
	var fromHook bool
	var tokensBefore int
	var hasTokensBefore bool
	if entry != nil {
		summary, _ = entry["summary"].(string)
		usage = parseUsage(entry["usage"])
		fromHook, _ = entry["fromHook"].(bool)
		if _, exists := entry["tokensBefore"]; exists {
			tokensBefore = asInt(entry["tokensBefore"])
			hasTokensBefore = true
		}
	}
	summaryText, summaryMeta := TruncateText(summary)
	reason, _ := data["reason"].(string)
	willRetry, _ := data["willRetry"].(bool)
	fromExtension, _ := data["fromExtension"].(bool)

	meta := map[string]any{
		"compaction_reason": reason,
		"will_retry":        willRetry,
		"from_extension":    fromExtension,
		"summary_meta":      summaryMeta,
	}
	if usage != nil && usage.CacheWrite1h > 0 {
		meta["cache_write_1h_tokens"] = usage.CacheWrite1h
	}
	if fromHook {
		meta["from_hook"] = true
	}
	if hasTokensBefore {
		meta["tokens_before"] = tokensBefore
	}
	if provider := ctx.ModelProvider(); provider != "" {
		meta["provider"] = provider
	}

	upd := ObservationUpdate{
		Model:    ctx.Model(),
		Metadata: meta,
	}
	if summaryText != "" {
		upd.HasOutput = true
		upd.Output = map[string]any{"role": "assistant", "content": summaryText}
	}
	if usage != nil {
		upd.UsageDetails = BuildUsageDetails(*usage)
		upd.CostDetails = BuildCostDetails(*usage)
	}
	tr.emitSummarizationGeneration(compactionObservationName, ctx, upd, startedAt)
	debugLog("compaction traced")
	return nil, nil
}

func (tr *tracer) onSessionTree(ctx sdk.Context, data map[string]any) (any, error) {
	entry, _ := data["summaryEntry"].(map[string]any)
	if entry == nil {
		return nil, nil
	}
	summary, _ := entry["summary"].(string)
	usage := parseUsage(entry["usage"])
	fromHook, _ := entry["fromHook"].(bool)
	fromExtension, _ := data["fromExtension"].(bool)
	summaryText, summaryMeta := TruncateText(summary)

	meta := map[string]any{
		"summary_meta": summaryMeta,
	}
	if fromExtension {
		meta["from_extension"] = true
	}
	if fromHook {
		meta["from_hook"] = true
	}
	if usage != nil && usage.CacheWrite1h > 0 {
		meta["cache_write_1h_tokens"] = usage.CacheWrite1h
	}
	if provider := ctx.ModelProvider(); provider != "" {
		meta["provider"] = provider
	}

	upd := ObservationUpdate{
		Model:    ctx.Model(),
		Metadata: meta,
	}
	if summaryText != "" {
		upd.HasOutput = true
		upd.Output = map[string]any{"role": "assistant", "content": summaryText}
	}
	if usage != nil {
		upd.UsageDetails = BuildUsageDetails(*usage)
		upd.CostDetails = BuildCostDetails(*usage)
	}
	tr.emitSummarizationGeneration(branchSummaryObsName, ctx, upd, nil)
	debugLog("branch summary traced")
	return nil, nil
}

func (tr *tracer) onAgentSettled(ctx sdk.Context, _ map[string]any) (any, error) {
	tr.mu.Lock()
	if tr.state == nil {
		tr.mu.Unlock()
		return nil, nil
	}
	tr.finalizeRootLocked(false)
	tr.mu.Unlock()

	tr.flush(flushTimeout)
	if ctx.HasUI() {
		ctx.SetStatus("langfuse", "langfuse ✓ (trace sent)")
	}
	return nil, nil
}

func (tr *tracer) onSessionShutdown(_ sdk.Context, data map[string]any) (any, error) {
	tr.mu.Lock()
	if tr.state != nil {
		tr.finalizeRootLocked(true)
	}
	exitBudget := flushTimeout
	if tr.sessionHadImages {
		exitBudget = exitFlushWithMediaLimit
	}
	exp := tr.exporter
	tr.mu.Unlock()

	tr.flush(exitBudget)
	reason, _ := data["reason"].(string)
	if reason == "quit" && exp != nil && !exp.IsShutdown() {
		ctx, cancel := context.WithTimeout(context.Background(), exitBudget)
		_ = exp.Shutdown(ctx)
		cancel()
	}
	return nil, nil
}

// Extension returns the Langfuse observability PiG extension.
func Extension() *sdk.Extension {
	return NewExtension(LoadConfig())
}

// NewExtension constructs the extension with an explicit config (or nil when
// tracing is disabled/unconfigured).
func NewExtension(cfg *LangfuseConfig) *sdk.Extension {
	debugLog("factory start")
	e := sdk.New("langfuse-observability")
	if cfg == nil {
		e.OnEvent(sdk.EventSessionStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
			if ctx.HasUI() {
				ctx.SetStatus("langfuse", "langfuse: off (no keys)")
			}
			return nil, nil
		})
		return e
	}

	tr := newTracer(*cfg)
	e.OnEvent(sdk.EventSessionStart, tr.onSessionStart)
	e.OnEvent(sdk.EventBeforeAgentStart, tr.onBeforeAgentStart)
	e.OnEvent(sdk.EventBeforeProviderRequest, tr.onBeforeProviderRequest)
	e.OnEvent(sdk.EventMessageUpdate, tr.onMessageUpdate)
	e.OnEvent(sdk.EventMessageEnd, tr.onMessageEnd)
	e.OnEvent(sdk.EventToolExecutionStart, tr.onToolExecutionStart)
	e.OnEvent(sdk.EventToolExecutionEnd, tr.onToolExecutionEnd)
	e.OnEvent(sdk.EventSessionBeforeCompact, tr.onSessionBeforeCompact)
	e.OnEvent(sdk.EventSessionCompact, tr.onSessionCompact)
	e.OnEvent(sdk.EventSessionTree, tr.onSessionTree)
	e.OnEvent(sdk.EventAgentSettled, tr.onAgentSettled)
	e.OnEvent(sdk.EventSessionShutdown, tr.onSessionShutdown)
	return e
}
