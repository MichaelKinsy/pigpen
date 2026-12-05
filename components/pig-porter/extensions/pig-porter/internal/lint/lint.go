package lint

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Severity classifies the impact of a static lint finding.
type Severity string

const (
	SeverityP0 Severity = "P0"
	SeverityP1 Severity = "P1"
	SeverityP2 Severity = "P2"
)

// Finding describes a single static invariant violation located via Go AST analysis.
type Finding struct {
	RuleID   string   `json:"ruleId"`
	Severity Severity `json:"severity"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Symbol   string   `json:"symbol,omitempty"`
	Message  string   `json:"message"`
	Fix      string   `json:"fix"`
}

// Options configures Audit execution.
// Use DefaultOptions() for the standard configuration (IncludeP2: true).
type Options struct {
	IncludeP2   bool
	ExcludeDirs []string
}

// DefaultOptions returns the recommended default audit options (IncludeP2: true).
func DefaultOptions() Options {
	return Options{IncludeP2: true}
}

// Report aggregates all findings produced by an Audit run.
type Report struct {
	RepoRoot     string           `json:"repoRoot"`
	FilesScanned int              `json:"filesScanned"`
	Findings     []Finding        `json:"findings"`
	Counts       map[Severity]int `json:"counts"`
}

// OK reports whether the audit succeeded with zero P0 and zero P1 findings.
func (r *Report) OK() bool {
	if r == nil {
		return false
	}
	return r.Counts[SeverityP0] == 0 && r.Counts[SeverityP1] == 0
}

// FormatJSON renders the Report as indented UTF-8 JSON.
func (r *Report) FormatJSON() ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("lint: nil report")
	}
	return json.MarshalIndent(r, "", "  ")
}

// FormatMarkdown renders the Report as a human-readable Markdown summary.
func (r *Report) FormatMarkdown() string {
	if r == nil {
		return "# Lint Report\n\nNo report available.\n"
	}
	var b strings.Builder
	status := "PASS"
	if !r.OK() {
		status = "FAIL"
	}
	fmt.Fprintf(&b, "# Static Lint Report (%s)\n\n", status)
	fmt.Fprintf(&b, "- **Root:** `%s`\n", r.RepoRoot)
	fmt.Fprintf(&b, "- **Files scanned:** %d\n", r.FilesScanned)
	fmt.Fprintf(&b, "- **Findings:** P0=%d, P1=%d, P2=%d (total %d)\n\n",
		r.Counts[SeverityP0], r.Counts[SeverityP1], r.Counts[SeverityP2], len(r.Findings))

	if len(r.Findings) == 0 {
		b.WriteString("No findings.\n")
		return b.String()
	}

	b.WriteString("| Severity | Rule | Location | Symbol | Message | Fix |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, f := range r.Findings {
		loc := fmt.Sprintf("`%s:%d`", f.File, f.Line)
		sym := "-"
		if f.Symbol != "" {
			sym = fmt.Sprintf("`%s`", f.Symbol)
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %s | %s | %s |\n",
			f.Severity,
			f.RuleID,
			loc,
			sym,
			escapeMDCell(f.Message),
			escapeMDCell(f.Fix),
		)
	}
	return b.String()
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

var defaultSkippedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"testdata":     true,
}

type parsedFile struct {
	relPath string
	absPath string
	pkgName string
	isMain  bool
	inCmd   bool
	fset    *token.FileSet
	file    *ast.File
	imports map[string]string // local name -> unquoted import path
}

type parsedPackage struct {
	dir       string
	pkgName   string
	isMain    bool
	inCmd     bool
	repoRoot  string
	stripsMCP bool
	files     []*parsedFile
}

// Audit walks all non-test Go files under repoRoot, parses their ASTs, and runs
// all static invariant verification passes.
func Audit(repoRoot string, opts Options) (*Report, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, fmt.Errorf("lint: repoRoot must not be empty")
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("lint: resolve repoRoot: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("lint: stat repoRoot: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("lint: repoRoot %q is not a directory", absRoot)
	}

	excluded := make(map[string]bool, len(defaultSkippedDirs)+len(opts.ExcludeDirs))
	for k := range defaultSkippedDirs {
		excluded[k] = true
	}
	var excludedRelPrefixes []string
	for _, d := range opts.ExcludeDirs {
		clean := filepath.ToSlash(strings.TrimSpace(d))
		clean = strings.Trim(clean, "/")
		if clean == "" {
			continue
		}
		if strings.Contains(clean, "/") {
			excludedRelPrefixes = append(excludedRelPrefixes, clean)
		} else {
			excluded[clean] = true
		}
	}

	stripsMCP := repoStripsBuiltinMCP(absRoot)

	fset := token.NewFileSet()
	pkgByDir := make(map[string]*parsedPackage)
	var pkgDirs []string
	filesScanned := 0
	err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p == absRoot {
				return nil
			}
			name := d.Name()
			if excluded[name] {
				return filepath.SkipDir
			}
			rel, relErr := filepath.Rel(absRoot, p)
			if relErr == nil {
				relSlash := filepath.ToSlash(rel)
				for _, pref := range excludedRelPrefixes {
					if relSlash == pref || strings.HasPrefix(relSlash, pref+"/") {
						return filepath.SkipDir
					}
				}
			}
			return nil
		}

		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}

		rel, relErr := filepath.Rel(absRoot, p)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)

		astFile, parseErr := parser.ParseFile(fset, p, nil, parser.ParseComments)
		if parseErr != nil {
			return fmt.Errorf("lint: parse %s: %w", relSlash, parseErr)
		}

		dir := path.Dir(relSlash)
		inCmd := isCmdPath(relSlash)
		pkgName := astFile.Name.Name
		pf := &parsedFile{
			relPath: relSlash,
			absPath: p,
			pkgName: pkgName,
			isMain:  pkgName == "main",
			inCmd:   inCmd,
			fset:    fset,
			file:    astFile,
			imports: buildImportMap(astFile),
		}

		pkg, ok := pkgByDir[dir]
		if !ok {
			pkg = &parsedPackage{
				dir:       dir,
				pkgName:   pkgName,
				isMain:    pf.isMain,
				inCmd:     inCmd,
				repoRoot:  absRoot,
				stripsMCP: stripsMCP,
			}
			pkgByDir[dir] = pkg
			pkgDirs = append(pkgDirs, dir)
		}
		pkg.files = append(pkg.files, pf)
		filesScanned++
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Strings(pkgDirs)

	var allFindings []Finding
	for _, dir := range pkgDirs {
		pkg := pkgByDir[dir]
		sort.Slice(pkg.files, func(i, j int) bool {
			return pkg.files[i].relPath < pkg.files[j].relPath
		})
		allFindings = append(allFindings, runAllPasses(pkg)...)
	}

	filtered := make([]Finding, 0, len(allFindings))
	counts := map[Severity]int{
		SeverityP0: 0,
		SeverityP1: 0,
		SeverityP2: 0,
	}
	for _, f := range allFindings {
		if f.Severity == SeverityP2 && !opts.IncludeP2 {
			continue
		}
		filtered = append(filtered, f)
		counts[f.Severity]++
	}

	sort.Slice(filtered, func(i, j int) bool {
		ri, rj := severityRank(filtered[i].Severity), severityRank(filtered[j].Severity)
		if ri != rj {
			return ri < rj
		}
		if filtered[i].File != filtered[j].File {
			return filtered[i].File < filtered[j].File
		}
		if filtered[i].Line != filtered[j].Line {
			return filtered[i].Line < filtered[j].Line
		}
		if filtered[i].RuleID != filtered[j].RuleID {
			return filtered[i].RuleID < filtered[j].RuleID
		}
		return filtered[i].Symbol < filtered[j].Symbol
	})

	return &Report{
		RepoRoot:     absRoot,
		FilesScanned: filesScanned,
		Findings:     filtered,
		Counts:       counts,
	}, nil
}

func severityRank(s Severity) int {
	switch s {
	case SeverityP0:
		return 0
	case SeverityP1:
		return 1
	case SeverityP2:
		return 2
	default:
		return 3
	}
}

func isCmdPath(relSlash string) bool {
	return relSlash == "cmd" ||
		strings.HasPrefix(relSlash, "cmd/") ||
		strings.Contains(relSlash, "/cmd/")
}

func buildImportMap(file *ast.File) map[string]string {
	m := make(map[string]string, len(file.Imports))
	for _, spec := range file.Imports {
		if spec.Path == nil {
			continue
		}
		impPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		var local string
		if spec.Name != nil {
			if spec.Name.Name == "_" || spec.Name.Name == "." {
				continue
			}
			local = spec.Name.Name
		} else {
			local = path.Base(impPath)
		}
		m[local] = impPath
	}
	return m
}

// repoStripsBuiltinMCP inspects piglet.yaml (or piglet.yml) in repoRoot to check
// whether the built-in "mcp" extension is stripped or disabled.
func repoStripsBuiltinMCP(repoRoot string) bool {
	for _, name := range []string{"piglet.yaml", "piglet.yml"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, name))
		if err != nil {
			continue
		}
		content := string(raw)
		if yamlStripsMCP(content) {
			return true
		}
	}
	return false
}

func yamlStripsMCP(content string) bool {
	lines := strings.Split(content, "\n")
	inStripSection := false
	stripIndent := 0
	for _, rawLine := range lines {
		// Strip inline comments.
		line := rawLine
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		lower := strings.ToLower(trimmed)

		// Inline list form: strip: [mcp, ...] or strip_extensions: [mcp] or disable: [mcp]
		if strings.HasPrefix(lower, "strip") || strings.HasPrefix(lower, "disable") || strings.HasPrefix(lower, "exclude") {
			if colon := strings.IndexByte(lower, ':'); colon >= 0 {
				rest := strings.TrimSpace(lower[colon+1:])
				if rest == "" {
					inStripSection = true
					stripIndent = indent
					continue
				}
				if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
					inner := strings.TrimSpace(rest[1 : len(rest)-1])
					for _, item := range strings.Split(inner, ",") {
						tok := strings.Trim(strings.TrimSpace(item), `"'`)
						if tok == "mcp" || tok == "builtin:mcp" {
							return true
						}
					}
				}
				inStripSection = false
				continue
			}
		}

		if inStripSection {
			if indent <= stripIndent && !strings.HasPrefix(trimmed, "-") {
				inStripSection = false
				continue
			}
			if strings.HasPrefix(trimmed, "-") {
				tok := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")), `"'`)
				if strings.ToLower(tok) == "mcp" || strings.ToLower(tok) == "builtin:mcp" {
					return true
				}
			}
		}
	}
	return false
}
