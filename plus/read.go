// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// Limits of one Read, and of one request in it.
const (
	maxReadVariables = 1 << 14
	maxReadOctets    = 16 << 20 // of all values together, in the results
	// maxValueOctets bounds one value, and what is asked for with one request.
	maxValueOctets = 1 << 20

	// A CPU 1215C refuses a request for more than 50 values, says
	// s7commplus-python. S7CommPlusDriver takes 20 until the CPU has told its
	// limit.
	maxRequestVariables = 20
	// s7commplus-python keeps requests at 900 octets: the CPU simulator that it
	// saw closed the connection at about 1060.
	maxRequestOctets = 900
)

// Variable is something in a Program that Session.Read can read. Program.Variable
// makes it. It does not change and does not belong to a session: use it as often
// as you like, from any goroutine and in another session too.
type Variable struct {
	name  string
	block string // its name, or that of the area
	id    uint32 // of the block or the area
	kind  uint32 // the type of it
	steps []step // none in a Variable that Program.Variable did not make
	form  form   // without parts only

	parts []*Variable    // what is read in place of it, or nil for one address
	shape *shape         // with parts only
	types map[uint32]int // the structures in it, with the number of their members
	// moments are the positions in parts of the first number of each DTL. A part does
	// not know that it is one: it can be read by itself.
	moments []int
}

// step is a member on the way to a variable.
type step struct {
	member   *Member // without Struct and Err. It is shared by variables, and not changed
	kind     uint32  // of Struct, or 0
	index    uint32  // the position of the element, counted from 0
	hasIndex bool
}

// Name returns the name that was given to Program.Variable.
func (v *Variable) Name() string { return v.name }

// DataType returns the type of the variable, or of its elements when it is an
// array.
func (v *Variable) DataType() DataType { return v.last().member.DataType }

// Array returns the dimension of a variable that is a whole array, and the first one
// when it has more. See Dimensions.
func (v *Variable) Array() (d Dimension, ok bool) {
	if s := v.last(); s.isArray() {
		return s.member.Dimensions[0], true
	}
	return Dimension{}, false
}

func (v *Variable) last() step {
	if len(v.steps) == 0 {
		return step{member: &Member{}}
	}
	return v.steps[len(v.steps)-1]
}

func (v *Variable) address() wire.Address {
	a := wire.Address{Block: v.id}
	for i, s := range v.steps {
		a.Path = append(a.Path, s.member.ID)
		if s.hasIndex {
			a.Path = append(a.Path, s.index)
			if i < len(v.steps)-1 {
				a.Path = append(a.Path, 1)
			}
		}
	}
	return a
}

// isTag reports whether v is in one of the areas.
func (v *Variable) isTag() bool { return v.id>>16 == 0 }

// Variable returns the variable with a name: that of a data block or an area, and
// those of the members, with points between them, and the indices of an element as
// the program has them:
//
//	Motor.speed
//	Motor.axis[2].position
//	Motor.matrix[1,-2]
//	"Data block.1"."a member"
//	bit memory.alarm
//
// The areas have the names in Program.Areas: inputs, outputs and bit memory. The tags
// of the PLC tag tables are their members. When a data block has the
// name of an area, the name means the data block, and the tags of that area cannot be
// given.
//
// A name with a point or an opening bracket in it has to be in quotation marks,
// and every other one may be. One with a quotation mark in it cannot be given. The
// names are compared as they are, with upper and lower case.
//
// The error matches ErrName when there is no such variable, ErrUnsupported when
// this package does not read it, ErrLimit when it is too large, or the Err of
// the block or the member when Browse did not understand it.
//
// With one address are read: every single value of the data types in the README,
// elements of arrays of them included, and whole arrays of one dimension when their
// elements have a fixed width of up to four octets and are no Bool.
//
// Every other array, a structure, a user-defined type and a DTL have no such address
// that a CPU is known to answer. They are read by their parts, and the value is put
// together from these. The parts are not of one moment: a DTL that is read while it
// changes may be a time that never was. It takes a request for each 20 parts, or more
// when the addresses are long. Variable.Parts has them, and there are 4,096 at most.
//
// Not read are data blocks and areas as a whole, pointers and the like, and a structure
// that has such a member, one with an Err, or one with a quotation mark in its name:
// name its other members. Nor are counters
// and timers: nothing says how their values travel.
func (p *Program) Variable(name string) (*Variable, error) {
	v, err := p.variable(name)
	if err != nil {
		return nil, fmt.Errorf("s7commplus: %q: %w", name, err)
	}
	return v, nil
}

func (p *Program) variable(name string) (*Variable, error) {
	parts, err := parseName(name)
	if err != nil {
		return nil, err
	}
	in, v, err := p.root(parts[0].name)
	if err != nil {
		return nil, err
	}
	what := "a data block"
	if v.isTag() {
		what = "an area"
	}
	if parts[0].index != nil {
		return nil, fmt.Errorf("%w: %s has no elements", ErrName, what)
	}
	if len(parts) == 1 {
		return nil, fmt.Errorf("%w: %s as a whole; name its members", ErrUnsupported, what)
	}
	if len(parts) > maxTypeDepth+1 {
		return nil, fmt.Errorf("%w: more than %d members in each other", ErrLimit, maxTypeDepth)
	}
	v.name = name
	for i, part := range parts[1:] {
		if in == nil {
			return nil, fmt.Errorf("%w: %q has no members", ErrName, parts[i].name)
		}
		if i > 0 && v.last().isArray() {
			return nil, fmt.Errorf("%w: %q is an array: say which element", ErrName, parts[i].name)
		}
		var s step
		if s, in, err = in.step(part); err != nil {
			return nil, err
		}
		v.steps = append(v.steps, s)
	}
	if s := v.last(); in == nil && (!s.isArray() || s.isWhole()) {
		v.form, err = s.form()
	} else {
		err = v.expand(in)
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}

// root returns the type of the one data block or else of the area with a name, and a
// Variable that has nothing but where that is.
func (p *Program) root(name string) (*Type, *Variable, error) {
	var found *Block
	for i := range p.Blocks {
		if b := &p.Blocks[i]; b.Name == name && b.ID>>16 == dataBlocks {
			if found != nil {
				return nil, nil, fmt.Errorf("%w: more than one data block %q", ErrName, name)
			}
			found = b
		}
	}
	switch {
	case found != nil && found.Err != nil:
		return nil, nil, found.Err
	case found != nil && found.Type != nil:
		return found.Type, &Variable{block: found.Name, id: found.ID, kind: found.Type.ID}, nil
	}
	for _, a := range p.Areas {
		if a.Name != name {
			continue
		}
		switch {
		case a.ID == areaCounters || a.ID == areaTimers:
			return nil, nil, fmt.Errorf("%w: a tag of the %s: no source says how its value travels", ErrUnsupported, a.Name)
		case a.Err != nil:
			return nil, nil, a.Err
		case a.Type != nil:
			return a.Type, &Variable{block: a.Name, id: a.ID, kind: a.Type.ID}, nil
		}
	}
	return nil, nil, fmt.Errorf("%w: the CPU listed no data block and no area %q", ErrName, name)
}

// step returns the member of t that part names, and the type of what is in it.
func (t *Type) step(part namePart) (step, *Type, error) {
	i := slices.IndexFunc(t.Members, func(m Member) bool { return m.Name == part.name })
	if i < 0 {
		return step{}, nil, fmt.Errorf("%w: no member %q", ErrName, part.name)
	}
	s, in, err := t.at(i)
	if err != nil {
		return step{}, nil, err
	}
	if part.index != nil {
		index, err := position(*s.member, part.index)
		if err != nil {
			return step{}, nil, fmt.Errorf("%w: %q %w", ErrName, part.name, err)
		}
		s.index, s.hasIndex = index, true
	}
	return s, in, nil
}

// at returns the member of t at a position, and the type of what is in it.
func (t *Type) at(i int) (step, *Type, error) {
	m := t.Members[i]
	if m.Err != nil {
		return step{}, nil, fmt.Errorf("member %q: %w", m.Name, m.Err)
	}
	in, s := m.Struct, step{member: &m}
	m.Struct, m.Dimensions = nil, slices.Clone(m.Dimensions)
	if in != nil {
		s.kind = in.ID
	}
	return s, in, nil
}

// isArray reports whether s is an array, and not one of its elements.
func (s step) isArray() bool { return len(s.member.Dimensions) > 0 && !s.hasIndex }

// isWhole reports whether s is an array that is asked for with one address.
func (s step) isWhole() bool {
	return s.isArray() && len(s.member.Dimensions) == 1 && s.kind == 0 && kinds[s.member.DataType].array != nil
}

// isBool reports whether t is one of the two types of Bool.
func isBool(t DataType) bool { return t == 1 || t == 40 }

// position returns the number of an element of m. The elements are counted
// from 0, those of the last dimension first. In an array of Bool of more than
// one dimension, the last one is filled up to a multiple of eight.
func position(m Member, index []int64) (uint32, error) {
	if len(index) != len(m.Dimensions) {
		return 0, fmt.Errorf("has %d dimensions, and not %d", len(m.Dimensions), len(index))
	}
	n := uint64(0)
	for i, d := range m.Dimensions {
		at := index[i] - int64(d.Lower)
		if at < 0 || at >= int64(d.Count) {
			return 0, fmt.Errorf("has the elements %d to %d in dimension %d, and not %d", d.Lower, int64(d.Lower)+int64(d.Count)-1, i+1, index[i])
		}
		row := uint64(d.Count)
		if i == len(m.Dimensions)-1 && isBool(m.DataType) {
			row = (row + 7) / 8 * 8
		}
		// Both numbers have 32 bits, so this does not wrap.
		if n = n*row + uint64(at); n > math.MaxUint32 {
			return 0, fmt.Errorf("has an element with a number over 32 bits")
		}
	}
	return uint32(n), nil
}

// form returns how the value of the last step comes, which has one address.
func (s step) form() (form, error) {
	m := s.member
	if !s.isArray() {
		f, ok := formOf(m.DataType, m.Length)
		if !ok {
			return form{}, fmt.Errorf("%w: a value of type %s", ErrUnsupported, m.DataType)
		}
		return f, nil
	}
	count := m.Dimensions[0].Count
	if count > maxValueOctets {
		return form{}, fmt.Errorf("%w: an array of %d elements; the most is %d octets", ErrLimit, count, maxValueOctets)
	}
	f, _ := arrayFormOf(m.DataType, int(count))
	if f.size > maxValueOctets {
		return form{}, fmt.Errorf("%w: an array of %d octets; the most is %d", ErrLimit, f.size, maxValueOctets)
	}
	return f, nil
}

// namePart is one name in the name of a variable, with the indices behind it.
type namePart struct {
	name  string
	index []int64
}

// parseName takes the name of a variable apart.
func parseName(s string) (parts []namePart, err error) {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrName, what) }
	for {
		var p namePart
		if quoted, ok := strings.CutPrefix(s, `"`); ok {
			if p.name, s, ok = strings.Cut(quoted, `"`); !ok {
				return nil, bad("a quotation mark without a second one")
			}
		} else {
			end := strings.IndexAny(s, `.["`)
			if end < 0 {
				end = len(s)
			}
			p.name, s = s[:end], s[end:]
		}
		if p.name == "" {
			return nil, bad("an empty name in it")
		}
		if list, ok := strings.CutPrefix(s, "["); ok {
			if list, s, ok = strings.Cut(list, "]"); !ok {
				return nil, bad("a bracket that is not closed")
			}
			for text := range strings.SplitSeq(list, ",") {
				n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 32)
				if err != nil {
					return nil, bad(fmt.Sprintf("the index %q", text))
				}
				p.index = append(p.index, n)
			}
		}
		parts = append(parts, p)
		if s == "" {
			return parts, nil
		}
		var ok bool
		if s, ok = strings.CutPrefix(s, "."); !ok {
			return nil, bad(fmt.Sprintf("%q in place of a point", s))
		}
	}
}

// Result is the outcome for one variable: a value, or the reason why there is none.
type Result struct {
	// Value has the Go type that the README gives for the data type: a bool, a
	// number, a string, a time.Duration or a time.Time, or a slice of one of
	// them for an array, or a Structure. It is nil when Err is not. See also Value.
	Value any
	// Err is a RefusedError when the CPU refused this variable, or matches
	// ErrValue, ErrStale, ErrProtocol or ErrLimit. When some parts of a variable have
	// no value, it has the error of each of them.
	Err error
	// Parts is 0 when the value was asked for with one address. Otherwise it is the
	// number of addresses, and the value is put together from so many parts, which are
	// not of one moment. That is known before for a variable with Variable.Parts. It is
	// also so for an array that the CPU refused as a whole: then Read asked for its
	// elements, and they are counted, also when the array is in a structure.
	Parts int
}

// Value returns the value of a Result as a T, its error, or an error that
// matches ErrValue when it has another type. Nothing is converted:
//
//	speed, err := plus.Value[float32](results[0])
func Value[T any](r Result) (T, error) {
	if r.Err != nil {
		var zero T
		return zero, r.Err
	}
	v, ok := r.Value.(T)
	if !ok {
		return v, fmt.Errorf("s7commplus: %w: it is a %T, and not a %T", ErrValue, r.Value, v)
	}
	return v, nil
}

// Read reads the values of variables. It returns a Result for each, in their
// order: what the CPU refuses, and what is not understood, has an error there
// and does not keep the others from being read.
//
// The values are not of one moment. A request has 20 variables at most, and
// more take several requests, one after the other. Even the values of one
// request need not be of one moment: a source says that a CPU works on it for
// more than one cycle. When a request is refused as a whole, or its reply cannot
// be read, Read asks for each of its variables by itself.
//
// The value of a variable with Variable.Parts is put together from them. When one of
// them has no value, the variable has none, and its error has that of each part: read
// the parts themselves to get an outcome for each. A structure that has more or fewer
// members than Browse found gives ErrStale.
//
// A CPU may refuse an array as a whole, and the one public server that has arrays of its
// own does. Read then asks for its elements in the same call, once, and Result.Parts
// says so. When no value of the call is good, it asks for the access level before, and at
// AccessNone the refusal stands. A good value shows that the CPU gives some: then the
// level is not asked for, and the elements are. The refusal also stands when there are
// more elements than the limits allow. The next call asks for the whole again: name the
// elements to save that.
//
// After the values, Read asks the CPU for the names and types of these
// variables again, and compares them with what Browse found. That takes one
// more request for each data block, one for the types of up to 20 of them, and one for
// each type on the way. An area has a type and nothing else that could be another one,
// so it takes one. A value whose
// description is not the same any more, is not there or is not understood, is
// dropped, with ErrStale. A CPU that refuses one block or one type is asked for all of
// them in one reply, as Browse does: once in a call for each of the two, and then by its
// id for what is not in it.
//
// This is a best-effort consistency check, and no atomic guarantee that the
// program is the same. Read may give the value of another member, with no error,
// when the program is changed after Browse and changed back before the CPU has
// answered the last request of the comparison on the way to the variable, even
// if the comparison has begun; and when the CPU describes another program than
// the one that it runs. The README has the details.
//
// Read itself fails, with no results, when ctx or the session ends, and with
// ErrLimit when there is too much to read.
//
// When no value is good and the CPU refused at least one variable, Read asks for the
// access level. At AccessNone the error of each refused variable matches
// ErrAuthenticationRequired beside the RefusedError. The others keep theirs, such as
// ErrStale and ErrValue. When the CPU gave no value at all, not even one that was
// dropped, Read returns ErrAuthenticationRequired with the first refusal too. When ctx
// or the session ends while Read asks for the level, it returns that with the first
// refusal. In both cases the results come with the error. At any other level, known or
// not, each variable has its own error only, and Session.Access may help to understand
// them.
//
// When ctx ends, Read does what is written for Browse.
func (s *Session) Read(ctx context.Context, variables ...*Variable) ([]Result, error) {
	r := newReader(s, variables)
	parts, err := r.read(ctx)
	if err != nil {
		err = s.failed(ctx, "read", err)
	}
	if parts == nil {
		return nil, err
	}
	results := make([]Result, len(variables))
	for i, v := range variables {
		n := partsOf(v)
		results[i] = r.whole(v, parts[:n])
		parts = parts[n:]
	}
	return results, err
}

// partsOf returns how many addresses v has.
func partsOf(v *Variable) int {
	if v == nil || v.parts == nil {
		return 1
	}
	return len(v.parts)
}

// reader is one Read. It knows variables with one address only: one with parts is
// there as its parts.
type reader struct {
	*browser
	variables []*Variable
	results   []Result
	blocks    map[uint32]*blockNow
	members   map[*browsed]map[string]int
	moments   map[int]bool // the positions of the first number of a DTL, with the others behind it
}

// whole puts the results of the parts of v into one. A structure that has another
// number of members now has one that is not in the value, so it is another one.
func (r *reader) whole(v *Variable, parts []Result) Result {
	if v == nil || v.parts == nil {
		return parts[0]
	}
	got := v.together(parts)
	if got.Err != nil {
		return got
	}
	for id, n := range v.types {
		if now := len(r.types[id].result.Members); now != n {
			return Result{Parts: got.Parts, Err: changed("a structure has %d members, and not %d", now, n)}
		}
	}
	return got
}

// blockNow is what the CPU says about a data block after its values were read.
type blockNow struct {
	name string
	kind uint32
	err  error
}

func newReader(s *Session, variables []*Variable) *reader {
	r := &reader{browser: newBrowser(s), blocks: map[uint32]*blockNow{}, members: map[*browsed]map[string]int{}, moments: map[int]bool{}}
	for _, v := range variables {
		if len(r.variables) > maxReadVariables {
			break // batches refuses them
		}
		if v == nil || v.parts == nil {
			r.variables = append(r.variables, v)
			continue
		}
		for _, at := range v.moments {
			r.moments[len(r.variables)+at] = true
		}
		r.variables = append(r.variables, v.parts...)
	}
	r.results = make([]Result, len(r.variables))
	return r
}

func (r *reader) read(ctx context.Context) ([]Result, error) {
	batches, err := r.batches()
	if err != nil {
		return nil, err
	}
	if err := r.allValues(ctx, batches); err != nil {
		return nil, err
	}
	refused, err := r.elements(ctx)
	if err != nil {
		if ended := (*endedError)(nil); errors.As(err, &ended) {
			return r.results, err
		}
		return nil, err
	}
	if err := r.describeBlocks(ctx); err != nil {
		return nil, err
	}
	for i := range r.results {
		if r.results[i].Err != nil {
			continue
		}
		switch err := r.confirm(ctx, r.variables[i]); {
		case err == nil:
		case errors.Is(err, ErrStale):
			r.results[i] = Result{Err: err}
		case r.goesOn(err): // the CPU refused the description, or it cannot be read
			r.results[i] = Result{Err: fmt.Errorf("%w: %w", ErrStale, err)}
		default:
			return nil, err
		}
	}
	r.replace(refused)
	return r.results, r.askLogin(ctx)
}

func (r *reader) allValues(ctx context.Context, batches [][]int) error {
	for _, batch := range batches {
		if err := r.values(ctx, batch); err != nil {
			return err
		}
	}
	return nil
}

// refusedArray is an array that the CPU refused as a whole.
type refusedArray struct {
	at    int // its position, and the one of its first element
	first int
	array *Variable // with the elements as its parts
}

// elements asks for the elements of every array that the CPU refused as a whole, and
// puts them behind the variables. It does so once, in this Read only. When nothing is
// good it asks for the level before: at AccessNone the refusal is the answer.
func (r *reader) elements(ctx context.Context) (all []refusedArray, err error) {
	asked := len(r.variables)
	good := slices.ContainsFunc(r.results, func(r Result) bool { return r.Err == nil })
	var why error // the first refusal
	for i := range asked {
		v, refusal := r.variables[i], r.results[i].Err
		if v == nil || !v.last().isWhole() || !isRefusal(refusal) {
			continue
		}
		if !good {
			if needed, err := r.needsLogin(ctx, refusal); err != nil || needed {
				return nil, err
			}
		}
		array, err := v.byElements(maxReadVariables - len(r.variables))
		if err != nil {
			r.results[i].Err = fmt.Errorf("%w; its elements are not asked for: %v", refusal, err)
			continue
		}
		if why == nil {
			why = refusal
		}
		all = append(all, refusedArray{i, len(r.variables), array})
		r.variables = append(r.variables, array.parts...)
	}
	if all == nil {
		return nil, nil
	}
	r.s.log.Debug("s7commplus: whole arrays refused, asking for their elements", "arrays", len(all), "elements", len(r.variables)-asked, "refusal", why)
	r.results = append(r.results, make([]Result, len(r.variables)-asked)...)
	batches, err := r.batch(asked)
	if err != nil {
		return nil, err
	}
	return all, r.allValues(ctx, batches)
}

// replace puts the elements of each refused array in its place. When one of them has no
// value, the refusal of the whole stays beside that.
func (r *reader) replace(all []refusedArray) {
	for _, a := range all {
		refusal := r.results[a.at].Err
		got := a.array.together(r.results[a.first : a.first+len(a.array.parts)])
		if got.Err != nil {
			got.Err = fmt.Errorf("%w; and by its elements: %w", refusal, got.Err)
		}
		r.results[a.at] = got
	}
	if all != nil {
		first := all[0].first
		r.variables, r.results = r.variables[:first], r.results[:first]
	}
}

// batches returns what goes in each request, as positions of the variables.
func (r *reader) batches() ([][]int, error) {
	if len(r.variables) > maxReadVariables {
		return nil, fmt.Errorf("%w of %d variables", errTooMuch, maxReadVariables)
	}
	return r.batch(0)
}

// batch is batches for the variables from first on.
func (r *reader) batch(first int) (all [][]int, err error) {
	total, request, answer := 0, 0, 0
	for i := first; i < len(r.variables); i++ {
		v := r.variables[i]
		if v == nil || len(v.steps) == 0 {
			r.results[i].Err = fmt.Errorf("%w: a Variable that Program.Variable did not make", ErrName)
			continue
		}
		if total += v.form.kept; total > maxReadOctets {
			return nil, fmt.Errorf("%w of %d octets", errTooMuch, maxReadOctets)
		}
		size := v.address().Size()
		if len(all) == 0 || len(all[len(all)-1]) == maxRequestVariables ||
			request+size > maxRequestOctets || answer+v.form.size > maxValueOctets || r.divides(i, len(all[len(all)-1]), request) {
			all, request, answer = append(all, nil), wire.ReadOverhead, 0
		}
		last := &all[len(all)-1]
		*last, request, answer = append(*last, i), request+size, answer+v.form.size
	}
	return all, nil
}

// divides reports whether the eight numbers of a DTL that begins at i would be in two
// requests, when they are put in one that has other variables and octets, and would fit
// into one of their own. So they are asked for at once.
func (r *reader) divides(i, others, octets int) bool {
	if !r.moments[i] {
		return false
	}
	run, size := len(momentMembers), 0
	for _, v := range r.variables[i : i+run] {
		size += v.address().Size()
	}
	return wire.ReadOverhead+size <= maxRequestOctets && (others+run > maxRequestVariables || octets+size > maxRequestOctets)
}

// values reads the values of one request. When it is refused as a whole, or
// its reply cannot be read, each variable is asked for by itself, so that the
// one that is the reason does not take the others with it.
func (r *reader) values(ctx context.Context, batch []int) error {
	addresses := make([]wire.Address, len(batch))
	for k, i := range batch {
		addresses[k] = r.variables[i].address()
	}
	items, err := r.items(ctx, addresses)
	if err != nil {
		if !r.goesOn(err) {
			return err
		}
		if len(batch) == 1 {
			r.results[batch[0]].Err = err
			return nil
		}
		for i := range batch {
			if err := r.values(ctx, batch[i:i+1]); err != nil {
				return err
			}
		}
		return nil
	}
	for k, i := range batch {
		v, item, result := r.variables[i], items[k], &r.results[i]
		switch {
		case !item.Answered:
			result.Err = fmt.Errorf("%w: neither a value nor an error", ErrProtocol)
		case item.Refused != 0:
			result.Err = refusedItem(item.Refused)
		default:
			result.Value, result.Err = v.form.decode(v.DataType(), item.Value)
		}
	}
	return nil
}

func (r *reader) items(ctx context.Context, addresses []wire.Address) ([]wire.Item, error) {
	payload, value, err := r.send(ctx, wire.FuncGetMultiVariables, func(seq uint16, session, integrity uint32) []byte {
		return wire.ReadValues(seq, session, integrity, addresses...)
	})
	if err != nil {
		return nil, err
	}
	items, err := wire.DecodeValues(payload, len(addresses))
	if err != nil {
		return nil, readError(err)
	}
	if value != 0 && !slices.ContainsFunc(items, func(i wire.Item) bool { return i.Refused != 0 }) {
		return nil, refusedItem(value) // and nothing says which one is meant
	}
	return items, nil
}

// refusedItem is the error for something that was asked for with others.
func refusedItem(value wire.ReturnValue) error {
	return &RefusedError{Request: wire.FuncGetMultiVariables.String(), Return: uint64(value)}
}

// confirm asks the CPU for the types on the way to v, as far as they were not asked
// for yet. It returns nil when v is described as in the Program that it is from.
func (r *reader) confirm(ctx context.Context, v *Variable) error {
	block := r.blocks[v.id]
	switch {
	case block.err != nil:
		return block.err
	case block.name != v.block:
		return changed("the data block has the name %q, and not %q", block.name, v.block)
	case block.kind != v.kind:
		return changed("the data block has the type 0x%08X, and not 0x%08X", block.kind, v.kind)
	}
	kind := v.kind
	for _, s := range v.steps {
		now, err := r.step(ctx, kind, s.member.Name)
		if err != nil {
			return err
		}
		if !s.same(now) {
			return changed("the member %q is another one", s.member.Name)
		}
		kind = s.kind
	}
	return nil
}

// changed is the error of confirm for a description that differs.
func changed(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrStale, fmt.Sprintf(format, args...))
}

// describeBlocks asks the CPU for the names of the data blocks that have a good value,
// one after the other, and then for the ids of their types, many in one request. What
// concerns one block only is in its err; the error of describeBlocks ends Read.
func (r *reader) describeBlocks(ctx context.Context) error {
	var named []uint32
	for i, v := range r.variables {
		if r.results[i].Err != nil || r.blocks[v.id] != nil {
			continue
		}
		block := &blockNow{name: v.block, kind: v.kind} // those of an area are always the same
		r.blocks[v.id] = block
		if v.isTag() {
			continue
		}
		o, problem, err := r.one(ctx, ofBlocks, v.id)
		if err != nil {
			return err
		}
		if block.name, block.err = o.Name, problem; problem == nil {
			named = append(named, v.id)
		}
	}
	for some := range slices.Chunk(named, maxRequestVariables) {
		if err := r.kindsOf(ctx, some); err != nil {
			return err
		}
	}
	return nil
}

// kindsOf asks for the types of some data blocks. When they are refused together, or the
// reply cannot be read, each is asked for by itself, as values does.
func (r *reader) kindsOf(ctx context.Context, ids []uint32) error {
	var items []wire.Item
	if len(ids) > 1 {
		addresses := make([]wire.Address, len(ids))
		for i, id := range ids {
			addresses[i] = wire.TypeIDAddress(id)
		}
		var err error
		if items, err = r.items(ctx, addresses); err != nil && !r.goesOn(err) {
			return err
		}
	}
	for i, id := range ids {
		block := r.blocks[id]
		if items != nil {
			block.kind, block.err = typeIDOf(items[i].TypeID())
		} else if block.kind, block.err = r.typeOf(ctx, id); block.err != nil && !r.goesOn(block.err) {
			return block.err
		}
	}
	return nil
}

// step returns the member of a type with a name.
func (r *reader) step(ctx context.Context, kind uint32, name string) (step, error) {
	r.want(kind)
	t := r.types[kind]
	if t.result == nil && t.err == nil {
		if err := r.fetch(ctx, kind); err != nil {
			return step{}, err
		}
	}
	if t.err != nil {
		return step{}, t.err
	}
	names := r.members[t]
	if names == nil {
		names = make(map[string]int, len(t.result.Members))
		for i, m := range t.result.Members {
			names[m.Name] = i // of two with one name, both have an Err
		}
		r.members[t] = names
	}
	i, ok := names[name]
	if !ok {
		return step{}, changed("no member %q", name)
	}
	s := step{member: &t.result.Members[i]}
	if k, ok := slices.BinarySearchFunc(t.inner, i, func(in innerType, i int) int { return in.member - i }); ok {
		s.kind = t.inner[k].id
	}
	return s, s.member.Err
}

// same reports whether now describes the member as s does. The settings are
// not compared: they change nothing about where the value is and what it is.
func (s step) same(now step) bool {
	a, b := s.member, now.member
	return a.ID == b.ID && a.DataType == b.DataType && a.Length == b.Length && slices.Equal(a.Dimensions, b.Dimensions) && s.kind == now.kind
}
