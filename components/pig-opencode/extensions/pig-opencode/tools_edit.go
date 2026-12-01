package pigopencode

import (
	"context"
	"fmt"
	"github.com/MichaelKinsy/PiG/extensions/sdk"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (s *runtimeState) handleEdit(ctx sdk.Context, params map[string]any) (any, error) {
	rawPath := sdk.Param[string](params, "path")
	if strings.TrimSpace(rawPath) == "" {
		rawPath = sdk.Param[string](params, "filePath")
	}
	oldStr := sdk.Param[string](params, "oldString")
	newStr := sdk.Param[string](params, "newString")
	replaceAll := paramBool(params, "replaceAll", false)

	if strings.TrimSpace(rawPath) == "" {
		return nil, sdk.NewToolError("path is required")
	}
	if oldStr == newStr {
		return nil, sdk.NewToolError("oldString and newString must be different")
	}

	cwd := s.effectiveCwd(ctx)
	absPath := resolveToolPath(cwd, rawPath)
	relPath := absPath
	if r, err := filepath.Rel(cwd, absPath); err == nil && !strings.HasPrefix(r, "..") {
		relPath = r
	}

	if err := s.checkPermission(ctx, "edit", relPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	rawBytes, err := os.ReadFile(absPath)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to read %s: %v", absPath, err))
	}

	// Preserve UTF-8 BOM and CRLF line endings.
	hasBOM := len(rawBytes) >= 3 && rawBytes[0] == 0xEF && rawBytes[1] == 0xBB && rawBytes[2] == 0xBF
	rawText := string(rawBytes)
	if hasBOM {
		rawText = rawText[3:]
	}

	// If oldString and newString differ only in \r, apply to exact bytes.
	if strings.ReplaceAll(oldStr, "\r", "") == strings.ReplaceAll(newStr, "\r", "") && oldStr != newStr {
		updated, err := applyExactSinglePass(rawText, oldStr, newStr, replaceAll)
		if err != nil {
			return nil, sdk.NewToolError(err.Error())
		}
		s.snapshotBeforeEdit(absPath)
		var outBytes []byte
		if hasBOM {
			outBytes = append([]byte{0xEF, 0xBB, 0xBF}, []byte(updated)...)
		} else {
			outBytes = []byte(updated)
		}
		if err := atomicWriteFile(absPath, outBytes, 0o644); err != nil {
			return nil, sdk.NewToolError(fmt.Sprintf("failed to write %s: %v", absPath, err))
		}
		s.recordModifiedFile(ctx, absPath)
		s.runFormattersForFile(absPath)
		return sdk.ToolResult{
			Content: "Edit applied successfully.",
			Preview: fmt.Sprintf("edited %s", filepath.Base(absPath)),
			Details: map[string]any{"path": absPath, "filePath": absPath},
		}, nil
	}

	useCRLF := strings.Contains(rawText, "\r\n")
	normContent := strings.ReplaceAll(rawText, "\r\n", "\n")
	normOld := strings.ReplaceAll(oldStr, "\r\n", "\n")
	normNew := strings.ReplaceAll(newStr, "\r\n", "\n")

	updated, err := applyEditReplace(normContent, normOld, normNew, replaceAll)
	if err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	s.snapshotBeforeEdit(absPath)

	outText := updated
	if useCRLF {
		outText = strings.ReplaceAll(outText, "\n", "\r\n")
	}
	var outBytes []byte
	if hasBOM {
		outBytes = append([]byte{0xEF, 0xBB, 0xBF}, []byte(outText)...)
	} else {
		outBytes = []byte(outText)
	}

	if err := atomicWriteFile(absPath, outBytes, 0o644); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to write %s: %v", absPath, err))
	}

	s.recordModifiedFile(ctx, absPath)
	s.runFormattersForFile(absPath)
	patch := buildUnifiedDiff(absPath, normContent, updated)

	return sdk.ToolResult{
		Content: "Edit applied successfully.",
		Preview: fmt.Sprintf("edited %s", filepath.Base(absPath)),
		Details: map[string]any{
			"path":     absPath,
			"filePath": absPath,
			"patch":    patch,
		},
	}, nil
}

type matchInterval struct {
	start int
	end   int
}

func applyExactSinglePass(content, oldStr, newStr string, replaceAll bool) (string, error) {
	intervals := findAllIntervals(content, oldStr)
	if len(intervals) == 0 {
		return "", fmt.Errorf("oldString not found in content")
	}
	if !replaceAll && len(intervals) > 1 {
		return "", fmt.Errorf("found %d matches for oldString; provide more surrounding context or set replaceAll=true", len(intervals))
	}
	return spliceIntervals(content, intervals, newStr), nil
}

func findAllIntervals(content, needle string) []matchInterval {
	if needle == "" {
		return nil
	}
	var out []matchInterval
	pos := 0
	for pos <= len(content)-len(needle) {
		idx := strings.Index(content[pos:], needle)
		if idx < 0 {
			break
		}
		start := pos + idx
		end := start + len(needle)
		out = append(out, matchInterval{start: start, end: end})
		pos = end
	}
	return out
}

func spliceIntervals(content string, intervals []matchInterval, replacement string) string {
	if len(intervals) == 0 {
		return content
	}
	var b strings.Builder
	last := 0
	for _, iv := range intervals {
		if iv.start < last {
			continue
		}
		b.WriteString(content[last:iv.start])
		b.WriteString(replacement)
		last = iv.end
	}
	b.WriteString(content[last:])
	return b.String()
}

// normalizeTypographic normalizes typographic quotes, dashes, and non-breaking spaces.
func normalizeTypographic(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\u2018', '\u2019', '\u201A', '\u201B':
			b.WriteByte('\'')
		case '\u201C', '\u201D', '\u201E', '\u201F':
			b.WriteByte('"')
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
			b.WriteByte('-')
		case '\u00A0', '\u2002', '\u2003', '\u2004', '\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A', '\u202F', '\u205F', '\u3000':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func unicodeNormalizedReplacer(content, find string) []string {
	normFind := normalizeTypographic(find)
	if normFind == "" {
		return nil
	}
	// Build rune-to-byte offset map for content so we can extract exact original substrings.
	var normRunes []rune
	var byteStarts []int
	for i, r := range content {
		byteStarts = append(byteStarts, i)
		switch r {
		case '\u2018', '\u2019', '\u201A', '\u201B':
			normRunes = append(normRunes, '\'')
		case '\u201C', '\u201D', '\u201E', '\u201F':
			normRunes = append(normRunes, '"')
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
			normRunes = append(normRunes, '-')
		case '\u00A0', '\u2002', '\u2003', '\u2004', '\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A', '\u202F', '\u205F', '\u3000':
			normRunes = append(normRunes, ' ')
		default:
			normRunes = append(normRunes, r)
		}
	}
	byteStarts = append(byteStarts, len(content))
	findRunes := []rune(normFind)
	if len(findRunes) == 0 || len(findRunes) > len(normRunes) {
		return nil
	}
	var results []string
	seen := make(map[string]bool)
	for i := 0; i <= len(normRunes)-len(findRunes); i++ {
		match := true
		for j := 0; j < len(findRunes); j++ {
			if normRunes[i+j] != findRunes[j] {
				match = false
				break
			}
		}
		if match {
			orig := content[byteStarts[i]:byteStarts[i+len(findRunes)]]
			if !seen[orig] {
				seen[orig] = true
				results = append(results, orig)
			}
			i += len(findRunes) - 1
		}
	}
	return results
}

func trailingWhitespaceReplacer(content, find string) []string {
	origLines := strings.Split(content, "\n")
	searchLines := strings.Split(find, "\n")
	if len(searchLines) > 0 && searchLines[len(searchLines)-1] == "" {
		searchLines = searchLines[:len(searchLines)-1]
	}
	if len(searchLines) == 0 || len(searchLines) > len(origLines) {
		return nil
	}
	var results []string
	seen := make(map[string]bool)
	for i := 0; i <= len(origLines)-len(searchLines); i++ {
		matched := true
		for j := 0; j < len(searchLines); j++ {
			if strings.TrimRight(origLines[i+j], " \t") != strings.TrimRight(searchLines[j], " \t") {
				matched = false
				break
			}
		}
		if matched {
			orig := strings.Join(origLines[i:i+len(searchLines)], "\n")
			if !seen[orig] {
				seen[orig] = true
				results = append(results, orig)
			}
		}
	}
	return results
}

type replacerFunc func(content, find string) []string

// applyEditReplace runs OpenCode v2.4.3's 3-tier matching + ordered fallback replacers
// with single-pass non-overlapping replaceAll splicing.
func applyEditReplace(content, oldStr, newStr string, replaceAll bool) (string, error) {
	if oldStr == "" {
		return "", fmt.Errorf("oldString cannot be empty")
	}

	replacers := []replacerFunc{
		simpleReplacer,
		unicodeNormalizedReplacer,
		trailingWhitespaceReplacer,
		lineTrimmedReplacer,
		blockAnchorReplacer,
		whitespaceNormalizedReplacer,
		indentationFlexibleReplacer,
		trimmedBoundaryReplacer,
	}

	foundAny := false
	for _, replacer := range replacers {
		candidates := replacer(content, oldStr)
		if len(candidates) == 0 {
			continue
		}
		// Collect all non-overlapping match intervals across candidates for this tier.
		var intervals []matchInterval
		for _, search := range candidates {
			intervals = append(intervals, findAllIntervals(content, search)...)
		}
		if len(intervals) == 0 {
			continue
		}
		sort.Slice(intervals, func(i, j int) bool {
			if intervals[i].start == intervals[j].start {
				return intervals[i].end > intervals[j].end
			}
			return intervals[i].start < intervals[j].start
		})
		foundAny = true
		if replaceAll {
			return spliceIntervals(content, intervals, newStr), nil
		}
		if len(intervals) > 1 {
			continue
		}
		return spliceIntervals(content, intervals, newStr), nil
	}

	if foundAny {
		return "", fmt.Errorf("found multiple matches for oldString; provide more surrounding context or set replaceAll=true")
	}
	return "", fmt.Errorf("%s", buildEditMissHint(content, oldStr, newStr))
}

func buildEditMissHint(content, oldStr, newStr string) string {
	if newStr != "" && strings.Contains(content, newStr) {
		return "oldString not found in content (note: newString is already present in the file)"
	}
	firstLine := strings.TrimSpace(strings.Split(oldStr, "\n")[0])
	if firstLine == "" {
		return "oldString not found in content"
	}
	lines := strings.Split(content, "\n")
	bestLine := -1
	bestDist := len(firstLine) + 1
	for i, l := range lines {
		tl := strings.TrimSpace(l)
		if tl == "" {
			continue
		}
		if strings.Contains(tl, firstLine) || strings.Contains(firstLine, tl) {
			bestLine = i + 1
			bestDist = 0
			break
		}
		d := levenshtein(tl, firstLine)
		if d < bestDist {
			bestDist = d
			bestLine = i + 1
		}
	}
	if bestLine > 0 && bestDist <= len(firstLine)/2+4 {
		return fmt.Sprintf("oldString not found in content (closest line is line %d: %q)", bestLine, strings.TrimSpace(lines[bestLine-1]))
	}
	return "oldString not found in content"
}

func simpleReplacer(_, find string) []string {
	return []string{find}
}

func lineTrimmedReplacer(content, find string) []string {
	origLines := strings.Split(content, "\n")
	searchLines := strings.Split(find, "\n")
	if len(searchLines) > 0 && searchLines[len(searchLines)-1] == "" {
		searchLines = searchLines[:len(searchLines)-1]
	}
	if len(searchLines) == 0 || len(searchLines) > len(origLines) {
		return nil
	}

	var results []string
	for i := 0; i <= len(origLines)-len(searchLines); i++ {
		match := true
		for j := range searchLines {
			if strings.TrimSpace(origLines[i+j]) != strings.TrimSpace(searchLines[j]) {
				match = false
				break
			}
		}
		if match {
			results = append(results, strings.Join(origLines[i:i+len(searchLines)], "\n"))
		}
	}
	return results
}

func blockAnchorReplacer(content, find string) []string {
	origLines := strings.Split(content, "\n")
	searchLines := strings.Split(find, "\n")
	if len(searchLines) < 3 {
		return nil
	}
	if searchLines[len(searchLines)-1] == "" {
		searchLines = searchLines[:len(searchLines)-1]
	}
	if len(searchLines) < 3 {
		return nil
	}

	firstAnchor := strings.TrimSpace(searchLines[0])
	lastAnchor := strings.TrimSpace(searchLines[len(searchLines)-1])

	type candidate struct {
		start, end int
		similarity float64
	}
	var cands []candidate

	for i := range origLines {
		if strings.TrimSpace(origLines[i]) != firstAnchor {
			continue
		}
		for j := i + 2; j < len(origLines); j++ {
			if strings.TrimSpace(origLines[j]) == lastAnchor {
				sim := blockSimilarity(origLines[i:j+1], searchLines)
				cands = append(cands, candidate{start: i, end: j, similarity: sim})
				break
			}
		}
	}

	if len(cands) == 0 {
		return nil
	}
	if len(cands) == 1 {
		if cands[0].similarity >= 0.0 {
			return []string{strings.Join(origLines[cands[0].start:cands[0].end+1], "\n")}
		}
		return nil
	}

	best := cands[0]
	for _, c := range cands[1:] {
		if c.similarity > best.similarity {
			best = c
		}
	}
	if best.similarity >= 0.3 {
		return []string{strings.Join(origLines[best.start:best.end+1], "\n")}
	}
	return nil
}

func blockSimilarity(origBlock, searchLines []string) float64 {
	linesToCheck := min(len(origBlock)-2, len(searchLines)-2)
	if linesToCheck <= 0 {
		return 1.0
	}
	var total float64
	for k := 1; k <= linesToCheck; k++ {
		a := strings.TrimSpace(origBlock[k])
		b := strings.TrimSpace(searchLines[k])
		maxLen := max(len(a), len(b))
		if maxLen == 0 {
			total += 1.0
			continue
		}
		dist := levenshtein(a, b)
		total += 1.0 - float64(dist)/float64(maxLen)
	}
	return total / float64(linesToCheck)
}

func levenshtein(a, b string) int {
	if a == "" {
		return len(b)
	}
	if b == "" {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

func whitespaceNormalizedReplacer(content, find string) []string {
	normFind := normalizeWhitespace(find)
	if normFind == "" {
		return nil
	}
	origLines := strings.Split(content, "\n")
	findLines := strings.Split(find, "\n")
	var results []string

	if len(findLines) == 1 {
		for _, line := range origLines {
			if normalizeWhitespace(line) == normFind {
				results = append(results, line)
			}
		}
		return results
	}

	for i := 0; i <= len(origLines)-len(findLines); i++ {
		block := strings.Join(origLines[i:i+len(findLines)], "\n")
		if normalizeWhitespace(block) == normFind {
			results = append(results, block)
		}
	}
	return results
}

func normalizeWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func indentationFlexibleReplacer(content, find string) []string {
	dedentedFind := removeCommonIndent(find)
	origLines := strings.Split(content, "\n")
	findLines := strings.Split(find, "\n")
	if len(findLines) > len(origLines) {
		return nil
	}
	var results []string
	for i := 0; i <= len(origLines)-len(findLines); i++ {
		block := strings.Join(origLines[i:i+len(findLines)], "\n")
		if removeCommonIndent(block) == dedentedFind {
			results = append(results, block)
		}
	}
	return results
}

func removeCommonIndent(s string) string {
	lines := strings.Split(s, "\n")
	minIndent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " \t"))
		if minIndent < 0 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent <= 0 {
		return s
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) >= minIndent {
			out[i] = l[minIndent:]
		} else {
			out[i] = l
		}
	}
	return strings.Join(out, "\n")
}

func trimmedBoundaryReplacer(_, find string) []string {
	trimmed := strings.TrimSpace(find)
	if trimmed == "" || trimmed == find {
		return nil
	}
	return []string{trimmed}
}

// buildUnifiedDiff constructs a compact unified diff between oldText and newText.
func buildUnifiedDiff(filePath, oldText, newText string) string {
	oldLines := strings.Split(oldText, "\n")
	newLines := strings.Split(newText, "\n")

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", filepath.Base(filePath), filepath.Base(filePath))

	// Find first and last differing line indices.
	start := 0
	for start < len(oldLines) && start < len(newLines) && oldLines[start] == newLines[start] {
		start++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > start && newEnd > start && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	ctxStart := max(0, start-3)
	oldCtxEnd := min(len(oldLines), oldEnd+3)
	newCtxEnd := min(len(newLines), newEnd+3)

	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", ctxStart+1, oldCtxEnd-ctxStart, ctxStart+1, newCtxEnd-ctxStart)
	for i := ctxStart; i < start; i++ {
		fmt.Fprintf(&b, " %s\n", oldLines[i])
	}
	for i := start; i < oldEnd; i++ {
		fmt.Fprintf(&b, "-%s\n", oldLines[i])
	}
	for i := start; i < newEnd; i++ {
		fmt.Fprintf(&b, "+%s\n", newLines[i])
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		fmt.Fprintf(&b, " %s\n", oldLines[i])
	}
	return b.String()
}

// runFormattersForFile runs any configured, enabled post-edit auto-formatter
// whose extension list matches absPath. Failures are best-effort and non-fatal.
func (s *runtimeState) runFormattersForFile(absPath string) {
	cfg := s.getConfig()
	if cfg == nil || len(cfg.Formatter) == 0 || absPath == "" {
		return
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	names := make([]string, 0, len(cfg.Formatter))
	for k := range cfg.Formatter {
		names = append(names, k)
	}
	sort.Strings(names)

	for _, name := range names {
		fc := cfg.Formatter[name]
		if fc.Disabled || len(fc.Command) == 0 {
			continue
		}
		if len(fc.Extensions) > 0 {
			matched := false
			for _, allowed := range fc.Extensions {
				norm := strings.ToLower(strings.TrimSpace(allowed))
				if norm != "" && !strings.HasPrefix(norm, ".") {
					norm = "." + norm
				}
				if norm == ext {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		args := make([]string, 0, len(fc.Command))
		hasPlaceholder := false
		for _, tok := range fc.Command {
			if strings.Contains(tok, "$FILE") {
				hasPlaceholder = true
				tok = strings.ReplaceAll(tok, "$FILE", absPath)
			}
			args = append(args, tok)
		}
		if !hasPlaceholder {
			args = append(args, absPath)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = filepath.Dir(absPath)
		if len(fc.Environment) > 0 {
			env := os.Environ()
			for k, v := range fc.Environment {
				env = append(env, fmt.Sprintf("%s=%s", k, expandEnvTokens(v)))
			}
			cmd.Env = env
		}
		_ = cmd.Run()
		cancel()
	}
}
