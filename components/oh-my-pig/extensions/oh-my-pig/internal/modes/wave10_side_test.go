package modes

import (
	"errors"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestSideSlashCommandDetachedForkPreservesContinuityWithoutPollutingParent(t *testing.T) {
	origSpawn := SpawnDetachedTask
	origPane := OpenSidePane
	t.Cleanup(func() {
		SpawnDetachedTask = origSpawn
		OpenSidePane = origPane
	})
	OpenSidePane = nil

	var gotReq DetachedTaskRequest
	spawnCalls := 0
	SpawnDetachedTask = func(_ sdk.Context, req DetachedTaskRequest) (DetachedTaskResult, error) {
		spawnCalls++
		gotReq = req
		return DetachedTaskResult{
			JobID:   "job-side-1",
			AgentID: req.Name,
		}, nil
	}

	_, h := newTestExtension(t, hostOptions{
		SessionID: "s-side-1",
		Branch: []map[string]any{
			{
				"id":      "c1",
				"type":    "compaction",
				"summary": "Earlier we migrated storage to SQLite WAL mode.",
			},
			{
				"id":   "u1",
				"type": "message",
				"message": map[string]any{
					"role":    "user",
					"content": "Let's refactor the connection pool next.",
				},
			},
			{
				"id":   "a1",
				"type": "message",
				"message": map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "text", "text": "Inspecting pool.go lock order."},
						map[string]any{"type": "toolCall", "id": "tc1", "name": "read", "arguments": map[string]any{"path": "pool.go"}},
					},
				},
			},
			{
				"id":   "tr1",
				"type": "message",
				"message": map[string]any{
					"role":     "toolResult",
					"toolName": "read",
					"content":  []any{map[string]any{"type": "text", "text": "type Pool struct { mu sync.Mutex }"}},
				},
			},
		},
	})

	// Empty args -> usage without spawning.
	h.callCommand("side", "   ")
	if got := h.lastNotify(); got != "Usage: /side <question>" {
		t.Fatalf("empty /side notify = %q, want Usage: /side <question>", got)
	}
	if spawnCalls != 0 {
		t.Fatalf("empty /side should not spawn, got %d", spawnCalls)
	}

	// Non-empty question -> spawns detached side agent with full continuity context.
	h.callCommand("side", "why could pool mutex deadlock under WAL checkpoint?")
	if spawnCalls != 1 {
		t.Fatalf("expected 1 spawn, got %d", spawnCalls)
	}
	if gotReq.AgentDisplayName != "side" {
		t.Fatalf("AgentDisplayName = %q, want side", gotReq.AgentDisplayName)
	}
	if !gotReq.ShareParentLocal {
		t.Fatalf("expected ShareParentLocal=true")
	}
	if !gotReq.SkipDelivery {
		t.Fatalf("expected SkipDelivery=true so /side never injects async-result into parent conversation")
	}
	if gotReq.AgentType != "task" {
		t.Fatalf("AgentType = %q, want task", gotReq.AgentType)
	}
	if gotReq.Name != "WhyCouldPoolMutexDeadlockUnderWA" {
		t.Fatalf("side PascalCase name = %q, want WhyCouldPoolMutexDeadlockUnderWA (len <= 32)", gotReq.Name)
	}
	if len(gotReq.Name) > sideNameMaxChars {
		t.Fatalf("side name exceeded %d chars: %d", sideNameMaxChars, len(gotReq.Name))
	}

	// Must preserve full parent conversational continuity (compaction, user, assistant, tool call, tool result).
	for _, want := range []string{
		"Earlier we migrated storage to SQLite WAL mode.",
		"Let's refactor the connection pool next.",
		"Inspecting pool.go lock order.",
		"[tool_call read(",
		"### TOOL_RESULT (read)",
		"type Pool struct { mu sync.Mutex }",
		`<system-notice cause="side-fork">`,
		"PRESERVE full conversational continuity",
	} {
		if !strings.Contains(gotReq.Context, want) {
			t.Errorf("side context missing %q:\n%s", want, gotReq.Context)
		}
	}

	// Unlike /tan, /side MUST NOT inject tan's strict work-isolation notice.
	if strings.Contains(gotReq.Context, "NEVER continue, follow up on, or intervene") {
		t.Fatalf("side context must not contain /tan work-isolation exclusion notice")
	}

	// Notification must surface exact agent:// and history:// (plus proc://) handles.
	notify := h.lastNotify()
	for _, want := range []string{
		"agent://" + gotReq.Name,
		"history://" + gotReq.Name,
		"proc://job-side-1",
	} {
		if !strings.Contains(notify, want) {
			t.Errorf("side notify missing %q: %q", want, notify)
		}
	}

	// Must NOT pollute the parent session context with sendMessage or sendUserMessage.
	if calls := h.callsTo("sendMessage"); len(calls) != 0 {
		t.Fatalf("expected 0 sendMessage calls into parent context, got %d", len(calls))
	}
	if calls := h.callsTo("sendUserMessage"); len(calls) != 0 {
		t.Fatalf("expected 0 sendUserMessage calls into parent context, got %d", len(calls))
	}
}

func TestSideSlashCommandUnavailableAndErrorPaths(t *testing.T) {
	origSpawn := SpawnDetachedTask
	origPane := OpenSidePane
	t.Cleanup(func() {
		SpawnDetachedTask = origSpawn
		OpenSidePane = origPane
	})
	OpenSidePane = nil

	_, h := newTestExtension(t, hostOptions{SessionID: "s-side-err"})

	// SpawnDetachedTask nil -> clear error notification.
	SpawnDetachedTask = nil
	h.callCommand("side", "explain the scheduler")
	if got := h.lastNotify(); !strings.Contains(got, "unavailable for /side") {
		t.Fatalf("expected unavailable error notify, got %q", got)
	}

	// SpawnDetachedTask error -> reports error cleanly.
	SpawnDetachedTask = func(_ sdk.Context, _ DetachedTaskRequest) (DetachedTaskResult, error) {
		return DetachedTaskResult{}, errors.New("quota exceeded")
	}
	h.callCommand("side", "explain the scheduler")
	if got := h.lastNotify(); !strings.Contains(got, "Failed to start /side: quota exceeded") {
		t.Fatalf("expected failure notify, got %q", got)
	}
}

func TestSideSlashCommandTernFallbackAndPaneHook(t *testing.T) {
	origSpawn := SpawnDetachedTask
	origPane := OpenSidePane
	t.Cleanup(func() {
		SpawnDetachedTask = origSpawn
		OpenSidePane = origPane
	})

	t.Setenv("TERM_PROGRAM", "tern")

	// 1. Inside Tern with OpenSidePane unavailable (nil) -> falls back to SpawnDetachedTask cleanly.
	OpenSidePane = nil
	spawned := 0
	SpawnDetachedTask = func(_ sdk.Context, req DetachedTaskRequest) (DetachedTaskResult, error) {
		spawned++
		return DetachedTaskResult{JobID: "job-tern-fallback", AgentID: "SideTern1"}, nil
	}
	_, h := newTestExtension(t, hostOptions{SessionID: "s-side-tern"})
	h.callCommand("side", "check goroutine leak")
	if spawned != 1 {
		t.Fatalf("expected fallback spawn inside Tern when OpenSidePane==nil, got %d", spawned)
	}
	if got := h.lastNotify(); !strings.Contains(got, "agent://SideTern1") || !strings.Contains(got, "history://SideTern1") {
		t.Fatalf("expected agent:// and history:// handles on Tern fallback, got %q", got)
	}

	// 2. Inside Tern with OpenSidePane wired -> uses native pane hook without detached spawn.
	paneCalled := 0
	OpenSidePane = func(_ sdk.Context, req SidePaneRequest) (SidePaneResult, error) {
		paneCalled++
		return SidePaneResult{PaneID: "pane-42", AgentID: "SidePane42"}, nil
	}
	h.callCommand("side", "inspect AST visitor")
	if paneCalled != 1 || spawned != 1 {
		t.Fatalf("expected OpenSidePane=1 and spawned unchanged=1, got pane=%d spawned=%d", paneCalled, spawned)
	}
	if got := h.lastNotify(); !strings.Contains(got, "Tern pane pane-42") || !strings.Contains(got, "agent://SidePane42") || !strings.Contains(got, "history://SidePane42") {
		t.Fatalf("unexpected Tern pane notify: %q", got)
	}

	// 3. Punctuation-only question uses Side<N> fallback name.
	name := sideNameFromQuestion("??? !!!")
	if !strings.HasPrefix(name, "Side") {
		t.Fatalf("expected Side<N> fallback name, got %q", name)
	}
}
