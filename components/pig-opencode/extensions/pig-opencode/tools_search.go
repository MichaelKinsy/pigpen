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

	if err := s.checkPermission(ctx, "glob", searchPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	type fileMatch struct {
		path  string
		mtime time.Time
	}
	var matches []fileMatch
	normPattern := filepath.ToSlash(pattern)
	patterns := expandBraces(normPattern)

	_ = filepath.WalkDir(searchPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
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
	if len(matches) > maxGlobResults {
		matches = matches[:maxGlobResults]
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
	re, err := regexp.Compile(pattern)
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

	_ = filepath.WalkDir(searchPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if len(includePatterns) > 0 {
			rel, relErr := filepath.Rel(searchPath, path)
			relSlash := name
			if relErr == nil {
				relSlash = filepath.ToSlash(rel)
			}
			if !matchesAnyGlob(includePatterns, relSlash) && !matchesAnyGlob(includePatterns, name) {
				return nil
			}
		}

		info, err := d.Info()
		if err != nil || info.Size() > 5*1024*1024 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || isBinaryContent(data) {
			return nil
		}
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		for idx, line := range lines {
			if re.MatchString(line) {
				txt := line
				if len(txt) > defaultMaxLineChars {
					txt = txt[:defaultMaxLineChars] + "..."
				}
				allMatches = append(allMatches, lineMatch{
					path:  path,
					line:  idx + 1,
					text:  txt,
					mtime: info.ModTime(),
				})
				if len(allMatches) >= maxGrepMatches*2 {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})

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
	if len(allMatches) > maxGrepMatches {
		allMatches = allMatches[:maxGrepMatches]
		truncated = true
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Found %d matches\n", len(allMatches))
	currentFile := ""
	for _, m := range allMatches {
		if m.path != currentFile {
			if currentFile != "" {
				b.WriteByte('\n')
			}
			currentFile = m.path
			fmt.Fprintf(&b, "%s:\n", m.path)
		}
		fmt.Fprintf(&b, "  Line %d: %s\n", m.line, m.text)
	}
	if truncated {
		b.WriteString("\n(Results are truncated. Consider using a more specific path or pattern.)")
	}

	return sdk.ToolResult{
		Content: strings.TrimRight(b.String(), "\n"),
		Preview: fmt.Sprintf("%d match(es)", len(allMatches)),
	}, nil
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
