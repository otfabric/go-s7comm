// SPDX-License-Identifier: MIT

package twin

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/internal/startval"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
)

// store knows the values of a project by their names, and where they are.
type store struct {
	p       *project.Project
	names   *project.Names
	page    *page
	numbers map[string]int      // of the data blocks that are there, by the name in the project
	sizes   map[server.Area]int // of the other areas, in bytes
}

func newStore(p *project.Project, c *content, page *page) *store {
	s := &store{p: p, page: page, numbers: map[string]int{}, sizes: map[server.Area]int{}}
	layouts := make([]*project.Layout, len(c.blocks))
	for i, b := range c.blocks {
		layouts[i] = b.layout
		s.numbers[b.layout.Block] = b.layout.Number
	}
	for _, a := range c.areas {
		s.sizes[a.area] = a.size
	}
	s.names = project.NamesOf(layouts...)
	return s
}

// value is one value of the project with its place.
type value struct {
	key
	typ  plctype.Elementary
	base string // the elementary type, such as Real
	// marker says that it is a part of the layout marker, which nothing here sets.
	marker bool
}

// key is a place. Two values with one key are the same.
type key struct {
	area server.Area
	db   int
	at   project.Offset
	size int // in bytes
}

func bad(name string, err error) error { return fmt.Errorf("%w: %.80q: %w", ErrValue, name, err) }

// find returns the value with a name: that of a PLC tag, or the full one in a data block.
func (s *store) find(name string) (value, error) {
	if g := s.p.Tag(tagName(name)); g != nil {
		v, err := s.tag(g)
		if err != nil {
			err = bad(name, err)
		}
		return v, err
	}
	l, at, err := s.names.Find(name)
	if err != nil {
		return value{}, fmt.Errorf("%w: %w", ErrValue, err)
	}
	e, ok := plctype.Lookup(at.Type)
	if !ok {
		return value{}, bad(name, fmt.Errorf("what is where in a %.80q is not known", plctype.Text(at.Type)))
	}
	ms := s.p.Block(l.Block).Members
	return value{key{server.AreaDB, l.Number, at.Offset, e.Size}, e, at.Type.Base(), isMarker(ms, at.Member)}, nil
}

// tagName returns the name that a PLC tag would have, or "" when the name is one in a data
// block. A tag whose name has a point is written in quotation marks.
func tagName(name string) string {
	if n := len(name); n > 2 && name[0] == '"' && strings.IndexByte(name[1:], '"') == n-2 {
		return name[1 : n-1]
	}
	if strings.ContainsAny(name, `."`) {
		return ""
	}
	return name
}

func (s *store) tag(g *project.Tag) (value, error) {
	e, ok := plctype.Lookup(g.Type)
	at := spanOf(g)
	switch {
	case at.none != "":
		return value{}, errors.New(at.none)
	case !ok || at.unknown != "":
		return value{}, fmt.Errorf("a tag of type %.80q is not one value", plctype.Text(g.Type))
	}
	k := key{at: g.At.Offset, size: e.Size}
	for _, u := range units {
		if u.tag == g.At.Area {
			k.area = u.area
		}
	}
	if k.area == server.AreaTimers || k.area == server.AreaCounters {
		k.at = project.Offset(at.start * 8)
	}
	if size := s.sizes[k.area]; k.at.Byte()+k.size > size {
		return value{}, fmt.Errorf("the area %s has %d bytes, and Report has the tag: %w", k.area, size, server.ErrOutOfRange)
	}
	return value{key: k, typ: e, base: g.Type.Base()}, nil
}

// isMarker reports whether a member is the marker of a data block (ADR 0004), as package
// gen has it.
func isMarker(ms []project.Member, m *project.Member) bool {
	n := len(ms)
	return n > 1 && m == &ms[n-1] && m.Name == marker.Name && m.Type.Of == "" && plctype.Text(m.Type) == marker.Type
}

// get returns the value that the controller has now, as the Go type of package typed. read
// reads the bytes.
func (s *store) get(name string, as reflect.Type, read func(key) ([]byte, error)) (any, error) {
	v, err := s.find(name)
	if err != nil {
		return nil, err
	}
	if v.typ.Type != as {
		return nil, bad(name, fmt.Errorf("it is a %s, which is %s in Go and not %s", v.base, v.typ.Go, as))
	}
	b, err := read(v.key)
	if err == nil && v.typ.Bool() {
		return b[0]>>v.at.Bit()&1 == 1, nil
	}
	var x reflect.Value
	if err == nil {
		x, err = v.typ.Parse(b)
	}
	if err != nil {
		return nil, bad(name, err)
	}
	if v.base == "String" {
		text, err := s.page.text(x.String())
		if err != nil {
			return nil, bad(name, err)
		}
		return text, nil
	}
	return x.Interface(), nil
}

// set returns the bytes that give a value x, which has the Go type of package typed.
func (s *store) set(name string, x any) (server.Span, error) {
	v, err := s.settable(name)
	if err != nil {
		return server.Span{}, err
	}
	if as := reflect.TypeOf(x); v.typ.Type != as {
		return server.Span{}, bad(name, fmt.Errorf("it is a %s, which is %s in Go and not %v", v.base, v.typ.Go, as))
	}
	b, err := s.encode(v, x)
	if err != nil {
		return server.Span{}, bad(name, err)
	}
	return v.span(b), nil
}

// settable is find for a value that will be set.
func (s *store) settable(name string) (value, error) {
	v, err := s.find(name)
	if err == nil && v.marker {
		err = bad(name, errors.New("it is the layout marker, which only the project gives (ADR 0004)"))
	}
	return v, err
}

func (s *store) encode(v value, x any) ([]byte, error) {
	if v.base == "String" {
		text, err := s.page.bytes(x.(string))
		if err != nil {
			return nil, err
		}
		x = text
	}
	return v.typ.Encode(x)
}

// span is what the server writes for the bytes of a value: for a Bool one bit.
func (v value) span(b []byte) server.Span {
	s := server.Span{Area: v.area, DB: v.db, Start: v.at.Byte(), Data: b}
	if v.typ.Bool() {
		s.Data, s.Mask = []byte{b[0] << v.at.Bit()}, []byte{1 << v.at.Bit()}
	}
	return s
}

var (
	durationType = reflect.TypeFor[time.Duration]()
	timeType     = reflect.TypeFor[time.Time]()
)

// literal returns the bytes of a value from a JSON file: a bool, a json.Number or a text.
func (s *store) literal(v value, x any) ([]byte, error) {
	text, isText := x.(string)
	n, isNumber := x.(json.Number)
	kind, bits := v.typ.Type.Kind(), 8*v.size
	of := reflect.New(v.typ.Type).Elem()
	var err error
	wanted := func(what string) ([]byte, error) {
		return nil, fmt.Errorf("a %s is %s, and not %.80v", v.base, what, x)
	}
	switch {
	case v.typ.Bool():
		on, ok := x.(bool)
		if !ok {
			return wanted("true or false")
		}
		of.SetBool(on)
	case v.base == "String" || v.base == "WString":
		if !isText {
			return wanted("a text")
		}
		of.SetString(text)
	case v.base == "Char" || v.base == "WChar":
		if utf8.RuneCountInString(text) != 1 {
			return wanted("a text of one character")
		}
		c, _ := utf8.DecodeRuneInString(text)
		if v.base == "WChar" {
			of.SetInt(int64(c))
			break
		}
		if text, err = s.page.bytes(text); err == nil {
			of.SetUint(uint64(text[0]))
		}
	case v.typ.Type == durationType:
		if !isText {
			return wanted(`a time such as "1.5s"`)
		}
		var d time.Duration
		d, err = parseDuration(text)
		of.SetInt(int64(d))
	case v.typ.Type == timeType:
		if !isText {
			return wanted(`a time such as "2026-01-31T08:00:00Z"`)
		}
		var t time.Time
		t, err = parseTime(text)
		of.Set(reflect.ValueOf(t))
	case !isNumber:
		return wanted("a number")
	case kind == reflect.Float32 || kind == reflect.Float64:
		if f, _ := strconv.ParseFloat(n.String(), bits); !strings.ContainsAny(n.String(), ".eE") && !math.IsInf(f, 0) && strconv.FormatFloat(f, 'f', 0, 64) != n.String() {
			return nil, fmt.Errorf("%.80s is no number that a %s has; with a point or an exponent, the nearest one is taken", n, v.base)
		}
		// As a start value: one that is too large or too near to zero is refused.
		return (&startval.Reader{}).Value(project.Type{Kind: project.KindElementary, Name: v.base}, n.String())
	case of.CanInt():
		var i int64
		i, err = strconv.ParseInt(n.String(), 10, bits)
		of.SetInt(i)
	default:
		var u uint64
		u, err = strconv.ParseUint(n.String(), 10, bits)
		of.SetUint(u)
	}
	if errors.Is(err, strconv.ErrRange) || errors.Is(err, strconv.ErrSyntax) {
		return nil, fmt.Errorf("%.80s is no whole number that a %s has", n, v.base)
	}
	if err != nil {
		return nil, err
	}
	return s.encode(v, of.Interface())
}

// number reports whether the values are numbers, and whether they are whole ones.
func (v value) number() (whole, ok bool) {
	switch v.typ.Type.Kind() {
	case reflect.Float32, reflect.Float64:
		return false, true
	case reflect.Bool, reflect.String, reflect.Struct:
		return false, false
	}
	return true, v.typ.Type != durationType && v.base != "Char" && v.base != "WChar"
}

// near returns the bytes of a number, rounded when the type has whole ones. x is in the
// range of the type.
func (v value) near(x float64) []byte {
	of := reflect.New(v.typ.Type).Elem()
	switch {
	case of.CanFloat():
		of.SetFloat(x)
	case of.CanInt():
		of.SetInt(int64(math.Round(x)))
	default:
		of.SetUint(uint64(math.Round(x)))
	}
	b, _ := v.typ.Encode(of.Interface())
	return b
}

// parseDuration reads a time such as "1.5s". time.ParseDuration leaves out what is less
// than a nanosecond; here that is an error.
func parseDuration(text string) (time.Duration, error) {
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%.80q is no time such as \"1.5s\"", text)
	}
	places := map[string]int{"h": 11, "m": 10, "s": 9, "ms": 6, "us": 3, "\u00b5s": 3, "\u03bcs": 3, "ns": 0}
	for rest := text; ; {
		_, after, point := strings.Cut(rest, ".")
		if !point {
			return d, nil
		}
		unit := strings.TrimLeft(after, "0123456789")
		digits := strings.TrimRight(after[:len(after)-len(unit)], "0")
		rest = strings.TrimLeft(unit, "hmsun\u00b5\u03bc")
		if len(digits) > places[unit[:len(unit)-len(rest)]] {
			return 0, fmt.Errorf("%.80q has parts of a nanosecond", text)
		}
	}
}

// parseTime reads a date and a clock. A controller has no time zone, so another one than Z
// is refused.
func parseTime(text string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil || !strings.HasSuffix(text, "Z") {
		return t, fmt.Errorf("%.80q is no time such as \"2026-01-31T08:00:00Z\"", text)
	}
	if _, fraction, _ := strings.Cut(strings.TrimRight(text, "0Z"), "."); len(fraction) > 9 {
		return t, fmt.Errorf("%.80q has parts of a nanosecond", text)
	}
	return t, nil
}

// page is a code page, for the characters after ASCII.
type page struct {
	to   map[rune]byte
	from map[byte]rune
}

// pageOf asks for every character up to U+FFFF. A nil page has none.
func pageOf(fn func(rune) (byte, bool)) *page {
	if fn == nil {
		return nil
	}
	p := &page{map[rune]byte{}, map[byte]rune{}}
	for c := rune(utf8.RuneSelf); c <= math.MaxUint16; c++ {
		if b, ok := fn(c); ok && utf8.ValidRune(c) {
			p.to[c] = b
			if _, there := p.from[b]; !there && b >= utf8.RuneSelf {
				p.from[b] = c
			}
		}
	}
	return p
}

var errPage = errors.New("not in Options.CodePage")

// bytes returns a text as a STRING has it.
func (p *page) bytes(text string) (string, error) {
	out := make([]byte, 0, len(text))
	for _, c := range text {
		b, ok := byte(c), c < utf8.RuneSelf
		if !ok && p != nil {
			b, ok = p.to[c]
		}
		if !ok {
			return "", fmt.Errorf("the character %q: %w", c, errPage)
		}
		out = append(out, b)
	}
	return string(out), nil
}

// text returns the bytes of a STRING as UTF-8.
func (p *page) text(b string) (string, error) {
	var out strings.Builder
	for i := range len(b) {
		c, ok := rune(b[i]), b[i] < utf8.RuneSelf
		if !ok && p != nil {
			c, ok = p.from[b[i]]
		}
		if !ok {
			return "", fmt.Errorf("the byte 16#%02X: %w", b[i], errPage)
		}
		out.WriteRune(c)
	}
	return out.String(), nil
}
