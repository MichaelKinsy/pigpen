package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSuiteDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "minimal.json")
	if err := os.WriteFile(path, []byte(`{"agent":"demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSuite(path)
	if err != nil {
		t.Fatalf("LoadSuite minimal: %v", err)
	}
	if s.Version != 1 || s.Name != "minimal" || s.Protocol != "openai" {
		t.Fatalf("unexpected defaults: version=%d name=%q proto=%q", s.Version, s.Name, s.Protocol)
	}
	if s.Model.Provider != "porter" || s.Model.ID != "porter-1" || s.Model.MockHeader != "porter-test-key" {
		t.Fatalf("unexpected model defaults: %+v", s.Model)
	}
	if s.BaseDir != dir {
		t.Fatalf("BaseDir=%q, want %q", s.BaseDir, dir)
	}

	// Unsupported protocol must fail loudly.
	badProto := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badProto, []byte(`{"agent":"demo","protocol":"grpc"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSuite(badProto); err == nil || !strings.Contains(err.Error(), "unsupported protocol") {
		t.Fatalf("expected unsupported protocol error, got %v", err)
	}

	// Malformed JSON must fail cleanly.
	badJSON := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(badJSON, []byte(`{"agent":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSuite(badJSON); err == nil || !strings.Contains(err.Error(), "parse suite") {
		t.Fatalf("expected parse suite error, got %v", err)
	}

	// Missing file must fail cleanly.
	if _, err := LoadSuite(filepath.Join(dir, "does-not-exist.json")); err == nil {
		t.Fatalf("expected error for missing suite file")
	}
}

func TestLoadSuiteRejectsTraversalIDs(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		json string
	}{
		{"tern-traversal", `{"agent":"demo","ternSuites":[{"id":"a/../../../tmp/evil"}]}`},
		{"scenario-dotdot", `{"agent":"demo","scenarios":[{"id":".."}]}`},
		{"dropin-slash", `{"agent":"demo","dropIn":[{"id":"bad/id"}]}`},
		{"pty-space", `{"agent":"demo","ptySuites":[{"id":"bad id"}]}`},
		{"diff-backslash", `{"agent":"demo","diffSuites":[{"id":"bad\\id"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".json")
			if err := os.WriteFile(p, []byte(tc.json), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadSuite(p); err == nil {
				t.Fatalf("expected LoadSuite to reject invalid ID in %s", tc.json)
			}
		})
	}
}
