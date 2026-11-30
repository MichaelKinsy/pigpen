package pigopencode

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

func (s *runtimeState) handleEdit(ctx sdk.Context, params map[string]any) (any, error) {
	rawPath := sdk.Param[string](params, "filePath")
	oldStr := sdk.Param[string](params, "oldString")
	newStr := sdk.Param[string](params, "newString")
	replaceAll := paramBool(params, "replaceAll", false)

	if strings.TrimSpace(rawPath) == "" {
		return nil, sdk.NewToolError("filePath is required")
	}
	if oldStr == newStr {
		return nil, sdk.NewToolError("oldString and newString must be different")
	}

	cwd := s.effectiveCwd(ctx)
	absPath := resolveToolPath(cwd, rawPath)

	if err := s.checkPermission(ctx, "edit", absPath); err != nil {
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
	useCRLF := strings.Contains(rawText, "\r\n")
	normContent := strings.ReplaceAll(rawText, "\r\n", "\n")
	normOld := strings.ReplaceAll(oldStr, "\r\n", "\n")
	normNew := strings.ReplaceAll(newStr, "\r\n", "\n")

	updated, err := applyEditReplace(normContent, normOld, normNew, replaceAll)
	if err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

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
	patch := buildUnifiedDiff(absPath, normContent, updated)

	return sdk.ToolResult{
		Content: "Edit applied successfully.",
		Preview: fmt.Sprintf("edited %s", filepath.Base(absPath)),
		Details: map[string]any{
			"filePath": absPath,
			"patch":    patch,
		},
	}, nil
}

type replacerFunc func(content, find string) []string

// applyEditReplace runs OpenCode's ordered fallback replacers.
func applyEditReplace(content, oldStr, newStr string, replaceAll bool) (string, error) {
	if oldStr == "" {
		return "", fmt.Errorf("oldString cannot be empty")
	}

	replacers := []replacerFunc{
		simpleReplacer,
		lineTrimmedReplacer,
		blockAnchorReplacer,
		whitespaceNormalizedReplacer,
		indentationFlexibleReplacer,
		trimmedBoundaryReplacer,
	}

	foundAny := false
	for _, replacer := range replacers {
		candidates := replacer(content, oldStr)
		for _, search := range candidates {
			idx := strings.Index(content, search)
			if idx < 0 {
				continue
			}
			foundAny = true
			if replaceAll {
				return strings.ReplaceAll(content, search, newStr), nil
			}
			lastIdx := strings.LastIndex(content, search)
			if idx != lastIdx {
				continue
			}
			return content[:idx] + newStr + content[idx+len(search):], nil
		}
	}

	if foundAny {
		return "", fmt.Errorf("found multiple matches for oldString; provide more surrounding context or set replaceAll=true")
	}
	return "", fmt.Errorf("oldString not found in content")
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
