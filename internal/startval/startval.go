// SPDX-License-Identifier: MIT

// Package startval turns the start values of a project, which are text, into the bytes
// that a data block has after a download. The forms are those that the pages of the data
// types in the TIA Portal Information System V20 give. What has another form is an
// error, and never a zero that nobody was told of.
package startval

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/project"
)

// The reasons why a start value has no bytes.
var (
	ErrForm   = errors.New("not a form that is known for the type")
	ErrRange  = errors.New("out of the range of the type")
	ErrInside = errors.New("what is where in the type is not known")
	ErrWhole  = errors.New("a value for a whole array or structure is not taken apart")
	ErrPlace  = errors.New("no value of the data block belongs to it")
)

// ErrOffsets is the error of Image for a data block whose values have no known place.
var ErrOffsets = errors.New("the data block has no offsets")

// ErrMany is the error of Image when more values are not in the image than Most allows.
var ErrMany = errors.New("too many start values that are not understood")

// Reader turns start values into bytes.
type Reader struct {
	// Project has the constants and named values that a start value can name. It can be nil.
	Project *project.Project
	// CodePage returns the byte of a character in a CHAR or a STRING. The code page is a
	// setting of TIA Portal's computer that no export names. Without it only ASCII is
	// known, and '$E4', which gives the byte itself.
	CodePage func(rune) (byte, bool)

	lost map[string][]Unused // start values that belong to no value, by the data block or type
}

// Most bounds the list of Image. Paths can be long, and there can be one for each byte of
// a data block, so their bytes count too.
type Most struct {
	Unused int
	Bytes  int // of the paths and texts
}

func (m *Most) add(out []Unused, u Unused) ([]Unused, error) {
	m.Unused--
	m.Bytes -= len(u.Path) + len(u.Text)
	if m.Unused < 0 || m.Bytes < 0 {
		return nil, ErrMany
	}
	return append(out, u), nil
}

// Unused is a value of a data block whose start value is not in the image.
type Unused struct {
	Path string // "" for a start value that fits no value of the data block
	Text string // of the start value, "" when there is none
	Err  error  // matches one of the errors of this package
}

// Image returns the bytes of a data block with its start values, and which of its values
// have none there: those bytes are zero. The error is ErrMany as soon as the list is
// longer than most, which is then of no use; otherwise most is what is left of it.
func (r *Reader) Image(l *project.Layout, most *Most) ([]byte, []Unused, error) {
	decl := r.Project.Block(l.Block)
	if l.State == project.StateDeclared || decl == nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrOffsets, l.Block)
	}
	unused, err := r.placeless(decl, most)
	if err != nil {
		return nil, nil, err
	}
	image := make([]byte, l.Size)
	// Elements of an array without a start value have the bytes of the one before them.
	var last project.Type
	var b []byte
	for v, path := range l.Values() {
		t := &v.Type
		same := v.From == project.StartFromNone && b != nil && t.Name == last.Name && t.Length == last.Length && t.Kind == last.Kind && t.Of == last.Of
		if !same {
			b, err = r.one(&v.Variable)
			if last = (project.Type{}); v.From == project.StartFromNone {
				last = v.Type
			}
		}
		if err != nil {
			if unused, err = most.add(unused, Unused{path(), v.Start, err}); err != nil {
				return nil, nil, err
			}
			continue
		}
		at := image[v.Offset.Byte():]
		if v.Type.Name == "Bool" { // no other type is made of it
			at[0] |= b[0] << v.Offset.Bit()
			continue
		}
		copy(at, b)
	}
	return image, unused, nil
}

// placeless returns the start values of a data block and of the types in it that the
// project could not give to a value, such as one for an element that an array does not
// have. A type and a data block can have one name, and an issue has only a name: it
// counts for both.
func (r *Reader) placeless(b *project.DataBlock, most *Most) (out []Unused, err error) {
	if r.lost == nil {
		r.lost = map[string][]Unused{}
		for _, i := range r.Project.Issues {
			if i.Reason == project.ReasonStart {
				r.lost[i.In] = append(r.lost[i.In], Unused{Text: strings.TrimSpace(i.Member + " " + i.Text), Err: ErrPlace})
			}
		}
	}
	if len(r.lost) == 0 {
		return nil, nil
	}
	in, names := map[*project.UserType]bool{}, map[string]bool{}
	take := func(name string) {
		if names[name] {
			return
		}
		names[name] = true
		of := ErrPlace
		if name != b.Name && len(r.lost[name]) > 0 {
			of = fmt.Errorf("%w (in type %.80q)", ErrPlace, name)
		}
		for _, u := range r.lost[name] {
			u.Err = of
			if err == nil {
				out, err = most.add(out, u)
			}
		}
	}
	var members func(ms []project.Member)
	typ := func(t *project.Type) {
		members(t.Members)
		if t.Kind != project.KindUser {
			return
		}
		if u := r.Project.Type(t.Name); !in[u] {
			in[u] = true
			take(u.Name)
			members(u.Members)
		}
	}
	members = func(ms []project.Member) {
		for i := range ms {
			typ(&ms[i].Type)
		}
	}
	take(b.Name)
	if b.Of != nil {
		typ(b.Of)
	}
	members(b.Members)
	return out, err
}

func (r *Reader) one(v *project.Variable) ([]byte, error) {
	switch {
	case v.Type.Kind != project.KindElementary:
		return nil, ErrInside
	case v.From == project.StartFromUnclear:
		return nil, ErrWhole
	case v.From != project.StartFromNone:
		return r.Value(v.Type, v.Start)
	}
	var n *project.NamedType
	if v.Type.Of != "" {
		n = r.Project.NamedType(v.Type.Name)
	}
	if n != nil {
		if n.Default == "" {
			return r.Value(v.Type, n.Values[0].Value) // as Siemens documents it
		}
		return r.Value(v.Type, n.Default)
	}
	return Default(v.Type)
}

// Default returns the value of a type whose declaration gives none. Two pages of the TIA
// Portal Information System V20 together have it: "Properties of the tags in data blocks"
// says that the default value of the data type is used, and "Parameter assignment to
// functions" has a table with examples of pre-defined values, for what a function did not
// write. No page has them for data blocks. A type without an example is zero here.
func Default(t project.Type) ([]byte, error) {
	switch t.Base() {
	case "Date_And_Time":
		return codec.EncodeDateAndTime(time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC))
	case "DTL":
		return codec.EncodeDTL(time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC))
	case "String":
		return codec.EncodeStringN("", t.Length)
	case "WString":
		return codec.EncodeWString("", t.Length)
	case "Char":
		return codec.EncodeChar(' '), nil
	case "WChar":
		return codec.EncodeWChar(' ')
	}
	return make([]byte, t.Size()), nil
}

// Value returns the bytes of a start value for one value of type t. A Bool is one byte,
// 0 or 1.
func (r *Reader) Value(t project.Type, text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	b, err := r.literal(&t, text)
	if errors.Is(err, ErrForm) && r.Project != nil {
		// Only what is no literal can be a name: a constant can be called 10 or TRUE too.
		if named, ok := r.named(&t, text); ok {
			return r.literal(&t, named)
		}
	}
	return b, err
}

func (r *Reader) literal(t *project.Type, text string) ([]byte, error) {
	d, ok := decoders[t.Base()]
	if !ok || t.Kind != project.KindElementary {
		return nil, ErrForm
	}
	b, err := d(r, t, text)
	if errors.Is(err, codec.ErrOutOfRange) {
		err = fmt.Errorf("%w: %w", ErrRange, err)
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// named returns the value of a constant, or of a name of a named value type. It has to be
// one of the type that is read: 16#FF is another number for a USInt than for a SInt, and
// what TIA Portal makes of the one in the other is not read from the text.
func (r *Reader) named(t *project.Type, text string) (string, bool) {
	if strings.Contains(text, "'") {
		return "", false
	}
	typ, name, ok := strings.Cut(text, "#")
	if !ok {
		typ, name = t.Name, text
	}
	if n := r.Project.NamedType(strings.Trim(typ, `"`)); n != nil && (ok || t.Of != "") && n.Base == t.Base() {
		for _, v := range n.Values {
			if strings.EqualFold(v.Name, strings.Trim(name, `"`)) {
				return v.Value, true
			}
		}
	}
	if c := r.Project.Constant(strings.Trim(text, `"`)); c != nil && c.Type.Base() == t.Base() {
		return strings.TrimSpace(c.Value), true
	}
	return "", false
}

type decoder func(r *Reader, t *project.Type, text string) ([]byte, error)

var decoders = map[string]decoder{
	"Bool":  boolean,
	"Byte":  bits(1, "B", "BYTE"),
	"Word":  bits(2, "W", "WORD"),
	"DWord": bits(4, "DW", "DWORD"),
	"LWord": bits(8, "LW", "LWORD"),
	"SInt":  integer(1, true, "SINT"), "Int": integer(2, true, "INT"), "DInt": integer(4, true, "DINT", "L"), "LInt": integer(8, true, "LINT"),
	"USInt": integer(1, false, "USINT"), "UInt": integer(2, false, "UINT"), "UDInt": integer(4, false, "UDINT"), "ULInt": integer(8, false, "ULINT"),
	"Real":          real4,
	"LReal":         real8,
	"S5Time":        duration(codec.EncodeS5Time, 1, 5, "S5T", "S5TIME"),
	"Time":          duration(codec.EncodeTime, 0, 5, "T", "TIME"),
	"LTime":         duration(func(d time.Duration) ([]byte, error) { return codec.EncodeLTime(d), nil }, 0, 7, "LT", "LTIME"),
	"Date":          date(codec.EncodeDate, -1, "D", "DATE"),
	"Time_Of_Day":   clock(codec.EncodeTimeOfDay, 3, "TOD", "TIME_OF_DAY"),
	"LTime_Of_Day":  clock(codec.EncodeLTimeOfDay, 9, "LTOD", "LTIME_OF_DAY"),
	"Date_And_Time": date(codec.EncodeDateAndTime, 3, "DT", "DATE_AND_TIME"),
	"LDT":           date(codec.EncodeLDT, 9, "LDT", "DATE_AND_LTIME"),
	"DTL":           date(codec.EncodeDTL, 9, "DTL"),
	"Char": func(r *Reader, _ *project.Type, text string) ([]byte, error) {
		s, err := r.quoted(text, "CHAR", false)
		if err == nil && len(s) != 1 {
			err = ErrForm
		}
		return []byte(s), err
	},
	"WChar": func(r *Reader, _ *project.Type, text string) ([]byte, error) {
		s, err := r.quoted(text, "WCHAR", true)
		c, size := utf8.DecodeRuneInString(s)
		if err == nil && (size == 0 || size != len(s)) {
			err = ErrForm
		}
		if err != nil {
			return nil, err
		}
		return codec.EncodeWChar(c)
	},
	"String": func(r *Reader, t *project.Type, text string) ([]byte, error) {
		s, err := r.quoted(text, "STRING", false)
		if err != nil {
			return nil, err
		}
		return codec.EncodeStringN(s, t.Length)
	},
	"WString": func(r *Reader, t *project.Type, text string) ([]byte, error) {
		s, err := r.quoted(text, "WSTRING", true)
		if err != nil {
			return nil, err
		}
		return codec.EncodeWString(s, t.Length)
	},
}

// prefix takes TYPE# off, for one of the names. ok reports whether it was there.
func prefix(text string, names ...string) (rest string, ok bool) {
	for _, name := range names {
		if len(text) > len(name) && text[len(name)] == '#' && strings.EqualFold(text[:len(name)], name) {
			return text[len(name)+1:], true
		}
	}
	return text, false
}

// digits takes the underscores out of a number. Each has to be between two digits.
func digits(s string) (string, error) {
	if strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
		return "", ErrForm
	}
	return strings.ReplaceAll(s, "_", ""), nil
}

// number reads a whole number: decimal with a sign, or 2#, 8#, 10#, 16#. based is true for
// one with a base other than ten, which has no sign.
func number(s string) (negative bool, n uint64, based bool, err error) {
	base := 10
	if b, rest, ok := strings.Cut(s, "#"); ok {
		switch b {
		case "2", "8", "10", "16":
			base, _ = strconv.Atoi(b)
			s = rest
		default:
			return false, 0, false, ErrForm
		}
	}
	if base == 10 && s != "" && (s[0] == '-' || s[0] == '+') {
		negative, s = s[0] == '-', s[1:]
	}
	if s, err = digits(s); err != nil {
		return false, 0, false, err
	}
	n, err = strconv.ParseUint(s, base, 64)
	switch {
	case errors.Is(err, strconv.ErrRange):
		return false, 0, false, ErrRange
	case err != nil || s[0] == '+':
		return false, 0, false, ErrForm
	}
	return negative && n != 0, n, base != 10, nil
}

// put returns the size lowest bytes of n, the highest first.
func put(n uint64, size int) []byte { return codec.EncodeLWord(n)[8-size:] }

func boolean(_ *Reader, _ *project.Type, text string) ([]byte, error) {
	text, _ = prefix(text, "BOOL")
	switch strings.ToUpper(text) {
	case "TRUE":
		return []byte{1}, nil
	case "FALSE":
		return []byte{0}, nil
	}
	negative, n, _, err := number(text)
	switch {
	case err != nil:
		return nil, err
	case negative || n > 1:
		return nil, ErrRange
	}
	return []byte{byte(n)}, nil
}

// integer reads an integer of size bytes. 16#FF is 255 and is no Int of -1, with one
// exception that Siemens documents: a SInt takes 16#80 to 16#FF and SINT#128 to SINT#255
// as negative numbers.
func integer(size int, signed bool, names ...string) decoder {
	return func(_ *Reader, _ *project.Type, text string) ([]byte, error) {
		text, typed := prefix(text, names...)
		negative, n, based, err := number(text)
		if err != nil {
			return nil, err
		}
		most := uint64(math.MaxUint64) >> (64 - 8*size)
		if signed && (size != 1 || !based && !typed) {
			most >>= 1
		}
		if negative {
			if !signed || n > uint64(1)<<(8*size-1) {
				return nil, ErrRange
			}
			return put(-n, size), nil
		}
		if n > most {
			return nil, ErrRange
		}
		return put(n, size), nil
	}
}

// bits reads a bit string of size bytes: a number, as a signed one too, and for two and
// four bytes also their bytes one by one, B#(1, 2), and for two a BCD number, C#123.
func bits(size int, names ...string) decoder {
	return func(_ *Reader, _ *project.Type, text string) ([]byte, error) {
		text, _ = prefix(text, names...)
		if rest, ok := prefix(text, "B"); ok && size > 1 && strings.HasPrefix(rest, "(") {
			list, ok := strings.CutSuffix(rest[1:], ")")
			parts := strings.Split(list, ",")
			if !ok || len(parts) != size || size > 4 {
				return nil, ErrForm
			}
			var out []byte
			for _, part := range parts {
				negative, n, _, err := number(strings.TrimSpace(part))
				if err != nil {
					return nil, err
				}
				if negative || n > math.MaxUint8 {
					return nil, ErrRange
				}
				out = append(out, byte(n))
			}
			return out, nil
		}
		if rest, ok := prefix(text, "C"); ok && size == 2 {
			n, err := strconv.ParseUint(rest, 16, 64) // the digits are the BCD ones
			if err != nil || strings.Trim(rest, "0123456789") != "" {
				return nil, ErrForm
			}
			if n > 0x999 {
				return nil, ErrRange
			}
			return put(n, size), nil
		}
		negative, n, _, err := number(text)
		if err != nil {
			return nil, err
		}
		if negative {
			if n > uint64(1)<<(8*size-1) {
				return nil, ErrRange
			}
			return put(-n, size), nil
		}
		if n > uint64(math.MaxUint64)>>(64-8*size) {
			return nil, ErrRange
		}
		return put(n, size), nil
	}
}

func real4(_ *Reader, _ *project.Type, text string) ([]byte, error) {
	text, _ = prefix(text, "REAL")
	f, err := float(text, 32)
	return codec.EncodeReal(float32(f)), err
}

func real8(_ *Reader, _ *project.Type, text string) ([]byte, error) {
	text, _ = prefix(text, "LREAL")
	f, err := float(text, 64)
	return codec.EncodeLReal(f), err
}

// float reads 1.0, -2.5e-3 and 7. What strconv takes beside those is refused: names such
// as Inf, and numbers of base sixteen. Siemens gives a smallest number for both types, and
// what is nearer to zero is out of the range.
func float(s string, size int) (float64, error) {
	s, err := digits(s)
	if err != nil || strings.Trim(s, "0123456789+-.eE") != "" {
		return 0, ErrForm
	}
	f, err := strconv.ParseFloat(s, size)
	switch {
	case errors.Is(err, strconv.ErrRange):
		return 0, ErrRange
	case err != nil:
		return 0, ErrForm
	}
	least := 0x1p-126
	if size == 64 {
		least = 0x1p-1022
	}
	mantissa, _, _ := strings.Cut(strings.ToLower(s), "e")
	if math.Abs(f) < least && strings.Trim(mantissa, "+-.0") != "" {
		return 0, ErrRange
	}
	return f, nil
}

// The units of a duration, from the largest one, and how many of each the next larger one
// has.
var units = []struct {
	name string
	size time.Duration
	most uint64
}{
	{"d", 24 * time.Hour, math.MaxUint64}, {"h", time.Hour, 23}, {"m", time.Minute, 59}, {"s", time.Second, 59},
	{"ms", time.Millisecond, 999}, {"us", time.Microsecond, 999}, {"ns", time.Nanosecond, 999},
}

// duration reads T#1D_2H_3M: some of units[from:to], each once and in this order.
// The first one that is there may be as large as the type allows.
func duration(encode func(time.Duration) ([]byte, error), from, to int, names ...string) decoder {
	return func(_ *Reader, _ *project.Type, text string) ([]byte, error) {
		text, ok := prefix(text, names...)
		rest, negative := strings.CutPrefix(strings.ToLower(text), "-")
		if !ok || rest == "" {
			return nil, ErrForm
		}
		var sum uint64
		unit := from
		for first := true; rest != ""; first = false {
			if !first {
				rest = strings.TrimPrefix(rest, "_")
			}
			n := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
			count, err := strconv.ParseUint(rest[:n], 10, 64)
			if n == 0 {
				return nil, ErrForm
			}
			rest = rest[n:]
			name := rest[:len(rest)-len(strings.TrimLeft(rest, "dhmsun"))]
			for unit < to && units[unit].name != name {
				unit++
			}
			if unit == to {
				return nil, ErrForm
			}
			u := units[unit]
			if err != nil || !first && count > u.most || count > (1<<63-sum)/uint64(u.size) {
				return nil, ErrRange
			}
			sum += count * uint64(u.size)
			rest, unit = rest[len(name):], unit+1
		}
		if !negative && sum == 1<<63 {
			return nil, ErrRange
		}
		if negative {
			sum = -sum
		}
		return encode(time.Duration(sum)) //nolint:gosec // within 64 bits, checked above
	}
}

// clock reads TOD#12:34:56.789, with up to so many places after the point.
func clock(encode func(time.Duration) ([]byte, error), places int, names ...string) decoder {
	return func(_ *Reader, _ *project.Type, text string) ([]byte, error) {
		text, ok := prefix(text, names...)
		if !ok {
			return nil, ErrForm
		}
		d, err := timeOfDay(text, places)
		if err != nil {
			return nil, err
		}
		return encode(d)
	}
}

func timeOfDay(text string, places int) (time.Duration, error) {
	text, fraction, point := strings.Cut(text, ".")
	fraction, err := digits(fraction)
	if err != nil || point && fraction == "" || len(fraction) > places || strings.Trim(fraction, "0123456789") != "" {
		return 0, ErrForm
	}
	f, err := fields(text, ":", 24, 60, 60)
	if err != nil {
		return 0, err
	}
	ns, _ := strconv.Atoi((fraction + "000000000")[:9])
	return time.Duration(f[0])*time.Hour + time.Duration(f[1])*time.Minute + time.Duration(f[2])*time.Second + time.Duration(ns), nil
}

// fields reads numbers of up to four digits, each below its limit.
func fields(text, between string, limits ...int) ([]int, error) {
	parts := strings.Split(text, between)
	if len(parts) != len(limits) {
		return nil, ErrForm
	}
	out := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 16)
		if err != nil || len(part) > 4 {
			return nil, ErrForm
		}
		if int(n) >= limits[i] {
			return nil, ErrRange
		}
		out[i] = int(n)
	}
	return out, nil
}

// date reads D#2026-11-30, and with places of zero and more a date and a time after it,
// DT#2026-11-30-12:34:56.789.
func date(encode func(time.Time) ([]byte, error), places int, names ...string) decoder {
	return func(_ *Reader, _ *project.Type, text string) ([]byte, error) {
		text, ok := prefix(text, names...)
		var at time.Duration
		if places >= 0 {
			i := strings.LastIndexByte(text, '-')
			if i < 0 {
				return nil, ErrForm
			}
			d, err := timeOfDay(text[i+1:], places)
			if err != nil {
				return nil, err
			}
			text, at = text[:i], d
		}
		if !ok {
			return nil, ErrForm
		}
		f, err := fields(text, "-", 10000, 13, 32)
		if err != nil {
			return nil, err
		}
		day := time.Date(f[0], time.Month(f[1]), f[2], 0, 0, 0, 0, time.UTC)
		if day.Month() != time.Month(f[1]) || day.Day() != f[2] {
			return nil, ErrRange
		}
		return encode(day.Add(at))
	}
}

var escapes = map[byte]string{'$': "$", '\'': "'", 'L': "\n", 'N': "\r\n", 'P': "\f", 'R': "\r", 'T': "\t"}

// quoted reads 'text', with or without its type before it. After a $ there is a letter of
// escapes, or the number of a character in hex digits: four when wide, and the result is
// UTF-8; otherwise two, and it has the bytes of a STRING.
func (r *Reader) quoted(text, name string, wide bool) (string, error) {
	text, _ = prefix(text, name)
	if len(text) < 2 || text[0] != '\'' || text[len(text)-1] != '\'' || !utf8.ValidString(text) {
		return "", ErrForm
	}
	text = text[1 : len(text)-1]
	hex := 2
	if wide {
		hex = 4
	}
	var b strings.Builder
	for text != "" {
		c, size := utf8.DecodeRuneInString(text)
		switch {
		case c == '\'':
			return "", ErrForm
		case c != '$':
			if err := r.write(&b, c, wide); err != nil {
				return "", err
			}
			text = text[size:]
			continue
		case len(text) == 1: // the $ took the closing quote
			return "", ErrForm
		}
		if len(text) > hex {
			if n, err := strconv.ParseUint(text[1:1+hex], 16, 16); err == nil {
				switch {
				case !wide:
					b.WriteByte(byte(n)) //nolint:gosec // two digits
				case n >= 0xD800 && n < 0xE000:
					return "", ErrRange // half of a character
				default:
					b.WriteRune(rune(n))
				}
				text = text[1+hex:]
				continue
			}
		}
		s, ok := escapes[strings.ToUpper(text[1:2])[0]]
		if !ok {
			return "", ErrForm
		}
		if text = text[2:]; s == "$" && text != "" && strings.Contains("0123456789ABCDEFabcdef", text[:1]) {
			// '$$5' is a dollar and a five by Siemens' page. S7-1200 and S7-1500
			// controllers were reported to hold the character 5 for it.
			return "", fmt.Errorf("%w: what a controller makes of $$ before a hex digit is not clear", ErrForm)
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// write adds a character as it is in a text: in UTF-8 when wide, and otherwise its byte.
func (r *Reader) write(b *strings.Builder, c rune, wide bool) error {
	if wide || c < utf8.RuneSelf {
		b.WriteRune(c)
		return nil
	}
	if r.CodePage != nil {
		if at, ok := r.CodePage(c); ok {
			b.WriteByte(at)
			return nil
		}
	}
	return fmt.Errorf("%w: %q needs the code page of the project", ErrForm, c)
}
