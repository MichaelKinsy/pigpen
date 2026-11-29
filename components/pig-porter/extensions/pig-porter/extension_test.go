package porter

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestExtensionRegistersPorterTools(t *testing.T) {
	ext := Extension()
	if ext == nil {
		t.Fatal("Extension() returned nil")
	}
	deps := DefaultDeps("")
	if deps.NewSandbox == nil || deps.NewMockLLM == nil || deps.VerifyAllowlist == nil || deps.NewTernDriver == nil || deps.ReapTagged == nil {
		t.Fatalf("DefaultDeps missing required factories: %+v", deps)
	}
}

func TestPorterHighLevelAPIs_AllowlistPinAndDiffUpstream(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture scripts")
	}

	dir := t.TempDir()

	// 1. CheckAllowlist passes with valid refFile + refTerms, and catches dead refTerms.
	refDoc := filepath.Join(dir, "UPSTREAM.md")
	if err := os.WriteFile(refDoc, []byte("# Upstream Notes\n\n`omp.tray` renders active subagents.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alPath := filepath.Join(dir, "allowlist.json")
	if err := os.WriteFile(alPath, []byte(`{
		"entries": [
			{
				"id": "valid-ref",
				"class": "ON_PURPOSE",
				"channel": "tern",
				"pattern": "oh-my-pig",
				"why": "Product brand",
				"refFile": "UPSTREAM.md",
				"refTerms": ["omp.tray"]
			},
			{
				"id": "dead-ref",
				"class": "LISTED",
				"channel": "tool",
				"pattern": "stale",
				"why": "Missing citation",
				"refFile": "UPSTREAM.md",
				"refTerms": ["NONEXISTENT_SYMBOL_999"]
			}
		]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	count, viols, err := CheckAllowlist(alPath, dir, "")
	if err != nil {
		t.Fatalf("CheckAllowlist: %v", err)
	}
	if count != 2 || len(viols) != 1 || viols[0].EntryID != "dead-ref" {
		t.Fatalf("unexpected CheckAllowlist result: count=%d viols=%+v", count, viols)
	}

	// 2. PinRef + ListRefs + DiffUpstream on two mock CLI binaries.
	oldBin := filepath.Join(dir, "old-cli")
	newBin := filepath.Join(dir, "new-cli")
	if err := os.WriteFile(oldBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'demo/1.0.0'; else echo 'usage: demo --alpha'; fi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'demo/1.1.0'; else echo 'usage: demo --alpha --beta'; fi\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cacheDir := filepath.Join(dir, "pin-cache")
	m, err := PinRef(PinOptions{
		Name:       "demo",
		Version:    "1.0.0",
		SourcePath: oldBin,
		CacheDir:   cacheDir,
		VersionCmd: []string{"--version"},
	})
	if err != nil {
		t.Fatalf("PinRef: %v", err)
	}
	if m.SHA256 == "" || m.Version != "1.0.0" {
		t.Fatalf("unexpected PinManifest: %+v", m)
	}

	list, err := ListRefs(cacheDir)
	if err != nil || len(list) != 1 || list[0].Name != "demo" {
		t.Fatalf("ListRefs = (%+v, %v)", list, err)
	}

	diffRes, err := DiffUpstream(oldBin, newBin, nil, 5*time.Second)
	if err != nil {
		t.Fatalf("DiffUpstream: %v", err)
	}
	if !diffRes.HasChanges {
		t.Fatalf("expected DiffUpstream.HasChanges == true")
	}
	summary := diffRes.Summary()
	if !strings.Contains(summary, "demo/1.1.0") || !strings.Contains(summary, "--beta") {
		t.Fatalf("unexpected DiffUpstream summary:\n%s", summary)
	}

	// 3. VerifySuite end-to-end with DefaultDeps against a nonexistent suite fails cleanly.
	if _, err := VerifySuite(context.Background(), filepath.Join(dir, "missing.json"), RunOptions{}, ""); err == nil {
		t.Fatalf("expected VerifySuite error for missing file")
	}
}
