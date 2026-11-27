package guardrails

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Adapter over mvdan.cc/sh/v3/syntax, standing in for upstream's thin wrapper
// over @aliou/sh (src/core/shell/ast.ts). The grammar is the dependency's; the
// helpers below are the port of ast.ts, and their behaviour is what the twins
// for src/core/shell/ast check.

// wordToString resolves a word to its literal text, the way upstream's
// wordToString does: quoting is removed, and a part that cannot be resolved
// statically renders as its placeholder ($(...), $((...)), ${...}, <(...)).
func wordToString(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range w.Parts {
		b.WriteString(partToString(part))
	}
	return b.String()
}

func partToString(part syntax.WordPart) string {
	switch p := part.(type) {
	case *syntax.Lit:
		return p.Value
	case *syntax.SglQuoted:
		return p.Value
	case *syntax.DblQuoted:
		var b strings.Builder
		for _, inner := range p.Parts {
			b.WriteString(partToString(inner))
		}
		return b.String()
	case *syntax.ParamExp:
		// `$name` in short form, `${...}` otherwise; the expansion operator and
		// its word are part of the text.
		if !p.Short {
			var b strings.Builder
			b.WriteString("${")
			if p.Excl {
				b.WriteString("!")
			}
			if p.Length {
				b.WriteString("#")
			}
			b.WriteString(p.Param.Value)
			if p.Exp != nil {
				b.WriteString(p.Exp.Op.String())
				if p.Exp.Word != nil {
					b.WriteString(wordToString(p.Exp.Word))
				}
			}
			b.WriteString("}")
			return b.String()
		}
		return "$" + p.Param.Value
	case *syntax.CmdSubst:
		return "$(...)"
	case *syntax.ArithmExp:
		return "$((...))"
	case *syntax.ProcSubst:
		return p.Op.String() + "(...)"
	case *syntax.BraceExp:
		var elems []string
		for _, elem := range p.Elems {
			elems = append(elems, wordToString(elem))
		}
		return strings.Join(elems, ",")
	case *syntax.ExtGlob:
		return p.Op.String() + p.Pattern.Value + ")"
	default:
		// Upstream throws on an unhandled part type; the port cannot throw, so
		// it renders nothing and wordHasExpansion still treats it as
		// unresolvable (see below).
		return ""
	}
}

// wordHasExpansion reports a word with a part that cannot be resolved
// statically. Such a word must never prove a file absent: the variable or
// substitution may name anything.
func wordHasExpansion(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	for _, part := range w.Parts {
		if partHasExpansion(part) {
			return true
		}
	}
	return false
}

func partHasExpansion(part syntax.WordPart) bool {
	switch p := part.(type) {
	case *syntax.Lit, *syntax.SglQuoted:
		return false
	case *syntax.DblQuoted:
		for _, inner := range p.Parts {
			if partHasExpansion(inner) {
				return true
			}
		}
		return false
	default:
		// ParamExp, CmdSubst, ArithmExp, ProcSubst, BraceExp, ExtGlob and any
		// future part type: unresolvable.
		return true
	}
}

// isFdDuplicationRedirect reports a redirect that duplicates a file descriptor
// (`2>&1`, `3<&0`, `>&-`) rather than naming a file. Bash also accepts
// `>& file` as a file redirect when no source fd is given, so the operator
// alone is not enough.
func isFdDuplicationRedirect(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.DplIn: // <&
		return true
	case syntax.DplOut: // >&
		if r.N != nil {
			return true
		}
		target := wordToString(r.Word)
		return target == "-" || isAllDigits(target)
	default:
		return false
	}
}

// isHeredocRedirect reports a redirect that feeds inline text rather than
// naming a file: heredocs (`<<EOF`, `<<-EOF`) and here-strings (`<<<word`).
func isHeredocRedirect(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return true
	default:
		return false
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// CommandCallback is invoked for every simple command, plus once per compound
// node that carries its own redirects (with cmd == nil). Returning true stops
// the walk.
type CommandCallback func(cmd *syntax.CallExpr, redirects []*syntax.Redirect) bool

// WalkCommands walks a parsed file and calls callback for every simple command.
// It is structural traversal, not shell evaluation.
func WalkCommands(file *syntax.File, callback CommandCallback, includeSubstitutions bool) {
	for _, stmt := range file.Stmts {
		if walkStmt(stmt, callback, includeSubstitutions) {
			return
		}
	}
}

func walkStmt(stmt *syntax.Stmt, callback CommandCallback, subs bool) bool {
	if stmt == nil {
		return false
	}
	return walkCommand(stmt.Cmd, stmt.Redirs, callback, subs)
}

func walkCommand(cmd syntax.Command, own []*syntax.Redirect, callback CommandCallback, subs bool) bool {
	if cmd == nil {
		return false
	}
	if walkCommandBody(cmd, own, callback, subs) {
		return true
	}
	if !subs {
		return false
	}
	// Substitutions in a command's own words, and in the redirect words that
	// belong to its statement (`echo ok <<< "$(cat /etc/passwd)"`), are
	// executable code even though the redirect itself is not a file target.
	return walkSubstitutions(cmd, own, callback)
}

func walkCommandBody(cmd syntax.Command, redirects []*syntax.Redirect, callback CommandCallback, subs bool) bool {
	hasRedir := func() bool { return len(redirects) > 0 }

	switch c := cmd.(type) {
	case *syntax.CallExpr:
		return callback(c, redirects)

	case *syntax.BinaryCmd:
		// Pipeline and logical lists: both sides are statements of their own.
		return walkStmt(c.X, callback, subs) || walkStmt(c.Y, callback, subs)

	case *syntax.Subshell:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return walkStmts(c.Stmts, callback, subs)

	case *syntax.Block:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return walkStmts(c.Stmts, callback, subs)

	case *syntax.IfClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return walkStmts(c.Cond, callback, subs) ||
			walkStmts(c.Then, callback, subs) ||
			(c.Else != nil && walkCommand(c.Else, nil, callback, subs))

	case *syntax.WhileClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return walkStmts(c.Cond, callback, subs) || walkStmts(c.Do, callback, subs)

	case *syntax.ForClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		if loop, ok := c.Loop.(*syntax.WordIter); ok && subs {
			for _, w := range loop.Items {
				if walkWord(w, callback) {
					return true
				}
			}
		}
		return walkStmts(c.Do, callback, subs)

	case *syntax.CaseClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		for _, item := range c.Items {
			if walkStmts(item.Stmts, callback, subs) {
				return true
			}
		}
		return false

	case *syntax.FuncDecl:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return walkStmt(c.Body, callback, subs)

	case *syntax.TimeClause:
		return walkStmt(c.Stmt, callback, subs)

	case *syntax.CoprocClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return walkStmt(c.Stmt, callback, subs)

	case *syntax.DeclClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		if subs {
			for _, a := range c.Args {
				if a.Value != nil && walkWord(a.Value, callback) {
					return true
				}
				if a.Array == nil {
					continue
				}
				for _, elem := range a.Array.Elems {
					if elem != nil && elem.Value != nil && walkWord(elem.Value, callback) {
						return true
					}
				}
			}
		}
		return false

	case *syntax.LetClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		if subs {
			for _, e := range c.Exprs {
				if walkArithm(e, callback) {
					return true
				}
			}
		}
		return false

	case *syntax.ArithmCmd:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return subs && walkArithm(c.X, callback)

	case *syntax.TestClause:
		if hasRedir() && callback(nil, redirects) {
			return true
		}
		return subs && walkTest(c.X, callback)

	default:
		return false
	}
}

func walkStmts(stmts []*syntax.Stmt, callback CommandCallback, subs bool) bool {
	for _, stmt := range stmts {
		if walkStmt(stmt, callback, subs) {
			return true
		}
	}
	return false
}

// walkSubstitutions descends into the executable substitutions of a command's
// words and redirects. Literal text is never reparsed as shell code.
func walkSubstitutions(cmd syntax.Command, redirects []*syntax.Redirect, callback CommandCallback) bool {
	if call, ok := cmd.(*syntax.CallExpr); ok {
		for _, a := range call.Assigns {
			if a.Value != nil && walkWord(a.Value, callback) {
				return true
			}
		}
		for _, w := range call.Args {
			if walkWord(w, callback) {
				return true
			}
		}
	}
	for _, r := range redirects {
		if walkRedirect(r, callback) {
			return true
		}
	}
	return false
}

func walkWord(w *syntax.Word, callback CommandCallback) bool {
	if w == nil {
		return false
	}
	for _, part := range w.Parts {
		if walkPart(part, callback) {
			return true
		}
	}
	return false
}

func walkPart(part syntax.WordPart, callback CommandCallback) bool {
	switch p := part.(type) {
	case *syntax.CmdSubst:
		return walkStmts(p.Stmts, callback, true)
	case *syntax.ProcSubst:
		return walkStmts(p.Stmts, callback, true)
	case *syntax.DblQuoted:
		for _, inner := range p.Parts {
			if walkPart(inner, callback) {
				return true
			}
		}
	case *syntax.ParamExp:
		if p.Exp != nil && p.Exp.Word != nil && walkWord(p.Exp.Word, callback) {
			return true
		}
		if p.Index != nil && walkArithm(p.Index, callback) {
			return true
		}
	case *syntax.BraceExp:
		for _, elem := range p.Elems {
			if walkWord(elem, callback) {
				return true
			}
		}
	case *syntax.ExtGlob:
		return false
	}
	return false
}

func walkRedirect(r *syntax.Redirect, callback CommandCallback) bool {
	if r == nil {
		return false
	}
	if r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc {
		// An unquoted heredoc body is expanded by the shell; a quoted one is
		// literal text.
		if r.Hdoc != nil && !heredocIsQuoted(r) {
			return walkWord(r.Hdoc, callback)
		}
		return false
	}
	return walkWord(r.Word, callback)
}

func heredocIsQuoted(r *syntax.Redirect) bool {
	if r.Word == nil || len(r.Word.Parts) != 1 {
		return false
	}
	_, ok := r.Word.Parts[0].(*syntax.SglQuoted)
	return ok
}

func walkArithm(expr syntax.ArithmExpr, callback CommandCallback) bool {
	switch e := expr.(type) {
	case *syntax.Word:
		return walkWord(e, callback)
	case *syntax.BinaryArithm:
		return walkArithm(e.X, callback) || walkArithm(e.Y, callback)
	case *syntax.UnaryArithm:
		return walkArithm(e.X, callback)
	case *syntax.ParenArithm:
		return walkArithm(e.X, callback)
	}
	return false
}

func walkTest(expr syntax.TestExpr, callback CommandCallback) bool {
	switch e := expr.(type) {
	case *syntax.Word:
		return walkWord(e, callback)
	case *syntax.BinaryTest:
		return walkTest(e.X, callback) || walkTest(e.Y, callback)
	case *syntax.UnaryTest:
		return walkTest(e.X, callback)
	case *syntax.ParenTest:
		return walkTest(e.X, callback)
	}
	return false
}
