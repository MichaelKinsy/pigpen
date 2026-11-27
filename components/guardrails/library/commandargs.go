package guardrails

import (
	"regexp"
	"strings"
)

// Classification of a command's argv into path candidates
// (src/core/shell/command-args.ts).
//
// Only a handful of categories are special-cased, and each exists for a
// structural reason no shape or filesystem heuristic can recover:
//
//  0. `xargs` runs a nested command, so its argv is re-classified as that
//     command's argv.
//  1. Interpreters — the program text is an opaque argv token that hides real
//     filesystem access (`python3 -c 'open("/etc/passwd")'`). Security
//     critical: this is the defence against the wrapper bypass (issue #76).
//  2. `find` — its expression grammar mixes roots, patterns and shell
//     punctuation, and a stray `\` resolves to the drive root on Windows
//     (issue #79).
//  3. Delimiter arguments (`cut -d /`, `sort -t /`, `tr / :`) — the value is
//     literally `/`, which exists, so no existence check can reject it.
//  4. Commands with no file operands at all (`echo`, `printf`, `tr`).
//  5. Remote command runners (`ssh`, `kubectl`) — argv naming paths on another
//     machine must not read as local access.
//  6. Search tools — the first non-option positional is the search pattern.
//
// Everything else returns every token and is filtered downstream by shape and
// plausibility checks in extractBashPathCandidates.

// ClassifiedArg is one argv token with what the caller knows about it.
type ClassifiedArg struct {
	Token string
	// ForcePath: the token is a path even if it does not look like one
	// (redirect targets, -o/-f values).
	ForcePath bool
	// ProgramText: the token came from interpreter program text.
	ProgramText bool
	// RecurseShell: the token is an embedded shell program; re-parse it.
	RecurseShell bool
}

func classifyCommandArgs(command string, args []string) []ClassifiedArg {
	cmd := normalizeCommand(command)

	switch {
	case cmd == "xargs":
		return classifyXargsArgs(args)
	case cmd == "find" || cmd == "gfind":
		return classifyFindArgs(args)
	case isInterpreter(cmd):
		return classifyInterpreterArgs(cmd, args)
	case searchCommands[cmd]:
		return classifySearchArgs(args)
	case cmd == "git":
		return classifyGitArgs(args)
	case cmd == "cut":
		return skipOptionValues(args, map[string]bool{"-d": true, "--delimiter": true})
	case cmd == "sort":
		return skipOptionValues(args, map[string]bool{"-t": true, "--field-separator": true})
	case noFileOperandCommands[cmd]:
		return nil
	case cmd == "ssh":
		// Every ssh argv token past its own options runs remotely, and the
		// options are names, not local paths; without an ssh option table even
		// `-i` identity files cannot be located reliably.
		return nil
	case cmd == "kubectl":
		// kubectl passes argv after `--` to the container command.
		for i, arg := range args {
			if arg == "--" {
				return tokenArgs(args[:i])
			}
		}
		return tokenArgs(args)
	default:
		return tokenArgs(args)
	}
}

func tokenArgs(args []string) []ClassifiedArg {
	out := make([]ClassifiedArg, len(args))
	for i, a := range args {
		out[i] = ClassifiedArg{Token: a}
	}
	return out
}

// noFileOperandCommands take no file operands at all (POSIX: `echo
// [ARGUMENT]...`, `printf FORMAT [ARGUMENT]...`, `tr STRING1 STRING2`), so a
// token naming a protected file is data, never access.
var noFileOperandCommands = map[string]bool{"echo": true, "printf": true, "tr": true}

// takesNoFileOperands reports a command whose argv can never contain a file
// operand.
func takesNoFileOperands(command string) bool {
	return noFileOperandCommands[normalizeCommand(command)]
}

var searchCommands = map[string]bool{"grep": true, "egrep": true, "fgrep": true, "rg": true}

var searchPatternOptions = map[string]bool{"--regexp": true, "--file": true}

var searchValueOptions = map[string]bool{
	"--after-context": true, "--before-context": true, "--context": true,
	"--max-count": true, "--max-depth": true, "--threads": true,
	"--glob": true, "--type": true, "--type-not": true,
}

var searchValueLetters = map[byte]bool{
	'e': true, 'f': true, 'A': true, 'B': true, 'C': true,
	'm': true, 'g': true, 't': true, 'T': true,
}

func isOption(arg string) bool {
	return strings.HasPrefix(arg, "-") && arg != "-" && arg != "--"
}

func classifySearchArgs(args []string) []ClassifiedArg {
	var out []ClassifiedArg
	patternGiven, optionsEnded := false, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !optionsEnded && arg == "--" {
			optionsEnded = true
			continue
		}
		if !optionsEnded && isOption(arg) {
			if strings.HasPrefix(arg, "--") {
				name, value, hasValue := arg, "", false
				if eq := strings.IndexByte(arg, '='); eq != -1 {
					name, value, hasValue = arg[:eq], arg[eq+1:], true
				}
				switch {
				case searchPatternOptions[name]:
					patternGiven = true
					if name == "--file" {
						file := value
						if !hasValue {
							i++
							if i < len(args) {
								file = args[i]
							}
						}
						if file != "" {
							out = append(out, ClassifiedArg{Token: file})
						}
					} else if !hasValue {
						i++
					}
				case searchValueOptions[name] && !hasValue:
					i++
				}
				continue
			}
			letters := arg[1:]
			for j := 0; j < len(letters); j++ {
				letter := letters[j]
				if !searchValueLetters[letter] {
					continue
				}
				value := letters[j+1:]
				if letter == 'e' || letter == 'f' {
					patternGiven = true
					if letter == 'f' {
						file := value
						if file == "" {
							i++
							if i < len(args) {
								file = args[i]
							}
						}
						if file != "" {
							out = append(out, ClassifiedArg{Token: file})
						}
					} else if value == "" {
						i++
					}
				} else if value == "" {
					i++
				}
				break
			}
			continue
		}
		if !patternGiven {
			patternGiven = true
			continue
		}
		out = append(out, ClassifiedArg{Token: arg})
	}
	return out
}

var gitGlobalValueOptions = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true,
	"--namespace": true, "--config-env": true,
}

func classifyGitArgs(args []string) []ClassifiedArg {
	sub := 0
	for sub < len(args) && isOption(args[sub]) {
		if gitGlobalValueOptions[args[sub]] {
			sub++
		}
		sub++
	}
	head := tokenArgs(args[:min(sub+1, len(args))])
	var rest []string
	if sub+1 <= len(args) {
		rest = args[sub+1:]
	}
	var subcommand string
	if sub < len(args) {
		subcommand = args[sub]
	}
	switch subcommand {
	case "grep":
		return append(head, classifySearchArgs(rest)...)
	case "log":
		return append(head, classifyLineRangeArgs(rest, true)...)
	case "blame":
		return append(head, classifyLineRangeArgs(rest, false)...)
	default:
		return append(head, tokenArgs(rest)...)
	}
}

func classifyLineRangeArgs(args []string, rangeHasFile bool) []ClassifiedArg {
	var out []ClassifiedArg
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(out, tokenArgs(args[i+1:])...)
		}
		if !strings.HasPrefix(arg, "-L") {
			out = append(out, ClassifiedArg{Token: arg})
			continue
		}
		lineRange := strings.TrimPrefix(arg, "-L")
		if arg == "-L" {
			i++
			if i < len(args) {
				lineRange = args[i]
			} else {
				lineRange = ""
			}
		}
		colon := strings.LastIndexByte(lineRange, ':')
		if rangeHasFile && colon != -1 {
			out = append(out, ClassifiedArg{Token: lineRange[colon+1:]})
		}
	}
	return out
}

var findPatternOptions = map[string]bool{
	"-name": true, "-iname": true, "-path": true, "-ipath": true,
	"-regex": true, "-iregex": true, "-wholename": true, "-iwholename": true,
}

func classifyFindArgs(args []string) []ClassifiedArg {
	var out []ClassifiedArg
	inExpression := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		// Escaped parens `\(` `\)` arrive as lone `\` words after AST parsing;
		// they are expression operators, never path roots.
		if arg == `\` || arg == "(" || arg == ")" || arg == "!" {
			inExpression = true
			continue
		}
		if !inExpression && !strings.HasPrefix(arg, "-") {
			out = append(out, ClassifiedArg{Token: arg})
			continue
		}
		inExpression = true
		if findPatternOptions[arg] {
			i++
		}
	}
	return out
}

func classifyXargsArgs(args []string) []ClassifiedArg {
	optionsWithValues := map[string]bool{
		"-I": true, "-J": true, "-L": true, "-n": true,
		"-P": true, "-s": true, "-S": true, "-E": true,
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if optionsWithValues[arg] {
			i++
			continue
		}
		if isOption(arg) {
			continue
		}
		return classifyCommandArgs(arg, args[i+1:])
	}
	return nil
}

// shellInterpreters run their -c value as a shell program: re-parse it.
var shellInterpreters = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "dash": true,
	"ksh": true, "mksh": true, "ash": true,
}

// codeInterpreters take inline code flags whose program text is scanned.
var codeInterpreters = map[string]bool{
	"python": true, "python2": true, "python3": true, "node": true,
	"ruby": true, "perl": true, "php": true, "powershell": true, "pwsh": true,
	"lua": true, "lua5.1": true, "lua5.2": true, "lua5.3": true, "lua5.4": true,
	"rscript": true, "oscript": true, "osascript": true,
}

func isInterpreter(cmd string) bool {
	return shellInterpreters[cmd] || codeInterpreters[cmd]
}

// isInterpreterCommand reports a command that runs an arbitrary program given
// on the command line. Such a program can create directories before writing to
// them, so its extracted paths must never be existence-suppressed.
func isInterpreterCommand(command string) bool {
	return isInterpreter(normalizeCommand(command))
}

type interpreterFlags struct {
	codeFlags       map[string]bool
	fileFlags       map[string]bool
	skipFlags       map[string]bool
	shellFamily     bool
	caseInsensitive bool
	bareCodeTokens  bool
}

func interpreterFlagsFor(cmd string) interpreterFlags {
	if cmd == "powershell" || cmd == "pwsh" {
		// PowerShell parameters are case-insensitive with documented aliases:
		// -c/-ca for -Command, -f/-fi for -File, -e/-ec for -EncodedCommand.
		return interpreterFlags{
			codeFlags:       map[string]bool{"-command": true, "-c": true, "-ca": true},
			fileFlags:       map[string]bool{"-file": true, "-f": true, "-fi": true},
			skipFlags:       map[string]bool{"-encodedcommand": true, "-e": true, "-ec": true},
			caseInsensitive: true,
			bareCodeTokens:  true,
		}
	}
	if shellInterpreters[cmd] {
		return interpreterFlags{
			codeFlags:   map[string]bool{"-c": true},
			fileFlags:   map[string]bool{},
			skipFlags:   map[string]bool{},
			shellFamily: true,
		}
	}
	codeFlags := map[string]bool{"-e": true}
	if cmd == "php" {
		codeFlags = map[string]bool{"-r": true}
	} else if strings.HasPrefix(cmd, "python") {
		codeFlags = map[string]bool{"-c": true}
	}
	return interpreterFlags{codeFlags: codeFlags, fileFlags: map[string]bool{}, skipFlags: map[string]bool{}}
}

func classifyInterpreterArgs(cmd string, args []string) []ClassifiedArg {
	flags := interpreterFlagsFor(cmd)
	var out []ClassifiedArg
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag := arg
		if flags.caseInsensitive {
			flag = strings.ToLower(arg)
		}
		if flags.codeFlags[flag] {
			i++
			if i < len(args) && args[i] != "" {
				if flags.shellFamily {
					out = append(out, ClassifiedArg{Token: args[i], RecurseShell: true})
				} else {
					out = append(out, extractPathsFromCode(args[i], flags.bareCodeTokens)...)
				}
			}
			continue
		}
		if flags.fileFlags[flag] {
			if i+1 < len(args) {
				i++
				out = append(out, ClassifiedArg{Token: args[i], ForcePath: true})
			}
			continue
		}
		if flags.skipFlags[flag] {
			i++
			continue
		}
		if isOption(arg) {
			continue
		}
		out = append(out, ClassifiedArg{Token: arg})
	}
	return out
}

func skipOptionValues(args []string, optionsWithValues map[string]bool) []ClassifiedArg {
	var out []ClassifiedArg
	for i := 0; i < len(args); i++ {
		if optionsWithValues[args[i]] {
			i++
			continue
		}
		out = append(out, ClassifiedArg{Token: args[i]})
	}
	return out
}

// codeTokenRegex finds string literals (and, for PowerShell, bare tokens) in an
// embedded program.
var codeTokenRegex = regexp.MustCompile("\"([^\"]+)\"|'([^']+)'|`([^`]+)`|([^\\s\"'`<>|;&(){}\\[\\]]+)")

// arithmeticUse matches a `[` that is an index rather than a list literal.
var arithmeticPrevRune = regexp.MustCompile(`[A-Za-z0-9_$)\]]`)

// extractPathsFromCode tokenizes an embedded program string and returns its
// path-like tokens. Interpreters hide filesystem access inside a program string
// the outer shell parser sees as one argument; scanning it lets path-access
// policies gate the embedded access.
func extractPathsFromCode(code string, bareTokens bool) []ClassifiedArg {
	var out []ClassifiedArg
	for _, match := range codeTokenRegex.FindAllStringSubmatchIndex(code, -1) {
		var quoted, bare string
		for group := 1; group <= 3; group++ {
			if match[2*group] != -1 {
				quoted = code[match[2*group]:match[2*group+1]]
				break
			}
		}
		if match[8] != -1 {
			bare = code[match[8]:match[9]]
		}
		token := quoted
		if token == "" && bareTokens {
			token = bare
		}
		if token == "" || strings.HasPrefix(token, "-") {
			continue
		}
		if !maybePathLike(token) {
			continue
		}
		if quoted == "" {
			out = append(out, ClassifiedArg{Token: token, ProgramText: true})
			continue
		}
		start, end := match[0], match[1]
		before, after := code[:start], code[end:]
		// Skip string concatenation with `+` and array indexing.
		if strings.HasSuffix(strings.TrimRight(before, " \t"), "+") || strings.HasPrefix(strings.TrimLeft(after, " \t"), "+") {
			continue
		}
		if strings.HasSuffix(before, "[") {
			if len(before) >= 2 {
				prev := before[len(before)-2]
				if arithmeticPrevRune.MatchString(string(prev)) {
					continue
				}
			}
		}
		out = append(out, ClassifiedArg{Token: token, ProgramText: true})
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
