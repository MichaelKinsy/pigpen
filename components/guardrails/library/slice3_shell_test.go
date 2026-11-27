package guardrails

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// Twins for src/core/shell/ast.test.ts. Upstream builds its fixtures with
// @aliou/sh's parse; the port parses with mvdan.cc/sh/v3/syntax, so each twin
// keeps the same command text and expectation.

func parseScript(t *testing.T, command string) *syntax.File {
	t.Helper()
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		t.Fatalf("parse %q: %v", command, err)
	}
	return file
}

// commandWords runs the walk and collects each visited command's words.
func commandWords(command string, subs bool) [][]string {
	var found [][]string
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	WalkCommands(file, func(cmd *syntax.CallExpr, _ []*syntax.Redirect) bool {
		if cmd != nil {
			words := make([]string, 0, len(cmd.Args))
			for _, arg := range cmd.Args {
				words = append(words, wordToString(arg))
			}
			found = append(found, words)
		}
		return false
	}, subs)
	return found
}

func TestShellTwins(t *testing.T) {
	tw(t, "src/core/shell/ast", "does not visit substitutions unless opted in", func(t *testing.T) {
		want := [][]string{{"echo", "$(...)"}}
		for _, subs := range []bool{false, false} {
			got := commandWords(`echo "$(cat .env)"`, subs)
			if len(got) != len(want) || got[0][0] != want[0][0] || got[0][1] != want[0][1] {
				t.Fatalf("got %v want %v", got, want)
			}
		}
	})

	tw(t, "src/core/shell/ast", "visits nested substitutions once", func(t *testing.T) {
		got := commandWords(`echo "$(printf %s "$(cat .env)")"`, true)
		want := [][]string{{"echo", "$(...)"}, {"printf", "%s", "$(...)"}, {"cat", ".env"}}
		if len(got) != len(want) {
			t.Fatalf("got %v want %v", got, want)
		}
		for i := range want {
			if len(got[i]) != len(want[i]) {
				t.Fatalf("got %v want %v", got, want)
			}
			for j := range want[i] {
				if got[i][j] != want[i][j] {
					t.Fatalf("got %v want %v", got, want)
				}
			}
		}
	})

	tw(t, "src/core/shell/ast", "renders ANSI-C quoting as its decoded value", func(t *testing.T) {
		got := commandWords("rm $'-rf /important'", false)
		if len(got) != 1 || len(got[0]) != 2 || got[0][1] != "-rf /important" {
			t.Fatalf("got %v", got)
		}
	})

	tw(t, "src/core/shell/ast", "stops the entire walk when a nested callback returns true", func(t *testing.T) {
		var found []string
		WalkCommands(parseScript(t, `echo "$(cat .env; printf later)"; touch later`), func(cmd *syntax.CallExpr, _ []*syntax.Redirect) bool {
			if cmd == nil || len(cmd.Args) == 0 {
				return false
			}
			name := wordToString(cmd.Args[0])
			found = append(found, name)
			return name == "cat"
		}, true)
		if len(found) != 2 || found[0] != "echo" || found[1] != "cat" {
			t.Fatalf("got %v, want [echo cat]", found)
		}
	})

	tw(t, "src/core/shell/ast", "does not visit substitutions after the outer callback stops", func(t *testing.T) {
		var found []string
		WalkCommands(parseScript(t, `echo "$(cat .env)"`), func(cmd *syntax.CallExpr, _ []*syntax.Redirect) bool {
			if cmd != nil && len(cmd.Args) > 0 {
				found = append(found, wordToString(cmd.Args[0]))
			}
			return true
		}, true)
		if len(found) != 1 || found[0] != "echo" {
			t.Fatalf("got %v, want [echo]", found)
		}
	})

	tw(t, "src/core/shell/ast", "stops before compound bodies and redirect substitutions", func(t *testing.T) {
		calls := 0
		WalkCommands(parseScript(t, `{ echo body; } > "$(cat .env)"`), func(cmd *syntax.CallExpr, redirects []*syntax.Redirect) bool {
			calls++
			if cmd != nil {
				t.Fatalf("want a compound node, got a command")
			}
			if len(redirects) != 1 {
				t.Fatalf("got %d redirects, want 1", len(redirects))
			}
			return true
		}, true)
		if calls != 1 {
			t.Fatalf("got %d calls, want 1", calls)
		}
	})

	tw(t, "src/core/shell/ast", "reports compound redirects once inside a substitution", func(t *testing.T) {
		var targets []string
		WalkCommands(parseScript(t, `echo "$({ cat input; } > output)"`), func(_ *syntax.CallExpr, redirects []*syntax.Redirect) bool {
			for _, r := range redirects {
				targets = append(targets, wordToString(r.Word))
			}
			return false
		}, true)
		if len(targets) != 1 || targets[0] != "output" {
			t.Fatalf("got %v, want [output]", targets)
		}
	})
}

// TestWordHasExpansion ports the two it.each tables and the literal case of
// wordHasExpansion. Upstream reads words[1] of the parsed command.
func TestWordHasExpansion(t *testing.T) {
	argWord := func(t *testing.T, command string) *syntax.Word {
		t.Helper()
		file := parseScript(t, command)
		for _, stmt := range file.Stmts {
			if call, ok := stmt.Cmd.(*syntax.CallExpr); ok && len(call.Args) > 1 {
				return call.Args[1]
			}
		}
		t.Fatalf("no argument word in %q", command)
		return nil
	}

	for _, command := range []string{"head .env", "head config/app.json", "head 'literal.env'"} {
		if wordHasExpansion(argWord(t, command)) {
			t.Fatalf("wordHasExpansion(%q) = true, want false", command)
		}
	}
	for _, command := range []string{
		`head "$SC/.env"`,
		"head $SC/.env",
		"head ${SC}/.env",
		`head "$(cat file)"`,
		`head "$((1+1))"`,
		`head "$SC"suffix`,
		"head ?(secret)/.env",
	} {
		if !wordHasExpansion(argWord(t, command)) {
			t.Fatalf("wordHasExpansion(%q) = false, want true", command)
		}
	}
	tw(t, "src/core/shell/ast", "returns false for a plain double-quoted literal", func(t *testing.T) {
		if wordHasExpansion(argWord(t, `head "config/.env"`)) {
			t.Fatal("want false")
		}
	})
}

// TestShellSkips records the two ast.ts cases with no Go twin.
func TestShellSkips(t *testing.T) {
	tskip(t, "src/core/shell/ast", "renders locale strings from their inner parts",
		"$\"...\" is a WordPart with inner parts in @aliou/sh; mvdan.cc/sh resolves it to a single literal, so there is no inner-part rendering to compare")
	tskip(t, "src/core/shell/ast", "throws on a word part type it does not handle",
		"Go cannot throw: mvdan.cc/sh has no open WordPart union, so an unhandled part type is not expressible")
}
