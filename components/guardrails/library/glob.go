package guardrails

import "strings"

// matchesGlob reports whether path matches the shell glob pattern, with the
// semantics of Node's path.matchesGlob (which upstream uses in
// src/shared/matching.ts): `*` and `?` stay inside one path segment, `**`
// spans segments, classes and brace alternation work, and a name that starts
// with "." is matched only by a pattern segment that also starts with ".".
func matchesGlob(path, pattern string) bool {
	if strings.ContainsAny(pattern, "{") {
		for _, alt := range expandBraces(pattern) {
			if matchesGlob(path, alt) {
				return true
			}
		}
		return false
	}
	return matchSegments(splitPath(path), splitPath(pattern))
}

func splitPath(p string) []string {
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	out := parts[:0]
	for _, s := range parts {
		// Consecutive slashes collapse: Node matches "a//b" against "a/b".
		if s == "" && len(out) > 0 && len(parts) > 1 {
			continue
		}
		out = append(out, s)
	}
	return out
}

func matchSegments(path, pattern []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			// `**` spans zero or more segments, but never a dot-segment.
			for skip := 0; skip <= len(path); skip++ {
				if matchSegments(path[skip:], pattern[1:]) {
					return true
				}
				if skip == len(path) || strings.HasPrefix(path[skip], ".") {
					return false
				}
			}
			return false
		}
		if len(path) == 0 || !matchSegment(path[0], pattern[0]) {
			return false
		}
		path, pattern = path[1:], pattern[1:]
	}
	return len(path) == 0
}

func matchSegment(name, pattern string) bool {
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pattern, ".") {
		return false
	}
	return matchRunes([]rune(name), []rune(pattern))
}

func matchRunes(name, pattern []rune) bool {
	for len(pattern) > 0 {
		switch pattern[0] {
		case '*':
			for len(pattern) > 0 && pattern[0] == '*' {
				pattern = pattern[1:]
			}
			if len(pattern) == 0 {
				return true
			}
			for i := 0; i <= len(name); i++ {
				if matchRunes(name[i:], pattern) {
					return true
				}
			}
			return false
		case '?':
			if len(name) == 0 {
				return false
			}
			name, pattern = name[1:], pattern[1:]
		case '[':
			if len(name) == 0 {
				return false
			}
			ok, rest := matchClass(name[0], pattern)
			if !ok {
				return false
			}
			name, pattern = name[1:], rest
		default:
			if len(name) == 0 || name[0] != pattern[0] {
				return false
			}
			name, pattern = name[1:], pattern[1:]
		}
	}
	return len(name) == 0
}

// matchClass matches one rune against a [...] class and returns the pattern
// after the class. A class with no closing "]" matches the literal "[".
func matchClass(c rune, pattern []rune) (bool, []rune) {
	end := -1
	for i := 1; i < len(pattern); i++ {
		if pattern[i] == ']' && i > 1 {
			end = i
			break
		}
	}
	if end == -1 {
		return c == '[', pattern[1:]
	}
	body := pattern[1:end]
	negate := false
	if len(body) > 0 && (body[0] == '!' || body[0] == '^') {
		negate = true
		body = body[1:]
	}
	matched := false
	for i := 0; i < len(body); i++ {
		if i+2 < len(body) && body[i+1] == '-' {
			if c >= body[i] && c <= body[i+2] {
				matched = true
			}
			i += 2
			continue
		}
		if body[i] == c {
			matched = true
		}
	}
	return matched != negate, pattern[end+1:]
}

// expandBraces expands {a,b} alternation into separate patterns.
func expandBraces(pattern string) []string {
	open := strings.IndexByte(pattern, '{')
	if open == -1 {
		return []string{pattern}
	}
	depth, close := 0, -1
	for i := open; i < len(pattern); i++ {
		switch pattern[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				close = i
			}
		}
		if close != -1 {
			break
		}
	}
	if close == -1 {
		return []string{pattern}
	}
	var out []string
	for _, alt := range splitAlternatives(pattern[open+1 : close]) {
		for _, expanded := range expandBraces(pattern[:open] + alt + pattern[close+1:]) {
			out = append(out, expanded)
		}
	}
	return out
}

func splitAlternatives(body string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{':
			depth++
		case '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, body[start:i])
				start = i + 1
			}
		}
	}
	return append(out, body[start:])
}

// hasGlobChars reports whether s contains shell glob characters.
func hasGlobChars(s string) bool {
	return strings.ContainsAny(s, "*?[]")
}
