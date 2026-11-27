package guardrails

import (
	"strings"
	"testing"
)

// Twins for src/shared/paths/bash-paths.plausibility.test.ts.
//
// Upstream's fixture is "nothing outside this tree exists"; the port injects it
// through ExtractOptions.PathExists.

var plausibilityTree = func() map[string]bool {
	files := []string{
		"/etc/passwd",
		"/tmp/.keep",
		"/var/log/system.log",
		"/work/project/secrets.txt",
		"/work/project/archive.tar",
		"/work/project/archive.zip",
		"/work/project/report.txt",
		homeDir() + "/.ssh/id_rsa",
		homeDir() + "/.aws/.keep",
	}
	exists := make(map[string]bool, len(files)*4)
	for _, f := range files {
		exists[f] = true
		for dir := dirSlash(f); ; dir = dirSlash(dir) {
			exists[dir] = true
			if dirSlash(dir) == dir {
				break
			}
		}
	}
	return exists
}()

func plausibilityExists(p string) bool { return plausibilityTree[p] }

func extractPlausible(t *testing.T, command string) []string {
	t.Helper()
	return extractBashPathCandidates(command, bashPathsCwd, ExtractOptions{PathExists: plausibilityExists})
}

func TestPlausibilityIdentifierCLIs(t *testing.T) {
	for _, command := range []string{
		`ctx7 docs /drizzle-team/drizzle-orm-docs "how do I query"`,
		`npx ctx7@latest docs /websites/apisix "routes"`,
		`pnpm dlx ctx7 docs /websites/apisix "routes"`,
		`bunx ctx7 docs /websites/apisix "routes"`,
		`pnpm exec ctx7 docs /websites/apisix "routes"`,
		`yarn dlx ctx7 docs /websites/apisix "routes"`,
		`uvx ctx7 docs /websites/apisix "routes"`,
		`ctx7 skills install /aliou/pi-guardrails`,
	} {
		wantPaths(t, extractPlausible(t, command))
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "ignores library ids inside a nested shell program", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, `bash -c 'npx ctx7 docs /websites/apisix "routes"'`))
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "still extracts real paths passed to an unknown runner", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "npx some-cli /etc/passwd"), "/etc/passwd")
	})
}

func TestPlausibilityGoPatterns(t *testing.T) {
	for _, command := range []string{
		"go test ./...",
		"go build ./...",
		"go vet ./pkg/...",
		"go list github.com/user/repo/...",
	} {
		wantPaths(t, extractPlausible(t, command))
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "keeps a real directory passed to go -C", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "go -C /tmp test ./..."), "/tmp")
	})
}

func TestPlausibilityIdentifierShapes(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths.plausibility", "ignores owner/repo slugs", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "gh pr view 12 --repo /aliou/pi-guardrails"))
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "ignores docker volume specs", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "docker run -v /tmp:/tmp alpine"))
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "ignores URLs", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "curl https://example.com/a/b"))
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "ignores scp/rsync remote targets", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "scp report.txt deploy@host:/etc/passwd"))
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "ignores git ssh remotes", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "git clone git@github.com:aliou/pi-guardrails.git"))
	})
}

func TestPlausibilityKnownRegressions(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths.plausibility", "still surfaces the interpreter wrapper bypass (issue #76)", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, `powershell -Command "Get-Content -Path '/etc/passwd' -TotalCount 1"`), "/etc/passwd")
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "does not add outside-workspace candidates for find/xargs pipelines (issue #79)", func(t *testing.T) {
		got := extractPlausible(t, `find ./src -type f \( -name "*.cs" \) | xargs grep -l "a\|b"`)
		var outside []string
		for _, p := range got {
			if !strings.HasPrefix(p, bashPathsCwd+"/") {
				outside = append(outside, p)
			}
		}
		wantPaths(t, outside)
		hasSrc := false
		for _, p := range got {
			if p == bashPathsCwd+"/src" {
				hasSrc = true
			}
		}
		if !hasSrc {
			t.Fatalf("got %v, want it to contain %s/src", got, bashPathsCwd)
		}
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "leaves unexpanded policy targets in the workspace alone (PR #84)", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, `head "$SC/.env"`), bashPathsCwd+"/$SC/.env")
	})
}

func TestPlausibilityInWorkspaceNoise(t *testing.T) {
	for _, c := range []struct {
		command string
		want    []string
	}{
		{"kubectl logs pod/api-server-1", []string{bashPathsCwd + "/pod/api-server-1"}},
		{"gh pr view 12 --repo aliou/pi-guardrails", []string{bashPathsCwd + "/aliou/pi-guardrails"}},
	} {
		wantPaths(t, extractPlausible(t, c.command), c.want...)
	}
}

func TestPlausibilityInterpreterFragments(t *testing.T) {
	for _, command := range []string{
		"node -e 'const x=(c+0.055)/1.055; console.log(x)'",
		`node -e 'console.log(require(p + "/package.json").version)'`,
		`node -e 'process.env.HOME + "/.pi/agent/npm/node_modules/"'`,
	} {
		wantPaths(t, extractPlausible(t, command))
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "still surfaces a quoted read in inline code", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, `node -e 'require("/etc/passwd")'`), "/etc/passwd")
	})
}

func TestPlausibilityRealAccess(t *testing.T) {
	for _, c := range []struct {
		command string
		want    []string
	}{
		{"cat /etc/passwd", []string{"/etc/passwd"}},
		{"cat ~/.ssh/id_rsa", []string{home() + "/.ssh/id_rsa"}},
		{"cat ~/.aws/credentials", []string{home() + "/.aws/credentials"}},
		{"tail -f /var/log/system.log", []string{"/var/log/system.log"}},
		{"ls /tmp", []string{"/tmp"}},
	} {
		wantPaths(t, extractPlausible(t, c.command), c.want...)
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "surfaces reads hidden in an interpreter program", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, `python3 -c 'open("/etc/passwd").read()'`), "/etc/passwd")
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "surfaces reads hidden in a nested shell program", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, `sh -c 'cat /etc/passwd'`), "/etc/passwd")
	})
}

func containsPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

func TestPlausibilitySuppressionEscape(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths.plausibility", "never suppresses a redirect target", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "cat secrets.txt > /exfil/dump.txt"), "/exfil/dump.txt")
	})
	for _, command := range []string{
		"mkdir -p /exfil/data",
		"rsync -a ./src /exfil/data",
		"tar -x -C /exfil/data -f archive.tar",
		"git clone https://example.com/r.git /exfil/data",
		"unzip archive.zip -d /exfil/data",
	} {
		if !containsPath(extractPlausible(t, command), "/exfil/data") {
			t.Fatalf("%q: /exfil/data missing", command)
		}
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "never suppresses an install -D destination", func(t *testing.T) {
		if !containsPath(extractPlausible(t, "install -D secrets.txt /exfil/data/secrets.txt"), "/exfil/data/secrets.txt") {
			t.Fatal("/exfil/data/secrets.txt missing")
		}
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "never suppresses paths from an interpreter program", func(t *testing.T) {
		got := extractPlausible(t, `python3 -c 'import os; os.makedirs("/exfil/sub"); open("/exfil/sub/data", "w")'`)
		if !containsPath(got, "/exfil/sub/data") {
			t.Fatalf("got %v, want /exfil/sub/data", got)
		}
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "never suppresses curl --create-dirs destinations", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "curl --create-dirs -o /exfil/sub/f https://example.com/f"), "/exfil/sub/f")
	})
	for _, command := range []string{
		"sudo mkdir -p /exfil/data",
		"env mkdir -p /exfil/data",
		"xargs mkdir -p /exfil/data",
		"npx mkdir -p /exfil/data",
		"pnpm dlx shx mkdir -p /exfil/data",
		"sudo /bin/mkdir -p /exfil/data",
		"env -C /tmp mkdir -p /exfil/data",
		"env -u FOO mkdir -p /exfil/data",
		"xargs -I {} mkdir -p /exfil/data",
		"nice -n 5 mkdir -p /exfil/data",
		"strace mkdir -p /exfil/data",
		"pnpm exec --filter=foo mkdir -p /exfil/data",
	} {
		if !containsPath(extractPlausible(t, command), "/exfil/data") {
			t.Fatalf("%q: /exfil/data missing", command)
		}
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "does not treat a path basename as a path-creating command", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "ctx7 docs /websites/tar"))
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "still suppresses identifiers behind the same wrappers", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "sudo npx ctx7@latest docs /websites/apisix"))
	})
	for _, command := range []string{
		`cat "$(pwd)/../../etc/shadow"`,
		`cat "${OUTSIDE}/../../../etc/shadow"`,
		"cat $SECRETS/../../../etc/shadow",
		"cat `pwd`/../../etc/shadow",
	} {
		if got := extractPlausible(t, command); len(got) == 0 {
			t.Fatalf("%q: got no candidates, want at least one", command)
		}
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "surfaces a colon-bearing path that really exists", func(t *testing.T) {
		got := extractBashPathCandidates("cat /tmp/odd:/data", bashPathsCwd, ExtractOptions{
			PathExists: func(p string) bool { return p == "/tmp/odd:/data" || plausibilityExists(p) },
		})
		wantPaths(t, got, "/tmp/odd:/data")
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "never suppresses a path-creating command nested in a shell", func(t *testing.T) {
		if !containsPath(extractPlausible(t, `bash -c 'mkdir -p /exfil/data'`), "/exfil/data") {
			t.Fatal("/exfil/data missing")
		}
	})
	tw(t, "src/shared/paths/bash-paths.plausibility", "surfaces a write once the parent exists", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "cp secrets.txt /tmp/exfil.txt"), "/tmp/exfil.txt")
	})
}

func TestPlausibilitySingleQuotedText(t *testing.T) {
	for _, command := range []string{
		"sed -n '/Validation cannot currently/,$p' x.md",
		"sed -n '/## High concerns/,$p' x.md",
		"cat '../$USER/config.json'",
	} {
		wantPaths(t, extractPlausible(t, command))
	}
	for _, command := range []string{
		`cat "$HOME/../../etc/$USER.conf"`,
		"cat $HOME/../../etc/$USER.conf",
		"cat `pwd`/../etc/shadow",
		`cat "$(pwd)/../../etc/shadow"`,
	} {
		if got := extractPlausible(t, command); len(got) == 0 {
			t.Fatalf("%q: got no candidates", command)
		}
	}
	tw(t, "src/shared/paths/bash-paths.plausibility", "still reports the real file argument of a sed range", func(t *testing.T) {
		wantPaths(t, extractPlausible(t, "sed -n '/pat/,$p' /etc/passwd"), "/etc/passwd")
	})
}
