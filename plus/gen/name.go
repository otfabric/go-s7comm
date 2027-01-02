// SPDX-License-Identifier: MIT

package gen

import (
	"fmt"
	"go/token"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The names in this file are made as in package gen of the root module, which does not export
// that. A test compares the two: change neither alone.

// goName returns the exported Go name for a name of the PLC: UT_Motor is UTMotor, bOn is BOn,
// and _bOn is XBOn.
func goName(name string) string {
	var b strings.Builder
	if strings.HasPrefix(name, "_") {
		b.WriteByte('X') // _bOn is often there beside bOn
	}
	start := true
	last := rune(0)
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) || r == utf8.RuneError {
			start = true
			continue
		}
		if start {
			if unicode.IsDigit(last) && unicode.IsDigit(r) {
				b.WriteByte('_') // a1_2 is not a12
			}
			r = unicode.ToUpper(r)
		}
		if b.Len() == 0 && !unicode.IsUpper(r) {
			b.WriteByte('X') // a digit, or a letter of a script without upper case
		}
		b.WriteRune(r)
		start, last = false, r
	}
	if b.Len() == 0 {
		return "X"
	}
	return b.String()
}

// scope has the names of the package or of a structure.
type scope struct {
	where string // in the errors
	names map[string]string
}

// add takes a Go name for what key stands for. Two that become the same are an error.
func (s scope) add(name, key string) error {
	if other, twice := s.names[name]; twice {
		return fmt.Errorf("%w: %s and %s are both %s in %s: rename one", ErrName, quoted(other), quoted(key), name, s.where)
	}
	s.names[name] = key
	return nil
}

// name returns the Go name for the last part of a key, which is name in the PLC.
func (g *generator) name(name, key string) string {
	if out, ok := g.rename[fold(key)]; ok {
		g.used[fold(key)] = true
		return out
	}
	return goName(name)
}

func (g *generator) renames(names map[string]string) error {
	g.rename, g.used = map[string]string{}, map[string]bool{}
	for from, to := range names {
		if !token.IsIdentifier(to) || !token.IsExported(to) {
			return fmt.Errorf("%w: %s for %s is not an exported name of Go", ErrName, quoted(to), quoted(from))
		}
		if _, twice := g.rename[fold(from)]; twice {
			return fmt.Errorf("%w: %s is renamed twice", ErrName, quoted(from))
		}
		g.rename[fold(from)] = to
	}
	return nil
}

func fold(name string) string { return strings.ToLower(name) }

// key adds a name to a key, in quotation marks when it could be read as more than one.
func key(within, name string) string {
	if within != "" {
		within += "."
	}
	if name == "" || strings.ContainsAny(name, `."[]`) {
		return within + `"` + name + `"`
	}
	return within + name
}

// quoted returns a name of the PLC for a comment or an error: as it is, unless it has
// something that would end the line or that nobody can see.
func quoted(name string) string {
	const most = 200
	if len(name) > most {
		name = strings.ToValidUTF8(name[:most], "") + "…"
	}
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(name)
	}
	return name
}
