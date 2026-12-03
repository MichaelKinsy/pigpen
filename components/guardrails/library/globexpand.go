package guardrails

import (
	"os"
	"path"
	"regexp"
	"strings"
)

// ExecFn runs a command (upstream passes pi.exec). Failing to spawn yields a
// nonzero code, mirroring pi's exec contract.
type ExecFn func(command string, args []string, cwd string) (code int, stdout string)

// Glob expansion (src/shared/glob.ts). Upstream shells out to `fd`; the port
// walks the directories itself, so it needs no external tool. The contract is
// the same: the matching file paths, or no matches when anything goes wrong.

const (
	globMaxDepth   = 3
	globMaxResults = 50
)

// expandGlob expands a shell glob against the filesystem, bounded in depth and
// result count. A missing or unreadable directory yields no matches.
func expandGlob(pattern, cwd string, _ ExecFn) []string {
	cleaned := normalizeFilePath(pattern)
	segments := strings.Split(cleaned, "/")

	root := cwd
	if strings.HasPrefix(cleaned, "/") {
		root = "/"
		segments = segments[1:]
	}

	var out []string
	var walk func(dir string, remaining []string, depth int)
	walk = func(dir string, remaining []string, depth int) {
		if len(out) >= globMaxResults || depth > globMaxDepth {
			return
		}
		if len(remaining) == 0 {
			return
		}
		segment := remaining[0]
		last := len(remaining) == 1

		// `**` spans any number of directories.
		if segment == "**" {
			walk(dir, remaining[1:], depth)
			for _, name := range listDir(dir) {
				if strings.HasPrefix(name, ".") {
					continue
				}
				next := joinSlash(dir, name)
				if isDir(next) {
					walk(next, remaining, depth+1)
				}
			}
			return
		}

		if !hasGlobChars(segment) {
			next := joinSlash(dir, segment)
			if last {
				if isFile(next) {
					out = append(out, next)
				}
				return
			}
			if isDir(next) {
				walk(next, remaining[1:], depth+1)
			}
			return
		}

		for _, name := range listDir(dir) {
			if !matchSegment(name, segment) {
				continue
			}
			next := joinSlash(dir, name)
			if last {
				if isFile(next) {
					out = append(out, next)
					if len(out) >= globMaxResults {
						return
					}
				}
				continue
			}
			if isDir(next) {
				walk(next, remaining[1:], depth+1)
			}
		}
	}

	walk(root, segments, 0)
	return out
}

func listDir(dir string) []string {
	entries, err := os.ReadDir(fromSlash(dir))
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func isDir(p string) bool {
	info, err := os.Stat(fromSlash(p))
	return err == nil && info.IsDir()
}

func isFile(p string) bool {
	info, err := os.Stat(fromSlash(p))
	return err == nil && !info.IsDir()
}

// fallbackTokenRegex tokenizes a command string when the AST parse fails.
var fallbackTokenRegex = regexp.MustCompile("\"([^\"]+)\"|'([^']+)'|`([^`]+)`|([^\\s\"'`<>|;&]+)")

func defaultPathExists(p string) bool {
	_, err := os.Stat(fromSlash(p))
	return err == nil
}

// fromSlash converts a POSIX-shaped path to the OS spelling for filesystem
// calls.
func fromSlash(p string) string {
	if os.PathSeparator == '/' {
		return p
	}
	return path.Clean(strings.ReplaceAll(p, "/", string(os.PathSeparator)))
}
