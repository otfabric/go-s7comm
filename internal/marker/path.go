// SPDX-License-Identifier: MIT

package marker

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Step is a part of a name: a member, or one index of an array.
type Step struct {
	Name  *string // nil for an index
	Index int
}

// Split takes a name such as Motor."a.b"[1,2].x apart.
func Split(s string) (steps []Step, ok bool) {
	for first := true; s != ""; first = false {
		if rest, isIndex := strings.CutPrefix(s, "["); isIndex {
			list, after, closed := strings.Cut(rest, "]")
			if first || !closed {
				return nil, false
			}
			for text := range strings.SplitSeq(list, ",") {
				n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 32)
				if err != nil {
					return nil, false
				}
				steps = append(steps, Step{Index: int(n)})
			}
			s = after
			continue
		}
		if !first {
			rest, isMember := strings.CutPrefix(s, ".")
			if !isMember {
				return nil, false
			}
			s = rest
		}
		var name string
		if quotedName, isQuoted := strings.CutPrefix(s, `"`); isQuoted {
			var closed bool
			if name, s, closed = strings.Cut(quotedName, `"`); !closed {
				return nil, false
			}
		} else {
			end := strings.IndexAny(s, `.["`)
			if end < 0 {
				end = len(s)
			}
			name, s = s[:end], s[end:]
		}
		if name == "" {
			return nil, false
		}
		steps = append(steps, Step{Name: &name})
	}
	return steps, len(steps) > 0
}

// PathName writes a name as the paths of package project have it.
func PathName(name string) string {
	other := func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	if first, _ := utf8.DecodeRuneInString(name); strings.IndexFunc(name, other) < 0 && !unicode.IsDigit(first) {
		return name
	}
	return `"` + name + `"`
}

// Quoted returns a name of the PLC for a comment or an error: as it is, unless it has
// something that would end the line or that nobody can see.
func Quoted(name string) string {
	const most = 200
	if len(name) > most {
		name = strings.ToValidUTF8(name[:most], "") + "…"
	}
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(name)
	}
	return name
}

// Fold makes names equal that are equal for TIA Portal: upper and lower case are the same.
func Fold(name string) string { return strings.ToLower(name) }
