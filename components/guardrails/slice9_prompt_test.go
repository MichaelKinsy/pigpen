package guardrails

import (
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func newPathPrompt(t *testing.T, showFileOptions bool, opts PathAccessPromptOptions, now *int64) *PathAccessPromptComponent {
	t.Helper()
	component := NewPathAccessPromptComponent("bash", "/outside/secret.txt", "/outside", "/workspace", showFileOptions, opts)
	component.Now = func() int64 { return *now }
	return component
}

func promptText(component *PathAccessPromptComponent, width int) string {
	return strings.Join(component.Render(width), "\n")
}

func TestPathAccessPrompt(t *testing.T) {
	zero := int64(0)

	tw(t, paPromptFile, "dims unavailable always grants and explains project trust", func(t *testing.T) {
		component := NewPathAccessPromptComponent("read", "/outside/file", "/outside", "/workspace", true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(false)})
		component.Theme = Theme{Fg: func(color, text string) string { return "<" + color + ">" + text + "</" + color + ">" }}
		rendered := promptText(component, 200)
		if !strings.Contains(rendered, "<dim> F Allow file always (project not trusted) </dim>") {
			t.Fatalf("rendered = %q", rendered)
		}
		if !strings.Contains(rendered, "<dim> D Allow directory always (project not trusted) </dim>") {
			t.Fatalf("rendered = %q", rendered)
		}
		if !strings.Contains(rendered, "Use /trust and restart Pi to enable them.") {
			t.Fatalf("rendered = %q", rendered)
		}
	})

	t.Run("ignores the disabled %s shortcut", func(t *testing.T) {
		for _, key := range []string{"F", "D"} {
			component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(false)}, &zero)
			if answer, done := component.HandleInput(key); done {
				t.Fatalf("%q answered %q", key, answer)
			}
		}
	})

	t.Run("skips disabled options moving forward with %j", func(t *testing.T) {
		for _, key := range []string{"\t", "\x1b[B", "\x1b[C"} {
			component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(false)}, &zero)
			component.HandleInput(key)
			component.HandleInput(key)
			if answer, _ := component.HandleInput("\r"); answer != "allow-dir-session" {
				t.Fatalf("%q then enter = %q", key, answer)
			}
			component.HandleInput(key)
			if answer, _ := component.HandleInput("\r"); answer != "deny" {
				t.Fatalf("%q then enter = %q, want deny", key, answer)
			}
		}
	})

	t.Run("skips disabled options moving backward with %j", func(t *testing.T) {
		for _, key := range []string{"\x1b[Z", "\x1b[A", "\x1b[D"} {
			component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(false)}, &zero)
			component.HandleInput(key)
			component.HandleInput(key)
			if answer, _ := component.HandleInput("\r"); answer != "allow-dir-session" {
				t.Fatalf("%q then enter = %q", key, answer)
			}
			component.HandleInput(key)
			if answer, _ := component.HandleInput("\r"); answer != "allow-file-session" {
				t.Fatalf("%q then enter = %q", key, answer)
			}
		}
	})

	t.Run("keeps $result available without project trust", func(t *testing.T) {
		for _, tc := range []struct{ key, result string }{
			{"o", "allow-file-once"}, {"f", "allow-file-session"}, {"d", "allow-dir-session"},
		} {
			component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(false)}, &zero)
			if answer, _ := component.HandleInput(tc.key); answer != tc.result {
				t.Fatalf("%q = %q, want %q", tc.key, answer, tc.result)
			}
		}
	})

	tw(t, paPromptFile, "shows the command when provided", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /outside/secret.txt"}, &zero)
		if !strings.Contains(promptText(component, 100), "Command: cat /outside/secret.txt") {
			t.Fatalf("rendered = %q", promptText(component, 100))
		}
	})

	tw(t, paPromptFile, "omits the command row when not provided", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{}, &zero)
		if strings.Contains(promptText(component, 100), "Command:") {
			t.Fatal("the command row was rendered")
		}
	})

	tw(t, paPromptFile, "truncates long commands to fit the prompt width", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /outside/very/long/path/that/keeps/going/target.txt"}, &zero)
		var commandLine string
		for _, line := range component.Render(48) {
			if strings.Contains(line, "Command:") {
				commandLine = line
			}
		}
		if !strings.Contains(commandLine, ELLIPSIS) {
			t.Fatalf("command line = %q", commandLine)
		}
		if strings.Contains(commandLine, "target.txt") {
			t.Fatalf("command line = %q", commandLine)
		}
	})

	tw(t, paPromptFile, "shows the command expand shortcut only when truncated", func(t *testing.T) {
		short := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /outside/secret.txt"}, &zero)
		if strings.Contains(promptText(short, 100), "expand command") {
			t.Fatal("a fitting command offered expansion")
		}
		long := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /outside/very/long/path/that/keeps/going/target.txt"}, &zero)
		if !strings.Contains(promptText(long, 48), "x expand command") {
			t.Fatal("a truncated command offered no expansion")
		}
	})

	tw(t, paPromptFile, "expands truncated commands into wrapped full text", func(t *testing.T) {
		command := "python -c 'print(1)' && cat /outside/very/long/path/that/keeps/going/target.txt"
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: command}, &zero)
		if strings.Contains(promptText(component, 88), "target.txt") {
			t.Fatal("the collapsed row already showed the whole command")
		}
		component.HandleInput("x")
		expanded := promptText(component, 88)
		if !strings.Contains(expanded, "target.txt") {
			t.Fatalf("expanded = %q", expanded)
		}
		if !strings.Contains(expanded, "x collapse command") {
			t.Fatalf("expanded = %q", expanded)
		}
	})

	tw(t, paPromptFile, "collapses multi-line commands to a single row", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "printf 'a'\ncat\t/outside/secret.txt"}, &zero)
		var commandLines []string
		for _, line := range component.Render(100) {
			if strings.Contains(line, "Command:") {
				commandLines = append(commandLines, line)
			}
		}
		if len(commandLines) != 1 {
			t.Fatalf("command lines = %v", commandLines)
		}
		if !strings.Contains(commandLines[0], "printf 'a' ⏎ cat /outside/secret.txt") {
			t.Fatalf("command line = %q", commandLines[0])
		}
	})

	tw(t, paPromptFile, "escapes terminal control characters in commands", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "printf '\x1b]52;c;bad\a'"}, &zero)
		var commandLine string
		for _, line := range component.Render(100) {
			if strings.Contains(line, "Command:") {
				commandLine = line
			}
		}
		if !strings.Contains(commandLine, "␛]52;c;bad�") {
			t.Fatalf("command line = %q", commandLine)
		}
		if strings.Contains(commandLine, "\x1b") || strings.Contains(commandLine, "\a") {
			t.Fatalf("command line = %q", commandLine)
		}
	})

	tw(t, paPromptFile, "renders one option per row with its shortcut", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /outside/secret.txt"}, &zero)
		var got []string
		for _, line := range component.Render(100) {
			if strings.Contains(line, "Allow") || strings.Contains(line, "Deny") {
				got = append(got, strings.TrimSpace(strings.ReplaceAll(line, "│", "")))
			}
		}
		want := []string{
			"o Allow once",
			"f Allow file this session",
			"F Allow file always",
			"d Allow directory this session",
			"D Allow directory always",
			"Deny",
		}
		if len(got) != len(want) {
			t.Fatalf("rows = %q", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("rows[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	tw(t, paPromptFile, "renders one option per row when narrow", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /outside/secret.txt"}, &zero)
		var fileRow string
		for _, line := range component.Render(48) {
			if strings.Contains(line, "Allow file this session") {
				fileRow = line
			}
		}
		if fileRow == "" {
			t.Fatal("the file-session row was not rendered")
		}
		if strings.Contains(fileRow, "Allow file always") {
			t.Fatalf("row = %q", fileRow)
		}
	})

	tw(t, paPromptFile, "omits directory grants when the directory is not grantable", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "cat /secret.txt", DirGrantable: boolPtr(false), AlwaysEnabled: boolPtr(true)}, &zero)
		rendered := promptText(component, 100)
		for _, want := range []string{"Allow once", "Allow file this session", "Deny"} {
			if !strings.Contains(rendered, want) {
				t.Fatalf("rendered = %q, missing %q", rendered, want)
			}
		}
		if strings.Contains(rendered, "Allow directory") {
			t.Fatalf("rendered = %q", rendered)
		}
	})

	tw(t, paPromptFile, "reduces to allow-once and deny for an ungrantable directory target", func(t *testing.T) {
		component := newPathPrompt(t, false, PathAccessPromptOptions{DirGrantable: boolPtr(false), AlwaysEnabled: boolPtr(true)}, &zero)
		rendered := promptText(component, 100)
		if !strings.Contains(rendered, "Allow once") || !strings.Contains(rendered, "Deny") {
			t.Fatalf("rendered = %q", rendered)
		}
		if strings.Contains(rendered, "Allow directory") {
			t.Fatalf("rendered = %q", rendered)
		}
	})

	t.Run("selects $result with the $key shortcut", func(t *testing.T) {
		for _, tc := range []struct{ key, result string }{
			{"o", "allow-file-once"}, {"f", "allow-file-session"}, {"F", "allow-file-always"},
			{"d", "allow-dir-session"}, {"D", "allow-dir-always"},
		} {
			component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true)}, &zero)
			if answer, _ := component.HandleInput(tc.key); answer != tc.result {
				t.Fatalf("%q = %q, want %q", tc.key, answer, tc.result)
			}
		}
	})

	tw(t, paPromptFile, "ignores shortcuts for omitted directory grants", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{Command: "ls /", DirGrantable: boolPtr(false), AlwaysEnabled: boolPtr(true)}, &zero)
		if answer, done := component.HandleInput("d"); done {
			t.Fatalf("d = %q", answer)
		}
		if answer, done := component.HandleInput("D"); done {
			t.Fatalf("D = %q", answer)
		}
	})

	tw(t, paPromptFile, "keeps tab navigation linear", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true)}, &zero)
		component.HandleInput("\t")
		if answer, _ := component.HandleInput("\r"); answer != "allow-file-session" {
			t.Fatalf("answer = %q", answer)
		}
	})

	tw(t, paPromptFile, "moves right to the next option", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true)}, &zero)
		component.HandleInput("\x1b[C")
		if answer, _ := component.HandleInput("\r"); answer != "allow-file-session" {
			t.Fatalf("answer = %q", answer)
		}
	})

	tw(t, paPromptFile, "moves left to the previous option", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true)}, &zero)
		component.HandleInput("\x1b[D")
		if answer, _ := component.HandleInput("\r"); answer != "deny" {
			t.Fatalf("answer = %q", answer)
		}
	})

	tw(t, paPromptFile, "moves down to the next option", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true)}, &zero)
		component.HandleInput("\x1b[B")
		if answer, _ := component.HandleInput("\r"); answer != "allow-file-session" {
			t.Fatalf("answer = %q", answer)
		}
	})

	tw(t, paPromptFile, "moves up to the previous option", func(t *testing.T) {
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true)}, &zero)
		component.HandleInput("\x1b[A")
		if answer, _ := component.HandleInput("\r"); answer != "deny" {
			t.Fatalf("answer = %q", answer)
		}
	})

	tw(t, paPromptFile, "ignores approvals until input has been quiet", func(t *testing.T) {
		now := int64(0)
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true), InputGuardMs: 600}, &now)
		for _, key := range []string{"o", "f", "d", "F", "D", "\r"} {
			if answer, done := component.HandleInput(key); done {
				t.Fatalf("%q answered %q", key, answer)
			}
		}
		now = 600
		if answer, _ := component.HandleInput("o"); answer != "allow-file-once" {
			t.Fatalf("answer = %q", answer)
		}
	})

	tw(t, paPromptFile, "stays locked while keys keep arriving", func(t *testing.T) {
		now := int64(0)
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true), InputGuardMs: 600}, &now)
		for i := 0; i < 20; i++ {
			now += 300
			if answer, done := component.HandleInput("d"); done {
				t.Fatalf("answered %q while keys kept arriving", answer)
			}
		}
	})

	tw(t, paPromptFile, "ignores deny until input has been quiet", func(t *testing.T) {
		now := int64(0)
		component := newPathPrompt(t, true, PathAccessPromptOptions{AlwaysEnabled: boolPtr(true), InputGuardMs: 600}, &now)
		if answer, done := component.HandleInput("\x1b"); done {
			t.Fatalf("answered %q while not armed", answer)
		}
		now = 600
		if answer, _ := component.HandleInput("\x1b"); answer != "deny" {
			t.Fatalf("answer = %q", answer)
		}
	})
}
