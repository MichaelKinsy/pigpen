package guardrails

import (
	"strings"
	"testing"
)

func policyFor(pattern, protection string) []CompiledPolicy {
	return CompilePolicies([]PolicyRule{{
		ID:         "secret-files",
		Patterns:   patternList([]string{pattern}),
		Protection: protection,
	}})
}

func targetsFor(command string, cwd string, policies []CompiledPolicy) []ExtractedTarget {
	return ExtractTargets("bash", map[string]any{"command": command}, cwd, policies, TargetsOptions{})
}

func targetStrings(targets []ExtractedTarget) []string {
	out := make([]string, len(targets))
	for i, target := range targets {
		out[i] = target.Path
		if target.Unresolved {
			out[i] += " (unresolved)"
		}
	}
	return out
}

func TestGuardrailsTargets(t *testing.T) {
	envPolicies := func() []CompiledPolicy { return policyFor(".env", ProtectionNoAccess) }

	t.Run("extracts the inner file access in %j", func(t *testing.T) {
		commands := []string{
			`echo "$(cat .env)"`,
			"echo `cat .env`",
			"cat <(cat .env)",
			"echo ok > >(cat .env)",
			`echo "$(echo "$(cat .env)")"`,
			`echo "$(echo hi > .env)"`,
			`echo ok <<< "$(cat .env)"`,
			`{ echo ok; } > "$(cat .env)"`,
			"value=$(cat .env)",
			"export value=$(cat .env)",
			`ssh host "$(cat .env)"`,
		}
		for _, command := range commands {
			got := targetStrings(targetsFor(command, "/repo", envPolicies()))
			if !sameStrings(got, []string{".env"}) {
				t.Fatalf("%q: targets = %q", command, got)
			}
		}
	})

	t.Run("does not turn non-file text into a target in %j", func(t *testing.T) {
		commands := []string{
			`echo "$(echo .env)"`,
			`echo "$(printf %s .env)"`,
			`echo "$(tr .env x)"`,
			"echo '$(cat .env)'",
			"cat <<'EOF'\n$(cat .env)\nEOF\n",
			"cat <<$(cat .env)\nbody\n$(cat .env)\n",
		}
		for _, command := range commands {
			got := targetStrings(targetsFor(command, "/repo", envPolicies()))
			if len(got) != 0 {
				t.Fatalf("%q: targets = %q, want none", command, got)
			}
		}
	})

	tw(t, grTargetsFile, "returns direct file tool targets", func(t *testing.T) {
		got := ExtractTargets("read", map[string]any{"path": "config/locked.json"}, "/repo", nil, TargetsOptions{})
		if len(got) != 1 || got[0].Path != "config/locked.json" || got[0].Unresolved {
			t.Fatalf("targets = %+v", got)
		}
	})

	tw(t, grTargetsFile, "extracts only bash targets matching configured policies", func(t *testing.T) {
		cwd := "/repo"
		policies := CompilePolicies([]PolicyRule{{
			ID:         "locked",
			Name:       "Locked",
			Patterns:   patternList([]string{"config/locked.json"}),
			Protection: ProtectionReadOnly,
		}})
		got := targetStrings(targetsFor("cat README.md config/locked.json", cwd, policies))
		if !sameStrings(got, []string{"config/locked.json"}) {
			t.Fatalf("targets = %q", got)
		}
	})

	tw(t, grTargetsFile, "flags bash targets built from shell variables as unresolved", func(t *testing.T) {
		// `head "$SC/.env"` — the `.env` basename still matches the policy even
		// though the leading segment is an unexpanded `$SC`.
		got := targetsFor(`head -c 60 "$SC/.env"`, "/repo", envPolicies())
		if len(got) != 1 || got[0].Path != "$SC/.env" || !got[0].Unresolved {
			t.Fatalf("targets = %+v", got)
		}
	})

	tw(t, grTargetsFile, "ignores assignment words and still flags a later command's variable path", func(t *testing.T) {
		got := targetsFor(`SC="/srv/project"; head -c 60 "$SC/.env"`, "/repo", envPolicies())
		if len(got) != 1 || got[0].Path != "$SC/.env" || !got[0].Unresolved {
			t.Fatalf("targets = %+v", got)
		}
	})

	tw(t, grTargetsFile, "treats literal bash targets as resolved", func(t *testing.T) {
		got := targetsFor("head -c 60 .env", "/repo", envPolicies())
		if len(got) != 1 || got[0].Path != ".env" || got[0].Unresolved {
			t.Fatalf("targets = %+v", got)
		}
	})

	tw(t, grTargetsFile, "extracts redirect targets attached to compound commands", func(t *testing.T) {
		for _, command := range []string{
			"{ echo hi; } > .env",
			"( echo hi ) > .env",
			"if true; then echo hi; fi > .env",
		} {
			got := targetStrings(targetsFor(command, "/repo", envPolicies()))
			if !sameStrings(got, []string{".env"}) {
				t.Fatalf("%q: targets = %q", command, got)
			}
		}
	})

	tw(t, grTargetsFile, "extracts file targets from >& redirects", func(t *testing.T) {
		got := targetStrings(targetsFor("printf OK >& .env", "/repo", envPolicies()))
		if !sameStrings(got, []string{".env"}) {
			t.Fatalf("targets = %q", got)
		}
	})

	tw(t, grTargetsFile, "does not extract file-descriptor duplication targets", func(t *testing.T) {
		for _, command := range []string{
			"echo hi 2>&1",
			"echo hi 1>&2",
			"echo hi 3>&-",
			"cat .env 3<&0",
		} {
			got := targetStrings(targetsFor(command, "/repo", envPolicies()))
			want := []string{}
			if strings.HasPrefix(command, "cat") {
				want = []string{".env"}
			}
			if !sameStrings(got, want) {
				t.Fatalf("%q: targets = %q, want %q", command, got, want)
			}
		}
	})

	tw(t, grTargetsFile, "does not treat a printf argument as a file target", func(t *testing.T) {
		got := targetStrings(targetsFor(`printf '%s\n' '.env'`, "/repo", envPolicies()))
		if len(got) != 0 {
			t.Fatalf("targets = %q, want none", got)
		}
	})

	tw(t, grTargetsFile, "does not treat an echoed string as a file target", func(t *testing.T) {
		got := targetStrings(targetsFor("echo .env | wc -c", "/repo", envPolicies()))
		if len(got) != 0 {
			t.Fatalf("targets = %q, want none", got)
		}
	})

	tw(t, grTargetsFile, "still blocks reading .env as a file operand", func(t *testing.T) {
		got := targetStrings(targetsFor("cat .env", "/repo", envPolicies()))
		if !sameStrings(got, []string{".env"}) {
			t.Fatalf("targets = %q", got)
		}
	})

	tw(t, grTargetsFile, "still blocks writing .env through a redirect on a text-only command", func(t *testing.T) {
		got := targetStrings(targetsFor(`printf '%s\n' x > .env`, "/repo", envPolicies()))
		if !sameStrings(got, []string{".env"}) {
			t.Fatalf("targets = %q", got)
		}
	})

	tw(t, grTargetsFile, "does not treat comment text after an operator as file access", func(t *testing.T) {
		// A `#` comment after | continues the pipeline on the next line.
		got := targetStrings(targetsFor("echo ok | # rotate ./rotate-me.yaml\ntrue", "/repo", policyFor("rotate-me.yaml", ProtectionNoAccess)))
		if len(got) != 0 {
			t.Fatalf("targets = %q, want none", got)
		}
	})

	tw(t, grTargetsFile, "does not treat a heredoc delimiter as a file target", func(t *testing.T) {
		got := targetStrings(targetsFor("cat <<EOF\nbody\nEOF", "/repo", policyFor("EOF", ProtectionNoAccess)))
		if len(got) != 0 {
			t.Fatalf("targets = %q, want none", got)
		}
	})

	tw(t, grTargetsFile, "still matches a redirect target alongside a heredoc", func(t *testing.T) {
		got := targetStrings(targetsFor("cat > out.txt <<EOF\nbody\nEOF", "/repo", policyFor("out.txt", ProtectionNoAccess)))
		if !sameStrings(got, []string{"out.txt"}) {
			t.Fatalf("targets = %q", got)
		}
	})
}
