package pi_subagents

// contact_supervisor and reply: the child's mid-run question channel. A port addition — PiG has no intercom or
// contact_supervisor builtin, and the original's children reach their supervisor through Pi's own tooling — but it
// rides the parent link's existing socket: the child opens a SECOND connection to the same parentLinkPath (never a
// new filename), sends one question, and blocks for the reply; the parent parks the connection, wakes the session with
// a notification, and the model answers with the reply action. Both ends still derive the one path from
// PIG_PARENT_SESSION alone.
//
// The blocking has a bound: on expiry the child continues on its own judgment, so a blocked or absent parent (a
// foreground parent mid-turn, a headless one) can never stall a run.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// contactReplyTimeout is how long a question waits for the supervisor's answer.
var contactReplyTimeout = 5 * time.Minute

// contactQuestionBytes bounds the question on the wire and in the notification.
const contactQuestionBytes = 8 * 1024

// subagentQuestionType is the custom message type a child's question is delivered to the parent session as. It has no
// renderer: the question displays as written, because unlike a completion's compact line it exists to be read.
const subagentQuestionType = "subagent-question"

// errNoReply is askParent's timeout: the connection lived but no answer came within the bound.
var errNoReply = errors.New("no reply")

// setQuestionSender binds the session's question delivery (extension.go: the same triggerTurn wake the completion
// notices use) or clears it when the session ends.
func setQuestionSender(send func(content string, display bool) error) {
	questionSenderMu.Lock()
	defer questionSenderMu.Unlock()
	questionSend = send
}

var (
	questionSenderMu sync.Mutex
	questionSend     func(content string, display bool) error
)

// notifyQuestion wakes the parent session with a child's parked question: what was asked, and the exact call that
// answers it. A headless parent (no sender) parks the question anyway — a later reply still reaches the child.
func notifyQuestion(session, text string) {
	label := runLabelForSession(session)
	questionSenderMu.Lock()
	send := questionSend
	questionSenderMu.Unlock()
	if send == nil {
		return
	}
	content := fmt.Sprintf("**%s needs direction**\n\n%s\n\nReply with: subagent({ action: \"reply\", id: \"%s\", message: \"your direction\" })",
		label, text, label)
	_ = send(content, true)
}

// runLabelForSession is the run a child's session belongs to (its "run-8" — what the notification names so the reply
// can address it), or the session id itself when no run pins it.
func runLabelForSession(session string) string {
	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	for _, r := range fleet.runs {
		if r.sessionID == session {
			return r.id
		}
	}
	return session
}

// runBySession is the run a session pins, for a reply whose id is the session label rather than the run's. The
// caller does not need the run to be live: a parked question comes from a live child, and a settled one answers
// nothing anyway (answerQuestion reports it). Never call a method that takes fleet.mu under fleet.mu — state() does.
func runBySession(session string) *runRecord {
	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	for _, r := range fleet.runs {
		if r.sessionID == session {
			return r
		}
	}
	return nil
}

// question parks a child's question connection until replyQuestion answers it (or the child gives up and closes it —
// detected when the reply is written), then wakes the session.
func (l *parentLink) question(conn net.Conn, session, text string) {
	if session == "" || text == "" {
		conn.Close()
		return
	}
	l.mu.Lock()
	if old := l.questions[session]; old != nil {
		// the child timed out on an earlier question and asked again: release the old waiter
		out, _ := json.Marshal(map[string]any{"error": "a newer question replaced this one"})
		_, _ = old.Write(append(out, '\n'))
		_ = old.Close()
	}
	l.questions[session] = conn
	l.mu.Unlock()
	notifyQuestion(session, text)
}

// answerQuestion writes the reply down the parked connection and closes it. It is what the reply action runs.
func (l *parentLink) answerQuestion(session, text string) error {
	l.mu.Lock()
	conn := l.questions[session]
	if conn != nil {
		delete(l.questions, session)
	}
	l.mu.Unlock()
	if conn == nil {
		return errors.New("no question from that child is waiting for a reply")
	}
	defer conn.Close()
	out, err := json.Marshal(map[string]any{"reply": map[string]any{"text": text}})
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(linkAckTimeout))
	if _, err := conn.Write(append(out, '\n')); err != nil {
		return errors.New("the child stopped waiting for the reply")
	}
	return nil
}

// answerQuestion runs this session's link (link.go) against the child that asked.
func answerQuestion(session, text string) error {
	sessionLinkMu.Lock()
	l, linkErr := sessionLink, sessionLinkErr
	sessionLinkMu.Unlock()
	if l == nil {
		if linkErr != nil {
			return fmt.Errorf("this session has no parent link: %w", linkErr)
		}
		return errors.New("this session has no parent link")
	}
	return l.answerQuestion(session, text)
}

// askParent opens the child's question connection to the parent's link, sends the question, and waits for the reply.
// A second connection on the same socket: the op channel keeps its own.
func askParent(parentSession, ownSession, text string, wait time.Duration) (string, error) {
	path, err := parentLinkPath(parentSession)
	if err != nil {
		return "", err
	}
	var conn net.Conn
	for try := 0; try < 5 && conn == nil; try++ {
		c, err := net.DialTimeout("unix", path, 2*time.Second)
		if err == nil {
			conn = c
		} else {
			time.Sleep(250 * time.Millisecond) // the parent's link may still be starting
		}
	}
	if conn == nil {
		return "", fmt.Errorf("the parent link at %s is not answering questions", path)
	}
	defer conn.Close()
	q, err := json.Marshal(map[string]any{"question": map[string]any{"session": ownSession, "text": text}})
	if err != nil {
		return "", err
	}
	if _, err := conn.Write(append(q, '\n')); err != nil {
		return "", err
	}
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return "", errNoReply
		}
		return "", fmt.Errorf("the parent link went away: %w", err)
	}
	var r struct {
		Reply *struct {
			Text string `json:"text"`
		} `json:"reply"`
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &r) != nil {
		return "", errors.New("a malformed reply came back on the link")
	}
	if r.Error != "" {
		return "", errors.New(r.Error)
	}
	if r.Reply == nil {
		return "", errors.New("the parent sent no reply")
	}
	return r.Reply.Text, nil
}

// executeContactSupervisor is the child's tool: ask the supervising session for direction and wait for it. The
// timeout is a result, not an error — a default model that asked and got no answer must keep working, not retry.
func executeContactSupervisor(_ sdk.Context, params map[string]any) (any, error) {
	message, _ := params["message"].(string)
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, sdk.NewToolError("contact_supervisor requires message.")
	}
	if len(message) > contactQuestionBytes {
		message = message[:contactQuestionBytes] + "...[question truncated]"
	}
	parent := os.Getenv("PIG_PARENT_SESSION")
	if parent == "" {
		return nil, sdk.NewToolError("contact_supervisor needs a delegated child session: this session has no parent to contact.")
	}
	own := parentSessionIDFor()
	if own == "" {
		return nil, sdk.NewToolError("contact_supervisor needs this session's id to ask with; this session has none.")
	}
	answer, err := askParent(parent, own, message, contactReplyTimeout)
	if err != nil {
		if errors.Is(err, errNoReply) {
			return sdk.ToolResult{Content: fmt.Sprintf(
				"The supervisor did not answer within %s. Continue with your best judgment, and say in your report that you asked for direction.",
				contactReplyTimeout)}, nil
		}
		return nil, sdk.NewToolError(err.Error())
	}
	return sdk.ToolResult{Content: answer}, nil
}

func init() {
	// reply delivers a supervisor's answer to a parked question (the notification's exact call). Its inputs are read
	// in the control actions' order: the target, then the message.
	registerAction("reply", []string{"id", "runId", "message"}, func(_ sdk.Context, params map[string]any) (any, error) {
		run, msg := controlTarget(params, "reply")
		if msg != "" {
			// the notification names the run, but falls back to the child's session when no run pins it
			if sid, _ := params["id"].(string); sid != "" {
				run = runBySession(sid)
			}
			if run == nil {
				return nil, sdk.NewToolError(msg)
			}
		}
		message, _ := params["message"].(string)
		if jsTrim(message) == "" {
			return nil, sdk.NewToolError("action='reply' requires message.")
		}
		_, _, session := run.getLaunch()
		if session == "" {
			return nil, sdk.NewToolError(fmt.Sprintf("Run '%s' has no child session to answer.", run.id))
		}
		if err := answerQuestion(session, message); err != nil {
			return nil, sdk.NewToolError(fmt.Sprintf("Run '%s': %s.", run.id, err.Error()))
		}
		return controlOK(fmt.Sprintf("Reply delivered to run %s.", run.id)), nil
	})
}
