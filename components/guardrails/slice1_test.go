package guardrails

import "testing"

// Twins for src/core/paths/path.test.ts and src/shared/matching.test.ts.
//
// `pigeq twins list` records only literal it("...") titles, so the tw calls
// below are exactly the ledger's entries. The upstream files are mostly
// it.each tables whose titles carry $desc placeholders; those parametrized rows
// are ported as the ordinary table tests beneath them, with the same inputs and
// expectations. `pigeq twins check --files src/core/paths/path,src/shared/matching`
// counts only the tw calls, as the harness intends.

func TestMatchingTwins(t *testing.T) {
	tw(t, "src/shared/matching", "matches basename when the pattern has no slash", func(t *testing.T) {
		p := compileFilePattern(PatternConfig{Pattern: ".env"})
		if !p.Test(".env") || !p.Test("config/.env") {
			t.Fatal("want match")
		}
		if p.Test("config/.env.local") {
			t.Fatal("want no match")
		}
	})
	tw(t, "src/shared/matching", "matches full normalized paths when the pattern has a slash", func(t *testing.T) {
		p := compileFilePattern(PatternConfig{Pattern: "config/*.env"})
		if !p.Test("config/app.env") || !p.Test("./config//app.env") {
			t.Fatal("want match")
		}
		if p.Test("nested/config/app.env") {
			t.Fatal("want no match")
		}
	})
	tw(t, "src/shared/matching", "uses case-insensitive regex matching for file patterns", func(t *testing.T) {
		p := compileFilePattern(PatternConfig{Pattern: `SECRET\.TXT$`, Regex: true})
		if !p.Test("docs/secret.txt") {
			t.Fatal("want match")
		}
		if p.Test("docs/public.txt") {
			t.Fatal("want no match")
		}
	})
	tw(t, "src/shared/matching", "returns a non-matching pattern for invalid regex", func(t *testing.T) {
		if compileFilePattern(PatternConfig{Pattern: "[", Regex: true}).Test("anything") {
			t.Fatal("want no match")
		}
	})
	tw(t, "src/shared/matching", "uses substring matching by default", func(t *testing.T) {
		p := compileCommandPattern(PatternConfig{Pattern: "deploy production"})
		if !p.Test("please deploy production now") {
			t.Fatal("want match")
		}
		if p.Test("deploy staging") {
			t.Fatal("want no match")
		}
	})
	tw(t, "src/shared/matching", "uses regex matching when requested", func(t *testing.T) {
		p := compileCommandPattern(PatternConfig{Pattern: `terraform\s+apply`, Regex: true})
		if !p.Test("terraform apply -auto-approve") {
			t.Fatal("want match")
		}
		if p.Test("terraform plan") {
			t.Fatal("want no match")
		}
	})
	// Upstream has a second it("returns a non-matching pattern for invalid
	// regex") under compileCommandPattern; same title, so it is one twin here
	// and asserted for both contexts.
	tw(t, "src/shared/matching", "returns a non-matching pattern for invalid regex", func(t *testing.T) {
		if compileCommandPattern(PatternConfig{Pattern: "[", Regex: true}).Test("anything") {
			t.Fatal("want no match")
		}
	})

	tw(t, "src/core/paths/path", "treats awk-looking regex text as path-like without command context", func(t *testing.T) {
		if !maybePathLike("/aaa/{flag=1} flag{print}") {
			t.Fatal("want true")
		}
	})
}

// TestNormalizeFilePath ports the it.each table of normalizeFilePath.
func TestNormalizeFilePath(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"./src//file.ts", "src/file.ts"},
		{`src\file.ts`, "src/file.ts"},
		{`./foo\bar//baz`, "foo/bar/baz"},
	} {
		if got := normalizeFilePath(c.in); got != c.want {
			t.Fatalf("normalizeFilePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestExpandHomePath ports the it.each table of expandHomePath.
func TestExpandHomePath(t *testing.T) {
	home := homeDir()
	for _, c := range []struct{ in, want string }{
		{"~", home},
		{"~/foo", home + "/foo"},
		{`~\foo`, home + "/foo"},
		{"/absolute/path", "/absolute/path"},
		{"relative/path", "relative/path"},
		{"", ""},
	} {
		if got := expandHomePath(c.in); got != c.want {
			t.Fatalf("expandHomePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestResolveFromCwd ports the it.each table of resolveFromCwd.
func TestResolveFromCwd(t *testing.T) {
	home := homeDir()
	for _, c := range []struct{ in, want string }{
		{"sub/file", "/some/cwd/sub/file"},
		{"/etc/hosts", "/etc/hosts"},
		{"~/foo", home + "/foo"},
		{".", "/some/cwd"},
	} {
		if got := resolveFromCwd(c.in, "/some/cwd"); got != c.want {
			t.Fatalf("resolveFromCwd(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestIsWithinBoundary ports the it.each table of isWithinBoundary.
func TestIsWithinBoundary(t *testing.T) {
	for _, c := range []struct {
		target, root string
		want         bool
	}{
		{"/foo/bar", "/foo/bar", true},
		{"/foo/bar/baz", "/foo/bar", true},
		{"/foo/bar/baz/qux", "/foo/bar", true},
		{"/foo", "/foo/bar", false},
		{"/foo/other", "/foo/bar", false},
		{"/foo/barbaz", "/foo/bar", false}, // string prefix, not a child
		{"/tmp", "/home/user", false},
	} {
		if got := isWithinBoundary(c.target, c.root); got != c.want {
			t.Fatalf("isWithinBoundary(%q, %q) = %v, want %v", c.target, c.root, got, c.want)
		}
	}
}

// TestNormalizeForDisplay ports the it.each table of normalizeForDisplay.
func TestNormalizeForDisplay(t *testing.T) {
	home := homeDir()
	for _, c := range []struct{ in, want string }{
		{"/work/project", "."},
		{"/work/project/src/file.ts", "src/file.ts"},
		{home + "/config/file", "~/config/file"},
		{"/etc/hosts", "/etc/hosts"},
		{home, "~"},
	} {
		if got := normalizeForDisplay(c.in, "/work/project"); got != c.want {
			t.Fatalf("normalizeForDisplay(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestToStorageGrant ports the it.each table of toStorageGrant.
func TestToStorageGrant(t *testing.T) {
	home := homeDir()
	for _, c := range []struct {
		in   string
		dir  bool
		want AllowedPath
	}{
		{home + "/code/file.ts", false, AllowedPath{KindFile, "~/code/file.ts"}},
		{home + "/code", true, AllowedPath{KindDirectory, "~/code"}},
		{"/etc/hosts", false, AllowedPath{KindFile, "/etc/hosts"}},
		{"/etc", true, AllowedPath{KindDirectory, "/etc"}},
		{"/etc/hosts/", false, AllowedPath{KindFile, "/etc/hosts"}},
		{`C:\Users\foo`, false, AllowedPath{KindFile, "C:/Users/foo"}},
		{home, true, AllowedPath{KindDirectory, "~"}},
	} {
		if got := toStorageGrant(c.in, c.dir); got != c.want {
			t.Fatalf("toStorageGrant(%q, %v) = %+v, want %+v", c.in, c.dir, got, c.want)
		}
	}
}

// TestMaybePathLike ports the it.each table of maybePathLike.
func TestMaybePathLike(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"/etc/hosts", true},
		{"src/index.ts", true},
		{"./foo", true},
		{"../bar", true},
		{`foo\bar`, true},
		{`C:\tmp`, true},
		{"C:/tmp", true},
		{"~/code", true},
		{"application/json", true},   // MIME type: safe false positive
		{"/abc/{2,3}", true},         // regex with braces: safe false positive
		{"", false},
		{"rm", false},
		{"--force", false},
		{"-rf", false},
		{"build", false},
		{"~", false},
		{"3.14", false},
		{"example.com", false},
		{"README.md", false},
		{".env", false},
	} {
		if got := maybePathLike(c.in); got != c.want {
			t.Fatalf("maybePathLike(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}
