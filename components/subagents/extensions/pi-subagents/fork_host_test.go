package pi_subagents_test

// `context: "fork"` end to end against the fake host: the launch opens the parent's session file, branches it at the
// current leaf into the run's session directory through sessionGraph (the original's createBranchedSession), and the
// child continues the branch instead of a fresh id. The error texts are the original's (fork.go).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sub "github.com/MichaelKinsy/pigpen/pi-subagents"
)

// sessionHost is a fake whose session answers name one parent file, one child directory and one branch.
type sessionHost struct {
	parentFile string
	childDir   string
	branchFile string
	leaf       string
	branchID   string
	graphErr   string
}

// handler is the host's OnCallValue: the session calls the port depends on, {} for everything else.
func (s sessionHost) handler() func(method string, args map[string]any) (any, string) {
	return func(method string, args map[string]any) (any, string) {
		switch method {
		case "getSessionFile": // Context.GetSessionFile reads the `sessionFile` field of the reply
			if s.parentFile == "" {
				return map[string]any{"sessionFile": nil}, ""
			}
			return map[string]any{"sessionFile": s.parentFile}, ""
		case "sessionRead":
			m, _ := args["method"].(string)
			switch m {
			case "getSessionDir":
				return s.childDir, ""
			case "getSessionId":
				return "parent-1", ""
			}
			return "", ""
		case "sessionGraph.new":
			return map[string]any{"handle": "h1"}, ""
		case "sessionGraph.call":
			m, _ := args["method"].(string)
			switch m {
			case "getLeafId":
				return s.leaf, ""
			case "createBranchedSession":
				if s.graphErr != "" {
					return nil, s.graphErr
				}
				return s.branchFile, ""
			case "getSessionId":
				return s.branchID, ""
			}
			return nil, "unexpected graph method " + m
		}
		return map[string]any{}, "" // the start hook's other calls answer with nothing
	}
}

// startForkHost starts the extension on cwd with the child's session directory pinned: the fake host reports a
// session without one (the start hook derives it from the host's session), so the test sets it the way run_safety_test
// does for the in-package tests.
func startForkHost(t *testing.T, cwd string, s sessionHost) (*Host, *[]sub.ChildRequest) {
	t.Helper()
	calls := fakeChildren(t, nil)
	prev := sub.ChildSessionDirFor() // TestMain pins one for the whole binary; restore what this test replaces
	sub.SetChildSessionDir(s.childDir)
	t.Cleanup(func() { sub.SetChildSessionDir(prev) })
	h := StartHost(t, Extension(), HostOptions{Cwd: cwd, OnCallValue: s.handler()})
	return h, calls
}

func TestForkContextContinuesABranchOfTheParentSession(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "helper.md"), agentMD("helper", "Helps", "You help."))

	parentDir, childDir := t.TempDir(), t.TempDir()
	parentFile := filepath.Join(parentDir, "2026-11-28T12-00-00-000Z_parent-1.jsonl")
	parentBody := "{\"type\":\"session\",\"id\":\"parent-1\"}\n{\"type\":\"message\",\"id\":\"m1\"}\n"
	writeFile(t, parentFile, parentBody)
	branchFile := filepath.Join(childDir, "2026-11-28T12-00-01-000Z_branch-42.jsonl")
	// the branch carries an Anthropic assistant message with a signed thinking block: the launch must strip it
	// (a signature is bound to the session that produced it and cannot be replayed into a branch)
	branchBody := "{\"type\":\"session\",\"id\":\"branch-42\"}\n" +
		"{\"type\":\"message\",\"id\":\"m1\",\"message\":{\"role\":\"assistant\",\"provider\":\"anthropic\"," +
		"\"content\":[{\"type\":\"thinking\",\"text\":\"hmm\",\"thinkingSignature\":\"sig\"},{\"type\":\"text\",\"text\":\"hi\"}]}}\n"
	writeFile(t, branchFile, branchBody)

	s := sessionHost{parentFile: parentFile, childDir: childDir, branchFile: branchFile, leaf: "leaf-9", branchID: "branch-42"}
	h, calls := startForkHost(t, cwd, s)

	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "context": "fork"})
	if failure != "" {
		t.Fatalf("the forked launch: %v", failure)
	}
	if len(*calls) != 1 {
		t.Fatalf("%d children started, want 1", len(*calls))
	}
	joined := strings.Join((*calls)[0].Args, " ")
	if !strings.Contains(joined, "--session-dir "+childDir+" --session-id branch-42") {
		t.Errorf("the child continues the branch: %v", (*calls)[0].Args)
	}
	// the branch file is sanitized in place
	sanitized, err := os.ReadFile(branchFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sanitized), "thinkingSignature") {
		t.Errorf("the signed thinking block survived the fork: %s", sanitized)
	}
	if !strings.Contains(string(sanitized), "\"hi\"") {
		t.Errorf("the branch lost the message text: %s", sanitized)
	}
	// the parent's own file is never rewritten
	parentAfter, err := os.ReadFile(parentFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(parentAfter) != parentBody {
		t.Errorf("the parent session file changed: %s", parentAfter)
	}
}

func TestForkContextWithoutAPersistedParentSession(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "helper.md"), agentMD("helper", "Helps", "You help."))
	s := sessionHost{childDir: t.TempDir(), leaf: "leaf-9", branchID: "b"}
	h, calls := startForkHost(t, cwd, s)

	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "context": "fork"})
	eq(t, failure, "Forked subagent context requires a persisted parent session.", "no session file")
	eq(t, len(*calls), 0, "no child started")
}

func TestForkContextWithoutALeaf(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "helper.md"), agentMD("helper", "Helps", "You help."))
	parentFile := filepath.Join(t.TempDir(), "2026-11-28T12-00-00-000Z_parent-1.jsonl")
	writeFile(t, parentFile, "{\"type\":\"session\",\"id\":\"parent-1\"}\n")
	s := sessionHost{parentFile: parentFile, childDir: t.TempDir(), branchFile: filepath.Join(t.TempDir(), "x_branch.jsonl"), leaf: "", branchID: "b"}
	h, calls := startForkHost(t, cwd, s)

	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "context": "fork"})
	eq(t, failure, "Forked subagent context requires a current leaf to fork from.", "no leaf")
	eq(t, len(*calls), 0, "no child started")
}

func TestForkContextWrapsBranchFailuresInTheOriginalText(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "helper.md"), agentMD("helper", "Helps", "You help."))
	parentFile := filepath.Join(t.TempDir(), "2026-11-28T12-00-00-000Z_parent-1.jsonl")
	writeFile(t, parentFile, "{\"type\":\"session\",\"id\":\"parent-1\"}\n")
	s := sessionHost{parentFile: parentFile, childDir: t.TempDir(), leaf: "leaf-9", graphErr: "branch exploded"}
	h, calls := startForkHost(t, cwd, s)

	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "context": "fork"})
	eq(t, failure, "Failed to create forked subagent session: branch exploded", "the original's wrapper")
	eq(t, len(*calls), 0, "no child started")
}

func TestAgentDefaultContextForksAndFallsBackToFresh(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "fronker.md"),
		"---\nname: fronker\ndescription: Forks\ndefaultContext: fork\n---\n\nYou work.\n")
	parentFile := filepath.Join(t.TempDir(), "2026-11-28T12-00-00-000Z_parent-1.jsonl")
	writeFile(t, parentFile, "{\"type\":\"session\",\"id\":\"parent-1\"}\n")
	childDir := t.TempDir()
	branchFile := filepath.Join(childDir, "2026-11-28T12-00-01-000Z_branch-42.jsonl")
	writeFile(t, branchFile, "{\"type\":\"session\",\"id\":\"branch-42\"}\n")

	// with a parent session the agent's implicit preference branches (no `context` in the call)
	s := sessionHost{parentFile: parentFile, childDir: childDir, branchFile: branchFile, leaf: "leaf-9", branchID: "branch-42"}
	h, calls := startForkHost(t, cwd, s)
	_, failure := h.Tool("subagent", map[string]any{"agent": "fronker", "task": "t"})
	eq(t, failure, "", "the implicit fork")
	if !strings.Contains(strings.Join((*calls)[0].Args, " "), "--session-id branch-42") {
		t.Errorf("the agent's defaultContext forked: %v", (*calls)[0].Args)
	}

	// without one the implicit preference falls back to fresh instead of failing
	s = sessionHost{childDir: t.TempDir(), leaf: "leaf-9", branchID: "branch-42"}
	h, calls = startForkHost(t, cwd, s)
	_, failure = h.Tool("subagent", map[string]any{"agent": "fronker", "task": "t"})
	eq(t, failure, "", "the fallback")
	if len(*calls) != 1 {
		t.Fatalf("%d children started, want 1", len(*calls))
	}
	if strings.Contains(strings.Join((*calls)[0].Args, " "), "branch-42") {
		t.Errorf("no branch exists, so the run is fresh: %v", (*calls)[0].Args)
	}
}

func TestFreshContextKeepsAFreshSession(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".pi", "agents", "helper.md"), agentMD("helper", "Helps", "You help."))
	s := sessionHost{parentFile: filepath.Join(t.TempDir(), "2026-11-28T12-00-00-000Z_parent-1.jsonl"), childDir: t.TempDir(), branchFile: "unused", leaf: "leaf-9", branchID: "branch-42"}
	h, calls := startForkHost(t, cwd, s)

	_, failure := h.Tool("subagent", map[string]any{"agent": "helper", "task": "t", "context": "fresh"})
	if failure != "" {
		t.Fatalf("a fresh launch: %v", failure)
	}
	joined := strings.Join((*calls)[0].Args, " ")
	if strings.Contains(joined, "branch-42") {
		t.Errorf("a fresh run continued the branch: %v", (*calls)[0].Args)
	}
	if !strings.Contains(joined, "--session-id ") {
		t.Errorf("a fresh run still pins its own session: %v", (*calls)[0].Args)
	}
}
