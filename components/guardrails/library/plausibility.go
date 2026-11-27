package guardrails

import (
	"regexp"
	"strings"
)

// Command-agnostic filters that keep non-path argv tokens from being reported
// as filesystem access (src/core/paths/plausibility.ts). They key on token
// shape and filesystem state, not on command identity, so they cover CLIs
// nobody enumerated.
//
// Safety model, unchanged: only outside-workspace candidates are filtered;
// forcePath tokens (redirect targets, -o/-f values) bypass these; and a command
// that creates the missing parent directories is never suppressed.

var (
	urlScheme     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*://`)
	remoteTarget  = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:`)
	wildcardSeg   = regexp.MustCompile(`(?:^|/)\.\.\.(?:/|$)`)
	envAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// hasNonPathShape reports a token whose shape rules it out as a local path.
func hasNonPathShape(token string) bool {
	return urlScheme.MatchString(token) || remoteTarget.MatchString(token) || wildcardSeg.MatchString(token)
}

// pathCreatingCommands create missing parent directories, so a not-yet-existing
// destination is a real access rather than a misparsed identifier.
var pathCreatingCommands = map[string]bool{
	"7z": true, "cp": true, "curl": true, "dd": true, "git": true,
	"install": true, "ln": true, "mkdir": true, "mktemp": true, "mv": true,
	"rsync": true, "tar": true, "tee": true, "touch": true, "unzip": true,
	"wget": true, "zip": true,
}

var transparentPrefixes = map[string]bool{
	"command": true, "doas": true, "env": true, "nice": true, "nohup": true,
	"shx": true, "sudo": true, "time": true, "xargs": true,
}

var packageRunners = map[string]bool{"bunx": true, "npx": true, "pipx": true, "uvx": true}

var subcommandRunners = map[string][]string{
	"pnpm": {"dlx", "exec"},
	"yarn": {"dlx", "exec"},
	"npm":  {"exec"},
}

// effectiveCommandName resolves the command that actually runs, looking through
// wrappers: `sudo mkdir -p /exfil/data` and `npx mkdir -p /exfil/data` are
// `mkdir`, or existence suppression would hide a directory they create.
func effectiveCommandName(commandName string, args []string) string {
	if commandName == "" {
		return ""
	}
	cmd := normalizeCommand(commandName)
	rest := args

	for hops := 0; hops < 3; hops++ {
		var next string
		switch {
		case transparentPrefixes[cmd]:
			index := -1
			for i, arg := range rest {
				if !strings.HasPrefix(arg, "-") && !envAssignment.MatchString(arg) {
					index = i
					break
				}
			}
			if index == -1 {
				return cmd
			}
			next = rest[index]
			rest = rest[index+1:]
		case packageRunners[cmd]:
			index := -1
			for i, arg := range rest {
				if !strings.HasPrefix(arg, "-") {
					index = i
					break
				}
			}
			if index == -1 {
				return cmd
			}
			next = rest[index]
			rest = rest[index+1:]
		case subcommandRunners[cmd] != nil:
			index := -1
			for i, arg := range rest {
				matched := false
				for _, sub := range subcommandRunners[cmd] {
					if arg == sub {
						matched = true
					}
				}
				if matched {
					index = i
					break
				}
			}
			if index == -1 || index+1 >= len(rest) {
				return cmd
			}
			next = rest[index+1]
			if index+2 <= len(rest) {
				rest = rest[index+2:]
			} else {
				rest = nil
			}
		default:
			return cmd
		}

		if next == "" {
			return cmd
		}
		cmd = normalizeCommand(versionStripped(next))
	}
	return cmd
}

// versionStripped drops a package version pin: `ctx7@latest`, `cowsay@1.2.3`.
func versionStripped(token string) string {
	if i := strings.LastIndexByte(token, '@'); i > 0 && !strings.Contains(token[i+1:], "/") {
		if stripped := token[:i]; stripped != "" {
			return stripped
		}
	}
	return token
}

func createsPaths(commandName string) bool {
	if commandName == "" {
		return false
	}
	return pathCreatingCommands[normalizeCommand(commandName)]
}

// notScanned names too common as subcommands to scan for (`npm install`,
// `brew install`). They still count as the resolved command.
var notScanned = map[string]bool{"install": true}

// commandCreatesPaths reports whether a path-creating command appears anywhere
// in the command's words. Wrapper options that take a value (`env -C /tmp`,
// `xargs -I {}`) defeat effectiveCommandName, and scanning fails in the safe
// direction: a false hit only costs an extra candidate.
func commandCreatesPaths(commandName string, args []string) bool {
	if createsPaths(effectiveCommandName(commandName, args)) {
		return true
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") || strings.ContainsAny(arg, `/\`) || envAssignment.MatchString(arg) {
			continue
		}
		lower := strings.ToLower(arg)
		if notScanned[lower] {
			continue
		}
		if pathCreatingCommands[lower] {
			return true
		}
	}
	return false
}

// isImplausibleLocalPath reports an absolute path that is unlikely to be a real
// target because neither it nor its parent directory exists. Reads that matter
// target files that already exist; writes into a missing directory fail unless
// the command creates parents (commandCreatesPaths).
func isImplausibleLocalPath(absPath string, pathExists func(string) bool) bool {
	// ponytail: a drive-rooted path ("D:/Code/app") is only stat-able on
	// Windows, so existence cannot settle it on a POSIX host. Upstream runs this
	// under node, where such a token is relative and therefore in-workspace and
	// unfiltered; skipping suppression reproduces that outcome. Upgrade by
	// gating on runtime.GOOS == "windows" if a POSIX caller ever passes drive
	// paths on purpose.
	if len(absPath) >= 2 && isDriveLetter(absPath[0]) && absPath[1] == ':' {
		return false
	}
	if pathExists(absPath) {
		return false
	}
	parent := dirSlash(absPath)
	if parent == absPath {
		return false // the filesystem root itself
	}
	// A top-level entry is always plausible: its parent is the root, which
	// always exists. Keeps `rm -rf /nope` and `mkdir /exfil` visible.
	if dirSlash(parent) == parent {
		return false
	}
	return !pathExists(parent)
}

func normalizeCommand(command string) string {
	if i := strings.LastIndexByte(command, '/'); i != -1 {
		command = command[i+1:]
	}
	return strings.ToLower(command)
}

// dirSlash is node's path.dirname for POSIX paths (and drive paths).
func dirSlash(p string) string {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		// A drive path's parent is the drive root, not the bare "D:".
		if parent := p[:i]; len(parent) == 2 && isDriveLetter(parent[0]) && parent[1] == ':' {
			return parent + "/"
		}
		return p[:i]
	}
	if i := strings.LastIndexByte(p, '/'); i == 0 {
		return "/"
	}
	if len(p) >= 2 && isDriveLetter(p[0]) && p[1] == ':' {
		return p[:2] + "/"
	}
	return "."
}
