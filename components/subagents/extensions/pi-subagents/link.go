package pi_subagents

// The parent link: the agreed OS socket between a session and the children it delegates. It is a generic channel for
// parent↔child communication — its first operation is steer delivery (the message joins the child's running turn at the
// host's next safe point; the turn is never interrupted) — and other coordination rides the same socket. Both ends are
// this extension: the parent session listens at the agreed path, a delegated child dials it (PIG_PARENT_SESSION is all
// the child carries; the location is agreed on, never passed) and names itself with its own session id, so the parent
// routes each operation to the right child.
//
// Wire: one JSON object per line. The child opens with {"hello":{"session":"<its session id>"}}; every request is
// {"id":N,"op":"<name>","..."} and its reply is {"id":N,"ok":true} or {"id":N,"ok":false,"error":"..."}. A child
// with a question (contact.go) opens a SECOND connection to the same socket — never a new filename — with
// {"question":{"session":"<its session id>","text":"..."}} and reads {"reply":{"text":"..."}} off it.

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// linkAckTimeout is how long a request waits for the child's reply (the original waits 3s for its runner's ack).
const linkAckTimeout = 3 * time.Second

// parentLinkPath is the agreed location of a session's link: an AF_UNIX socket under the temp directory (Go's "unix"
// network is OS-native on Unix and on Windows 10+), named by a salted hash of the session id so the path fits the
// platform's sun_path limit however long the id is. A name built from the id does not: $TMPDIR (49 bytes) plus a uuidv7 is 106
// bytes on macOS, which allows 103 — the bind fails, no link comes up, and every steer silently queues. Length is
// bounded by construction instead; both ends derive the same path from PIG_PARENT_SESSION alone.
func parentLinkPath(sessionID string) (string, error) {
	if sessionID == "" {
		return "", errors.New("a parent link socket needs a session id")
	}
	dir := parentLinkDir()
	digest := sha256.Sum256([]byte(linkSocketSalt + sessionID))
	hash := hex.EncodeToString(digest[:])
	name := "p" + hash[:16] + ".sock" // the readable form (22 bytes) while there is room for it
	if room := linkPathLimit() - len(dir) - 1; len(name) > room {
		if room < 1+minLinkHashHex {
			return "", fmt.Errorf("the temp directory %q leaves %d of the %d socket path bytes: too deep for a parent link", dir, room, linkPathLimit())
		}
		name = "p" + hash[:room-1]
	}
	return filepath.Join(dir, name), nil
}

// linkSocketSalt domain-separates this plugin's socket names: the name is a hash truncated to fit the path budget, so
// without a constant salt another tool that derives a socket path from the same session id could land on our path (or
// we on theirs) whenever either side has to shorten its hash.
const linkSocketSalt = "pi-subagents:parent-link:v1\x00"

// minLinkHashHex is the shortest hashed name a shrink may fall back to: 8 hex characters (32 bits) of the session id,
// far more than concurrent sessions on one machine can collide on.
const minLinkHashHex = 8

// linkPathLimit is the platform's usable AF_UNIX socket pathname (sun_path without its terminating NUL): 104 bytes on
// macOS (103 usable), 108 on Linux and Windows — on Windows bind fails with "invalid argument" at 108, measured.
func linkPathLimit() int {
	if runtime.GOOS == "darwin" {
		return 103
	}
	return 107
}

// linkConn is one connected child: its socket and the reply reader, one request at a time.
type linkConn struct {
	mu   sync.Mutex
	conn net.Conn
	rd   *bufio.Reader
	next int
}

// parentLink is a session's end of the link.
type parentLink struct {
	mu        sync.Mutex
	ln        net.Listener
	path      string
	conns     map[string]*linkConn // by the child's own session id
	questions map[string]net.Conn  // a child's parked question connection, by its session id (contact.go)
}

// listenParentLink starts the session's link at the agreed path.
func listenParentLink(sessionID string) (*parentLink, error) {
	path, err := parentLinkPath(sessionID)
	if err != nil {
		return nil, err
	}
	if err := ensureParentLinkDir(filepath.Dir(path), true); err != nil {
		return nil, err
	}
	os.Remove(path) // a stale socket of a crashed session with the same id
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("the parent link cannot listen at %s: %w", path, err)
	}
	_ = os.Chmod(path, 0o600) // the link is this user's
	l := &parentLink{ln: ln, path: path, conns: map[string]*linkConn{}, questions: map[string]net.Conn{}}
	go l.accept(ln)
	return l, nil
}

func (l *parentLink) close() {
	l.mu.Lock()
	ln := l.ln
	conns := l.conns
	questions := l.questions
	l.ln, l.conns, l.questions = nil, map[string]*linkConn{}, map[string]net.Conn{}
	l.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	os.Remove(l.path)
	for _, c := range conns {
		_ = c.conn.Close()
	}
	for _, c := range questions {
		_ = c.Close()
	}
}

// accept serves incoming connections on ln. The listener is passed in rather than read from the struct: close nils
// l.ln under the mutex, and the loop must not race it into a nil dereference.
func (l *parentLink) accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go l.first(conn)
	}
}

// first reads the child's opening line and serves what it names: a hello registers the connection for requests, a
// question starts the child's mid-run ask (contact.go). Anything else is not this protocol.
func (l *parentLink) first(conn net.Conn) {
	rd := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := rd.ReadBytes('\n')
	if err != nil {
		conn.Close()
		return
	}
	var open struct {
		Hello *struct {
			Session string `json:"session"`
		} `json:"hello"`
		Question *struct {
			Session string `json:"session"`
			Text    string `json:"text"`
		} `json:"question"`
	}
	if json.Unmarshal(line, &open) != nil {
		conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	switch {
	case open.Question != nil:
		l.question(conn, open.Question.Session, open.Question.Text)
	case open.Hello != nil && open.Hello.Session != "":
		l.hello(conn, rd, open.Hello.Session)
	default:
		conn.Close()
	}
}

// hello registers the connection for requests, replacing an earlier one for the same child (a later turn reconnects).
func (l *parentLink) hello(conn net.Conn, rd *bufio.Reader, session string) {
	l.mu.Lock()
	if old := l.conns[session]; old != nil {
		_ = old.conn.Close() // a later turn of the same child replaces its link
	}
	l.conns[session] = &linkConn{conn: conn, rd: rd}
	l.mu.Unlock()
}

// op sends one operation to the named child and waits for its reply.
func (l *parentLink) op(session string, request map[string]any) error {
	l.mu.Lock()
	c := l.conns[session]
	l.mu.Unlock()
	if c == nil {
		return errors.New("no link to that child")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	request["id"] = c.next
	line, err := json.Marshal(request)
	if err != nil {
		return err
	}
	_ = c.conn.SetDeadline(time.Now().Add(linkAckTimeout))
	if _, err := c.conn.Write(append(line, '\n')); err != nil {
		return err
	}
	reply, err := c.rd.ReadBytes('\n')
	if err != nil {
		return err
	}
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(reply, &r) != nil {
		return errors.New("a malformed reply came back on the link")
	}
	if !r.OK {
		if r.Error != "" {
			return errors.New(r.Error)
		}
		return errors.New("the child refused the operation")
	}
	return nil
}

// serveParentLink dials the parent session's link and serves its operations until either end goes away. apply performs
// one operation; a child with no reachable parent link simply has none (steering falls back to queued turns).
func serveParentLink(parentSession, ownSession string, apply func(op string, request map[string]any) error) {
	path, err := parentLinkPath(parentSession)
	if err != nil {
		return // a child with no reachable parent link simply has none (steering falls back to queued turns)
	}
	if err := ensureParentLinkDir(filepath.Dir(path), false); err != nil {
		return // refuse to dial a socket outside a verified per-user 0700 directory
	}
	var conn net.Conn
	for try := 0; try < 5 && conn == nil; try++ {
		c, err := net.Dial("unix", path)
		if err == nil {
			conn = c
		} else {
			time.Sleep(250 * time.Millisecond) // the parent's link may still be starting
		}
	}
	if conn == nil {
		return
	}
	defer conn.Close()
	hello, _ := json.Marshal(map[string]any{"hello": map[string]any{"session": ownSession}})
	if _, err := conn.Write(append(hello, '\n')); err != nil {
		return
	}
	rd := bufio.NewReader(conn)
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			return
		}
		var req map[string]any
		if json.Unmarshal(line, &req) != nil {
			return
		}
		id, _ := req["id"].(float64)
		op, _ := req["op"].(string)
		reply := map[string]any{"id": id}
		if err := apply(op, req); err != nil {
			reply["ok"] = false
			reply["error"] = err.Error()
		} else {
			reply["ok"] = true
		}
		out, _ := json.Marshal(reply)
		if _, err := conn.Write(append(out, '\n')); err != nil {
			return
		}
	}
}

// sessionLink is this session's link with its children, started at session start and used by the steer action.
var (
	sessionLinkMu  sync.Mutex
	sessionLink    *parentLink
	sessionLinkErr error // why the link is down ("" while it is up): kept here, never dropped, so the first steer that
	// needs it says why the message queued instead of pretending the child was merely busy
)

// startSessionLink opens this session's link; without one, steering falls back to queued turns, and the reason the
// link failed is recorded for the steer receipt and sendToChild to carry.
func startSessionLink(sessionID string) {
	l, err := listenParentLink(sessionID)
	sessionLinkMu.Lock()
	old := sessionLink
	sessionLink, sessionLinkErr = l, err
	sessionLinkMu.Unlock()
	if old != nil {
		old.close()
	}
}

func closeSessionLink() {
	sessionLinkMu.Lock()
	l := sessionLink
	sessionLink, sessionLinkErr = nil, nil
	sessionLinkMu.Unlock()
	if l != nil {
		l.close()
	}
}

// sendToChild runs one operation on a child's link.
func sendToChild(session string, request map[string]any) error {
	sessionLinkMu.Lock()
	l, linkErr := sessionLink, sessionLinkErr
	sessionLinkMu.Unlock()
	if l == nil {
		if linkErr != nil {
			return fmt.Errorf("this session has no parent link: %w", linkErr)
		}
		return errors.New("this session has no parent link")
	}
	if session == "" {
		return errors.New("the child names no session")
	}
	return l.op(session, request)
}
