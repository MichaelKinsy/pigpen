package pathaccess_test

// The delegation entry renderer, registered by both gates.
//
// Upstream calls registerDecisionEntryRenderer(pi) from
// extensions/path-access/index.ts:75 and extensions/permission-gate/index.ts:46,
// so the guardrails:decision entries a delegation appends render as a decision
// line. The renderer body is twinned (library/slice6_test.go); this file proves
// the registration reaches the host.
//
// The shared fake-host template (references/fakehost_test.go.txt) does not parse
// register.entry_renderers, and scripts/skill-templates.test.mjs requires every
// port's fakehost_test.go to equal it byte for byte, so this harness lives in its
// own file instead of forking the template for one port. Folding entry_renderers
// into the template is the repo-wide follow-up; it would let this file shrink to
// a two-line assertion against StartHost.

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"

	core "github.com/MichaelKinsy/pigpen/components/guardrails/library"
	pathaccess "github.com/MichaelKinsy/pigpen/path-access"
)

// wireFrame is the envelope the SDK speaks: a 4-byte big-endian length, then JSON.
// It is named apart from the template's frame in fakehost_test.go.
type wireFrame struct {
	Type string `json:"type"`
	// ID is the envelope's id: a call's id lives here, not inside call (callMsg
	// carries only method and args).
	ID       string `json:"id"`
	Register *struct {
		EntryRenderers []struct {
			CustomType string `json:"custom_type"`
		} `json:"entry_renderers"`
	} `json:"register"`
	Call *struct {
		Method string `json:"method"`
	} `json:"call"`
}

// readWireFrame reads one length-prefixed frame.
func readWireFrame(nc net.Conn) (wireFrame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(nc, hdr[:]); err != nil {
		return wireFrame{}, err
	}
	body := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(nc, body); err != nil {
		return wireFrame{}, err
	}
	var f wireFrame
	err := json.Unmarshal(body, &f)
	return f, err
}

// writeWireFrame writes one length-prefixed frame.
func writeWireFrame(nc net.Conn, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	if _, err := nc.Write(hdr[:]); err != nil {
		return err
	}
	_, err = nc.Write(body)
	return err
}

// registeredEntryRenderers runs the extension against a host that answers calls
// until the register frame arrives, and returns the custom types the extension
// declared entry renderers for.
func registeredEntryRenderers(t *testing.T, ext interface {
	RunWithConn(net.Conn) error
}) map[string]bool {
	t.Helper()
	hostSide, extSide := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- ext.RunWithConn(extSide) }()

	for {
		f, err := readWireFrame(hostSide)
		if err != nil {
			_ = hostSide.Close()
			<-done
			t.Fatalf("read frame: %v", err)
		}
		// A factory that subscribes to the event bus calls the host before it
		// registers; answer each call so the extension reaches its register frame.
		if f.Type == "call" && f.Call != nil {
			if err := writeWireFrame(hostSide, map[string]any{
				"type":        "call_result",
				"id":          f.ID,
				"call_result": map[string]any{"result": map[string]any{}},
			}); err != nil {
				_ = hostSide.Close()
				<-done
				t.Fatalf("answer %s: %v", f.Call.Method, err)
			}
			continue
		}
		if f.Type != "register" || f.Register == nil {
			_ = hostSide.Close()
			<-done
			t.Fatalf("expected the register frame, got %q", f.Type)
		}
		out := map[string]bool{}
		for _, r := range f.Register.EntryRenderers {
			out[r.CustomType] = true
		}
		_ = hostSide.Close()
		<-done
		return out
	}
}

func TestPathAccessRegistersTheDelegationEntryRenderer(t *testing.T) {
	if !registeredEntryRenderers(t, pathaccess.Extension())[core.DELEGATION_ENTRY_TYPE] {
		t.Fatalf("path-access did not register an entry renderer for %q", core.DELEGATION_ENTRY_TYPE)
	}
}

func TestRendersADelegatedDecision(t *testing.T) {
	decision := core.DelegatedDecision{
		Feature:       "pathAccess",
		ToolName:      "read",
		Action:        core.Action{Kind: "file", Path: "/etc/hosts"},
		FlaggedReason: "outside the working directory",
		Verdict:       "allow",
		Reason:        "allowed",
		Outcomes:      []core.DelegateOutcome{},
	}
	plain := core.Theme{Fg: func(_, text string) string { return text }}

	collapsed := strings.Join(core.RenderDecisionEntry(decision, plain, false), "\n")
	if !strings.Contains(collapsed, "allowed") {
		t.Fatalf("collapsed line does not state the verdict: %q", collapsed)
	}
	// Upstream's DecisionLine never repeats the action: the transcript shows it.
	if strings.Contains(collapsed, "/etc/hosts") {
		t.Fatalf("collapsed line repeats the path: %q", collapsed)
	}

	expanded := strings.Join(core.RenderDecisionEntry(decision, plain, true), "\n")
	if !strings.Contains(expanded, "outside the working directory") {
		t.Fatalf("expanded entry does not state why it was flagged: %q", expanded)
	}

	if got := core.RenderDecisionEntry("not a decision", plain, false); got != nil {
		t.Fatalf("non-decision data rendered %q, want nil", got)
	}
	if got := core.RenderDecisionEntry(core.DelegatedDecision{Verdict: "nonsense"}, plain, false); got != nil {
		t.Fatalf("an unknown verdict rendered %q, want nil", got)
	}
}
