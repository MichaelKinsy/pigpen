package guardrails

import "testing"

// Twins for src/core/paths/plausibility.test.ts. The it.each tables (whose
// titles are not in the ledger) follow as ordinary table tests.

func TestPlausibilityTwins(t *testing.T) {
	tw(t, "src/core/paths/plausibility", "returns the wrapper when nothing follows it", func(t *testing.T) {
		if got := effectiveCommandName("sudo", nil); got != "sudo" {
			t.Fatalf("got %q", got)
		}
	})
	tw(t, "src/core/paths/plausibility", "returns undefined for a missing command", func(t *testing.T) {
		if got := effectiveCommandName("", nil); got != "" {
			t.Fatalf("got %q, want the empty command", got)
		}
	})
	tw(t, "src/core/paths/plausibility", "accepts a path that exists", func(t *testing.T) {
		if isImplausibleLocalPath("/etc/passwd", existsIn("/etc/passwd")) {
			t.Fatal("want plausible")
		}
	})
	tw(t, "src/core/paths/plausibility", "accepts a missing file whose parent exists", func(t *testing.T) {
		if isImplausibleLocalPath("/tmp/new.txt", existsIn("/tmp")) {
			t.Fatal("want plausible")
		}
	})
	tw(t, "src/core/paths/plausibility", "rejects a missing path whose parent is also missing", func(t *testing.T) {
		if !isImplausibleLocalPath("/websites/apisix", existsIn("/")) {
			t.Fatal("want implausible")
		}
	})
	tw(t, "src/core/paths/plausibility", "accepts a missing top-level entry, since the root always exists", func(t *testing.T) {
		if isImplausibleLocalPath("/exfil", existsIn()) {
			t.Fatal("want plausible: rm -rf /nope must stay visible")
		}
	})
	tw(t, "src/core/paths/plausibility", "never rejects the filesystem root", func(t *testing.T) {
		if isImplausibleLocalPath("/", existsIn()) {
			t.Fatal("want plausible")
		}
	})
}

func existsIn(paths ...string) func(string) bool {
	return func(p string) bool {
		for _, s := range paths {
			if s == p {
				return true
			}
		}
		return false
	}
}

// TestHasNonPathShape ports the two it.each tables of hasNonPathShape.
func TestHasNonPathShape(t *testing.T) {
	for _, token := range []string{
		"https://example.com/a/b",
		"http://localhost:3000/api",
		"s3://bucket/key",
		"file://localhost/etc/passwd",
		"deploy@host:/etc/passwd",
		"git@github.com:aliou/pi-guardrails.git",
		"./...",
		"./pkg/...",
		"github.com/user/repo/...",
	} {
		if !hasNonPathShape(token) {
			t.Fatalf("hasNonPathShape(%q) = false, want true", token)
		}
	}
	for _, token := range []string{
		"/etc/passwd",
		"~/.ssh/id_rsa",
		"./src/index.ts",
		"../sibling/file.txt",
		"/tmp/a:b",
		"/var/log/app.log",
		`C:\Users\me\file.txt`,
		"/websites/apisix_apache_apisix",
	} {
		if hasNonPathShape(token) {
			t.Fatalf("hasNonPathShape(%q) = true, want false", token)
		}
	}
}

// TestEffectiveCommandName ports its it.each table.
func TestEffectiveCommandName(t *testing.T) {
	for _, c := range []struct {
		command string
		args    []string
		want    string
	}{
		{"sudo", []string{"mkdir", "-p", "/x"}, "mkdir"},
		{"env", []string{"FOO=1", "mkdir", "/x"}, "mkdir"},
		{"xargs", []string{"mkdir", "-p"}, "mkdir"},
		{"npx", []string{"mkdir", "-p", "/x"}, "mkdir"},
		{"npx", []string{"ctx7@latest", "docs", "/websites/apisix"}, "ctx7"},
		{"pnpm", []string{"dlx", "shx", "mkdir"}, "mkdir"},
		{"yarn", []string{"dlx", "ctx7", "docs"}, "ctx7"},
		{"sudo", []string{"npx", "ctx7@latest", "docs"}, "ctx7"},
		{"mkdir", []string{"-p", "/x"}, "mkdir"},
		{"/usr/bin/mkdir", []string{"-p", "/x"}, "mkdir"},
		{"cat", []string{"/etc/passwd"}, "cat"},
	} {
		if got := effectiveCommandName(c.command, c.args); got != c.want {
			t.Fatalf("effectiveCommandName(%q, %q) = %q, want %q", c.command, c.args, got, c.want)
		}
	}
}

// TestCreatesPaths ports both it.each tables of createsPaths.
func TestCreatesPaths(t *testing.T) {
	for _, command := range []string{"mkdir", "install", "rsync", "tar", "git", "/usr/bin/mkdir", "MKDIR"} {
		if !createsPaths(command) {
			t.Fatalf("createsPaths(%q) = false, want true", command)
		}
	}
	for _, command := range []string{"cat", "ctx7", "go", "grep", ""} {
		if createsPaths(command) {
			t.Fatalf("createsPaths(%q) = true, want false", command)
		}
	}
}

// TestCommandCreatesPaths ports both it.each tables of commandCreatesPaths.
func TestCommandCreatesPaths(t *testing.T) {
	for _, c := range []struct {
		command string
		args    []string
	}{
		{"env", []string{"-C", "/tmp", "mkdir", "-p", "/exfil/data"}},
		{"xargs", []string{"-I", "{}", "mkdir", "-p", "/exfil/data"}},
		{"nice", []string{"-n", "5", "mkdir", "/exfil/data"}},
		{"strace", []string{"mkdir", "-p", "/exfil/data"}},
		{"pnpm", []string{"exec", "--filter=foo", "mkdir", "/exfil/data"}},
		{"sudo", []string{"/bin/mkdir", "-p", "/exfil/data"}},
	} {
		if !commandCreatesPaths(c.command, c.args) {
			t.Fatalf("commandCreatesPaths(%q, %q) = false, want true", c.command, c.args)
		}
	}
	for _, c := range []struct {
		command string
		args    []string
	}{
		{"ctx7", []string{"docs", "/websites/apisix"}},
		{"ctx7", []string{"docs", "/websites/tar"}}, // a path whose basename is a command
		{"gh", []string{"pr", "view", "12"}},
		{"cat", []string{"/etc/passwd"}},
	} {
		if commandCreatesPaths(c.command, c.args) {
			t.Fatalf("commandCreatesPaths(%q, %q) = true, want false", c.command, c.args)
		}
	}
}
