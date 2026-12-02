// Package allowlist implements a strict, classified, citation-verified allowlist
// engine with zero-stale enforcement for pig-porter parity verification.
package allowlist

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Class categorizes why a behavioral or surface divergence is allowed.
type Class string

const (
	ClassOnPurpose        Class = "ON_PURPOSE"
	ClassHost             Class = "HOST"
	ClassListed           Class = "LISTED"
	ClassTiming           Class = "TIMING"
	ClassPortExtra        Class = "PORT_EXTRA"
	ClassUpstreamArtifact Class = "UPSTREAM_ARTIFACT"
)

// AllClasses lists every valid Class in canonical display order.
var AllClasses = []Class{
	ClassOnPurpose,
	ClassHost,
	ClassListed,
	ClassTiming,
	ClassPortExtra,
	ClassUpstreamArtifact,
}

// ValidClass reports whether c is one of the strict allowlist classes.
func ValidClass(c Class) bool {
	switch c {
	case ClassOnPurpose, ClassHost, ClassListed, ClassTiming, ClassPortExtra, ClassUpstreamArtifact:
		return true
	default:
		return false
	}
}

// ValidChannel reports whether ch is one of the supported allowlist channels.
func ValidChannel(ch string) bool {
	switch ch {
	case "tool", "surface", "tern", "pty", "dropin", "e2e":
		return true
	default:
		return false
	}
}

// Entry represents a single classified allowlist rule with a source citation.
type Entry struct {
	ID       string   `json:"id"`
	Channel  string   `json:"channel"`
	Case     string   `json:"case"`
	Subject  string   `json:"subject"`
	Class    Class    `json:"class"`
	Regex    string   `json:"regex,omitempty"`
	Exact    string   `json:"exact,omitempty"`
	RefFile  string   `json:"refFile"`
	RefTerms []string `json:"refTerms,omitempty"`
	Why      string   `json:"why"`
	Optional bool     `json:"optional,omitempty"`

	compiled *regexp.Regexp
}

// RefViolation describes a broken, missing, unverified, or unsafe citation.
type RefViolation struct {
	EntryID string
	RefFile string
	Reason  string
}

func (v RefViolation) String() string {
	return fmt.Sprintf("%s (%s): %s", v.EntryID, v.RefFile, v.Reason)
}

// Allowlist holds validated entries loaded from disk or constructed in memory.
type Allowlist struct {
	Entries []Entry `json:"entries"`
	Source  string  `json:"-"`
}

// Load parses a JSON allowlist file, validates every entry strictly, and compiles regexes.
// Supports either a top-level JSON array of Entry objects or an object `{"entries": [...]}`.
func Load(path string) (*Allowlist, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read allowlist %s: %w", path, err)
	}
	return Parse(raw, path)
}

// Parse decodes and validates raw JSON allowlist bytes.
func Parse(raw []byte, source string) (*Allowlist, error) {
	trimmed := strings.TrimSpace(string(raw))
	var entries []Entry
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf("parse allowlist %s: %w", source, err)
		}
	} else {
		var wrapper struct {
			Entries []Entry `json:"entries"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return nil, fmt.Errorf("parse allowlist %s: %w", source, err)
		}
		entries = wrapper.Entries
	}

	seenIDs := make(map[string]struct{}, len(entries))
	for i := range entries {
		e := &entries[i]
		e.ID = strings.TrimSpace(e.ID)
		if e.ID == "" {
			e.ID = fmt.Sprintf("entry[%d]", i)
		}
		if _, dup := seenIDs[e.ID]; dup {
			return nil, fmt.Errorf("allowlist %s: duplicate entry id %q", source, e.ID)
		}
		seenIDs[e.ID] = struct{}{}

		e.Channel = strings.TrimSpace(e.Channel)
		if !ValidChannel(e.Channel) {
			return nil, fmt.Errorf("allowlist %s [%s]: invalid channel %q (want tool|surface|tern|pty|dropin|e2e)", source, e.ID, e.Channel)
		}
		e.Class = Class(strings.TrimSpace(string(e.Class)))
		if !ValidClass(e.Class) {
			return nil, fmt.Errorf("allowlist %s [%s]: invalid class %q", source, e.ID, e.Class)
		}
		if strings.TrimSpace(e.Why) == "" {
			return nil, fmt.Errorf("allowlist %s [%s]: why must be non-empty", source, e.ID)
		}
		e.RefFile = strings.TrimSpace(e.RefFile)
		if e.RefFile == "" {
			return nil, fmt.Errorf("allowlist %s [%s]: refFile must be non-empty", source, e.ID)
		}
		if strings.Contains(e.RefFile, ":") && !isWindowsDrivePrefix(e.RefFile) {
			return nil, fmt.Errorf("allowlist %s [%s]: refFile %q must not hardcode line numbers", source, e.ID, e.RefFile)
		}
		for _, term := range e.RefTerms {
			if strings.TrimSpace(term) == "" {
				return nil, fmt.Errorf("allowlist %s [%s]: refTerms contains empty string", source, e.ID)
			}
		}
		if e.Regex != "" {
			re, err := regexp.Compile(e.Regex)
			if err != nil {
				return nil, fmt.Errorf("allowlist %s [%s]: invalid regex %q: %w", source, e.ID, e.Regex, err)
			}
			e.compiled = re
		}
	}

	return &Allowlist{
		Entries: entries,
		Source:  source,
	}, nil
}

func isWindowsDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// VerifyRefs checks every entry's RefFile and RefTerms under repoRoot,
// using $PIG_SRC (or $PIG_CHECKOUT_DIR) when set as an optional hostSrcRoot
// for "PiG <path>" citations.
func (a *Allowlist) VerifyRefs(repoRoot string) []RefViolation {
	hostRoot := strings.TrimSpace(os.Getenv("PIG_SRC"))
	if hostRoot == "" {
		hostRoot = strings.TrimSpace(os.Getenv("PIG_CHECKOUT_DIR"))
	}
	return a.VerifyRefsWithRoots(repoRoot, hostRoot)
}

// VerifyRefsWithRoots checks every entry's RefFile exists strictly within repoRoot
// (or hostSrcRoot for "PiG <rel>" entries) and every RefTerm appears in RefFile.
// Path traversal outside the allowed root is always rejected as a RefViolation.
func (a *Allowlist) VerifyRefsWithRoots(repoRoot, hostSrcRoot string) []RefViolation {
	if a == nil {
		return nil
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return []RefViolation{{EntryID: "*", RefFile: repoRoot, Reason: fmt.Sprintf("resolve repo root: %v", err)}}
	}
	if realRepo, err := filepath.EvalSymlinks(absRepo); err == nil {
		absRepo = realRepo
	}

	var absHost string
	if strings.TrimSpace(hostSrcRoot) != "" {
		if h, err := filepath.Abs(hostSrcRoot); err == nil {
			if realHost, err := filepath.EvalSymlinks(h); err == nil {
				h = realHost
			}
			absHost = h
		}
	}

	fileCache := make(map[string]string)
	var violations []RefViolation

	for _, e := range a.Entries {
		root := absRepo
		rel := e.RefFile
		if strings.HasPrefix(rel, "PiG ") {
			rel = strings.TrimSpace(strings.TrimPrefix(rel, "PiG "))
			if absHost == "" {
				violations = append(violations, RefViolation{
					EntryID: e.ID,
					RefFile: e.RefFile,
					Reason:  "external PiG ref requires PIG_SRC / hostSrcRoot",
				})
				continue
			}
			root = absHost
		}

		resolved, vErr := safeResolveUnderRoot(root, rel)
		if vErr != nil {
			violations = append(violations, RefViolation{
				EntryID: e.ID,
				RefFile: e.RefFile,
				Reason:  vErr.Error(),
			})
			continue
		}

		content, ok := fileCache[resolved]
		if !ok {
			info, statErr := os.Stat(resolved)
			if statErr != nil {
				violations = append(violations, RefViolation{
					EntryID: e.ID,
					RefFile: e.RefFile,
					Reason:  fmt.Sprintf("ref file not found: %v", statErr),
				})
				continue
			}
			if info.IsDir() {
				violations = append(violations, RefViolation{
					EntryID: e.ID,
					RefFile: e.RefFile,
					Reason:  "ref file points to a directory",
				})
				continue
			}
			// Re-verify after resolving symlinks on the target file itself.
			if realTarget, err := filepath.EvalSymlinks(resolved); err == nil {
				if !isWithinRoot(root, realTarget) {
					violations = append(violations, RefViolation{
						EntryID: e.ID,
						RefFile: e.RefFile,
						Reason:  fmt.Sprintf("ref file symlink escapes root %s", root),
					})
					continue
				}
			}
			raw, readErr := os.ReadFile(resolved)
			if readErr != nil {
				violations = append(violations, RefViolation{
					EntryID: e.ID,
					RefFile: e.RefFile,
					Reason:  fmt.Sprintf("read ref file: %v", readErr),
				})
				continue
			}
			content = string(raw)
			fileCache[resolved] = content
		}

		lowerContent := strings.ToLower(content)
		for _, term := range e.RefTerms {
			if !strings.Contains(lowerContent, strings.ToLower(term)) {
				violations = append(violations, RefViolation{
					EntryID: e.ID,
					RefFile: e.RefFile,
					Reason:  fmt.Sprintf("dead citation: refTerm %q not found in %s", term, e.RefFile),
				})
			}
		}
	}

	return violations
}

func safeResolveUnderRoot(root, rel string) (string, error) {
	if rel == "" {
		return "", fmt.Errorf("empty ref file path")
	}
	if filepath.IsAbs(rel) || isWindowsDrivePrefix(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
		return "", fmt.Errorf("path traversal rejected: absolute refFile %q is not allowed", rel)
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	joined := filepath.Join(root, cleaned)
	if !isWithinRoot(root, joined) {
		return "", fmt.Errorf("path traversal rejected: %q escapes root", rel)
	}
	return joined, nil
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// Tracker records allowlist matches concurrently, checks for stale rules,
// and formats parity reports.
type Tracker struct {
	mu         sync.Mutex
	allowlist  *Allowlist
	hits       []int
	violations []RefViolation
}

// NewTracker creates a hit tracker bound to an Allowlist.
func NewTracker(a *Allowlist) *Tracker {
	n := 0
	if a != nil {
		n = len(a.Entries)
	}
	return &Tracker{
		allowlist: a,
		hits:      make([]int, n),
	}
}

// SetViolations stores citation violations for inclusion in Report().
func (t *Tracker) SetViolations(v []RefViolation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.violations = append([]RefViolation(nil), v...)
}

// Violations returns a copy of stored citation violations.
func (t *Tracker) Violations() []RefViolation {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]RefViolation(nil), t.violations...)
}

// Match finds the first entry matching (channel, caseName, subject, text),
// increments its hit counter, and returns a copy of the matched entry.
func (t *Tracker) Match(channel, caseName, subject, text string) (*Entry, bool) {
	if t == nil || t.allowlist == nil {
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.allowlist.Entries {
		e := &t.allowlist.Entries[i]
		if !entryMatches(e, channel, caseName, subject, text) {
			continue
		}
		t.hits[i]++
		cp := *e
		return &cp, true
	}
	return nil, false
}

func entryMatches(e *Entry, channel, caseName, subject, text string) bool {
	if e.Channel != channel {
		return false
	}
	if !fieldMatches(e.Case, caseName) {
		return false
	}
	if !fieldMatches(e.Subject, subject) {
		return false
	}
	if e.Exact != "" && text != e.Exact {
		return false
	}
	if e.compiled != nil && !e.compiled.MatchString(text) {
		return false
	}
	return true
}

func fieldMatches(pattern, value string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	return pattern == value
}

// HitCount returns the number of times the entry with id has matched.
func (t *Tracker) HitCount(id string) int {
	if t == nil || t.allowlist == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, e := range t.allowlist.Entries {
		if e.ID == id {
			return t.hits[i]
		}
	}
	return 0
}

// HitsByClass returns total match counts grouped by Class.
func (t *Tracker) HitsByClass() map[Class]int {
	out := make(map[Class]int, len(AllClasses))
	for _, c := range AllClasses {
		out[c] = 0
	}
	if t == nil || t.allowlist == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, e := range t.allowlist.Entries {
		out[e.Class] += t.hits[i]
	}
	return out
}

// StaleEntries returns every non-optional entry that recorded zero hits.
// Non-empty StaleEntries MUST fail CI to enforce monotonic parity convergence.
func (t *Tracker) StaleEntries() []Entry {
	if t == nil || t.allowlist == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var stale []Entry
	for i, e := range t.allowlist.Entries {
		if !e.Optional && t.hits[i] == 0 {
			stale = append(stale, e)
		}
	}
	return stale
}

// Report returns a concise human-readable summary of hits by class,
// stale entries, and citation violations.
func (t *Tracker) Report() string {
	var sb strings.Builder
	byClass := t.HitsByClass()
	totalHits := 0
	for _, c := range AllClasses {
		totalHits += byClass[c]
	}

	entryCount := 0
	if t != nil && t.allowlist != nil {
		entryCount = len(t.allowlist.Entries)
	}
	fmt.Fprintf(&sb, "Allowlist summary: %d entries, %d total hits\n", entryCount, totalHits)
	sb.WriteString("Hits by class:\n")
	for _, c := range AllClasses {
		fmt.Fprintf(&sb, "  %-18s %d\n", c, byClass[c])
	}

	stale := t.StaleEntries()
	sort.Slice(stale, func(i, j int) bool { return stale[i].ID < stale[j].ID })
	fmt.Fprintf(&sb, "Stale entries (%d):\n", len(stale))
	for _, e := range stale {
		fmt.Fprintf(&sb, "  - %s [%s/%s] %s (%s)\n", e.ID, e.Channel, e.Class, e.Subject, e.RefFile)
	}

	violations := t.Violations()
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].EntryID != violations[j].EntryID {
			return violations[i].EntryID < violations[j].EntryID
		}
		return violations[i].Reason < violations[j].Reason
	})
	fmt.Fprintf(&sb, "Citation violations (%d):\n", len(violations))
	for _, v := range violations {
		fmt.Fprintf(&sb, "  - %s\n", v.String())
	}

	return sb.String()
}
