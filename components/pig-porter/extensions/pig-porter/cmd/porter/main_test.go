package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDiscoverFleetPortMapAndSuite(t *testing.T) {
	t.Run("piglets layout prefers matching repoName", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "pig-demo")
		writeTestFile(t, filepath.Join(root, "piglets", "pig-demo-extra", "proof", "portmap.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "pig-demo", "proof", "portmap.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "pig-demo", "proof", "inventory.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "pig-demo", "proof", "pig-demo.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "pig-demo-extra", "proof", "batteries.json"), "{}")

		gotPMs := discoverFleetPortMaps(root, "pig-demo")
		if len(gotPMs) != 2 {
			t.Fatalf("discoverFleetPortMaps got %d paths (%v), want 2", len(gotPMs), gotPMs)
		}
		wantFirst := filepath.Join(root, "piglets", "pig-demo", "proof", "portmap.json")
		wantSecond := filepath.Join(root, "piglets", "pig-demo-extra", "proof", "portmap.json")
		if gotPMs[0] != wantFirst || gotPMs[1] != wantSecond {
			t.Fatalf("discoverFleetPortMaps order = %v, want [%s %s]", gotPMs, wantFirst, wantSecond)
		}
		if gotPrimary := discoverFleetPortMap(root, "pig-demo"); gotPrimary != wantFirst {
			t.Fatalf("discoverFleetPortMap = %q, want %q", gotPrimary, wantFirst)
		}

		wantSuite := filepath.Join(root, "piglets", "pig-demo", "proof", "pig-demo.json")
		if gotSuite := discoverFleetSuite(root, "pig-demo"); gotSuite != wantSuite {
			t.Fatalf("discoverFleetSuite = %q, want %q", gotSuite, wantSuite)
		}
	})

	t.Run("root proof layout", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "pig-root")
		writeTestFile(t, filepath.Join(root, "proof", "portmap.json"), "{}")
		writeTestFile(t, filepath.Join(root, "proof", "inventory.json"), "{}")
		writeTestFile(t, filepath.Join(root, "proof", "pig-root.json"), "{}")

		wantPM := filepath.Join(root, "proof", "portmap.json")
		if got := discoverFleetPortMap(root, "pig-root"); got != wantPM {
			t.Fatalf("discoverFleetPortMap = %q, want %q", got, wantPM)
		}
		wantSuite := filepath.Join(root, "proof", "pig-root.json")
		if got := discoverFleetSuite(root, "pig-root"); got != wantSuite {
			t.Fatalf("discoverFleetSuite = %q, want %q", got, wantSuite)
		}
	})

	t.Run("fallback skips non-suite json files", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "pig-fallback")
		writeTestFile(t, filepath.Join(root, "piglets", "alpha", "proof", "inventory.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "alpha", "proof", "portmap.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "alpha", "proof", "allowlist.json"), "{}")
		writeTestFile(t, filepath.Join(root, "piglets", "alpha", "proof", "alpha.json"), "{}")

		wantSuite := filepath.Join(root, "piglets", "alpha", "proof", "alpha.json")
		if got := discoverFleetSuite(root, "pig-fallback"); got != wantSuite {
			t.Fatalf("discoverFleetSuite = %q, want %q", got, wantSuite)
		}
	})
}

func TestResolveFleetBinaryAutoBinDir(t *testing.T) {
	binDir := t.TempDir()
	autoBin := filepath.Join(binDir, "pig-sample")
	writeTestFile(t, autoBin, "#!/bin/sh\n")

	explicitBin := filepath.Join(t.TempDir(), "custom-bin")
	if got := resolveFleetBinary(map[string]string{"pig-sample": explicitBin}, binDir, "pig-sample", "/r", "/r"); got != explicitBin {
		t.Fatalf("explicit --bins should take precedence: got %q, want %q", got, explicitBin)
	}
	if got := resolveFleetBinary(map[string]string{}, binDir, "pig-sample", "/r", "/r"); got != autoBin {
		t.Fatalf("auto-bin-dir fallback: got %q, want %q", got, autoBin)
	}
	if got := resolveFleetBinary(map[string]string{}, binDir, "pig-missing", "/r", "/r"); got != "" {
		t.Fatalf("missing binary should return empty string, got %q", got)
	}
}

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	code := fn()
	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return code, buf.String()
}

func TestCmdFleetPopulatesPortMapAndFailsOnTrivialTest(t *testing.T) {
	base := t.TempDir()
	goodRepo := filepath.Join(base, "pig-good")
	writeTestFile(t, filepath.Join(goodRepo, "ext.go"), "package demo\nfunc RunFeature() int { return 42 }\n")
	writeTestFile(t, filepath.Join(goodRepo, "ext_test.go"), "package demo\nimport \"testing\"\nfunc TestRunFeature(t *testing.T) { if RunFeature() != 42 { t.Fatal(\"bad\") } }\n")
	writeTestFile(t, filepath.Join(goodRepo, "piglets", "pig-good", "proof", "inventory.json"), `{
  "schemaVersion": 1,
  "upstream": { "name": "good", "version": "1.0.0" },
  "items": [
    { "id": "cmd:run", "category": "command", "name": "run", "upstreamRef": "run.ts:1" }
  ]
}`)
	writeTestFile(t, filepath.Join(goodRepo, "piglets", "pig-good", "proof", "portmap.json"), `{
  "schemaVersion": 1,
  "agent": "pig-good",
  "inventoryFile": "inventory.json",
  "entries": [
    {
      "id": "cmd:run",
      "status": "PORTED",
      "code": [{ "file": "ext.go", "symbol": "RunFeature" }],
      "unitTests": [{ "file": "ext_test.go", "symbol": "TestRunFeature" }]
    }
  ]
}`)

	code, out := captureStdout(t, func() int {
		return cmdFleet([]string{"--repos", goodRepo, "--format", "json"})
	})
	if code != 0 {
		t.Fatalf("cmdFleet goodRepo exit=%d, want 0; out=%s", code, out)
	}
	var rows []fleetRepoRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("unmarshal fleet json: %v\nout=%s", err, out)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if rows[0].PortMapPct != "100.0% (1/1)" || rows[0].Status != "PASS" {
		t.Fatalf("unexpected goodRepo row: %+v", rows[0])
	}

	// Trivial test in portmap must fail non-zero and surface violation.
	badRepo := filepath.Join(base, "pig-trivial")
	writeTestFile(t, filepath.Join(badRepo, "ext.go"), "package demo\nfunc RunFeature() int { return 42 }\n")
	writeTestFile(t, filepath.Join(badRepo, "ext_test.go"), "package demo\nimport \"testing\"\nfunc TestTrivial(t *testing.T) { t.Log(\"only logging\") }\n")
	writeTestFile(t, filepath.Join(badRepo, "piglets", "pig-trivial", "proof", "inventory.json"), `{
  "schemaVersion": 1,
  "upstream": { "name": "trivial", "version": "1.0.0" },
  "items": [
    { "id": "cmd:run", "category": "command", "name": "run", "upstreamRef": "run.ts:1" }
  ]
}`)
	writeTestFile(t, filepath.Join(badRepo, "piglets", "pig-trivial", "proof", "portmap.json"), `{
  "schemaVersion": 1,
  "agent": "pig-trivial",
  "inventoryFile": "inventory.json",
  "entries": [
    {
      "id": "cmd:run",
      "status": "PORTED",
      "code": [{ "file": "ext.go", "symbol": "RunFeature" }],
      "unitTests": [{ "file": "ext_test.go", "symbol": "TestTrivial" }]
    }
  ]
}`)

	code, out = captureStdout(t, func() int {
		return cmdFleet([]string{"--repos", badRepo, "--format", "json"})
	})
	if code == 0 {
		t.Fatalf("cmdFleet badRepo exit=0, want non-zero; out=%s", out)
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("unmarshal badRepo json: %v", err)
	}
	if rows[0].Status != "FAIL" || !strings.Contains(rows[0].PortMapPct, "viol") {
		t.Fatalf("expected FAIL with violation in PortMapPct, got: %+v", rows[0])
	}
}
