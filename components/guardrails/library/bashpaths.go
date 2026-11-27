package guardrails

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Path extraction from a bash command string
// (src/shared/paths/bash-paths.ts).
//
// Best-effort: it walks the AST and returns every path-like candidate, without
// filtering by policy. Outside-workspace candidates are filtered by shape and
// filesystem plausibility so identifier arguments such as
// `ctx7 docs /websites/apisix` do not read as filesystem access; in-workspace
// candidates are returned unfiltered, because checkPathAccess allows them
// anyway and noise there is cheaper than another heuristic.

// maxShellDepth bounds recursion into nested `shell -c` programs, so a deeply
// nested agent-controlled command cannot exhaust the stack.
const maxShellDepth = 3

// ExtractOptions carries the injectable probes of extractBashPathCandidates.
type ExtractOptions struct {
	// Depth is the recursion level of nested shell -c parsing. Internal.
	Depth int
	// PathExists probes the filesystem. Injectable for tests; nil means the
	// real filesystem.
	PathExists func(string) bool
	// Exec expands globs (upstream passes pi.exec). nil skips expansion.
	Exec ExecFn
}

var cdFlags = map[string]bool{"-L": true, "-P": true, "-e": true, "-@": true}

// extractBashPathCandidates returns the absolute path candidates of a bash
// command string.
func extractBashPathCandidates(command, cwd string, options ExtractOptions) []string {
	pathExists := options.PathExists
	if pathExists == nil {
		pathExists = defaultPathExists
	}
	var results []string
	seen := make(map[string]bool)

	add := func(token, dir string, forcePath bool, commandName string, commandArgs []string, programText, mayExpand bool) {
		if token == "" || strings.HasPrefix(token, "-") {
			return
		}
		if !forcePath && !maybePathLike(token) {
			return
		}
		if !forcePath && hasNonPathShape(token) {
			return
		}

		// Suppression is skipped when the token may create its missing parent,
		// or when shell expansion means the filesystem cannot settle it yet.
		skipImplausible := forcePath || mayExpand || programText ||
			commandCreatesPaths(commandName, commandArgs)

		for _, file := range expandCandidate(token, dir, options.Exec) {
			abs := resolveFromCwd(expandHomePath(file), dir)
			// Tokens with repeated separators collapse to the filesystem root,
			// which is never a meaningful prompt target.
			if abs == "/" {
				continue
			}
			if !skipImplausible && !isWithinBoundary(abs, cwd) && isImplausibleLocalPath(abs, pathExists) {
				continue
			}
			if !seen[abs] {
				seen[abs] = true
				results = append(results, abs)
			}
		}
	}

	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return fallbackCandidates(command, cwd, options.Exec, seen, results)
	}

	dir := cwd
	for _, stmt := range flattenAndChains(file.Stmts) {
		// A compound body is walked for its own commands, and a subshell or a
		// background job restores the outer directory afterwards.
		walkOne(stmt, &dir, add, cwd, options, seen, &results)
	}
	return results
}

// walkOne walks one statement's commands and then advances the working
// directory through a `cd`.
func walkOne(stmt *syntax.Stmt, dir *string, add func(string, string, bool, string, []string, bool, bool), cwd string, options ExtractOptions, seen map[string]bool, results *[]string) {
	visit := func(cmd *syntax.CallExpr, redirects []*syntax.Redirect) bool {
		if cmd != nil {
			handleSimpleCommand(cmd, redirects, *dir, add, options, seen, results)
		} else {
			// Compound node redirects belong to no single command.
			for _, r := range redirects {
				if isFdDuplicationRedirect(r) || isHeredocRedirect(r) {
					continue
				}
				add(wordToString(r.Word), *dir, true, "", nil, false, false)
			}
		}
		return false
	}

	if body := compoundBody(stmt.Cmd); body != nil {
		// Redirects of the compound node itself come first, then its body.
		if len(stmt.Redirs) > 0 {
			visit(nil, stmt.Redirs)
		}
		outer := *dir
		for _, inner := range flattenAndChains(body) {
			walkOne(inner, dir, add, cwd, options, seen, results)
		}
		if _, isSubshell := stmt.Cmd.(*syntax.Subshell); isSubshell || stmt.Background {
			*dir = outer
		}
		return
	}

	WalkCommands(&syntax.File{Stmts: []*syntax.Stmt{stmt}}, visit, true)

	if words, ok := cdWords(stmt); ok {
		if next, ok := nextCdDir(words, *dir, cwd, pathExistsFor(options)); ok {
			*dir = next
		}
	}
}

func handleSimpleCommand(cmd *syntax.CallExpr, redirects []*syntax.Redirect, dir string, add func(string, string, bool, string, []string, bool, bool), options ExtractOptions, seen map[string]bool, results *[]string) {
	// Expansion is decided per source word from its AST parts, not from the
	// flattened token: wordToString flattens quoting away, so the `$p` in a
	// single-quoted sed range is literal text that a token-level check would
	// misread as an unexpanded variable.
	expandedTokens := make(map[string]bool)
	for _, word := range cmd.Args {
		if wordHasExpansion(word) {
			expandedTokens[wordToString(word)] = true
		}
	}

	for _, redir := range redirects {
		// Fd duplications (`2>&1`, `<&-`) have no filesystem target; `&>`/`&>>`
		// redirect stdout AND stderr to a real path and are kept.
		if isFdDuplicationRedirect(redir) {
			continue
		}
		// Heredoc delimiters and here-strings are text, not file targets.
		if isHeredocRedirect(redir) {
			continue
		}
		add(wordToString(redir.Word), dir, true, "", nil, false, false)
	}

	words := make([]string, 0, len(cmd.Args))
	for _, arg := range cmd.Args {
		words = append(words, wordToString(arg))
	}

	commandName := ""
	if len(words) > 0 {
		commandName = words[0]
	}
	if commandName == "" {
		// Subshell fragments (e.g. the `\( ... \)` group of a find expression)
		// arrive as commands with no name: the words are flags, patterns and
		// punctuation, not paths.
		for _, word := range words {
			if word == `\` || word == "(" || word == ")" || word == "!" {
				continue
			}
			if strings.HasPrefix(word, "-") && word != "-" && word != "--" {
				continue
			}
			add(word, dir, false, "", nil, false, expandedTokens[word])
		}
		return
	}

	var commandArgs []string
	if len(words) > 1 {
		commandArgs = words[1:]
	}
	for _, arg := range classifyCommandArgs(commandName, commandArgs) {
		if arg.RecurseShell {
			if options.Depth >= maxShellDepth {
				continue
			}
			nested := extractBashPathCandidates(arg.Token, dir, ExtractOptions{
				Depth:      options.Depth + 1,
				PathExists: options.PathExists,
				Exec:       options.Exec,
			})
			for _, abs := range nested {
				if !seen[abs] {
					seen[abs] = true
					*results = append(*results, abs)
				}
			}
			continue
		}
		add(arg.Token, dir, arg.ForcePath, commandName, commandArgs, arg.ProgramText, expandedTokens[arg.Token])
	}
}

// compoundBody returns the statement list of a compound command, or nil when
// the command is not one.
func compoundBody(cmd syntax.Command) []*syntax.Stmt {
	switch c := cmd.(type) {
	case *syntax.Subshell:
		return c.Stmts
	case *syntax.Block:
		return c.Stmts
	case *syntax.IfClause:
		var out []*syntax.Stmt
		out = append(out, c.Cond...)
		out = append(out, c.Then...)
		// The else branch is either a nested IfClause (an `elif`) or a plain
		// statement list; both live in the same field.
		if c.Else != nil {
			out = append(out, c.Else.Cond...)
			out = append(out, c.Else.Then...)
			for inner := c.Else.Else; inner != nil; inner = inner.Else {
				out = append(out, inner.Cond...)
				out = append(out, inner.Then...)
			}
		}
		return out
	case *syntax.WhileClause:
		var out []*syntax.Stmt
		out = append(out, c.Cond...)
		return append(out, c.Do...)
	case *syntax.ForClause:
		return c.Do
	case *syntax.CaseClause:
		var out []*syntax.Stmt
		for _, item := range c.Items {
			out = append(out, item.Stmts...)
		}
		return out
	case *syntax.FuncDecl:
		if body, ok := c.Body.Cmd.(interface{ Stmts() []*syntax.Stmt }); ok {
			return body.Stmts()
		}
		return nil
	default:
		return nil
	}
}

// flattenAndChains expands `a && b` into its operands so a `cd` in the left
// branch is applied before the right one.
func flattenAndChains(stmts []*syntax.Stmt) []*syntax.Stmt {
	var out []*syntax.Stmt
	var visit func(*syntax.Stmt)
	visit = func(stmt *syntax.Stmt) {
		if binary, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && binary.Op == syntax.AndStmt {
			visit(binary.X)
			visit(binary.Y)
			return
		}
		out = append(out, stmt)
	}
	for _, stmt := range stmts {
		visit(stmt)
	}
	return out
}

// cdWords returns the operands of a plain `cd` statement.
func cdWords(stmt *syntax.Stmt) ([]*syntax.Word, bool) {
	if stmt.Background || stmt.Negated {
		return nil, false
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return nil, false
	}
	if wordToString(call.Args[0]) != "cd" {
		return nil, false
	}
	return call.Args[1:], true
}

// nextCdDir resolves the directory a `cd` leaves the walk in.
func nextCdDir(args []*syntax.Word, dir, sessionCwd string, pathExists func(string) bool) (string, bool) {
	operands := cdOperands(args)
	if operands == nil {
		return sessionCwd, true
	}
	if len(operands) == 0 {
		return expandHomePath("~"), true
	}
	if len(operands) > 1 {
		return "", false
	}
	if target, ok := cdTarget(operands[0], dir, pathExists); ok {
		return target, true
	}
	return sessionCwd, true
}

func cdOperands(args []*syntax.Word) []*syntax.Word {
	first := -1
	for i, word := range args {
		if !cdFlags[wordToString(word)] {
			first = i
			break
		}
	}
	if first == -1 {
		return []*syntax.Word{}
	}
	text := wordToString(args[first])
	if text == "--" {
		return args[first+1:]
	}
	if len(text) > 1 && text[0] == '-' {
		return nil
	}
	return args[first:]
}

func cdTarget(word *syntax.Word, dir string, pathExists func(string) bool) (string, bool) {
	text := wordToString(word)
	if text == "-" || wordHasExpansion(word) || hasGlobChars(text) {
		return "", false
	}
	target := resolveFromCwd(expandHomePath(text), dir)
	return target, pathExists(target)
}

func pathExistsFor(options ExtractOptions) func(string) bool {
	if options.PathExists != nil {
		return options.PathExists
	}
	return defaultPathExists
}

// fallbackCandidates tokenizes by regex when the AST parse fails. The command
// name is unreliable here, so only shape rejection applies and existence
// suppression stays off: the fallback fails safe, with extra candidates rather
// than fewer.
func fallbackCandidates(command, cwd string, exec ExecFn, seen map[string]bool, results []string) []string {
	for _, token := range fallbackTokenRegex.FindAllString(command, -1) {
		token = strings.Trim(token, `"'`+"`")
		if token == "" || strings.HasPrefix(token, "-") {
			continue
		}
		if !maybePathLike(token) || hasNonPathShape(token) {
			continue
		}
		for _, file := range expandCandidate(token, cwd, exec) {
			abs := resolveFromCwd(expandHomePath(file), cwd)
			if !seen[abs] {
				seen[abs] = true
				results = append(results, abs)
			}
		}
	}
	return results
}

// expandCandidate expands a glob against the filesystem, keeping the literal
// token when nothing matches (upstream: fd via pi.exec).
func expandCandidate(candidate, cwd string, exec ExecFn) []string {
	if !hasGlobChars(candidate) {
		return []string{candidate}
	}
	matches := expandGlob(candidate, cwd, exec)
	if len(matches) == 0 {
		return []string{candidate}
	}
	return matches
}
