// SPDX-License-Identifier: MIT

package plus

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A structure, a DTL and most arrays are read by their parts, each with an address of
// its own. That is what the public clients do, and what CPUs are reported to answer: no
// good evidence shows how the whole travels.

// maxParts is the most parts that one variable has.
const maxParts = 1 << 12

// maxPartNames bounds the names of them, in octets. A CPU gives the names of the members.
const maxPartNames = 4 << 20

// Structure is the value of a structure: its members, in the order of the program. The
// value of a member has the Go type that the README gives for its data type, and is a
// Structure again for a structure.
type Structure []Field

// Field is a member in a Structure.
type Field struct {
	Name  string
	Value any
}

// Member returns the value of the member with a name as a Result, so that Value takes
// it. Its error matches ErrName when there is none. Parts is not set in it: only the
// Result of the whole structure says how many addresses there were.
//
//	speed, err := plus.Value[float32](axis.Member("speed"))
func (s Structure) Member(name string) Result {
	for _, f := range s {
		if f.Name == name {
			return Result{Value: f.Value}
		}
	}
	return Result{Err: fmt.Errorf("s7commplus: %w: no member %q in the structure", ErrName, name)}
}

// Parts returns the variables that Session.Read reads in place of v, in their order, or
// nil when v is read with one address. Each has a name that Program.Variable takes, and
// can be read by itself: Read gives an outcome for each then, and not one for all.
//
// Their number says what v costs: a request has 20 of them at most.
func (v *Variable) Parts() []*Variable { return slices.Clone(v.parts) }

// Dimensions returns the dimensions of a variable that is a whole array, and nil for
// every other one.
func (v *Variable) Dimensions() []Dimension {
	if s := v.last(); s.isArray() {
		return slices.Clone(s.member.Dimensions)
	}
	return nil
}

// shape says how the values of the parts are put together.
type shape struct {
	typ    reflect.Type // of the value
	dims   []Dimension  // of an array, and nil for everything else
	inner  []*shape     // the members of a structure, or the one of all elements
	names  []string     // of the members
	moment bool         // a DTL: a structure that is given as a time
}

var (
	typeStructure = reflect.TypeFor[Structure]()
	typeTime      = reflect.TypeFor[time.Time]()
	typeString    = reflect.TypeFor[string]()
)

// put returns the value, from those of the parts, which next gives one after the other.
func (s *shape) put(next func() any) (any, error) {
	switch {
	case s.dims != nil:
		all, err := s.array(s.typ, s.dims, next)
		if err != nil {
			return nil, err
		}
		return all.Interface(), nil
	case s.inner == nil:
		return next(), nil
	}
	members := make(Structure, len(s.inner))
	for i, in := range s.inner {
		value, err := in.put(next)
		if err != nil {
			return nil, fmt.Errorf("member %q: %w", s.names[i], err)
		}
		members[i] = Field{s.names[i], value}
	}
	if !s.moment {
		return members, nil
	}
	at, err := moment(members)
	if err != nil {
		return nil, err
	}
	return at, nil
}

func (s *shape) array(typ reflect.Type, dims []Dimension, next func() any) (reflect.Value, error) {
	all := reflect.MakeSlice(typ, int(dims[0].Count), int(dims[0].Count))
	for i := range all.Len() {
		if len(dims) > 1 {
			row, err := s.array(typ.Elem(), dims[1:], next)
			if err != nil {
				return all, err
			}
			all.Index(i).Set(row)
			continue
		}
		value, err := s.inner[0].put(next)
		if err != nil {
			return all, err
		}
		all.Index(i).Set(reflect.ValueOf(value))
	}
	return all, nil
}

// dataTypeDTL is a structure of eight numbers.
const dataTypeDTL DataType = 67

// momentMembers are the members of a DTL, as Siemens documents them for programs.
var momentMembers = []struct {
	name string
	typ  DataType
}{
	{"YEAR", 53}, {"MONTH", 52}, {"DAY", 52}, {"WEEKDAY", 52}, {"HOUR", 52}, {"MINUTE", 52}, {"SECOND", 52}, {"NANOSECOND", 54},
}

// isMoment reports whether t has the members of a DTL.
func isMoment(t *Type) bool {
	return slices.EqualFunc(t.Members, momentMembers, func(m Member, want struct {
		name string
		typ  DataType
	}) bool {
		return m.Name == want.name && m.DataType == want.typ && len(m.Dimensions) == 0 && m.Struct == nil
	})
}

// The first and the last moment of a DTL.
var (
	firstMoment = time.Unix(0, 0).UTC()
	lastMoment  = time.Unix(0, 1<<63-1).UTC()
)

// moment puts a DTL together. The day of the week follows from the date.
func moment(members Structure) (time.Time, error) {
	year, _ := members[0].Value.(uint16)
	nano, _ := members[7].Value.(uint32)
	var n [7]int
	for i := 1; i < len(n); i++ {
		small, _ := members[i].Value.(uint8)
		n[i] = int(small)
	}
	month, day, hour, minute, second := time.Month(n[1]), n[2], n[4], n[5], n[6]
	if nano >= uint32(time.Second) || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, badMoment(members)
	}
	t := time.Date(int(year), month, day, hour, minute, second, int(nano), time.UTC)
	// time.Date makes a day in March of the 30th of February: no day that is not in the
	// month stays in it.
	if t.Month() != month || t.Before(firstMoment) || t.After(lastMoment) {
		return time.Time{}, badMoment(members)
	}
	return t, nil
}

func badMoment(members Structure) error {
	var all []string
	for _, m := range members {
		all = append(all, fmt.Sprint(m.Value))
	}
	return fmt.Errorf("%w: DTL cannot be %s", ErrValue, strings.Join(all, ", "))
}

// expander finds the parts of a variable. It walks the types with one path, and copies
// that for a part only: a CPU can declare much on the way to few values.
type expander struct {
	of    *Variable
	path  []step // the way to what is added now
	name  []byte // the name of that
	names int    // octets of all names
	parts []*Variable
	types map[uint32]int // the structures in it, with the number of their members
	// moments are the positions of the first part of each DTL.
	moments []int
}

// expand gives v its parts. in is the type of what is in it.
func (v *Variable) expand(in *Type) error {
	x := &expander{of: v, path: slices.Clone(v.steps), name: []byte(v.name), types: map[uint32]int{}}
	s, err := x.add(in)
	if err != nil {
		return err
	}
	v.shape, v.parts, v.types, v.moments = s, x.parts, x.types, x.moments
	return nil
}

// add adds the parts of what the path leads to, and returns their shape.
func (x *expander) add(in *Type) (*shape, error) {
	s := x.path[len(x.path)-1]
	switch {
	case s.isArray() && !s.isWhole():
		return x.elements(in)
	case in != nil:
		return x.structure(in)
	}
	f, err := s.form()
	if err != nil {
		return nil, err
	}
	if len(x.parts) == maxParts {
		return nil, errManyParts(maxParts)
	}
	if x.names += len(x.name); x.names > maxPartNames {
		return nil, fmt.Errorf("%w: more than %d octets in the names of the parts", ErrLimit, maxPartNames)
	}
	x.parts = append(x.parts, &Variable{name: string(x.name), block: x.of.block, id: x.of.id, kind: x.of.kind, steps: slices.Clone(x.path), form: f})
	return &shape{typ: f.value}, nil
}

func errManyParts(most int) error {
	return fmt.Errorf("%w: more than %d parts, each with an address; name fewer of them", ErrLimit, most)
}

// elements adds those of an array.
func (x *expander) elements(in *Type) (*shape, error) {
	member, name := x.path[len(x.path)-1].member, len(x.name)
	dims := member.Dimensions
	total := uint64(1)
	index := make([]int64, len(dims))
	for i, d := range dims {
		if index[i] = int64(d.Lower); d.Count == 0 {
			return nil, fmt.Errorf("%w: an array without elements", ErrUnsupported)
		}
		if total *= uint64(d.Count); total > maxParts { // so this does not wrap
			return nil, errManyParts(maxParts)
		}
	}
	array := &shape{dims: dims}
	for range total {
		at := &x.path[len(x.path)-1] // append may have moved it
		n, err := position(*member, index)
		if err != nil {
			return nil, fmt.Errorf("%w: %q %w", ErrLimit, member.Name, err)
		}
		at.index, at.hasIndex = n, true
		for i, n := range index {
			x.name = strconv.AppendInt(append(x.name, "[,"[min(i, 1)]), n, 10)
		}
		x.name = append(x.name, ']')
		inner, err := x.add(in)
		if err != nil {
			return nil, err
		}
		x.name = x.name[:name]
		if array.inner == nil {
			array.inner = []*shape{inner}
		}
		for i := len(index) - 1; i >= 0; i-- {
			if index[i]++; index[i] < int64(dims[i].Lower)+int64(dims[i].Count) {
				break
			}
			index[i] = int64(dims[i].Lower)
		}
	}
	array.typ = array.inner[0].typ
	for range dims {
		array.typ = reflect.SliceOf(array.typ)
	}
	return array, nil
}

// structure adds the members of one.
func (x *expander) structure(in *Type) (*shape, error) {
	if len(in.Members) == 0 {
		return nil, fmt.Errorf("%w: a structure without members", ErrUnsupported)
	}
	if len(x.path) >= maxTypeDepth {
		return nil, fmt.Errorf("%w: more than %d members in each other", ErrLimit, maxTypeDepth)
	}
	if len(in.Members) > maxParts {
		return nil, errManyParts(maxParts)
	}
	s := &shape{typ: typeStructure, names: make([]string, len(in.Members)), inner: make([]*shape, len(in.Members))}
	if x.path[len(x.path)-1].member.DataType == dataTypeDTL {
		if !isMoment(in) {
			return nil, fmt.Errorf("%w: a DTL with other members than a DTL has; name them", ErrUnsupported)
		}
		s.typ, s.moment = typeTime, true
	}
	x.types[in.ID] = len(in.Members)
	first, name := len(x.parts), len(x.name)
	for i, m := range in.Members {
		next, inner, err := in.at(i)
		if err != nil {
			return nil, err // it names the member
		}
		if strings.Contains(m.Name, `"`) { // or the part would have a name that means another one
			return nil, fmt.Errorf("%w: a structure with a member %q: a name with a quotation mark in it cannot be given; name its other members", ErrUnsupported, m.Name)
		}
		s.names[i] = m.Name
		x.path, x.name = append(x.path, next), append(append(x.name, '.'), quoted(m.Name)...)
		if s.inner[i], err = x.add(inner); err != nil {
			return nil, fmt.Errorf("member %q: %w", m.Name, err)
		}
		x.path, x.name = x.path[:len(x.path)-1], x.name[:name]
	}
	if s.moment {
		x.moments = append(x.moments, first)
	}
	return s, nil
}

// quoted returns a name as Program.Variable takes it.
func quoted(name string) string {
	if strings.ContainsAny(name, `.[`) {
		return `"` + name + `"`
	}
	return name
}

// byElements returns an array that is read with one address as one that is read by its
// elements. These have no names: a CPU gives the names of the members, and there may be
// many such arrays in one Read. partName has them.
func (v *Variable) byElements(most int) (*Variable, error) {
	element := v.last()
	dims := element.member.Dimensions
	if dims[0].Count == 0 {
		return nil, fmt.Errorf("%w: an array without elements", ErrUnsupported)
	}
	if most = min(most, maxParts); uint64(dims[0].Count) > uint64(most) {
		return nil, errManyParts(most)
	}
	element.hasIndex = true
	f, err := element.form()
	if err != nil {
		return nil, err
	}
	parts := make([]*Variable, dims[0].Count)
	for i := range parts {
		element.index = uint32(i)
		steps := slices.Clone(v.steps)
		steps[len(steps)-1] = element
		parts[i] = &Variable{block: v.block, id: v.id, kind: v.kind, steps: steps, form: f}
	}
	return &Variable{name: v.name, parts: parts, shape: &shape{typ: reflect.SliceOf(f.value), dims: dims, inner: []*shape{{typ: f.value}}}}, nil
}

// partName returns the name of a part, also of one that byElements made.
func (v *Variable) partName(i int) string {
	if name := v.parts[i].name; name != "" {
		return name
	}
	return fmt.Sprintf("%s[%d]", v.name, int64(v.shape.dims[0].Lower)+int64(i))
}

// together puts the results of the parts of v into one. A part that was asked for by its
// elements counts as these.
func (v *Variable) together(parts []Result) Result {
	var r Result
	var missing []error
	for i, p := range parts {
		r.Parts += max(1, p.Parts)
		if p.Err != nil {
			missing = append(missing, &missingPart{v, i, p.Err})
		}
	}
	if missing != nil {
		r.Err = &missingParts{missing, len(parts)}
		return r
	}
	i := 0
	r.Value, r.Err = v.shape.put(func() any { i++; return parts[i-1].Value })
	return r
}

// missingParts is the error of a variable that lacks the values of some parts. All of
// them are found in it, and its text has the first.
type missingParts struct {
	errs []error
	of   int
}

func (e *missingParts) Error() string {
	return fmt.Sprintf("%d of %d parts have no value, the first: %v", len(e.errs), e.of, e.errs[0])
}

func (e *missingParts) Unwrap() []error { return e.errs }

// missingPart is the error of one part. Its text is made when it is asked for, so that
// the name is not there once more for each part of a large variable.
type missingPart struct {
	of  *Variable
	at  int
	err error
}

func (e *missingPart) Error() string { return fmt.Sprintf("%q: %v", e.of.partName(e.at), e.err) }

func (e *missingPart) Unwrap() error { return e.err }
