package guardrails

import (
	"os"
	"strings"
)

// The paths this port reasons about come from bash commands and policy
// patterns, so they are POSIX-shaped on every OS: "/" separators and a leading
// "/" meaning absolute. That is also what Node's path module does for the
// upstream tests (path.resolve(cwd, "/etc/hosts") == "/etc/hosts"), and it
// keeps one behaviour on Windows, macOS and Linux. Converting to OS paths is
// only needed when touching the real filesystem, which the callers do.
// ponytail: no Windows drive-letter resolution; add when a caller needs to stat
// a "C:/..." grant instead of only comparing it.

// AllowedPath is a path grant with an explicit kind. A file grant matches the
// exact path only; a directory grant matches the directory and any descendant.
// It replaces upstream's trailing-slash convention (src/core/paths/path.ts).
type AllowedPath struct {
	Kind string `json:"kind"` // "file" or "directory"
	Path string `json:"path"`
}

const (
	KindFile      = "file"
	KindDirectory = "directory"
)

// expandHomePath expands a leading tilde to the user's home directory and
// leaves every other path unchanged.
func expandHomePath(input string) string {
	if input == "~" {
		return homeDir()
	}
	if strings.HasPrefix(input, "~/") || strings.HasPrefix(input, `~\`) {
		return joinSlash(homeDir(), input[2:])
	}
	return input
}

func resolveFromCwd(input, cwd string) string {
	expanded := expandHomePath(input)
	if isAbsSlash(expanded) {
		return cleanSlash(expanded)
	}
	return cleanSlash(joinSlash(cwd, expanded))
}

// isAbsSlash reports whether p is absolute in the POSIX sense or as a Windows
// drive path ("C:/"), which is how a home directory is spelled on Windows.
func isAbsSlash(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && isDriveLetter(p[0]) && p[1] == ':' && p[2] == '/'
}

// isWithinBoundary reports whether target equals root or is a descendant of it.
// Lexical only: symlinks are not resolved (upstream limitation, kept).
func isWithinBoundary(target, root string) bool {
	rel := relSlash(root, target)
	return rel == "" || (rel != ".." && !strings.HasPrefix(rel, "../"))
}

// normalizeForDisplay renders a path relative to cwd when inside it, as ~/...
// under home, and absolute otherwise.
func normalizeForDisplay(absPath, cwd string) string {
	if rel := relSlash(cwd, absPath); rel == "" || (rel != ".." && !strings.HasPrefix(rel, "../")) {
		if rel == "" {
			return "."
		}
		return rel
	}
	if home := homeDir(); absPath == home || strings.HasPrefix(absPath, home+"/") || strings.HasPrefix(absPath, home+`\`) {
		return "~" + absPath[len(home):]
	}
	return absPath
}

// toStorageGrant converts an absolute path to its persisted form: ~/ for home
// paths, forward slashes, no trailing slash; the kind is explicit.
func toStorageGrant(absPath string, isDirectory bool) AllowedPath {
	kind := KindFile
	if isDirectory {
		kind = KindDirectory
	}
	return AllowedPath{Kind: kind, Path: toStoragePath(absPath)}
}

func toStoragePath(absPath string) string {
	stored := absPath
	if home := homeDir(); absPath == home || strings.HasPrefix(absPath, home+"/") || strings.HasPrefix(absPath, home+`\`) {
		stored = "~" + absPath[len(home):]
	}
	stored = strings.ReplaceAll(stored, `\`, "/")
	return strings.TrimRight(stored, "/")
}

// maybePathLike is a heuristic: does this token look like a filesystem path?
// Structural signals only (/ \ drive letter ~ ./ ../); false positives are safe.
func maybePathLike(token string) bool {
	if token == "" {
		return false
	}
	if strings.ContainsAny(token, `/\`) {
		return true
	}
	if len(token) >= 3 && isDriveLetter(token[0]) && token[1] == ':' && (token[2] == '\\' || token[2] == '/') {
		return true
	}
	return len(token) >= 2 && (token[0] == '~' || token[0] == '.') && (token[1] == '/' || token[1] == '\\')
}

func isDriveLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// userHomeDir is os.UserHomeDir behind a variable, so a twin can pin $HOME
// without depending on the OS spelling of a home directory.
var userHomeDir = os.UserHomeDir

func homeDir() string {
	if home, err := userHomeDir(); err == nil {
		return strings.ReplaceAll(home, `\`, "/")
	}
	return strings.ReplaceAll(os.Getenv("HOME"), `\`, "/")
}

// joinSlash joins POSIX-style path elements and cleans the result.
func joinSlash(elem ...string) string {
	var kept []string
	for _, e := range elem {
		if e != "" {
			kept = append(kept, e)
		}
	}
	return cleanSlash(strings.Join(kept, "/"))
}

// cleanSlash resolves "." and ".." in a POSIX path without touching the disk.
func cleanSlash(p string) string {
	absolute := strings.HasPrefix(p, "/")
	prefix := ""
	if !absolute && len(p) >= 3 && isDriveLetter(p[0]) && p[1] == ':' && p[2] == '/' {
		absolute, prefix = true, p[:2]
		p = p[2:]
	}
	var stack []string
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "", ".":
		case "..":
			if n := len(stack); n > 0 && stack[n-1] != ".." {
				stack = stack[:n-1]
			} else if !absolute {
				stack = append(stack, "..")
			}
		default:
			stack = append(stack, part)
		}
	}
	joined := strings.Join(stack, "/")
	if absolute {
		return prefix + "/" + joined
	}
	if joined == "" {
		return "."
	}
	return joined
}

// relSlash returns target relative to root, "" when they are the same path.
func relSlash(root, target string) string {
	rootParts := splitSlash(cleanSlash(root))
	targetParts := splitSlash(cleanSlash(target))
	i := 0
	for i < len(rootParts) && i < len(targetParts) && rootParts[i] == targetParts[i] {
		i++
	}
	out := make([]string, 0, len(rootParts)-i+len(targetParts)-i)
	for range rootParts[i:] {
		out = append(out, "..")
	}
	out = append(out, targetParts[i:]...)
	return strings.Join(out, "/")
}

func splitSlash(p string) []string {
	if p == "" || p == "." || p == "/" {
		return nil
	}
	return strings.Split(strings.Trim(p, "/"), "/")
}
