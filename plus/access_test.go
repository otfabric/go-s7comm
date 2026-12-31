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

// A protected CPU never gives an empty Program without an error, whatever it says
// about its level.
func TestBrowseWithoutAccess(t *testing.T) {
	for name, level := range levels {
		t.Run(name, func(t *testing.T) {
			for what, list := range map[string]string{"refused": refused, "empty": programOf("")} {
				p := &plant{level: level.reply}
				p.answered = func(request, payload string) string {
					if request == "00000003" {
						return list
					}
					return payload
				}
				s := opened(t, slow(), p.serve)
				program, err := s.Browse(t.Context())
				if program != nil || err == nil || s.Err() != nil {
					t.Fatalf("%s: %+v, %v; the session: %v", what, program, err, s.Err())
				}
				checkLogin(t, err, level.login, map[string]error{"empty": ErrNoBlocks}[what])
				if log := p.requests(); !slices.Equal(log, []string{"00000003", "level"}) {
					t.Errorf("%s: requests: %q", what, log)
				}
			}

			// It lists its blocks, and refuses everything else.
			p := oneBlock(decl{name: "x", id: 9, typ: 5})
			p.level, p.types = level.reply, nil
			program, err := opened(t, slow(), p.serve).Browse(t.Context())
			if level.login {
				if program != nil {
					t.Errorf("%+v", program)
				}
				checkLogin(t, err, true, nil)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			checkLogin(t, program.Blocks[0].Err, false, nil)
			for _, a := range program.Areas {
				checkLogin(t, a.Err, false, nil)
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
		if slices.Contains(p.requests(), "level") {
			t.Error("asked for the level without a reason")
		}
	}
}

// Nothing understood is not nothing allowed.
func TestBrowseNotUnderstoodIsNotRefused(t *testing.T) {
	p := oneBlock(decl{name: "x", id: 9, typ: 5})
	p.level = levelReply(4)
	p.answered = func(request, payload string) string {
		if request == "level" || request == "00000003" || strings.HasSuffix(request, ".1") {
			return payload
		}
		return "00 00000219 05 a2"
	}
	program, err := opened(t, slow(), p.serve).Browse(t.Context())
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
					if results != nil {
						t.Errorf("%s: %s", what, outcomes(results))
					}
					checkLogin(t, err, true, nil)
					continue
				}
				if err != nil || len(results) != 2 {
					t.Fatalf("%s: %d, %v", what, len(results), err)
				}
				for _, r := range results {
					if r.Value != nil {
						t.Errorf("%s: %s", what, outcomes(results))
					}
					checkLogin(t, r.Err, false, nil)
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

// The context or the session ends while the level is asked for. That is the error
// then, and not the refusal before it.
func TestWithoutAccessInterrupted(t *testing.T) {
	for name, want := range map[string]error{"context": context.Canceled, "connection": ErrDisconnected} {
		for _, call := range []string{"browse", "read"} {
			t.Run(call+" "+name, func(t *testing.T) {
				p := ints(1)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned := make(chan struct{})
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
				v := variables(t, program, "D1.m0")
				p.change(func() { p.answered = func(string, string) string { return refused } })
				if call == "browse" {
					program, err = s.Browse(ctx)
					if program != nil {
						t.Errorf("%+v", program)
					}
				} else {
					var results []Result
					if results, err = s.Read(ctx, v...); results != nil {
						t.Error(outcomes(results))
					}
				}
				close(returned)
				if !errors.Is(err, want) || errors.Is(err, ErrAuthenticationRequired) {
					t.Errorf("%v; want %v", err, want)
				}
			})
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
