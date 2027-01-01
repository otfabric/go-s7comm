// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// all is the request for all types, as plant has it in its log.
const all = "00000219"

var requestsForAreas = []string{"90050000", "90060000", "90030000", "90020000", "90010000"}

// twoBlocks has a structure that two blocks share, a tag, and values of each.
func twoBlocks() *plant {
	const inner = 0x92020001
	p := oneBlock(decl{name: "s", id: 9, typ: 17, inner: inner}, decl{name: "y", id: 10, typ: 5})
	p.names[2], p.kinds[2] = "D2", 0x92000002
	p.types[0x92000002] = []decl{{name: "s", id: 9, typ: 17, inner: inner}}
	p.types[inner] = []decl{{name: "x", id: 1, typ: 5}}
	for _, a := range areas {
		p.types[a.kind] = []decl{{name: "tag" + a.name[:1], id: 9, typ: 5}}
	}
	p.values["1.9.1"], p.values["1.10"], p.values["2.9.1"] = "00070001", "00070002", "00070003"
	p.level = levelReply(1)
	return p
}

// A CPU that refuses a type by its id and gives all of them together has the same
// program as one that gives each by its id.
func TestTogether(t *testing.T) {
	p := twoBlocks()
	_, want := p.browsed(t)
	p.together = true
	s, err := Dial(t.Context(), startCPU(t, 1024, func(c *cpu) { c.open(); p.serve(c) }), slow())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	first := []string{"00000003", "1.1", "2.1", "92000002", "level", all}
	later := []string{"00000003", "1.1", "2.1", all}
	for i, requests := range [][]string{first, later, later} { // nothing is kept but the way to ask
		got, err := s.Browse(t.Context())
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%d: %+v, %v", i, got, err)
		}
		if log := p.requests(); !slices.Equal(log, requests) {
			t.Errorf("%d: requests %q, want %q", i, log, requests)
		}
	}
	v := variables(t, want, "D1.s.x", "D1.y", "D2.s.x")
	values := "1.9.1 1.10 2.9.1"
	for i, requests := range [][]string{
		{values, "8a0e0001", "level", "00000003", "1.1", all, "2.1"},
		{values, "00000003", "1.1", all, "2.1"},
		{values, "00000003", "1.1", all, "2.1"},
	} {
		results, err := s.Read(t.Context(), v...)
		if got := outcomes(results); err != nil || got != "int16 1; int16 2; int16 3" {
			t.Fatalf("%d: %s, %v", i, got, err)
		}
		if log := p.requests(); !slices.Equal(log, requests) {
			t.Errorf("%d: requests %q, want %q", i, log, requests)
		}
	}
}

// The recordings are replies for all types. As that, they give what they give as
// replies for one.
func TestTogetherRecordings(t *testing.T) {
	rec := recordings(t)
	for name, id := range map[string]uint32{
		"types_scalars_and_arrays": 0x92000029, "types_system": 0x92000053, "types_iec_timer": 0x0200401F,
		"types_structure_of_bool": 0x9205006C, "types_standard_block": 0x92000001, "types_structures": 0x92040069,
	} {
		t.Run(name, func(t *testing.T) {
			browse := func(as uint32) *Program {
				explore := map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), as: rec[name]}
				p, err := opened(t, pinned(), project{explore, map[uint32]string{0x8A0E0001: typeID(id)}}.serve).Browse(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			single, got := browse(id), browse(wire.TypesID)
			if got.Blocks[0].Err != nil || declarations(got.Blocks[0].Type) != declarations(single.Blocks[0].Type) || len(got.Blocks[0].Type.Members) == 0 {
				t.Errorf("\n got %s, %v\nwant %s", declarations(got.Blocks[0].Type), got.Blocks[0].Err, declarations(single.Blocks[0].Type))
			}
			for _, a := range got.Areas { // which the recordings do not have
				if a.Type != nil || !isRefusal(a.Err) || errors.Is(a.Err, ErrProtocol) || !strings.Contains(a.Err.Error(), "lists no type for this area") {
					t.Errorf("%s: %+v, %v", a.Name, a.Type, a.Err)
				}
			}
		})
	}
}

// What comes for all types is used as far as it is understood, and it is asked for
// once in a call, whatever comes.
func TestTogetherAnswers(t *testing.T) {
	good := typeObject(typeOfBlock, decl{name: "x", id: 9, typ: 5})
	other := typeObject(0x92000077, decl{name: "x", id: 9, typ: 5})
	for name, tt := range map[string]struct {
		reply string
		want  string // in the error of the block, or "" for its type
		is    error
	}{
		"good":                       {allTypes(good), "", nil},
		"beside another one":         {allTypes(other + good), "", nil},
		"refused too":                {refused, "refused Explore", nil},
		"empty":                      {"", "for all types", ErrProtocol},
		"cut off":                    {allTypes(good)[:60], "for all types", ErrProtocol},
		"no object":                  {"00 00000219 05 00000000", "without object 537", ErrProtocol},
		"the types without it":       {"00 00000219 05 " + good + "00000000", "without object 537", ErrProtocol},
		"another container":          {strings.Replace(allTypes(good), "a1 00000219", "a1 00000218", 1), "without object 537", ErrProtocol},
		"a type beside it":           {strings.TrimSuffix(allTypes(good), "00000000") + other + "00000000", "beside all types", ErrProtocol},
		"no types":                   {allTypes(""), "no object 0x92000001 among all types", ErrProtocol},
		"only another one":           {allTypes(other), "no object 0x92000001 among all types", ErrProtocol},
		"twice":                      {allTypes(good + good), "twice among all types", ErrProtocol},
		"three times":                {allTypes(good + good + good), "twice among all types", ErrProtocol},
		"inside another type":        {allTypes("a1 92000077 837f 20 00 " + good + "a2 "), "no object 0x92000001 among all types", ErrProtocol},
		"of another class":           {allTypes(strings.Replace(good, "837f", "837e", 1)), "class 510", ErrProtocol},
		"without members":            {allTypes("a1 92000001 837f 20 00 a2 "), "no list of members", ErrProtocol},
		"an unknown element in it":   {allTypes(good + "ff"), "for all types", ErrProtocol},
		"the list of blocks instead": {programOf(dataBlock(1)), "without object 537", ErrProtocol},
	} {
		t.Run(name, func(t *testing.T) {
			p := oneBlock()
			p.level, p.types = levelReply(3), nil
			p.answered = func(request, payload string) string {
				if request == all {
					return tt.reply
				}
				return payload
			}
			s := opened(t, slow(), p.serve)
			for range 2 {
				program, err := s.Browse(t.Context())
				if err != nil || s.Err() != nil {
					t.Fatal(err, s.Err())
				}
				b := program.Blocks[0]
				if (tt.want == "") != (b.Err == nil) || (b.Type == nil) != (b.Err != nil) || b.Err != nil && !strings.Contains(b.Err.Error(), tt.want) || tt.is != nil && !errors.Is(b.Err, tt.is) {
					t.Errorf("%+v, %v; want %q", b.Type, b.Err, tt.want)
				}
				// The refusal that came first is not lost, and is no matter of the access.
				if b.Err != nil && !isRefusal(b.Err) || errors.Is(b.Err, ErrAuthenticationRequired) {
					t.Error(b.Err)
				}
				for _, a := range program.Areas {
					if a.Type != nil || a.Err == nil {
						t.Errorf("%s: %+v, without a reply that has it", a.Name, a)
					}
				}
				asked := 0
				log := p.requests()
				for _, r := range log {
					if r == all {
						asked++
					}
				}
				if asked != 1 || len(log) > 2+2+6 {
					t.Errorf("requests: %q", log)
				}
				if tt.want == "" {
					break // from now on the CPU is asked in this way at once
				}
			}
		})
	}
}

// A CPU that gave its types together may give something else the next time. That is not
// asked for twice, and a refusal leads back to the first way.
func TestTogetherLater(t *testing.T) {
	p := twoBlocks()
	p.together = true
	s, program := p.browsed(t)
	reply := "00 00000219 05 a2"
	p.change(func() {
		p.answered = func(request, payload string) string {
			if request == all {
				return reply
			}
			return payload
		}
	})
	list := []string{"00000003", "1.1", "2.1"}
	got, err := s.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{got.Blocks[0].Err, got.Blocks[1].Err, got.Areas[0].Err, got.Areas[4].Err} { // each has both reasons
		if !errors.Is(err, ErrProtocol) || !isRefusal(err) || !strings.Contains(err.Error(), "for all types") {
			t.Error(err)
		}
	}
	if log := p.requests(); !slices.Equal(log, append(append(slices.Clone(list), all, "92000002", "92000001"), append(slices.Clone(requestsForAreas), "level")...)) {
		t.Errorf("unreadable: %q", log)
	}

	// Refused in both ways: then the session knows nothing, and begins with one again.
	p.change(func() { reply = refused })
	for i, want := range [][]string{append(slices.Clone(list), all, "92000002"), append(slices.Clone(list), "92000002", "level", all)} {
		if got, err = s.Browse(t.Context()); err != nil || !isRefusal(got.Blocks[0].Err) || !isRefusal(got.Areas[0].Err) {
			t.Errorf("%+v, %v", got, err)
		}
		if log := p.requests(); len(log) < len(want) || !slices.Equal(log[:len(want)], want) {
			t.Errorf("refused in both ways, %d: %q", i, log)
		}
	}
	p.change(func() { reply, p.together, p.answered = "", true, nil })
	if got, err = s.Browse(t.Context()); err != nil || !reflect.DeepEqual(got, program) {
		t.Errorf("%+v, %v", got, err)
	}
	p.requests()
	p.change(func() {
		p.answered = func(request, payload string) string {
			if request == all {
				return refused
			}
			return payload
		}
	})

	p.change(func() { p.together = false })
	if got, err = s.Browse(t.Context()); err != nil || !reflect.DeepEqual(got, program) {
		t.Errorf("%+v, %v", got, err)
	}
	if log := p.requests(); !slices.Equal(log, append(append(list, all, "92000002", "92020001", "92000001"), requestsForAreas...)) {
		t.Errorf("refused: %q", log)
	}
	// It has given one by its id now, so that is what the next one asks for.
	if got, err = s.Browse(t.Context()); err != nil || !reflect.DeepEqual(got, program) || slices.Contains(p.requests(), all) {
		t.Errorf("%+v, %v", got, err)
	}
}

// A CPU that answered for one type by its id is never asked for all, whatever that
// answer was: a refusal is about the type then.
func TestNotTogether(t *testing.T) {
	for name, tt := range map[string]func(p *plant){
		"a good one first": func(p *plant) { delete(p.types, 0x92000001) },
		"one that cannot be read": func(p *plant) {
			p.types = nil
			p.answered = func(request, payload string) string {
				if request == "92000002" {
					return "00 00000219 05 a2"
				}
				return payload
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := twoBlocks()
			tt(p)
			s := opened(t, slow(), p.serve)
			for range 2 {
				program, err := s.Browse(t.Context())
				if err != nil || !isRefusal(program.Blocks[0].Err) {
					t.Fatalf("%+v, %v", program, err)
				}
			}
			if log := p.requests(); slices.Contains(log, all) {
				t.Errorf("%q", log)
			}
		})
	}
}

// The access level is asked for before all types are. At AccessNone they are not.
func TestTogetherNotWithoutAccess(t *testing.T) {
	p := twoBlocks()
	p.together, p.level = true, levelReply(4)
	s := opened(t, slow(), p.serve)
	for range 2 {
		program, err := s.Browse(t.Context())
		checkLogin(t, err, true, nil)
		for _, b := range program.Blocks {
			checkLogin(t, b.Err, true, nil)
		}
		for _, a := range program.Areas {
			checkLogin(t, a.Err, true, nil)
		}
		log := p.requests()
		if slices.Contains(log, all) || len(slices.DeleteFunc(log, func(r string) bool { return r != "level" })) != 1 {
			t.Errorf("%q", log)
		}
	}
	// The same for the blocks: a program that was read at another level.
	p.change(func() { p.level = levelReply(3) })
	s, program := p.browsed(t)
	v := variables(t, program, "D1.y")
	p.change(func() { p.level = levelReply(4) })
	results, err := s.Read(t.Context(), v...)
	if !errors.Is(results[0].Err, ErrStale) || results[0].Value != nil {
		t.Errorf("%s, %v", outcomes(results), err)
	}
	checkLogin(t, results[0].Err, true, nil)
	if log := p.requests(); !slices.Equal(log, []string{"1.10", "8a0e0001", "level"}) {
		t.Errorf("%q", log)
	}
}

// The end of the connection or of ctx ends the call at any of the requests. Nothing is
// asked after that.
func TestTogetherInterrupted(t *testing.T) {
	for _, at := range []string{"92000002", "level", all} {
		for name, want := range map[string]error{"context": context.Canceled, "connection": ErrDisconnected} {
			t.Run(name+" at "+at, func(t *testing.T) {
				p := twoBlocks()
				p.together = true
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned, over := make(chan struct{}), make(chan struct{})
				s := opened(t, slow(), func(c *cpu) {
					defer close(over)
					for {
						r, err := c.read()
						if err != nil {
							return
						}
						answer := p.answer(r)
						if log := p.log; log[len(log)-1] != at {
							c.reply(r, answer)
							continue
						}
						if name == "context" {
							cancel()
							<-returned
							c.reply(r, answer) // too late
							if r, err = c.read(); err == nil && r.function != wire.FuncDeleteObject {
								t.Errorf("%s after the end", r.function)
							}
						}
						return
					}
				})
				program, err := s.Browse(ctx)
				close(returned)
				if program != nil || !errors.Is(err, want) || isRefusal(err) != (at != "92000002") || errors.Is(err, ErrAuthenticationRequired) {
					t.Errorf("%+v, %v", program, err)
				}
				if (s.Err() == nil) != (name == "context") {
					t.Error(s.Err())
				}
				_ = s.Close()
				<-over
				if log := p.requests(); log[len(log)-1] != at {
					t.Errorf("%q", log)
				}
			})
		}
	}
}

// The same when the session knows already that the CPU gives the types together.
func TestTogetherInterruptedLater(t *testing.T) {
	p := twoBlocks()
	p.together = true
	s := opened(t, slow(), func(c *cpu) {
		for asked := 0; ; {
			r, err := c.read()
			if err != nil {
				return
			}
			answer := p.answer(r)
			if log := p.log; log[len(log)-1] == all {
				if asked++; asked == 2 {
					return
				}
			}
			c.reply(r, answer)
		}
	})
	if _, err := s.Browse(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.requests()
	if program, err := s.Browse(t.Context()); program != nil || !errors.Is(err, ErrDisconnected) || isRefusal(err) {
		t.Errorf("%+v, %v", program, err)
	}
	if log := p.requests(); !slices.Equal(log, []string{"00000003", "1.1", "2.1", all}) {
		t.Errorf("%q", log)
	}
}

// What one reply for all types may take is more than for any other reply, and has an
// end that does not take the session with it.
func TestTogetherLarge(t *testing.T) {
	named := func(members int) string {
		decls := make([]decl, members)
		for i := range decls {
			decls[i] = decl{name: fmt.Sprintf("m%05d%s", i, strings.Repeat("x", 60)), id: uint32(100 + i), typ: 5}
		}
		return typeObject(0x92000077, decls...)
	}
	program := map[uint32]string{wire.ProgramID: programOf(dataBlock(1))}
	first := map[uint32]string{0x8A0E0001: typeID(typeOfBlock)}
	good := typeObject(typeOfBlock, decl{name: "x", id: 9, typ: 5})
	program[wire.TypesID] = allTypes(strings.Repeat(named(20000), 4) + good) // 80,000 members
	if n := len(unhex(program[wire.TypesID])); n < maxBrowseMessage {
		t.Fatalf("only %d octets", n)
	}
	s := opened(t, slow(), project{program, first}.serve)
	p, err := s.Browse(t.Context())
	if err != nil || p.Blocks[0].Type == nil {
		t.Fatalf("%+v, %v", p, err)
	}
	// One type of that size ends the session, as before.
	program[typeOfBlock], program[wire.TypesID] = program[wire.TypesID], ""
	s = opened(t, slow(), project{program, first}.serve)
	if p, err = s.Browse(t.Context()); p != nil || !errors.Is(err, ErrLimit) || s.Err() == nil {
		t.Errorf("%+v, %v; the session: %v", p, err, s.Err())
	}
}

// TestTogetherLosesNothing has CPUs of every mixture: each type is given by its id, or in
// the reply for all, or in both, or in none. What is given by its id comes as if there
// were no other way, and no call has more than two requests on top of one for each type.
func TestTogetherLosesNothing(t *testing.T) {
	r := rand.New(rand.NewPCG(330, 1))
	for n := range 400 {
		p := twoBlocks()
		_, whole := p.browsed(t)
		single, listed := map[string]bool{}, map[uint32]bool{}
		for id := range p.types {
			single[fmt.Sprintf("%08x", id)], listed[id] = r.IntN(2) == 0, r.IntN(2) == 0
		}
		container := ""
		for id, decls := range p.types {
			if listed[id] {
				container += typeObject(id, decls...)
			}
		}
		container = allTypes(container)
		switch n % 5 {
		case 0:
			container = refused
		case 1:
			container += "ff"
		}
		p.answered = func(request, payload string) string {
			if given, isType := single[request]; isType && !given {
				return refused
			}
			if request == all {
				return container
			}
			return payload
		}
		s, came := opened(t, slow(), p.serve), map[uint32]bool{}
		for round := range 3 {
			got, err := s.Browse(t.Context())
			if err != nil || s.Err() != nil {
				t.Fatal(err, s.Err())
			}
			log := p.requests()
			slices.Sort(log)
			if len(slices.Compact(slices.Clone(log))) != len(log) || len(log) > 3+len(p.types)+2 {
				t.Errorf("%d, %d: %q", n, round, log)
			}
			check := func(name string, id uint32, now, then *Type, err error) {
				if now == nil && single[fmt.Sprintf("%08x", id)] || (now == nil) == (err == nil) {
					t.Errorf("%d, %d: %s lost: %v; asked for %q", n, round, name, err, log)
				}
				if round > 0 && came[id] != (now != nil) {
					t.Errorf("%d, %d: %s: came %v at first, and %v now", n, round, name, came[id], now != nil)
				}
				came[id] = now != nil
				if now != nil && len(now.Members) != len(then.Members) {
					t.Errorf("%d, %d: %s is another one", n, round, name)
				}
			}
			for i, b := range got.Blocks {
				check(b.Name, p.kinds[byte(b.ID)], b.Type, whole.Blocks[i].Type, b.Err)
				if b.Type != nil {
					m := b.Type.Members[0]
					check(b.Name+".s", 0x92020001, m.Struct, whole.Blocks[i].Type.Members[0].Struct, m.Err)
				}
			}
			for i, a := range got.Areas {
				check(a.Name, areas[i].kind, a.Type, whole.Areas[i].Type, a.Err)
			}
		}
	}
}

// A reply for all that is over its limit is passed over: the session goes on, what the
// CPU gives by an id comes, and the reply is not asked for again. Each refusal says why.
func TestTogetherTooLarge(t *testing.T) {
	p := twoBlocks()
	p.answered = func(request, payload string) string {
		switch request {
		case "92000002":
			return refused
		case all:
			return allTypes(strings.Repeat("00", maxTypesMessage))
		}
		return payload
	}
	s := opened(t, slow(), p.serve)
	for round := range 2 {
		got, err := s.Browse(t.Context())
		if err != nil || s.Err() != nil || got.Blocks[0].Type == nil || got.Blocks[0].Err != nil || got.Areas[4].Type == nil {
			t.Fatalf("%+v, %v, %v", got, err, s.Err())
		}
		if err := got.Blocks[1].Err; !isRefusal(err) || !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "for all types") {
			t.Error(err)
		}
		if log := p.requests(); slices.Contains(log, all) != (round == 0) {
			t.Errorf("%d: %q", round, log)
		}
	}

	// It was not too large at first.
	p = twoBlocks()
	p.together = true
	s, _ = p.browsed(t)
	p.change(func() {
		p.answered = func(request, payload string) string {
			if request == all {
				return allTypes(strings.Repeat("00", maxTypesMessage))
			}
			return payload
		}
	})
	for round := range 2 {
		got, err := s.Browse(t.Context())
		if err != nil || s.Err() != nil || !errors.Is(got.Blocks[0].Err, ErrLimit) || !errors.Is(got.Areas[0].Err, ErrLimit) {
			t.Errorf("%+v, %v, %v", got, err, s.Err())
		}
		if log := p.requests(); slices.Contains(log, all) != (round == 0) {
			t.Errorf("%d: %q", round, log)
		}
	}
}

// byParts is the payload, from plant.answered, for which sending gives the reply.
const byParts = "by parts"

// sending serves p. In place of byParts it sends a reply that begins like one and then
// has more: the length of each further fragment, or 0 for the end. more gets what was
// sent before.
func sending(p *plant, more func(sent int) int) func(*cpu) {
	return func(c *cpu) {
		for {
			r, err := c.read()
			if err != nil {
				return
			}
			answer := p.answer(r)
			if answer != byParts {
				c.reply(r, answer)
				continue
			}
			begin := message(r.version, r.function, r.sequence, "00")
			if _, err := c.stream.Write(begin[:len(begin)-4]); err != nil {
				return
			}
			for sent, n := 0, 1; n > 0; sent += n {
				n = more(sent)
				if _, err := c.stream.Write(append([]byte{0x72, r.version, byte(n >> 8), byte(n)}, make([]byte, n)...)); err != nil {
					return
				}
			}
		}
	}
}

// foundTooLarge waits until the session has found out that all types are too large.
func foundTooLarge(s *Session) {
	for s.way(ofTypes) != alone {
		time.Sleep(time.Millisecond)
	}
}

// A reply for all types that never ends is not read for as long as it comes: neither
// when the call waits for it, nor after the end of its ctx. The session ends then, and
// Err says why. Close does not wait for it at all.
func TestTogetherWithoutAnEnd(t *testing.T) {
	const pause = maxTypesMessage + 1<<20
	refusesOne := func() *plant {
		p := twoBlocks()
		p.answered = func(request, payload string) string {
			switch request {
			case "92000002":
				return refused
			case all:
				return byParts
			}
			return payload
		}
		return p
	}
	checkEnd := func(t *testing.T, s *Session, sent *atomic.Int64) {
		t.Helper()
		if err := s.Err(); !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "message of more than 67108864 octets, and no end of it") {
			t.Errorf("the session: %v", err)
		}
		// The fragment in flight is not counted. What is over MaxPassed was in the
		// buffers between the two.
		if n := sent.Load(); n < wire.MaxPassed-60000 || n > 2*wire.MaxPassed {
			t.Errorf("%d octets were sent", n)
		}
	}
	t.Run("the call waits", func(t *testing.T) {
		var total atomic.Int64
		s := opened(t, slow(), sending(refusesOne(), func(sent int) int { total.Store(int64(sent)); return 60000 }))
		program, err := s.Browse(t.Context())
		if program != nil || !errors.Is(err, ErrLimit) || !isRefusal(err) {
			t.Errorf("%+v, %v", program, err)
		}
		checkEnd(t, s, &total)
	})
	t.Run("ctx is over", func(t *testing.T) {
		var total atomic.Int64
		returned := make(chan struct{})
		s := opened(t, slow(), sending(refusesOne(), func(sent int) int {
			if total.Store(int64(sent)); sent > pause {
				<-returned
			}
			return 60000
		}))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { foundTooLarge(s); cancel() }()
		program, err := s.Browse(ctx)
		if program != nil || !errors.Is(err, context.Canceled) || s.Err() != nil {
			t.Errorf("%+v, %v; the session: %v", program, err, s.Err())
		}
		close(returned)
		<-s.Done()
		checkEnd(t, s, &total)
	})
	for name, stalls := range map[string]bool{"Close": false, "Close while nothing more comes": true} {
		t.Run(name, func(t *testing.T) {
			closed := make(chan struct{})
			s := opened(t, slow(), sending(refusesOne(), func(sent int) int {
				switch {
				case stalls && sent > maxTypesMessage-1000: // the last fragment made it too large
					<-closed
					return 0
				case sent > pause: // never as much as MaxPassed
					time.Sleep(time.Millisecond)
					return 1
				}
				return 60000
			}))
			browsed := make(chan error, 1)
			go func() {
				_, err := s.Browse(context.Background())
				browsed <- err
			}()
			foundTooLarge(s)
			time.Sleep(20 * time.Millisecond) // the rest of the fragment is read by then
			start := time.Now()
			_ = s.Close()
			close(closed)
			if took := time.Since(start); took > slow().CloseTimeout/2 {
				t.Errorf("Close took %v", took)
			}
			if err := <-browsed; !errors.Is(err, ErrClosed) || !errors.Is(s.Err(), ErrClosed) {
				t.Errorf("Browse: %v; the session: %v", err, s.Err())
			}
		})
	}
}

// Calls at once, some of which end before the reply does: the too large reply is asked
// for once, and nobody gets less by that than one that calls alone.
func TestTogetherTooLargeAtOnce(t *testing.T) {
	for _, known := range []bool{false, true} { // that the types come together
		t.Run(fmt.Sprintf("known %v", known), func(t *testing.T) {
			p := twoBlocks()
			p.together = known
			waiting := make(chan struct{})
			s := opened(t, slow(), sending(p, func(sent int) int {
				if sent <= 1 {
					<-waiting
				}
				if sent > maxTypesMessage+1<<20 {
					return 0
				}
				return 60000
			}))
			if known {
				if _, err := s.Browse(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			p.change(func() {
				p.together = false
				p.answered = func(request, payload string) string {
					switch request {
					case "92000002":
						return refused
					case all:
						return byParts
					}
					return payload
				}
			})
			p.requests()
			var calls sync.WaitGroup
			for i := range 16 {
				calls.Go(func() {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if i%4 == 0 {
						go func() { <-waiting; cancel() }()
					}
					got, err := s.Browse(ctx)
					if i%4 == 0 && errors.Is(err, context.Canceled) {
						return
					}
					if err != nil || got.Blocks[0].Type == nil || got.Areas[2].Type == nil || !errors.Is(got.Blocks[1].Err, ErrLimit) || !isRefusal(got.Blocks[1].Err) {
						t.Errorf("%d: %+v, %v", i, got, err)
					}
				})
			}
			time.Sleep(50 * time.Millisecond) // the others wait for their turn by then, or come later
			close(waiting)
			calls.Wait()
			n := 0
			for _, request := range p.requests() {
				if request == all {
					n++
				}
			}
			if n != 1 || s.Err() != nil {
				t.Errorf("asked for all %d times; the session: %v", n, s.Err())
			}
		})
	}
}

// A session that found the types too large does not ask for them again, also not when the
// program is a smaller one by then. A new session does.
func TestTogetherTooLargeStays(t *testing.T) {
	p := twoBlocks()
	p.together = true
	p.answered = func(request, payload string) string {
		if request == all {
			return allTypes(strings.Repeat("00", maxTypesMessage))
		}
		return payload
	}
	s := opened(t, slow(), p.serve)
	if _, err := s.Browse(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.change(func() { p.answered = nil })
	p.requests()
	got, err := s.Browse(t.Context())
	if err != nil || !errors.Is(got.Blocks[0].Err, ErrLimit) || slices.Contains(p.requests(), all) {
		t.Errorf("the same session: %+v, %v", got, err)
	}
	if got, err = opened(t, slow(), p.serve).Browse(t.Context()); err != nil || got.Blocks[0].Type == nil {
		t.Errorf("a new session: %+v, %v", got, err)
	}
}

// ctx ends while the reply for all types arrives, before or after it is known that it is
// too large. The next call does not ask for it again, and has what comes by an id.
func TestTogetherTooLargeIsRemembered(t *testing.T) {
	for _, known := range []bool{false, true} { // that the types come together
		for _, at := range []int{1 << 20, maxTypesMessage + 1<<20} {
			t.Run(fmt.Sprintf("known %v, after %d MiB", known, at>>20), func(t *testing.T) {
				p := twoBlocks()
				p.together = known
				arrived, returned := make(chan struct{}), make(chan struct{})
				s := opened(t, slow(), sending(p, func(sent int) int {
					if sent > at && sent <= at+60000 {
						close(arrived)
						<-returned
					}
					if sent > maxTypesMessage+2<<20 {
						return 0
					}
					return 60000
				}))
				if known {
					if _, err := s.Browse(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				p.change(func() {
					p.answered = func(request, payload string) string {
						switch request {
						case "92000002":
							return refused
						case all:
							return byParts
						}
						return payload
					}
				})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() {
					<-arrived
					if at > maxTypesMessage {
						foundTooLarge(s)
					}
					cancel()
				}()
				if program, err := s.Browse(ctx); program != nil || !errors.Is(err, context.Canceled) || s.Err() != nil {
					t.Fatalf("%+v, %v; the session: %v", program, err, s.Err())
				}
				if log := p.requests(); log[len(log)-1] != all {
					t.Fatalf("%q", log)
				}
				close(returned)
				for range 2 {
					got, err := s.Browse(t.Context())
					if err != nil || s.Err() != nil {
						t.Fatalf("%v; the session: %v", err, s.Err())
					}
					if log := p.requests(); slices.Contains(log, all) {
						t.Errorf("asked again: %q", log)
					}
					if (got.Blocks[0].Type == nil) != known { // this one comes by its id, when any does
						t.Errorf("%+v", got.Blocks[0])
					}
					if err := got.Blocks[1].Err; !isRefusal(err) || !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "for all types") {
						t.Error(err)
					}
				}
			})
		}
	}
}

// What the log says of the request for all types is true whether the CPU refused one
// before or not.
func TestTogetherIsLogged(t *testing.T) {
	p := twoBlocks()
	p.together = true
	var out bytes.Buffer
	cfg := slow()
	cfg.Logger = slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := opened(t, cfg, p.serve)
	for range 2 {
		if _, err := s.Browse(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	if text := out.String(); strings.Count(text, "asked for all at once\"") != 2 || strings.Contains(text, "refused") {
		t.Error(text)
	}
}

// The same for the list of the blocks, which Read takes when a block is refused.
func TestBlocksTogetherTooLarge(t *testing.T) {
	p := twoBlocks()
	s, program := p.browsed(t)
	v := variables(t, program, "D1.y", "D2.s.x")
	p.change(func() {
		p.answered = func(request, payload string) string {
			switch request {
			case "8a0e0001":
				return refused
			case "00000003":
				return programOf(strings.Repeat("00", maxBrowseMessage))
			}
			return payload
		}
	})
	results, err := s.Read(t.Context(), v...)
	if err != nil || s.Err() != nil || !errors.Is(results[0].Err, ErrStale) || !errors.Is(results[0].Err, ErrLimit) || results[1].Value != int16(3) {
		t.Errorf("%s, %v, %v", outcomes(results), err, s.Err())
	}
}

// The limit for all types is for that reply only, also when another type follows it.
func TestTogetherLimitEnds(t *testing.T) {
	p := twoBlocks()
	large := typeObject(0x92000001, make([]decl, 1)...) + strings.Repeat("00", maxBrowseMessage)
	p.answered = func(request, payload string) string {
		switch request {
		case "92000002":
			return refused
		case "92000001":
			return large
		case all:
			return allTypes(typeObject(0x92000002, p.types[0x92000002]...))
		}
		return payload
	}
	s := opened(t, slow(), p.serve)
	if got, err := s.Browse(t.Context()); got != nil || !errors.Is(err, ErrLimit) || s.Err() == nil {
		t.Errorf("%+v, %v; the session: %v", got, err, s.Err())
	}
}

// A CPU that gave one by its id does so, whatever another call learned meanwhile.
func TestLearn(t *testing.T) {
	s := &Session{}
	for _, step := range []struct{ learned, want way }{
		{together, together}, {unknownWay, unknownWay}, {together, together}, {alone, alone}, {together, alone}, {unknownWay, alone},
	} {
		if s.learn(ofTypes, step.learned); s.way(ofTypes) != step.want || s.way(ofBlocks) != unknownWay {
			t.Errorf("after %d: %d, want %d", step.learned, s.way(ofTypes), step.want)
		}
	}
}

// An area that the CPU does not list among all types is no wrong data: it may have no
// tags. A type that a block names and that is not there is.
func TestTogetherAreaNotListed(t *testing.T) {
	p := twoBlocks()
	p.together = true
	delete(p.types, areas[2].kind)
	delete(p.types, 0x92000002)
	s := opened(t, slow(), p.serve)
	for range 2 {
		got, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for i, a := range got.Areas {
			if i != 2 {
				if a.Type == nil || a.Err != nil {
					t.Errorf("%+v", a)
				}
				continue
			}
			if a.Type != nil || !isRefusal(a.Err) || errors.Is(a.Err, ErrProtocol) || !strings.HasPrefix(a.Err.Error(), "the CPU lists no type for this area, which may have no tags: ") {
				t.Errorf("%+v, %v", a.Type, a.Err)
			}
		}
		if err := got.Blocks[1].Err; !isRefusal(err) || !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "no object 0x92000002 among all types") {
			t.Error(err)
		}
		if listing, err := got.ListedTags(); listing != ListingPartial || errors.Is(err, ErrProtocol) {
			t.Error(listing, err)
		}
	}
}

// A session that knows that the types come together asks for them first, and not for the
// level. That is no way around a refusal: there was none. After one, the level is asked for.
func TestTogetherThenWithoutAccess(t *testing.T) {
	for _, refuses := range []bool{false, true} {
		p := twoBlocks()
		p.together = true
		s, program := p.browsed(t)
		p.change(func() {
			p.level = levelReply(4)
			p.answered = func(request, payload string) string {
				if request == all && refuses {
					return refused
				}
				return payload
			}
		})
		got, err := s.Browse(t.Context())
		log := p.requests()
		if !refuses {
			if err != nil || !reflect.DeepEqual(got, program) || slices.Contains(log, "level") {
				t.Errorf("%+v, %v; %q", got, err, log)
			}
			continue
		}
		checkLogin(t, err, true, nil)
		if log[3] != all || log[len(log)-1] != "level" || got == nil {
			t.Errorf("%q", log)
		}
	}
}

// TestInterruptedAnywhere ends ctx or the connection at each request of Browse and of Read,
// with CPUs that refuse. That end is the error of the call, always: there is no result, and
// nothing that looks like a changed program.
func TestInterruptedAnywhere(t *testing.T) {
	p := twoBlocks()
	_, program := p.browsed(t)
	one, several := variables(t, program, "D1.y"), variables(t, program, "D1.y", "D2.s.x", "D1.s.x")
	calls := map[string]func(context.Context, *Session) (bool, error){
		"Browse": func(ctx context.Context, s *Session) (bool, error) {
			p, err := s.Browse(ctx)
			return p != nil, err
		},
		"Read one": func(ctx context.Context, s *Session) (bool, error) {
			r, err := s.Read(ctx, one...)
			return r != nil, err
		},
		"Read several": func(ctx context.Context, s *Session) (bool, error) {
			r, err := s.Read(ctx, several...)
			return r != nil, err
		},
	}
	refusals := map[string]func(request string) bool{
		"none":           func(string) bool { return false },
		"all by an id":   func(r string) bool { return strings.HasPrefix(r, "9") || strings.HasPrefix(r, "8") },
		"types":          func(r string) bool { return strings.HasPrefix(r, "9") },
		"blocks":         func(r string) bool { return strings.HasPrefix(r, "8") },
		"one of each":    func(r string) bool { return r == "8a0e0001" || r == "92000001" || r == "92000002" },
		"everything":     func(r string) bool { return strings.HasPrefix(r, "9") || strings.HasPrefix(r, "8") || r == all },
		"what is listed": func(r string) bool { return strings.HasPrefix(r, "92") || r == "8a0e0001" },
	}
	for name, call := range calls {
		for which, refuse := range refusals {
			for _, how := range []string{"context", "connection"} {
				asked := 1
				for at := 0; at < asked; at++ {
					p := twoBlocks()
					p.answered = func(request, payload string) string {
						switch {
						case refuse(request):
							return refused
						case request == all:
							types := ""
							for id, decls := range p.types {
								types += typeObject(id, decls...)
							}
							return allTypes(types)
						}
						return payload
					}
					if at == 0 { // how many requests there are
						if _, err := call(t.Context(), opened(t, slow(), p.serve)); err != nil {
							t.Fatal(name, which, err)
						}
						asked = len(p.requests())
					}
					ctx, cancel := context.WithCancel(t.Context())
					returned := make(chan struct{})
					s := opened(t, slow(), func(c *cpu) {
						for n := 0; ; n++ {
							r, err := c.read()
							if err != nil {
								return
							}
							answer := p.answer(r)
							if n == at {
								if how == "connection" {
									return
								}
								cancel()
								<-returned
							}
							c.reply(r, answer)
						}
					})
					result, err := call(ctx, s)
					close(returned)
					cancel()
					log := p.requests()
					where := fmt.Sprintf("%s, refused %s, %s ends at %d of %q", name, which, how, at, log)
					want := map[string]error{"context": context.Canceled, "connection": ErrDisconnected}[how]
					last := which == "everything" && at == asked-1 && log[at] == "level" // the last question, after all that there is
					if !errors.Is(err, want) || result != last {
						t.Errorf("%s: a result %v, %v", where, result, err)
					}
					if (s.Err() == nil) != (how == "context") || len(log) != at+1 {
						t.Errorf("%s: %v", where, s.Err())
					}
				}
			}
		}
	}
}

// The reply for all types has a limit of its own, and takes nothing from that of the
// others: a CPU that gives single types too would lose some. What follows it counts.
func TestTogetherTotals(t *testing.T) {
	p := twoBlocks()
	refuse := map[string]bool{"92000002": true}
	p.answered = func(request, payload string) string {
		if refuse[request] {
			return refused
		}
		if request == all {
			return allTypes(typeObject(0x92000002, p.types[0x92000002]...) + typeObject(0x92000077, make([]decl, 1000)...))
		}
		return payload
	}
	b := newBrowser(opened(t, slow(), p.serve))
	b.octets = maxBrowseOctets - 250
	b.want(0x92000002)
	if err := b.fetchPending(t.Context()); err != nil { // with the type in it, by its id
		t.Error(err)
	}
	if log := p.requests(); !slices.Equal(log, []string{"92000002", "level", all, "92020001"}) {
		t.Errorf("%q", log)
	}
	b.octets = maxBrowseOctets - 10
	b.want(0x92000001)
	if err := b.fetchPending(t.Context()); !errors.Is(err, errTooMuch) {
		t.Error(err)
	}
}

// A type that changes while the values are read, in the reply for all types too.
func TestTogetherStale(t *testing.T) {
	p := twoBlocks()
	p.together = true
	s, program := p.browsed(t)
	v := variables(t, program, "D1.s.x", "D1.y", "D2.s.x")
	p.change(func() {
		p.answered = func(request, payload string) string {
			if strings.HasPrefix(request, "1.9.1") { // after the values, before the comparison
				p.types[0x92020001] = []decl{{name: "x", id: 1, typ: 4}}
			}
			return payload
		}
	})
	for range 2 {
		results, err := s.Read(t.Context(), v...)
		if err != nil || !errors.Is(results[0].Err, ErrStale) || results[1].Value != int16(2) || !errors.Is(results[2].Err, ErrStale) {
			t.Errorf("%s, %v", outcomes(results), err)
		}
	}
}

// The blocks with their names come from the program when the CPU refuses one by its id.
// A list without the block is no value, and says nothing about the next block.
func TestBlocksTogether(t *testing.T) {
	for name, tt := range map[string]struct {
		list string
		want string
	}{
		"refused":      {refused, "refused Explore"},
		"unreadable":   {"00 00000000 05 a2", "for all blocks"},
		"without it":   {programOf(dataBlock(2)), "no object 0x8A0E0001 among all blocks"},
		"twice":        {programOf(dataBlock(1) + dataBlock(1)), "twice among all blocks"},
		"another name": {programOf(strings.Replace(dataBlock(1), "4431", "4439", 1)), `name "D9", and not "D1"`},
		"in a block":   {programOf("a1 8a0e0009 940e 00 00 " + dataBlock(1) + "a2"), "no object 0x8A0E0001 among all blocks"},
		"a blob":       {programOf("a1 8a0e0001 940e 00 00 a3 8169 0014 00 01 41 a2"), "attribute 233 in an unknown form"},
	} {
		t.Run(name, func(t *testing.T) {
			p := ints(1)
			p.level = levelReply(1)
			s, program := p.browsed(t)
			v := variables(t, program, "D1.m0")
			p.change(func() {
				p.answered = func(request, payload string) string {
					switch request {
					case "8a0e0001":
						return refused
					case "00000003":
						return tt.list
					}
					return payload
				}
			})
			results, err := s.Read(t.Context(), v...)
			if r := results[0]; err != nil || r.Value != nil || !errors.Is(r.Err, ErrStale) || !strings.Contains(r.Err.Error(), tt.want) {
				t.Errorf("%s, %v; want %q", outcomes(results), err, tt.want)
			}
			if s.way(ofBlocks) != unknownWay && name != "another name" {
				t.Error("took the list for the way to ask for a block")
			}
		})
	}
}

// Calls at once share what the session knows, and nothing else.
func TestTogetherAtOnce(t *testing.T) {
	p := twoBlocks()
	p.together = true
	_, program := p.browsed(t)
	s := opened(t, slow(), p.serve)
	v := variables(t, program, "D1.s.x", "D2.s.x")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got, err := s.Browse(t.Context()); err != nil || !reflect.DeepEqual(got, program) {
				t.Errorf("%+v, %v", got, err)
			}
		})
		wg.Go(func() {
			if results, err := s.Read(t.Context(), v...); err != nil || outcomes(results) != "int16 1; int16 3" {
				t.Error(outcomes(results), err)
			}
		})
	}
	wg.Wait()
}

// FuzzTypesTogether gives any payload as the reply for all types. What is taken from it
// was directly in the container, once, and is a type.
func FuzzTypesTogether(f *testing.F) {
	good := typeObject(typeOfBlock, decl{name: "x", id: 9, typ: 5})
	for _, in := range []string{
		allTypes(""), allTypes(good), allTypes(good + good), allTypes("a1 92000077 837f 20 00 " + good + "a2 "),
		allTypes(typeObject(1, decl{name: "a", id: 1, typ: 5, dims: []Dimension{{0, 2}}}) + good), programOf(dataBlock(1)),
	} {
		f.Add(unhex(in))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		objects, err := wire.DecodeTypes(in)
		if err != nil {
			return
		}
		types, err := inside(objects, ofTypes)
		if err != nil {
			if types != nil {
				t.Errorf("%x: %v and %v", in, types, err)
			}
			return
		}
		if len(objects) == 0 || objects[0].ID != wire.TypesID {
			t.Errorf("%x: types of another object", in)
		}
		for id := range types {
			n := 0
			for _, o := range objects[1:] {
				if o.ID == id && o.Depth == 1 {
					n++
				}
			}
			o, err := (&asked{all: types}).get(ofTypes, id)
			if err == nil && (n != 1 || o.ID != id || o.Class != classType || len(o.Members) != len(o.Names)) || n == 0 {
				t.Errorf("%x: %+v, %d times", in, o, n)
			}
			if err != nil && !errors.Is(err, ErrProtocol) && !errors.Is(err, ErrLimit) {
				t.Errorf("%x: %v", in, err)
			}
			var key [4]byte
			binary.BigEndian.PutUint32(key[:], id)
			if !strings.Contains(string(in), string(key[:])) {
				t.Errorf("%x: type %08x from nowhere", in, id)
			}
		}
	})
}
