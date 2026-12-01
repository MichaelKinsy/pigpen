package frontend

import (
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func TestOmpTrayFeatureRendersCardsAndHandlesActions(t *testing.T) {
	h := readyOmpRoles(t)
	var killed []string
	h.session.killAgentFn = func(id string) (string, error) {
		killed = append(killed, id)
		return "killed", nil
	}

	// Enable Tern 0.9.37's "tray" surface feature dynamically via *tern.Features.
	h.event(`{"ev":"features","sf":"pig","features":["blobs","styles","tray"]}`)
	h.synced()
	ops := takeOps(h)
	tray := node(ops, "dock.tray")
	if tray == nil || tray["k"] != "col" || props(tray)["role"] != "omp.tray" || props(tray)["hidden"] != true {
		t.Fatalf("empty tray node = %#v", tray)
	}
	hud := node(ops, "dock.hud")
	if hud == nil || props(hud)["role"] != "omp.hud" || props(hud)["hidden"] != true {
		t.Fatalf("tray-mode hud placeholder = %#v", hud)
	}

	// Publish one running subagent -> card appears with accent pulsing dot, tools count, and main:"idle".
	h.session.onAgentHubSnapshot(AgentHubSnapshot{
		RunningCount:     1,
		InspectableCount: 1,
		Agents: []AgentHubItem{
			{
				ID:            "ProofChild",
				DisplayName:   "task",
				AgentType:     "task",
				Status:        "running",
				Task:          "Reply with PROOF_CHILD_OK.",
				Model:         "proof/proof-1",
				ThinkingLevel: "low",
				Tools:         2,
				DurationMs:    1200,
				CreatedAtMs:   1000,
			},
		},
	})
	ops = takeOps(h)
	card := node(ops, "dock.tray.agent.ProofChild")
	if card == nil || props(card)["role"] != "omp.tray.card" || props(card)["status"] != "running" || props(card)["tone"] != "accent" {
		t.Fatalf("running tray card = %#v", card)
	}
	if nameNode := node(ops, "dock.tray.agent.ProofChild.head.name"); nameNode == nil || props(nameNode)["text"] != "ProofChild" {
		t.Fatalf("tray name node = %#v, want ProofChild", nameNode)
	}
	if modelNode := node(ops, "dock.tray.agent.ProofChild.meta.model"); modelNode == nil || props(modelNode)["text"] != "proof-1 \u00b7 low" {
		t.Fatalf("tray model node = %#v", modelNode)
	}
	if toolsNode := node(ops, "dock.tray.agent.ProofChild.head.tools"); toolsNode == nil {
		t.Fatalf("running tray card missing head.tools: %#v", ops)
	}

	// Transition to done (idle) -> tray becomes quiet:true, status:done, tone:success, tools hidden.
	h.session.onAgentHubSnapshot(AgentHubSnapshot{
		RunningCount:     0,
		InspectableCount: 1,
		Agents: []AgentHubItem{
			{
				ID:            "ProofChild",
				DisplayName:   "ProofChild",
				AgentType:     "task",
				Status:        "idle",
				Activity:      "PROOF_CHILD_OK",
				Model:         "proof/proof-1",
				ThinkingLevel: "low",
				DurationMs:    40,
				CreatedAtMs:   1000,
			},
		},
	})
	ops = takeOps(h)
	shown := shownBy(ops)
	if trayState := shown["dock.tray"]; trayState == nil || trayState["quiet"] != true {
		t.Fatalf("done tray state = %#v", trayState)
	}
	if cardState := shown["dock.tray.agent.ProofChild"]; cardState == nil || cardState["status"] != "done" || cardState["tone"] != "success" {
		t.Fatalf("done tray card state = %#v", cardState)
	}

	// tray.peek opens the peek detail panel.
	h.event(`{"ev":"action","sf":"pig","id":"dock.tray","act":"tray.peek","value":"ProofChild"}`)
	h.synced()
	ops = takeOps(h)
	if peek := node(ops, "dock.tray.peek"); peek == nil || props(peek)["role"] != "omp.tray.peek" {
		t.Fatalf("tray.peek did not mount omp.tray.peek: %#v", ops)
	}

	// tray.open opens Agent Hub focused on ProofChild.
	h.event(`{"ev":"action","sf":"pig","id":"dock.tray.peek.head.open","act":"tray.open=ProofChild"}`)
	h.synced()
	ops = takeOps(h)
	hub := node(ops, "layer.agent-hub")
	if hub == nil || props(hub)["selected"] != "ProofChild" {
		t.Fatalf("tray.open did not open Agent Hub on ProofChild: %#v", hub)
	}
	h.session.closeAgentHubLocked(false)

	// tray.dismiss hides the finished card and marks tray hidden:true.
	h.event(`{"ev":"action","sf":"pig","id":"dock.tray.peek.head.dismiss","act":"tray.dismiss=ProofChild"}`)
	h.synced()
	ops = takeOps(h)
	if trayState := shownBy(ops)["dock.tray"]; trayState == nil || trayState["hidden"] != true {
		t.Fatalf("tray after dismiss = %#v", trayState)
	}

	// Removing "tray" feature restores classic omp.hud pill.
	h.session.onAgentHubSnapshot(AgentHubSnapshot{
		RunningCount:     1,
		InspectableCount: 1,
		Agents:           []AgentHubItem{{ID: "A1", DisplayName: "A1", Status: "running"}},
	})
	h.event(`{"ev":"features","sf":"pig","features":["blobs","styles"]}`)
	h.synced()
	ops = takeOps(h)
	if seg := node(ops, "dock.hud.running.agents"); seg == nil || !strings.Contains(props(seg)["aria"].(string), "1 agent running") {
		t.Fatalf("disabling tray did not restore omp.hud pill: %#v", ops)
	}

	_ = fe.Editor{}
	_ = killed
}
