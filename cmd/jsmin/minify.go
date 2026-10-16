package main

import (
	"bytes"
	"strings"
)

// Minify removes comments, empty lines, and every space that does not
// separate two identifier characters (or two "+" / "-" that would
// otherwise fuse into "++" / "--"). Strings, template literals and
// regular expression literals are copied verbatim, so a "//" inside
// them is never mistaken for a comment.
func Minify(src []byte) []byte {
	var out, line bytes.Buffer
	inBlock := false
	flush := func() {
		if l := strings.TrimSpace(line.String()); l != "" {
			out.WriteString(l)
			out.WriteByte('\n')
		}
		line.Reset()
	}
	s := string(src)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inBlock {
			if c == '*' && i+1 < len(s) && s[i+1] == '/' {
				inBlock = false
				i++
			} else if c == '\n' {
				flush()
			}
			continue
		}
		switch {
		case c == '\n':
			flush()
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			inBlock = true
			i++
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i+1 < len(s) && s[i+1] != '\n' {
				i++
			}
		case c == '"' || c == '\'' || c == '`':
			i = copyQuoted(&line, s, i, c)
		case c == '/' && regexAllowed(line.String()):
			i = copyRegex(&line, s, i)
		case c == ' ' || c == '\t':
			if keepSpace(line.Bytes(), s, i) {
				line.WriteByte(' ')
			}
		default:
			line.WriteByte(c)
		}
	}
	flush()
	return out.Bytes()
}

// copyQuoted copies the literal opening at s[i] and returns the index
// of its closing quote.
func copyQuoted(w *bytes.Buffer, s string, i int, quote byte) int {
	w.WriteByte(quote)
	for i++; i < len(s); i++ {
		w.WriteByte(s[i])
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
				w.WriteByte(s[i])
			}
		case quote:
			return i
		}
	}
	return i
}

// copyRegex copies the regular expression literal opening at s[i],
// flags excluded (they follow as ordinary identifier characters).
func copyRegex(w *bytes.Buffer, s string, i int) int {
	w.WriteByte('/')
	inClass := false
	for i++; i < len(s); i++ {
		c := s[i]
		w.WriteByte(c)
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			w.WriteByte(s[i])
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			return i
		case c == '\n':
			return i // not a regex after all; stop at the line end
		}
	}
	return i
}

// regexAllowed reports whether a "/" following the code in before
// starts a regular expression rather than a division: true at the start
// of an expression.
func regexAllowed(before string) bool {
	t := strings.TrimRight(before, " \t")
	if t == "" {
		return true
	}
	if strings.ContainsRune("(,=:[!&|?{};+-*%<>~^", rune(t[len(t)-1])) {
		return true
	}
	for _, kw := range []string{"return", "typeof", "case", "do", "else", "in", "of", "void", "delete", "throw"} {
		if strings.HasSuffix(t, kw) && (len(t) == len(kw) || !isIdent(t[len(t)-len(kw)-1])) {
			return true
		}
	}
	return false
}

// keepSpace reports whether the blank run starting at s[i] separates
// tokens that would fuse without it.
func keepSpace(written []byte, s string, i int) bool {
	if len(written) == 0 {
		return false
	}
	j := i
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j == len(s) || s[j] == '\n' {
		return false
	}
	prev, next := written[len(written)-1], s[j]
	if prev == ' ' {
		return false
	}
	if isIdent(prev) && isIdent(next) {
		return true
	}
	return (prev == '+' || prev == '-') && prev == next
}

func isIdent(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
