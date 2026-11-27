package guardrails

// Path access decisions (src/core/paths/access.ts).

// PathDecision is the verdict for one path: allow, deny with a reason, or ask
// the user (the caller owns the dialog).
type PathDecision struct {
	Kind         string // "allow", "deny" or "ask"
	Reason       string
	AbsolutePath string
	DisplayPath  string
}

// PathAccessState is the input to checkPathAccess. AllowedPaths are already
// resolved to absolute paths.
type PathAccessState struct {
	Cwd          string
	Mode         string // "allow", "ask" or "block"
	AllowedPaths []AllowedPath
	HasUI        bool
}

// processDevicePaths are character devices a bash command legitimately touches;
// they are never a prompt target.
var processDevicePaths = map[string]bool{
	"/dev/stdin": true, "/dev/stdout": true, "/dev/stderr": true,
	"/dev/tty": true, "/dev/fd/0": true, "/dev/fd/1": true, "/dev/fd/2": true,
}

func isProcessDevicePath(absPath string) bool {
	return processDevicePaths[absPath]
}

// isPathAllowed reports whether the allowed list covers absPath: a directory
// grant matches itself and any descendant, a file grant only the exact path.
func isPathAllowed(absPath string, allowedPaths []AllowedPath) bool {
	for _, entry := range allowedPaths {
		if entry.Kind == KindDirectory {
			if isWithinBoundary(absPath, entry.Path) {
				return true
			}
		} else if absPath == entry.Path {
			return true
		}
	}
	return false
}

// checkPathAccess decides one path against the session state.
func checkPathAccess(absolutePath, displayPath string, state PathAccessState) PathDecision {
	if state.Mode == "allow" {
		return PathDecision{Kind: "allow"}
	}
	if isWithinBoundary(absolutePath, state.Cwd) {
		return PathDecision{Kind: "allow"}
	}
	if isPathAllowed(absolutePath, state.AllowedPaths) {
		return PathDecision{Kind: "allow"}
	}
	if state.Mode == "block" {
		return PathDecision{
			Kind:   "deny",
			Reason: "Access to " + displayPath + " is blocked (outside working directory).",
		}
	}
	if !state.HasUI {
		return PathDecision{
			Kind:   "deny",
			Reason: "Access to " + displayPath + " is blocked (outside working directory, no UI to confirm).",
		}
	}
	return PathDecision{Kind: "ask", AbsolutePath: absolutePath, DisplayPath: displayPath}
}
