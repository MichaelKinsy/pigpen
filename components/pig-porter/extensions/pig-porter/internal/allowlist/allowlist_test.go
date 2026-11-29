package allowlist

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestLoadValidArrayAndObject(t *testing.T) {
	dir := t.TempDir()

	arrayPath := filepath.Join(dir, "array.json")
	writeTestFile(t, arrayPath, `[
		{
			"id": "brand-role",
			"channel": "surface",
			"case": "*",
			"subject": "system_prompt",
			"class": "ON_PURPOSE",
			"regex": "^You are oh-my-pig's trusted coding assistant\\.$",
			"refFile": "internal/prompt/UPSTREAM.md",
			"refTerms": ["oh-my-pig's trusted coding assistant"],
			"why": "Branding intentionally identifies oh-my-pig."
		}
	]`)

	al, err := Load(arrayPath)
	if err != nil {
		t.Fatalf("Load(array): unexpected error: %v", err)
	}
	if len(al.Entries) != 1 || al.Entries[0].Class != ClassOnPurpose || al.Entries[0].compiled == nil {
		t.Fatalf("Load(array): unexpected entries: %+v", al.Entries)
	}

	objPath := filepath.Join(dir, "obj.json")
	writeTestFile(t, objPath, `{
		"entries": [
			{
				"id": "timing-flaky",
				"channel": "tern",
				"case": "welcome",
				"subject": "cursor.blink",
				"class": "TIMING",
				"exact": "blink-frame",
				"refFile": "docs/tern.md",
				"refTerms": ["cursor blink"],
				"why": "Blink phase depends on frame clock.",
				"optional": true
			}
		]
	}`)

	al2, err := Load(objPath)
	if err != nil {
		t.Fatalf("Load(object): unexpected error: %v", err)
	}
	if len(al2.Entries) != 1 || !al2.Entries[0].Optional || al2.Entries[0].Class != ClassTiming {
		t.Fatalf("Load(object): unexpected entries: %+v", al2.Entries)
	}
}

func TestLoadRejectsInvalidEntries(t *testing.T) {
	cases := []struct {
		name    string
		json    string
		wantErr string
	}{
		{
			name:    "bad class",
			json:    `[{"id":"e1","channel":"tool","class":"MAGIC","refFile":"a.md","why":"because"}]`,
			wantErr: "invalid class",
		},
		{
			name:    "bad channel",
			json:    `[{"id":"e1","channel":"bogus","class":"HOST","refFile":"a.md","why":"because"}]`,
			wantErr: "invalid channel",
		},
		{
			name:    "missing why",
			json:    `[{"id":"e1","channel":"tool","class":"HOST","refFile":"a.md","why":"   "}]`,
			wantErr: "why must be non-empty",
		},
		{
			name:    "missing refFile",
			json:    `[{"id":"e1","channel":"tool","class":"HOST","refFile":"","why":"because"}]`,
			wantErr: "refFile must be non-empty",
		},
		{
			name:    "hardcoded line number in refFile",
			json:    `[{"id":"e1","channel":"tool","class":"HOST","refFile":"a.go:42","why":"because"}]`,
			wantErr: "must not hardcode line numbers",
		},
		{
			name:    "invalid regex",
			json:    `[{"id":"e1","channel":"tool","class":"LISTED","regex":"[unclosed","refFile":"a.md","why":"because"}]`,
			wantErr: "invalid regex",
		},
		{
			name: "duplicate id",
			json: `[
				{"id":"dup","channel":"tool","class":"LISTED","refFile":"a.md","why":"first"},
				{"id":"dup","channel":"e2e","class":"PORT_EXTRA","refFile":"a.md","why":"second"}
			]`,
			wantErr: "duplicate entry id",
		},
		{
			name:    "empty refTerm",
			json:    `[{"id":"e1","channel":"dropin","class":"UPSTREAM_ARTIFACT","refFile":"a.md","refTerms":["ok"," "],"why":"because"}]`,
			wantErr: "refTerms contains empty string",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.json), tc.name)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestVerifyRefsPassAndDeadCitation(t *testing.T) {
	repo := t.TempDir()
	host := t.TempDir()

	writeTestFile(t, filepath.Join(repo, "internal", "prompt", "UPSTREAM.md"),
		"The role line reads oh-my-pig's trusted coding assistant.\n")
	writeTestFile(t, filepath.Join(host, "agent", "tool_execution.go"),
		"// errorToolResult returns empty details object with no isError\n")

	al, err := Parse([]byte(`[
		{
			"id": "valid-local",
			"channel": "surface",
			"case": "*",
			"subject": "role",
			"class": "ON_PURPOSE",
			"refFile": "internal/prompt/UPSTREAM.md",
			"refTerms": ["role line reads", "oh-my-pig's trusted coding assistant"],
			"why": "Branding."
		},
		{
			"id": "valid-host",
			"channel": "tool",
			"case": "*",
			"subject": "isError",
			"class": "HOST",
			"refFile": "PiG agent/tool_execution.go",
			"refTerms": ["errorToolResult", "empty details object"],
			"why": "Host tool error shape."
		}
	]`), "test.json")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if v := al.VerifyRefsWithRoots(repo, host); len(v) != 0 {
		t.Fatalf("expected 0 violations, got %v", v)
	}

	// Without host root, PiG ref must fail verification.
	if v := al.VerifyRefsWithRoots(repo, ""); len(v) != 1 || v[0].EntryID != "valid-host" {
		t.Fatalf("expected 1 missing host violation, got %v", v)
	}

	// Dead citation term must fail.
	deadAL, err := Parse([]byte(`[
		{
			"id": "dead-term",
			"channel": "surface",
			"class": "LISTED",
			"refFile": "internal/prompt/UPSTREAM.md",
			"refTerms": ["this phrase does not exist anymore"],
			"why": "Removed feature."
		},
		{
			"id": "missing-file",
			"channel": "e2e",
			"class": "LISTED",
			"refFile": "does/not/exist.md",
			"refTerms": ["anything"],
			"why": "Deleted doc."
		}
	]`), "dead.json")
	if err != nil {
		t.Fatalf("Parse dead: %v", err)
	}
	violations := deadAL.VerifyRefsWithRoots(repo, host)
	if len(violations) != 2 {
		t.Fatalf("expected 2 violations, got %d: %v", len(violations), violations)
	}
	if !strings.Contains(violations[0].Reason, "dead citation") {
		t.Fatalf("expected dead citation violation, got %v", violations[0])
	}
	if !strings.Contains(violations[1].Reason, "not found") {
		t.Fatalf("expected not found violation, got %v", violations[1])
	}
}

func TestVerifyRefsRejectsPathTraversal(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	outside := filepath.Join(parent, "secret.txt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	writeTestFile(t, outside, "top-secret-token\n")

	al, err := Parse([]byte(`[
		{
			"id": "rel-escape",
			"channel": "tool",
			"class": "HOST",
			"refFile": "../secret.txt",
			"refTerms": ["top-secret-token"],
			"why": "Attempt relative escape."
		},
		{
			"id": "abs-escape",
			"channel": "tool",
			"class": "HOST",
			"refFile": "/etc/hosts",
			"why": "Attempt absolute escape."
		}
	]`), "escape.json")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	violations := al.VerifyRefsWithRoots(repo, "")
	if len(violations) != 2 {
		t.Fatalf("expected 2 traversal violations, got %d: %v", len(violations), violations)
	}
	for _, v := range violations {
		if !strings.Contains(v.Reason, "path traversal rejected") {
			t.Fatalf("expected path traversal rejection, got: %s", v.String())
		}
	}

	// Verify symlink escape is also rejected (skip only if OS disallows symlinks).
	linkPath := filepath.Join(repo, "escape_link.txt")
	if err := os.Symlink(outside, linkPath); err == nil {
		symAL, err := Parse([]byte(`[{
			"id": "symlink-escape",
			"channel": "tool",
			"class": "HOST",
			"refFile": "escape_link.txt",
			"refTerms": ["top-secret-token"],
			"why": "Attempt symlink escape."
		}]`), "symlink.json")
		if err != nil {
			t.Fatalf("Parse symlink: %v", err)
		}
		sv := symAL.VerifyRefsWithRoots(repo, "")
		if len(sv) != 1 || !strings.Contains(sv[0].Reason, "escapes root") {
			t.Fatalf("expected symlink escape violation, got %v", sv)
		}
	}
}

func TestTrackerStaleAndConcurrentMatch(t *testing.T) {
	al, err := Parse([]byte(`[
		{
			"id": "required-hit",
			"channel": "tool",
			"case": "bash-trace",
			"subject": "details.trace",
			"class": "LISTED",
			"regex": "^trace missing$",
			"refFile": "internal/shell/UPSTREAM.md",
			"why": "No Rust shell VM trace."
		},
		{
			"id": "required-unhit",
			"channel": "pty",
			"case": "*",
			"subject": "spinner",
			"class": "TIMING",
			"exact": "frame-drift",
			"refFile": "internal/ui/UPSTREAM.md",
			"why": "Frame timing."
		},
		{
			"id": "optional-unhit",
			"channel": "dropin",
			"case": "*",
			"subject": "legacy",
			"class": "UPSTREAM_ARTIFACT",
			"exact": "old-field",
			"refFile": "internal/config/UPSTREAM.md",
			"why": "Only triggered on older upstream configs.",
			"optional": true
		}
	]`), "tracker.json")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	tr := NewTracker(al)

	// Before any matches, both non-optional entries are stale; optional is not.
	stale := tr.StaleEntries()
	if len(stale) != 2 {
		t.Fatalf("expected 2 stale entries initially, got %d: %+v", len(stale), stale)
	}

	// Non-matching call does not clear stale.
	if _, ok := tr.Match("tool", "bash-trace", "details.trace", "other text"); ok {
		t.Fatalf("expected non-match on different text")
	}

	// Concurrent matching exercises race detector.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				e, ok := tr.Match("tool", "bash-trace", "details.trace", "trace missing")
				if !ok || e.ID != "required-hit" {
					t.Errorf("expected match for required-hit, got ok=%v entry=%+v", ok, e)
				}
			}
		}()
	}
	wg.Wait()

	if got := tr.HitCount("required-hit"); got != 80 {
		t.Fatalf("expected 80 hits for required-hit, got %d", got)
	}

	// Now only required-unhit should remain stale (optional-unhit is allowed at 0 hits).
	stale = tr.StaleEntries()
	if len(stale) != 1 || stale[0].ID != "required-unhit" {
		t.Fatalf("expected only required-unhit stale, got %+v", stale)
	}

	// Matching required-unhit clears all stale entries.
	if e, ok := tr.Match("pty", "any-case", "spinner", "frame-drift"); !ok || e.ID != "required-unhit" {
		t.Fatalf("expected required-unhit match, got ok=%v e=%+v", ok, e)
	}
	if stale = tr.StaleEntries(); len(stale) != 0 {
		t.Fatalf("expected 0 stale entries after matching all required rules, got %+v", stale)
	}

	tr.SetViolations([]RefViolation{{EntryID: "demo", RefFile: "x.md", Reason: "dead citation"}})
	report := tr.Report()
	for _, want := range []string{
		"Allowlist summary: 3 entries, 81 total hits",
		"LISTED",
		"TIMING",
		"Stale entries (0):",
		"Citation violations (1):",
		"demo (x.md): dead citation",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("Report() missing %q:\n%s", want, report)
		}
	}
}
