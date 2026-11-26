package guardrails

import "testing"

// Twins for src/core/paths/access.test.ts.

func TestIsProcessDevicePathTwins(t *testing.T) {
	for _, p := range []string{"/dev/stdin", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/fd/0", "/dev/fd/1", "/dev/fd/2"} {
		if !isProcessDevicePath(p) {
			t.Fatalf("isProcessDevicePath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"/dev/fd/3", "/dev/null", "/dev/urandom", "/dev/tty/child"} {
		if isProcessDevicePath(p) {
			t.Fatalf("isProcessDevicePath(%q) = true, want false", p)
		}
	}
}

func TestIsPathAllowedTwins(t *testing.T) {
	file := []AllowedPath{{Kind: KindFile, Path: "/foo/bar"}}
	dir := []AllowedPath{{Kind: KindDirectory, Path: "/foo/bar"}}
	mixed := []AllowedPath{
		{Kind: KindFile, Path: "/foo/file.ts"},
		{Kind: KindDirectory, Path: "/bar"},
	}

	tw(t, "src/core/paths/access", "returns false", func(t *testing.T) {
		if isPathAllowed("/foo/bar", nil) {
			t.Fatal("want false")
		}
	})
	tw(t, "src/core/paths/access", "returns true if any entry matches", func(t *testing.T) {
		if !isPathAllowed("/b", []AllowedPath{{Kind: KindFile, Path: "/a"}, {Kind: KindFile, Path: "/b"}}) {
			t.Fatal("want true")
		}
	})

	for _, c := range []struct {
		path string
		want bool
	}{
		{"/foo/bar", true},
		{"/foo/other", false},
		{"/foo", false},
	} {
		if got := isPathAllowed(c.path, file); got != c.want {
			t.Fatalf("file grant %q: got %v want %v", c.path, got, c.want)
		}
	}
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/foo/bar", true},
		{"/foo/bar/baz", true},
		{"/foo/bar/baz/qux", true},
		{"/foo/barbaz", false},
	} {
		if got := isPathAllowed(c.path, dir); got != c.want {
			t.Fatalf("directory grant %q: got %v want %v", c.path, got, c.want)
		}
	}
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/foo/file.ts", true},
		{"/bar/anything", true},
		{"/foo/other.ts", false},
		{"/baz", false},
	} {
		if got := isPathAllowed(c.path, mixed); got != c.want {
			t.Fatalf("mixed grants %q: got %v want %v", c.path, got, c.want)
		}
	}
}

func TestCheckPathAccessTwins(t *testing.T) {
	const cwd = "/work/project"
	base := func(mode string, allowed []AllowedPath, hasUI bool) PathAccessState {
		return PathAccessState{Cwd: cwd, Mode: mode, AllowedPaths: allowed, HasUI: hasUI}
	}

	tw(t, "src/core/paths/access", "always returns allow, even for paths outside cwd and without UI", func(t *testing.T) {
		state := base("allow", nil, false)
		if got := checkPathAccess("/etc/hosts", "/etc/hosts", state).Kind; got != "allow" {
			t.Fatalf("got %q", got)
		}
		if got := checkPathAccess("/work/project/src", "src", state).Kind; got != "allow" {
			t.Fatalf("got %q", got)
		}
	})
	for _, mode := range []string{"block", "ask"} {
		if got := checkPathAccess("/work/project/src/file", "src/file", base(mode, nil, true)).Kind; got != "allow" {
			t.Fatalf("%s mode inside cwd: got %q", mode, got)
		}
	}
	tw(t, "src/core/paths/access", "returns allow when path equals cwd", func(t *testing.T) {
		if got := checkPathAccess(cwd, ".", base("ask", nil, true)).Kind; got != "allow" {
			t.Fatalf("got %q", got)
		}
	})
	tw(t, "src/core/paths/access", "returns deny with the displayPath in the reason", func(t *testing.T) {
		d := checkPathAccess("/etc/hosts", "/etc/hosts", base("block", nil, true))
		if d.Kind != "deny" {
			t.Fatalf("kind = %q", d.Kind)
		}
		if !contains(d.Reason, "/etc/hosts") {
			t.Fatalf("reason %q lacks the display path", d.Reason)
		}
	})
	tw(t, "src/core/paths/access", "returns allow when the path is in allowedPaths", func(t *testing.T) {
		state := base("block", []AllowedPath{{Kind: KindFile, Path: "/etc/hosts"}}, true)
		if got := checkPathAccess("/etc/hosts", "/etc/hosts", state).Kind; got != "allow" {
			t.Fatalf("got %q", got)
		}
	})
	tw(t, "src/core/paths/access", "returns ask with displayPath when UI is available", func(t *testing.T) {
		d := checkPathAccess("/etc/hosts", "/etc/hosts", base("ask", nil, true))
		if d.Kind != "ask" || d.DisplayPath != "/etc/hosts" || d.AbsolutePath != "/etc/hosts" {
			t.Fatalf("got %+v", d)
		}
	})
	tw(t, "src/core/paths/access", "returns deny with a 'no UI' reason when UI is unavailable", func(t *testing.T) {
		d := checkPathAccess("/etc/hosts", "/etc/hosts", base("ask", nil, false))
		if d.Kind != "deny" || !contains(d.Reason, "no UI") {
			t.Fatalf("got %+v", d)
		}
	})
	tw(t, "src/core/paths/access", "returns allow when the path is in allowedPaths (no prompt)", func(t *testing.T) {
		state := base("ask", []AllowedPath{{Kind: KindFile, Path: "/etc/hosts"}}, true)
		if got := checkPathAccess("/etc/hosts", "/etc/hosts", state).Kind; got != "allow" {
			t.Fatalf("got %q", got)
		}
	})
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || indexOf(haystack, needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
