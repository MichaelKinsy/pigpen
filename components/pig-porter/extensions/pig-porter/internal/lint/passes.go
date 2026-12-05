package lint

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

func runAllPasses(pkg *parsedPackage) []Finding {
	var findings []Finding
	findings = append(findings, passFUSE001(pkg)...)
	findings = append(findings, passTERM001(pkg)...)
	findings = append(findings, passTERM002(pkg)...)
	findings = append(findings, passTERM003(pkg)...)
	findings = append(findings, passTERM004(pkg)...)
	findings = append(findings, passINPUT001(pkg)...)
	findings = append(findings, passINPUT002(pkg)...)
	findings = append(findings, passFS001(pkg)...)
	findings = append(findings, passPROC001(pkg)...)
	findings = append(findings, passPROC002(pkg)...)
	findings = append(findings, passPROMPT001(pkg)...)
	findings = append(findings, passRPC001(pkg)...)
	findings = append(findings, passTRUST001(pkg)...)
	findings = append(findings, passNOCOLOR001(pkg)...)
	findings = append(findings, passNOCOLOR002(pkg)...)
	findings = append(findings, passTOAST001(pkg)...)
	findings = append(findings, passMCP001(pkg)...)
	return findings
}

func lineOf(pf *parsedFile, pos token.Pos) int {
	if !pos.IsValid() {
		return 1
	}
	return pf.fset.Position(pos).Line
}

func unquoteString(lit *ast.BasicLit) (string, bool) {
	if lit == nil || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func parseIntLit(expr ast.Expr) (uint64, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok {
		return 0, false
	}
	switch lit.Kind {
	case token.INT:
		v, err := strconv.ParseUint(lit.Value, 0, 64)
		if err != nil {
			return 0, false
		}
		return v, true
	case token.CHAR:
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return 0, false
		}
		rs := []rune(s)
		if len(rs) != 1 {
			return 0, false
		}
		return uint64(rs[0]), true
	default:
		return 0, false
	}
}

func importPathFor(pf *parsedFile, expr ast.Expr) (string, bool) {
	id, ok := expr.(*ast.Ident)
	if !ok {
		return "", false
	}
	p, ok := pf.imports[id.Name]
	return p, ok
}

func funcSymbolName(fn *ast.FuncDecl) string {
	if fn == nil || fn.Name == nil {
		return ""
	}
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recv := recvTypeName(fn.Recv.List[0].Type)
	if recv == "" {
		return fn.Name.Name
	}
	return recv + "." + fn.Name.Name
}

func recvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return recvTypeName(t.X)
	case *ast.IndexExpr:
		return recvTypeName(t.X)
	case *ast.IndexListExpr:
		return recvTypeName(t.X)
	default:
		return ""
	}
}

// -----------------------------------------------------------------------------
// 1. FUSE001 (P0) — Fused process-global hazards
// -----------------------------------------------------------------------------

var (
	fuseOSForbidden = map[string]bool{
		"Stdout": true,
		"Stderr": true,
		"Exit":   true,
	}
	fuseFmtForbidden = map[string]bool{
		"Print":   true,
		"Printf":  true,
		"Println": true,
	}
	fuseLogForbidden = map[string]bool{
		"Print":   true,
		"Printf":  true,
		"Println": true,
		"Fatal":   true,
		"Fatalf":  true,
		"Fatalln": true,
	}
)

func passFUSE001(pkg *parsedPackage) []Finding {
	if pkg.isMain || pkg.inCmd {
		return nil
	}
	var out []Finding
	for _, pf := range pkg.files {
		if pf.isMain || pf.inCmd {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				// 1. Builtin print(...) / println(...) write directly to stderr.
				if id, ok := node.Fun.(*ast.Ident); ok && (id.Name == "print" || id.Name == "println") {
					out = append(out, Finding{
						RuleID:   "FUSE001",
						Severity: SeverityP0,
						File:     pf.relPath,
						Line:     lineOf(pf, node.Pos()),
						Symbol:   id.Name,
						Message:  "Builtin " + id.Name + "(...) writes directly to process stderr and is forbidden in non-main fused extension packages.",
						Fix:      "Write to an injected io.Writer instead of Go builtin " + id.Name + "(...).",
					})
					return true
				}
				// 2. os.NewFile(1, ...) / os.NewFile(2, ...) bypasses os.Stdout/os.Stderr checks.
				if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
					if impPath, ok := importPathFor(pf, sel.X); ok && impPath == "os" && sel.Sel.Name == "NewFile" && len(node.Args) >= 1 {
						if fd, ok := parseIntLit(node.Args[0]); ok && (fd == 1 || fd == 2) {
							out = append(out, Finding{
								RuleID:   "FUSE001",
								Severity: SeverityP0,
								File:     pf.relPath,
								Line:     lineOf(pf, node.Pos()),
								Symbol:   "os.NewFile",
								Message:  "os.NewFile(1/2, ...) accesses process-global stdout/stderr directly and is forbidden in non-main fused extension packages.",
								Fix:      "Write to an injected io.Writer instead of opening raw file descriptor 1 or 2 via os.NewFile.",
							})
							return true
						}
					}
					// 3. log.Default().Print* / Fatal* bypasses log.Print*.
					if innerCall, ok := sel.X.(*ast.CallExpr); ok {
						if innerSel, ok := innerCall.Fun.(*ast.SelectorExpr); ok {
							if impPath, ok := importPathFor(pf, innerSel.X); ok && impPath == "log" && innerSel.Sel.Name == "Default" && fuseLogForbidden[sel.Sel.Name] {
								sym := "log.Default()." + sel.Sel.Name
								out = append(out, Finding{
									RuleID:   "FUSE001",
									Severity: SeverityP0,
									File:     pf.relPath,
									Line:     lineOf(pf, node.Pos()),
									Symbol:   sym,
									Message:  "Process-global " + sym + " is forbidden in non-main fused extension packages.",
									Fix:      "Return errors or write to a scoped *log.Logger instead of log.Default()." + sel.Sel.Name + ".",
								})
								return true
							}
						}
					}
				}
				return true
			case *ast.SelectorExpr:
				impPath, ok := importPathFor(pf, node.X)
				if !ok {
					return true
				}
				name := node.Sel.Name
				var hit bool
				var fix string
				switch impPath {
				case "os":
					if fuseOSForbidden[name] {
						hit = true
						if name == "Exit" {
							fix = "Return an error instead of calling os.Exit in a library/fused extension package."
						} else {
							fix = "Write to an injected io.Writer (e.g. env.Out/env.Err or io.Discard) instead of process-global os." + name + "."
						}
					}
				case "fmt":
					if fuseFmtForbidden[name] {
						hit = true
						fix = "Use fmt.Fprintf/fmt.Fprintln with an injected io.Writer instead of fmt." + name + "."
					}
				case "log":
					if fuseLogForbidden[name] {
						hit = true
						fix = "Return errors or write to a scoped *log.Logger instead of package-global log." + name + "."
					}
				}
				if hit {
					sym := impPath + "." + name
					out = append(out, Finding{
						RuleID:   "FUSE001",
						Severity: SeverityP0,
						File:     pf.relPath,
						Line:     lineOf(pf, node.Pos()),
						Symbol:   sym,
						Message:  "Process-global " + sym + " is forbidden in non-main fused extension packages.",
						Fix:      fix,
					})
				}
				return true
			}
			return true
		})
	}
	return out
}

// -----------------------------------------------------------------------------
// 2. TERM001 (P1) — Startup terminal height gated on Getenv == nil
// -----------------------------------------------------------------------------

func passTERM001(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name == nil || fn.Name.Name != "Open" || fn.Body == nil {
				continue
			}
			openHasTermSize := nodeMentionsTermSize(fn.Body)
			if !openHasTermSize {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				ifStmt, ok := n.(*ast.IfStmt)
				if !ok {
					return true
				}
				if condChecksGetenvEqNil(ifStmt.Cond) {
					if nodeMentionsTermSize(ifStmt.Body) || nodeMentionsTermSize(ifStmt.Else) || openHasTermSize {
						out = append(out, Finding{
							RuleID:   "TERM001",
							Severity: SeverityP1,
							File:     pf.relPath,
							Line:     lineOf(pf, ifStmt.Pos()),
							Symbol:   funcSymbolName(fn),
							Message:  "Open gates terminal size querying on Getenv == nil, which freezes height to a fallback default when Getenv is populated.",
							Fix:      "Query terminal dimensions unconditionally (via term/ioctl/env.TermSize) and only use env.Getenv as an optional override when non-nil.",
						})
					}
				}
				return true
			})
		}
	}
	return out
}

func condChecksGetenvEqNil(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok || bin.Op != token.EQL {
			return true
		}
		if (isGetenvSelector(bin.X) && isNilIdent(bin.Y)) || (isNilIdent(bin.X) && isGetenvSelector(bin.Y)) {
			found = true
			return false
		}
		return true
	})
	return found
}

func isGetenvSelector(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Getenv"
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "nil"
}

func nodeMentionsTermSize(n ast.Node) bool {
	if n == nil {
		return false
	}
	found := false
	ast.Inspect(n, func(cur ast.Node) bool {
		if found || cur == nil {
			return false
		}
		switch x := cur.(type) {
		case *ast.Ident:
			lower := strings.ToLower(x.Name)
			if strings.Contains(lower, "getsize") ||
				strings.Contains(lower, "termsize") ||
				strings.Contains(lower, "winsize") ||
				strings.Contains(lower, "tiocgwinsz") ||
				strings.Contains(lower, "height") ||
				strings.Contains(lower, "rows") ||
				strings.Contains(lower, "cols") ||
				strings.Contains(lower, "width") {
				found = true
				return false
			}
		case *ast.BasicLit:
			if s, ok := unquoteString(x); ok {
				if s == "LINES" || s == "COLUMNS" {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

// -----------------------------------------------------------------------------
// 3. TERM002 (P1) — Hand-rolled runeWidth/cellWidth missing BMP emoji or combining marks
// -----------------------------------------------------------------------------

func passTERM002(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || fn.Body == nil {
				continue
			}
			if !isRuneWidthFuncName(fn.Name.Name) {
				continue
			}

			callsVisibleWidth := false
			hasCombining := false
			hasBMPEmoji := false

			// Inspect fn.Body plus any same-file helper functions it calls (e.g. isWideRune).
			calledHelpers := map[string]bool{}
			inspectWidthNode := func(root ast.Node) {
				ast.Inspect(root, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.CallExpr:
						if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
							if sel.Sel.Name == "VisibleWidth" {
								callsVisibleWidth = true
							}
						} else if id, ok := x.Fun.(*ast.Ident); ok {
							calledHelpers[id.Name] = true
						}
					case *ast.SelectorExpr:
						if impPath, ok := importPathFor(pf, x.X); ok && impPath == "unicode" {
							switch x.Sel.Name {
							case "Mn", "Me", "Cf", "Mark":
								hasCombining = true
							}
						}
					case *ast.BasicLit:
						if v, ok := parseIntLit(x); ok {
							if v == 0x200D || v == 0xFE0F || v == 0x200B || v == 0x0300 || v == 0x036F {
								hasCombining = true
							}
							if v >= 0x2600 && v <= 0x27BF {
								hasBMPEmoji = true
							}
						}
					}
					return true
				})
			}
			inspectWidthNode(fn.Body)
			if len(calledHelpers) > 0 {
				for _, d2 := range pf.file.Decls {
					hfn, ok := d2.(*ast.FuncDecl)
					if ok && hfn.Recv == nil && hfn.Name != nil && hfn.Body != nil && calledHelpers[hfn.Name.Name] {
						inspectWidthNode(hfn.Body)
					}
				}
			}
			if callsVisibleWidth {
				continue
			}
			if !hasCombining || !hasBMPEmoji {
				var missing []string
				if !hasCombining {
					missing = append(missing, "zero-width combining/ZWJ/VS16 marks (unicode.Mn / 0x200D / 0xFE0F)")
				}
				if !hasBMPEmoji {
					missing = append(missing, "BMP emoji range (0x2600..0x27BF)")
				}
				out = append(out, Finding{
					RuleID:   "TERM002",
					Severity: SeverityP1,
					File:     pf.relPath,
					Line:     lineOf(pf, fn.Pos()),
					Symbol:   funcSymbolName(fn),
					Message:  "Hand-rolled width helper " + fn.Name.Name + " does not delegate to tui.VisibleWidth and misses " + strings.Join(missing, " and ") + ".",
					Fix:      "Delegate width calculations to tui.VisibleWidth (extensions/sdk/tui) or handle both combining marks (unicode.Mn/0x200D/0xFE0F) and BMP emoji (0x2600..0x27BF).",
				})
			}
		}
	}
	return out
}

func isRuneWidthFuncName(name string) bool {
	lower := strings.ToLower(name)
	if !strings.Contains(lower, "width") {
		return false
	}
	return strings.Contains(lower, "rune") ||
		strings.Contains(lower, "cell") ||
		strings.Contains(lower, "char")
}

// -----------------------------------------------------------------------------
// 4. TERM003 (P1) — Alt-screen without DEC auto-wrap safety (?7l/?7h)
// -----------------------------------------------------------------------------

func passTERM003(pkg *parsedPackage) []Finding {
	var firstFile *parsedFile
	var firstPos token.Pos
	hasAutoWrapOff := false

	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok {
				return true
			}
			s, ok := unquoteString(lit)
			if !ok {
				return true
			}
			if strings.Contains(s, "\x1b[?1049h") && firstFile == nil {
				firstFile = pf
				firstPos = lit.Pos()
			}
			if strings.Contains(s, "\x1b[?7l") || strings.Contains(s, "?7l") {
				hasAutoWrapOff = true
			}
			return true
		})
	}

	if firstFile != nil && !hasAutoWrapOff {
		return []Finding{{
			RuleID:   "TERM003",
			Severity: SeverityP1,
			File:     firstFile.relPath,
			Line:     lineOf(firstFile, firstPos),
			Symbol:   pkg.pkgName,
			Message:  "Package enters alt-screen (\\x1b[?1049h) without disabling DEC auto-wrap (\\x1b[?7l), risking last-column wrap scroll corruption.",
			Fix:      "Emit \\x1b[?7l on alt-screen enter (and restore \\x1b[?7h on exit) alongside \\x1b[?1049h.",
		}}
	}
	return nil
}

// -----------------------------------------------------------------------------
// 5. TERM004 (P1) — Unwindowed fe.Selector missing Confirm
// -----------------------------------------------------------------------------

func passTERM004(pkg *parsedPackage) []Finding {
	hasConfirm := false
	type switchSite struct {
		pf  *parsedFile
		pos token.Pos
	}
	var sites []switchSite

	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if x.Sel.Name == "Confirm" {
					hasConfirm = true
				}
			case *ast.TypeSwitchStmt:
				if switchHandlesSelector(x.Body) {
					sites = append(sites, switchSite{pf: pf, pos: x.Pos()})
				}
			case *ast.SwitchStmt:
				if switchHandlesSelector(x.Body) {
					sites = append(sites, switchSite{pf: pf, pos: x.Pos()})
				}
			}
			return true
		})
	}

	if hasConfirm || len(sites) == 0 {
		return nil
	}

	var out []Finding
	for _, s := range sites {
		out = append(out, Finding{
			RuleID:   "TERM004",
			Severity: SeverityP1,
			File:     s.pf.relPath,
			Line:     lineOf(s.pf, s.pos),
			Symbol:   "Selector",
			Message:  "Frontend switch handles Selector without referencing .Confirm anywhere in the package, hiding delete/permission confirmation prompts.",
			Fix:      "Render and handle Selector.Confirm (and Description) in the selector modal view.",
		})
	}
	return out
}

func switchHandlesSelector(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	for _, stmt := range body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		for _, expr := range cc.List {
			if exprIsSelectorType(expr) {
				return true
			}
		}
	}
	return false
}

func exprIsSelectorType(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return exprIsSelectorType(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name == "Selector"
	default:
		return false
	}
}

// -----------------------------------------------------------------------------
// 6. INPUT001 (P1) — Raw ESC/arrow byte matching without tui.MatchesKey
// -----------------------------------------------------------------------------

var rawEscArrowLiterals = map[string]bool{
	"\x1b":   true,
	"\x1b[A": true,
	"\x1b[B": true,
	"\x1b[C": true,
	"\x1b[D": true,
}

func passINPUT001(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		if fileImportsTUI(pf) {
			continue
		}
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || fn.Name.Name != "HandleInput" || fn.Body == nil {
				continue
			}
			var matchPos token.Pos
			var matchLit string
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if matchPos.IsValid() {
					return false
				}
				switch x := n.(type) {
				case *ast.BinaryExpr:
					if x.Op != token.EQL && x.Op != token.NEQ {
						return true
					}
					if lit, ok := x.X.(*ast.BasicLit); ok {
						if s, ok := unquoteString(lit); ok && rawEscArrowLiterals[s] {
							matchPos = x.Pos()
							matchLit = lit.Value
							return false
						}
					}
					if lit, ok := x.Y.(*ast.BasicLit); ok {
						if s, ok := unquoteString(lit); ok && rawEscArrowLiterals[s] {
							matchPos = x.Pos()
							matchLit = lit.Value
							return false
						}
					}
				case *ast.CaseClause:
					for _, expr := range x.List {
						if lit, ok := expr.(*ast.BasicLit); ok {
							if s, ok := unquoteString(lit); ok && rawEscArrowLiterals[s] {
								matchPos = lit.Pos()
								matchLit = lit.Value
								return false
							}
						}
					}
				}
				return true
			})
			if matchPos.IsValid() {
				out = append(out, Finding{
					RuleID:   "INPUT001",
					Severity: SeverityP1,
					File:     pf.relPath,
					Line:     lineOf(pf, matchPos),
					Symbol:   funcSymbolName(fn),
					Message:  "HandleInput matches raw escape sequence " + matchLit + " without importing extensions/sdk/tui (breaks under Kitty keyboard protocol).",
					Fix:      "Import extensions/sdk/tui and match keys with tui.MatchesKey(data, tui.KeyEscape/KeyUp/KeyDown/etc.).",
				})
			}
		}
	}
	return out
}

func fileImportsTUI(pf *parsedFile) bool {
	for _, impPath := range pf.imports {
		if strings.HasSuffix(impPath, "extensions/sdk/tui") || strings.Contains(impPath, "/sdk/tui") {
			return true
		}
	}
	return false
}

// -----------------------------------------------------------------------------
// 7. INPUT002 (P2) — Mouse wheel parsing without enabling mouse reporting
// -----------------------------------------------------------------------------

func passINPUT002(pkg *parsedPackage) []Finding {
	var firstFile *parsedFile
	var firstPos token.Pos
	enablesMouse := false

	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok {
				return true
			}
			s, ok := unquoteString(lit)
			if !ok {
				return true
			}
			if strings.Contains(s, "\x1b[<") && firstFile == nil {
				firstFile = pf
				firstPos = lit.Pos()
			}
			if strings.Contains(s, "?1000h") || strings.Contains(s, "?1002h") || strings.Contains(s, "?1003h") {
				enablesMouse = true
			}
			return true
		})
	}

	if firstFile != nil && !enablesMouse {
		return []Finding{{
			RuleID:   "INPUT002",
			Severity: SeverityP2,
			File:     firstFile.relPath,
			Line:     lineOf(firstFile, firstPos),
			Symbol:   pkg.pkgName,
			Message:  "Package parses SGR mouse events (\\x1b[<) without enabling mouse reporting (?1000h or ?1002h).",
			Fix:      "Emit \\x1b[?1000h (or \\x1b[?1002h) with \\x1b[?1006h on open, and disable them on close.",
		}}
	}
	return nil
}

// -----------------------------------------------------------------------------
// 8. FS001 (P1) — Fixed .tmp atomic rename or hardcoded 0o644 clobbering modes
// -----------------------------------------------------------------------------

func passFS001(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			out = append(out, checkFS001InFunc(pf, fn.Body, funcSymbolName(fn))...)
		}
	}
	return out
}

func checkFS001InFunc(pf *parsedFile, body *ast.BlockStmt, sym string) []Finding {
	var out []Finding
	fixedTmpVars := make(map[string]bool)
	hasStat := false
	hasCreateTemp := false

	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					if id, ok := x.Lhs[i].(*ast.Ident); ok && isFixedTmpExpr(x.Rhs[i]) {
						fixedTmpVars[id.Name] = true
					}
				}
			}
		case *ast.ValueSpec:
			for i, name := range x.Names {
				if i < len(x.Values) && isFixedTmpExpr(x.Values[i]) {
					fixedTmpVars[name.Name] = true
				}
			}
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				if impPath, ok := importPathFor(pf, sel.X); ok && impPath == "os" {
					switch sel.Sel.Name {
					case "Stat", "Lstat":
						hasStat = true
					case "CreateTemp":
						hasCreateTemp = true
					}
				}
			}
		}
		return true
	})

	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		impPath, ok := importPathFor(pf, sel.X)
		if !ok || impPath != "os" {
			return true
		}

		switch sel.Sel.Name {
		case "Rename":
			if !hasCreateTemp && len(call.Args) >= 1 {
				arg0 := call.Args[0]
				fixed := isFixedTmpExpr(arg0)
				if !fixed {
					if id, ok := arg0.(*ast.Ident); ok && fixedTmpVars[id.Name] {
						fixed = true
					}
				}
				if fixed {
					out = append(out, Finding{
						RuleID:   "FS001",
						Severity: SeverityP1,
						File:     pf.relPath,
						Line:     lineOf(pf, call.Pos()),
						Symbol:   sym,
						Message:  "os.Rename uses a fixed \".tmp\" suffix path, which races across concurrent processes.",
						Fix:      "Create a unique sibling temp file with os.CreateTemp(filepath.Dir(dst), \".tmp-*\"), sync/close, preserve mode, then os.Rename.",
					})
				}
			}
		case "WriteFile":
			if !hasStat && len(call.Args) == 3 {
				if v, ok := parseIntLit(call.Args[2]); ok && v == 0o644 {
					out = append(out, Finding{
						RuleID:   "FS001",
						Severity: SeverityP1,
						File:     pf.relPath,
						Line:     lineOf(pf, call.Pos()),
						Symbol:   sym,
						Message:  "os.WriteFile uses hardcoded 0o644 without os.Stat mode preservation, clobbering existing file permissions/symlinks.",
						Fix:      "Inspect existing file mode with os.Stat/os.Lstat and preserve permissions when writing user-edited files.",
					})
				}
			}
		}
		return true
	})

	return out
}

func isFixedTmpExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			if lit, ok := e.Y.(*ast.BasicLit); ok {
				if s, ok := unquoteString(lit); ok && s == ".tmp" {
					return true
				}
			}
		}
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(e.Args) >= 1 {
			if lit, ok := e.Args[0].(*ast.BasicLit); ok {
				if s, ok := unquoteString(lit); ok && strings.HasSuffix(s, ".tmp") {
					return true
				}
			}
		}
	}
	return false
}

// -----------------------------------------------------------------------------
// 9. PROC001 (P1) — Blocking exec.Command without context/timeout in extension handler
// -----------------------------------------------------------------------------

func passPROC001(pkg *parsedPackage) []Finding {
	if pkg.isMain || pkg.inCmd {
		return nil
	}
	var out []Finding
	for _, pf := range pkg.files {
		if pf.isMain || pf.inCmd || !fileIsExtensionHandlerFile(pf) {
			continue
		}
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if funcHasManualTimeout(fn.Body) {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Command" {
					return true
				}
				if impPath, ok := importPathFor(pf, sel.X); ok && impPath == "os/exec" {
					out = append(out, Finding{
						RuleID:   "PROC001",
						Severity: SeverityP1,
						File:     pf.relPath,
						Line:     lineOf(pf, call.Pos()),
						Symbol:   funcSymbolName(fn),
						Message:  "Blocking exec.Command without context/timeout inside an extension handler can stall the awaited host worker.",
						Fix:      "Use exec.CommandContext with a bounded context.WithTimeout derived from the handler context.",
					})
				}
				return true
			})
		}
	}
	return out
}

func fileIsExtensionHandlerFile(pf *parsedFile) bool {
	for _, impPath := range pf.imports {
		if strings.Contains(impPath, "extensions/sdk") {
			return true
		}
	}
	found := false
	ast.Inspect(pf.file, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.Ident:
			switch x.Name {
			case "OnEvent", "RegisterCommand", "RegisterTool", "Tool", "ToolSpec", "ExtensionAPI":
				found = true
				return false
			}
		case *ast.SelectorExpr:
			switch x.Sel.Name {
			case "OnEvent", "RegisterCommand", "RegisterTool", "Tool":
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func funcHasManualTimeout(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if x.Sel.Name == "AfterFunc" || x.Sel.Name == "WaitDelay" {
				found = true
				return false
			}
		case *ast.KeyValueExpr:
			if id, ok := x.Key.(*ast.Ident); ok && id.Name == "WaitDelay" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// -----------------------------------------------------------------------------
// 10. PROC002 (P2) — git status / git diff without --no-optional-locks
// -----------------------------------------------------------------------------

func passPROC002(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			hasEnvGuard := nodeHasStringLiteral(fn.Body, "GIT_OPTIONAL_LOCKS=0")
			if hasEnvGuard {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext") {
					return true
				}
				impPath, ok := importPathFor(pf, sel.X)
				if !ok || impPath != "os/exec" {
					return true
				}
				argStart := 0
				if sel.Sel.Name == "CommandContext" {
					argStart = 1
				}
				if len(call.Args) <= argStart {
					return true
				}
				cmdLit, ok := call.Args[argStart].(*ast.BasicLit)
				if !ok {
					return true
				}
				cmdName, ok := unquoteString(cmdLit)
				if !ok || cmdName != "git" {
					return true
				}
				hasStatusOrDiff := false
				hasNoOptLocks := false
				for _, arg := range call.Args[argStart+1:] {
					ast.Inspect(arg, func(an ast.Node) bool {
						if lit, ok := an.(*ast.BasicLit); ok {
							if s, ok := unquoteString(lit); ok {
								if s == "status" || s == "diff" {
									hasStatusOrDiff = true
								}
								if s == "--no-optional-locks" {
									hasNoOptLocks = true
								}
							}
						}
						return true
					})
				}
				if hasStatusOrDiff && !hasNoOptLocks {
					out = append(out, Finding{
						RuleID:   "PROC002",
						Severity: SeverityP2,
						File:     pf.relPath,
						Line:     lineOf(pf, call.Pos()),
						Symbol:   funcSymbolName(fn),
						Message:  "git status/diff invoked without --no-optional-locks or GIT_OPTIONAL_LOCKS=0, risking .git/index.lock contention.",
						Fix:      "Pass \"--no-optional-locks\" before \"status\"/\"diff\" or set GIT_OPTIONAL_LOCKS=0 in cmd.Env.",
					})
				}
				return true
			})
		}
	}
	return out
}

func nodeHasStringLiteral(n ast.Node, target string) bool {
	found := false
	ast.Inspect(n, func(cur ast.Node) bool {
		if found {
			return false
		}
		if lit, ok := cur.(*ast.BasicLit); ok {
			if s, ok := unquoteString(lit); ok && s == target {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// -----------------------------------------------------------------------------
// 11. PROMPT001 (P2) — ForceSystemPrompt section wiping
// -----------------------------------------------------------------------------

func passPROMPT001(pkg *parsedPackage) []Finding {
	// Index package functions by name so registrations referencing a named handler
	// (e.g. api.On(sdk.EventBeforeAgentStart, onBeforeAgentStart)) can be checked.
	funcsByName := make(map[string]struct {
		pf *parsedFile
		fn *ast.FuncDecl
	})
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name != nil && fn.Body != nil {
				funcsByName[fn.Name.Name] = struct {
					pf *parsedFile
					fn *ast.FuncDecl
				}{pf: pf, fn: fn}
			}
		}
	}

	seenPos := make(map[token.Pos]bool)
	var out []Finding
	checkBody := func(pf *parsedFile, body ast.Node, sym string) {
		ast.Inspect(body, func(n ast.Node) bool {
			ret, ok := n.(*ast.ReturnStmt)
			if !ok {
				return true
			}
			for _, res := range ret.Results {
				ast.Inspect(res, func(rn ast.Node) bool {
					comp, ok := rn.(*ast.CompositeLit)
					if !ok {
						return true
					}
					if _, isMap := comp.Type.(*ast.MapType); !isMap {
						return true
					}
					for _, elt := range comp.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if lit, ok := kv.Key.(*ast.BasicLit); ok {
							if s, ok := unquoteString(lit); ok && s == "systemPrompt" {
								if !seenPos[kv.Pos()] {
									seenPos[kv.Pos()] = true
									out = append(out, Finding{
										RuleID:   "PROMPT001",
										Severity: SeverityP2,
										File:     pf.relPath,
										Line:     lineOf(pf, kv.Pos()),
										Symbol:   sym,
										Message:  "EventBeforeAgentStart handler returns a map literal with key \"systemPrompt\", silently wiping later extensions' systemPromptOptions.sections.",
										Fix:      "Append or contribute a named section via systemPromptOptions.sections instead of replacing the entire systemPrompt.",
									})
								}
							}
						}
					}
					return true
				})
			}
			return true
		})
	}

	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if len(x.Args) >= 2 && isBeforeAgentStartEvent(x.Args[0]) {
					switch h := x.Args[1].(type) {
					case *ast.FuncLit:
						checkBody(pf, h.Body, "EventBeforeAgentStart")
					case *ast.Ident:
						if target, ok := funcsByName[h.Name]; ok {
							checkBody(target.pf, target.fn.Body, funcSymbolName(target.fn))
						}
					case *ast.SelectorExpr:
						if target, ok := funcsByName[h.Sel.Name]; ok {
							checkBody(target.pf, target.fn.Body, funcSymbolName(target.fn))
						}
					}
				}
			case *ast.CaseClause:
				for _, expr := range x.List {
					if isBeforeAgentStartEvent(expr) {
						checkBody(pf, &ast.BlockStmt{List: x.Body}, "EventBeforeAgentStart")
						break
					}
				}
			case *ast.FuncDecl:
				if x.Name != nil && x.Body != nil && strings.Contains(strings.ToLower(x.Name.Name), "beforeagentstart") {
					checkBody(pf, x.Body, funcSymbolName(x))
				}
			}
			return true
		})
	}
	return out
}

func isBeforeAgentStartEvent(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "EventBeforeAgentStart"
	case *ast.SelectorExpr:
		return e.Sel.Name == "EventBeforeAgentStart"
	case *ast.BasicLit:
		if s, ok := unquoteString(e); ok {
			return s == "before_agent_start"
		}
	}
	return false
}

// -----------------------------------------------------------------------------
// 12. RPC001 (P2) — ctx.GetActiveTools() called inside publish/SetStatus hot path
// -----------------------------------------------------------------------------

func passRPC001(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || fn.Body == nil {
				continue
			}
			lower := strings.ToLower(fn.Name.Name)
			if !strings.Contains(lower, "publish") && !strings.Contains(lower, "setstatus") {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "GetActiveTools" {
					return true
				}
				out = append(out, Finding{
					RuleID:   "RPC001",
					Severity: SeverityP2,
					File:     pf.relPath,
					Line:     lineOf(pf, call.Pos()),
					Symbol:   funcSymbolName(fn),
					Message:  "GetActiveTools() called inside " + fn.Name.Name + " hot path causes blocking RPC storms on streaming/status updates.",
					Fix:      "Cache active tools on session/tool-change events instead of calling GetActiveTools() during publish/status updates.",
				})
				return true
			})
		}
	}
	return out
}

// -----------------------------------------------------------------------------
// 13. TRUST001 (P2) — IsProjectTrusted fail-open
// -----------------------------------------------------------------------------

func passTRUST001(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			sym := funcSymbolName(fn)

			// (a) LoadConfig* called with literal `true` for project trust.
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee := calleeName(call.Fun)
				if !strings.HasPrefix(callee, "LoadConfig") {
					return true
				}
				for _, arg := range call.Args {
					if id, ok := arg.(*ast.Ident); ok && id.Name == "true" {
						out = append(out, Finding{
							RuleID:   "TRUST001",
							Severity: SeverityP2,
							File:     pf.relPath,
							Line:     lineOf(pf, arg.Pos()),
							Symbol:   sym,
							Message:  callee + " is called with literal true for project trust (fail-open).",
							Fix:      "Query IsProjectTrusted() and pass the verified trust boolean (defaulting to false on error).",
						})
						break
					}
				}
				return true
			})

			// (b) IsProjectTrusted() defaulting to true on error.
			out = append(out, checkIsProjectTrustedFailOpen(pf, fn.Body, sym)...)
		}
	}
	return out
}

func calleeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	default:
		return ""
	}
}

func checkIsProjectTrustedFailOpen(pf *parsedFile, body *ast.BlockStmt, sym string) []Finding {
	var out []Finding
	// Track variables initialized to literal `true` before IsProjectTrusted is called.
	trueInitVars := make(map[string]token.Pos)

	inspectStmtList := func(stmts []ast.Stmt) {
		for i, stmt := range stmts {
			switch s := stmt.(type) {
			case *ast.AssignStmt:
				// Check `trusted := true`
				if len(s.Lhs) == 1 && len(s.Rhs) == 1 {
					if id, ok := s.Lhs[0].(*ast.Ident); ok && isTrueIdent(s.Rhs[0]) {
						trueInitVars[id.Name] = s.Pos()
					}
				}
				// Check `trusted, err := ...IsProjectTrusted(...)`
				if trustVar, errVar, ok := extractIsProjectTrustedAssign(s); ok {
					if i+1 < len(stmts) {
						if ifStmt, ok := stmts[i+1].(*ast.IfStmt); ok && condChecksErrNotNil(ifStmt.Cond, errVar) {
							if blockDefaultsTrue(ifStmt.Body, trustVar) {
								out = append(out, Finding{
									RuleID:   "TRUST001",
									Severity: SeverityP2,
									File:     pf.relPath,
									Line:     lineOf(pf, ifStmt.Pos()),
									Symbol:   sym,
									Message:  "IsProjectTrusted() fails open by defaulting to true on error.",
									Fix:      "Default project trust to false when IsProjectTrusted() returns an error.",
								})
							}
						}
					}
				}
			case *ast.DeclStmt:
				if gd, ok := s.Decl.(*ast.GenDecl); ok {
					for _, spec := range gd.Specs {
						if vs, ok := spec.(*ast.ValueSpec); ok {
							for idx, name := range vs.Names {
								if idx < len(vs.Values) && isTrueIdent(vs.Values[idx]) {
									trueInitVars[name.Name] = vs.Pos()
								}
							}
						}
					}
				}
			case *ast.IfStmt:
				// Case 1: `if trusted, err := ...IsProjectTrusted(); err != nil { return true }`
				if assign, ok := s.Init.(*ast.AssignStmt); ok {
					if trustVar, errVar, ok := extractIsProjectTrustedAssign(assign); ok {
						if condChecksErrNotNil(s.Cond, errVar) && blockDefaultsTrue(s.Body, trustVar) {
							out = append(out, Finding{
								RuleID:   "TRUST001",
								Severity: SeverityP2,
								File:     pf.relPath,
								Line:     lineOf(pf, s.Pos()),
								Symbol:   sym,
								Message:  "IsProjectTrusted() fails open by defaulting to true on error.",
								Fix:      "Default project trust to false when IsProjectTrusted() returns an error.",
							})
						}
						// Case 2: `trusted := true; if v, err := ...IsProjectTrusted(); err == nil { trusted = v }`
						if condChecksErrEqNil(s.Cond, errVar) && blockAssignsToTrueInitVar(s.Body, trueInitVars) {
							out = append(out, Finding{
								RuleID:   "TRUST001",
								Severity: SeverityP2,
								File:     pf.relPath,
								Line:     lineOf(pf, s.Pos()),
								Symbol:   sym,
								Message:  "IsProjectTrusted() fails open because the trust variable is initialized to true before checking err == nil.",
								Fix:      "Initialize project trust to false and only set it to true when IsProjectTrusted() succeeds with true.",
							})
						}
					}
				}
			}
		}
	}

	ast.Inspect(body, func(n ast.Node) bool {
		if blk, ok := n.(*ast.BlockStmt); ok {
			inspectStmtList(blk.List)
		}
		return true
	})

	return out
}

func isTrueIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "true"
}

func extractIsProjectTrustedAssign(s *ast.AssignStmt) (trustVar, errVar string, ok bool) {
	if len(s.Rhs) != 1 || len(s.Lhs) < 2 {
		return "", "", false
	}
	call, isCall := s.Rhs[0].(*ast.CallExpr)
	if !isCall || calleeName(call.Fun) != "IsProjectTrusted" {
		return "", "", false
	}
	tID, ok1 := s.Lhs[0].(*ast.Ident)
	eID, ok2 := s.Lhs[1].(*ast.Ident)
	if !ok1 || !ok2 {
		return "", "", false
	}
	return tID.Name, eID.Name, true
}

func condChecksErrNotNil(expr ast.Expr, errVar string) bool {
	bin, ok := expr.(*ast.BinaryExpr)
	if !ok || bin.Op != token.NEQ {
		return false
	}
	return (isIdentNamed(bin.X, errVar) && isNilIdent(bin.Y)) || (isNilIdent(bin.X) && isIdentNamed(bin.Y, errVar))
}

func condChecksErrEqNil(expr ast.Expr, errVar string) bool {
	bin, ok := expr.(*ast.BinaryExpr)
	if !ok || bin.Op != token.EQL {
		return false
	}
	return (isIdentNamed(bin.X, errVar) && isNilIdent(bin.Y)) || (isNilIdent(bin.X) && isIdentNamed(bin.Y, errVar))
}

func isIdentNamed(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

func blockDefaultsTrue(body *ast.BlockStmt, trustVar string) bool {
	if body == nil {
		return false
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.AssignStmt:
			for i := range x.Lhs {
				if i < len(x.Rhs) && isIdentNamed(x.Lhs[i], trustVar) && isTrueIdent(x.Rhs[i]) {
					found = true
					return false
				}
			}
		case *ast.ReturnStmt:
			for _, res := range x.Results {
				if isTrueIdent(res) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func blockAssignsToTrueInitVar(body *ast.BlockStmt, trueInitVars map[string]token.Pos) bool {
	if body == nil || len(trueInitVars) == 0 {
		return false
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		if as, ok := n.(*ast.AssignStmt); ok {
			for _, lhs := range as.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					if _, exists := trueInitVars[id.Name]; exists {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

// -----------------------------------------------------------------------------
// 14. NOCOLOR001 (P2) — Hardcoded 24-bit RGB ANSI without NO_COLOR check
// -----------------------------------------------------------------------------

func passNOCOLOR001(pkg *parsedPackage) []Finding {
	var firstFile *parsedFile
	var firstPos token.Pos
	hasNoColor := false

	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok {
				return true
			}
			s, ok := unquoteString(lit)
			if !ok {
				return true
			}
			if strings.Contains(s, "\x1b[38;2;") && firstFile == nil {
				firstFile = pf
				firstPos = lit.Pos()
			}
			if strings.Contains(s, "NO_COLOR") {
				hasNoColor = true
			}
			return true
		})
	}

	if firstFile != nil && !hasNoColor {
		return []Finding{{
			RuleID:   "NOCOLOR001",
			Severity: SeverityP2,
			File:     firstFile.relPath,
			Line:     lineOf(firstFile, firstPos),
			Symbol:   pkg.pkgName,
			Message:  "Package emits 24-bit RGB ANSI escapes (\\x1b[38;2;) with no NO_COLOR check anywhere in the package.",
			Fix:      "Respect the NO_COLOR environment variable before emitting 24-bit RGB ANSI color sequences.",
		}}
	}
	return nil
}

// -----------------------------------------------------------------------------
// 15. NOCOLOR002 (P1) — Hardcoded 256/24-bit ANSI colors in frontend package without NO_COLOR check in Getenv
// -----------------------------------------------------------------------------

func isFrontendPackage(pkg *parsedPackage) bool {
	name := strings.ToLower(pkg.pkgName)
	dir := strings.ToLower(pkg.dir)
	return name == "frontend" ||
		strings.Contains(name, "frontend") ||
		dir == "frontend" ||
		strings.HasPrefix(dir, "frontend/") ||
		strings.HasSuffix(dir, "/frontend") ||
		strings.Contains(dir, "/frontend/")
}

func hasANSIColorEscape(s string) bool {
	return strings.Contains(s, "\x1b[38;5;") ||
		strings.Contains(s, "\x1b[38;2;") ||
		strings.Contains(s, "\x1b[48;2;")
}

func passNOCOLOR002(pkg *parsedPackage) []Finding {
	if !isFrontendPackage(pkg) {
		return nil
	}
	var firstFile *parsedFile
	var firstPos token.Pos
	checksNoColorGetenv := false

	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BasicLit:
				if firstFile == nil {
					if s, ok := unquoteString(node); ok && hasANSIColorEscape(s) {
						firstFile = pf
						firstPos = node.Pos()
					}
				}
			case *ast.CallExpr:
				if isGetenvCallWithArg(node, "NO_COLOR") {
					checksNoColorGetenv = true
				}
			}
			return true
		})
	}

	if firstFile != nil && !checksNoColorGetenv {
		return []Finding{{
			RuleID:   "NOCOLOR002",
			Severity: SeverityP1,
			File:     firstFile.relPath,
			Line:     lineOf(firstFile, firstPos),
			Symbol:   pkg.pkgName,
			Message:  "Frontend package emits 256/24-bit ANSI escapes (\\x1b[38;5; / \\x1b[38;2; / \\x1b[48;2;) without checking NO_COLOR via Getenv.",
			Fix:      "Check Getenv(\"NO_COLOR\") in the frontend package and suppress ANSI color escapes when NO_COLOR is set.",
		}}
	}
	return nil
}

func isGetenvCallWithArg(call *ast.CallExpr, argVal string) bool {
	if len(call.Args) != 1 {
		return false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok {
		return false
	}
	s, ok := unquoteString(lit)
	if !ok || s != argVal {
		return false
	}
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return strings.EqualFold(fn.Name, "getenv") || strings.EqualFold(fn.Name, "lookupenv")
	case *ast.SelectorExpr:
		return fn.Sel.Name == "Getenv" || fn.Sel.Name == "LookupEnv"
	default:
		return false
	}
}

// -----------------------------------------------------------------------------
// 16. TOAST001 (P1) — Multi-line text passed to ctx.Notify(...) (truncated in single-line toast)
// -----------------------------------------------------------------------------

func passTOAST001(pkg *parsedPackage) []Finding {
	var out []Finding
	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Notify" || len(call.Args) == 0 {
				return true
			}
			if exprHasMultilineText(pf, call.Args[0]) {
				out = append(out, Finding{
					RuleID:   "TOAST001",
					Severity: SeverityP1,
					File:     pf.relPath,
					Line:     lineOf(pf, call.Pos()),
					Symbol:   "Notify",
					Message:  "Multi-line message passed to ctx.Notify(...); PiG renders Notify as a single-line toast and truncates subsequent lines.",
					Fix:      "Use ctx.SendMessage / widget / dialog for multi-line output, or collapse the notification to a single concise line.",
				})
			}
			return true
		})
	}
	return out
}

func exprHasMultilineText(pf *parsedFile, expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		s, ok := unquoteString(e)
		return ok && strings.Contains(s, "\n")
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return exprHasMultilineText(pf, e.X) || exprHasMultilineText(pf, e.Y)
		}
	case *ast.ParenExpr:
		return exprHasMultilineText(pf, e.X)
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		impPath, ok := importPathFor(pf, sel.X)
		if !ok {
			return false
		}
		if impPath == "strings" && sel.Sel.Name == "Join" && len(e.Args) >= 2 {
			if lit, ok := e.Args[1].(*ast.BasicLit); ok {
				if s, ok := unquoteString(lit); ok && strings.Contains(s, "\n") {
					return true
				}
			}
		}
		if impPath == "fmt" && sel.Sel.Name == "Sprintf" && len(e.Args) >= 1 {
			if lit, ok := e.Args[0].(*ast.BasicLit); ok {
				if s, ok := unquoteString(lit); ok && strings.Contains(s, "\n") {
					return true
				}
			}
		}
	}
	return false
}

// -----------------------------------------------------------------------------
// 17. MCP001 (P2) — Registering slash command "mcp" without stripping builtin:mcp in piglet.yaml
// -----------------------------------------------------------------------------

func passMCP001(pkg *parsedPackage) []Finding {
	if pkg.stripsMCP {
		return nil
	}
	var out []Finding
	for _, pf := range pkg.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name != "RegisterCommand" && sel.Sel.Name != "Command" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok {
				return true
			}
			s, ok := unquoteString(lit)
			if !ok || s != "mcp" {
				return true
			}
			out = append(out, Finding{
				RuleID:   "MCP001",
				Severity: SeverityP2,
				File:     pf.relPath,
				Line:     lineOf(pf, call.Pos()),
				Symbol:   sel.Sel.Name + `("mcp")`,
				Message:  "Extension registers command \"mcp\" while piglet.yaml does not strip builtin:mcp, causing a startup command conflict warning.",
				Fix:      "Strip builtin \"mcp\" in piglet.yaml (e.g. strip: [mcp]) or rename the extension slash command.",
			})
			return true
		})
	}
	return out
}
