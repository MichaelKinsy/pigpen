// SPDX-License-Identifier: MIT

package langfuse_observability

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	otelTracesPath = "/api/public/otel/v1/traces"

	// Langfuse OTel semantic attribute keys (matching @langfuse/otel & @langfuse/tracing).
	AttrTraceName             = "langfuse.trace.name"
	AttrTraceSessionID        = "session.id"
	AttrTraceUserID           = "user.id"
	AttrTraceTags             = "langfuse.trace.tags"
	AttrTraceEnvironment      = "langfuse.environment"
	AttrTraceRelease          = "langfuse.release"
	AttrObservationType       = "langfuse.observation.type"
	AttrObservationInput      = "langfuse.observation.input"
	AttrObservationOutput     = "langfuse.observation.output"
	AttrObservationLevel      = "langfuse.observation.level"
	AttrObservationStatusMsg  = "langfuse.observation.status_message"
	AttrObservationModel      = "langfuse.observation.model.name"
	AttrObservationUsage      = "langfuse.observation.usage_details"
	AttrObservationCost       = "langfuse.observation.cost_details"
	AttrObservationCompletion = "langfuse.observation.completion_start_time"
	AttrObservationMetaPrefix = "langfuse.observation.metadata."
)

// SpanContext holds W3C trace/span identifiers for parent-child linking.
type SpanContext struct {
	TraceID    string
	SpanID     string
	TraceFlags byte
	IsRemote   bool
}

// IsSampled reports whether the SAMPLED bit (0x01) is set.
func (sc SpanContext) IsSampled() bool {
	return sc.TraceFlags&0x01 != 0
}

// ObservationUpdate carries incremental fields applied to an active span.
type ObservationUpdate struct {
	Input               any
	HasInput            bool
	Output              any
	HasOutput           bool
	Model               string
	Level               string
	StatusMessage       string
	UsageDetails        map[string]int
	CostDetails         map[string]float64
	CompletionStartTime *time.Time
	Metadata            map[string]any
}

// Span represents a single Langfuse observation recorded as an OTLP span.
type Span struct {
	mu         sync.Mutex
	exporter   *OTLPExporter
	name       string
	obsType    string
	traceID    string
	spanID     string
	parentID   string
	startTime  time.Time
	endTime    time.Time
	ended      bool
	attributes map[string]any
	statusCode int
	statusMsg  string
}

// Context returns the W3C SpanContext for this span.
func (s *Span) Context() SpanContext {
	return SpanContext{
		TraceID:    s.traceID,
		SpanID:     s.spanID,
		TraceFlags: 0x01,
	}
}

// Update merges fields into the span before it is ended.
func (s *Span) Update(u ObservationUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if u.HasInput {
		s.attributes[AttrObservationInput] = u.Input
	}
	if u.HasOutput {
		s.attributes[AttrObservationOutput] = u.Output
	}
	if u.Model != "" {
		s.attributes[AttrObservationModel] = u.Model
	}
	if u.Level != "" {
		s.attributes[AttrObservationLevel] = u.Level
		if u.Level == "ERROR" {
			s.statusCode = 2 // OTLP STATUS_CODE_ERROR
		}
	}
	if u.StatusMessage != "" {
		s.attributes[AttrObservationStatusMsg] = u.StatusMessage
		s.statusMsg = u.StatusMessage
	}
	if len(u.UsageDetails) > 0 {
		s.attributes[AttrObservationUsage] = u.UsageDetails
	}
	if len(u.CostDetails) > 0 {
		s.attributes[AttrObservationCost] = u.CostDetails
	}
	if u.CompletionStartTime != nil {
		s.attributes[AttrObservationCompletion] = u.CompletionStartTime.UTC().Format(time.RFC3339Nano)
	}
	for k, v := range u.Metadata {
		s.attributes[AttrObservationMetaPrefix+k] = v
	}
}

// End finalizes the span and queues it on the exporter. Calling End more than
// once is a safe no-op.
func (s *Span) End() {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	s.endTime = time.Now().UTC()
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.exporter.enqueue(snap)
}

func (s *Span) snapshotLocked() finishedSpan {
	attrs := make(map[string]any, len(s.attributes))
	for k, v := range s.attributes {
		attrs[k] = v
	}
	return finishedSpan{
		name:       s.name,
		traceID:    s.traceID,
		spanID:     s.spanID,
		parentID:   s.parentID,
		startTime:  s.startTime,
		endTime:    s.endTime,
		attributes: attrs,
		statusCode: s.statusCode,
		statusMsg:  s.statusMsg,
	}
}

type finishedSpan struct {
	name       string
	traceID    string
	spanID     string
	parentID   string
	startTime  time.Time
	endTime    time.Time
	attributes map[string]any
	statusCode int
	statusMsg  string
}

// OTLPExporter buffers finished Langfuse observations and exports them to
// Langfuse's `/api/public/otel/v1/traces` endpoint as OTLP/HTTP JSON using
// HTTP Basic Auth (`publicKey:secretKey`).
type OTLPExporter struct {
	config       LangfuseConfig
	resolveTrace func() map[string]any
	redact       func(any) any
	httpClient   *http.Client
	endpoint     string
	authHeader   string
	mu           sync.Mutex
	pending      []finishedSpan
	shutdown     bool
}

// NewOTLPExporter creates an isolated exporter bound to config. It never
// touches any global tracer provider.
func NewOTLPExporter(config LangfuseConfig, resolveTrace func() map[string]any) *OTLPExporter {
	creds := base64.StdEncoding.EncodeToString([]byte(config.publicKey() + ":" + config.secretKey()))
	return &OTLPExporter{
		config:       config,
		resolveTrace: resolveTrace,
		redact:       CreateSecretRedactor(config.PublicKey, config.SecretKey),
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		endpoint:     strings.TrimRight(config.BaseURL, "/") + otelTracesPath,
		authHeader:   "Basic " + creds,
	}
}

func (c LangfuseConfig) publicKey() string { return c.PublicKey }
func (c LangfuseConfig) secretKey() string { return c.SecretKey }

// StartSpan creates and stamps a new Langfuse observation span.
func (e *OTLPExporter) StartSpan(name, obsType string, parent *SpanContext, startTime *time.Time, initial ObservationUpdate) *Span {
	traceID := newRandomHex(16)
	parentID := ""
	if parent != nil && parent.TraceID != "" {
		traceID = parent.TraceID
		parentID = parent.SpanID
	}
	st := time.Now().UTC()
	if startTime != nil && !startTime.IsZero() {
		st = startTime.UTC()
	}
	attrs := map[string]any{
		AttrObservationType: obsType,
	}
	if e.config.Environment != "" {
		attrs[AttrTraceEnvironment] = e.config.Environment
	}
	if e.config.Release != "" {
		attrs[AttrTraceRelease] = e.config.Release
	}
	if e.resolveTrace != nil {
		for k, v := range e.resolveTrace() {
			attrs[k] = v
		}
	}
	s := &Span{
		exporter:   e,
		name:       name,
		obsType:    obsType,
		traceID:    traceID,
		spanID:     newRandomHex(8),
		parentID:   parentID,
		startTime:  st,
		attributes: attrs,
	}
	s.Update(initial)
	return s
}

// IsLangfuseSpan mirrors upstream's isLangfuseSpan filter: only spans carrying
// a string `langfuse.observation.type` attribute are exported.
func IsLangfuseSpan(attrs map[string]any) bool {
	if attrs == nil {
		return false
	}
	v, ok := attrs[AttrObservationType].(string)
	return ok && v != ""
}

func (e *OTLPExporter) enqueue(span finishedSpan) {
	if !IsLangfuseSpan(span.attributes) {
		return
	}
	e.mu.Lock()
	if e.shutdown {
		e.mu.Unlock()
		return
	}
	e.pending = append(e.pending, span)
	e.mu.Unlock()
}

// ForceFlush exports all queued spans to Langfuse within ctx's deadline.
// Export failures are returned to callers, who swallow them on the agent path
// so tracing never disrupts a session.
func (e *OTLPExporter) ForceFlush(ctx context.Context) error {
	e.mu.Lock()
	if len(e.pending) == 0 {
		e.mu.Unlock()
		return nil
	}
	batch := e.pending
	e.pending = nil
	e.mu.Unlock()

	payload, err := e.encodeOTLP(batch)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", e.authHeader)
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("langfuse OTLP export HTTP %d", resp.StatusCode)
	}
	return nil
}

// Shutdown flushes remaining spans and marks the exporter closed.
func (e *OTLPExporter) Shutdown(ctx context.Context) error {
	err := e.ForceFlush(ctx)
	e.mu.Lock()
	e.shutdown = true
	e.pending = nil
	e.mu.Unlock()
	return err
}

// IsShutdown reports whether Shutdown has been called.
func (e *OTLPExporter) IsShutdown() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.shutdown
}

// OTLP JSON wire types (opentelemetry-proto trace/v1/trace.proto JSON mapping).

type otlpExportTraceRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []otlpKeyValue `json:"attributes"`
}

type otlpScopeSpans struct {
	Scope otlpScope  `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpScope struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type otlpSpan struct {
	TraceID           string         `json:"traceId"`
	SpanID            string         `json:"spanId"`
	ParentSpanID      string         `json:"parentSpanId,omitempty"`
	Name              string         `json:"name"`
	Kind              int            `json:"kind"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	EndTimeUnixNano   string         `json:"endTimeUnixNano"`
	Attributes        []otlpKeyValue `json:"attributes"`
	Status            otlpStatus     `json:"status"`
}

type otlpStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpAnyValue struct {
	StringValue *string       `json:"stringValue,omitempty"`
	BoolValue   *bool         `json:"boolValue,omitempty"`
	IntValue    *string       `json:"intValue,omitempty"`
	DoubleValue *float64      `json:"doubleValue,omitempty"`
	ArrayValue  *otlpArrayVal `json:"arrayValue,omitempty"`
}

type otlpArrayVal struct {
	Values []otlpAnyValue `json:"values"`
}

func (e *OTLPExporter) encodeOTLP(batch []finishedSpan) ([]byte, error) {
	if len(batch) == 0 {
		return nil, errors.New("empty span batch")
	}
	resourceAttrs := []otlpKeyValue{
		kvString("service.name", extensionName),
		kvString("service.version", extensionVersion),
	}
	if e.config.Environment != "" {
		resourceAttrs = append(resourceAttrs, kvString("deployment.environment", e.config.Environment))
	}

	spans := make([]otlpSpan, 0, len(batch))
	for _, s := range batch {
		spans = append(spans, otlpSpan{
			TraceID:           s.traceID,
			SpanID:            s.spanID,
			ParentSpanID:      s.parentID,
			Name:              s.name,
			Kind:              1, // SPAN_KIND_INTERNAL
			StartTimeUnixNano: strconv.FormatInt(s.startTime.UnixNano(), 10),
			EndTimeUnixNano:   strconv.FormatInt(s.endTime.UnixNano(), 10),
			Attributes:        e.encodeAttributes(s.attributes),
			Status: otlpStatus{
				Code:    s.statusCode,
				Message: e.redactString(s.statusMsg),
			},
		})
	}

	req := otlpExportTraceRequest{
		ResourceSpans: []otlpResourceSpans{
			{
				Resource: otlpResource{Attributes: resourceAttrs},
				ScopeSpans: []otlpScopeSpans{
					{
						Scope: otlpScope{
							Name:    extensionName,
							Version: extensionVersion,
						},
						Spans: spans,
					},
				},
			},
		},
	}
	return json.Marshal(req)
}

func (e *OTLPExporter) redactString(s string) string {
	if s == "" {
		return ""
	}
	if out, ok := e.redact(s).(string); ok {
		return out
	}
	return s
}

func (e *OTLPExporter) encodeAttributes(attrs map[string]any) []otlpKeyValue {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]otlpKeyValue, 0, len(keys))
	for _, k := range keys {
		raw := attrs[k]
		if raw == nil {
			continue
		}
		redacted := e.redact(raw)
		switch v := redacted.(type) {
		case string:
			out = append(out, kvString(k, v))
		case bool:
			b := v
			out = append(out, otlpKeyValue{Key: k, Value: otlpAnyValue{BoolValue: &b}})
		case int:
			iv := strconv.FormatInt(int64(v), 10)
			out = append(out, otlpKeyValue{Key: k, Value: otlpAnyValue{IntValue: &iv}})
		case int64:
			iv := strconv.FormatInt(v, 10)
			out = append(out, otlpKeyValue{Key: k, Value: otlpAnyValue{IntValue: &iv}})
		case float64:
			fv := v
			out = append(out, otlpKeyValue{Key: k, Value: otlpAnyValue{DoubleValue: &fv}})
		case []string:
			vals := make([]otlpAnyValue, 0, len(v))
			for _, item := range v {
				s := item
				vals = append(vals, otlpAnyValue{StringValue: &s})
			}
			out = append(out, otlpKeyValue{Key: k, Value: otlpAnyValue{ArrayValue: &otlpArrayVal{Values: vals}}})
		default:
			// Langfuse expects structured input, output, usage_details, cost_details,
			// and nested metadata values encoded as JSON strings on OTLP span attributes.
			b, err := json.Marshal(v)
			if err != nil {
				out = append(out, kvString(k, fmt.Sprint(v)))
			} else {
				out = append(out, kvString(k, string(b)))
			}
		}
	}
	return out
}

func kvString(key, val string) otlpKeyValue {
	v := val
	return otlpKeyValue{Key: key, Value: otlpAnyValue{StringValue: &v}}
}

func newRandomHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		// Fallback to monotonic time + pid entropy if crypto/rand ever fails.
		now := time.Now().UnixNano()
		pid := os.Getpid()
		for i := range b {
			b[i] = byte((now >> (uint(i%8) * 8)) ^ int64(pid+i+1))
		}
	}
	// Guarantee non-zero IDs per W3C Trace Context spec.
	allZero := true
	for _, x := range b {
		if x != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		b[len(b)-1] = 1
	}
	return hex.EncodeToString(b)
}
