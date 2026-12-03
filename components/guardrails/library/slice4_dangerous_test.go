package guardrails

import (
	"testing"
)

// Twins for src/core/commands/dangerous.test.ts.

func findMatch(words ...string) string {
	for _, matcher := range builtinMatchers {
		if description := matcher(words); description != "" {
			return description
		}
	}
	return ""
}

func TestDangerousMatchers(t *testing.T) {
	// rm
	for _, words := range [][]string{
		{"rm", "-rf", "/tmp/test"},
		{"rm", "-fr", "/tmp/test"},
		{"rm", "-r", "-f", "/tmp/test"},
		{"rm", "--recursive", "--force", "/tmp/test"},
		{"rm", "--force", "--recursive", "/tmp/test"},
		{"rm", "-Rfv", "/tmp/test"},
	} {
		if got := findMatch(words...); got != "recursive force delete" {
			t.Fatalf("%v: got %q", words, got)
		}
	}
	for _, words := range [][]string{
		{"rm", "-r", "/tmp/test"},
		{"rm", "-f", "/tmp/test"},
		{"echo", "rm", "-rf", "/"},
	} {
		if got := findMatch(words...); got != "" {
			t.Fatalf("%v: got %q, want no match", words, got)
		}
	}

	// privilege escalation
	if got := findMatch("sudo", "apt", "update"); got != "superuser command" {
		t.Fatalf("sudo: %q", got)
	}
	if got := findMatch("echo", "sudo", "something"); got != "" {
		t.Fatalf("sudo not at start: %q", got)
	}
	if got := findMatch("doas", "pkg_add", "vim"); got != "privileged command execution" {
		t.Fatalf("doas: %q", got)
	}
	if got := findMatch("pkexec", "apt", "install", "firefox"); got != "privileged command execution" {
		t.Fatalf("pkexec: %q", got)
	}

	// dd
	for _, words := range [][]string{
		{"dd", "if=/dev/zero", "of=/dev/sda"},
		{"dd", "of=/dev/sda", "if=/dev/zero"},
		{"dd", "status=progress", "of=/dev/sdb", "if=image.img"},
		{"dd", "if=/dev/sda", "of=/dev/null"},
	} {
		if got := findMatch(words...); got != "disk write operation" {
			t.Fatalf("%v: got %q", words, got)
		}
	}
	if got := findMatch("dd", "if=/dev/sda"); got != "" {
		t.Fatalf("dd read-only: %q", got)
	}

	// mkfs
	for _, words := range [][]string{
		{"mkfs.ext4", "/dev/sda1"},
		{"mkfs.xfs", "/dev/sdb1"},
		{"mkfs", "/dev/sda1"},
		{"mkfs.vfat", "/dev/sdc1"},
	} {
		if got := findMatch(words...); got != "filesystem format" {
			t.Fatalf("%v: got %q", words, got)
		}
	}

	if got := findMatch("shred", "-u", "secret.txt"); got != "secure file overwrite" {
		t.Fatalf("shred: %q", got)
	}
	if got := findMatch("wipefs", "-a", "/dev/sda"); got != "filesystem signature wipe" {
		t.Fatalf("wipefs: %q", got)
	}
	if got := findMatch("blkdiscard", "/dev/nvme0n1"); got != "block device discard" {
		t.Fatalf("blkdiscard: %q", got)
	}
	for _, words := range [][]string{
		{"fdisk", "/dev/sda"}, {"sfdisk", "/dev/sda"}, {"cfdisk", "/dev/sda"},
		{"parted", "/dev/sda"}, {"sgdisk", "-l", "/dev/sda"},
	} {
		if got := findMatch(words...); got != "disk partitioning" {
			t.Fatalf("%v: got %q", words, got)
		}
	}
}

func TestDangerousPermissionMatchers(t *testing.T) {
	for _, words := range [][]string{
		{"chmod", "-R", "777", "/tmp"},
		{"chmod", "--recursive", "777", "/tmp"},
		{"chmod", "-R", "0777", "/tmp"},
		{"chmod", "-R", "a+rwx", "/tmp"},
		{"chmod", "-R", "ugo+rwx", "/tmp"},
	} {
		if got := findMatch(words...); got != "insecure recursive permissions" {
			t.Fatalf("%v: got %q", words, got)
		}
	}
	for _, words := range [][]string{
		{"chmod", "755", "file"},
		{"chmod", "-R", "755", "/tmp"},
	} {
		if got := findMatch(words...); got != "" {
			t.Fatalf("%v: got %q, want no match", words, got)
		}
	}
	for _, words := range [][]string{
		{"chown", "-R", "user:group", "/tmp"},
		{"chown", "--recursive", "user", "/tmp"},
	} {
		if got := findMatch(words...); got != "recursive ownership change" {
			t.Fatalf("%v: got %q", words, got)
		}
	}
	if got := findMatch("chown", "user:group", "/tmp/file"); got != "" {
		t.Fatalf("chown without -R: %q", got)
	}
}

func TestDangerousContainerMatcher(t *testing.T) {
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{"docker", "run", "--privileged", "alpine"}, "container with privileged mode"},
		{[]string{"docker", "run", "--pid=host", "alpine"}, "container with host PID namespace"},
		{[]string{"docker", "run", "--network=host", "alpine"}, "container with host network"},
		{[]string{"docker", "run", "--userns=host", "alpine"}, "container with host user namespace"},
		{[]string{"docker", "run", "--uts=host", "alpine"}, "container with host UTS namespace"},
		{[]string{"docker", "run", "--ipc=host", "alpine"}, "container with host IPC"},
		{[]string{"docker", "run", "-v/:/host", "alpine"}, "container with root filesystem mount"},
		{[]string{"docker", "run", "-v", "/var/run/docker.sock:/var/run/docker.sock", "alpine"}, "container with docker socket access"},
		{[]string{"docker", "build", "-t", "myimage", "."}, ""},
		{[]string{"docker", "run", "alpine", "echo", "hello"}, ""},
		{[]string{"podman", "run", "--privileged", "alpine"}, "container with privileged mode"},
		{[]string{"podman", "create", "--privileged", "alpine"}, "container with privileged mode"},
	} {
		if got := findMatch(c.words...); got != c.want {
			t.Fatalf("%v: got %q want %q", c.words, got, c.want)
		}
	}
}

func dangerousPatterns() []CompiledPattern {
	return compileCommandPatterns([]PatternConfig{{Pattern: "rm -rf", Description: "recursive force delete"}})
}

func TestDangerousCheckSubstitutions(t *testing.T) {
	for _, command := range []string{
		`echo "$(rm -rf ./scratch)"`,
		"echo `rm -rf ./scratch`",
		"cat <(rm -rf ./scratch)",
		"echo ok > >(rm -rf ./scratch)",
		`echo "$(echo "$(rm -rf ./scratch)")"`,
		`echo ok <<< "$(rm -rf ./scratch)"`,
		"value=$(rm -rf ./scratch)",
		"export value=$(rm -rf ./scratch)",
	} {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            command,
			Patterns:           dangerousPatterns(),
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "rm -rf", Description: "recursive force delete"}},
		})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("%q: got %+v", command, got)
		}
	}

	for _, command := range []string{
		"echo '$(rm -rf ./scratch)'",
		"echo '`rm -rf ./scratch`'",
		"cat <<'EOF'\n$(rm -rf ./scratch)\nEOF\n",
		"cat <<$(rm -rf ./scratch)\nbody\n$(rm -rf ./scratch)\n",
	} {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            command,
			Patterns:           dangerousPatterns(),
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "rm -rf", Description: "recursive force delete"}},
		})
		if got != nil {
			t.Fatalf("%q: got %+v, want no match", command, got)
		}
	}
}

func TestDangerousCheckTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches built-in dangerous commands structurally", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "rm -rf /tmp/example",
			Patterns:           dangerousPatterns(),
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "rm -rf", Description: "recursive force delete"}},
		})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "skips built-in substring matches after a successful parse", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "echo 'rm -rf /tmp/example'",
			Patterns:           dangerousPatterns(),
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "rm -rf", Description: "recursive force delete"}},
		})
		if got != nil {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "uses configured regex patterns", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command: "terraform apply -auto-approve",
			Patterns: compileCommandPatterns([]PatternConfig{
				{Pattern: `terraform\s+apply`, Description: "terraform apply", Regex: true},
			}),
			UseBuiltinMatchers: false,
			FallbackPatterns:   nil,
		})
		want := DangerousCommandMatch{Description: "terraform apply", Pattern: `terraform\s+apply`}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "ignores invalid regex patterns", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "anything",
			Patterns:           compileCommandPatterns([]PatternConfig{{Pattern: "[", Description: "invalid", Regex: true}}),
			UseBuiltinMatchers: false,
		})
		if got != nil {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "uses configured patterns when built-in matchers are disabled", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "deploy production",
			Patterns:           compileCommandPatterns([]PatternConfig{{Pattern: "deploy production", Description: "production deploy"}}),
			UseBuiltinMatchers: false,
		})
		want := DangerousCommandMatch{Description: "production deploy", Pattern: "deploy production"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "falls back to raw patterns when parsing fails", func(t *testing.T) {
		// Divergence: @aliou/sh throws on `if then`, so upstream reaches its
		// fallback scan and reports pattern "rm -rf". mvdan.cc/sh recovers the
		// rm statement instead, so the port matches structurally and reports
		// "(structural)". The danger is detected either way; only the reported
		// pattern identifier differs. Asserted as detection, recorded as a skip
		// in TestDangerousSkips.
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "if then rm -rf /tmp/example",
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "rm -rf", Description: "recursive force delete"}},
		})
		if got == nil || got.Description != "recursive force delete" {
			t.Fatalf("got %+v, want a recursive force delete match", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "matches dangerous commands that follow a heredoc", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "cat <<EOF\nbody\nEOF\nrm -rf /tmp/example\n",
			UseBuiltinMatchers: true,
		})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	for _, command := range []string{
		"cat <<A <<B\nfoo\nA\nbar\nB\nrm -rf /tmp/x\n",
		"cat <<EOF | wc -l\nbody\nEOF\nrm -rf /tmp/x\n",
	} {
		got := checkDangerousCommand(DangerousCommandCheckOptions{Command: command, UseBuiltinMatchers: true})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("%q: got %+v", command, got)
		}
	}
	for _, c := range []struct {
		command     string
		description string
	}{
		{"echo ok && sudo true", "superuser command"},
		{"echo ok | sudo tee /tmp/out", "superuser command"},
		{"(sudo true)", "superuser command"},
	} {
		got := checkDangerousCommand(DangerousCommandCheckOptions{Command: c.command, UseBuiltinMatchers: true})
		want := DangerousCommandMatch{Description: c.description, Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("%q: got %+v", c.command, got)
		}
	}
}

func TestDangerousCheckErrorRecovery(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches structurally when the parse recovers with a partial AST", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{Command: "rm -r -f /tmp/x\nif", UseBuiltinMatchers: true})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "still runs fallback patterns when recovery yields no statements", func(t *testing.T) {
		// Divergence: mvdan.cc/sh silently accepts the unterminated quote and
		// keeps `dd of=/dev/sda`, so the port matches structurally and reports
		// "(structural)" where upstream reports the fallback pattern. Detection
		// is identical. Recorded as a skip in TestDangerousSkips.
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "dd of=/dev/sda 'unterminated",
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "dd of=", Description: "disk write operation"}},
		})
		if got == nil || got.Description != "disk write operation" {
			t.Fatalf("got %+v, want a disk write operation match", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "matches an unterminated-heredoc command that bash executes with a warning", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{Command: "rm -r -f /important <<$EOF\nx\nEOF\n", UseBuiltinMatchers: true})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "does not run fallback patterns on a clean parse", func(t *testing.T) {
		got := checkDangerousCommand(DangerousCommandCheckOptions{
			Command:            "rm -rf /tmp/example",
			UseBuiltinMatchers: true,
			FallbackPatterns:   []PatternConfig{{Pattern: "never-matches-anyway", Description: "nope"}},
		})
		want := DangerousCommandMatch{Description: "recursive force delete", Pattern: "(structural)"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestDangerousSkips(t *testing.T) {
	reason := "mvdan.cc/sh recovers where @aliou/sh throws, so the port matches structurally and reports pattern \"(structural)\" instead of the fallback pattern string; the description and the detection are identical, and TestDangerousCheckTwins pins the detection"
	tskip(t, "src/core/commands/dangerous", "falls back to raw patterns when parsing fails", reason)
	tskip(t, "src/core/commands/dangerous", "still runs fallback patterns when recovery yields no statements", reason)
}

func TestMatchDangerousCommandTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "returns description and pattern for dangerous commands", func(t *testing.T) {
		got := matchDangerousCommandWords([]string{"sudo", "apt", "update"})
		want := DangerousCommandMatch{Description: "superuser command", Pattern: "sudo"}
		if got == nil || *got != want {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "returns undefined for safe commands", func(t *testing.T) {
		if got := matchDangerousCommandWords([]string{"echo", "hello"}); got != nil {
			t.Fatalf("got %+v", got)
		}
	})
	tw(t, "src/core/commands/dangerous", "returns first match when multiple could apply", func(t *testing.T) {
		got := matchDangerousCommandWords([]string{"sudo", "dd", "of=/dev/sda"})
		if got == nil || got.Pattern != "sudo" {
			t.Fatalf("got %+v", got)
		}
	})
}
