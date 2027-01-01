// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// levelReply is the reply with a level, in the layout of the recordings.
func levelReply(number uint32) string {
	return "00 00 0004" + vlq(uint64(number), false) + "05 00000000"
}

// refusedCodes are what CPUs are said to have answered without a login, each by one
// report: a CPU 1211C, a SINUMERIK, and the simulator s7commplus-aleph-us where no
// protection is set. The second has neither bit 63 nor a negative code.
var refusedCodes = []uint64{0xAFF483000269FF9C, 0x2027800000A10013, 0x4000000000000001}

func TestAccess(t *testing.T) {
	for number, want := range map[uint32]string{
		1: "full access", 2: "read access", 3: "HMI access", 4: "no access",
		0: "unknown access level 0", 5: "unknown access level 5", 0x104: "unknown access level 260",
		0xFFFFFFFF: "unknown access level 4294967295",
	} {
		p := ints(1)
		p.level = levelReply(number)
		s := opened(t, slow(), p.serve)
		a, err := s.Access(t.Context())
		if err != nil || a.String() != want || a.Number != number || (a.Level == AccessUnknown) != (number < 1 || number > 4) {
			t.Errorf("%d: %+v (%s), %v; want %s", number, a, a, err, want)
		}
		if log := p.requests(); !slices.Equal(log, []string{"level"}) {
			t.Errorf("requests: %q", log)
		}
	}
}

// An Access that nobody has filled in is no level, and not the number 0 of a CPU.
func TestAccessZeroValue(t *testing.T) {
	var a Access
	if slices.Contains([]AccessLevel{AccessFull, AccessRead, AccessHMI, AccessNone, AccessUnknown}, a.Level) || a == accessOf(0) {
		t.Errorf("%+v", a)
	}
	if a.String() != "no access level known" {
		t.Error(a)
	}
}

func TestAccessNotReported(t *testing.T) {
	tests := map[string]struct {
		reply   string
		refused uint64
		want    error
	}{
		"something else than the level": {"0000 1002 14 2624ca79f831c10315161da129e382509eaafbaa 03 00000000", 0, ErrProtocol},
		"no value":                      {"0000 0000 05 00000000", 0, ErrProtocol},
		"cut off":                       {"0000 0004", 0, ErrProtocol},
		"empty":                         {"", 0, ErrProtocol},
	}
	for _, code := range refusedCodes {
		tests[fmt.Sprintf("refused with %X", code)] = struct {
			reply   string
			refused uint64
			want    error
		}{vlq(code, false) + "05 00000000", code, nil}
		// A level behind such a value does not count.
		tests[fmt.Sprintf("refused with %X and a level", code)] = struct {
			reply   string
			refused uint64
			want    error
		}{vlq(code, false) + "00 0004 01 05 00000000", code, nil}
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := opened(t, slow(), func(c *cpu) {
				c.reply(c.expect(wire.FuncGetVarSubStreamed), tt.reply)
				c.reply(c.expect(wire.FuncGetVarSubStreamed), levelReply(3))
				c.delete()
			})
			a, err := s.Access(t.Context())
			if a != (Access{}) || !errors.Is(err, ErrNoAccessLevel) || errors.Is(err, ErrAuthenticationRequired) || !strings.HasPrefix(err.Error(), "s7commplus: access level: ") {
				t.Fatalf("%+v, %v", a, err)
			}
			if refused := (*RefusedError)(nil); errors.As(err, &refused) != (tt.refused != 0) || refused != nil && (refused.Return != tt.refused || refused.Request != "GetVarSubStreamed") {
				t.Errorf("%v, %+v", err, refused)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("%v; want %v", err, tt.want)
			}
			if a, err := s.Access(t.Context()); err != nil || a.Level != AccessHMI { // the session goes on
				t.Errorf("%+v, %v", a, err)
			}
		})
	}
}

func TestAccessEnds(t *testing.T) {
	asked, answer := make(chan struct{}), make(chan struct{})
	s := opened(t, slow(), func(c *cpu) {
		r := c.expect(wire.FuncGetVarSubStreamed)
		close(asked)
		<-answer
		c.reply(r, levelReply(1)) // too late
		c.reply(c.expect(wire.FuncGetVarSubStreamed), levelReply(3))
		c.expect(wire.FuncGetVarSubStreamed)
	})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-asked; cancel() }()
	if a, err := s.Access(ctx); a != (Access{}) || !errors.Is(err, context.Canceled) || errors.Is(err, ErrNoAccessLevel) {
		t.Errorf("cancelled: %+v, %v", a, err)
	}
	close(answer)
	if a, err := s.Access(t.Context()); err != nil || a.Level != AccessHMI {
		t.Errorf("after the late reply: %+v, %v", a, err)
	}
	if a, err := s.Access(t.Context()); a != (Access{}) || !errors.Is(err, ErrDisconnected) || errors.Is(err, ErrNoAccessLevel) {
		t.Errorf("connection lost: %+v, %v", a, err)
	}

	p := ints(1)
	s = opened(t, slow(), p.serve)
	_ = s.Close()
	if a, err := s.Access(t.Context()); a != (Access{}) || !errors.Is(err, ErrClosed) || errors.Is(err, ErrNoAccessLevel) {
		t.Errorf("closed: %+v, %v", a, err)
	}
}

func TestAccessBesideOthers(t *testing.T) {
	p := ints(20)
	p.level = levelReply(3)
	s, program := p.browsed(t)
	v := variables(t, program, numbered(20)...)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if a, err := s.Access(t.Context()); err != nil || a.Level != AccessHMI {
				t.Errorf("%+v, %v", a, err)
			}
		})
		wg.Go(func() {
			if results, err := s.Read(t.Context(), v...); err != nil || results[19].Value != int16(19) {
				t.Error(outcomes(results), err)
			}
		})
	}
	wg.Wait()
}

// levels are the replies to a request for the level, with whether they say that a
// login is needed. Only one does.
var levels = map[string]struct {
	reply string
	login bool
}{
	"level 1":              {levelReply(1), false},
	"level 2":              {levelReply(2), false},
	"level 3":              {levelReply(3), false},
	"level 4":              {levelReply(4), true},
	"level 0":              {levelReply(0), false},
	"level 5":              {levelReply(5), false},
	"refused":              {"", false},
	"refused as a CPU did": {vlq(refusedCodes[0], false) + "05 00000000", false},
	"no level":             {"0000 0000 05 00000000", false},
}

// checkLogin checks the error of a call in which nothing came: it is the refusal
// always, and that a login is needed when the level says so.
func checkLogin(t *testing.T, err error, login bool, reason error) {
	t.Helper()
	refused := (*RefusedError)(nil)
	if reason != nil && !errors.Is(err, reason) || reason == nil && (!errors.As(err, &refused) || refused.Return != 0xA2019A00019CFF89) {
		t.Errorf("%v: not what the CPU answered", err)
	}
	if errors.Is(err, ErrAuthenticationRequired) != login || login && !strings.Contains(err.Error(), "does not log in") {
		t.Errorf("%v; login needed: %v", err, login)
	}
}

// A CPU that refuses the list, shows nothing, or lists its blocks and refuses the rest.
// The first two are errors at every level. What the CPU did list is always there.
func TestBrowseWithoutAccess(t *testing.T) {
	for name, level := range levels {
		t.Run(name, func(t *testing.T) {
			rest := []string{"90060000", "90030000", "90020000", "90010000"}
			asked := append([]string{"00000003", "90050000", "level", "00000219"}, rest...)
			if level.login { // the refusal is the answer
				asked = append([]string{"00000003", "90050000", "level"}, rest...)
			}
			for what, list := range map[string]string{"refused": refused, "empty": programOf(""), "empty with empty areas": programOf("")} {
				p := &plant{level: level.reply}
				requests := asked
				switch what {
				case "refused":
					requests = []string{asked[0], "level"}
				case "empty with empty areas":
					requests = append([]string{"00000003", "90050000"}, append(slices.Clone(rest), "level")...)
					p.types = map[uint32][]decl{}
					for _, a := range areas {
						p.types[a.kind] = nil
					}
				}
				p.answered = func(request, payload string) string {
					if request == "00000003" {
						return list
					}
					return payload
				}
				s := opened(t, slow(), p.serve)
				program, err := s.Browse(t.Context())
				if (program == nil) != (what == "refused") || err == nil || s.Err() != nil {
					t.Fatalf("%s: %+v, %v; the session: %v", what, program, err, s.Err())
				}
				if program != nil {
					for _, a := range program.Areas {
						if isRefusal(a.Err) != (what == "empty") || errors.Is(a.Err, ErrAuthenticationRequired) != (what == "empty" && level.login) {
							t.Errorf("%s: %s: %v", what, a.Name, a.Err)
						}
					}
				}
				checkLogin(t, err, level.login, map[string]error{"empty": ErrEmptyProgram, "empty with empty areas": ErrEmptyProgram}[what])
				if isRefusal(err) != (what != "empty with empty areas") {
					t.Errorf("%s: %v", what, err)
				}
				if log := p.requests(); !slices.Equal(log, requests) {
					t.Errorf("%s: requests: %q", what, log)
				}
			}

			// It lists its blocks, and refuses everything else.
			p := oneBlock(decl{name: "x", id: 9, typ: 5})
			p.level, p.types = level.reply, nil
			program, err := opened(t, slow(), p.serve).Browse(t.Context())
			if (err != nil) != level.login {
				t.Fatal(err)
			}
			if level.login {
				checkLogin(t, err, true, nil)
			}
			checkLogin(t, program.Blocks[0].Err, level.login, nil)
			for _, a := range program.Areas {
				checkLogin(t, a.Err, level.login, nil)
			}
		})
	}
}

// One type is enough for a result, at any level. What is refused in it has its own
// error, which says nothing about a login.
func TestBrowseWithSomeAccess(t *testing.T) {
	for _, id := range []uint32{typeOfBlock, 0x90030000} {
		p := oneBlock(decl{name: "x", id: 9, typ: 5})
		p.level = levelReply(4)
		p.types = map[uint32][]decl{id: p.types[typeOfBlock]}
		program, err := opened(t, slow(), p.serve).Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if (program.Blocks[0].Err == nil) != (id == typeOfBlock) || (program.Areas[2].Err == nil) == (id == typeOfBlock) {
			t.Errorf("%08x: %+v", id, program)
		}
		checkLogin(t, program.Areas[0].Err, false, nil)
		// The type of the block comes first. When that is refused, the level says that
		// the CPU is not to be asked for all types together.
		want := []string{"00000003", "1.1", "92000001", "90050000", "90060000", "90030000", "90020000", "90010000"}
		if id != typeOfBlock {
			want = slices.Insert(want, 3, "level")
		}
		if log := p.requests(); !slices.Equal(log, want) {
			t.Errorf("%08x: requests: %q", id, log)
		}
	}
}

// Limitation: a CPU that lists no block and shows tags gives a Program without blocks
// and without an error, at every level. It may have none or hide them: nothing in it
// says which.
func TestBrowseLimitationHiddenBlocks(t *testing.T) {
	for name, level := range levels {
		p := &plant{level: level.reply, types: map[uint32][]decl{0x90030000: {{name: "Motor", id: 9, typ: 1}}}}
		program, err := opened(t, slow(), p.serve).Browse(t.Context())
		if err != nil || len(program.Blocks) != 0 || len(program.Areas) != len(areas) || program.Areas[2].Type.Members[0].Name != "Motor" {
			t.Fatalf("%s: %+v, %v", name, program, err)
		}
		checkLogin(t, program.Areas[0].Err, false, nil)
		want := []string{"00000003", "90050000", "level", "00000219", "90060000", "90030000", "90020000", "90010000"}
		if level.login {
			want = slices.Delete(want, 3, 4)
		}
		if log := p.requests(); !slices.Equal(log, want) {
			t.Errorf("%s: requests: %q", name, log)
		}
	}
}

// A list that cannot be read is no refusal, at level 4 either.
func TestBrowseListNotUnderstood(t *testing.T) {
	p := &plant{level: levelReply(4), answered: func(request, payload string) string {
		if request == "00000003" {
			return "00 00000219 05 a2"
		}
		return payload
	}}
	program, err := opened(t, slow(), p.serve).Browse(t.Context())
	if program != nil || !errors.Is(err, ErrProtocol) || errors.Is(err, ErrAuthenticationRequired) || errors.Is(err, ErrEmptyProgram) || isRefusal(err) {
		t.Errorf("%+v, %v", program, err)
	}
	if log := p.requests(); !slices.Equal(log, []string{"00000003"}) {
		t.Errorf("requests: %q", log)
	}
}

// What was too large did come, and so did what was not expected. A refusal beside it
// is kept, and of each kind the first.
func TestGivenSee(t *testing.T) {
	first, second := &RefusedError{Return: 1}, &RefusedError{Return: 2}
	for _, unclear := range []error{ErrLimit, ErrProtocol, ErrValue, ErrStale} {
		g := given{}
		for _, err := range []error{ErrNoType, first, unclear, second, fmt.Errorf("another %w", ErrProtocol)} {
			g.see(err)
		}
		if g.types || g.unclear != unclear || g.refusal != error(first) {
			t.Errorf("%v: %+v", unclear, g)
		}
	}
}

// With no block and no tag, the error has all of it: that, what the CPU refused, what
// is not understood, and the missing login when the level says so.
func TestBrowseEmptyErrorComposition(t *testing.T) {
	for name, level := range levels {
		p := &plant{level: level.reply, answered: func(request, payload string) string {
			if request == "90010000" { // the last of the areas that is asked for
				return "00 00000219 05 a2"
			}
			return payload
		}}
		program, err := opened(t, slow(), p.serve).Browse(t.Context())
		if program == nil || !errors.Is(err, ErrEmptyProgram) || !errors.Is(err, ErrProtocol) || !isRefusal(err) || errors.Is(err, ErrAuthenticationRequired) != level.login {
			t.Errorf("%s: %+v, %v", name, program, err)
		}
	}
}

// The error has the first refusal, and not a later one.
func TestWithoutAccessFirstRefusal(t *testing.T) {
	p := ints(3)
	p.level = levelReply(4)
	s, program := p.browsed(t)
	v := variables(t, program, numbered(3)...)
	n := uint64(0)
	p.change(func() {
		p.answered = func(request, payload string) string {
			if request == "level" || request == "00000003" {
				return payload
			}
			n++
			return vlq(1<<62|n, false) + "00 00 05 00000000"
		}
	})
	_, err := s.Read(t.Context(), v...)
	refused := (*RefusedError)(nil)
	// The first request was for all of them, and Read asked again for each.
	if !errors.Is(err, ErrAuthenticationRequired) || !errors.As(err, &refused) || refused.Return != 1<<62|2 {
		t.Errorf("Read: %v, %d refusals", err, n)
	}
	p.change(func() { n = 0 })
	if _, err = s.Browse(t.Context()); !errors.Is(err, ErrAuthenticationRequired) || !errors.As(err, &refused) || refused.Return != 1<<62|1 {
		t.Errorf("Browse: %v, %d refusals", err, n)
	}
}

// A type that came and is not understood is beside types that were refused. Neither
// hides the other, and Browse has a result: something came.
func TestBrowseErrorComposition(t *testing.T) {
	const unreadable = "00 00000219 05 a2"
	for name, level := range levels {
		for what, reply := range map[string][2]string{
			"the type of a block":  {"92000001", unreadable},
			"the type of an area":  {"90010000", unreadable},
			"the number of a type": {"1.1", unreadable},
			"another type":         {"92000001", typeWith(5, intMember())},
		} {
			p := oneBlock(decl{name: "x", id: 9, typ: 5})
			p.level, p.types = level.reply, nil
			p.answered = func(request, payload string) string {
				if request == reply[0] {
					return reply[1]
				}
				return payload
			}
			program, err := opened(t, slow(), p.serve).Browse(t.Context())
			if err != nil {
				t.Fatalf("%s, %s: %v", name, what, err)
			}
			unclear := 0
			for _, err := range []error{program.Blocks[0].Err, program.Areas[0].Err, program.Areas[1].Err, program.Areas[2].Err, program.Areas[3].Err, program.Areas[4].Err} {
				if errors.Is(err, ErrProtocol) {
					unclear++
					if errors.Is(err, ErrAuthenticationRequired) || isRefusal(err) {
						t.Errorf("%s, %s: %v", name, what, err)
					}
					continue
				}
				checkLogin(t, err, level.login, nil)
			}
			if unclear != 1 {
				t.Errorf("%s, %s: %d are not understood: %+v", name, what, unclear, program)
			}
		}
	}

	// A block can have a problem of its own beside the refusal of its type.
	p := oneBlock(decl{name: "x", id: 9, typ: 5})
	p.level, p.types = levelReply(4), nil
	p.answered = func(request, payload string) string {
		if request == "00000003" {
			return programOf(strings.Replace(dataBlock(1), "a2", dataBlock(2)+"a2", 1)) // with an object inside
		}
		return payload
	}
	program, err := opened(t, slow(), p.serve).Browse(t.Context())
	if !errors.Is(err, ErrAuthenticationRequired) || program == nil {
		t.Fatal(program, err)
	}
	if err := program.Blocks[0].Err; !errors.Is(err, ErrProtocol) || !errors.Is(err, ErrAuthenticationRequired) || !isRefusal(err) {
		t.Error(err)
	}

	// Nothing was refused: there is no reason to ask for the level.
	p = oneBlock(decl{name: "x", id: 9, typ: 5})
	p.level = levelReply(4)
	p.answered = func(request, payload string) string {
		if request == "level" || request == "00000003" || strings.HasSuffix(request, ".1") {
			return payload
		}
		return unreadable
	}
	program, err = opened(t, slow(), p.serve).Browse(t.Context())
	if err != nil || !errors.Is(program.Blocks[0].Err, ErrProtocol) {
		t.Errorf("%+v, %v", program, err)
	}
	if slices.Contains(p.requests(), "level") {
		t.Error("asked for the level without a reason")
	}
}

func TestReadWithoutAccess(t *testing.T) {
	for name, level := range levels {
		t.Run(name, func(t *testing.T) {
			for what, reply := range map[string]string{
				"as a whole": refused,
				"each":       "9089f0808082b48013 00 01 d180b3a08086b9ff89 02 d180b3a08086b9ff89 00 05 00000000",
			} {
				p := ints(2)
				p.level = level.reply
				s, program := p.browsed(t)
				p.change(func() {
					p.reply = func(items []string) (string, bool) { return reply, len(items) == 2 || what == "as a whole" }
				})
				results, err := s.Read(t.Context(), variables(t, program, numbered(2)...)...)
				if log := p.requests(); log[len(log)-1] != "level" {
					t.Errorf("%s: requests: %q", what, log)
				}
				if level.login {
					checkLogin(t, err, true, nil)
				}
				if (err != nil) != level.login || len(results) != 2 {
					t.Fatalf("%s: %d, %v", what, len(results), err)
				}
				for _, r := range results {
					if r.Value != nil {
						t.Errorf("%s: %s", what, outcomes(results))
					}
					checkLogin(t, r.Err, level.login, nil)
				}
			}
		})
	}
}

// One value is enough for a result, and an item that is refused beside it keeps its
// own error. Nor is the level asked for when nothing was refused.
func TestReadWithSomeAccess(t *testing.T) {
	p := ints(2)
	p.level = levelReply(4)
	delete(p.values, "1.101")
	s, program := p.browsed(t)
	v := variables(t, program, numbered(2)...)
	results, err := s.Read(t.Context(), v...)
	if err != nil || results[0].Value != int16(0) {
		t.Fatal(outcomes(results), err)
	}
	if refused := (*RefusedError)(nil); !errors.As(results[1].Err, &refused) || errors.Is(results[1].Err, ErrAuthenticationRequired) {
		t.Error(results[1].Err)
	}
	p.values["1.100"] = "0004 01" // a value of another type
	if results, err = s.Read(t.Context(), v[0]); err != nil || !errors.Is(results[0].Err, ErrValue) {
		t.Error(outcomes(results), err)
	}
	if results, err = s.Read(t.Context()); err != nil || len(results) != 0 {
		t.Error(outcomes(results), err)
	}
	if slices.Contains(p.requests(), "level") {
		t.Error("asked for the level without a reason")
	}
}

// What was refused at a level that needs a login, beside a value that came and was
// dropped: a program finds both with errors.Is and errors.As. Neither takes the place
// of the other, and the results are never lost. Only level 4 says that a login is
// needed, whatever the refusal is.
func TestReadErrorComposition(t *testing.T) {
	tests := map[string]struct {
		change func(p *plant)
		want   error
		both   bool // the first variable has the refusal too
	}{
		"another name of the block, ErrStale": {func(p *plant) { p.names[1] = "Other" }, ErrStale, false},
		"another type, ErrValue":              {func(p *plant) { p.values["1.100"] = "0004 01" }, ErrValue, false},
		"no answer for it, ErrProtocol":       {func(p *plant) { p.values["1.100"] = "" }, ErrProtocol, false},
		"description refused, ErrStale": {func(p *plant) {
			p.answered = func(request, payload string) string {
				if request == "level" || strings.HasPrefix(request, "1.") {
					return payload
				}
				return refused
			}
		}, ErrStale, true},
	}
	for name, tt := range tests {
		for of, level := range levels {
			for count := 1; count <= 2; count++ {
				t.Run(fmt.Sprintf("%s, %s, %d", name, of, count), func(t *testing.T) {
					p := ints(2)
					p.level = level.reply
					delete(p.values, "1.101") // the second one is refused
					s, program := p.browsed(t)
					v := variables(t, program, numbered(count)...)
					p.change(func() { tt.change(p) })
					results, err := s.Read(t.Context(), v...)
					if err != nil || len(results) != count {
						t.Fatal(outcomes(results), err)
					}
					first := results[0]
					if first.Value != nil || !errors.Is(first.Err, tt.want) || isRefusal(first.Err) != tt.both || errors.Is(first.Err, ErrAuthenticationRequired) != (tt.both && level.login) {
						t.Error(first.Err)
					}
					if count == 2 {
						if err := results[1].Err; !isRefusal(err) || errors.Is(err, ErrAuthenticationRequired) != level.login || errors.Is(err, tt.want) {
							t.Error(err)
						}
					}
					if asked := slices.Contains(p.requests(), "level"); asked != (tt.both || count == 2) {
						t.Errorf("asked for the level: %v", asked)
					}
				})
			}
		}
	}
}

// A variable that Program.Variable did not make keeps its own error beside a refusal,
// and is nothing that the CPU gave.
func TestReadErrorCompositionWithoutAName(t *testing.T) {
	p := ints(1)
	p.level = levelReply(4)
	clear(p.values)
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), nil, variables(t, program, "D1.m0")[0])
	if !errors.Is(err, ErrAuthenticationRequired) || !errors.Is(results[0].Err, ErrName) || errors.Is(results[0].Err, ErrAuthenticationRequired) || !errors.Is(results[1].Err, ErrAuthenticationRequired) {
		t.Error(outcomes(results), err)
	}
}

// The context or the session ends while the level is asked for. The error has that and
// the refusal before it, and what was found until then comes with it: the level was
// the last question.
func TestWithoutAccessInterrupted(t *testing.T) {
	for name, want := range map[string]error{"context": context.Canceled, "connection": ErrDisconnected} {
		for _, call := range []string{"browse", "browse list", "read", "read stale"} {
			t.Run(call+" "+name, func(t *testing.T) {
				p := ints(2)
				delete(p.values, "1.101")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned := make(chan struct{})
				release := sync.OnceFunc(func() { close(returned) })
				defer release() // also when the test fails before
				s := opened(t, slow(), func(c *cpu) {
					for {
						r, err := c.read()
						if err != nil {
							return
						}
						if r.function == wire.FuncGetVarSubStreamed {
							if name == "connection" {
								return
							}
							cancel()
							<-returned
							c.reply(r, levelReply(4)) // too late
							p.serve(c)
							return
						}
						c.reply(r, p.answer(r))
					}
				})
				program, err := s.Browse(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				v := variables(t, program, numbered(2)...)
				p.change(func() {
					if call == "read stale" {
						p.names[1] = "Other"
						return
					}
					p.answered = func(request, payload string) string {
						if call == "browse" && request == "00000003" {
							return payload
						}
						return refused
					}
				})
				var kept []error
				switch call {
				case "browse", "browse list":
					program, err = s.Browse(ctx)
					if (program != nil) != (call == "browse") {
						t.Fatalf("%+v", program)
					}
					if program != nil {
						kept = []error{program.Blocks[0].Err, program.Areas[4].Err}
					}
				default:
					var results []Result
					if results, err = s.Read(ctx, v...); len(results) != 2 {
						t.Fatal(outcomes(results), err)
					}
					kept = []error{results[1].Err}
					if call == "read stale" != errors.Is(results[0].Err, ErrStale) {
						t.Error(results[0].Err)
					}
				}
				release()
				if !errors.Is(err, want) || !isRefusal(err) || errors.Is(err, ErrAuthenticationRequired) {
					t.Errorf("%v; want %v and the refusal", err, want)
				}
				for _, err := range kept {
					checkLogin(t, err, false, func() error {
						if call == "read stale" { // another code than that of refused
							return err
						}
						return nil
					}())
				}
			})
		}
	}
}

// replied is a context that holds a request between its reply and the end of its wait,
// until the session is over.
type replied struct {
	context.Context
	asked, ended <-chan struct{}
}

func (c replied) Done() <-chan struct{} {
	select {
	case <-c.asked:
		<-c.ended
	default:
	}
	return c.Context.Done()
}

// A CPU that refuses the level and is gone. When the session is over by the time that
// the refusal is looked at, the error is why it ended, and not the second refusal. The
// first is beside it.
func TestLevelRefusedAndGone(t *testing.T) {
	const tries = 100
	for range tries {
		asked := make(chan struct{})
		s := opened(t, pinned(), func(c *cpu) {
			r := c.expect(wire.FuncGetVarSubStreamed)
			close(asked)
			c.reply(r, refused)
		})
		first := &RefusedError{Request: "first"}
		needed, err := newBrowser(s).needsLogin(replied{t.Context(), asked, s.Done()}, first)
		if needed {
			t.Fatal("no level says so")
		}
		if err == nil {
			continue // the session was not yet over
		}
		if want := s.Err().Error() + "; before that: " + first.Error(); !errors.Is(err, ErrDisconnected) || !errors.Is(err, first) || err.Error() != want {
			t.Errorf("%v; want %s", err, want)
		}
		return
	}
	t.Errorf("the session was never over in time, in %d tries", tries)
}

// The same for a whole call. Whenever the session ends, before or after the look at the
// level, the error has the refusal of what was asked for.
func TestRefusedAndGoneKeepsTheRefusal(t *testing.T) {
	for _, level := range []string{refused, levelReply(4)} {
		for range 40 {
			s := opened(t, pinned(), func(c *cpu) {
				c.reply(c.expect(wire.FuncExplore), refused)
				c.reply(c.expect(wire.FuncGetVarSubStreamed), level)
			})
			if _, err := s.Browse(t.Context()); !isRefusal(err) || errors.Is(err, ErrAuthenticationRequired) && level == refused {
				t.Fatal(err)
			}
		}
	}
}

// Nothing but the requests of this package is sent to a CPU that needs a login:
// no request for a challenge, and no other session.
func TestNothingElseIsTriedWithoutAccess(t *testing.T) {
	var got []string
	done := make(chan struct{})
	s := opened(t, slow(), func(c *cpu) {
		defer close(done)
		for {
			r, err := c.read()
			if err != nil {
				return
			}
			got = append(got, r.function.String())
			c.reply(r, map[wire.Function]string{wire.FuncGetVarSubStreamed: levelReply(4), wire.FuncDeleteObject: "00"}[r.function]+
				map[wire.Function]string{wire.FuncExplore: refused}[r.function])
			if r.function == wire.FuncGetVarSubStreamed && !slices.Equal(r.payload, wire.ReadAccessLevel(0, testSession, 2)[14:]) {
				t.Errorf("a request for something else than the level: %x", r.payload)
			}
		}
	})
	if _, err := s.Browse(t.Context()); !errors.Is(err, ErrAuthenticationRequired) {
		t.Error(err)
	}
	if s.Err() != nil {
		t.Error("the session ended")
	}
	_ = s.Close()
	<-done
	if want := []string{"Explore", "GetVarSubStreamed", "DeleteObject"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// Limitation: the level is only what the CPU says. A CPU that says "full access" and
// refuses everything, or "no access" and refuses nothing, is reported as it is, and
// is not found out.
func TestAccessLimitationNotVerified(t *testing.T) {
	p := ints(1)
	p.level = levelReply(4)
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, "D1.m0")...)
	if err != nil || results[0].Value != int16(0) {
		t.Error(outcomes(results), err)
	}
	if a, err := s.Access(t.Context()); err != nil || a.Level != AccessNone {
		t.Errorf("%+v, %v", a, err)
	}
	p.change(func() {
		p.level, p.answered = levelReply(1), func(request, payload string) string {
			if request == "level" {
				return payload
			}
			return refused
		}
	})
	if _, err := s.Browse(t.Context()); err == nil || errors.Is(err, ErrAuthenticationRequired) {
		t.Error(err)
	}
	if a, err := s.Access(t.Context()); err != nil || a.Level != AccessFull {
		t.Errorf("%+v, %v", a, err)
	}
}

// Limitation: the level is that of one moment. Nothing tells when it changes.
func TestAccessLimitationOfOneMoment(t *testing.T) {
	p := ints(1)
	p.level = levelReply(3)
	s, _ := p.browsed(t)
	before, err := s.Access(t.Context())
	p.change(func() { p.level = levelReply(4) })
	after, err2 := s.Access(t.Context())
	if err != nil || err2 != nil || before.Level != AccessHMI || after.Level != AccessNone {
		t.Errorf("%+v, %v; %+v, %v", before, err, after, err2)
	}
}

// The connection and the access level say nothing about each other.
func TestAccessIsNotTheConnection(t *testing.T) {
	anyone := slow()
	anyone.PinnedSHA256, anyone.InsecureAcceptAnyCertificate = nil, true
	for _, checked := range []bool{true, false} {
		for number, want := range map[uint32]AccessLevel{1: AccessFull, 4: AccessNone, 0: AccessUnknown} {
			cfg := slow()
			if !checked {
				cfg = anyone
			}
			p := ints(1)
			p.level = levelReply(number)
			s := opened(t, cfg, p.serve)
			a, err := s.Access(t.Context())
			if err != nil || a.Level != want || s.Info().CertificateChecked != checked {
				t.Errorf("checked %v, level %d: %+v, %v, %+v", checked, number, a, err, s.Info())
			}
		}
	}
}
