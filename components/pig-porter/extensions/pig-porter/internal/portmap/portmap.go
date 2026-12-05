// Package portmap implements a derived, ungameable completeness verification engine
// for Piglet ports. It cross-checks a machine-extracted Upstream Surface Inventory
// (inventory.json) against a PortMap (portmap.json), verifies Go AST code symbols
// and unit tests, verifies cited suite proof cases, enforces a shrink-only gap
// baseline, and renders deterministic Markdown, JSON, and PARITY.md reports.
package portmap

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

// UpstreamSource identifies the pinned upstream repository and commit from which
// the surface inventory was extracted.
type UpstreamSource struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	RepoURL     string `json:"repoUrl"`
	Commit      string `json:"commit"` // 40-char git SHA
	ExtractedAt string `json:"extractedAt,omitempty"`
	Extractor   string `json:"extractor,omitempty"`
}

// SurfaceItem represents a single user-visible upstream surface element.
type SurfaceItem struct {
	ID          string   `json:"id"`
	Category    string   `json:"category"` // "tool" | "command" | "keybind" | "config" | "agent" | "theme" | "permission" | "feature"
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	UpstreamRef string   `json:"upstreamRef"`
	Required    bool     `json:"required,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// SurfaceInventory is the machine-extracted upstream surface catalog (inventory.json).
type SurfaceInventory struct {
	SchemaVersion int            `json:"schemaVersion"` // 1
	Upstream      UpstreamSource `json:"upstream"`
	Items         []SurfaceItem  `json:"items"`
}

// Status is the port disposition for a single SurfaceItem.
type Status string

const (
	StatusPorted      Status = "PORTED"
	StatusHost        Status = "HOST"
	StatusDesignedOut Status = "DESIGNED_OUT"
	StatusGap         Status = "GAP"
)

// ProofTier is the derived verification strength of a mapping entry.
type ProofTier string

const (
	TierDiff     ProofTier = "diff-proven"
	TierRuntime  ProofTier = "runtime-proven"
	TierUnit     ProofTier = "unit-proven"
	TierHost     ProofTier = "host-provided"
	TierExempt   ProofTier = "designed-out"
	TierUnproven ProofTier = "unproven"
)

// SymbolRef locates a Go AST symbol, string literal, or text token in a repo file.
type SymbolRef struct {
	File   string `json:"file"`
	Symbol string `json:"symbol"`
}

// MappingEntry maps one SurfaceItem ID to its implementation and proof.
type MappingEntry struct {
	ID         string      `json:"id"`
	Status     Status      `json:"status"`
	Code       []SymbolRef `json:"code,omitempty"`
	ProofCases []string    `json:"proofCases,omitempty"`
	UnitTests  []SymbolRef `json:"unitTests,omitempty"`
	HostRef    string      `json:"hostRef,omitempty"`
	Why        string      `json:"why,omitempty"`
	Category   string      `json:"category,omitempty"`
}

// PortMap maps every item in InventoryFile to its port status and proofs.
type PortMap struct {
	SchemaVersion   int            `json:"schemaVersion"` // 1
	Agent           string         `json:"agent"`
	InventoryFile   string         `json:"inventoryFile"`
	GapBaselineFile string         `json:"gapBaselineFile,omitempty"`
	Entries         []MappingEntry `json:"entries"`
}

// VerifyOptions configures portmap verification.
type VerifyOptions struct {
	// RepoRoot is the repository root for resolving SymbolRef.File paths.
	// Defaults to the directory containing portMapPath.
	RepoRoot string
	// PassedCases maps passing suite case IDs (both "id" and "kind/id") to their kind
	// ("diff", "dropin", "e2e", "pty", "tern") from a live RunSuite execution.
	PassedCases map[string]string
	// DeclaredCases maps declared suite case IDs (both "id" and "kind/id") to their kind
	// for standalone verification without executing the binary.
	DeclaredCases map[string]string
}

// Violation records a single portmap verification failure.
type Violation struct {
	Code    string `json:"code"`
	ItemID  string `json:"itemId,omitempty"`
	Message string `json:"message"`
}

// String formats a Violation as a concise single-line diagnostic.
func (v Violation) String() string {
	if v.ItemID != "" {
		return fmt.Sprintf("[%s] %s: %s", v.Code, v.ItemID, v.Message)
	}
	return fmt.Sprintf("[%s] %s", v.Code, v.Message)
}

// ItemResult holds the derived verification outcome for one inventory item.
type ItemResult struct {
	ID          string      `json:"id"`
	Category    string      `json:"category"`
	Name        string      `json:"name"`
	UpstreamRef string      `json:"upstreamRef"`
	Status      Status      `json:"status"`
	ProofTier   ProofTier   `json:"proofTier"`
	Code        []SymbolRef `json:"code,omitempty"`
	ProofCases  []string    `json:"proofCases,omitempty"`
	UnitTests   []SymbolRef `json:"unitTests,omitempty"`
	HostRef     string      `json:"hostRef,omitempty"`
	Why         string      `json:"why,omitempty"`
}

// CategoryStats aggregates completeness and proof depth metrics.
type CategoryStats struct {
	Category              string  `json:"category"`
	Total                 int     `json:"total"`
	Ported                int     `json:"ported"`
	Host                  int     `json:"host"`
	DesignedOut           int     `json:"designedOut"`
	Gap                   int     `json:"gap"`
	InScope               int     `json:"inScope"`
	InScopeCompletePct    float64 `json:"inScopeCompletePct"`
	PortedOfActionablePct float64 `json:"portedOfActionablePct"`
	DiffProven            int     `json:"diffProven"`
	RuntimeProven         int     `json:"runtimeProven"`
	UnitProven            int     `json:"unitProven"`
}

func (c *CategoryStats) finalize() {
	c.InScope = c.Ported + c.Host + c.Gap
	if c.InScope == 0 {
		c.InScopeCompletePct = 100
	} else {
		c.InScopeCompletePct = float64(c.Ported+c.Host) / float64(c.InScope) * 100
	}
	actionable := c.Ported + c.Gap
	if actionable == 0 {
		c.PortedOfActionablePct = 100
	} else {
		c.PortedOfActionablePct = float64(c.Ported) / float64(actionable) * 100
	}
}

// Report is the complete derived verification output.
type Report struct {
	Agent         string          `json:"agent"`
	Upstream      UpstreamSource  `json:"upstream"`
	PortMapFile   string          `json:"portMapFile"`
	InventoryFile string          `json:"inventoryFile"`
	Overall       CategoryStats   `json:"overall"`
	Categories    []CategoryStats `json:"categories"`
	Items         []ItemResult    `json:"items"`
	Gaps          []string        `json:"gaps,omitempty"`
	Violations    []Violation     `json:"violations,omitempty"`
}

// OK reports whether verification succeeded with zero violations.
func (r *Report) OK() bool {
	return r != nil && len(r.Violations) == 0
}

// SummaryLine returns a compact single-line metrics summary suitable for suite reports.
func (r *Report) SummaryLine() string {
	if r == nil {
		return ""
	}
	o := r.Overall
	return fmt.Sprintf("inScope=%.1f%% (%d/%d) ported=%d host=%d gap=%d out=%d diff=%d runtime=%d unit=%d",
		o.InScopeCompletePct, o.Ported+o.Host, o.InScope,
		o.Ported, o.Host, o.Gap, o.DesignedOut,
		o.DiffProven, o.RuntimeProven, o.UnitProven)
}

// DeclaredCasesFromSuite extracts a map of declared case IDs (both "id" and "kind/id")
// to their case kind ("dropin", "e2e", "tern", "pty", "diff").
func DeclaredCasesFromSuite(s *spec.Suite) map[string]string {
	out := make(map[string]string)
	if s == nil {
		return out
	}
	add := func(kind, id string) {
		if id == "" {
			return
		}
		out[id] = kind
		out[kind+"/"+id] = kind
	}
	for _, c := range s.DropIn {
		add("dropin", c.ID)
	}
	for _, c := range s.Scenarios {
		add("e2e", c.ID)
	}
	for _, c := range s.TernSuites {
		add("tern", c.ID)
	}
	for _, c := range s.PTYSuites {
		add("pty", c.ID)
	}
	for _, c := range s.DiffSuites {
		add("diff", c.ID)
	}
	return out
}

// LoadInventory reads and parses a SurfaceInventory JSON file.
func LoadInventory(path string) (*SurfaceInventory, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read inventory %q: %w", path, err)
	}
	var inv SurfaceInventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		return nil, fmt.Errorf("parse inventory %q: %w", path, err)
	}
	if inv.SchemaVersion != 1 {
		return nil, fmt.Errorf("inventory %q: unsupported schemaVersion %d (expected 1)", path, inv.SchemaVersion)
	}
	return &inv, nil
}

// LoadPortMap reads and parses a PortMap JSON file.
func LoadPortMap(path string) (*PortMap, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read portmap %q: %w", path, err)
	}
	var pm PortMap
	if err := json.Unmarshal(raw, &pm); err != nil {
		return nil, fmt.Errorf("parse portmap %q: %w", path, err)
	}
	if pm.SchemaVersion != 1 {
		return nil, fmt.Errorf("portmap %q: unsupported schemaVersion %d (expected 1)", path, pm.SchemaVersion)
	}
	if strings.TrimSpace(pm.InventoryFile) == "" {
		return nil, fmt.Errorf("portmap %q: inventoryFile is required", path)
	}
	return &pm, nil
}

// WriteGapBaseline writes sorted unique gap IDs (one per line) to path.
func WriteGapBaseline(path string, gapIDs []string) error {
	seen := make(map[string]struct{}, len(gapIDs))
	sorted := make([]string, 0, len(gapIDs))
	for _, id := range gapIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)

	var b strings.Builder
	b.WriteString("# Shrink-only gap baseline (managed by porter portmap --update-baseline)\n")
	for _, id := range sorted {
		b.WriteString(id)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create baseline dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("write gap baseline %q: %w", path, err)
	}
	return nil
}

func loadGapBaseline(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var ids []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ids = append(ids, line)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// Verify loads portMapPath and its referenced inventory.json, runs all completeness,
// AST symbol/test, proof case, and shrink-only gap baseline checks, and returns a Report.
func Verify(portMapPath string, opts VerifyOptions) (*Report, error) {
	pm, err := LoadPortMap(portMapPath)
	if err != nil {
		return nil, err
	}
	pmDir := filepath.Dir(portMapPath)
	invPath := pm.InventoryFile
	if !filepath.IsAbs(invPath) {
		invPath = filepath.Join(pmDir, invPath)
	}
	inv, err := LoadInventory(invPath)
	if err != nil {
		return nil, err
	}

	repoRoot := opts.RepoRoot
	if strings.TrimSpace(repoRoot) == "" {
		repoRoot = pmDir
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve repoRoot %q: %w", repoRoot, err)
	}

	rep := &Report{
		Agent:         pm.Agent,
		Upstream:      inv.Upstream,
		PortMapFile:   portMapPath,
		InventoryFile: invPath,
		Overall:       CategoryStats{Category: "overall"},
	}

	addViol := func(code, itemID, msg string) {
		rep.Violations = append(rep.Violations, Violation{
			Code:    code,
			ItemID:  itemID,
			Message: msg,
		})
	}

	// Index inventory items and check duplicates.
	invByID := make(map[string]SurfaceItem, len(inv.Items))
	invOrder := make([]string, 0, len(inv.Items))
	for _, it := range inv.Items {
		if strings.TrimSpace(it.ID) == "" {
			addViol("EMPTY_INVENTORY_ID", "", "inventory item has empty id")
			continue
		}
		if _, dup := invByID[it.ID]; dup {
			addViol("DUPLICATE_INVENTORY_ID", it.ID, "duplicate item ID in inventory.json")
			continue
		}
		invByID[it.ID] = it
		invOrder = append(invOrder, it.ID)
	}

	// Index portmap entries and check duplicates & unknown IDs.
	entryByID := make(map[string]MappingEntry, len(pm.Entries))
	for _, e := range pm.Entries {
		if strings.TrimSpace(e.ID) == "" {
			addViol("EMPTY_PORTMAP_ID", "", "portmap entry has empty id")
			continue
		}
		if _, dup := entryByID[e.ID]; dup {
			addViol("DUPLICATE_PORTMAP_ID", e.ID, "duplicate entry ID in portmap.json")
			continue
		}
		entryByID[e.ID] = e
		if _, exists := invByID[e.ID]; !exists {
			addViol("UNKNOWN_PORTMAP_ITEM", e.ID, "entry ID does not exist in inventory.json")
		}
	}

	// Check orphans (inventory items missing from portmap).
	for _, id := range invOrder {
		if _, exists := entryByID[id]; !exists {
			addViol("ORPHAN_INVENTORY_ITEM", id, "inventory item has no entry in portmap.json")
		}
	}

	cache := newASTCache(absRepo)
	catMap := make(map[string]*CategoryStats)
	getCat := func(cat string) *CategoryStats {
		if cat == "" {
			cat = "uncategorized"
		}
		cs, ok := catMap[cat]
		if !ok {
			cs = &CategoryStats{Category: cat}
			catMap[cat] = cs
		}
		return cs
	}

	currentGaps := make(map[string]bool)

	// Evaluate every inventory item that has a mapping entry.
	for _, id := range invOrder {
		item := invByID[id]
		entry, ok := entryByID[id]
		if !ok {
			continue
		}

		if entry.Category != "" && entry.Category != item.Category {
			addViol("CATEGORY_MISMATCH", id, fmt.Sprintf("portmap category %q != inventory category %q", entry.Category, item.Category))
		}

		res := ItemResult{
			ID:          item.ID,
			Category:    item.Category,
			Name:        item.Name,
			UpstreamRef: item.UpstreamRef,
			Status:      entry.Status,
			Code:        entry.Code,
			ProofCases:  entry.ProofCases,
			UnitTests:   entry.UnitTests,
			HostRef:     entry.HostRef,
			Why:         entry.Why,
		}

		cs := getCat(item.Category)
		cs.Total++
		rep.Overall.Total++

		switch entry.Status {
		case StatusPorted:
			cs.Ported++
			rep.Overall.Ported++
			tier := verifyPortedEntry(entry, cache, opts, addViol)
			res.ProofTier = tier
			switch tier {
			case TierDiff:
				cs.DiffProven++
				rep.Overall.DiffProven++
			case TierRuntime:
				cs.RuntimeProven++
				rep.Overall.RuntimeProven++
			case TierUnit:
				cs.UnitProven++
				rep.Overall.UnitProven++
			}

		case StatusHost:
			cs.Host++
			rep.Overall.Host++
			res.ProofTier = TierHost
			if strings.TrimSpace(entry.HostRef) == "" {
				addViol("MISSING_HOST_REF", id, "HOST entry requires non-empty hostRef")
			}

		case StatusDesignedOut:
			cs.DesignedOut++
			rep.Overall.DesignedOut++
			res.ProofTier = TierExempt
			if strings.TrimSpace(entry.Why) == "" {
				addViol("MISSING_WHY", id, "DESIGNED_OUT entry requires non-empty why")
			}

		case StatusGap:
			cs.Gap++
			rep.Overall.Gap++
			res.ProofTier = TierUnproven
			currentGaps[id] = true
			rep.Gaps = append(rep.Gaps, id)
			if strings.TrimSpace(entry.Why) == "" {
				addViol("MISSING_WHY", id, "GAP entry requires non-empty why")
			}

		default:
			res.ProofTier = TierUnproven
			addViol("INVALID_STATUS", id, fmt.Sprintf("invalid status %q (expected PORTED, HOST, DESIGNED_OUT, or GAP)", entry.Status))
		}

		rep.Items = append(rep.Items, res)
	}

	sort.Strings(rep.Gaps)

	// Finalize stats in deterministic category order.
	rep.Overall.finalize()
	catNames := make([]string, 0, len(catMap))
	for name := range catMap {
		catNames = append(catNames, name)
	}
	sort.Strings(catNames)
	for _, name := range catNames {
		cs := catMap[name]
		cs.finalize()
		rep.Categories = append(rep.Categories, *cs)
	}

	// Shrink-only gap baseline verification.
	if strings.TrimSpace(pm.GapBaselineFile) != "" {
		basePath := pm.GapBaselineFile
		if !filepath.IsAbs(basePath) {
			basePath = filepath.Join(pmDir, basePath)
		}
		baselineIDs, err := loadGapBaseline(basePath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				addViol("MISSING_GAP_BASELINE", "", fmt.Sprintf("gapBaselineFile %q does not exist (run with --update-baseline to create)", pm.GapBaselineFile))
			} else {
				return nil, fmt.Errorf("read gap baseline %q: %w", basePath, err)
			}
		} else {
			baseSet := make(map[string]bool, len(baselineIDs))
			for _, id := range baselineIDs {
				baseSet[id] = true
				if !currentGaps[id] {
					addViol("STALE_GAP_BASELINE", id, "baseline gap ID is no longer GAP (run with --update-baseline to shrink)")
				}
			}
			for _, id := range rep.Gaps {
				if !baseSet[id] {
					addViol("NEW_GAP_REGRESSION", id, "GAP item is not in shrink-only gap baseline")
				}
			}
		}
	}

	return rep, nil
}

func verifyPortedEntry(
	entry MappingEntry,
	cache *astCache,
	opts VerifyOptions,
	addViol func(code, itemID, msg string),
) ProofTier {
	id := entry.ID
	if len(entry.Code) == 0 {
		addViol("MISSING_CODE_REF", id, "PORTED entry requires at least 1 code symbolRef")
	}
	for _, ref := range entry.Code {
		if err := cache.verifyCodeRef(ref); err != nil {
			addViol("INVALID_CODE_REF", id, err.Error())
		}
	}

	if len(entry.ProofCases) == 0 && len(entry.UnitTests) == 0 {
		addViol("MISSING_PROOF", id, "PORTED entry requires at least 1 proofCases or unitTests entry")
		return TierUnproven
	}

	hasDiff := false
	hasRuntime := false
	hasValidUnit := false

	// Verify cited proof cases against PassedCases (live run) or DeclaredCases (standalone).
	for _, pc := range entry.ProofCases {
		pc = strings.TrimSpace(pc)
		if pc == "" {
			addViol("UNPROVEN_CASE", id, "empty proofCases entry")
			continue
		}
		var kind string
		switch {
		case opts.PassedCases != nil:
			k, ok := opts.PassedCases[pc]
			if !ok {
				addViol("UNPROVEN_CASE", id, fmt.Sprintf("proof case %q did not pass in this suite run", pc))
				continue
			}
			kind = k
		case opts.DeclaredCases != nil:
			k, ok := opts.DeclaredCases[pc]
			if !ok {
				addViol("UNPROVEN_CASE", id, fmt.Sprintf("proof case %q is not declared in suite", pc))
				continue
			}
			kind = k
		default:
			kind = inferCaseKind(pc)
		}
		switch kind {
		case "diff":
			hasDiff = true
		case "dropin", "e2e", "pty", "tern":
			hasRuntime = true
		default:
			hasRuntime = true
		}
	}

	// Verify cited Go unit tests via AST.
	for _, ut := range entry.UnitTests {
		if err := cache.verifyUnitTestRef(ut); err != nil {
			if errors.Is(err, errTrivialTest) {
				addViol("TRIVIAL_TEST", id, err.Error())
			} else {
				addViol("INVALID_UNIT_TEST", id, err.Error())
			}
		} else {
			hasValidUnit = true
		}
	}

	switch {
	case hasDiff:
		return TierDiff
	case hasRuntime:
		return TierRuntime
	case hasValidUnit:
		return TierUnit
	default:
		addViol("UNPROVEN_PORTED", id, "PORTED entry has no valid passing proof")
		return TierUnproven
	}
}

func inferCaseKind(caseID string) string {
	if idx := strings.IndexByte(caseID, '/'); idx > 0 {
		return caseID[:idx]
	}
	return "runtime"
}

// astCache caches parsed Go AST symbols/literals/tests and non-Go file contents
// per relative file path so large portmaps verify in milliseconds.
type astCache struct {
	absRepo string
	goFiles map[string]*parsedGoFile
	text    map[string]string
}

var errTrivialTest = errors.New("trivial unit test")

type parsedGoFile struct {
	symbols   map[string]bool
	testFuncs map[string]*ast.FuncDecl
	literals  map[string]bool
}

func newASTCache(absRepo string) *astCache {
	return &astCache{
		absRepo: absRepo,
		goFiles: make(map[string]*parsedGoFile),
		text:    make(map[string]string),
	}
}

func (c *astCache) resolvePath(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", errors.New("empty file path")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("file path %q must be relative to repoRoot", rel)
	}
	abs := filepath.Clean(filepath.Join(c.absRepo, rel))
	r, err := filepath.Rel(c.absRepo, abs)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", rel, err)
	}
	if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("file path %q escapes repoRoot", rel)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("file %q not found: %w", rel, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("file %q is a directory", rel)
	}
	return abs, nil
}

func (c *astCache) loadGoFile(absPath string) (*parsedGoFile, error) {
	if pf, ok := c.goFiles[absPath]; ok {
		return pf, nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, absPath, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse Go file %q: %w", absPath, err)
	}
	pf := &parsedGoFile{
		symbols:   make(map[string]bool),
		testFuncs: make(map[string]*ast.FuncDecl),
		literals:  make(map[string]bool),
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			pf.symbols[name] = true
			if d.Recv == nil {
				if strings.HasPrefix(name, "Test") {
					pf.testFuncs[name] = d
				}
			} else if len(d.Recv.List) > 0 {
				recvType := extractRecvTypeName(d.Recv.List[0].Type)
				if recvType != "" {
					pf.symbols[recvType+"."+name] = true
					pf.symbols["(*"+recvType+")."+name] = true
				}
			}
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				switch s := sp.(type) {
				case *ast.TypeSpec:
					pf.symbols[s.Name.Name] = true
				case *ast.ValueSpec:
					for _, ident := range s.Names {
						pf.symbols[ident.Name] = true
					}
				}
			}
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		pf.literals[lit.Value] = true
		if unq, err := strconv.Unquote(lit.Value); err == nil {
			pf.literals[unq] = true
		}
		return true
	})

	c.goFiles[absPath] = pf
	return pf, nil
}

func extractRecvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return extractRecvTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return extractRecvTypeName(t.X)
	case *ast.IndexListExpr:
		return extractRecvTypeName(t.X)
	default:
		return ""
	}
}

func (c *astCache) verifyCodeRef(ref SymbolRef) error {
	sym := strings.TrimSpace(ref.Symbol)
	if sym == "" {
		return fmt.Errorf("code ref in %q has empty symbol", ref.File)
	}
	abs, err := c.resolvePath(ref.File)
	if err != nil {
		return err
	}
	if strings.HasSuffix(abs, ".go") {
		pf, err := c.loadGoFile(abs)
		if err != nil {
			return err
		}
		if strings.HasPrefix(sym, `"`) && strings.HasSuffix(sym, `"`) {
			if pf.literals[sym] {
				return nil
			}
			if unq, err := strconv.Unquote(sym); err == nil && pf.literals[unq] {
				return nil
			}
			return fmt.Errorf("string literal %s not found in %q", sym, ref.File)
		}
		if pf.symbols[sym] || pf.literals[sym] {
			return nil
		}
		return fmt.Errorf("Go symbol or literal %q not found in %q", sym, ref.File)
	}

	// Non-Go file: verbatim substring check.
	content, ok := c.text[abs]
	if !ok {
		raw, err := os.ReadFile(abs)
		if err != nil {
			return fmt.Errorf("read %q: %w", ref.File, err)
		}
		content = string(raw)
		c.text[abs] = content
	}
	if !strings.Contains(content, sym) {
		return fmt.Errorf("token %q not found in %q", sym, ref.File)
	}
	return nil
}

func (c *astCache) verifyUnitTestRef(ref SymbolRef) error {
	sym := strings.TrimSpace(ref.Symbol)
	if sym == "" {
		return fmt.Errorf("unitTest ref in %q has empty symbol", ref.File)
	}
	if !strings.HasSuffix(ref.File, "_test.go") {
		return fmt.Errorf("unitTest file %q must end with _test.go", ref.File)
	}
	abs, err := c.resolvePath(ref.File)
	if err != nil {
		return err
	}
	pf, err := c.loadGoFile(abs)
	if err != nil {
		return err
	}
	fn, ok := pf.testFuncs[sym]
	if !ok {
		return fmt.Errorf("Go test function %q not found in %q", sym, ref.File)
	}
	if isTrivialTestFunc(fn) {
		return fmt.Errorf("%w: Go test function %q in %q has no non-trivial assertions or logic (empty or log/skip-only body)", errTrivialTest, sym, ref.File)
	}
	return nil
}

// isTrivialTestFunc returns true if a Test* function body has 0 non-trivial statements
// (empty body, or only t.Log/t.Logf/t.Skip/t.Skipf/t.SkipNow/t.Parallel/t.Helper calls
// with zero assertions, other calls, assignments, or control flow).
func isTrivialTestFunc(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Body == nil || len(fn.Body.List) == 0 {
		return true
	}
	testParam := ""
	if fn.Type != nil && fn.Type.Params != nil && len(fn.Type.Params.List) > 0 {
		if len(fn.Type.Params.List[0].Names) > 0 {
			testParam = fn.Type.Params.List[0].Names[0].Name
		}
	}
	for _, stmt := range fn.Body.List {
		if !isTrivialTestStmt(stmt, testParam) {
			return false
		}
	}
	return true
}

func isTrivialTestStmt(stmt ast.Stmt, testParam string) bool {
	switch s := stmt.(type) {
	case *ast.EmptyStmt:
		return true
	case *ast.BlockStmt:
		for _, inner := range s.List {
			if !isTrivialTestStmt(inner, testParam) {
				return false
			}
		}
		return true
	case *ast.ReturnStmt:
		return len(s.Results) == 0
	case *ast.ExprStmt:
		call, ok := s.X.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if testParam != "" {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == testParam {
				switch sel.Sel.Name {
				case "Log", "Logf", "Skip", "Skipf", "SkipNow", "Parallel", "Helper":
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

// FormatJSON renders the Report as indented UTF-8 JSON.
func (r *Report) FormatJSON() (string, error) {
	if r == nil {
		return "{}", nil
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal portmap report: %w", err)
	}
	return string(raw) + "\n", nil
}

// FormatMarkdown renders a human-readable completeness summary, proof-depth breakdown,
// gap list, and violation list.
func (r *Report) FormatMarkdown() string {
	if r == nil {
		return "# Porter PortMap Report\n\nNo report data.\n"
	}
	var b strings.Builder
	verdict := "PASS"
	if !r.OK() {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "# Porter PortMap Report: %s\n\n", r.Agent)
	fmt.Fprintf(&b, "- **Verdict:** **%s**\n", verdict)
	if r.Upstream.Name != "" {
		fmt.Fprintf(&b, "- **Upstream:** `%s` `%s` (`%s`)\n", r.Upstream.Name, r.Upstream.Version, shortCommit(r.Upstream.Commit))
	}
	fmt.Fprintf(&b, "- **Summary:** %s\n\n", r.SummaryLine())

	b.WriteString("## Completeness by Category\n\n")
	b.WriteString("| Category | Total | Ported | Host | Out | Gap | In-Scope % | Actionable % |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, c := range r.Categories {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d | %.1f%% | %.1f%% |\n",
			c.Category, c.Total, c.Ported, c.Host, c.DesignedOut, c.Gap,
			c.InScopeCompletePct, c.PortedOfActionablePct)
	}
	o := r.Overall
	fmt.Fprintf(&b, "| **overall** | **%d** | **%d** | **%d** | **%d** | **%d** | **%.1f%%** | **%.1f%%** |\n\n",
		o.Total, o.Ported, o.Host, o.DesignedOut, o.Gap,
		o.InScopeCompletePct, o.PortedOfActionablePct)

	b.WriteString("## Proof Depth (PORTED)\n\n")
	fmt.Fprintf(&b, "- **diff-proven:** %d\n", o.DiffProven)
	fmt.Fprintf(&b, "- **runtime-proven:** %d\n", o.RuntimeProven)
	fmt.Fprintf(&b, "- **unit-proven:** %d\n\n", o.UnitProven)

	if len(r.Gaps) > 0 {
		b.WriteString("## Remaining Gaps\n\n")
		for _, id := range r.Gaps {
			fmt.Fprintf(&b, "- `%s`\n", id)
		}
		b.WriteByte('\n')
	}

	if len(r.Violations) > 0 {
		b.WriteString("## Violations\n\n")
		for _, v := range r.Violations {
			fmt.Fprintf(&b, "- %s\n", v.String())
		}
		b.WriteByte('\n')
	}

	return b.String()
}

// FormatParityDoc generates a complete, deterministic PARITY.md document.
func (r *Report) FormatParityDoc() string {
	if r == nil {
		return "<!-- Generated by porter portmap; do not hand-edit -->\n\nNo report data.\n"
	}
	var b strings.Builder
	b.WriteString("<!-- Generated by porter portmap; do not hand-edit -->\n\n")
	fmt.Fprintf(&b, "# %s Parity Matrix\n\n", r.Agent)

	b.WriteString("## Upstream Pin\n\n")
	fmt.Fprintf(&b, "- **Name:** `%s`\n", r.Upstream.Name)
	fmt.Fprintf(&b, "- **Version:** `%s`\n", r.Upstream.Version)
	if r.Upstream.RepoURL != "" {
		fmt.Fprintf(&b, "- **Repo:** %s\n", r.Upstream.RepoURL)
	}
	if r.Upstream.Commit != "" {
		fmt.Fprintf(&b, "- **Commit:** `%s`\n", r.Upstream.Commit)
	}
	b.WriteByte('\n')

	b.WriteString("## Summary\n\n")
	b.WriteString("| Category | Total | Ported | Host | Designed Out | Gap | In-Scope % | Actionable % | Diff | Runtime | Unit |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, c := range r.Categories {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d | %.1f%% | %.1f%% | %d | %d | %d |\n",
			c.Category, c.Total, c.Ported, c.Host, c.DesignedOut, c.Gap,
			c.InScopeCompletePct, c.PortedOfActionablePct,
			c.DiffProven, c.RuntimeProven, c.UnitProven)
	}
	o := r.Overall
	fmt.Fprintf(&b, "| **overall** | **%d** | **%d** | **%d** | **%d** | **%d** | **%.1f%%** | **%.1f%%** | **%d** | **%d** | **%d** |\n\n",
		o.Total, o.Ported, o.Host, o.DesignedOut, o.Gap,
		o.InScopeCompletePct, o.PortedOfActionablePct,
		o.DiffProven, o.RuntimeProven, o.UnitProven)

	byCat := make(map[string][]ItemResult)
	for _, it := range r.Items {
		cat := it.Category
		if cat == "" {
			cat = "uncategorized"
		}
		byCat[cat] = append(byCat[cat], it)
	}

	for _, c := range r.Categories {
		items := byCat[c.Category]
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		fmt.Fprintf(&b, "## %s\n\n", c.Category)
		b.WriteString("| ID | Name | Status | Proof Tier | Code | Proof / Rationale |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, it := range items {
			codeStr := formatSymbolRefs(it.Code)
			proofStr := formatItemProof(it)
			fmt.Fprintf(&b, "| `%s` | %s | `%s` | `%s` | %s | %s |\n",
				escapeMD(it.ID), escapeMD(it.Name), it.Status, it.ProofTier,
				escapeMD(codeStr), escapeMD(proofStr))
		}
		b.WriteByte('\n')
	}

	return b.String()
}

func formatSymbolRefs(refs []SymbolRef) string {
	if len(refs) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(refs))
	for _, ref := range refs {
		parts = append(parts, fmt.Sprintf("`%s:%s`", ref.File, ref.Symbol))
	}
	return strings.Join(parts, ", ")
}

func formatItemProof(it ItemResult) string {
	var parts []string
	for _, pc := range it.ProofCases {
		parts = append(parts, fmt.Sprintf("`%s`", pc))
	}
	for _, ut := range it.UnitTests {
		parts = append(parts, fmt.Sprintf("`%s:%s`", ut.File, ut.Symbol))
	}
	if it.HostRef != "" {
		parts = append(parts, "host: "+it.HostRef)
	}
	if it.Why != "" {
		parts = append(parts, it.Why)
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "; ")
}

func escapeMD(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func shortCommit(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
