package guardrails

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	grRulesFile   = "extensions/guardrails/rules"
	grTargetsFile = "extensions/guardrails/targets"
)

// policyRule builds a policy rule with the defaults the config applies.
func policyRule(id string, patterns []string, protection string, tweak func(*PolicyRule)) PolicyRule {
	rule := PolicyRule{ID: id, Patterns: patternList(patterns), Protection: protection}
	if tweak != nil {
		tweak(&rule)
	}
	return rule
}

func patternList(patterns []string) []PatternConfig {
	out := make([]PatternConfig, len(patterns))
	for i, pattern := range patterns {
		out[i] = PatternConfig{Pattern: pattern}
	}
	return out
}

// singlePolicyRule is the one rule createPolicyRules would build for a policy.
func singlePolicyRule(t *testing.T, cwd string, rule PolicyRule) Rule {
	t.Helper()
	policies := CompilePolicies([]PolicyRule{rule})
	if len(policies) != 1 {
		t.Fatalf("compiled %d policies, want 1", len(policies))
	}
	return CreatePolicyRules(policies, cwd)[0]
}

// withHome points homeDir at a directory for the test's duration.
func withHome(t *testing.T, home string) {
	t.Helper()
	previous := userHomeDir
	userHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHomeDir = previous })
}

// withFiles creates empty files under root so onlyIfExists can see them.
// A path starting with "/" is joined onto root, which keeps the twin's POSIX
// spelling while the file lands where resolveFromCwd looks for it.
func withFiles(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		full := fromSlash(filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(path, "/"))))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func TestGuardrailsNormalizeTarget(t *testing.T) {
	tw(t, grRulesFile, "prefers cwd-relative paths for targets inside cwd", func(t *testing.T) {
		if got := NormalizeTarget("/repo/config/locked.json", "/repo"); got != "config/locked.json" {
			t.Fatalf("normalizeTarget = %q", got)
		}
	})
}

func TestGuardrailsCandidateTargetForms(t *testing.T) {
	home := "/home/dev"
	cwd := home + "/work/app"
	withHome(t, home)

	tw(t, grRulesFile, "lists cwd-relative, tilde, and absolute forms for an in-cwd under-$HOME target", func(t *testing.T) {
		got := CandidateTargetForms("foo.txt", cwd)
		want := []string{"foo.txt", "~/work/app/foo.txt", "/home/dev/work/app/foo.txt"}
		if !sameStrings(got, want) {
			t.Fatalf("forms = %q, want %q", got, want)
		}
	})

	tw(t, grRulesFile, "lists tilde and absolute forms for an outside-cwd under-$HOME target", func(t *testing.T) {
		got := CandidateTargetForms("~/work/other/foo.txt", cwd)
		want := []string{"~/work/other/foo.txt", "/home/dev/work/other/foo.txt"}
		if !sameStrings(got, want) {
			t.Fatalf("forms = %q, want %q", got, want)
		}
	})

	tw(t, grRulesFile, "lists only the absolute form outside the cwd and $HOME", func(t *testing.T) {
		got := CandidateTargetForms("/etc/hosts", cwd)
		if !sameStrings(got, []string{"/etc/hosts"}) {
			t.Fatalf("forms = %q", got)
		}
	})
}

func TestGuardrailsCompilePolicies(t *testing.T) {
	tw(t, grRulesFile, "skips disabled and empty rules", func(t *testing.T) {
		disabled := false
		policies := CompilePolicies([]PolicyRule{
			{ID: "disabled", Name: "Disabled", Enabled: &disabled, Patterns: patternList([]string{"*.env"}), Protection: ProtectionNoAccess},
			{ID: "empty", Name: "Empty", Patterns: nil, Protection: ProtectionNoAccess},
			{ID: "active", Name: "Active", Patterns: patternList([]string{"*.env"}), Protection: ProtectionReadOnly},
		})
		ids := make([]string, len(policies))
		for i, policy := range policies {
			ids[i] = policy.ID
		}
		if !sameStrings(ids, []string{"active"}) {
			t.Fatalf("ids = %q", ids)
		}
	})
}

func TestGuardrailsCreatePolicyRules(t *testing.T) {
	cwd := "/repo"

	tw(t, grRulesFile, "matches protected files and returns policy metadata", func(t *testing.T) {
		// A real directory, since onlyIfExists stats the path.
		repo := slashOf(t.TempDir())
		withFiles(t, repo, "/.env")
		rule := singlePolicyRule(t, repo, policyRule("secrets", []string{".env"}, ProtectionNoAccess, nil))
		got := rule.Check(Action{Kind: "file", Path: repo + "/.env"})
		if got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
		meta, ok := got.Metadata.(PolicyMeta)
		if !ok || meta.RuleID != "secrets" || meta.Protection != ProtectionNoAccess || meta.Path != ".env" {
			t.Fatalf("metadata = %#v", got.Metadata)
		}
	})

	tw(t, grRulesFile, "passes allowed patterns", func(t *testing.T) {
		repo := slashOf(t.TempDir())
		withFiles(t, repo, "/.env.example")
		rule := singlePolicyRule(t, repo, policyRule("secrets", []string{".env*"}, ProtectionNoAccess, func(rule *PolicyRule) {
			rule.AllowedPatterns = patternList([]string{".env.example"})
		}))
		if got := rule.Check(Action{Kind: "file", Path: repo + "/.env.example"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, grRulesFile, "passes missing files when onlyIfExists is true", func(t *testing.T) {
		rule := singlePolicyRule(t, cwd, policyRule("secrets", []string{".env"}, ProtectionNoAccess, nil))
		if got := rule.Check(Action{Kind: "file", Path: "/repo/.env"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, grRulesFile, "matches missing files when onlyIfExists is false", func(t *testing.T) {
		no := false
		rule := singlePolicyRule(t, cwd, policyRule("secrets", []string{".env"}, ProtectionNoAccess, func(rule *PolicyRule) {
			rule.OnlyIfExists = &no
		}))
		if got := rule.Check(Action{Kind: "file", Path: "/repo/.env"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})
}

func TestGuardrailsRespectCwd(t *testing.T) {
	home := "/home/dev"
	cwd := home + "/work/app"
	withHome(t, home)

	no := false
	treeRule := func(respectCwd *bool) Rule {
		rule := PolicyRule{
			ID:           "ro-tree",
			Patterns:     patternList([]string{"~/work", "~/work/**"}),
			Protection:   ProtectionReadOnly,
			OnlyIfExists: &no,
			RespectCwd:   respectCwd,
		}
		return singlePolicyRule(t, cwd, rule)
	}

	tw(t, grRulesFile, "does not match ~/ -spelled paths inside the cwd by default", func(t *testing.T) {
		if got := treeRule(nil).Check(Action{Kind: "file", Path: "~/work/app/foo.txt"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, grRulesFile, "still matches ~/ -spelled paths outside the cwd", func(t *testing.T) {
		if got := treeRule(nil).Check(Action{Kind: "file", Path: "~/work/other/foo.txt"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, grRulesFile, "enforces anchored patterns inside the cwd when respectCwd is false", func(t *testing.T) {
		if got := treeRule(&no).Check(Action{Kind: "file", Path: "~/work/app/foo.txt"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, grRulesFile, "matches /-anchored patterns against tilde-spelled under-$HOME targets outside the cwd", func(t *testing.T) {
		rule := singlePolicyRule(t, cwd, PolicyRule{
			ID:           "confidential",
			Patterns:     patternList([]string{"/home/dev/confidential/**"}),
			Protection:   ProtectionNoAccess,
			OnlyIfExists: &no,
		})
		if got := rule.Check(Action{Kind: "file", Path: "~/confidential/key.pem"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, grRulesFile, "passes when an allowed pattern matches an alternate spelling", func(t *testing.T) {
		rule := singlePolicyRule(t, cwd, PolicyRule{
			ID:              "ro-tree-allowed",
			Patterns:        patternList([]string{"/home/dev/work/**"}),
			AllowedPatterns: patternList([]string{"~/work/app/public.txt"}),
			Protection:      ProtectionReadOnly,
			OnlyIfExists:    &no,
			RespectCwd:      &no,
		})
		if got := rule.Check(Action{Kind: "file", Path: "public.txt"}); got.Kind != "pass" {
			t.Fatalf("result = %+v, want pass", got)
		}
	})

	tw(t, grRulesFile, "extracts and blocks bash operands spelling an anchored target cwd-relatively", func(t *testing.T) {
		piHome := home + "/.pi"
		policies := CompilePolicies([]PolicyRule{{
			ID:           "auth",
			Patterns:     patternList([]string{"~/.pi/agent/auth.json"}),
			Protection:   ProtectionNoAccess,
			RespectCwd:   &no,
			OnlyIfExists: &no,
		}})
		targets := ExtractTargets("bash", map[string]any{"command": "cat agent/auth.json"}, piHome, policies, TargetsOptions{})
		if len(targets) != 1 || targets[0].Path != "agent/auth.json" || targets[0].Unresolved {
			t.Fatalf("targets = %+v", targets)
		}
		rule := CreatePolicyRules(policies, piHome)[0]
		got := rule.Check(Action{Kind: "file", Path: "agent/auth.json"})
		if got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
		if meta := got.Metadata.(PolicyMeta); meta.RuleID != "auth" {
			t.Fatalf("metadata = %+v", meta)
		}
	})

	tw(t, grRulesFile, "enforces anchored patterns for cwd-relative spellings of in-cwd targets when respectCwd is false", func(t *testing.T) {
		if got := treeRule(&no).Check(Action{Kind: "file", Path: "foo.txt"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, grRulesFile, "enforces anchored patterns for absolute spellings of in-cwd targets when respectCwd is false", func(t *testing.T) {
		if got := treeRule(&no).Check(Action{Kind: "file", Path: cwd + "/foo.txt"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, grRulesFile, "enforces anchored patterns when the session cwd is $HOME itself", func(t *testing.T) {
		rule := singlePolicyRule(t, home, PolicyRule{
			ID:           "ro-tree",
			Patterns:     patternList([]string{"~/work", "~/work/**"}),
			Protection:   ProtectionReadOnly,
			OnlyIfExists: &no,
			RespectCwd:   &no,
		})
		if got := rule.Check(Action{Kind: "file", Path: "work/app/foo.txt"}); got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})

	tw(t, grRulesFile, "still matches basename and regex patterns inside the cwd", func(t *testing.T) {
		rule := singlePolicyRule(t, cwd, PolicyRule{
			ID: "secrets-in-cwd",
			Patterns: []PatternConfig{
				{Pattern: "~/work/**"},
				{Pattern: ".env"},
				{Pattern: `\.pem$`, Regex: true},
			},
			Protection:   ProtectionReadOnly,
			OnlyIfExists: &no,
		})
		if got := rule.Check(Action{Kind: "file", Path: ".env"}); got.Kind != "match" {
			t.Fatalf(".env = %+v, want match", got)
		}
		if got := rule.Check(Action{Kind: "file", Path: "certs/server.pem"}); got.Kind != "match" {
			t.Fatalf("certs/server.pem = %+v, want match", got)
		}
	})
}

func TestGuardrailsUnresolvedTargets(t *testing.T) {
	tw(t, grRulesFile, "matches unresolvable ($VAR) paths even with onlyIfExists true", func(t *testing.T) {
		// A path like `$SC/.env` can't be stat()'d, so onlyIfExists must not
		// prove it does not exist — the escape hatch that let `head "$SC/.env"`
		// through.
		rule := singlePolicyRule(t, "/repo", policyRule("secrets", []string{".env"}, ProtectionNoAccess, nil))
		got := rule.Check(Action{Kind: "file", Path: "$SC/.env", Unresolved: true})
		if got.Kind != "match" {
			t.Fatalf("result = %+v, want match", got)
		}
	})
}
