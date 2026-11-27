package guardrails

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Dangerous command matchers for the permission gate
// (src/core/commands/dangerous.ts).
//
// Built-in patterns match structurally on the parsed words of each command, so
// `echo 'rm -rf /'` is not a hit while `$(rm -rf /)` is. Configured patterns are
// substring or regex tests against the whole command string.

// StructuralMatcher returns a description when the command's words are
// dangerous, and "" otherwise.
type StructuralMatcher func(words []string) string

// DangerousCommandMatch is one hit.
type DangerousCommandMatch struct {
	Description string
	Pattern     string
}

// DangerousCommandCheckOptions is the input to checkDangerousCommand.
type DangerousCommandCheckOptions struct {
	Command            string
	Patterns           []CompiledPattern
	UseBuiltinMatchers bool
	FallbackPatterns   []PatternConfig
}

func hasArg(words []string, prefix string) bool {
	for _, w := range words {
		if strings.HasPrefix(w, prefix) {
			return true
		}
	}
	return false
}

// hasShortFlag matches a short flag alone or inside a grouped form (-rf, -Rfv).
func hasShortFlag(words []string, flag string) bool {
	for _, w := range words {
		if w == "-"+flag {
			return true
		}
		if strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, flag) {
			return true
		}
	}
	return false
}

func hasLongOption(words []string, option string) bool {
	for _, w := range words {
		if w == "--"+option {
			return true
		}
	}
	return false
}

func firstWord(words []string) string {
	if len(words) == 0 {
		return ""
	}
	return words[0]
}

// =============================================================================
// File/Directory Destruction
// =============================================================================

func rmMatcher(words []string) string {
	if firstWord(words) != "rm" {
		return ""
	}
	recursive := hasShortFlag(words, "r") || hasShortFlag(words, "R") ||
		hasLongOption(words, "recursive") || hasLongOption(words, "dir")
	force := hasShortFlag(words, "f") || hasLongOption(words, "force")
	if recursive && force {
		return "recursive force delete"
	}
	return ""
}

func shredMatcher(words []string) string {
	if firstWord(words) == "shred" {
		return "secure file overwrite"
	}
	return ""
}

// =============================================================================
// Privilege Escalation
// =============================================================================

func sudoMatcher(words []string) string {
	if firstWord(words) == "sudo" {
		return "superuser command"
	}
	return ""
}

func doasMatcher(words []string) string {
	if firstWord(words) == "doas" {
		return "privileged command execution"
	}
	return ""
}

func pkexecMatcher(words []string) string {
	if firstWord(words) == "pkexec" {
		return "privileged command execution"
	}
	return ""
}

// =============================================================================
// Disk/Filesystem Operations
// =============================================================================

func ddMatcher(words []string) string {
	if firstWord(words) != "dd" {
		return ""
	}
	if hasArg(words, "of=") {
		return "disk write operation"
	}
	return ""
}

func mkfsMatcher(words []string) string {
	cmd := firstWord(words)
	if cmd == "mkfs" || strings.HasPrefix(cmd, "mkfs.") {
		return "filesystem format"
	}
	return ""
}

func wipefsMatcher(words []string) string {
	if firstWord(words) == "wipefs" {
		return "filesystem signature wipe"
	}
	return ""
}

func blkdiscardMatcher(words []string) string {
	if firstWord(words) == "blkdiscard" {
		return "block device discard"
	}
	return ""
}

// =============================================================================
// Disk Partitioning
// =============================================================================

func fdiskMatcher(words []string) string {
	switch firstWord(words) {
	case "fdisk", "sfdisk", "cfdisk":
		return "disk partitioning"
	}
	return ""
}

func partedMatcher(words []string) string {
	switch firstWord(words) {
	case "parted", "sgdisk":
		return "disk partitioning"
	}
	return ""
}

// =============================================================================
// Permission Changes
// =============================================================================

var worldWritableModes = map[string]bool{
	"777": true, "0777": true, "a+rwx": true, "ugo+rwx": true,
	"7777": true, "1777": true,
}

func chmodMatcher(words []string) string {
	if firstWord(words) != "chmod" {
		return ""
	}
	recursive := hasShortFlag(words, "R") || hasLongOption(words, "recursive")
	if !recursive {
		return ""
	}
	for _, w := range words {
		if worldWritableModes[w] {
			return "insecure recursive permissions"
		}
	}
	return ""
}

func chownMatcher(words []string) string {
	if firstWord(words) != "chown" {
		return ""
	}
	if hasShortFlag(words, "R") || hasLongOption(words, "recursive") {
		return "recursive ownership change"
	}
	return ""
}

// =============================================================================
// Container Escape / Dangerous Container Operations
// =============================================================================

func anyWord(words []string, pred func(string) bool) bool {
	for _, w := range words {
		if pred(w) {
			return true
		}
	}
	return false
}

func containerMatcher(words []string) string {
	cmd := firstWord(words)
	if cmd != "docker" && cmd != "podman" {
		return ""
	}
	if len(words) < 2 {
		return ""
	}
	if sub := words[1]; sub != "run" && sub != "create" {
		return ""
	}

	hostPrefix := func(name string) func(string) bool {
		return func(w string) bool { return strings.HasPrefix(w, "--"+name+"=host") }
	}

	switch {
	case anyWord(words, func(w string) bool {
		return w == "--privileged" || strings.HasPrefix(w, "--privileged=")
	}):
		return "container with privileged mode"
	case anyWord(words, hostPrefix("pid")):
		return "container with host PID namespace"
	case anyWord(words, hostPrefix("network")):
		return "container with host network"
	case anyWord(words, hostPrefix("userns")):
		return "container with host user namespace"
	case anyWord(words, hostPrefix("uts")):
		return "container with host UTS namespace"
	case anyWord(words, hostPrefix("ipc")):
		return "container with host IPC"
	case anyWord(words, func(w string) bool {
		return strings.HasPrefix(w, "-v/:") ||
			strings.HasPrefix(w, "-v/>=") ||
			strings.HasPrefix(w, "--volume=/:") ||
			strings.HasPrefix(w, "--mount=type=bind,source=/,")
	}):
		return "container with root filesystem mount"
	case anyWord(words, func(w string) bool {
		return strings.Contains(w, "/var/run/docker.sock") ||
			strings.Contains(w, "/run/docker.sock") ||
			strings.Contains(w, "/var/run/podman.sock") ||
			strings.Contains(w, "/run/podman.sock")
	}):
		return "container with docker socket access"
	}
	return ""
}

// builtinMatchers is ordered: earlier matchers take precedence.
var builtinMatchers = []StructuralMatcher{
	rmMatcher,
	shredMatcher,
	sudoMatcher,
	doasMatcher,
	pkexecMatcher,
	ddMatcher,
	mkfsMatcher,
	wipefsMatcher,
	blkdiscardMatcher,
	fdiskMatcher,
	partedMatcher,
	chmodMatcher,
	chownMatcher,
	containerMatcher,
}

// builtinKeywordPatterns are the configured patterns the structural matchers
// already cover; after a clean parse they are skipped to avoid a substring hit
// on quoted text.
var builtinKeywordPatterns = map[string]bool{
	"rm -rf": true, "sudo": true, "dd of=": true, "mkfs.": true,
	"chmod -R 777": true, "chown -R": true, "doas": true, "pkexec": true,
	"shred": true, "wipefs": true, "blkdiscard": true, "fdisk": true,
	"parted": true, "docker run --privileged": true,
}

// matchDangerousCommandWords returns the first structural match.
func matchDangerousCommandWords(words []string) *DangerousCommandMatch {
	for _, matcher := range builtinMatchers {
		if description := matcher(words); description != "" {
			pattern := firstWord(words)
			if pattern == "" {
				pattern = "unknown"
			}
			return &DangerousCommandMatch{Description: description, Pattern: pattern}
		}
	}
	return nil
}

// matchBuiltinDangerous is the structural pass used by checkDangerousCommand.
func matchBuiltinDangerous(words []string) *DangerousCommandMatch {
	if len(words) == 0 {
		return nil
	}
	for _, matcher := range builtinMatchers {
		if description := matcher(words); description != "" {
			return &DangerousCommandMatch{Description: description, Pattern: "(structural)"}
		}
	}
	return nil
}

// patternDescription fills in an empty description with the pattern itself.
func patternDescription(config PatternConfig) string {
	if config.Description != "" {
		return config.Description
	}
	return config.Pattern
}

// parseRecovering parses with error recovery, reporting whether the parse came
// back clean. Upstream uses the same contract (@aliou/sh recoverErrors).
//
// A script whose heredoc *delimiter word* contains an expansion (`<<$EOF`) is
// rejected outright by mvdan.cc/sh (POSIX forbids it) while @aliou/sh parses
// it. Left alone that fails open: `rm -r -f /important <<$EOF` would report no
// statements and no structural match. The retry below neutralises only the
// delimiter word, so the heredoc body is still consumed as a body and the
// preceding command is matched exactly as upstream matches it.
func parseRecovering(command string) (file *syntax.File, clean bool) {
	file, err := parseBash(command)
	if err == nil {
		return file, true
	}
	if rewritten, ok := neutraliseHeredocExpansions(command); ok {
		if retried, retryErr := parseBash(rewritten); retryErr == nil {
			return retried, true
		}
	}
	return file, false
}

func parseBash(command string) (*syntax.File, error) {
	parser := syntax.NewParser(syntax.RecoverErrors(10), syntax.Variant(syntax.LangBash))
	return parser.Parse(strings.NewReader(command), "")
}

// neutraliseHeredocExpansions rewrites a heredoc delimiter word that mvdan.cc/sh
// rejects but @aliou/sh accepts, so the script parses and the preceding command
// is matched the way upstream matches it.
//
// `$NAME`/`${NAME}` becomes the bare name, keeping the body delimited by its
// real terminator. A word holding a command substitution or backticks is
// single-quoted, which keeps it literal (upstream treats it as literal text, so
// `<<$(rm -rf x)` must never be executed) and still matches its terminator line.
func neutraliseHeredocExpansions(command string) (string, bool) {
	var b strings.Builder
	changed := false
	for i := 0; i < len(command); i++ {
		if command[i] != '<' || i+1 >= len(command) || command[i+1] != '<' {
			b.WriteByte(command[i])
			continue
		}
		opEnd := i + 2
		b.WriteString("<<")
		if opEnd < len(command) && command[opEnd] == '-' {
			b.WriteByte('-')
			opEnd++
		}
		for opEnd < len(command) && (command[opEnd] == ' ' || command[opEnd] == '\t') {
			b.WriteByte(command[opEnd])
			opEnd++
		}
		wordEnd := heredocWordEnd(command, opEnd)
		word := command[opEnd:wordEnd]
		b.WriteString(neutraliseHeredocWord(word, &changed))
		i = wordEnd - 1
	}
	return b.String(), changed
}

// heredocWordEnd returns the end of a heredoc delimiter word, keeping a
// balanced `$(...)` together so its spaces do not split it.
func heredocWordEnd(command string, start int) int {
	i := start
	for i < len(command) {
		c := command[i]
		if c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '&' || c == '|' {
			return i
		}
		if c == '$' && i+1 < len(command) && command[i+1] == '(' {
			depth := 0
			for ; i < len(command); i++ {
				if command[i] == '(' {
					depth++
				} else if command[i] == ')' {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
			}
			continue
		}
		i++
	}
	return i
}

func neutraliseHeredocWord(word string, changed *bool) string {
	if !strings.ContainsAny(word, "$`") {
		return word
	}
	*changed = true
	if strings.Contains(word, "$(") || strings.Contains(word, "`") {
		if strings.Contains(word, "'") {
			return word
		}
		return "'" + word + "'"
	}
	name := strings.TrimSuffix(strings.TrimPrefix(word, "${"), "}")
	return strings.TrimPrefix(name, "$")
}

// checkDangerousCommand decides whether a command string is dangerous.
func checkDangerousCommand(options DangerousCommandCheckOptions) *DangerousCommandMatch {
	file, parsedCleanly := parseRecovering(options.Command)

	if options.UseBuiltinMatchers {
		if file != nil && len(file.Stmts) > 0 {
			var match *DangerousCommandMatch
			WalkCommands(file, func(cmd *syntax.CallExpr, _ []*syntax.Redirect) bool {
				// Compound-node redirect callbacks carry no words.
				if cmd == nil {
					return false
				}
				words := make([]string, 0, len(cmd.Args))
				for _, arg := range cmd.Args {
					words = append(words, wordToString(arg))
				}
				if found := matchBuiltinDangerous(words); found != nil {
					match = found
					return true
				}
				return false
			}, true)
			if match != nil {
				return match
			}
		}
		if !parsedCleanly {
			for _, pattern := range options.FallbackPatterns {
				if strings.Contains(options.Command, pattern.Pattern) {
					return &DangerousCommandMatch{Description: patternDescription(pattern), Pattern: pattern.Pattern}
				}
			}
		}
	}

	for _, compiled := range options.Patterns {
		source := compiled.Source
		if options.UseBuiltinMatchers && parsedCleanly && !source.Regex &&
			builtinKeywordPatterns[source.Pattern] {
			continue
		}
		if compiled.Test(options.Command) {
			return &DangerousCommandMatch{Description: patternDescription(source), Pattern: source.Pattern}
		}
	}
	return nil
}
