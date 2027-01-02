// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

// A value of package plus in another form than the plan has is an error, and nothing is put
// in the place of what is missing. Package plus gives none of these for a name that Bind took.
func TestOtherForm(t *testing.T) {
	type pair struct {
		A int16   `s7type:"Int" s7name:"a"`
		B [2]bool `s7type:"Array[0..1] of Bool" s7name:"b"`
	}
	good := plus.Structure{{Name: "a", Value: int16(1)}, {Name: "b", Value: []bool{false, true}}}
	for _, tt := range []struct {
		of    any
		text  string
		value any
		want  string
	}{
		{pair{}, "Struct", good, ""},
		{int16(0), "Int", uint16(1), "uint16 for Int"},
		{int16(0), "Int", nil, "<nil> for Int"},
		{[2]int16{}, "Array[1..2] of Int", []int16{1, 2, 3}, "no slice of 2"},
		{[2]int16{}, "Array[1..2] of Int", []uint16{1, 2}, "uint16 for Int"},
		{[2]int16{}, "Array[1..2] of Int", nil, "no slice"},
		{[2][1]int16{}, "Array[1..2, 1..1] of Int", [][]int16{{1}, {1, 2}}, "no slice of 1"},
		{pair{}, "Struct", good[:1], "with 1 members for a structure of 2"},
		{pair{}, "Struct", []any{1, 2}, "[]interface {} with 0 members"},
		{pair{}, "Struct", plus.Structure{{Name: "a", Value: int16(1)}, {Name: "c", Value: []bool{false, true}}}, `member "b"`},
		{pair{}, "Struct", plus.Structure{{Name: "a", Value: true}, good[1]}, `member "a"`},
		{[1]pair{}, "Array[1..1] of Struct", []plus.Structure{good[:1]}, "with 1 members"},
	} {
		p, err := planOf(reflect.TypeOf(tt.of), tt.text)
		if err != nil {
			t.Fatal(err)
		}
		into := reflect.New(p.typ).Elem()
		err = p.set(into, tt.value)
		if tt.want == "" && err != nil || tt.want != "" && (!errors.Is(err, plus.ErrValue) || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%v for %s: %v", tt.value, tt.text, err)
		}
		if tt.want == "" && into.Interface() != any(pair{1, [2]bool{false, true}}) {
			t.Errorf("%v", into)
		}
	}
}

// With such a value From gives the zero value, and not the part that fits. And what came
// beside the values is passed on.
func TestPassedOn(t *testing.T) {
	type pair struct {
		A int16 `s7type:"Int" s7name:"a"`
		B bool  `s7type:"Bool" s7name:"b"`
	}
	type block struct {
		P pair  `s7type:"Struct" s7name:"p"`
		N int16 `s7type:"Int" s7name:"n"`
	}
	d := DataBlock[block]("D", 1)
	p, n := Member[pair](d, "p"), Member[int16](d, "n")
	b := &Bound{at: map[key]int{p.n.key(): 0, n.n.key(): 1}}
	half := plus.Result{Value: plus.Structure{{Name: "a", Value: int16(1)}, {Name: "b", Value: 2}}}
	began, cpu := time.Unix(1, 0), time.Unix(2, 0)
	r := b.round(plus.PollRound{Began: began, Missed: 3, Results: []plus.Result{half, {Value: int16(5)}}})
	if got, err := p.From(r.Values); got != (pair{}) || !errors.Is(err, plus.ErrValue) {
		t.Error(got, err)
	}
	if got, err := n.From(r.Values); got != 5 || err != nil || !r.Began.Equal(began) || r.Missed != 3 {
		t.Error(got, err, r)
	}
	u := b.update(plus.Update{Changes: []plus.Change{{Index: 1, Result: plus.Result{Value: int16(6)}}}, Missed: 7, Dropped: 8, Received: began, CPUTime: cpu})
	if got, err := n.From(u.Values); got != 6 || err != nil || u.Missed != 7 || u.Dropped != 8 || !u.Received.Equal(began) || !u.CPUTime.Equal(cpu) {
		t.Error(got, err, u)
	}
	if _, err := p.From(u.Values); !errors.Is(err, ErrAbsent) {
		t.Error(err)
	}
}

// declared is a CPU with the data block "inputs", DB100, which a name has in common with an area.
func declared(t *testing.T) *plus.Program {
	t.Helper()
	number := func(name string) plus.DataType {
		for i := range 256 {
			if plus.DataType(i).String() == name {
				return plus.DataType(i)
			}
		}
		t.Fatal(name)
		return 0
	}
	return &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0064, Class: plus.ClassDataBlock, Name: "inputs", Number: 100, Type: &plus.Type{Members: []plus.Member{
		{Name: "Level", DataType: number("Word")},
		{Name: "Text", DataType: number("String"), Length: 20},
		{Name: "Three", DataType: number("Int"), Dimensions: []plus.Dimension{{Lower: 0, Count: 3}}},
	}}}}}
}

type declaredBlock struct {
	Level uint16   `s7type:"Word" s7name:"Level"`
	Text  string   `s7type:"String[20]" s7name:"Text"`
	Three [3]int16 `s7type:"Array[0..2] of Int" s7name:"Three"`
}

// Values are only for the names that Bind compared. Another one with the same text and the same
// Go type, of an area or of another project, has none.
func TestOnlyBoundNamesHaveValues(t *testing.T) {
	type other struct {
		Level uint16   `s7type:"UInt" s7name:"Level"`
		Text  string   `s7type:"String[10]" s7name:"Text"`
		Three [3]int16 `s7type:"Array[1..3] of Int" s7name:"Three"`
	}
	first, second := func(a *[3]int16) *int16 { return &a[0] }, func(a *[3]int16) *int16 { return &a[1] }
	same, db999, db0 := DataBlock[declaredBlock]("inputs", 100), DataBlock[declaredBlock]("inputs", 999), DataBlock[declaredBlock]("inputs", 0)
	elsewhere := DataBlock[other]("inputs", 100)
	level, text, three := Member[uint16](same, "Level"), Member[string](same, "Text"), Member[[3]int16](same, "Three")
	element := Part(three, second)
	b, err := Bind(declared(t), level, text, three, element)
	if err != nil {
		t.Fatal(err)
	}
	v := b.all([]plus.Result{{Value: uint16(1)}, {Value: "a"}, {Value: []int16{1, 2, 3}}, {Value: int16(2)}})
	check := func(name string, r Readable, err error, bound bool) {
		t.Helper()
		if _, ok := v.Result(r); ok != bound || bound != (err == nil) || !bound && !errors.Is(err, ErrAbsent) {
			t.Errorf("%s: %v, %v", name, ok, err)
		}
	}
	numbers := func(name string, r ReadOnly[uint16], bound bool) {
		t.Helper()
		_, err := r.From(v)
		check(name, r, err, bound)
	}
	elements := func(name string, r ReadOnly[int16], bound bool) {
		t.Helper()
		if r.Name() != "inputs.Three[1]" {
			t.Error(name, r.Name())
		}
		_, err := r.From(v)
		check(name, r, err, bound)
	}
	numbers("the same, made again", Member[uint16](DataBlock[declaredBlock]("inputs", 100), "Level"), true)
	numbers("the tag", Tag[uint16]("Level", "inputs", "Word"), false)
	numbers("DB999", Member[uint16](db999, "Level"), false)
	numbers("no number", Member[uint16](db0, "Level"), false)
	numbers("UInt", Member[uint16](elsewhere, "Level"), false)
	elements("the same, made again", Part(Member[[3]int16](same, "Three"), second), true)
	elements("Array[1..3]", Part(Member[[3]int16](elsewhere, "Three"), first), false)
	elements("DB999", Part(Member[[3]int16](db999, "Three"), second), false)
	_, err = Member[string](elsewhere, "Text").From(v)
	check("String[10]", Member[string](elsewhere, "Text"), err, false)
	_, err = Member[[3]int16](elsewhere, "Three").From(v)
	check("Array[1..3] as a whole", Member[[3]int16](elsewhere, "Three"), err, false)
	// A name with a mistake has no value, also when the one that it was meant to be is there.
	wrong := Member[int32](same, "Level")
	_, err = wrong.From(v)
	check("another Go type", wrong, err, false)
}

// The other way round: the tag was given, and the data block has none of its values.
func TestTagIsNoDataBlock(t *testing.T) {
	word := declared(t).Blocks[0].Type.Members[0]
	tag := Tag[uint16]("Level", "inputs", "Word")
	b, err := Bind(&plus.Program{Areas: []plus.Area{{ID: 80, Name: "inputs", Type: &plus.Type{Members: []plus.Member{word}}}}}, tag)
	if err != nil {
		t.Fatal(err)
	}
	v := b.all([]plus.Result{{Value: uint16(1)}})
	if got, err := tag.From(v); got != 1 || err != nil {
		t.Error(got, err)
	}
	if got, err := Member[uint16](DataBlock[declaredBlock]("inputs", 0), "Level").From(v); got != 0 || !errors.Is(err, ErrAbsent) {
		t.Error(got, err)
	}
}

// What Result gives can be changed without an effect on what From gives later.
func TestResultIsACopy(t *testing.T) {
	type part struct {
		B [2]uint8 `s7type:"Array[0..1] of Byte" s7name:"b"`
	}
	type block struct {
		One  [2]uint8    `s7type:"Array[0..1] of Byte" s7name:"one"`
		Rows [2][2]uint8 `s7type:"Array[0..1, 0..1] of Byte" s7name:"rows"`
		All  [1]part     `s7type:"Array[0..0] of Struct" s7name:"all"`
	}
	d := DataBlock[block]("D", 1)
	one, rows, all := Member[[2]uint8](d, "one"), Member[[2][2]uint8](d, "rows"), Member[[1]part](d, "all")
	b := &Bound{at: map[key]int{one.n.key(): 0, rows.n.key(): 1, all.n.key(): 2}}
	v := b.all([]plus.Result{{Value: []uint8{1, 2}}, {Value: [][]uint8{{1, 2}, {3, 4}}}, {Value: []plus.Structure{{{Name: "b", Value: []uint8{5, 6}}}}}})
	r, _ := v.Result(one)
	r.Value.([]uint8)[0] = 9
	r, _ = v.Result(rows)
	r.Value.([][]uint8)[1][0] = 9
	r, _ = v.Result(all)
	structure := r.Value.([]plus.Structure)[0]
	structure[0].Value.([]uint8)[0] = 9
	structure[0].Name = "c"
	if got, err := one.From(v); got != [2]uint8{1, 2} || err != nil {
		t.Error(got, err)
	}
	if got, err := rows.From(v); got != [2][2]uint8{{1, 2}, {3, 4}} || err != nil {
		t.Error(got, err)
	}
	if got, err := all.From(v); got != [1]part{{[2]uint8{5, 6}}} || err != nil {
		t.Error(got, err)
	}
	if r, ok := (Values{b, map[int]plus.Result{0: {Err: plus.ErrStale}}}).Result(one); !ok || r.Value != nil || !errors.Is(r.Err, plus.ErrStale) {
		t.Error(r, ok)
	}
}

// What is left after an error that nobody looked at is an error again, and no panic.
func TestNothingThere(t *testing.T) {
	level := Member[uint16](DataBlock[declaredBlock]("inputs", 100), "Level")
	if v := (*Bound)(nil).Variables(); v != nil {
		t.Errorf("a nil Bound has %v", v)
	}
	if b, err := Bind(nil, level); b != nil || !errors.Is(err, plus.ErrConfig) || !strings.Contains(err.Error(), "no Program") {
		t.Error(b, err)
	}
	var noName *ReadOnly[uint16]
	var noGroup *Group[declaredBlock]
	for _, r := range []Readable{nil, noName, ReadOnly[uint16]{}, Member[uint16](noGroup, "Level"), Member[uint16](Holder[declaredBlock](nil), "Level"),
		Part(noGroup, func(b *declaredBlock) *uint16 { return &b.Level })} {
		if b, err := Bind(declared(t), r); b != nil || !errors.Is(err, ErrMapping) {
			t.Error(b, err)
		}
		if _, ok := (Values{}).Result(r); ok {
			t.Error("a result")
		}
	}
	b, err := Bind(declared(t), &level) // a pointer to a name is one too
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		b    *Bound
		s    *plus.Session
		want string
	}{"no Session": {b, nil, "no Session"}, "no Bound": {nil, &plus.Session{}, "no Bound"}} {
		_, err1 := tt.b.Read(t.Context(), tt.s)
		err2 := tt.b.Poll(t.Context(), tt.s, plus.PollConfig{}, nil)
		u, err3 := tt.b.Subscribe(t.Context(), tt.s, plus.SubscribeConfig{})
		for _, err := range []error{err1, err2, err3} {
			if !errors.Is(err, plus.ErrConfig) || !strings.Contains(err.Error(), tt.want) || u != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	for _, u := range []*Subscription{nil, {}} {
		if _, err := u.Next(t.Context()); !errors.Is(err, plus.ErrSubscriptionClosed) || u.Close() != nil || !u.LastReceived().IsZero() {
			t.Error(err)
		}
	}
}

// The elements of an array that is a slice cannot be chosen, and the panic says what to do.
func TestPartOfASlice(t *testing.T) {
	type row struct {
		A int16 `s7type:"Int" s7name:"A"`
	}
	type block struct {
		Rows []row `s7type:"Array[1..600000] of Struct" s7name:"Rows"`
	}
	rows := MemberGroup[[]row](DataBlock[block]("D", 1), "Rows")
	defer func() {
		text, _ := recover().(string)
		if !strings.Contains(text, "a part of D.Rows panicked") || !strings.Contains(text, "plus.Program.Variable") {
			t.Errorf("%q", text)
		}
	}()
	Part(rows, func(a *[]row) *int16 { return &(*a)[7].A })
}
