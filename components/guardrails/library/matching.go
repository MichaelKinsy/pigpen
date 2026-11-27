package guardrails

import (
	"regexp"
	"strings"
)

// CompiledPattern is a pattern bound to one matching context.
type CompiledPattern struct {
	Test   func(string) bool
	Source PatternConfig
}

// PatternConfig is one pattern rule: a literal/glob pattern or a regex.
// Description is surfaced to the agent when the pattern triggers; Terminate
// hints that a blocked call should end the turn instead of retrying.
type PatternConfig struct {
	Pattern     string `json:"pattern"`
	Description string `json:"description,omitempty"`
	Regex       bool   `json:"regex,omitempty"`
	Terminate   bool   `json:"terminate,omitempty"`
}

// normalizeFilePath normalizes a path before matching: forward slashes, no
// leading "./" segments, no duplicate slashes.
func normalizeFilePath(input string) string {
	normalized := strings.ReplaceAll(input, `\`, "/")
	for strings.HasPrefix(normalized, "./") {
		normalized = normalized[2:]
	}
	for strings.Contains(normalized, "//") {
		normalized = strings.ReplaceAll(normalized, "//", "/")
	}
	return normalized
}

// compileFilePattern compiles one file-context pattern. Default is glob
// matching: a pattern with "/" matches the whole normalized path, otherwise the
// basename. regex matches case-insensitively against the normalized path.
func compileFilePattern(config PatternConfig) CompiledPattern {
	if config.Regex {
		re, err := regexp.Compile("(?i)" + config.Pattern)
		if err != nil {
			return CompiledPattern{Test: func(string) bool { return false }, Source: config}
		}
		return CompiledPattern{Test: func(input string) bool { return re.MatchString(normalizeFilePath(input)) }, Source: config}
	}

	matchFullPath := strings.Contains(config.Pattern, "/")
	return CompiledPattern{
		Test: func(input string) bool {
			normalized := normalizeFilePath(input)
			candidate := normalized
			if !matchFullPath {
				if i := strings.LastIndexByte(normalized, '/'); i != -1 {
					candidate = normalized[i+1:]
				}
			}
			return matchesGlob(candidate, config.Pattern)
		},
		Source: config,
	}
}

// compileCommandPattern compiles one command-context pattern: substring by
// default, full regex (case-sensitive) with Regex.
func compileCommandPattern(config PatternConfig) CompiledPattern {
	if config.Regex {
		re, err := regexp.Compile(config.Pattern)
		if err != nil {
			return CompiledPattern{Test: func(string) bool { return false }, Source: config}
		}
		return CompiledPattern{Test: func(input string) bool { return re.MatchString(input) }, Source: config}
	}
	return CompiledPattern{Test: func(input string) bool { return strings.Contains(input, config.Pattern) }, Source: config}
}

func compileFilePatterns(configs []PatternConfig) []CompiledPattern {
	out := make([]CompiledPattern, len(configs))
	for i, c := range configs {
		out[i] = compileFilePattern(c)
	}
	return out
}

func compileCommandPatterns(configs []PatternConfig) []CompiledPattern {
	out := make([]CompiledPattern, len(configs))
	for i, c := range configs {
		out[i] = compileCommandPattern(c)
	}
	return out
}
