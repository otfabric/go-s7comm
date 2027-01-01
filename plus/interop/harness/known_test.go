//go:build interop

// SPDX-License-Identifier: MIT

package harness

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
)

// difference is something that a server and module plus are known to do otherwise than a
// fixture expects.
type difference struct {
	server, fixture string
	// at has what comes, exactly. All else in the fixture has to be as the fixture says.
	at     map[place]want
	reason string
}

// place is where a result is: the number of the step in the fixture, from 0, and the name.
type place struct {
	step int
	name string
}

const noLength = "unexpected S7commPlus data: unsupported S7commPlus data: a text whose numbers do not give a declared length"

// known are the differences that are accepted. One that is gone fails, like one that
// changed. None of them says what a CPU does: both servers are simulators.
var known = []difference{
	{
		server: "java", fixture: "structures",
		at: map[place]want{
			{2, "Plant.Ints"}: {refusal: true, code: 0x8020AB001992FF01, text: "the CPU refused GetMultiVariables with return value 0x8020AB001992FF01 (code -255)"},
		},
		reason: "the server refuses a whole array, and gives each of its elements",
	},
	{
		server: "java", fixture: "text-arrays",
		at: map[place]want{
			// The type without the length: 10 is not taken from beside a 0. The error does not
			// say the two numbers; TestBrowseTextArrays has them.
			{0, "Texts.Names[0]"}: {value: "STRING", is: plus.ErrProtocol, text: noLength},
			{0, "Texts.Names[1]"}: {value: "STRING", is: plus.ErrProtocol, text: noLength},
			{1, "Texts.Names[0]"}: {is: plus.ErrProtocol, text: `s7commplus: "Texts.Names[0]": member "Names": ` + noLength},
			{1, "Texts.Names[1]"}: {is: plus.ErrProtocol, text: `s7commplus: "Texts.Names[1]": member "Names": ` + noLength},
		},
		reason: "the server gives an array of texts with the length 10 and a size of 0, where the recorded CPUs give the octets of an element: " +
			"module plus does not take that for a length, and reads no element",
	},
	{
		server: "java", fixture: "areas",
		at: map[place]want{
			{1, "Alarm"}: {is: plus.ErrName, text: `s7commplus: "Alarm": no such variable: the CPU listed no data block "Alarm"`},
			{1, "Level"}: {is: plus.ErrName, text: `s7commplus: "Level": no such variable: the CPU listed no data block "Level"`},
			{1, "Start"}: {is: plus.ErrName, text: `s7commplus: "Start": no such variable: the CPU listed no data block "Start"`},
			{1, "Lamp"}:  {is: plus.ErrName, text: `s7commplus: "Lamp": no such variable: the CPU listed no data block "Lamp"`},
		},
		reason: "module plus lists the tags of an area, and does not read them",
	},
	{
		server: "plus-python", fixture: "scalars",
		at: map[place]want{
			{1, "Scalars.Char"}: {is: plus.ErrValue, text: "not a value of the type of the variable: Char came as a value of type 0x0A, and not as a value of type 0x02"},
		},
		reason: "the server sends a Char as a Byte, and module plus takes a USInt only, as S7CommPlusDriver does",
	},
	{
		server: "plus-python", fixture: "access-refused",
		at:     map[place]want{{2, "data blocks"}: {value: []string{"1 Motor"}}},
		reason: "the server advertises no access without a login, and refuses nothing",
	},
}

// outcome is what came for one name: a value, or an error. A member that is not
// understood has both.
type outcome struct {
	value any
	err   error
}

func (o outcome) String() string {
	if o.err != nil {
		return fmt.Sprintf("%s and the error %q", show(o.value), o.err)
	}
	return show(o.value)
}

func show(value any) string {
	if value == nil {
		return "no value"
	}
	return fmt.Sprintf("%T %v", value, value)
}

// want is what has to come: the value, and no error when the other fields are not set.
type want struct {
	value   any
	is      error  // what errors.Is finds
	refusal bool   // errors.As finds a RefusedError, and otherwise it does not
	code    uint64 // its return value, or 0 for any
	text    string // all that the error says, or empty for any
}

func (w want) String() string {
	s := show(w.value)
	if w.is != nil {
		s += fmt.Sprintf(" and an error that is %q", w.is)
	}
	if w.refusal {
		s += fmt.Sprintf(" and a refusal with 0x%016X", w.code)
	}
	if w.text != "" {
		s += fmt.Sprintf(" and the error %q", w.text)
	}
	return s
}

// matches says whether an outcome is exactly this one.
func (w want) matches(o outcome) bool {
	refused := (*plus.RefusedError)(nil)
	return reflect.DeepEqual(o.value, w.value) &&
		(o.err != nil) == (w.is != nil || w.refusal) &&
		(w.is == nil || errors.Is(o.err, w.is)) &&
		errors.As(o.err, &refused) == w.refusal &&
		(w.code == 0 || refused.Return == w.code) &&
		(w.text == "" || o.err.Error() == w.text)
}

// result is the outcome at a place, and what the fixture expects there.
type result struct {
	place
	got  outcome
	want want
}

// judge compares the results of a fixture with what it expects and with the known
// differences, and returns what is wrong.
func judge(server, fixture string, results []result, known []difference) (problems []string) {
	wrong := func(at place, format string, args ...any) {
		problems = append(problems, fmt.Sprintf("step %d, %s: ", at.step, at.name)+fmt.Sprintf(format, args...))
	}
	rows := map[place]want{}
	for _, d := range known {
		if d.server != server || d.fixture != fixture {
			continue
		}
		for at, w := range d.at {
			if _, twice := rows[at]; twice {
				wrong(at, "two known differences")
			}
			rows[at] = w
		}
	}
	if len(results) == 0 {
		problems = append(problems, "no result")
	}
	for _, r := range results {
		row, listed := rows[r.place]
		delete(rows, r.place)
		switch {
		case listed && r.want.matches(r.got):
			wrong(r.place, "the known difference is gone: it is %s, as the fixture says; remove it from the table", r.got)
		case listed && !row.matches(r.got):
			wrong(r.place, "the known difference is another one: %s; want %s", r.got, row)
		case !listed && !r.want.matches(r.got):
			wrong(r.place, "%s; want %s", r.got, r.want)
		}
	}
	for at := range rows {
		wrong(at, "a known difference, and no result with that name")
	}
	return problems
}

// What judge finds, without a server.
func TestJudge(t *testing.T) {
	refused := &plus.RefusedError{Request: "a", Return: 7}
	at := place{1, "a"}
	table := func(w want) []difference {
		return []difference{{server: "s", fixture: "f", at: map[place]want{at: w}}, {server: "s", fixture: "another", at: map[place]want{{9, "z"}: {}}}}
	}
	for name, tt := range map[string]struct {
		got     outcome
		known   []difference
		problem string // empty for none
	}{
		"as expected":             {got: outcome{value: int16(5)}},
		"another value":           {got: outcome{value: int16(6)}, problem: "int16 6; want int16 5"},
		"another type":            {got: outcome{value: int32(5)}, problem: "int32 5; want int16 5"},
		"an error":                {got: outcome{err: refused}, problem: "want int16 5"},
		"known":                   {got: outcome{err: refused}, known: table(want{refusal: true, code: 7, text: refused.Error()})},
		"known, as a kind":        {got: outcome{err: fmt.Errorf("b: %w", plus.ErrValue)}, known: table(want{is: plus.ErrValue})},
		"known, another value":    {got: outcome{value: int16(6)}, known: table(want{value: int16(7)}), problem: "another one"},
		"known, another code":     {got: outcome{err: refused}, known: table(want{refusal: true, code: 8}), problem: "another one"},
		"known, another kind":     {got: outcome{err: plus.ErrValue}, known: table(want{is: plus.ErrName}), problem: "another one"},
		"known, a refusal more":   {got: outcome{err: fmt.Errorf("%w: %w", plus.ErrValue, refused)}, known: table(want{is: plus.ErrValue}), problem: "another one"},
		"known, no refusal":       {got: outcome{err: plus.ErrValue}, known: table(want{refusal: true}), problem: "another one"},
		"known, another text":     {got: outcome{err: refused}, known: table(want{refusal: true, text: "b"}), problem: "another one"},
		"known, an error more":    {got: outcome{value: int16(6), err: plus.ErrValue}, known: table(want{value: int16(6)}), problem: "another one"},
		"known, and gone":         {got: outcome{value: int16(5)}, known: table(want{value: int16(6)}), problem: "is gone"},
		"known twice":             {got: outcome{err: refused}, known: append(table(want{refusal: true}), table(want{refusal: true})...), problem: "two known differences"},
		"known, at another place": {got: outcome{value: int16(5)}, known: []difference{{server: "s", fixture: "f", at: map[place]want{{2, "a"}: {}}}}, problem: "no result with that name"},
	} {
		problems := judge("s", "f", []result{{at, tt.got, want{value: int16(5)}}}, tt.known)
		if all := strings.Join(problems, "\n"); tt.problem == "" && all != "" || tt.problem != "" && (len(problems) != 1 || !strings.Contains(all, tt.problem)) {
			t.Errorf("%s: %q; want one with %q", name, problems, tt.problem)
		}
	}
	if problems := judge("s", "f", nil, nil); len(problems) != 1 {
		t.Errorf("without a result: %q", problems)
	}
}
