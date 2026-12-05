package portmap

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeTextFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func seedSampleRepo(t *testing.T) (repoDir, portMapPath string) {
	t.Helper()
	repoDir = t.TempDir()

	writeTextFile(t, filepath.Join(repoDir, "pkg", "tools.go"), `package pkg

type runtimeState struct{}

func (r *runtimeState) handleRead() string { return "read" }

func HandleUndo() {}

var DefaultTheme = "cyberdream"
`)

	writeTextFile(t, filepath.Join(repoDir, "pkg", "tools_test.go"), `package pkg

import "testing"

func TestThemeCyberdream(t *testing.T) {
	if DefaultTheme != "cyberdream" {
		t.Fatalf("unexpected theme %q", DefaultTheme)
	}
}
`)
	inv := SurfaceInventory{
		SchemaVersion: 1,
		Upstream: UpstreamSource{
			Name:    "opencode",
			Version: "2.4.3",
			RepoURL: "https://github.com/anomalyco/opencode",
			Commit:  "0123456789abcdef0123456789abcdef01234567",
		},
		Items: []SurfaceItem{
			{ID: "tool:read", Category: "tool", Name: "read", UpstreamRef: "src/tool/read.ts:1"},
			{ID: "cmd:/undo", Category: "command", Name: "/undo", UpstreamRef: "src/cmd/undo.ts:1"},
			{ID: "theme:cyberdream", Category: "theme", Name: "cyberdream", UpstreamRef: "src/theme/cyberdream.json:1"},
			{ID: "cfg:model", Category: "config", Name: "model", UpstreamRef: "src/config/model.ts:1"},
			{ID: "feature:telemetry", Category: "feature", Name: "telemetry", UpstreamRef: "src/telemetry.ts:1"},
			{ID: "cmd:/share", Category: "command", Name: "/share", UpstreamRef: "src/cmd/share.ts:1"},
		},
	}
	writeJSONFile(t, filepath.Join(repoDir, "inventory.json"), inv)

	pm := PortMap{
		SchemaVersion:   1,
		Agent:           "pig-opencode",
		InventoryFile:   "inventory.json",
		GapBaselineFile: "gap-baseline.txt",
		Entries: []MappingEntry{
			{
				ID:         "tool:read",
				Status:     StatusPorted,
				Code:       []SymbolRef{{File: "pkg/tools.go", Symbol: "(*runtimeState).handleRead"}},
				ProofCases: []string{"diff/read-basic"},
			},
			{
				ID:         "cmd:/undo",
				Status:     StatusPorted,
				Code:       []SymbolRef{{File: "pkg/tools.go", Symbol: "HandleUndo"}},
				ProofCases: []string{"e2e/undo-cmd"},
			},
			{
				ID:        "theme:cyberdream",
				Status:    StatusPorted,
				Code:      []SymbolRef{{File: "pkg/tools.go", Symbol: `"cyberdream"`}},
				UnitTests: []SymbolRef{{File: "pkg/tools_test.go", Symbol: "TestThemeCyberdream"}},
			},
			{
				ID:      "cfg:model",
				Status:  StatusHost,
				HostRef: "PiG native model registry",
			},
			{
				ID:     "feature:telemetry",
				Status: StatusDesignedOut,
				Why:    "Zero-telemetry offline-first Piglet design",
			},
			{
				ID:     "cmd:/share",
				Status: StatusGap,
				Why:    "Pending share service implementation",
			},
		},
	}
	portMapPath = filepath.Join(repoDir, "portmap.json")
	writeJSONFile(t, portMapPath, pm)
	if err := WriteGapBaseline(filepath.Join(repoDir, "gap-baseline.txt"), []string{"cmd:/share"}); err != nil {
		t.Fatalf("WriteGapBaseline: %v", err)
	}
	return repoDir, portMapPath
}

func TestVerifyCleanAndMetrics(t *testing.T) {
	repoDir, portMapPath := seedSampleRepo(t)
	rep, err := Verify(portMapPath, VerifyOptions{
		RepoRoot: repoDir,
		PassedCases: map[string]string{
			"diff/read-basic": "diff",
			"e2e/undo-cmd":    "e2e",
		},
	})
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("expected clean report, got violations: %+v", rep.Violations)
	}

	o := rep.Overall
	if o.Total != 6 || o.Ported != 3 || o.Host != 1 || o.DesignedOut != 1 || o.Gap != 1 {
		t.Fatalf("unexpected overall counts: %+v", o)
	}
	if o.InScope != 5 {
		t.Fatalf("expected InScope=5, got %d", o.InScope)
	}
	// InScopeCompletePct = (3+1)/5 * 100 = 80.0
	if math.Abs(o.InScopeCompletePct-80.0) > 0.001 {
		t.Fatalf("expected InScopeCompletePct=80.0, got %.4f", o.InScopeCompletePct)
	}
	// PortedOfActionablePct = 3/(3+1) * 100 = 75.0
	if math.Abs(o.PortedOfActionablePct-75.0) > 0.001 {
		t.Fatalf("expected PortedOfActionablePct=75.0, got %.4f", o.PortedOfActionablePct)
	}
	if o.DiffProven != 1 || o.RuntimeProven != 1 || o.UnitProven != 1 {
		t.Fatalf("unexpected proof tiers: diff=%d runtime=%d unit=%d", o.DiffProven, o.RuntimeProven, o.UnitProven)
	}

	// Verify Markdown and ParityDoc deterministic rendering.
	md := rep.FormatMarkdown()
	if !strings.Contains(md, "**PASS**") || !strings.Contains(md, "80.0%") || !strings.Contains(md, "`cmd:/share`") {
		t.Fatalf("unexpected FormatMarkdown output:\n%s", md)
	}
	parity1 := rep.FormatParityDoc()
	parity2 := rep.FormatParityDoc()
	if parity1 != parity2 {
		t.Fatalf("FormatParityDoc is not deterministic")
	}
	if !strings.HasPrefix(parity1, "<!-- Generated by porter portmap; do not hand-edit -->") {
		t.Fatalf("missing generated banner in FormatParityDoc")
	}
	if !strings.Contains(parity1, "`diff-proven`") || !strings.Contains(parity1, "`runtime-proven`") || !strings.Contains(parity1, "`unit-proven`") {
		t.Fatalf("missing proof tiers in FormatParityDoc:\n%s", parity1)
	}
}

func TestVerifyOrphanAndUnknownItems(t *testing.T) {
	repoDir, portMapPath := seedSampleRepo(t)
	pm, err := LoadPortMap(portMapPath)
	if err != nil {
		t.Fatalf("LoadPortMap: %v", err)
	}
	// Drop tool:read (orphan) and add fake:extra (unknown).
	pm.Entries = append(pm.Entries[1:], MappingEntry{
		ID:     "fake:extra",
		Status: StatusDesignedOut,
		Why:    "not in inventory",
	})
	writeJSONFile(t, portMapPath, pm)

	rep, err := Verify(portMapPath, VerifyOptions{RepoRoot: repoDir})
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}
	if rep.OK() {
		t.Fatalf("expected failure for orphan and unknown items")
	}
	var sawOrphan, sawUnknown bool
	for _, v := range rep.Violations {
		if v.Code == "ORPHAN_INVENTORY_ITEM" && v.ItemID == "tool:read" {
			sawOrphan = true
		}
		if v.Code == "UNKNOWN_PORTMAP_ITEM" && v.ItemID == "fake:extra" {
			sawUnknown = true
		}
	}
	if !sawOrphan || !sawUnknown {
		t.Fatalf("expected ORPHAN_INVENTORY_ITEM and UNKNOWN_PORTMAP_ITEM, got %+v", rep.Violations)
	}
}

func TestVerifyFakePortedRejectedByASTAndProofs(t *testing.T) {
	repoDir, portMapPath := seedSampleRepo(t)
	pm, err := LoadPortMap(portMapPath)
	if err != nil {
		t.Fatalf("LoadPortMap: %v", err)
	}
	// Replace tool:read with nonexistent Go symbol and unrun proof case.
	pm.Entries[0] = MappingEntry{
		ID:         "tool:read",
		Status:     StatusPorted,
		Code:       []SymbolRef{{File: "pkg/tools.go", Symbol: "NonExistentFunc"}},
		ProofCases: []string{"diff/missing-case"},
	}
	// Replace theme:cyberdream with nonexistent unit test.
	pm.Entries[2] = MappingEntry{
		ID:        "theme:cyberdream",
		Status:    StatusPorted,
		Code:      []SymbolRef{{File: "pkg/tools.go", Symbol: "handleRead"}},
		UnitTests: []SymbolRef{{File: "pkg/tools_test.go", Symbol: "TestDoesNotExist"}},
	}
	writeJSONFile(t, portMapPath, pm)

	rep, err := Verify(portMapPath, VerifyOptions{
		RepoRoot: repoDir,
		PassedCases: map[string]string{
			"e2e/undo-cmd": "e2e",
		},
	})
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}
	if rep.OK() {
		t.Fatalf("expected fake PORTED entries to fail")
	}
	codes := make(map[string]bool)
	for _, v := range rep.Violations {
		codes[v.Code] = true
	}
	for _, want := range []string{"INVALID_CODE_REF", "UNPROVEN_CASE", "INVALID_UNIT_TEST"} {
		if !codes[want] {
			t.Fatalf("expected violation %s, got %+v", want, rep.Violations)
		}
	}
}

func TestVerifyShrinkOnlyGapBaseline(t *testing.T) {
	repoDir, portMapPath := seedSampleRepo(t)
	basePath := filepath.Join(repoDir, "gap-baseline.txt")

	// 1. New unlisted GAP -> NEW_GAP_REGRESSION.
	if err := WriteGapBaseline(basePath, nil); err != nil {
		t.Fatalf("WriteGapBaseline: %v", err)
	}
	rep, err := Verify(portMapPath, VerifyOptions{RepoRoot: repoDir})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	var sawRegression bool
	for _, v := range rep.Violations {
		if v.Code == "NEW_GAP_REGRESSION" && v.ItemID == "cmd:/share" {
			sawRegression = true
		}
	}
	if !sawRegression {
		t.Fatalf("expected NEW_GAP_REGRESSION, got %+v", rep.Violations)
	}

	// 2. Stale baseline entry -> STALE_GAP_BASELINE.
	if err := WriteGapBaseline(basePath, []string{"cmd:/share", "tool:read"}); err != nil {
		t.Fatalf("WriteGapBaseline: %v", err)
	}
	rep, err = Verify(portMapPath, VerifyOptions{RepoRoot: repoDir})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	var sawStale bool
	for _, v := range rep.Violations {
		if v.Code == "STALE_GAP_BASELINE" && v.ItemID == "tool:read" {
			sawStale = true
		}
	}
	if !sawStale {
		t.Fatalf("expected STALE_GAP_BASELINE, got %+v", rep.Violations)
	}

	// 3. Shrink cleanly with WriteGapBaseline(basePath, rep.Gaps) -> PASS.
	if err := WriteGapBaseline(basePath, rep.Gaps); err != nil {
		t.Fatalf("WriteGapBaseline shrink: %v", err)
	}
	rep, err = Verify(portMapPath, VerifyOptions{RepoRoot: repoDir})
	if err != nil {
		t.Fatalf("Verify after shrink: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("expected PASS after shrinking baseline, got %+v", rep.Violations)
	}
}

func TestVerifyRejectsTrivialUnitTests(t *testing.T) {
	repoDir, portMapPath := seedSampleRepo(t)
	writeTextFile(t, filepath.Join(repoDir, "pkg", "tools_test.go"), `package pkg

import "testing"

func TestEmpty(t *testing.T) {}

func TestLogOnly(t *testing.T) {
	t.Parallel()
	t.Log("fake pass")
	t.Skip("skipped")
}
`)
	pm, err := LoadPortMap(portMapPath)
	if err != nil {
		t.Fatalf("LoadPortMap: %v", err)
	}
	pm.Entries[2].UnitTests = []SymbolRef{
		{File: "pkg/tools_test.go", Symbol: "TestEmpty"},
		{File: "pkg/tools_test.go", Symbol: "TestLogOnly"},
	}
	writeJSONFile(t, portMapPath, pm)

	rep, err := Verify(portMapPath, VerifyOptions{RepoRoot: repoDir})
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}
	if rep.OK() {
		t.Fatalf("expected trivial unit tests to fail verification")
	}
	trivialCount := 0
	for _, v := range rep.Violations {
		if v.Code == "TRIVIAL_TEST" && v.ItemID == "theme:cyberdream" {
			trivialCount++
		}
	}
	if trivialCount != 2 {
		t.Fatalf("expected 2 TRIVIAL_TEST violations, got %d (%+v)", trivialCount, rep.Violations)
	}
}
