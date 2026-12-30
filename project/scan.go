// SPDX-License-Identifier: MIT

package project

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind uint8

const (
	tokEOF     tokenKind = iota
	tokWord              // letters, digits, underscores
	tokName              // "in quotation marks"; text is what is inside
	tokString            // 'text'; text has the quotes
	tokPunct             // one character, or := or ..
	tokComment           // text is what is inside
	tokBad               // text says what is wrong
)

type token struct {
	kind       tokenKind
	text       string
	line       int // where it starts
	start, end int
}

func (t token) is(punct string) bool { return t.kind == tokPunct && t.text == punct }

// word reports whether t is one of the keywords, in upper or lower case.
func (t token) word(keywords ...string) bool {
	if t.kind != tokWord {
		return false
	}
	for _, k := range keywords {
		if strings.EqualFold(t.text, k) {
			return true
		}
	}
	return false
}

// describe names a token in an error.
func (t token) describe() string {
	switch t.kind {
	case tokEOF:
		return "the end of the file"
	case tokBad:
		return t.text
	}
	s := t.text
	if len(s) > 40 {
		s = strings.ToValidUTF8(s[:40], "") + "..."
	}
	return "\"" + s + "\""
}

// scanner cuts a source into tokens. It has no state but its place, so a copy of
// it can look ahead.
type scanner struct {
	src  string
	pos  int
	line int
}

func (s *scanner) skipSpace() {
	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case '\n':
			s.line++
		case ' ', '\t', '\r':
		default:
			return
		}
		s.pos++
	}
}

// next returns the next token, comments included. One that does not end takes the
// rest of its line with it, and a comment the rest of the source, so that no text
// is looked through twice.
func (s *scanner) next() token {
	s.skipSpace()
	t := token{line: s.line, start: s.pos}
	rest := s.src[s.pos:]
	n := 0
	switch {
	case rest == "":
	case strings.HasPrefix(rest, "//"):
		n = lineLength(rest)
		t.kind, t.text = tokComment, strings.TrimSpace(rest[2:n])
	case strings.HasPrefix(rest, "(/*"):
		return s.comment(t, "(/*", "*/)")
	case strings.HasPrefix(rest, "(*"):
		return s.comment(t, "(*", "*)")
	case strings.HasPrefix(rest, "/*"):
		return s.comment(t, "/*", "*/")
	case rest[0] == '"':
		n = strings.IndexAny(rest[1:], "\"\r\n") + 2
		if n == 1 || rest[n-1] != '"' {
			t.kind, t.text, n = tokBad, "a name without its closing quotation mark", lineLength(rest)
			break
		}
		t.kind, t.text = tokName, rest[1:n-1]
	case rest[0] == '\'':
		if n = stringLength(rest); n == 0 {
			t.kind, t.text, n = tokBad, "a string without its closing quote", lineLength(rest)
			break
		}
		t.kind, t.text = tokString, rest[:n]
	case strings.HasPrefix(rest, ":="), strings.HasPrefix(rest, ".."):
		n = 2
		t.kind, t.text = tokPunct, rest[:2]
	default:
		for n < len(rest) {
			r, size := utf8.DecodeRuneInString(rest[n:])
			if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
				break
			}
			n += size
		}
		t.kind = tokWord
		if n == 0 {
			_, n = utf8.DecodeRuneInString(rest)
			t.kind = tokPunct
		}
		t.text = rest[:n]
	}
	s.pos += n
	t.end = s.pos
	return t
}

func (s *scanner) comment(t token, open, end string) token {
	rest := s.src[s.pos+len(open):]
	n := strings.Index(rest, end)
	if n < 0 {
		t.kind, t.text = tokBad, "a comment without its end"
		s.pos = len(s.src)
	} else {
		t.kind, t.text = tokComment, strings.TrimSpace(rest[:n])
		s.line += strings.Count(rest[:n], "\n")
		s.pos += len(open) + n + len(end)
	}
	t.end = s.pos
	return t
}

// restOfLine returns what follows on the line, and goes to its end.
func (s *scanner) restOfLine() string {
	n := lineLength(s.src[s.pos:])
	text := strings.TrimSpace(s.src[s.pos : s.pos+n])
	s.pos += n
	return text
}

func lineLength(s string) int {
	if n := strings.IndexByte(s, '\n'); n >= 0 {
		return n
	}
	return len(s)
}

// stringLength returns the length of the string literal at the start of s, or 0
// when it does not end on its line. A $ takes the character after it with it.
func stringLength(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '$':
			i++
		case '\'':
			return i + 1
		}
		if i < len(s) && (s[i] == '\n' || s[i] == '\r') {
			return 0
		}
	}
	return 0
}
