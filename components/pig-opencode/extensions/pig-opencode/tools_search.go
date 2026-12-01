package pigopencode

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	maxGlobResults = 100
	maxGrepMatches = 100
)

func (s *runtimeState) handleGlob(ctx sdk.Context, params map[string]any) (any, error) {
	pattern := strings.TrimSpace(sdk.Param[string](params, "pattern"))
	if pattern == "" {
		return nil, sdk.NewToolError("pattern is required")
	}
	cwd := s.effectiveCwd(ctx)
	searchPath := cwd
	if p := strings.TrimSpace(sdk.Param[string](params, "path")); p != "" {
		searchPath = resolveToolPath(cwd, p)
	}
	includeHidden := paramBool(params, "hidden", false)
	limit := paramInt(params, "limit", maxGlobResults)
	if limit <= 0 {
		limit = maxGlobResults
	}

	if err := s.checkPermission(ctx, "glob", searchPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	type fileMatch struct {
		path  string
		mtime time.Time
	}
	var matches []fileMatch
	cfg := s.getConfig()
	normPattern := filepath.ToSlash(pattern)
	patterns := expandBraces(normPattern)

	_ = filepath.WalkDir(searchPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if path != searchPath {
			rel, relErr := filepath.Rel(searchPath, path)
			relSlash := name
			if relErr == nil {
				relSlash = filepath.ToSlash(rel)
			}
			if cfg != nil && cfg.ShouldIgnorePath(relSlash, name) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if name == ".git" || name == "node_modules" {
					return filepath.SkipDir
				}
				if !includeHidden && strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !includeHidden && strings.HasPrefix(name, ".") {
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(searchPath, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if matchesAnyGlob(patterns, relSlash) || matchesAnyGlob(patterns, name) {
			var mt time.Time
			if info, err := d.Info(); err == nil {
				mt = info.ModTime()
			}
			matches = append(matches, fileMatch{path: path, mtime: mt})
		}
		return nil
	})

	if len(matches) == 0 {
		return sdk.ToolResult{
			Content: "No files found",
			Preview: "0 files",
		}, nil
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].mtime.Equal(matches[j].mtime) {
			return matches[i].path < matches[j].path
		}
		return matches[i].mtime.After(matches[j].mtime)
	})

	truncated := false
	if len(matches) > limit {
		matches = matches[:limit]
		truncated = true
	}

	var b strings.Builder
	for i, m := range matches {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(m.path)
	}
	if truncated {
		b.WriteString("\n\n(Results are truncated. Consider using a more specific path or pattern.)")
	}

	return sdk.ToolResult{
		Content: b.String(),
		Preview: fmt.Sprintf("%d file(s)", len(matches)),
	}, nil
}

func (s *runtimeState) handleGrep(ctx sdk.Context, params map[string]any) (any, error) {
	pattern := sdk.Param[string](params, "pattern")
	if pattern == "" {
		return nil, sdk.NewToolError("pattern is required")
	}
	literal := paramBool(params, "literal", false)
	caseSensitive := paramBool(params, "caseSensitive", true)
	limit := paramInt(params, "limit", maxGrepMatches)
	if limit <= 0 {
		limit = maxGrepMatches
	}

	expr := pattern
	if literal {
		expr = regexp.QuoteMeta(pattern)
	}
	if !caseSensitive {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("invalid regex pattern %q: %v", pattern, err))
	}

	cwd := s.effectiveCwd(ctx)
	searchPath := cwd
	if p := strings.TrimSpace(sdk.Param[string](params, "path")); p != "" {
		searchPath = resolveToolPath(cwd, p)
	}
	include := strings.TrimSpace(sdk.Param[string](params, "include"))
	var includePatterns []string
	if include != "" {
		includePatterns = expandBraces(filepath.ToSlash(include))
	}

	if err := s.checkPermission(ctx, "grep", searchPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	type lineMatch struct {
		path  string
		line  int
		text  string
		mtime time.Time
	}
	var allMatches []lineMatch

	searchFile := func(path string, info fs.FileInfo) error {
		if info == nil || info.Size() > 5*1024*1024 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || isBinaryContent(data) {
			return nil
		}
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		for idx, line := range lines {
			locs := re.FindAllStringIndex(line, -1)
			if len(locs) == 0 {
				continue
			}
			txt := windowGrepLine(line, locs)
			allMatches = append(allMatches, lineMatch{
				path:  path,
				line:  idx + 1,
				text:  txt,
				mtime: info.ModTime(),
			})
			if len(allMatches) >= limit*2 {
				return filepath.SkipAll
			}
		}
		return nil
	}

	cfg := s.getConfig()
	if stat, err := os.Stat(searchPath); err == nil && !stat.IsDir() {
		_ = searchFile(searchPath, stat)
	} else {
		_ = filepath.WalkDir(searchPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			rel, relErr := filepath.Rel(searchPath, path)
			relSlash := name
			if relErr == nil {
				relSlash = filepath.ToSlash(rel)
			}
			if path != searchPath && cfg != nil && cfg.ShouldIgnorePath(relSlash, name) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if name == ".git" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if len(includePatterns) > 0 {
				if !matchesAnyGlob(includePatterns, relSlash) && !matchesAnyGlob(includePatterns, name) {
					return nil
				}
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			return searchFile(path, info)
		})
	}
	if len(allMatches) == 0 {
		return sdk.ToolResult{
			Content: "No files found",
			Preview: "0 matches",
		}, nil
	}

	sort.SliceStable(allMatches, func(i, j int) bool {
		if allMatches[i].path == allMatches[j].path {
			return allMatches[i].line < allMatches[j].line
		}
		if allMatches[i].mtime.Equal(allMatches[j].mtime) {
			return allMatches[i].path < allMatches[j].path
		}
		return allMatches[i].mtime.After(allMatches[j].mtime)
	})

	truncated := false
	if len(allMatches) > limit {
		allMatches = allMatches[:limit]
		truncated = true
	}

	maxBytes := s.maxOutputBytes()
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d matches\n", len(allMatches))
	currentFile := ""
	shown := 0
	for _, m := range allMatches {
		var entry strings.Builder
		if m.path != currentFile {
			if currentFile != "" {
				entry.WriteByte('\n')
			}
			fmt.Fprintf(&entry, "%s:\n", m.path)
		}
		fmt.Fprintf(&entry, "  Line %d: %s\n", m.line, m.text)
		if b.Len()+entry.Len() > maxBytes && shown > 0 {
			truncated = true
			break
		}
		b.WriteString(entry.String())
		currentFile = m.path
		shown++
	}
	if truncated {
		b.WriteString("\n(Results are truncated. Consider using a more specific path or pattern.)")
	}

	return sdk.ToolResult{
		Content: strings.TrimRight(b.String(), "\n"),
		Preview: fmt.Sprintf("%d match(es)", shown),
	}, nil
}

// windowGrepLine centers long lines (> defaultMaxLineChars) around the first match
// and annotates match count when >= 2 matches occur on the same line.
func windowGrepLine(line string, locs [][]int) string {
	if len(line) <= defaultMaxLineChars {
		if len(locs) >= 2 {
			return fmt.Sprintf("%s (%d matches)", line, len(locs))
		}
		return line
	}
	firstStart := locs[0][0]
	firstEnd := locs[0][1]
	center := (firstStart + firstEnd) / 2
	half := defaultMaxLineChars / 2
	start := center - half
	end := center + half
	if start < 0 {
		start = 0
		end = defaultMaxLineChars
	}
	if end > len(line) {
		end = len(line)
		start = end - defaultMaxLineChars
		if start < 0 {
			start = 0
		}
	}
	window := line[start:end]
	if start > 0 {
		window = "..." + window
	}
	if end < len(line) {
		window = window + "..."
	}
	if len(locs) >= 2 {
		window = fmt.Sprintf("%s (%d matches)", window, len(locs))
	}
	return window
}

// expandBraces expands single-level brace expressions such as "*.{ts,tsx}".
func expandBraces(pattern string) []string {
	open := strings.IndexByte(pattern, '{')
	if open < 0 {
		return []string{pattern}
	}
	closeIdx := strings.IndexByte(pattern[open:], '}')
	if closeIdx < 0 {
		return []string{pattern}
	}
	closeIdx += open
	prefix := pattern[:open]
	suffix := pattern[closeIdx+1:]
	parts := strings.Split(pattern[open+1:closeIdx], ",")
	var out []string
	for _, part := range parts {
		for _, sub := range expandBraces(prefix + strings.TrimSpace(part) + suffix) {
			out = append(out, sub)
		}
	}
	return out
}

func matchesAnyGlob(patterns []string, target string) bool {
	for _, p := range patterns {
		if matchGlobPath(p, target) {
			return true
		}
	}
	return false
}

func matchGlobPath(pattern, target string) bool {
	if strings.Contains(pattern, "**") {
		return globMatch(pattern, target)
	}
	if ok, err := filepath.Match(pattern, target); err == nil && ok {
		return true
	}
	return globMatch(pattern, target)
}
