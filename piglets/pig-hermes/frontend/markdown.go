package frontend

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// renderMarkdownLines renders Markdown source into word-wrapped, ANSI-styled
// terminal lines fitting within contentWidth cells:
//   - Fenced code blocks (```lang ... ```) with top/bottom dim rules & code tint
//   - ATX headings (# / ## / ###) styled in theme primary/accent bold
//   - Blockquotes (> ...) with left vertical bar in theme border/muted
//   - Horizontal rules (--- / ***)
//   - Unordered (- / * / +) and ordered (1. ) list items with hanging indent
//   - Inline formatting: `code`, **bold**, *italic*, [label](url)
//   - Word-wrapping at whitespace boundaries (with hard-break fallback for
//     overlong tokens) so prose is never clipped at terminal width.
func renderMarkdownLines(src string, contentWidth int, p palette) []string {
	if contentWidth < 12 {
		contentWidth = 12
	}
	trimmed := strings.TrimRight(src, "\n")
	if trimmed == "" {
		return nil
	}
	rawLines := strings.Split(trimmed, "\n")
	out := make([]string, 0, len(rawLines))

	inFence := false
	fenceLang := ""
	codeBorderW := contentWidth
	if codeBorderW > 80 {
		codeBorderW = 80
	}

	for _, raw := range rawLines {
		trimmedLine := strings.TrimSpace(raw)

		// Toggle fenced code block.
		if strings.HasPrefix(trimmedLine, "```") {
			if !inFence {
				inFence = true
				fenceLang = strings.TrimSpace(strings.TrimPrefix(trimmedLine, "```"))
				label := " code "
				if fenceLang != "" {
					label = " " + fenceLang + " "
				}
				codeBg := bgSeq(p.codeBg)
				headerLeft := codeBg + fgSeq(p.border) + "╭─" + fgSeq(p.label) + "\x1b[1m" + label + "\x1b[22m" + fgSeq(p.border)
				rem := codeBorderW - visibleWidth("╭─"+label) - 1
				if rem < 0 {
					rem = 0
				}
				out = append(out, headerLeft+strings.Repeat("─", rem)+"╮"+resetAll)
			} else {
				inFence = false
				fenceLang = ""
				codeBg := bgSeq(p.codeBg)
				rem := codeBorderW - 2
				if rem < 0 {
					rem = 0
				}
				out = append(out, codeBg+fgSeq(p.border)+"╰"+strings.Repeat("─", rem)+"╯"+resetAll)
			}
			continue
		}

		if inFence {
			// Preserve code indentation verbatim; soft-wrap long code lines on tinted code surface.
			innerW := codeBorderW - 4
			if innerW < 8 {
				innerW = 8
			}
			chunks := hardWrapPlain(raw, innerW)
			codeBg := bgSeq(p.codeBg)
			for _, ch := range chunks {
				highlighted := highlightCodeLine(ch, fenceLang, p)
				pad := innerW - visibleWidth(ch)
				if pad < 0 {
					pad = 0
				}
				out = append(out, codeBg+fgSeq(p.border)+"│ "+highlighted+codeBg+strings.Repeat(" ", pad)+fgSeq(p.border)+" │"+resetAll)
			}
			continue
		}

		if trimmedLine == "" {
			out = append(out, "")
			continue
		}

		// Horizontal rule
		if isHorizontalRule(trimmedLine) {
			ruleW := contentWidth
			if ruleW > 72 {
				ruleW = 72
			}
			out = append(out, fg(p.dim, strings.Repeat("─", ruleW)))
			continue
		}

		// ATX Headings (#..######)
		if level, heading, ok := parseATXHeading(trimmedLine); ok {
			colorHex := p.primary
			if level >= 3 {
				colorHex = p.label
			}
			wrapped := wrapPlainWords(heading, contentWidth)
			for _, w := range wrapped {
				out = append(out, fgBold(colorHex, w))
			}
			continue
		}

		// Blockquote
		if strings.HasPrefix(trimmedLine, ">") {
			body := strings.TrimSpace(strings.TrimPrefix(trimmedLine, ">"))
			wrapped := wrapPlainWords(body, contentWidth-2)
			for _, w := range wrapped {
				out = append(out, fg(p.border, "│ ")+fg(p.muted, styleInlineMarkdown(w, p)))
			}
			continue
		}

		// Bullet / numbered list item with hanging indent
		if leadSpaces, marker, body, ok := parseListItem(raw); ok {
			indent := leadSpaces
			if indent > 8 {
				indent = 8
			}
			firstPrefix := strings.Repeat(" ", indent) + fg(p.accent, marker) + " "
			contPrefix := strings.Repeat(" ", indent+visibleWidth(marker)+1)
			avail := contentWidth - indent - visibleWidth(marker) - 1
			if avail < 10 {
				avail = 10
			}
			wrapped := wrapPlainWords(body, avail)
			for idx, w := range wrapped {
				if idx == 0 {
					out = append(out, firstPrefix+styleInlineMarkdown(w, p))
				} else {
					out = append(out, contPrefix+styleInlineMarkdown(w, p))
				}
			}
			continue
		}

		// Markdown table row (keep compact without reflowing columns)
		if strings.HasPrefix(trimmedLine, "|") && strings.HasSuffix(trimmedLine, "|") {
			out = append(out, truncateANSI(fg(p.text, styleInlineMarkdown(trimmedLine, p)), contentWidth))
			continue
		}

		// Normal paragraph line: word-wrap and style inline spans.
		wrapped := wrapPlainWords(raw, contentWidth)
		for _, w := range wrapped {
			out = append(out, styleInlineMarkdown(w, p))
		}
	}

	// If stream ended inside an unclosed fence, keep it readable without dangling state.
	return out
}

func isHorizontalRule(s string) bool {
	if len(s) < 3 {
		return false
	}
	ch := s[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := range len(s) {
		if s[i] == ch {
			count++
		} else if s[i] != ' ' {
			return false
		}
	}
	return count >= 3
}

func parseATXHeading(s string) (int, string, bool) {
	level := 0
	for level < len(s) && level < 6 && s[level] == '#' {
		level++
	}
	if level == 0 || level >= len(s) || s[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(s[level+1:]), true
}

func parseListItem(raw string) (leadSpaces int, marker, body string, ok bool) {
	for leadSpaces < len(raw) && raw[leadSpaces] == ' ' {
		leadSpaces++
	}
	rest := raw[leadSpaces:]
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && rest[1] == ' ' {
		return leadSpaces, "•", strings.TrimSpace(rest[2:]), true
	}
	// Ordered list: digits followed by ". "
	dot := strings.Index(rest, ". ")
	if dot > 0 && dot <= 4 {
		allDigits := true
		for i := range dot {
			if rest[i] < '0' || rest[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return leadSpaces, rest[:dot+1], strings.TrimSpace(rest[dot+2:]), true
		}
	}
	return 0, "", "", false
}

// styleInlineMarkdown renders `code`, **bold**, *italic*, and [label](url) spans.
func styleInlineMarkdown(s string, p palette) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); {
		// Inline code `...`
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				code := s[i+1 : i+1+end]
				b.WriteString(fg(p.accent, code))
				i = i + 2 + end
				continue
			}
		}
		// Bold **...**
		if i+1 < len(s) && s[i] == '*' && s[i+1] == '*' {
			if end := strings.Index(s[i+2:], "**"); end > 0 {
				inner := s[i+2 : i+2+end]
				b.WriteString(fgBold(p.text, inner))
				i = i + 4 + end
				continue
			}
		}
		// Markdown link [label](url)
		if s[i] == '[' {
			if closeBr := strings.IndexByte(s[i+1:], ']'); closeBr > 0 {
				afterBr := i + 1 + closeBr + 1
				if afterBr < len(s) && s[afterBr] == '(' {
					if closeParen := strings.IndexByte(s[afterBr+1:], ')'); closeParen > 0 {
						label := s[i+1 : i+1+closeBr]
						url := s[afterBr+1 : afterBr+1+closeParen]
						b.WriteString("\x1b[4m" + fg(p.shell, label) + "\x1b[24m")
						if url != "" && url != label {
							b.WriteString(" " + fg(p.dim, "("+url+")"))
						}
						i = afterBr + 1 + closeParen + 1
						continue
					}
				}
			}
		}
		// Italic *...* (only when not preceded/followed by space at delimiter edges)
		if s[i] == '*' && (i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '*') {
			if end := strings.IndexByte(s[i+1:], '*'); end > 0 && s[i+end] != ' ' {
				inner := s[i+1 : i+1+end]
				b.WriteString("\x1b[3m" + fg(p.text, inner) + "\x1b[23m")
				i = i + 2 + end
				continue
			}
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		b.WriteRune(r)
		i += sz
	}
	return b.String()
}

// wrapPlainWords wraps plain text at whitespace boundaries to maxW cells,
// hard-breaking single tokens wider than maxW.
func wrapPlainWords(s string, maxW int) []string {
	if maxW <= 1 {
		return []string{s}
	}
	if visibleWidth(s) <= maxW {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	var cur strings.Builder
	curW := 0
	for _, word := range words {
		ww := visibleWidth(word)
		if curW == 0 {
			if ww <= maxW {
				cur.WriteString(word)
				curW = ww
			} else {
				parts := hardWrapPlain(word, maxW)
				for idx, part := range parts {
					if idx < len(parts)-1 {
						lines = append(lines, part)
					} else {
						cur.WriteString(part)
						curW = visibleWidth(part)
					}
				}
			}
			continue
		}
		if curW+1+ww <= maxW {
			cur.WriteByte(' ')
			cur.WriteString(word)
			curW += 1 + ww
		} else {
			lines = append(lines, cur.String())
			cur.Reset()
			curW = 0
			if ww <= maxW {
				cur.WriteString(word)
				curW = ww
			} else {
				parts := hardWrapPlain(word, maxW)
				for idx, part := range parts {
					if idx < len(parts)-1 {
						lines = append(lines, part)
					} else {
						cur.WriteString(part)
						curW = visibleWidth(part)
					}
				}
			}
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

// hardWrapPlain splits s into chunks of at most maxW terminal cells.
func hardWrapPlain(s string, maxW int) []string {
	if maxW <= 1 {
		return []string{s}
	}
	if s == "" {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	w := 0
	for _, r := range s {
		rw := runeWidth(r)
		if w > 0 && w+rw > maxW {
			out = append(out, cur.String())
			cur.Reset()
			w = 0
		}
		cur.WriteRune(r)
		w += rw
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// renderDiffLines renders a unified diff (ToolCard.Diff) with Hermes gutter
// and green/red/accent coloring for +, -, and @@ hunk lines.
func renderDiffLines(diffPath, diffText string, width int, p palette, expanded bool) []string {
	if strings.TrimSpace(diffText) == "" {
		return nil
	}
	rawLines := strings.Split(strings.TrimRight(diffText, "\n"), "\n")
	maxLines := len(rawLines)
	if !expanded && maxLines > 14 {
		maxLines = 14
	}
	gutter := " " + fg(p.dim, "┊   ")
	avail := width - 5
	if avail < 12 {
		avail = 12
	}
	out := make([]string, 0, maxLines+2)
	if diffPath != "" {
		out = append(out, gutter+fg(p.dim, "diff "+diffPath))
	}
	for i := range maxLines {
		l := rawLines[i]
		clipped := truncatePlain(l, avail)
		switch {
		case strings.HasPrefix(l, "+++") || strings.HasPrefix(l, "---"):
			out = append(out, gutter+fg(p.dim, clipped))
		case strings.HasPrefix(l, "@@"):
			out = append(out, gutter+fg(p.shell, clipped))
		case strings.HasPrefix(l, "+"):
			out = append(out, gutter+fg(p.ok, clipped))
		case strings.HasPrefix(l, "-"):
			out = append(out, gutter+fg(p.err, clipped))
		default:
			out = append(out, gutter+fg(p.muted, clipped))
		}
	}
	if len(rawLines) > maxLines {
		out = append(out, gutter+fg(p.dim, fmt.Sprintf("… +%d more diff lines (Ctrl+O to expand)", len(rawLines)-maxLines)))
	}
	return out
}

var codeKeywords = map[string]bool{
	"func": true, "return": true, "if": true, "else": true, "for": true, "range": true,
	"switch": true, "case": true, "default": true, "break": true, "continue": true,
	"type": true, "struct": true, "interface": true, "package": true, "import": true,
	"var": true, "const": true, "defer": true, "go": true, "select": true, "chan": true,
	"map": true, "nil": true, "true": true, "false": true, "def": true, "class": true,
	"async": true, "await": true, "from": true, "as": true, "try": true, "except": true,
	"finally": true, "with": true, "yield": true, "lambda": true, "None": true,
	"True": true, "False": true, "function": true, "let": true, "export": true,
	"new": true, "this": true, "throw": true, "catch": true, "fn": true, "pub": true,
	"mut": true, "impl": true, "trait": true, "match": true, "use": true,
	"mod": true, "enum": true, "where": true, "in": true, "not": true, "and": true, "or": true,
}

// highlightCodeLine applies lightweight syntax-aware truecolor tinting (comments,
// strings, keywords, numbers) on top of p.codeBg without breaking terminal cell width.
func highlightCodeLine(line, lang string, p palette) string {
	if line == "" {
		return ""
	}
	codeBg := bgSeq(p.codeBg)
	baseFg := fgSeq(p.text)
	kwFg := fgSeq(p.syntaxKeyword)
	strFg := fgSeq(p.syntaxString)
	numFg := fgSeq(p.syntaxNumber)
	cmtFg := fgSeq(p.syntaxComment)

	hashComments := false
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "py", "python", "sh", "bash", "zsh", "shell", "yaml", "yml", "toml", "rb", "ruby", "r":
		hashComments = true
	}

	var b strings.Builder
	b.Grow(len(line) + 32)
	b.WriteString(codeBg)
	b.WriteString(baseFg)

	for i := 0; i < len(line); {
		ch := line[i]
		// Line comments: // or # (for hash-comment languages)
		if (ch == '/' && i+1 < len(line) && line[i+1] == '/') || (hashComments && ch == '#') {
			b.WriteString(cmtFg)
			b.WriteString(line[i:])
			break
		}
		// Quoted strings ("...", '...', `...`)
		if ch == '"' || ch == '\'' || ch == '`' {
			quote := ch
			j := i + 1
			for j < len(line) {
				if line[j] == '\\' && quote != '`' && j+1 < len(line) {
					j += 2
					continue
				}
				if line[j] == quote {
					j++
					break
				}
				j++
			}
			b.WriteString(strFg)
			b.WriteString(line[i:j])
			b.WriteString(baseFg)
			i = j
			continue
		}
		// Numbers
		if ch >= '0' && ch <= '9' && (i == 0 || !isIdentByte(line[i-1])) {
			j := i + 1
			for j < len(line) && ((line[j] >= '0' && line[j] <= '9') || line[j] == '.' || line[j] == '_' ||
				(line[j] >= 'a' && line[j] <= 'f') || (line[j] >= 'A' && line[j] <= 'F') || line[j] == 'x' || line[j] == 'X') {
				j++
			}
			b.WriteString(numFg)
			b.WriteString(line[i:j])
			b.WriteString(baseFg)
			i = j
			continue
		}
		// Identifiers / keywords
		if isIdentStart(ch) {
			j := i + 1
			for j < len(line) && isIdentByte(line[j]) {
				j++
			}
			word := line[i:j]
			if codeKeywords[word] {
				b.WriteString(kwFg)
				b.WriteString(word)
				b.WriteString(baseFg)
			} else {
				b.WriteString(word)
			}
			i = j
			continue
		}
		r, sz := utf8.DecodeRuneInString(line[i:])
		b.WriteRune(r)
		i += sz
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentByte(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
