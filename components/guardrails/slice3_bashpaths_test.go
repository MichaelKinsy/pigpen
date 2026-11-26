package guardrails

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// Twins for src/shared/paths/bash-paths.test.ts and its plausibility file.
//
// Upstream seeds a memfs volume and lets the code call existsSync; the port
// injects the same tree through ExtractOptions.PathExists, so the fixtures below
// are the upstream seed list verbatim (directories implied by their children).

const bashPathsCwd = "/work/project"

func seededPaths() map[string]bool {
	files := []string{
		"/etc/hosts", "/etc/passwd", "/tmp/.keep", "/var/log/system.log",
		"/a", "/b",
		"/work/project/.keep",
		"/work/project/client.py",
		"/work/project/deploy.py",
		"/work/project/report.txt",
		"/work/project/secrets.txt",
		"/work/project/scripts/call_api.js",
		"/work/project/scripts/read_file.js",
		"/work/project/README.md",
		"/work/project/.pi/.keep",
		"/work/project/frontend/app.js",
		"/work/project/packages/dashboard/pkg.json",
		"/work/project/packages/api/pkg.json",
		"/work/project/-name/.keep",
		"/work/outside-note.txt",
		"/work/.keep",
		homeDir() + "/.keep",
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
}

var bashPathsTree = seededPaths()

func seededExists(p string) bool { return bashPathsTree[p] }

// extract runs the port against the seeded tree, like the upstream tests do.
func extract(t *testing.T, command string) []string {
	t.Helper()
	return extractBashPathCandidates(command, bashPathsCwd, ExtractOptions{PathExists: seededExists})
}

func wantPaths(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got == nil {
		got = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func home() string { return homeDir() }

func TestBashPathsCdResolution(t *testing.T) {
	for _, c := range []struct {
		command string
		want    []string
	}{
		{"cd .pi && cat ../README.md", []string{"/work/project/README.md"}},
		{"cd frontend && pnpm build > ../.pi/build.log 2>&1", []string{"/work/project/.pi/build.log"}},
		{"cd packages/dashboard && bun test && cd ../api && uv run pytest", []string{"/work/project/packages/dashboard", "/work/project/packages/api"}},
		{"cd frontend && cat ../app.js", []string{"/work/project/app.js"}},
	} {
		wantPaths(t, extract(t, c.command), c.want...)
	}

	tw(t, "src/shared/paths/bash-paths", "resolves nested bash -c programs against the cd target", func(t *testing.T) {
		wantPaths(t, extract(t, "cd frontend && bash -c 'cat ../app.js'"), "/work/project/app.js")
	})
	tw(t, "src/shared/paths/bash-paths", "inherits the cd target inside command substitutions", func(t *testing.T) {
		wantPaths(t, extract(t, `cd frontend && echo "$(cat ../app.js)"`), "/work/project/app.js")
	})

	for _, c := range []struct {
		command string
		want    []string
	}{
		{"(cd frontend && cat ../.pi/x.log)", []string{"/work/project/.pi/x.log"}},
		{"(cd packages/dashboard && bun dev > ../../.pi/tmp/dev.log 2>&1 &)", []string{"/work/project/packages/dashboard", "/work/project/.pi/tmp/dev.log"}},
		{"(cd packages/dashboard && for i in 1 2; do bun test > ../../.pi/run-$i.log; done)", []string{"/work/project/packages/dashboard", "/work/project/.pi/run-$i.log"}},
		{"cd frontend && (cd .. && cat ./app.js)", []string{"/work/project/app.js"}},
		{"{ cd frontend; cat ../README.md; }", []string{"/work/project/README.md"}},
	} {
		wantPaths(t, extract(t, c.command), c.want...)
	}

	for _, c := range []struct {
		command string
		want    []string
	}{
		{"(cd frontend && cat ./app.js) && cat ./README.md", []string{"/work/project/frontend/app.js", "/work/project/README.md"}},
		{"(cd frontend) > ./out.log; cat ./README.md", []string{"/work/project/out.log", "/work/project/README.md"}},
		{"{ cd frontend; } & cat ./README.md", []string{"/work/project/README.md"}},
	} {
		wantPaths(t, extract(t, c.command), c.want...)
	}

	tw(t, "src/shared/paths/bash-paths", "keeps cd from a brace group for later statements", func(t *testing.T) {
		wantPaths(t, extract(t, "{ cd frontend; } && cat ./app.js"), "/work/project/frontend/app.js")
	})
	tw(t, "src/shared/paths/bash-paths", "resolves pipeline elements against the pre-pipeline directory", func(t *testing.T) {
		wantPaths(t, extract(t, "cd frontend | cat ../README.md"), "/work/README.md")
	})
	tw(t, "src/shared/paths/bash-paths", "resolves paths after a cd out of the workspace", func(t *testing.T) {
		wantPaths(t, extract(t, "cd .. && cat ./outside-note.txt"), "/work/outside-note.txt")
	})
	tw(t, "src/shared/paths/bash-paths", "resolves a bare cd against HOME", func(t *testing.T) {
		wantPaths(t, extract(t, "cd && cat ./.keep"), home()+"/.keep")
	})

	for _, command := range []string{
		"cd frontend & cat ../README.md",
		"coproc cd frontend; cat ../README.md",
		"coproc { cd frontend; }; cat ../README.md",
	} {
		wantPaths(t, extract(t, command), "/work/README.md")
	}

	tw(t, "src/shared/paths/bash-paths", "tracks cd inside a background statement", func(t *testing.T) {
		wantPaths(t, extract(t, "cd frontend && cat ../README.md &"), "/work/project/README.md")
	})
	tw(t, "src/shared/paths/bash-paths", "resolves an operand after -- as a path", func(t *testing.T) {
		wantPaths(t, extract(t, "cd -- -name && cat ../README.md"), "/work/project/README.md")
	})
	tw(t, "src/shared/paths/bash-paths", "leaves the directory unchanged when cd has more than one operand", func(t *testing.T) {
		wantPaths(t, extract(t, "cd frontend && cd a b && cat ../README.md"), "/work/project/README.md")
	})
	tw(t, "src/shared/paths/bash-paths", "resolves against the session cwd after a cd to a missing directory", func(t *testing.T) {
		wantPaths(t, extract(t, "cd missing; cat ../README.md"), "/work/README.md")
	})

	for _, command := range []string{
		"cd $d && cat ../README.md",
		"cd frontend && cd - && cat ../README.md",
		"cd *.js && cat ../README.md",
		"cd frontend && cd missing && cat ../README.md",
		"cd frontend && cd -x && cat ../README.md",
		"cd frontend && cd -- - && cat ../README.md",
	} {
		wantPaths(t, extract(t, command), "/work/README.md")
	}
}

func TestBashPathsSubstitutions(t *testing.T) {
	for _, command := range []string{
		`echo "$(cat /etc/passwd)"`,
		"echo `cat /etc/passwd`",
		"cat <(cat /etc/passwd)",
		`echo "$(echo "$(cat /etc/passwd)")"`,
		`echo "$(echo hi > /etc/passwd)"`,
		`echo ok <<< "$(cat /etc/passwd)"`,
		`ssh host "$(cat /etc/passwd)"`,
		`kubectl exec pod -- echo "$(cat /etc/passwd)"`,
		"value=$(cat /etc/passwd)",
		"export value=$(cat /etc/passwd)",
	} {
		wantPaths(t, extract(t, command), "/etc/passwd")
	}

	tw(t, "src/shared/paths/bash-paths", "extracts paths inside output process substitutions", func(t *testing.T) {
		got := extract(t, "echo ok > >(cat /etc/passwd)")
		found := false
		for _, p := range got {
			if p == "/etc/passwd" {
				found = true
			}
		}
		if !found {
			t.Fatalf("got %v, want it to contain /etc/passwd", got)
		}
	})

	for _, command := range []string{
		`echo "$(echo /etc/passwd)"`,
		`echo "$(printf %s /etc/passwd)"`,
		`echo "$(tr /etc/passwd x)"`,
		"echo '$(cat /etc/passwd)'",
		"cat <<'EOF'\n$(cat /etc/passwd)\nEOF\n",
	} {
		wantPaths(t, extract(t, command))
	}

	tw(t, "src/shared/paths/bash-paths", "keeps plausibility filtering for inner file operands", func(t *testing.T) {
		got := extractBashPathCandidates(`echo "$(cat /missing-directory/file)"`, bashPathsCwd, ExtractOptions{
			PathExists: func(string) bool { return false },
		})
		wantPaths(t, got)
	})
}

func TestBashPathsGoAndExpressions(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths", "does not extract go package wildcard patterns as paths", func(t *testing.T) {
		wantPaths(t, extract(t, "go test ./..."))
	})
	tw(t, "src/shared/paths/bash-paths", "no longer force-extracts bare go run operands", func(t *testing.T) {
		wantPaths(t, extract(t, "go run main.go"))
	})
	tw(t, "src/shared/paths/bash-paths", "surfaces the directory go -C changes into", func(t *testing.T) {
		wantPaths(t, extract(t, "go -C /tmp test ./..."), "/tmp")
	})
	tw(t, "src/shared/paths/bash-paths", "keeps sed expressions in-workspace and extracts file operands", func(t *testing.T) {
		wantPaths(t, extract(t, "sed 's/abc/{2,3}/g' ./file"), "/work/project/s/abc/{2,3}/g", "/work/project/file")
	})
	tw(t, "src/shared/paths/bash-paths", "ignores grep patterns and extracts file operands", func(t *testing.T) {
		wantPaths(t, extract(t, "grep '/api/v1' ./src"), "/work/project/src")
	})
	tw(t, "src/shared/paths/bash-paths", "ignores ripgrep patterns and extracts search roots", func(t *testing.T) {
		wantPaths(t, extract(t, "rg '/api/v1' ./src"), "/work/project/src")
	})
	tw(t, "src/shared/paths/bash-paths", "keeps jq filters in-workspace and extracts file operands", func(t *testing.T) {
		wantPaths(t, extract(t, `jq '.path | test("^/tmp/")' ./data.json`),
			`/work/project/.path | test("^/tmp/")`, "/work/project/data.json")
	})

	tw(t, "src/shared/paths/bash-paths", "extracts paths from interpreter inline code", func(t *testing.T) {
		wantPaths(t, extract(t, `python3 -c 'open("/etc/passwd").read()'`), "/etc/passwd")
	})
	tw(t, "src/shared/paths/bash-paths", "recursively extracts paths from nested shell -c programs", func(t *testing.T) {
		wantPaths(t, extract(t, "sh -c 'cat /etc/passwd > /tmp/x'"), "/tmp/x", "/etc/passwd")
	})
	tw(t, "src/shared/paths/bash-paths", "extracts paths from ash -c programs", func(t *testing.T) {
		wantPaths(t, extract(t, "ash -c 'cat /etc/passwd'"), "/etc/passwd")
	})
	tw(t, "src/shared/paths/bash-paths", "bounds nested shell recursion depth", func(t *testing.T) {
		command := "cat /etc/passwd"
		for i := 0; i < 5; i++ {
			command = "sh -c '" + strings.ReplaceAll(command, "'", `'"'"'`) + "'"
		}
		wantPaths(t, extract(t, command))
	})
	tw(t, "src/shared/paths/bash-paths", "extracts paths from node -e inline code", func(t *testing.T) {
		wantPaths(t, extract(t, `node -e 'require("fs").readFileSync("/etc/passwd")'`), "/etc/passwd")
	})
}

func TestBashPathsInterpreterArguments(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths", "ignores an API endpoint passed to a Node script", func(t *testing.T) {
		command := "node ./scripts/call_api.js --endpoint /safety/location/record/add --payload '{}'"
		wantPaths(t, extract(t, command), bashPathsCwd+"/scripts/call_api.js")
		wantPaths(t, extract(t, "node ./scripts/call_api.js --endpoint '/safety/location/record/add' --payload '{}'"),
			bashPathsCwd+"/scripts/call_api.js")
	})
	tw(t, "src/shared/paths/bash-paths", "ignores an API path passed to a Python script", func(t *testing.T) {
		wantPaths(t, extract(t, "python3 ./client.py /v1/users/me"), bashPathsCwd+"/client.py")
	})
	tw(t, "src/shared/paths/bash-paths", "applies the same filtering inside a nested shell", func(t *testing.T) {
		wantPaths(t, extract(t, "bash -c 'node ./scripts/call_api.js --endpoint /safety/location/record/add'"),
			bashPathsCwd+"/scripts/call_api.js")
	})
	tw(t, "src/shared/paths/bash-paths", "keeps inline program paths separate from script argv", func(t *testing.T) {
		wantPaths(t, extract(t, `python3 -c 'open("/exfil/sub/data", "w")' --endpoint /v1/users/me`), "/exfil/sub/data")
	})
	tw(t, "src/shared/paths/bash-paths", "still surfaces an existing path passed as script argv", func(t *testing.T) {
		wantPaths(t, extract(t, "node ./scripts/read_file.js /etc/passwd"), bashPathsCwd+"/scripts/read_file.js", "/etc/passwd")
	})
	tw(t, "src/shared/paths/bash-paths", "treats missing script argv like other command arguments", func(t *testing.T) {
		wantPaths(t, extract(t, "python3 ./deploy.py /exfil/new/data"), bashPathsCwd+"/deploy.py")
	})
	tw(t, "src/shared/paths/bash-paths", "does not extract awk regex patterns as paths", func(t *testing.T) {
		wantPaths(t, extract(t, "awk '/aaa/{flag=1} flag{print}' test.txt"))
	})
	tw(t, "src/shared/paths/bash-paths", "ignores find expression tokens and xargs grep patterns", func(t *testing.T) {
		got := extract(t, `find ./src -type f \( -name "*.cs" -o -name "*.gd" \) | xargs grep -l "Hitbox\|hitbox" 2>/dev/null`)
		var outside []string
		for _, p := range got {
			if !strings.HasPrefix(p, bashPathsCwd+"/") {
				outside = append(outside, p)
			}
		}
		wantPaths(t, outside, "/dev/null")
		hasSrc, hasCwd := false, false
		for _, p := range got {
			if p == bashPathsCwd+"/src" {
				hasSrc = true
			}
			if p == bashPathsCwd {
				hasCwd = true
			}
		}
		if !hasSrc || hasCwd {
			t.Fatalf("got %v, want src present and cwd absent", got)
		}
	})
}

func TestBashPathsPathArguments(t *testing.T) {
	for _, c := range []struct {
		command string
		want    []string
	}{
		{"cat ./secrets.txt /etc/passwd", []string{bashPathsCwd + "/secrets.txt", "/etc/passwd"}},
		{"awk '/root/ { print }' ./secrets.txt /etc/passwd", []string{bashPathsCwd + "/secrets.txt", "/etc/passwd"}},
		{"grep root ./secrets.txt /etc/passwd", []string{bashPathsCwd + "/secrets.txt", "/etc/passwd"}},
		{"diff -u ./report.txt /var/log/system.log", []string{bashPathsCwd + "/report.txt", "/var/log/system.log"}},
		{"cp ./secrets.txt /tmp/secrets-copy.txt", []string{bashPathsCwd + "/secrets.txt", "/tmp/secrets-copy.txt"}},
		{"install -m 600 ./secrets.txt /tmp/secrets-installed.txt", []string{bashPathsCwd + "/secrets.txt", "/tmp/secrets-installed.txt"}},
		{"tar -cf /tmp/project-secret.tar ./secrets.txt", []string{"/tmp/project-secret.tar", bashPathsCwd + "/secrets.txt"}},
	} {
		wantPaths(t, extract(t, c.command), c.want...)
	}

	tw(t, "src/shared/paths/bash-paths", "extracts a single absolute path", func(t *testing.T) {
		wantPaths(t, extract(t, "cat /etc/hosts"), "/etc/hosts")
	})
	tw(t, "src/shared/paths/bash-paths", "extracts multiple absolute paths", func(t *testing.T) {
		wantPaths(t, extract(t, "cp /a /b"), "/a", "/b")
	})
	tw(t, "src/shared/paths/bash-paths", "resolves a relative path with ./ against cwd", func(t *testing.T) {
		wantPaths(t, extract(t, "cat ./foo/bar"), "/work/project/foo/bar")
	})
	tw(t, "src/shared/paths/bash-paths", "expands ~ to home", func(t *testing.T) {
		wantPaths(t, extract(t, "cat ~/file"), home()+"/file")
	})
	tw(t, "src/shared/paths/bash-paths", "detects Windows-style paths", func(t *testing.T) {
		// Bash double quotes keep the backslashes; the resolved candidate keeps
		// them too, because a backslash drive path is not POSIX-absolute.
		quoted := extract(t, `type "C:\foo\bar"`)
		if len(quoted) != 1 || !strings.Contains(quoted[0], `C:\foo\bar`) {
			t.Fatalf("got %v", quoted)
		}
		fwd := extract(t, "ls D:/Code/app")
		if len(fwd) != 1 || !strings.Contains(fwd[0], "D:/Code/app") {
			t.Fatalf("got %v", fwd)
		}
	})
}

func TestBashPathsFlagsAndRedirects(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths", "ignores flag arguments", func(t *testing.T) {
		wantPaths(t, extract(t, "ls -la /tmp"), "/tmp")
	})
	tw(t, "src/shared/paths/bash-paths", "extracts redirect targets", func(t *testing.T) {
		wantPaths(t, extract(t, "echo foo > /tmp/out"), "/tmp/out")
		wantPaths(t, extract(t, "echo foo >& /tmp/out"), "/tmp/out")
	})
	tw(t, "src/shared/paths/bash-paths", "extracts paths from multiple commands and redirects", func(t *testing.T) {
		wantPaths(t, extract(t, "cat ./input && grep needle /tmp/log > ./out"),
			"/work/project/input", "/work/project/out", "/tmp/log")
	})
	tw(t, "src/shared/paths/bash-paths", "extracts trailing redirects attached to compound commands", func(t *testing.T) {
		for _, command := range []string{
			"{ echo hi; } > /tmp/out",
			"( echo hi ) > /tmp/out",
			"if true; then echo hi; fi > /tmp/out",
			`while read l; do echo "$l"; done < /tmp/hosts`,
		} {
			if got := extract(t, command); len(got) == 0 {
				t.Fatalf("%q: got no candidates", command)
			}
		}
	})
	tw(t, "src/shared/paths/bash-paths", "ignores file-descriptor duplication redirects", func(t *testing.T) {
		wantPaths(t, extract(t, "echo hi 2>&1"))
		wantPaths(t, extract(t, "cat file 3<&0"))
		wantPaths(t, extract(t, "exec 3>&-"))
		wantPaths(t, extract(t, "echo hi &> /tmp/log"), "/tmp/log")
	})
}

func TestBashPathsHeredocsAndComments(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths", "does not treat heredoc delimiters as paths", func(t *testing.T) {
		wantPaths(t, extract(t, "cat <<'EOF'\nnot a path\nEOF"))
		wantPaths(t, extract(t, "cat > out.txt <<'EOF'\ntext\nEOF"), "/work/project/out.txt")
	})
	tw(t, "src/shared/paths/bash-paths", "does not extract paths written inside heredoc bodies", func(t *testing.T) {
		wantPaths(t, extract(t, "cat <<'EOF'\nread /etc/hosts here\nEOF"))
	})
	tw(t, "src/shared/paths/bash-paths", "ignores comment text after an operator, keeping the continuation", func(t *testing.T) {
		wantPaths(t, extract(t, "echo ok && # see /secret/db.pem\ncat /tmp/log"), "/tmp/log")
	})
	tw(t, "src/shared/paths/bash-paths", "does not treat URL fragments as paths", func(t *testing.T) {
		wantPaths(t, extract(t, "open https://example.com/#/helm/state-backend"))
	})
	tw(t, "src/shared/paths/bash-paths", "never returns the root as a prompt target", func(t *testing.T) {
		wantPaths(t, extract(t, "cat //"))
	})
	tw(t, "src/shared/paths/bash-paths", "does not treat ssh remote argv as local paths", func(t *testing.T) {
		wantPaths(t, extract(t, "ssh -i ~/.ssh/id user@host 'cat /etc/passwd'"))
	})
	tw(t, "src/shared/paths/bash-paths", "does not surface argv kubectl passes to the pod command", func(t *testing.T) {
		for _, p := range extract(t, "kubectl exec -it pod/one -- ls -l /app") {
			if p == "/app" {
				t.Fatal("in-pod path leaked as a local candidate")
			}
		}
	})
}

func TestBashPathsRemaining(t *testing.T) {
	tw(t, "src/shared/paths/bash-paths", "returns an empty array for bare filenames (no separators)", func(t *testing.T) {
		wantPaths(t, extract(t, "cat README.md"))
	})
	tw(t, "src/shared/paths/bash-paths", "returns an empty array for commands with no file arguments", func(t *testing.T) {
		wantPaths(t, extract(t, "echo hello"))
	})
	tw(t, "src/shared/paths/bash-paths", "handles quoted paths with spaces", func(t *testing.T) {
		wantPaths(t, extract(t, `cat "/tmp/hello world"`), "/tmp/hello world")
	})
	tw(t, "src/shared/paths/bash-paths", "deduplicates results", func(t *testing.T) {
		wantPaths(t, extract(t, "cat /a /a"), "/a")
	})
	tw(t, "src/shared/paths/bash-paths", "falls back to regex tokenization on parse failure", func(t *testing.T) {
		got := extract(t, "cat /tmp/foo 'unterminated")
		found := false
		for _, p := range got {
			if p == "/tmp/foo" {
				found = true
			}
		}
		if !found {
			t.Fatalf("got %v, want it to contain /tmp/foo", got)
		}
	})
}

// TestBashPathsSkips records the ledger title with no Go twin.
func TestBashPathsSkips(t *testing.T) {
	tskip(t, "src/shared/paths/bash-paths", "^/tmp/",
		"a ledger title from the jq it.each template; the case is asserted by the jq filter twin")
}

var _ = os.Getenv

// TestHeredocExpansionDivergence records a known grammar difference rather than
// asserting upstream behaviour. `cat <<$(cat /etc/passwd)` puts an expansion in
// the heredoc word: POSIX forbids it and @aliou/sh parses it, while
// mvdan.cc/sh rejects the script, so the port takes its regex fallback and
// returns /etc/passwd where upstream returns nothing. Fails safe (an extra
// candidate, never a missing one), so it is documented, not papered over.
func TestHeredocExpansionDivergence(t *testing.T) {
	got := extract(t, "cat <<$(cat /etc/passwd)\nbody\n$(cat /etc/passwd)\n")
	// The regex fallback does not understand `$(`, so it keeps the trailing
	// paren; the point is that the path is surfaced at all.
	found := false
	for _, p := range got {
		if strings.HasPrefix(p, "/etc/passwd") {
			found = true
		}
	}
	if !found {
		t.Fatalf("got %v; the documented fallback should surface /etc/passwd", got)
	}
}
