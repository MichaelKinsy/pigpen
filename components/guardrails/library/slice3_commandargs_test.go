package guardrails

import (
	"reflect"
	"testing"
)

// Twins for src/core/shell/command-args.test.ts: every literal `it(...)` title
// is a tw below; the it.each tables follow as table tests with the same inputs.

func argsOf(cmd string, args ...string) []ClassifiedArg {
	return classifyCommandArgs(cmd, args)
}

func tokensOf(cmd string, args ...string) []string {
	out := make([]string, 0, len(args))
	for _, a := range classifyCommandArgs(cmd, args) {
		out = append(out, a.Token)
	}
	return out
}

func wantTokens(t *testing.T, got []string, want ...string) {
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

func TestCommandArgsTwins(t *testing.T) {
	tw(t, "src/core/shell/command-args", "keeps unknown command arguments unchanged", func(t *testing.T) {
		wantTokens(t, tokensOf("cat", "/etc/hosts", "./file"), "/etc/hosts", "./file")
	})
	tw(t, "src/core/shell/command-args", "normalizes command basenames", func(t *testing.T) {
		wantTokens(t, tokensOf("/usr/bin/find", "./src", "-name", "*.ts"), "./src")
	})
	tw(t, "src/core/shell/command-args", "ignores escaped parens and operators in find expressions", func(t *testing.T) {
		wantTokens(t, tokensOf("find", "D:/Code/wandering-alchemist", "-type", "f", `\`, "-name", "*.cs", "-o", "-name", "*.gd", `\`), "D:/Code/wandering-alchemist")
	})
	tw(t, "src/core/shell/command-args", "keeps multiple find roots before the expression", func(t *testing.T) {
		wantTokens(t, tokensOf("find", "./src", "./tests", "-name", "*.ts", "-o", "-name", "*.tsx"), "./src", "./tests")
	})
	tw(t, "src/core/shell/command-args", "classifies xargs-wrapped commands as their inner command", func(t *testing.T) {
		got := argsOf("xargs", "bash", "-c", "cat /etc/passwd")
		want := []ClassifiedArg{{Token: "cat /etc/passwd", RecurseShell: true}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
	})
	tw(t, "src/core/shell/command-args", "skips xargs option values before the wrapped command", func(t *testing.T) {
		got := argsOf("xargs", "-I", "{}", "sh", "-c", "cat /etc/passwd")
		want := []ClassifiedArg{{Token: "cat /etc/passwd", RecurseShell: true}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
	})
	tw(t, "src/core/shell/command-args", "keeps xargs-wrapped file operands", func(t *testing.T) {
		wantTokens(t, tokensOf("xargs", "grep", "pattern", "./src"), "./src")
	})
	tw(t, "src/core/shell/command-args", "keeps every positional after the pattern", func(t *testing.T) {
		wantTokens(t, tokensOf("grep", "-rn", "foo", "/"), "/")
		wantTokens(t, tokensOf("grep", "/pat", "./a", "./b"), "./a", "./b")
	})
	tw(t, "src/core/shell/command-args", "treats positionals as files once -e/-f gave the pattern", func(t *testing.T) {
		wantTokens(t, tokensOf("grep", "-e", "/pat", "./a", "./b"), "./a", "./b")
		wantTokens(t, tokensOf("grep", "-e/pat", "./a"), "./a")
		wantTokens(t, tokensOf("grep", "--regexp=/pat", "./a"), "./a")
		wantTokens(t, tokensOf("grep", "-f", "./patterns", "./a"), "./patterns", "./a")
		wantTokens(t, tokensOf("grep", "-fpatterns", "./a"), "patterns", "./a")
		wantTokens(t, tokensOf("grep", "--file=./patterns", "./a"), "./patterns", "./a")
	})
	tw(t, "src/core/shell/command-args", "consumes values of value-taking options", func(t *testing.T) {
		wantTokens(t, tokensOf("grep", "-A", "2", "-B2", "-m", "5", "/pat", "./a"), "./a")
		wantTokens(t, tokensOf("rg", "--after-context=2", "-g", "*.ts", "-t", "ts", "-Tmd", "--type-not=md", "/pat", "./a"), "./a")
	})
	tw(t, "src/core/shell/command-args", "parses grouped short options getopt-style", func(t *testing.T) {
		wantTokens(t, tokensOf("grep", "-nA", "3", "/x", "/etc/hosts"), "/etc/hosts")
		wantTokens(t, tokensOf("grep", "-rnB2", "/pat", "./a"), "./a")
		wantTokens(t, tokensOf("grep", "-inC", "5", "/pat", "./a"), "./a")
		wantTokens(t, tokensOf("grep", "-rne", "PAT", "./a"), "./a")
		wantTokens(t, tokensOf("grep", "-rlf", "pats", "./a"), "pats", "./a")
	})
	tw(t, "src/core/shell/command-args", "ends option parsing at --", func(t *testing.T) {
		wantTokens(t, tokensOf("grep", "--", "-weird", "./a"), "./a")
		wantTokens(t, tokensOf("grep", "-e", "pat", "--", "./a"), "./a")
	})
	tw(t, "src/core/shell/command-args", "keeps arguments of other git subcommands", func(t *testing.T) {
		wantTokens(t, tokensOf("git", "diff", "/tmp/a", "./b"), "diff", "/tmp/a", "./b")
	})
	tw(t, "src/core/shell/command-args", "keeps find roots and ignores expression patterns", func(t *testing.T) {
		wantTokens(t, tokensOf("find", "./src", "-regex", ".*/test/.*"), "./src")
	})
	tw(t, "src/core/shell/command-args", "extracts paths from interpreter inline code", func(t *testing.T) {
		wantTokens(t, tokensOf("python3", "-c", `open("/etc/passwd")`), "/etc/passwd")
	})
	tw(t, "src/core/shell/command-args", "marks shell -c code for recursion", func(t *testing.T) {
		got := argsOf("sh", "-c", "cat /etc/passwd")
		want := []ClassifiedArg{{Token: "cat /etc/passwd", RecurseShell: true}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
	})
	tw(t, "src/core/shell/command-args", "handles PowerShell flag casing and aliases", func(t *testing.T) {
		wantTokens(t, tokensOf("powershell", "-c", "Get-Content /etc/passwd"), "/etc/passwd")
		wantTokens(t, tokensOf("pwsh", "-COMMAND", "Get-Content /etc/passwd"), "/etc/passwd")
	})
	tw(t, "src/core/shell/command-args", "skips PowerShell -EncodedCommand values", func(t *testing.T) {
		wantTokens(t, tokensOf("powershell", "-e", "ZgBvAG8A"))
	})
	tw(t, "src/core/shell/command-args", "keeps shell script operands", func(t *testing.T) {
		wantTokens(t, tokensOf("bash", "./setup.sh"), "./setup.sh")
	})
	tw(t, "src/core/shell/command-args", "keeps interpreter script operands", func(t *testing.T) {
		wantTokens(t, tokensOf("python3", "./script.py", "./data.json"), "./script.py", "./data.json")
	})
	tw(t, "src/core/shell/command-args", "marks only inline code paths as program text", func(t *testing.T) {
		got := argsOf("node", "./scripts/call_api.js", "--endpoint", "/safety/location/record/add", "--payload", "{}")
		want := []ClassifiedArg{
			{Token: "./scripts/call_api.js"},
			{Token: "/safety/location/record/add"},
			{Token: "{}"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
		got = argsOf("python3", "-c", `open("/etc/passwd")`)
		want = []ClassifiedArg{{Token: "/etc/passwd", ProgramText: true}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
	})
	tw(t, "src/core/shell/command-args", "ignores bare code tokens from inline code (issue #136)", func(t *testing.T) {
		wantTokens(t, tokensOf("node", "-e", "const x=(c+0.055)/1.055; console.log(x)"))
	})
	tw(t, "src/core/shell/command-args", "ignores literals glued to + concatenations", func(t *testing.T) {
		wantTokens(t, tokensOf("node", "-e", `console.log(require(p + "/package.json").version)`))
		wantTokens(t, tokensOf("node", "-e", `process.env.HOME + "/.pi/agent/npm"`))
		wantTokens(t, tokensOf("node", "-e", `"/etc" + "/passwd"`))
	})
	tw(t, "src/core/shell/command-args", "ignores literals used as subscript keys", func(t *testing.T) {
		wantTokens(t, tokensOf("python3", "-c", `print(spec["paths"]["/api/items"])`))
	})
	tw(t, "src/core/shell/command-args", "keeps literals in call position", func(t *testing.T) {
		wantTokens(t, tokensOf("node", "-e", `open("/etc/passwd")`), "/etc/passwd")
		wantTokens(t, tokensOf("node", "-e", `require("/srv/x.js")`), "/srv/x.js")
		wantTokens(t, tokensOf("node", "-e", `fs.readFile("/x", cb)`), "/x")
	})
	tw(t, "src/core/shell/command-args", "keeps array element literals", func(t *testing.T) {
		wantTokens(t, tokensOf("node", "-e", `["/etc/passwd"].map(read)`), "/etc/passwd")
		wantTokens(t, tokensOf("node", "-e", `const list = ["a", "/etc/passwd"]`), "/etc/passwd")
	})
	tw(t, "src/core/shell/command-args", "ignores delimiter args", func(t *testing.T) {
		wantTokens(t, tokensOf("cut", "-d", "/", "./file"), "./file")
		wantTokens(t, tokensOf("sort", "-t", "/", "./file"), "./file")
	})
	tw(t, "src/core/shell/command-args", "ignores every argument", func(t *testing.T) {
		wantTokens(t, tokensOf("echo", ".env", "/etc/hosts"))
		wantTokens(t, tokensOf("printf", `%s\n`, ".env"))
		wantTokens(t, tokensOf("tr", "/", ":"))
	})
	tw(t, "src/core/shell/command-args", "drops ssh argv entirely", func(t *testing.T) {
		wantTokens(t, tokensOf("ssh", "-i", "~/.ssh/id", "user@host", "cat", "/etc/passwd"))
		wantTokens(t, tokensOf("ssh", "user@host"))
	})
	tw(t, "src/core/shell/command-args", "drops kubectl argv passed through -- to the pod command", func(t *testing.T) {
		wantTokens(t, tokensOf("kubectl", "exec", "-it", "pod/one", "--", "ls", "/app"), "exec", "-it", "pod/one")
		wantTokens(t, tokensOf("kubectl", "get", "pods"), "get", "pods")
	})
}

// TestDelegatesToDownstreamFiltering ports the it.each table of commands whose
// arguments are left for the shape and plausibility filters.
func TestDelegatesToDownstreamFiltering(t *testing.T) {
	for _, c := range []struct {
		command string
		args    []string
	}{
		{"awk", []string{"/aaa/{print}", "./input"}},
		{"sed", []string{"s#/old#/new#g", "./file"}},
		{"jq", []string{`.path | test("^/tmp/")`, "./data.json"}},
		{"go", []string{"test", "./..."}},
		{"ctx7", []string{"docs", "/websites/apisix"}},
	} {
		if got := tokensOf(c.command, c.args...); !reflect.DeepEqual(got, c.args) {
			t.Fatalf("%s: got %v want %v", c.command, got, c.args)
		}
	}
}

// TestSearchCommandTables ports both it.each tables of the search commands.
func TestSearchCommandTables(t *testing.T) {
	for _, c := range []struct {
		command string
		args    []string
		want    []string
	}{
		{"grep", []string{"-rn", "/transition", "tests"}, []string{"tests"}},
		{"grep", []string{"-rn", "src/", "."}, []string{"."}},
		{"egrep", []string{"/api/v1", "./src"}, []string{"./src"}},
		{"fgrep", []string{"/api/v1", "./src"}, []string{"./src"}},
		{"rg", []string{"-n", "/upload|\\.detail|413", "backend"}, []string{"backend"}},
		{"/usr/bin/grep", []string{"/api/v1", "./src"}, []string{"./src"}},
	} {
		if got := tokensOf(c.command, c.args...); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s %v: got %v want %v", c.command, c.args, got, c.want)
		}
	}
}

// TestGitTables ports both git it.each tables.
func TestGitTables(t *testing.T) {
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"grep", "-n", "-E", `/transition|transitionContract\(`, "HEAD"}, []string{"grep", "HEAD"}},
		{[]string{"grep", "-n", "/transition", "--", "src"}, []string{"grep", "src"}},
		{[]string{"grep", "-e", "/transition", "--", "src"}, []string{"grep", "src"}},
		{[]string{"grep", "--max-depth", "1", "/transition", "src"}, []string{"grep", "src"}},
		{[]string{"-C", "./repo", "--no-pager", "grep", "/transition"}, []string{"-C", "./repo", "--no-pager", "grep"}},
		{[]string{"log", "-p", "-L", "/def foo/,/^def bar/:backend/x.py"}, []string{"log", "-p", "backend/x.py"}},
		{[]string{"log", "-L/def foo/,+5:backend/x.py"}, []string{"log", "backend/x.py"}},
		{[]string{"log", "-L", ":foo:src/a.c", "--", "src/b.c"}, []string{"log", "src/a.c", "src/b.c"}},
		{[]string{"blame", "-L", "/def foo/,+10", "backend/x.py"}, []string{"blame", "backend/x.py"}},
		{[]string{"blame", "-L:foo", "backend/x.py"}, []string{"blame", "backend/x.py"}},
	} {
		if got := tokensOf("git", c.args...); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("git %v: got %v want %v", c.args, got, c.want)
		}
	}
}

// TestCommandArgsSkips records the ledger title with no Go twin.
func TestCommandArgsSkips(t *testing.T) {
	tskip(t, "src/core/shell/command-args", "^/tmp/",
		"a ledger title from the jq it.each template (its pattern contains ^/tmp/); the case is asserted by TestDelegatesToDownstreamFiltering")
}
