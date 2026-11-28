package pi_subagents

// contact_supervisor and reply end to end over the real socket: the child's question rides a second connection to the
// parent link's own path (contact.go), the parent parks it and wakes the session, and the reply action answers it.

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// contactOutcome is one tool call's return, handed back from the goroutine that blocks in it.
type contactOutcome struct {
	result any
	err    error
}

// dialQuestion opens a child's question connection and sends one question over it.
func dialQuestion(t *testing.T, parentSession, ownSession, text string) net.Conn {
	t.Helper()
	path, err := parentLinkPath(parentSession)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := json.Marshal(map[string]any{"question": map[string]any{"session": ownSession, "text": text}})
	if _, err := conn.Write(append(q, '\n')); err != nil {
		t.Fatal(err)
	}
	return conn
}

// answerQuestionWith runs executeContactSupervisor in the background; the test answers it through the listener.
func askInBackground(t *testing.T, params map[string]any) <-chan contactOutcome {
	t.Helper()
	done := make(chan contactOutcome, 1)
	go func() {
		r, err := executeContactSupervisor(sdkContext(), params)
		done <- contactOutcome{r, err}
	}()
	return done
}

// listenRaw is the parent side for a tool test: a socket at the agreed path WITHOUT listenParentLink's accept loop,
// so the test owns every connection it accepts (the link's own loop would consume the question first).
func listenRaw(t *testing.T, session string) (net.Listener, string) {
	t.Helper()
	path, err := parentLinkPath(session)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		os.Remove(path)
	})
	return ln, path
}

// waitParked blocks until the link's accept loop has parked the session's question: dialQuestion returns as soon as
// the bytes are written, but the reply must not race the parking.
func waitParked(t *testing.T, session string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		sessionLinkMu.Lock()
		l := sessionLink
		sessionLinkMu.Unlock()
		if l != nil {
			l.mu.Lock()
			_, parked := l.questions[session]
			l.mu.Unlock()
			if parked {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the question from %s never parked", session)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestContactSupervisorRidesTheParentSocket(t *testing.T) {
	ln, path := listenRaw(t, "parent-q")
	t.Setenv("PIG_PARENT_SESSION", "parent-q")
	prev := parentSessionIDFor()
	setParentSessionID("child-9")
	t.Cleanup(func() { setParentSessionID(prev) })

	done := askInBackground(t, map[string]any{"message": "which path?"})

	// the parent: accept on the agreed socket, read the question, answer it
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var open struct {
		Question *struct {
			Session string `json:"session"`
			Text    string `json:"text"`
		} `json:"question"`
	}
	if err := json.Unmarshal(line, &open); err != nil || open.Question == nil {
		t.Fatalf("the opening line is a question: %s", line)
	}
	if open.Question.Session != "child-9" || open.Question.Text != "which path?" {
		t.Errorf("the question: %+v", open.Question)
	}
	if _, err := conn.Write([]byte(`{"reply":{"text":"go left"}}` + "\n")); err != nil {
		t.Fatal(err)
	}

	got := <-done
	if got.err != nil {
		t.Fatalf("the tool: %v", got.err)
	}
	tr, ok := got.result.(sdk.ToolResult)
	if !ok {
		t.Fatalf("the result: %T", got.result)
	}
	if tr.Content != "go left" {
		t.Errorf("the answer: %q", tr.Content)
	}
	// the question was served at the agreed socket — the one filename both ends derive — and the child only ever
	// dialed it (contact.go binds nothing)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the agreed socket: %v", err)
	}
}

func TestContactSupervisorTimesOutAndKeepsWorking(t *testing.T) {
	prev := contactReplyTimeout
	contactReplyTimeout = 150 * time.Millisecond
	t.Cleanup(func() { contactReplyTimeout = prev })

	ln, _ := listenRaw(t, "parent-t")
	t.Setenv("PIG_PARENT_SESSION", "parent-t")
	sessionPrev := parentSessionIDFor()
	setParentSessionID("child-t")
	t.Cleanup(func() { setParentSessionID(sessionPrev) })

	done := askInBackground(t, map[string]any{"message": "well?"})
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := bufio.NewReader(conn).ReadBytes('\n'); err != nil { // the question arrives; no answer comes
		t.Fatal(err)
	}

	got := <-done
	if got.err != nil {
		t.Fatalf("a timeout is a result, not an error: %v", got.err)
	}
	tr, ok := got.result.(sdk.ToolResult)
	if !ok {
		t.Fatalf("the result: %T", got.result)
	}
	if !strings.Contains(tr.Content, "did not answer") || !strings.Contains(tr.Content, "best judgment") {
		t.Errorf("the timeout text: %q", tr.Content)
	}
	if tr.IsError {
		t.Errorf("the timeout must not be a tool error")
	}
}

func TestContactSupervisorNeedsAParentAndAMessage(t *testing.T) {
	t.Setenv("PIG_PARENT_SESSION", "")
	_, err := executeContactSupervisor(sdkContext(), map[string]any{"message": "hello"})
	if err == nil || !strings.Contains(err.Error(), "no parent to contact") {
		t.Errorf("without a parent: %v", err)
	}
	t.Setenv("PIG_PARENT_SESSION", "parent-x")
	_, err = executeContactSupervisor(sdkContext(), map[string]any{"message": "  "})
	if err == nil || err.Error() != "contact_supervisor requires message." {
		t.Errorf("without a message: %v", err)
	}
}

func TestReplyDeliversTheAnswerToAParkedQuestion(t *testing.T) {
	fleet.reset()
	t.Cleanup(fleet.reset)
	startSessionLink("parent-r")
	t.Cleanup(closeSessionLink)

	conn := dialQuestion(t, "parent-r", "child-r", "which way?")
	defer conn.Close()
	waitParked(t, "child-r")

	run := fleet.beginRun("single", "worker", "t", "/w")
	run.setLaunch(childRequest{}, "dir", "child-r")

	// the notification's exact call answers it
	res, err := actions["reply"].run(sdkContext(), map[string]any{"id": run.id, "message": "go left"})
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if !strings.Contains(res.(explicitOK).Content, "Reply delivered to run "+run.id) {
		t.Errorf("the receipt: %+v", res)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Reply *struct {
			Text string `json:"text"`
		} `json:"reply"`
	}
	if err := json.Unmarshal(line, &got); err != nil || got.Reply == nil || got.Reply.Text != "go left" {
		t.Errorf("the wire reply: %s", line)
	}

	// a second reply has nothing waiting
	_, err = actions["reply"].run(sdkContext(), map[string]any{"id": run.id, "message": "again"})
	if err == nil || !strings.Contains(err.Error(), "no question from that child is waiting for a reply") {
		t.Errorf("without a parked question: %v", err)
	}
}

func TestReplyAcceptsTheChildSessionLabel(t *testing.T) {
	fleet.reset()
	t.Cleanup(fleet.reset)
	startSessionLink("parent-s")
	t.Cleanup(closeSessionLink)

	conn := dialQuestion(t, "parent-s", "child-s", "confirm?")
	defer conn.Close()
	waitParked(t, "child-s")
	run := fleet.beginRun("single", "worker", "t", "/w")
	run.setLaunch(childRequest{}, "dir", "child-s")

	// the notification falls back to the session id when no run id names it: reply accepts either
	if _, err := actions["reply"].run(sdkContext(), map[string]any{"id": "child-s", "message": "yes"}); err != nil {
		t.Fatalf("reply by session: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(line), `"text":"yes"`) {
		t.Errorf("the wire reply: %s", line)
	}
	_ = run
}

func TestQuestionNotificationCarriesTheQuestionAndTheCall(t *testing.T) {
	fleet.reset()
	t.Cleanup(fleet.reset)
	startSessionLink("parent-n")
	t.Cleanup(closeSessionLink)

	var mu sync.Mutex
	var sent []string
	setQuestionSender(func(content string, display bool) error {
		mu.Lock()
		sent = append(sent, content)
		mu.Unlock()
		return nil
	})
	t.Cleanup(func() { setQuestionSender(nil) })

	run := fleet.beginRun("single", "worker", "t", "/w")
	run.setLaunch(childRequest{}, "dir", "child-n")

	conn := dialQuestion(t, "parent-n", "child-n", "may I touch kicad/?")
	defer conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the question never woke the session")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	content := sent[0]
	mu.Unlock()
	if !strings.Contains(content, "may I touch kicad/?") {
		t.Errorf("the question: %q", content)
	}
	if !strings.Contains(content, "needs direction") || !strings.Contains(content, `action: "reply"`) {
		t.Errorf("the wake and the call: %q", content)
	}
	if !strings.Contains(content, run.id) {
		t.Errorf("the notification names the run: %q", content)
	}
}
