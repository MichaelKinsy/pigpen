package mockllm

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

// Config configures a deterministic mock LLM Server.
type Config struct {
	Turns           []spec.TurnSpec
	ChildTurns      []spec.TurnSpec
	PredictionReply string
	// ParentMarker optionally identifies parent conversation turns by matching
	// against user messages. If empty, child routing falls back to detecting a
	// changed toolset or system prompt once a parent turn has been seen (when
	// ChildTurns is configured).
	ParentMarker string
	ModelID      string
}

// RecordedRequest captures metadata and raw JSON body for every incoming LLM request.
type RecordedRequest struct {
	Path          string    `json:"path"`
	Role          string    `json:"role"` // "parent", "child", or "prediction"
	RawBody       string    `json:"rawBody"`
	ToolNames     []string  `json:"toolNames"`
	SystemPrompt  string    `json:"systemPrompt"`
	MessagesCount int       `json:"messagesCount"`
	Timestamp     time.Time `json:"timestamp"`
}

// Server is a loopback HTTP server implementing both OpenAI Chat Completions
// and Anthropic Messages APIs (streaming SSE and non-streaming JSON).
type Server struct {
	mu      sync.Mutex
	cond    *sync.Cond
	cfg     Config
	ln      net.Listener
	srv     *http.Server
	baseURL string
	closed  bool

	parentIdx     int
	childIdx      int
	callCounter   int
	completed     int
	inFlight      int
	requests      []RecordedRequest
	parentTools   []string
	parentSysHash string
}

// NewServer starts a loopback mock LLM server on 127.0.0.1:0.
func NewServer(cfg Config) (*Server, error) {
	if strings.TrimSpace(cfg.ModelID) == "" {
		cfg.ModelID = "porter-1"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen mockllm: %w", err)
	}
	s := &Server{
		cfg:     cloneConfig(cfg),
		ln:      ln,
		baseURL: "http://" + ln.Addr().String(),
	}
	s.cond = sync.NewCond(&s.mu)
	s.srv = &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

func cloneConfig(cfg Config) Config {
	out := cfg
	out.Turns = slices.Clone(cfg.Turns)
	out.ChildTurns = slices.Clone(cfg.ChildTurns)
	return out
}

// URL returns the server root URL (e.g. "http://127.0.0.1:<port>").
func (s *Server) URL() string {
	if s == nil {
		return ""
	}
	return s.baseURL
}

// OpenAIBaseURL returns the OpenAI-compatible base URL ("http://127.0.0.1:<port>/v1").
func (s *Server) OpenAIBaseURL() string {
	if s == nil {
		return ""
	}
	return s.baseURL + "/v1"
}

// BaseURLForProtocol returns the appropriate baseUrl for models.json given protocol.
func (s *Server) BaseURLForProtocol(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "anthropic", "anthropic-messages":
		return s.URL()
	default:
		return s.OpenAIBaseURL()
	}
}

// Close shuts down the mock server.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	srv := s.srv
	s.cond.Broadcast()
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return srv.Close()
	}
	return nil
}

// CompletedTurns returns the number of completed parent + child conversation turns
// (ephemeral prediction turns are excluded).
func (s *Server) CompletedTurns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.completed
}

// InFlight returns the number of currently executing conversation turns.
func (s *Server) InFlight() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inFlight
}

// WaitForTurns blocks until CompletedTurns() >= target and InFlight() == 0,
// or until timeout expires.
func (s *Server) WaitForTurns(target int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	timer := time.AfterFunc(timeout, func() {
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	})
	defer timer.Stop()

	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.completed >= target && s.inFlight == 0 {
			return nil
		}
		if s.closed {
			return fmt.Errorf("mockllm server closed while waiting for %d turns (completed=%d, inFlight=%d)", target, s.completed, s.inFlight)
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("timed out after %s waiting for %d turns (completed=%d, inFlight=%d)", timeout, target, s.completed, s.inFlight)
		}
		s.cond.Wait()
	}
}

// Snapshot returns a copy of all recorded requests.
func (s *Server) Snapshot() []RecordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RecordedRequest, len(s.requests))
	for i, r := range s.requests {
		r.ToolNames = slices.Clone(r.ToolNames)
		out[i] = r
	}
	return out
}

// Reset clears recorded requests, turn cursors, and counters while preserving Config.
func (s *Server) Reset() {
	s.mu.Lock()
	s.parentIdx = 0
	s.childIdx = 0
	s.callCounter = 0
	s.completed = 0
	s.inFlight = 0
	s.requests = s.requests[:0]
	s.parentTools = nil
	s.parentSysHash = ""
	s.cond.Broadcast()
	s.mu.Unlock()
}

// SetConfig replaces the server's scripted config and resets turn state.
func (s *Server) SetConfig(cfg Config) {
	if strings.TrimSpace(cfg.ModelID) == "" {
		cfg.ModelID = "porter-1"
	}
	s.mu.Lock()
	s.cfg = cloneConfig(cfg)
	s.parentIdx = 0
	s.childIdx = 0
	s.callCounter = 0
	s.completed = 0
	s.inFlight = 0
	s.requests = s.requests[:0]
	s.parentTools = nil
	s.parentSysHash = ""
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimRight(r.URL.Path, "/")
	if r.Method == http.MethodGet && (path == "/v1/models" || path == "/models") {
		s.mu.Lock()
		modelID := s.cfg.ModelID
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": modelID, "object": "model", "created": 1, "owned_by": "porter"},
			},
		})
		return
	}

	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error": map[string]any{"message": fmt.Sprintf("unsupported method %s", r.Method)},
		})
		return
	}

	var bodyReader io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, gzErr := gzip.NewReader(r.Body)
		if gzErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("open gzip request body: %v", gzErr)},
			})
			return
		}
		defer gz.Close()
		bodyReader = gz
	}
	rawBytes, err := io.ReadAll(io.LimitReader(bodyReader, 32<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"message": fmt.Sprintf("read request body: %v", err)},
		})
		return
	}

	switch path {
	case "/v1/chat/completions", "/chat/completions":
		s.handleOpenAI(w, r, rawBytes)
	case "/v1/messages", "/messages":
		s.handleAnthropic(w, r, rawBytes)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"message": fmt.Sprintf("unsupported path %s", r.URL.Path)},
		})
	}
}

type parsedMeta struct {
	model         string
	stream        bool
	toolNames     []string
	systemPrompt  string
	userTexts     []string
	lastUserText  string
	messagesCount int
}

type routedTurn struct {
	role    string
	turn    spec.TurnSpec
	model   string
	turnSeq int
}

func (s *Server) routeAndBegin(path string, rawBody string, meta parsedMeta) (routedTurn, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()

	role := s.classifyRoleLocked(meta)
	s.requests = append(s.requests, RecordedRequest{
		Path:          path,
		Role:          role,
		RawBody:       rawBody,
		ToolNames:     slices.Clone(meta.toolNames),
		SystemPrompt:  meta.systemPrompt,
		MessagesCount: meta.messagesCount,
		Timestamp:     time.Now().UTC(),
	})

	model := meta.model
	if strings.TrimSpace(model) == "" {
		model = s.cfg.ModelID
	}

	if role == "prediction" {
		reply := s.cfg.PredictionReply
		if reply == "" {
			reply = "NO_PREDICTION"
		}
		return routedTurn{
			role:    role,
			turn:    spec.TurnSpec{Text: reply},
			model:   model,
			turnSeq: len(s.requests),
		}, func() {}
	}

	s.inFlight++
	var turn spec.TurnSpec
	var turnSeq int
	if role == "child" {
		turnSeq = s.childIdx
		if s.childIdx < len(s.cfg.ChildTurns) {
			turn = s.cfg.ChildTurns[s.childIdx]
		} else {
			turn = spec.TurnSpec{Text: "PORTER_CHILD_DONE"}
		}
		s.childIdx++
	} else {
		turnSeq = s.parentIdx
		if len(s.parentTools) == 0 && len(meta.toolNames) > 0 {
			s.parentTools = slices.Clone(meta.toolNames)
		}
		if s.parentSysHash == "" && meta.systemPrompt != "" {
			s.parentSysHash = meta.systemPrompt
		}
		if s.parentIdx < len(s.cfg.Turns) {
			turn = s.cfg.Turns[s.parentIdx]
		} else {
			turn = spec.TurnSpec{Text: "PORTER_DONE"}
		}
		s.parentIdx++
	}

	turn = s.assignCallIDsLocked(role, turn)

	done := func() {
		s.mu.Lock()
		s.inFlight--
		s.completed++
		s.cond.Broadcast()
		s.mu.Unlock()
	}
	return routedTurn{
		role:    role,
		turn:    turn,
		model:   model,
		turnSeq: turnSeq,
	}, done
}

func (s *Server) classifyRoleLocked(meta parsedMeta) string {
	// 1. Ephemeral composer-prediction side turns NEVER consume a parent or child turn.
	if strings.Contains(meta.lastUserText, "<composer-prediction>") {
		return "prediction"
	}
	for _, txt := range meta.userTexts {
		if strings.Contains(txt, "<composer-prediction>") {
			return "prediction"
		}
	}

	// 2. Explicit ParentMarker routing: any user message containing ParentMarker is parent;
	// otherwise child (only when the request looks like a tool-equipped agent turn or
	// ChildTurns are configured and this isn't a tool-less auxiliary side call).
	if s.cfg.ParentMarker != "" {
		for _, txt := range meta.userTexts {
			if strings.Contains(txt, s.cfg.ParentMarker) {
				return "parent"
			}
		}
		// Ignore tool-less auxiliary side calls (e.g. title generation) so they never
		// consume scripted ChildTurns.
		if len(meta.toolNames) == 0 && len(s.cfg.ChildTurns) > 0 && len(s.parentTools) > 0 {
			return "prediction"
		}
		return "child"
	}

	// 3. Heuristic child routing when ChildTurns are configured and at least one
	// parent turn has already established the parent's toolset or system prompt.
	if len(s.cfg.ChildTurns) > 0 && s.parentIdx > 0 {
		if len(meta.toolNames) == 0 && len(s.parentTools) > 0 {
			return "prediction"
		}
		if len(s.parentTools) > 0 && len(meta.toolNames) > 0 && !slices.Equal(s.parentTools, meta.toolNames) {
			return "child"
		}
		if s.parentSysHash != "" && meta.systemPrompt != "" && meta.systemPrompt != s.parentSysHash {
			return "child"
		}
	}

	return "parent"
}

func (s *Server) assignCallIDsLocked(role string, turn spec.TurnSpec) spec.TurnSpec {
	if len(turn.ToolCalls) == 0 {
		return turn
	}
	calls := make([]spec.ToolCallSpec, len(turn.ToolCalls))
	copy(calls, turn.ToolCalls)
	prefix := "porter_call_"
	if role == "child" {
		prefix = "porter_child_call_"
	}
	for i := range calls {
		if strings.TrimSpace(calls[i].ID) == "" {
			s.callCounter++
			calls[i].ID = fmt.Sprintf("%s%d", prefix, s.callCounter)
		}
	}
	turn.ToolCalls = calls
	return turn
}

func applyTurnDelay(ctx context.Context, delayMs int) {
	if delayMs <= 0 {
		return
	}
	t := time.NewTimer(time.Duration(delayMs) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func writeInjectedError(w http.ResponseWriter, statusCode int, errorBody string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	if strings.TrimSpace(errorBody) != "" {
		_, _ = w.Write([]byte(errorBody))
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"type":    "invalid_request_error",
			"message": fmt.Sprintf("mockllm injected HTTP %d error", statusCode),
		},
	})
	_, _ = w.Write(payload)
}

func writeJSON(w http.ResponseWriter, statusCode int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_, _ = w.Write(data)
}

func marshalArgsJSON(args map[string]any) string {
	if len(args) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func extractContentText(content any) string {
	switch v := content.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			switch block := item.(type) {
			case string:
				parts = append(parts, block)
			case map[string]any:
				if txt, ok := block["text"].(string); ok {
					parts = append(parts, txt)
				} else if raw, err := json.Marshal(block); err == nil {
					parts = append(parts, string(raw))
				}
			default:
				if raw, err := json.Marshal(block); err == nil {
					parts = append(parts, string(raw))
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		if raw, err := json.Marshal(v); err == nil {
			return string(raw)
		}
		return fmt.Sprint(v)
	}
}
