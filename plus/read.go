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
	form  form
}

// step is a member on the way to a variable.
type step struct {
	member   Member // without Struct and Err
	kind     uint32 // of Struct, or 0
	index    uint32 // the position of the element, counted from 0
	hasIndex bool
}

// Name returns the name that was given to Program.Variable.
func (v *Variable) Name() string { return v.name }

// DataType returns the type of the variable, or of its elements when it is an
// array.
func (v *Variable) DataType() DataType { return v.last().member.DataType }

// Array returns the dimension of a variable that is a whole array.
func (v *Variable) Array() (d Dimension, ok bool) {
	if s := v.last(); s.isArray() {
		return s.member.Dimensions[0], true
	}
	return Dimension{}, false
}

func (v *Variable) last() step {
	if len(v.steps) == 0 {
		return step{}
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
// name of an area, the name means the data block.
//
// A name with a point or an opening bracket in it has to be in quotation marks,
// and every other one may be. One with a quotation mark in it cannot be given. The
// names are compared as they are, with upper and lower case.
//
// The error matches ErrName when there is no such variable, ErrUnsupported when
// this package does not read it, ErrLimit when it is too large, or the Err of
// the block or the member when Browse did not understand it.
//
// These are read: every single value of the data types in the README, elements
// of arrays of them included, and whole arrays of one dimension when their
// elements have a fixed width of up to four octets and are no Bool. A CPU may refuse
// such an array as a whole, and the one public server that has arrays of its own does.
// Then name its elements. Not read are data blocks, areas, structures, DTL and arrays
// of texts as a whole: name their members and elements. Nor are counters and timers:
// nothing says how their values travel.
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
	if in != nil {
		return nil, fmt.Errorf("%w: a structure as a whole; name its members", ErrUnsupported)
	}
	if v.form, err = v.last().form(); err != nil {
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
	m := t.Members[i]
	if m.Err != nil {
		return step{}, nil, fmt.Errorf("member %q: %w", part.name, m.Err)
	}
	in, s := m.Struct, step{member: m}
	s.member.Struct, s.member.Dimensions = nil, slices.Clone(m.Dimensions)
	if in != nil {
		s.kind = in.ID
	}
	if part.index != nil {
		index, err := position(m, part.index)
		if err != nil {
			return step{}, nil, fmt.Errorf("%w: %q %w", ErrName, part.name, err)
		}
		s.index, s.hasIndex = index, true
	}
	return s, in, nil
}

// isArray reports whether s is an array, and not one of its elements.
func (s step) isArray() bool { return len(s.member.Dimensions) > 0 && !s.hasIndex }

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

// form returns how the value of the last step comes.
func (s step) form() (form, error) {
	m := s.member
	if !s.isArray() {
		f, ok := formOf(m.DataType, m.Length)
		if !ok {
			return form{}, fmt.Errorf("%w: a value of type %s", ErrUnsupported, m.DataType)
		}
		return f, nil
	}
	if len(m.Dimensions) > 1 {
		return form{}, fmt.Errorf("%w: an array of %d dimensions as a whole; name its elements", ErrUnsupported, len(m.Dimensions))
	}
	count := m.Dimensions[0].Count
	if count > maxValueOctets {
		return form{}, fmt.Errorf("%w: an array of %d elements; the most is %d octets", ErrLimit, count, maxValueOctets)
	}
	f, ok := arrayFormOf(m.DataType, int(count))
	if !ok {
		return form{}, fmt.Errorf("%w: an array of %s as a whole; name its elements", ErrUnsupported, m.DataType)
	}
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
	// them for an array. It is nil when Err is not. See also Value.
	Value any
	// Err is a RefusedError when the CPU refused this variable, or matches
	// ErrValue, ErrStale, ErrProtocol or ErrLimit.
	Err error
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
// After the values, Read asks the CPU for the names and types of these
// variables again, and compares them with what Browse found. That takes two
// more requests for each data block and one for each type. An area has a type and
// nothing else that could be another one, so it takes one. A value whose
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
	results, err := newReader(s, variables).read(ctx)
	if err != nil {
		err = s.failed(ctx, "read", err)
	}
	return results, err
}

// reader is one Read.
type reader struct {
	*browser
	variables []*Variable
	results   []Result
	blocks    map[uint32]*blockNow
	members   map[*browsed]map[string]int
}

// blockNow is what the CPU says about a data block after its values were read.
type blockNow struct {
	name string
	kind uint32
	err  error
}

func newReader(s *Session, variables []*Variable) *reader {
	return &reader{browser: newBrowser(s), variables: variables, results: make([]Result, len(variables)),
		blocks: map[uint32]*blockNow{}, members: map[*browsed]map[string]int{}}
}

func (r *reader) read(ctx context.Context) ([]Result, error) {
	batches, err := r.batches()
	if err != nil {
		return nil, err
	}
	for _, batch := range batches {
		if err := r.values(ctx, batch); err != nil {
			return nil, err
		}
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
	return r.results, r.askLogin(ctx)
}

// batches returns what goes in each request, as positions of the variables.
func (r *reader) batches() (all [][]int, err error) {
	if len(r.variables) > maxReadVariables {
		return nil, fmt.Errorf("%w of %d variables", errTooMuch, maxReadVariables)
	}
	total, request, answer := 0, 0, 0
	for i, v := range r.variables {
		if v == nil || len(v.steps) == 0 {
			r.results[i].Err = fmt.Errorf("%w: a Variable that Program.Variable did not make", ErrName)
			continue
		}
		if total += v.form.kept; total > maxReadOctets {
			return nil, fmt.Errorf("%w of %d octets", errTooMuch, maxReadOctets)
		}
		size := v.address().Size()
		if len(all) == 0 || len(all[len(all)-1]) == maxRequestVariables ||
			request+size > maxRequestOctets || answer+v.form.size > maxValueOctets {
			all, request, answer = append(all, nil), wire.ReadOverhead, 0
		}
		last := &all[len(all)-1]
		*last, request, answer = append(*last, i), request+size, answer+v.form.size
	}
	return all, nil
}

// values reads the values of one request. When it is refused as a whole, or
// its reply cannot be read, each variable is asked for by itself, so that the
// one that is the reason does not take the others with it.
func (r *reader) values(ctx context.Context, batch []int) error {
	items, err := r.items(ctx, batch)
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

func (r *reader) items(ctx context.Context, batch []int) ([]wire.Item, error) {
	addresses := make([]wire.Address, len(batch))
	for k, i := range batch {
		addresses[k] = r.variables[i].address()
	}
	payload, value, err := r.send(ctx, wire.FuncGetMultiVariables, func(seq uint16, session, integrity uint32) []byte {
		return wire.ReadValues(seq, session, integrity, addresses...)
	})
	if err != nil {
		return nil, err
	}
	items, err := wire.DecodeValues(payload, len(batch))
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

// confirm asks the CPU how it describes v now, as far as that was not asked
// yet. It returns nil when it is as in the Program that v is from.
func (r *reader) confirm(ctx context.Context, v *Variable) error {
	block := r.blocks[v.id]
	if block == nil {
		block = &blockNow{name: v.block, kind: v.kind} // those of an area are always the same
		if !v.isTag() {
			block.name, block.kind, block.err = r.describeBlock(ctx, v.id)
		}
		r.blocks[v.id] = block
	}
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

// describeBlock returns the name and the type of a data block.
func (r *reader) describeBlock(ctx context.Context, id uint32) (name string, kind uint32, err error) {
	o, problem, err := r.one(ctx, ofBlocks, id)
	if err = join(err, problem); err != nil {
		return "", 0, err
	}
	kind, err = r.typeOf(ctx, id)
	return o.Name, kind, err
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
	s := step{member: t.result.Members[i]}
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
