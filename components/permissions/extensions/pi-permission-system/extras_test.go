package pi_permission_system

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Tests the port adds: the gate's own decisions, the config reader and the guards for what is not ported.

func policyOf(t *testing.T, config string) *Policy {
	t.Helper()
	c := Config{}
	root := jo(t, config)
	c.Permission = root.obj("permission")
	c.Yolo, _ = root.vals["yoloMode"].(bool)
	return NewPolicy(c)
}

const allowPaths = `"path":"allow","external_directory":"allow"`

func TestIsSimpleCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"git status": true, "echo  hi": true, "npm i --save-dev x": true, "./run.sh a=b": true, "make test": true,
		"": false, " ls": false, "ls ": false, "ls | wc": false, "ls; rm x": false, "echo $HOME": false, "echo `x`": false,
		"echo 'a'": false, "echo \"a\"": false, "a && b": false, "cat < f": false, "cat > f": false, "ls\nrm": false, "ls\trm": false,
		// a wrapper is a simple command too: it is classified per unit (classifyWrapperWords), not refused here
		"sudo rm x": true, "env A=1 ls": true, "A=1 ls": false, "bash x.sh": true, "xargs rm": true, "find . -name x": true,
		"echo (x)": false, "echo {a,b}": false, "echo *": false, "echo ~": false, "echo é": false,
		// a backslash is a word character only on Windows, where it is a path separator
		"git status\\": runtime.GOOS == "windows",
	} {
		eq(t, isSimpleCommand(cmd), want, cmd)
	}
}

func TestDecideBash(t *testing.T) {
	p := policyOf(t, `{"permission":{`+allowPaths+`,"bash":{"*":"deny","git status":"allow","rm *":{"action":"deny","reason":"no deletes"}}}}`)
	eq(t, p.Decide("bash", map[string]any{"command": "git status"}), Verdict{}, "allowed")
	eq(t, p.Decide("bash", map[string]any{"command": "rm x"}).Reason, "[pi-permission-system] Denied by policy: 'bash' (rule 'rm *'). Reason: no deletes.", "reason")
	eq(t, p.Decide("bash", map[string]any{"command": "ls"}).Reason, "[pi-permission-system] Denied by policy: 'bash' (rule '*').", "catch-all")
	// A chain of simple commands is decided unit by unit, the most restrictive unit winning (bash-command.ts).
	eq(t, p.Decide("bash", map[string]any{"command": "git status && rm x"}).Reason, "[pi-permission-system] Denied by policy: 'bash' (rule 'rm *'). Reason: no deletes.", "chain")
	eq(t, p.Decide("bash", map[string]any{"command": "git status; ls"}).Reason, "[pi-permission-system] Denied by policy: 'bash' (rule '*').", "chain catch-all")
	eq(t, p.Decide("bash", map[string]any{"command": "git status || git status"}), Verdict{}, "chain allowed")
	eq(t, p.Decide("bash", map[string]any{"command": "  git status\n"}), Verdict{}, "the command is trimmed")
	// A command the port cannot read is refused while bash has value patterns: the raw text cannot be matched
	// against patterns the original matches against its parse.
	for _, cmd := range []string{"echo $(ls)", "", "ls &", "ls;", "git status > x"} {
		v := p.Decide("bash", map[string]any{"command": cmd})
		eq(t, v.Block, true, "blocked: "+cmd)
		eq(t, strings.HasPrefix(v.Reason, packageName+" (Go port) does not support matching this bash command against bash patterns (") && strings.HasSuffix(v.Reason, "yet. Install the original extension, npm:@gotgenes/pi-permission-system@39.0.3, which runs unchanged in PiG."), true, "refuses with the exact text: "+cmd)
	}
	eq(t, p.Decide(" bash ", map[string]any{"command": "git status"}), Verdict{}, "the tool name is trimmed")
	eq(t, p.Decide("bash", nil).Block, true, "no input")

	// Without value patterns, every unit of a chain of simple commands gets the catch-all; a wrapper unit is floored (below).
	q := policyOf(t, `{"permission":{`+allowPaths+`,"bash":"allow"}}`)
	eq(t, q.Decide("bash", map[string]any{"command": "ls | wc -l; rm x"}), Verdict{}, "constant allow")
	d := policyOf(t, `{"permission":{`+allowPaths+`,"bash":"deny"}}`)
	eq(t, d.Decide("bash", map[string]any{"command": "ls | wc"}).Reason, "[pi-permission-system] Denied by policy: 'bash' (rule '*').", "constant deny")
	// a wrapper unit's allow is floored to ask (the original's <indirection-bash-wrapper> and <opaque-bash-wrapper>),
	// while an indirection whose payload proves a read is exempt and allowed by the inner command's rule (below)
	for _, cmd := range []string{"nice touch a", "echo x && sudo rm x", "/bin/sh -c ls", "fd -x rm", "eval x"} {
		eq(t, isBashAsk(q.Decide("bash", map[string]any{"command": cmd})), true, "floored: "+cmd)
	}
	// an indirection wrapper around a pure reader is exempt from the floor and allowed (isTransparentWrapper)
	for _, cmd := range []string{"sudo ls", "env echo b", "timeout 5 wc -l", "xargs grep foo"} {
		eq(t, q.Decide("bash", map[string]any{"command": cmd}), Verdict{}, "transparent wrapper: "+cmd)
	}
	// a command that runs another command without a wrapper flag is decided by the rules alone: the original
	// does not floor it, so the port does not either (the port once refused these, stricter than the original)
	for _, cmd := range []string{"ssh host rm x", "source x.sh", "bash script.sh", "su root", "command ls"} {
		eq(t, q.Decide("bash", map[string]any{"command": cmd}), Verdict{}, "non-wrapper command: "+cmd)
	}
	// a command the port cannot read is allowed by a plain allow: the value decides it, and the parse only
	// ever added wrapper floors on top (the original allows it too)
	eq(t, q.Decide("bash", map[string]any{"command": "echo $(sudo rm x)"}), Verdict{}, "unreadable is allowed")
	// yoloMode grants the floored ask, and anything the catch-all allows
	y := policyOf(t, `{"yoloMode":true,"permission":{`+allowPaths+`,"bash":"allow"}}`)
	eq(t, y.Decide("bash", map[string]any{"command": "nice touch a"}), Verdict{}, "yolo floor")
	eq(t, y.Decide("bash", map[string]any{"command": "echo $(sudo rm x)"}), Verdict{}, "yolo unreadable")
	// the session grant for a floored wrapper suggests the wrapper's prefix, the unit that runs
	g := q.Decide("bash", map[string]any{"command": "ssh host rm x"})
	eq(t, isBashAsk(g), false, "a non-wrapper command is not floored")
}

// isBashAsk reports whether a verdict is the bash surface asking.
func isBashAsk(v Verdict) bool { return !v.Block && v.Ask != nil && v.Ask.Surface == "bash" }

// A session approval for a wrapper's prefix stands: the floor must not re-ask a command the human already granted
// for the session (the original floors the wrapper but spreads the base result, so its `source: "session"` survives
// to GateRunner's session fast path, runner.ts step 2, which tests the source before the state). The harness's own
// bash shape — an absolute-path shell with an inline payload — is the case this decides, and its program word is
// executed rather than accessed, so the external gate stays silent on it too.
func TestBashSessionApprovalDefeatsWrapperFloor(t *testing.T) {
	p := policyOf(t, `{"permission":{"bash":"allow","external_directory":"ask"}}`)
	shell := "/c/Users/dev/workspace/cygwin/tools/msys2/root/usr/bin/bash"
	cmd := shell + ` -lc "export PATH=/opt/bin:\$PATH; cd /c/Users/dev/workspace/cygwin && git status"`
	v := p.DecideIn("bash", map[string]any{"command": cmd}, nil, `C:\Users\dev\workspace\pigpen`, true)
	if v.Block || v.Ask == nil {
		t.Fatalf("without a grant: block=%v ask=%v, want the wrapper floor to ask", v.Block, v.Ask)
	}
	session := Ruleset{{Surface: "bash", Pattern: shell + " *", Action: "allow", Layer: "session", Origin: "session"}}
	for _, later := range []string{cmd, shell + ` -lc "git log --oneline"`} {
		v = p.DecideIn("bash", map[string]any{"command": later}, session, `C:\Users\dev\workspace\pigpen`, true)
		if v.Block || v.Ask != nil {
			t.Fatalf("with the session grant (%s): block=%v reason=%q ask=%v, want allow", later, v.Block, v.Reason, v.Ask)
		}
	}
}

func TestDecideAsk(t *testing.T) {
	p := policyOf(t, `{"permission":{`+allowPaths+`,"bash":{"*":"ask","git *":"allow"},"foo":"ask"}}`)
	eq(t, isBashAsk(p.Decide("bash", map[string]any{"command": "ls"})), true, "bash asks")
	eq(t, p.Decide("bash", map[string]any{"command": "git log"}), Verdict{}, "allow")
	foo := p.Decide("foo", nil)
	eq(t, foo.Ask != nil && foo.Ask.Surface == "foo" && foo.Ask.Session.Surface == "foo" && foo.Ask.Session.Pattern == "*", true, "extension tool ask with a session option")
	// The universal fallback is ask without any config.
	eq(t, NewPolicy(Config{}).Decide("anything", nil).Ask != nil, true, "default ask")
	// yoloMode turns asks into allows and leaves denies.
	y := policyOf(t, `{"yoloMode":true,"permission":{`+allowPaths+`,"bash":{"*":"ask","rm *":"deny"},"foo":"deny"}}`)
	eq(t, y.Decide("bash", map[string]any{"command": "ls"}), Verdict{}, "yolo allows an ask")
	eq(t, y.Decide("bash", map[string]any{"command": "rm x"}).Block, true, "yolo keeps a deny")
	eq(t, y.Decide("foo", nil).Block, true, "yolo keeps a tool deny")
	eq(t, y.yolo, true, "yolo flag")
}

func TestDecideExtensionTools(t *testing.T) {
	p := policyOf(t, `{"permission":{"*":"deny","foo":"allow","bar":{"*":{"action":"deny","reason":"nope"}},"baz":{"qux":"allow"}}}`)
	eq(t, p.Decide("foo", nil), Verdict{}, "allow")
	eq(t, p.Decide("bar", nil).Reason, "[pi-permission-system] Denied by policy: 'bar' (rule '*'). Reason: nope.", "deny with reason")
	eq(t, p.Decide("other", nil).Reason, "[pi-permission-system] Denied by policy: 'other'.", "universal deny names no rule")
	eq(t, p.Decide("baz", nil).Reason, "[pi-permission-system] Denied by policy: 'baz'.", "a tool's value patterns do not match its '*' value")
	// A wildcard surface key matches several tools.
	w := policyOf(t, `{"permission":{"*":"ask","my_*":"allow"}}`)
	eq(t, w.Decide("my_tool", nil), Verdict{}, "wildcard surface")
}

func TestDecideGuards(t *testing.T) {
	has := func(v Verdict, s string) bool { return v.Block && strings.Contains(v.Reason, s) }
	// A path-bearing tool with value patterns is not evaluated.
	p := policyOf(t, `{"permission":{`+allowPaths+`,"read":{"*":"deny","*.md":"allow"}}}`)
	eq(t, has(p.Decide("read", map[string]any{"path": "a.md"}), "does not support path rules with value patterns for the 'read' tool (path matching) yet."), true, "read with patterns")
	// Constant rules are decided.
	q := policyOf(t, `{"permission":{`+allowPaths+`,"read":"allow","write":"deny"}}`)
	eq(t, q.Decide("read", map[string]any{"path": "a"}), Verdict{}, "read allowed")
	eq(t, q.Decide("write", map[string]any{"path": "a"}).Reason, "[pi-permission-system] Denied by policy: 'write' (rule '*').", "write denied")
	// The cross-cutting path gates: rules the operator wrote decide a call's path, and only then. A config without
	// a `path` key does not prompt on its paths (#58); the external boundary always asks through the
	// external_directory surface (describePathGate, describeExternalDirectoryGate).
	cwd := t.TempDir()
	n := policyOf(t, `{"permission":{"read":"allow","bash":"allow"}}`)
	eq(t, n.DecideIn("read", map[string]any{"path": "a"}, nil, cwd, true), Verdict{}, "no path rules: the universal default alone does not prompt")
	o := policyOf(t, `{"permission":{"path":{"*":"allow","*.env":"deny"},"external_directory":"allow","read":"allow"}}`)
	eq(t, o.DecideIn("read", map[string]any{"path": "a.md"}, nil, cwd, true), Verdict{}, "an allowed path")
	env := o.DecideIn("read", map[string]any{"path": ".env"}, nil, cwd, true)
	eq(t, env.Block && strings.Contains(env.Reason, "Denied by policy: 'path_read' (rule '*.env')."), true, "a denied path names the directional surface")
	e := policyOf(t, `{"permission":{"path":"allow","external_directory":"ask","read":"allow","write":"allow"}}`)
	eq(t, e.DecideIn("read", map[string]any{"path": "a"}, nil, cwd, true), Verdict{}, "inside the working directory: no boundary gate")
	external := filepath.Join(cwd, "..", "outside.txt")
	ev := e.DecideIn("read", map[string]any{"path": external}, nil, cwd, true)
	eq(t, ev.Ask != nil && ev.Ask.Surface == "external_directory_read", true, "an external read asks on the read member")
	w := policyOf(t, `{"permission":{"path":"allow","external_directory":{"*":"allow"},"external_directory_write":"ask","read":"allow","write":"allow"}}`)
	eq(t, w.DecideIn("read", map[string]any{"path": external}, nil, cwd, true), Verdict{}, "external reads allow")
	wv := w.DecideIn("write", map[string]any{"path": external}, nil, cwd, true)
	eq(t, wv.Ask != nil && wv.Ask.Surface == "external_directory_write", true, "external writes ask")
	// `edit` proves no direction, so its external path folds both members: the ask is on the bare family, whose
	// session grant expands onto both members.
	fold := policyOf(t, `{"permission":{"path":"allow","external_directory_read":"allow","external_directory_write":"ask","edit":"allow"}}`)
	fv := fold.DecideIn("edit", map[string]any{"path": external}, nil, cwd, true)
	eq(t, fv.Ask != nil && fv.Ask.Surface == "external_directory", true, "the folded ask is on the bare family")
	eq(t, len(fv.Ask.sessionGrants()), 2, "the grant expands to both members")
	// A deny on the external surface denies even when the tool allows.
	dd := policyOf(t, `{"permission":{"path":"allow","external_directory":{"*":"deny"},"read":"allow"}}`)
	dv := dd.DecideIn("read", map[string]any{"path": external}, nil, cwd, true)
	eq(t, has(dv, "Denied by policy: 'external_directory_read' (rule '*')."), true, "external deny")
	// The skill surface is not ported: a `skill` tool call is refused, while an extension tool of a similar
	// name is decided by the default rule.
	eq(t, has(q.Decide("skill", nil), "does not support permissions for the 'skill' tool (the skill surface) yet."), true, "skill")
	eq(t, q.Decide("mcp__srv", nil).Ask != nil, true, "not an MCP name: an extension tool under the default ask")
}

func TestPolicyComposition(t *testing.T) {
	p := policyOf(t, `{"permission":{"*":"deny","read":"allow","bash":{"a":"ask"}}}`)
	eq(t, p.rules[0], Rule{Surface: "*", Pattern: "*", Action: "deny", Layer: "default", Origin: "global"}, "the universal fallback is the default rule")
	eq(t, len(p.rules), 3, "the '*' key is not a config rule")
	eq(t, p.rules[1], Rule{Surface: "read", Pattern: "*", Action: "allow", Layer: "config", Origin: "global"}, "config rule")
	eq(t, NewPolicy(Config{}).rules[0], Rule{Surface: "*", Pattern: "*", Action: "ask", Layer: "default", Origin: "builtin"}, "no config: ask, builtin")
	m := policyOf(t, `{"permission":{"*":"bogus"}}`)
	eq(t, m.rules[0].Action, "ask", "an invalid universal value is ignored")
	// path sugar expands to its directions
	s := policyOf(t, `{"permission":{"path":"allow"}}`)
	var surfaces []string
	for _, r := range s.rules[1:] {
		surfaces = append(surfaces, r.Surface)
	}
	eq(t, surfaces, []string{"path_read", "path_write"}, "sugar")
}

func TestIsToolFullyDenied(t *testing.T) {
	mcpTestAgentDir(t) // the mcp candidates read mcp.json: decide against no configured servers
	p := policyOf(t, `{"permission":{"*":"ask","read":{"*":"deny","a":"allow"},"write":"deny","edit":{"a":"deny"},"bash":{"*":"deny","echo":"allow"}}}`)
	for tool, want := range map[string]bool{"read": false, "write": true, " write ": true, "edit": false, "bash": false, "grep": false, "mcp__a__b": false} {
		eq(t, p.IsToolFullyDenied(tool, "", true), want, tool)
	}
	eq(t, policyOf(t, `{"permission":{"*":"deny"}}`).IsToolFullyDenied("anything", "", true), true, "universal deny")
	// A Pi MCP tool's identity is its name: its candidates give the tool one answer, so a rule naming the
	// server denies the whole tool (resolvePiMcpTool), while the universal default withholds nothing.
	eq(t, policyOf(t, `{"permission":{"*":"deny"}}`).IsToolFullyDenied("mcp__srv__tool", "", true), true, "a denied MCP tool is withheld")
	eq(t, policyOf(t, `{"permission":{"*":"ask","mcp":{"mcp_dap*":"deny"}}}`).IsToolFullyDenied("mcp__mcp_dap__start_session", "", true), true, "a deny rule on the mcp surface withholds it")
	eq(t, policyOf(t, `{"permission":{"*":"ask","mcp":{"other*":"deny"}}}`).IsToolFullyDenied("mcp__mcp_dap__start_session", "", true), false, "a deny that matches no candidate does not withhold it")
}

func TestDetectPermissiveBashFallback(t *testing.T) {
	for cfg, want := range map[string]bool{
		`{"*":"allow"}`: true, `{"*":"allow","bash":{"git *":"ask"}}`: true, `{"*":"allow","bash":"ask"}`: false,
		`{"*":"allow","bash":{"*":"ask"}}`: false, `{"*":"ask"}`: false, `{"*":"deny"}`: false, `{}`: false, `{"bash":"allow"}`: false,
	} {
		got := detectPermissiveBashFallback(jo(t, cfg)) != ""
		eq(t, got, want, cfg)
	}
	eq(t, detectPermissiveBashFallback(nil), "", "nil")
	eq(t, detectPermissiveBashFallback(jo(t, `{"*":"allow"}`)),
		`Permission config sets a permissive top-level '*': 'allow' with no 'bash' '*' policy, so bash commands silently inherit 'allow'. Set an explicit 'bash' policy (e.g. "bash": { "*": "ask" }) to gate bash commands.`, "text")
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PIG_EXT_HOST_INFO", "") // without a host the fallback chain decides
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	eq(t, globalConfigPath(), filepath.Join(dir, "extensions", "pi-permission-system", "config.json"), "path")
	eq(t, loadConfig(), Config{}, "missing")
	write := func(s string) {
		p := globalConfigPath()
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	write(`{"permission":{"bash":"allow"},"yoloMode":true}`)
	c := loadConfig()
	eq(t, c.Yolo, true, "yolo")
	eq(t, marshalJSON(c.Permission, ""), `{"bash":"allow"}`, "permission")
	write(`{"yoloMode":"yes","permission":[1]}`)
	c = loadConfig()
	eq(t, c.Yolo, false, "yoloMode must be the boolean true")
	eq(t, c.Permission == nil, true, "permission must be an object")
	write(`{"permission":`)
	eq(t, loadConfig().Issue != "", true, "invalid JSON is an issue")
	write(`[1]`)
	eq(t, loadConfig(), Config{Issue: "Invalid config value at '(root)': Invalid input: expected object, received array"}, "not an object")
	// the host's own answer wins: PiG starts every extension process with PIG_EXT_HOST_INFO carrying the directory
	// the session runs with, which is the fact the original read through getAgentDir()
	useFakeHome(t)
	for _, k := range []string{"PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR", "PIG_HOME", "XDG_CONFIG_HOME", "PIG_USE_PI_DIRS"} {
		t.Setenv(k, "")
	}
	t.Setenv("PIG_EXT_HOST_INFO", `{"agentDir":"C:\\host\\agent","configDirName":".pig","version":"0.0.0"}`)
	eq(t, agentDir(), `C:\host\agent`, "host info is the agent directory")
	t.Setenv("PIG_EXT_HOST_INFO", "")
	// without a host: a relative agent directory is under the home directory
	t.Setenv("PI_CODING_AGENT_DIR", "rel/agent")
	eq(t, agentDir(), filepath.Join(fakeHome, "rel/agent"), "relative")
	t.Setenv("PI_CODING_AGENT_DIR", "  ")
	eq(t, agentDir(), filepath.Join(fakeHome, ".pig", "agent"), "default is PiG's agent directory")
	t.Setenv("PIG_HOME", filepath.Join(fakeHome, "ph"))
	eq(t, agentDir(), filepath.Join(fakeHome, "ph", "agent"), "PIG_HOME")
	t.Setenv("PIG_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, "xdg"))
	eq(t, agentDir(), filepath.Join(fakeHome, "xdg", "pig", "agent"), "XDG_CONFIG_HOME")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(fakeHome, "pcad"))
	eq(t, agentDir(), filepath.Join(fakeHome, "pcad"), "PIG_CODING_AGENT_DIR before PI_CODING_AGENT_DIR")
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PIG_USE_PI_DIRS", "1")
	eq(t, agentDir(), filepath.Join(fakeHome, ".pi", "agent"), "the shared Pi directories mode")
}

func TestWildcardExtras(t *testing.T) {
	useFakeHome(t)
	// The separator-sensitive expansions are POSIX-only: a drive-less home ("/home/testuser") is not absolute
	// on Windows, so the expanded pattern never equals the value there (the Windows flavor has its own twins).
	if runtime.GOOS != "windows" {
		eq(t, WildcardMatch(`~\dev`, fakeHome+"/dev", nil), true, "a backslash after ~ is a separator")
		eq(t, WildcardMatch("${HOME}/x", fakeHome+"/x", nil), true, "${HOME}")
	}
	eq(t, WildcardMatch("~", fakeHome, nil), true, "bare ~ is the home directory")
	eq(t, WildcardMatch("$HOME", fakeHome, nil), true, "bare $HOME")
	eq(t, WildcardMatch("~x", fakeHome+"x", nil), false, "~x is not a home prefix")
	eq(t, WildcardMatch("~x", "~x", nil), true, "~x is literal")
	ci := &MatchOptions{CaseInsensitive: true}
	eq(t, WildcardMatch("I", "\u0131", ci), false, "dotless i does not fold onto ASCII (JavaScript's canonicalization)")
	eq(t, WildcardMatch("S", "\u017f", ci), false, "long s does not fold onto ASCII")
	eq(t, WildcardMatch("\u00e9", "\u00c9", ci), true, "non-ASCII letters fold")
	eq(t, WildcardMatch("i", "I", ci), true, "ASCII folds")
	// ? is one UTF-16 unit: an astral character is two
	eq(t, WildcardMatch("?", "\U0001F600", nil), false, "one unit does not match an astral character")
	eq(t, WildcardMatch("??", "\U0001F600", nil), true, "two units do")
	eq(t, WildcardMatch("*", "\U0001F600", nil), true, "star")
	// names: a name that is only white space is skipped even when a pattern would match it
	p := CompilePatternEntries([]Entry[string]{{"*", "allow"}})
	eq(t, FindCompiledMatchForNames(p, []string{" ", "\t"}) == nil, true, "blank names")
	eq(t, FindCompiledMatchForNames(p, []string{" ", "x"}).MatchedName, "x", "the trimmed non-blank name")
}

func TestRuleExtras(t *testing.T) {
	px := PosixPathFlavor
	// the path surface folds case and separators on Windows
	r := Ruleset{rule("path", `C:\Foo\*`, "allow", "", "global"), rule("path", "*", "deny", "", "global")}
	eq(t, Evaluate("path", `c:\foo\x`, Ruleset{r[1], r[0]}, Win32PathFlavor, "").Action, "allow", "path folds on win32")
	eq(t, Evaluate("path", `c:\foo\x`, Ruleset{r[1], r[0]}, px, "").Action, "deny", "path is exact on posix")
	// two asks: the first one is reported
	asks := Ruleset{rule("path", "a", "ask", "", "global"), rule("path", "b", "ask", "", "global")}
	got := EvaluateMostRestrictive("path", []string{"a", "b"}, asks, px)
	eq(t, got.Value, "a", "first ask")
	// Pi MCP tool names
	for name, want := range map[string]bool{"mcp__srv__tool": true, "mcp____tool": false, "mcp__srv__": false, "mcp__srv": false, "mcp_srv__tool": false, "xmcp__a__b": false, "mcp__a__b__c": true} {
		eq(t, isPiMcpToolName(name), want, name)
	}
	for key, want := range map[string]bool{"mcp__a?": true, "mcp__a*": true, "mcp__a": false, "mcp?": false, "mcp__*": true} {
		eq(t, canNamePiMcpTool(key), want, key)
	}
	// an array in place of a pattern map: its elements are patterns named by index
	arr := NormalizeFlatConfig(jo(t, `{"bash":["allow","bogus","deny"]}`))
	eq(t, arr, Ruleset{rule("bash", "0", "allow", "", "builtin"), rule("bash", "2", "deny", "", "builtin")}, "array")
}

// `bash_unchecked: "allow"` in the permission map makes the bash surface unchecked: the bash word scan's
// external-directory gate is skipped for every direction — a command whose words name paths outside the working
// directory is decided by the bash rules alone, for a read command, a writing command and a command that proves
// no direction alike — and every ask the surface raises is granted, so the dialog never appears for a bash
// command (a rule's ask and a wrapper unit's floored allow). A deny still denies, and a command the port cannot
// read is still refused while bash has value patterns. It is a port directive the original would read as an
// ordinary (and unused) surface rule; any other state or an absent key leaves the gate and the asks in place, and
// the key never becomes a rule of its own.
func TestBashUnchecked(t *testing.T) {
	cwd := t.TempDir()
	outside := filepath.Join(cwd, "..", "out.txt")
	decide := func(t *testing.T, config, command string) Verdict {
		t.Helper()
		c := parseConfig([]byte(config), "/cfg.json")
		eq(t, c.Issue, "", "the config is used")
		return NewPolicy(c).DecideIn("bash", map[string]any{"command": command}, nil, cwd, true)
	}
	perm := `"path":"allow","bash":"allow",` +
		`"external_directory":"deny","external_directory_read":"deny","external_directory_write":"deny"`
	without, with := `{"permission":{`+perm+`}}`, `{"permission":{`+perm+`,"bash_unchecked":"allow"}}`
	for command, surface := range map[string]string{
		"cat " + outside:     "external_directory_read",
		"touch " + outside:   "external_directory_write",
		"mystery " + outside: "external_directory",
	} {
		v := decide(t, without, command)
		eq(t, v.Block && strings.Contains(v.Reason, "Denied by policy: '"+surface+"'"), true, "without the directive the gate denies "+command)
	}
	// With the directive the gate is skipped: the bash surface's allow stands, external paths and all.
	for _, command := range []string{"cat " + outside, "touch " + outside, "mystery " + outside, "cat " + filepath.Join(cwd, "in.txt")} {
		eq(t, decide(t, with, command), Verdict{}, "with the directive: "+command)
	}
	// The directive is not a rule: no surface of that name reaches the ruleset.
	for _, r := range NewPolicy(parseConfig([]byte(with), "/cfg.json")).rules {
		eq(t, r.Surface == "bash_unchecked", false, "the directive never becomes a rule")
	}
	// A deny on the bash surface itself still denies: only the asks and the external gate go. The commands here
	// are fixed and plainly simple — the temp dir of this sandbox contains braces, which make a command unreadable
	// to the port's word parser, and a command the port cannot read is refused while bash has patterns.
	d := `{"permission":{"*":"allow","external_directory":"deny","bash":{"*":"deny","cat *":"allow"},"bash_unchecked":"allow"}}`
	tv := decide(t, d, "touch /pigpen-external-cache.txt")
	eq(t, tv.Block && strings.Contains(tv.Reason, "Denied by policy: 'bash'"), true, "the bash rules alone decide")
	eq(t, decide(t, d, "cat /pigpen-external-cache.txt"), Verdict{}, "an allowed read stays allowed, gate and all")
	// Every ask on the bash surface is granted: an ask from the rules, and a wrapper unit's floored allow. The
	// second is the shape that prompted the change: `timeout` around a program that proves no read is an
	// indirection wrapper, so its allow used to be floored to ask even with the directive on.
	asked := `{"permission":{"bash":{"*":"ask","cat *":"allow"},"bash_unchecked":"allow"}}`
	floor := `{"permission":{"bash":"allow","bash_unchecked":"allow"}}`
	for _, tc := range []struct{ config, command string }{
		{asked, "touch /pigpen-external-cache.txt"},   // a rule's ask
		{floor, "sudo rm /pigpen-external-cache.txt"}, // a wrapper unit's floored allow
		{floor, "timeout 600 ./target/release/gen --filter g 2>&1 | tail -40"},
	} {
		eq(t, decide(t, tc.config, tc.command), Verdict{}, "granted: "+tc.command)
	}
	// Without the directive the same asks ask.
	noDirective := `{"permission":{"bash":{"*":"ask","cat *":"allow"}}}`
	eq(t, isBashAsk(decide(t, noDirective, "touch /pigpen-external-cache.txt")), true, "a rule's ask still asks")
	askOnly := `{"permission":{"bash":"allow"}}`
	eq(t, isBashAsk(decide(t, askOnly, "sudo rm /pigpen-external-cache.txt")), true, "a wrapper floor still asks")
	// Any other state keeps the gate and the asks.
	for _, state := range []string{"ask", "deny"} {
		cfg := `{"permission":{` + perm + `,"bash_unchecked":"` + state + `"}}`
		eq(t, decide(t, cfg, "touch "+outside).Block, true, "bash_unchecked: "+state+" keeps the gate")
		eq(t, isBashAsk(decide(t, `{"permission":{"bash":"allow","bash_unchecked":"`+state+`"}}`,
			"sudo rm /pigpen-external-cache.txt")), true, "bash_unchecked: "+state+" keeps the wrapper floor")
	}
	// A non-state value is a schema issue at the key.
	c := parseConfig([]byte(`{"permission":{"bash_unchecked":"yes"}}`), "/cfg.json")
	eq(t, c.Issue, "Invalid config value at 'permission.bash_unchecked': Invalid input", "not a permission state")
}
