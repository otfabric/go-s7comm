// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// sender is a plant that has subscriptions. It sends the first values behind the reply to
// each creation. A test has it send everything else.
type sender struct {
	*plant
	c     *cpu
	ended string // the request that deletes the session
	// created has the requests for a subscription, and deleted the ids in those that delete one.
	created, deleted []string
	// reply, when set, answers the creation of subscription n, counted from 1, in place of
	// the sender. What it returns is the payload of the reply, or "" for no reply.
	create func(n int, id uint32) string
	// silent keeps the first values back.
	silent bool
	// remove is the same for a deletion. The default says yes.
	remove func(id uint32) string
}

const firstSubscription = 0x70001040

func created(id uint32) string { return "00 01" + vlq(uint64(id), false) + "05 00000000" }

func (p *sender) serve(c *cpu) {
	p.change(func() { p.c = c })
	for {
		r, err := c.read()
		if err != nil {
			return
		}
		id := binary.BigEndian.Uint32(append(bytes.Clone(r.payload), 0, 0, 0, 0))
		var create func(int, uint32) string
		var remove func(uint32) string
		var silent bool
		p.change(func() { create, remove, silent = p.create, p.remove, p.silent })
		switch {
		case r.function == wire.FuncCreateObject:
			var n int
			p.change(func() { p.created = append(p.created, hex.EncodeToString(r.payload)); n = len(p.created) })
			id, answer := uint32(firstSubscription+n-1), ""
			if create == nil {
				answer = created(id)
			} else if answer = create(n, id); answer == "" {
				continue
			}
			c.reply(r, answer)
			if !silent && strings.HasPrefix(answer, "00") {
				p.notify(id, 1, byte(n), p.first(r.payload))
			}
		case r.function == wire.FuncDeleteObject && id != testSession:
			p.change(func() { p.deleted = append(p.deleted, fmt.Sprintf("%08x", id)) })
			answer := "00" + vlq(uint64(id), false) + "05 00000000"
			if remove != nil {
				if answer = remove(id); answer == "" {
					continue
				}
			}
			c.reply(r, answer)
		default:
			if r.function == wire.FuncDeleteObject {
				p.change(func() { p.ended = hex.EncodeToString(r.payload) })
			}
			c.reply(r, p.answer(r))
		}
	}
}

// first returns the records with the value of every variable in a request, or an error.
func (p *sender) first(request []byte) (records string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, list, _ := bytes.Cut(request, unhex("a3 8818 20 04"))
	next := func() (n uint32) {
		for {
			b := list[0]
			list = list[1:]
			if n = n<<7 | uint32(b&0x7F); b < 0x80 {
				return n
			}
		}
	}
	next() // how many numbers
	next()
	next()
	for range next() {
		numbers, number := next()&0xFFFF, next()
		next()
		block := next()
		item, subArea := fmt.Sprint(block&0xFFFF), uint32(2550)
		if block < 1<<16 {
			item, subArea = "area"+item, 3736
		}
		if checksum, area := next(), next(); checksum != 0 || area != subArea {
			panic("a checksum, or another sub-area")
		}
		for range numbers - 1 {
			item += fmt.Sprintf(".%d", next())
		}
		if v, ok := p.values[item]; ok {
			records += fmt.Sprintf("92 %08x", number) + v
		} else {
			records += fmt.Sprintf("13 %08x", number)
		}
	}
	return records
}

func notification(id, number uint32, counter byte, records string) string {
	return fmt.Sprintf("33 %08x 0400 0000 0000 00 %s %02x", id, vlq(uint64(number), false), counter) + records + "00 00000000"
}

// sent returns the requests for a subscription (0), or the ids in those that delete one (1).
func (p *sender) sent(what int) (all []string) {
	p.change(func() { all = slices.Clone([][]string{p.created, p.deleted}[what]) })
	return all
}

// notify sends a notification. It returns when the client has read it, over a pipe.
func (p *sender) notify(id, number uint32, counter byte, records string) {
	p.mu.Lock()
	c := p.c
	p.mu.Unlock()
	for _, f := range wire.Frames(2, unhex(notification(id, number, counter, records)), 0xFFFF) {
		c.send(f)
	}
}

// says sends the next notification of the only subscription.
func (p *sender) says(number uint32, records string) { p.notify(firstSubscription, number, 1, records) }

// bubble runs f on virtual time with a session with p, over a pipe.
func (p *sender) bubble(t *testing.T, f func(t *testing.T, s *Session, program *Program)) {
	t.Helper()
	pki() // its dates are for the real time
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		var wg sync.WaitGroup
		defer wg.Wait()
		wg.Go(func() {
			iso, err := cotp.Accept(context.Background(), server, cotp.ServerConfig{LocalSelector: []byte(remoteTSAP), MaxTPDULength: 1024})
			must(err)
			raw := newTSDUConn(iso)
			defer func() { _ = raw.Close() }()
			c := &cpu{t: t, raw: raw, stream: raw, in: wire.NewReader(raw, 1<<20)}
			c.open()
			p.serve(c)
		})
		s, err := Open(t.Context(), client, pinned())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		program, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p.requests()
		f(t, s, program)
	})
}

// subscribed runs f with a subscription of the first n members, and with its first update
// taken from the queue.
func (p *sender) subscribed(t *testing.T, n int, config SubscribeConfig, f func(t *testing.T, s *Session, u *Subscription)) {
	t.Helper()
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		u, err := s.Subscribe(t.Context(), config, variables(t, program, numbered(n)...)...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := u.Next(t.Context()); err != nil {
			t.Fatal(err)
		}
		p.requests()
		f(t, s, u)
		_ = u.Close()
	})
}

func (u Update) String() string {
	var all []string
	for _, c := range u.Changes {
		all = append(all, fmt.Sprintf("%d %s: %s", c.Index, c.Variable.Name(), outcomes([]Result{c.Result})))
	}
	s := strings.Join(all, "; ")
	if u.Missed > 0 {
		s += fmt.Sprintf(" missed %d", u.Missed)
	}
	if u.Dropped > 0 {
		s += fmt.Sprintf(" dropped %d", u.Dropped)
	}
	return s
}

// now returns the update that is there, or "none". All that was sent has arrived.
func now(t *testing.T, u *Subscription) string {
	t.Helper()
	synctest.Wait()
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	update, err := u.Next(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return "none"
	}
	if err != nil {
		return err.Error()
	}
	return update.String()
}

func expect(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// What is sent for a subscription, from the creation to the end of the session, and what
// the program gets.
func TestSubscribe(t *testing.T) {
	p := &sender{plant: ints(3)}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		began := time.Now()
		v := variables(t, program, "D1.m2", "D1.m0")
		u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
		if err != nil {
			t.Fatal(err)
		}
		v[0] = nil // the subscription has its own
		if !u.LastReceived().Equal(began) {
			t.Errorf("received at %v, and not %v", u.LastReceived(), began)
		}
		// The check comes after the values, and has the block and its type.
		if got := p.requests(); !slices.Equal(got, described) {
			t.Errorf("requests %q", got)
		}
		update, err := u.Next(t.Context())
		if err != nil || !update.Received.Equal(began) || !update.CPUTime.IsZero() {
			t.Errorf("%+v, %v", update, err)
		}
		expect(t, update.String(), "0 D1.m2: int16 2; 1 D1.m0: int16 0")
		expect(t, now(t, u), "none")
		time.Sleep(1500 * time.Millisecond)
		p.says(2, "92 00000002 0007 0005")
		expect(t, now(t, u), "1 D1.m0: int16 5")
		if got := u.LastReceived().Sub(began); got != 1500*time.Millisecond+time.Nanosecond {
			t.Errorf("received after %v", got)
		}
		p.says(3, "") // as a CPU does in each cycle
		expect(t, now(t, u), "none")

		second, err := s.Subscribe(t.Context(), SubscribeConfig{Cycle: 100 * time.Millisecond}, variables(t, program, "D1.m1")...)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, now(t, second), "0 D1.m1: int16 1")
		p.notify(firstSubscription+1, 2, 2, "92 00000001 0007 0006")
		p.says(4, "92 00000001 0007 0007")
		expect(t, now(t, second), "0 D1.m1: int16 6")
		expect(t, now(t, u), "0 D1.m2: int16 7")

		for range 2 {
			if err := u.Close(); err != nil {
				t.Error(err)
			}
		}
		p.notify(firstSubscription, 5, 1, "92 00000001 0007 0009") // one that was on its way
		if _, err := u.Next(t.Context()); !errors.Is(err, ErrSubscriptionClosed) {
			t.Error(err)
		}
		p.notify(firstSubscription+1, 3, 2, "92 00000001 0007 0008")
		expect(t, now(t, second), "0 D1.m1: int16 8") // the other one goes on

		address := func(ids ...uint32) (all []wire.Address) {
			for _, id := range ids {
				all = append(all, wire.Address{Block: 0x8A0E0001, Path: []uint32{id}})
			}
			return all
		}
		want := []string{
			hex.EncodeToString(wire.CreateSubscription(0, 0, 1, wire.Subscription{Container: testContainer, Number: 0, Counter: 1, Cycle: 1000}, address(102, 100)...)[14:]),
			hex.EncodeToString(wire.CreateSubscription(0, 0, 2, wire.Subscription{Container: testContainer, Number: 1, Counter: 2, Cycle: 100}, address(101)...)[14:]),
		}
		if !slices.Equal(p.sent(0), want) {
			t.Errorf("created with\n%q, want\n%q", p.sent(0), want)
		}
		if want := []string{"70001040"}; !slices.Equal(p.sent(1), want) {
			t.Errorf("deleted %q, want %q", p.sent(1), want)
		}
		_ = s.Close()
		// The deletion of the first one was the third change, so this is the fourth.
		var end string
		p.change(func() { end = p.ended })
		if want := hex.EncodeToString(wire.DeleteSession(0, testSession, 4)[14:]); end != want {
			t.Errorf("the session was deleted with %s, want %s", end, want)
		}
		if _, err := second.Next(t.Context()); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
		if err := second.Close(); !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), "may be in the CPU until the session ends") {
			t.Error(err)
		}
	})
}

// What one notification after the other gives.
func TestSubscriptionUpdates(t *testing.T) {
	type sent struct {
		number        uint32
		records, want string
	}
	const noValue = "(the CPU refused a value of the subscription with return value 0x0000000000000013 (code 19))"
	for name, steps := range map[string][]sent{
		"changes": {
			{2, "92 00000002 0007 0009 92 00000001 0007 0008", "1 D1.m1: int16 9; 0 D1.m0: int16 8"},
			{3, "9b 01 0007 ffff", "0 D1.m0: int16 -1"},
		},
		"no value, and one again": {
			{2, "13 00000002", "1 D1.m1: " + noValue},
			{3, "92 00000001 0007 0001", "0 D1.m0: int16 1"},
			{4, "92 00000002 0007 0009", "1 D1.m1: int16 9"},
		},
		"another error": {
			{2, "03 00000001", "0 D1.m0: (the CPU refused a value of the subscription with return value 0x0000000000000003 (code 3))"},
		},
		"another type": {
			{2, "92 00000001 0008 01", "0 D1.m0: (not a value of the type of the variable: Int came as a value of type 0x08, and not as a value of type 0x07)"},
			{3, "92 00000001 0007 0001", "0 D1.m0: int16 1"},
		},
		"missed, with a change":    {{5, "92 00000001 0007 0008", "0 D1.m0: int16 8 missed 3"}},
		"missed, without a change": {{3, "", " missed 1"}, {4, "", "none"}},
		"the largest number": {
			{0x7FFFFFFF, "", " missed 2147483645"},
			{0xFFFFFFFE, "", " missed 2147483646"},
			{0xFFFFFFFF, "", "none"},
			{0, "", "none"},
			{2, "", " missed 1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.subscribed(t, 2, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
				for _, step := range steps {
					p.says(step.number, step.records)
					expect(t, now(t, u), step.want)
				}
			})
		})
	}
}

// The time of the CPU, which not every CPU sends. It is that of a recording.
func TestSubscriptionCPUTime(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{Queue: 3}, func(t *testing.T, s *Session, u *Subscription) {
		timed := strings.Replace(notification(firstSubscription, 2, 1, "92 00000001 0007 0008"), "02 01", "02 00 065b8ba19931a9 01", 1)
		p.c.send(wire.Frames(2, unhex(timed), 0xFFFF)[0])
		want := time.Date(2026, 9, 15, 20, 45, 30, 17193000, time.UTC)
		update, err := u.Next(t.Context())
		if err != nil || !update.CPUTime.Equal(want) || update.CPUTime.Location() != time.UTC {
			t.Errorf("%+v, %v; want %v", update, err, want)
		}
		// It stays when one without a time comes on top of it.
		p.c.send(wire.Frames(2, unhex(strings.Replace(timed, "02 00 06", "03 00 06", 1)), 0xFFFF)[0])
		for i := range uint32(3) {
			p.says(4+i, "92 00000001 0007 0009")
			synctest.Wait()
		}
		if update, err = u.Next(t.Context()); err != nil || !update.CPUTime.Equal(want) || update.Dropped != 1 {
			t.Errorf("%+v, %v; want %v", update, err, want)
		}
	})
}

// The first values may come in more than one notification. Subscribe waits for all of them.
func TestSubscriptionFirstValuesInParts(t *testing.T) {
	p := &sender{plant: ints(3), silent: true}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		time.AfterFunc(time.Second, func() {
			p.says(7, "92 00000003 0007 0003 92 00000001 0007 0001")
			time.Sleep(time.Second)
			p.says(9, "92 00000001 0007 0005")
			p.says(10, "13 00000002")
		})
		began := time.Now()
		u, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(3)...)...)
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(began); took != 2*time.Second {
			t.Errorf("after %v", took)
		}
		expect(t, now(t, u), "0 D1.m0: int16 5; 1 D1.m1: (the CPU refused a value of the subscription with return value 0x0000000000000013 (code 19)); "+
			"2 D1.m2: int16 3 missed 1 dropped 1")
		if err := u.Close(); err != nil {
			t.Error(err)
		}
	})
}

// Two updates wake two that wait, also when there was room for one signal only.
func TestSubscriptionTwoWait(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if _, err := u.Next(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		u.mu.Lock()
		u.queue, u.confirmed, u.marked = append(u.queue, Update{Missed: 1}, Update{Missed: 2}), 2, 2
		signal(u.news)
		u.mu.Unlock()
		start := time.Now()
		wg.Wait()
		if waited := time.Since(start); waited != 0 {
			t.Errorf("the second one got its update after %s", waited)
		}
	})
}

// Session.Close deletes the session, and the CPU its subscriptions with it. A deletion that
// waited for its turn in the meantime is not sent after that.
func TestSubscriptionNotDeletedAfterTheSession(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		s.turn <- struct{}{} // another request
		var sent bool
		var err error
		var wg sync.WaitGroup
		wg.Go(func() { sent, err = u.remove(context.Background()) })
		synctest.Wait()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		<-s.turn
		wg.Wait()
		if log := p.requests(); sent || !errors.Is(err, ErrClosed) || len(log) != 0 {
			t.Errorf("%v, %v, requests %q", sent, err, log)
		}
	})
}

// An error of the CPU in place of the reply has nothing in it that could be an id.
func TestSubscribeError(t *testing.T) {
	s := opened(t, slow(), func(c *cpu) {
		r := c.expect(wire.FuncCreateObject)
		c.send(message(2, 0x04B1, r.sequence, "00 01 05"))
		c.reply(c.expect(wire.FuncGetVarSubStreamed), refused)
		c.delete()
	})
	integer, _ := formOf(5, 0)
	v := &Variable{name: "D1.a", id: 0x8A0E0001, steps: []step{{member: &Member{Name: "a", ID: 9, DataType: 5}}}, form: integer}
	if _, err := s.Subscribe(t.Context(), SubscribeConfig{}, v); !isRefusal(err) {
		t.Error(err) // and nothing was deleted but the session, which the CPU checks
	}
}

// queued says how many updates Next can give, those and how many more are in a check, and
// how many there are.
func queued(u *Subscription) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return fmt.Sprintf("%d %d %d", u.confirmed, u.marked, len(u.queue))
}

// A program that is too slow: of each variable the newest value is there, and what was
// lost is counted.
func TestSubscriptionQueue(t *testing.T) {
	for name, tt := range map[string]struct {
		queue int
		want  []string
	}{
		"long enough": {5, []string{"0 D1.m0: int16 16", "1 D1.m1: int16 17", "0 D1.m0: int16 18", "0 D1.m0: int16 19 missed 2", "1 D1.m1: int16 20"}},
		"three":       {3, []string{"0 D1.m0: int16 18; 1 D1.m1: int16 17 dropped 1", "0 D1.m0: int16 19 missed 2", "1 D1.m1: int16 20"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.subscribed(t, 2, SubscribeConfig{Queue: tt.queue}, func(t *testing.T, s *Session, u *Subscription) {
				for _, step := range []struct {
					number  uint32
					records string
				}{{2, "92 00000001 0007 0010"}, {3, "92 00000002 0007 0011"}, {4, "92 00000001 0007 0012"}, {7, "92 00000001 0007 0013"}, {8, "92 00000002 0007 0014"}} {
					p.says(step.number, step.records)
					synctest.Wait() // its check is over
				}
				expect(t, queued(u), fmt.Sprintf("%d %[1]d %[1]d", tt.queue))
				for _, want := range append(tt.want, "none") {
					expect(t, now(t, u), want)
				}
			})
		})
	}
}

// A flood takes no more memory than the queue, and the newest value is the one that counts.
func TestSubscriptionFlood(t *testing.T) {
	p := &sender{plant: ints(40)}
	p.subscribed(t, 40, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		const many = 5000
		for i := range uint32(many) {
			p.says(2+i, fmt.Sprintf("92 %08x 0007 %04x", i%40+1, i))
		}
		synctest.Wait()
		if n := len(u.queue); n != DefaultQueue || cap(u.queue) > 4*DefaultQueue {
			t.Errorf("%d updates, room for %d", n, cap(u.queue))
		}
		newest, dropped, values := map[int]any{}, 0, 0
		for range DefaultQueue {
			update, err := u.Next(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			dropped += update.Dropped
			values += len(update.Changes)
			for _, c := range update.Changes {
				newest[c.Index] = c.Value
			}
		}
		if dropped+values != many || len(newest) != 40 || newest[39] != int16(4999) || newest[0] != int16(4960) {
			t.Errorf("%d dropped and %d values; %v", dropped, values, newest)
		}
	})
}

// What a hostile or broken CPU sends ends the subscription, and neither the session nor
// another subscription. What had passed its check before is given.
func TestSubscriptionHostile(t *testing.T) {
	for name, tt := range map[string]struct {
		payload string // behind the id
		want    error  // nil when it is ignored
		text    string
	}{
		"a number again":            {"040000000000 00 02 01 92 00000001 0007 0009 00", ErrProtocol, "notification 2 after 2"},
		"a number that goes back":   {"040000000000 00 01 01 00", ErrProtocol, "notification 1 after 2"},
		"an item that is not there": {"040000000000 00 03 01 92 00000002 0007 0009 00", ErrProtocol, "item 2, and only 1"},
		"a count that is too large": {"040000000000 00 03 01 92 00000001 1007 8fffffff7f 00", ErrProtocol, "octets needed"},
		"no end":                    {"040000000000 00 03 01", ErrProtocol, "malformed"},
		"no head":                   {"0400000000", ErrProtocol, "malformed"},
		"an alarm":                  {"040000000000 00 03 01 83 0001 00", ErrProtocol, "record 0x83"},
		"another counter":           {"040000000000 00 03 02 92 00000001 0007 0009 00", nil, ""},
		"another counter, number 1": {"040000000000 00 01 07 00", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				v := variables(t, program, numbered(2)...)
				u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v[0])
				must(err)
				other, err := s.Subscribe(t.Context(), SubscribeConfig{}, v[1])
				must(err)
				_, _ = now(t, u), now(t, other)
				p.says(2, "92 00000001 0007 0008")
				synctest.Wait() // its check
				p.c.send(wire.Frames(2, unhex(fmt.Sprintf("33 %08x", firstSubscription)+tt.payload), 0xFFFF)[0])
				p.says(4, "92 00000001 0007 0010")
				p.notify(0x12345678, 1, 1, "92 00000001 0007 0009") // of an object that nobody asked for
				p.notify(testSession, 1, 1, "")
				expect(t, now(t, u), "0 D1.m0: int16 8")
				_, err = u.Next(endsAt(t, time.Second))
				if tt.want == nil {
					if err != nil {
						t.Errorf("ended with %v", err)
					}
				} else if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
					t.Errorf("%v; want %q", err, tt.text)
				}
				p.notify(firstSubscription+1, 2, 2, "92 00000001 0007 0007")
				expect(t, now(t, other), "0 D1.m1: int16 7")
				if s.Err() != nil {
					t.Errorf("the session ended: %v", s.Err())
				}
				if err := u.Close(); err != nil || !slices.Equal(p.sent(1), []string{"70001040"}) {
					t.Errorf("%v, deleted %q", err, p.sent(1))
				}
				if tt.want != nil && !errors.Is(second(u.Next(t.Context())), tt.want) { // the first reason stays
					t.Error(u.reason())
				}
			})
		})
	}
}

func endsAt(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), d)
	t.Cleanup(cancel)
	return ctx
}

// A notification that is too large ends the session, like any message that is. One that was
// passed over, because that was allowed for a reply, ends the subscription.
func TestSubscriptionTooLarge(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		s.in.SetLimit(100, func() {})
		p.says(2, "92 00000001 0015 8148"+strings.Repeat("41", 200))
		if _, err := u.Next(t.Context()); !errors.Is(err, ErrLimit) || s.Err() != nil {
			t.Errorf("%v, the session: %v", err, s.Err())
		}
	})
	p = &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		p.c.send(wire.Frames(2, make([]byte, maxMessage+1), 0xFFFF)[0])
		p.c.send(append(unhex("7202 0002"), 0, 0))
		if _, err := u.Next(t.Context()); !errors.Is(err, ErrLimit) || !errors.Is(s.Err(), ErrLimit) {
			t.Errorf("%v, the session: %v", err, s.Err())
		}
	})
}

// What is refused before anything is sent.
func TestSubscribeRefusesToAsk(t *testing.T) {
	p := &sender{plant: ints(60)}
	p.types[typeOfBlock] = append(p.types[typeOfBlock], decl{name: "text", id: 1, typ: 62, length: 16382}, decl{name: "long", id: 2, typ: 19, length: 254})
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, numbered(60)...)
		for name, tt := range map[string]struct {
			config    SubscribeConfig
			variables []*Variable
			want      error
			text      string
		}{
			"no variable":               {SubscribeConfig{}, nil, ErrConfig, "no variable"},
			"a nil":                     {SubscribeConfig{}, []*Variable{v[0], nil}, ErrName, "did not make"},
			"a zero Variable":           {SubscribeConfig{}, []*Variable{{}}, ErrName, "did not make"},
			"a short cycle":             {SubscribeConfig{Cycle: 99 * time.Millisecond}, v[:1], ErrConfig, "a cycle of 99ms"},
			"a long cycle":              {SubscribeConfig{Cycle: time.Hour + time.Millisecond}, v[:1], ErrConfig, "a cycle of"},
			"half a millisecond":        {SubscribeConfig{Cycle: 100*time.Millisecond + time.Microsecond}, v[:1], ErrConfig, "whole milliseconds"},
			"checks too often":          {SubscribeConfig{CheckInterval: time.Second - 1}, v[:1], ErrConfig, "a check every"},
			"no time between checks":    {SubscribeConfig{CheckInterval: -1}, v[:1], ErrConfig, "a check every"},
			"no queue":                  {SubscribeConfig{Queue: -1}, v[:1], ErrConfig, "a queue of -1"},
			"a short queue":             {SubscribeConfig{Queue: minQueue - 1}, v[:1], ErrConfig, "a queue of 2 updates, and not of 3 to 1024"},
			"a long queue":              {SubscribeConfig{Queue: maxQueue + 1}, v[:1], ErrConfig, "a queue of 1025"},
			"more than one request has": {SubscribeConfig{}, v, ErrLimit, "60 variables, and only the first 44"},
			"values that are too large": {SubscribeConfig{}, variables(t, program, "D1.text"), ErrLimit, "more than 32768 octets"},
		} {
			u, err := s.Subscribe(t.Context(), tt.config, tt.variables...)
			if u != nil || !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) || !strings.HasPrefix(err.Error(), "s7commplus: subscribe: ") {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(p.sent(0)) > 0 {
			t.Errorf("sent %q", p.sent(0))
		}
		// The most that is taken is less than a request has room for.
		u, err := s.Subscribe(t.Context(), SubscribeConfig{Cycle: time.Hour, CheckInterval: time.Second, Queue: maxQueue}, v[:44]...)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(p.sent(0)[0])/2 + 14; n > maxRequestOctets || n < maxRequestOctets-25 {
			t.Errorf("%d octets", n)
		}
		_ = u.Close()
	})
}

// A session has so many subscriptions and no more, and a place is free again after Close.
func TestSubscriptionCount(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, numbered(1)...)
		var all []*Subscription
		for range maxSubscriptions {
			u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, u)
		}
		if _, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...); !errors.Is(err, ErrLimit) || len(p.sent(0)) != maxSubscriptions {
			t.Errorf("%v, %d created", err, len(p.sent(0)))
		}
		_ = all[3].Close()
		if _, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...); err != nil {
			t.Error(err)
		}
	})
}

// A subscription has its place until the CPU says that it deleted it, and so has an object
// that the CPU may have created and that cannot be deleted. Otherwise a program that begins
// again each time would fill the CPU.
func TestSubscriptionCountUnconfirmed(t *testing.T) {
	for name, tt := range map[string]struct {
		set    func(*sender)
		closes bool // Close says that it was deleted
		frees  bool // after a time
	}{
		"refused":         {func(p *sender) { p.remove = func(uint32) string { return noSuch } }, false, false},
		"no clear answer": {func(p *sender) { p.remove = func(uint32) string { return "11" } }, false, false},
		"a late answer": {func(p *sender) {
			p.remove = func(id uint32) string {
				time.Sleep(2 * DefaultCloseTimeout)
				return "00" + vlq(uint64(id), false) + "05 00000000"
			}
		}, false, true},
		"a late refusal": {func(p *sender) {
			p.remove = func(uint32) string { time.Sleep(2 * DefaultCloseTimeout); return noSuch }
		}, false, false},
		"deleted":            {func(*sender) {}, true, true},
		"a refused creation": {func(p *sender) { p.create = func(int, uint32) string { return noSuch + "00 05 00000000" } }, false, true},
		"no id":              {func(p *sender) { p.create = func(int, uint32) string { return "00 00" } }, false, false},
		"an id of a type":    {func(p *sender) { p.create = func(int, uint32) string { return created(0x92000001) } }, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(1)}
			tt.set(p)
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				v := variables(t, program, numbered(1)...)
				for range maxSubscriptions {
					u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
					if err == nil {
						err = u.Close()
					}
					if (err == nil) != tt.closes || errors.Is(err, ErrLimit) {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				p.change(func() { p.create, p.remove = nil, nil })
				u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
				if (err == nil) != tt.frees || !tt.frees && (!errors.Is(err, ErrLimit) || len(p.sent(0)) != maxSubscriptions) {
					t.Errorf("%v, %d created", err, len(p.sent(0)))
				}
				if u != nil {
					_ = u.Close()
				}
			})
		})
	}
}

// The CPU gives an id again. When the deletion of the other subscription was sent, that one
// is gone, whatever the CPU said, and the new one takes its place.
func TestSubscribeIDAgain(t *testing.T) {
	p := &sender{plant: ints(1), silent: true}
	p.create = func(n int, _ uint32) string {
		p.notify(firstSubscription, 1, byte(n), "92 00000001 0007 0000") // not for the closed one
		return created(firstSubscription)
	}
	p.remove = func(uint32) string { return noSuch }
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, numbered(1)...)
		for i := range byte(3) {
			u, err := s.Subscribe(endsAt(t, time.Second), SubscribeConfig{}, v...)
			if err != nil {
				t.Fatal(err)
			}
			_ = now(t, u)
			p.notify(firstSubscription, 2, i+1, "92 00000001 0007 0009")
			expect(t, now(t, u), "0 D1.m0: int16 9")
			if err := u.Close(); !isRefusal(err) || len(p.sent(1)) != int(i)+1 || len(s.subscriptions) != 1 {
				t.Errorf("%v, deleted %q, %d left", err, p.sent(1), len(s.subscriptions))
			}
		}
	})
}

// The change counter goes from 255 to 1, and is never 0.
func TestSubscriptionCounter(t *testing.T) {
	p := &sender{plant: ints(1), silent: true}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, numbered(1)...)
		s.created = 254
		for i, counter := range []byte{255, 1, 2} {
			if u, err := s.Subscribe(endsAt(t, time.Second), SubscribeConfig{}, v...); u != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%v", err)
			}
			synctest.Wait()
			want := wire.CreateSubscription(0, 0, uint32(1+2*i), wire.Subscription{
				Container: testContainer, Number: uint32(254 + i), Counter: counter, Cycle: 1000,
			}, v[0].address())[14:]
			if got := p.sent(0)[i]; got != hex.EncodeToString(want) {
				t.Errorf("%s, want %x", got, want)
			}
		}
	})
}

const noSuch = "d180b3a08086b9ff89" // a return value that refuses, from the corpus

// A Subscribe that fails leaves nothing in the CPU, and the session goes on.
func TestSubscribeFails(t *testing.T) {
	for name, tt := range map[string]struct {
		set     func(*sender)
		n       int
		want    error
		text    string
		deleted bool
		log     []string
	}{
		"refused": {func(p *sender) { p.create = func(int, uint32) string { return noSuch + "00 05 00000000" } },
			1, nil, "the CPU refused CreateObject", false, []string{"level"}},
		"refused, and created": {func(p *sender) {
			p.create = func(_ int, id uint32) string { return noSuch + "01" + vlq(uint64(id), false) }
		},
			1, nil, "the CPU refused CreateObject", true, []string{"level"}},
		"refused without a login": {func(p *sender) {
			p.level = levelReply(4)
			p.create = func(int, uint32) string { return noSuch }
		}, 1, ErrAuthenticationRequired, "the CPU refused CreateObject", false, []string{"level"}},
		"no variable has a value": {func(p *sender) { p.values = nil },
			2, nil, `the CPU refused a value of the subscription with return value 0x0000000000000013`, true, []string{"level"}},
		"none, without a login": {func(p *sender) { p.values, p.level = nil, levelReply(4) },
			2, ErrAuthenticationRequired, "a value of the subscription", true, []string{"level"}},
		"no value of the type": {func(p *sender) { p.values = map[string]string{"1.100": "000801"} },
			1, ErrValue, "Int came as", true, nil},
		"a refusal is told before another error": {func(p *sender) { p.values = map[string]string{"1.100": "000801"} },
			2, nil, "the CPU refused a value", true, []string{"level"}},
		"another program": {func(p *sender) { p.types[typeOfBlock][0].typ = 4 },
			1, ErrStale, `"D1.m0": `, true, described},
		"another block": {func(p *sender) { p.names[1] = "D9" },
			1, ErrStale, `the data block has the name "D9"`, true, described[:2]},
		"no description": {func(p *sender) { delete(p.types, typeOfBlock) },
			1, ErrStale, "the CPU refused Explore", true, described},
		"no id": {func(p *sender) { p.create = func(int, uint32) string { return "00 00" } },
			1, ErrProtocol, "no id", false, nil},
		"the id of the session": {func(p *sender) { p.create = func(int, uint32) string { return created(testSession) } },
			1, ErrProtocol, "0x000003B3 of another object", false, nil},
		"the id of what has them": {func(p *sender) { p.create = func(int, uint32) string { return created(testContainer) } },
			1, ErrProtocol, "0x000005C7 of another object", false, nil},
		"a first notification that cannot be read": {func(p *sender) { p.values["1.100"] = "9999" },
			1, ErrProtocol, "value with flags", true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				v := variables(t, program, numbered(tt.n)...)
				p.change(func() { tt.set(p) })
				u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
				if u != nil || err == nil || tt.want != nil && !errors.Is(err, tt.want) || tt.want == nil && !isRefusal(err) ||
					!strings.Contains(err.Error(), tt.text) || !strings.HasPrefix(err.Error(), "s7commplus: subscribe: ") {
					t.Errorf("%v; want %v, %q", err, tt.want, tt.text)
				}
				if errors.Is(err, ErrAuthenticationRequired) != (tt.want == ErrAuthenticationRequired) {
					t.Error(err)
				}
				if (len(p.sent(1)) == 1) != tt.deleted || len(p.sent(1)) > 1 || len(p.sent(0)) != 1 {
					t.Errorf("created %d, deleted %q", len(p.sent(0)), p.sent(1))
				}
				if log := p.requests(); !slices.Equal(log, tt.log) {
					t.Errorf("requests %q, want %q", log, tt.log)
				}
				if len(s.subscriptions) > 0 || s.Err() != nil {
					t.Errorf("%d subscriptions are left, %v", len(s.subscriptions), s.Err())
				}
			})
		})
	}
}

// An id that no subscription has is not taken for one, and nothing with it is deleted: not
// after a creation, and not after a refusal with something behind it.
func TestSubscribeForeignID(t *testing.T) {
	for id, ok := range map[uint32]bool{
		firstID: true, 0x70000C8A: true, 0x70400025: true, lastID: true,
		3: false, 82: false, 537: false, 0xFFFF: false, 0x10000: false, firstID - 1: false, lastID + 1: false, 0x7FFFFFFF: false,
		0x8A0E0001: false, 0x90000001: false, 0x92000001: false, 0xFFFFFFFF: false, testSession: false, testContainer: false,
	} {
		for refused, head := range map[bool]string{false: "00 01", true: noSuch + "01"} {
			p := &sender{plant: ints(1), silent: true}
			p.create = func(int, uint32) string {
				p.notify(id, 1, 1, "92 00000001 0007 0000")
				return head + vlq(uint64(id), false) + "05 00000000"
			}
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				u, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
				if (err == nil) != (ok && !refused) || refused != isRefusal(err) || !ok && !refused && !errors.Is(err, ErrProtocol) {
					t.Errorf("0x%08X, %t: %v", id, refused, err)
				}
				if u != nil {
					_ = u.Close()
				}
				if got := p.sent(1); ok && !slices.Equal(got, []string{fmt.Sprintf("%08x", id)}) || !ok && len(got) > 0 {
					t.Errorf("0x%08X, %t: deleted %q", id, refused, got)
				}
			})
		}
	}
	for _, behind := range []string{"8734 00000000", "00 8780808001", "02 8780808001 8780808002", "8780808001"} {
		p := &sender{plant: ints(1)}
		p.create = func(int, uint32) string { return noSuch + behind }
		p.bubble(t, func(t *testing.T, s *Session, program *Program) {
			_, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
			if !isRefusal(err) || len(p.sent(1)) > 0 {
				t.Errorf("%s: %v, deleted %q", behind, err, p.sent(1))
			}
		})
	}
}

// Notifications may come before the reply to the creation. Those for the new subscription
// are kept, up to a limit, and what is beyond it is told as missed.
func TestSubscribeEarly(t *testing.T) {
	p := &sender{plant: ints(1), silent: true}
	p.create = func(_ int, id uint32) string {
		p.notify(id+1, 1, 1, "92 00000001 0007 0063") // of no subscription that is known
		for i := range uint32(maxEarly + 1) {
			p.notify(id, i+1, 1, fmt.Sprintf("92 00000001 0007 %04x", i))
		}
		return created(id)
	}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, numbered(1)...)
		u, err := s.Subscribe(endsAt(t, time.Second), SubscribeConfig{}, v...)
		if err != nil {
			t.Fatal(err)
		}
		for i := range maxEarly - 1 {
			expect(t, now(t, u), fmt.Sprintf("0 D1.m0: int16 %d", i))
		}
		p.says(maxEarly+2, "92 00000001 0007 0009")
		expect(t, now(t, u), "0 D1.m0: int16 9 missed 2")
		_ = u.Close()

		// Without the reply nothing of them is used.
		p.change(func() {
			p.create = func(_ int, id uint32) string { p.notify(id, 1, 2, "92 00000001 0007 0001"); return "" }
		})
		if _, err := s.Subscribe(endsAt(t, time.Second), SubscribeConfig{}, v...); !errors.Is(err, context.DeadlineExceeded) || len(s.subscriptions) > 0 {
			t.Errorf("%v, %d", err, len(s.subscriptions))
		}
	})
}

// What comes right behind the first values can end the subscription before Subscribe has
// looked at them. Here both come before the reply, so that it is always so.
func TestSubscribeEndsBehindFirstValues(t *testing.T) {
	for name, records := range map[string]string{"refused": "13 00000001", "good": "92 00000001 0007 0000"} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(1), silent: true}
			p.create = func(_ int, id uint32) string {
				p.notify(id, 1, 1, records)
				p.notify(id, 1, 1, "") // the same number again
				return created(id)
			}
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				for range 12 {
					p.change(func() { s.created = 0 }) // for the counter
					u, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
					if u != nil || !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "notification 1 after 1") {
						t.Fatal(err)
					}
				}
				if len(p.sent(1)) != 12 || s.Err() != nil {
					t.Errorf("deleted %q, %v", p.sent(1), s.Err())
				}
			})
		})
	}
}

// The id of a subscription that is there does not get it deleted.
func TestSubscribeIDTwice(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.create = func(int, uint32) string { return created(firstSubscription) }
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, numbered(1)...)
		u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...); !errors.Is(err, ErrProtocol) || len(p.sent(1)) != 0 {
			t.Errorf("%v, deleted %q", err, p.sent(1))
		}
		_ = now(t, u)
		p.says(2, "92 00000001 0007 0009")
		expect(t, now(t, u), "0 D1.m0: int16 9")
		_ = u.Close()
	})
}

// A session without an object for subscriptions asks for none.
func TestSubscribeWithoutContainer(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		s.container = 0
		if _, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...); !errors.Is(err, ErrProtocol) || len(p.sent(0)) > 0 {
			t.Errorf("%v, %d created", err, len(p.sent(0)))
		}
	})
}

// The end of ctx, before and after the reply. What was created is deleted without a wait
// for it, also when the reply comes later.
func TestSubscribeContext(t *testing.T) {
	for name, reply := range map[string]time.Duration{"after the reply": 0, "before the reply": 5 * time.Second} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(1), silent: true}
			p.create = func(_ int, id uint32) string { time.Sleep(reply); return created(id) }
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				began := time.Now()
				_, err := s.Subscribe(endsAt(t, time.Second), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) != time.Second {
					t.Errorf("%v after %v", err, time.Since(began))
				}
				time.Sleep(10 * time.Second)
				synctest.Wait()
				if !slices.Equal(p.sent(1), []string{"70001040"}) || len(s.subscriptions) > 0 || s.Err() != nil {
					t.Errorf("deleted %q, %d left, %v", p.sent(1), len(s.subscriptions), s.Err())
				}
			})
		})
	}
	t.Run("and the session ends before the reply", func(t *testing.T) {
		p := &sender{plant: ints(1)}
		p.create = func(int, uint32) string { return "" }
		p.bubble(t, func(t *testing.T, s *Session, program *Program) {
			_, err := s.Subscribe(endsAt(t, time.Second), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
		})
	})
	t.Run("before anything is sent", func(t *testing.T) {
		p := &sender{plant: ints(1)}
		p.bubble(t, func(t *testing.T, s *Session, program *Program) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := s.Subscribe(ctx, SubscribeConfig{}, variables(t, program, numbered(1)...)...); !errors.Is(err, context.Canceled) || len(p.sent(0)) > 0 {
				t.Errorf("%v, %d created", err, len(p.sent(0)))
			}
		})
	})
}

// The end of the session ends Subscribe, Next and Close, each with its reason.
func TestSubscriptionSessionEnds(t *testing.T) {
	t.Run("while it starts", func(t *testing.T) {
		p := &sender{plant: ints(1), silent: true}
		p.bubble(t, func(t *testing.T, s *Session, program *Program) {
			time.AfterFunc(time.Second, func() { _ = p.c.raw.Close() })
			_, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
			if err == nil || !errors.Is(err, s.Err()) {
				t.Errorf("%v; want %v", err, s.Err())
			}
		})
	})
	t.Run("the connection", func(t *testing.T) {
		p := &sender{plant: ints(1)}
		p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
			p.says(2, "92 00000001 0007 0009")
			synctest.Wait()
			_ = p.c.raw.Close()
			<-s.Done()
			expect(t, now(t, u), "0 D1.m0: int16 9") // what had come is not lost
			for name, err := range map[string]error{"Next": second(u.Next(t.Context())), "Close": u.Close()} {
				if err == nil || !errors.Is(err, s.Err()) {
					t.Errorf("%s: %v; want %v", name, err, s.Err())
				}
			}
			if len(p.sent(1)) > 0 {
				t.Errorf("deleted %q", p.sent(1))
			}
		})
	})
	t.Run("a Next that waits", func(t *testing.T) {
		p := &sender{plant: ints(1)}
		p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
			time.AfterFunc(time.Second, func() { _ = s.Close() })
			if _, err := u.Next(t.Context()); !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
		})
	})
}

func second[T any](_ T, err error) error { return err }

// Close tells when the CPU did not delete the subscription, and asks it once.
func TestSubscriptionClose(t *testing.T) {
	for name, tt := range map[string]struct {
		remove  func(uint32) string
		config  SubscribeConfig
		refused bool
		want    error
		took    time.Duration
	}{
		"refused":          {func(uint32) string { return noSuch }, SubscribeConfig{}, true, nil, 0},
		"no clear answer":  {func(uint32) string { return "11" }, SubscribeConfig{}, true, nil, 0},
		"no answer":        {func(uint32) string { return "" }, SubscribeConfig{}, false, context.DeadlineExceeded, DefaultCloseTimeout},
		"malformed answer": {func(uint32) string { return "ff" }, SubscribeConfig{}, false, ErrProtocol, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(1), remove: tt.remove}
			p.subscribed(t, 1, tt.config, func(t *testing.T, s *Session, u *Subscription) {
				p.says(2, "92 00000001 0007 0009") // nobody asks for it before Close, and not after it
				synctest.Wait()
				began := time.Now()
				first := u.Close()
				if isRefusal(first) != tt.refused || tt.want != nil && !errors.Is(first, tt.want) || first == nil ||
					!strings.HasPrefix(first.Error(), "s7commplus: close of the subscription: the subscription may be in the CPU until the session ends: ") {
					t.Error(first)
				}
				if took := time.Since(began); took != tt.took {
					t.Errorf("after %v", took)
				}
				if again := u.Close(); again != first || len(p.sent(1)) != 1 {
					t.Errorf("%v, deleted %q", again, p.sent(1))
				}
				lost := (*LostError)(nil)
				if _, err := u.Next(t.Context()); !errors.Is(err, ErrSubscriptionClosed) || !errors.As(err, &lost) || lost.Changes != 1 {
					t.Error(err)
				}
			})
		})
	}
}

// Another request is under way for longer than Close waits. The deletion is sent after it,
// once, and the error says that it was not sent yet.
func TestSubscriptionCloseBusy(t *testing.T) {
	const text = "the subscription is still in the CPU, and the request that deletes it is sent when the one before it is answered: "
	const busy = 5 * time.Second
	hold := func(t *testing.T, p *sender, s *Session) {
		p.change(func() { p.wait = busy })
		go func() { _, _ = s.Access(t.Context()) }()
		synctest.Wait()
	}
	after := func(t *testing.T, p *sender, s *Session, err error) {
		t.Helper()
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), text) || len(p.sent(1)) > 0 {
			t.Errorf("%v, deleted %q", err, p.sent(1))
		}
		time.Sleep(busy)
		synctest.Wait()
		if !slices.Equal(p.sent(1), []string{"70001040"}) || len(s.subscriptions) > 0 || s.Err() != nil {
			t.Errorf("deleted %q, %d left, %v", p.sent(1), len(s.subscriptions), s.Err())
		}
	}
	t.Run("Close", func(t *testing.T) {
		p := &sender{plant: ints(1)}
		p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
			hold(t, p, s)
			began := time.Now()
			err := u.Close()
			if took := time.Since(began); took != DefaultCloseTimeout {
				t.Errorf("after %v", took)
			}
			after(t, p, s, err)
			if again := u.Close(); again != err || len(p.sent(1)) != 1 {
				t.Errorf("%v, deleted %q", again, p.sent(1))
			}
		})
	})
	t.Run("a Subscribe that fails", func(t *testing.T) {
		p := &sender{plant: ints(1), silent: true}
		p.bubble(t, func(t *testing.T, s *Session, program *Program) {
			go func() {
				time.Sleep(time.Second)
				hold(t, p, s)
				p.send(1, "9999") // nothing that can be read
			}()
			_, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...)
			if !errors.Is(err, ErrProtocol) {
				t.Error(err)
			}
			after(t, p, s, err)
		})
	})
	t.Run("and the session ends first", func(t *testing.T) {
		p := &sender{plant: ints(1)}
		p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
			hold(t, p, s)
			_ = u.Close()
			_ = s.Close()
			if len(p.sent(1)) > 0 {
				t.Errorf("deleted %q", p.sent(1))
			}
		})
	})
}

// Close from many goroutines, with a Next that waits, and with what the CPU still sends.
func TestSubscriptionConcurrent(t *testing.T) {
	p := &sender{plant: ints(2)}
	p.subscribed(t, 2, SubscribeConfig{Queue: 3, CheckInterval: time.Second}, func(t *testing.T, s *Session, u *Subscription) {
		var wg sync.WaitGroup
		stop := make(chan struct{})
		wg.Go(func() {
			for i := uint32(2); ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(10 * time.Millisecond):
					p.says(i, fmt.Sprintf("92 %08x 0007 %04x", i%2+1, i))
				}
			}
		})
		var taken int
		var mu sync.Mutex
		for range 3 {
			wg.Go(func() {
				for {
					update, err := u.Next(t.Context())
					if err != nil {
						if !errors.Is(err, ErrSubscriptionClosed) {
							t.Error(err)
						}
						return
					}
					mu.Lock()
					taken += len(update.Changes)
					mu.Unlock()
					_ = u.LastReceived()
				}
			})
		}
		time.Sleep(5 * time.Second)
		for range 3 {
			wg.Go(func() {
				if err := u.Close(); err != nil {
					t.Error(err)
				}
			})
		}
		time.Sleep(time.Second)
		close(stop)
		wg.Wait()
		if taken < 300 || len(p.sent(1)) != 1 {
			t.Errorf("%d values, deleted %q", taken, p.sent(1))
		}
	})
}

// changed makes m1 of the block another member, with another value.
func (p *sender) changed() {
	p.change(func() { p.types[typeOfBlock][1].typ, p.values["1.101"] = 4, "000704d2" })
}

// during calls f when the CPU is about to send the reply to a request, and then no more.
func (p *sender) during(request string, f func()) {
	p.change(func() {
		p.answered = func(r, payload string) string {
			if r == request {
				p.answered = nil
				f()
			}
			return payload
		}
	})
}

// send is says for a function that the CPU calls while it answers.
func (p *sender) send(number uint32, records string) {
	p.c.send(wire.Frames(2, unhex(notification(firstSubscription, number, 1, records)), 0xFFFF)[0])
}

// lost returns how many changes the error of Next says that were not given, or -1.
func lost(err error) int {
	if lost := (*LostError)(nil); errors.As(err, &lost) {
		return lost.Changes
	}
	return -1
}

// A program is loaded at each moment around a value: no value comes out of Next that the CPU
// took from the changed program, unless the names and types were asked for before that.
func TestSubscriptionStale(t *testing.T) {
	const good, wrong = "92 00000002 0007 0009", "92 00000002 0007 04d2" // 1234
	block, kind := described[0], described[2]
	second := 3 * time.Second // the CheckInterval
	for name, tt := range map[string]struct {
		do    func(t *testing.T, p *sender, s *Session, u *Subscription)
		given string        // before the end
		lost  int           // as lost says it
		after time.Duration // until the end
	}{
		"nothing changes but the program": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.changed()
		}, "none", -1, second},
		"before the value": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.changed()
			p.says(2, wrong)
		}, "", 1, 0},
		"before the value of another variable": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.changed()
			p.says(2, "92 00000001 0007 0009") // m0 is where it was
		}, "0 D1.m0: int16 9", -1, second},
		"before several values": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.during(block, func() {
				p.send(3, wrong)
				p.send(4, "92 00000001 0007 0009")
				p.send(5, wrong)
			})
			p.changed()
			p.says(2, wrong)
		}, "", 4, 0},
		"between the value and its check": {func(t *testing.T, p *sender, s *Session, _ *Subscription) {
			// Somebody else has the turn when the value comes, and the program changes until it is over.
			p.during("level", func() { p.send(2, good); p.wait = time.Second })
			_, _ = s.Access(t.Context())
			p.changed()
			synctest.Wait()
		}, "", 1, time.Second},
		"during its check, before the answer": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.during(block, func() { p.types[typeOfBlock][1].typ = 4 })
			p.says(2, good)
		}, "", 1, 0},
		"during its check, after the answer": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.during(kind, func() { p.types[typeOfBlock][1].typ = 4 })
			p.says(2, good) // it was good when it came
		}, "1 D1.m1: int16 9", -1, second},
		"during a check, and a value after that": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.during(kind, func() { p.types[typeOfBlock][1].typ = 4; p.send(3, wrong); p.send(4, wrong) })
			p.says(2, good)
		}, "1 D1.m1: int16 9", 2, 0},
		"after its check": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.says(2, good)
			synctest.Wait()
			p.changed()
			p.says(3, wrong)
		}, "1 D1.m1: int16 9", 1, 0},
		"and the value is gone": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.changed()
			p.says(2, "13 00000002")
		}, "", 1, 0},
		"and the value has another type": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.changed()
			p.says(2, "92 00000002 0008 05")
		}, "", 1, 0},
		"and the block is gone": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.change(func() { delete(p.names, 1) })
			p.says(2, good)
		}, "", 1, 0},
		"and the block has another name": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.change(func() { p.names[1] = "D2" })
			p.says(2, good)
		}, "", 1, 0},
		"and the type is refused": {func(_ *testing.T, p *sender, _ *Session, _ *Subscription) {
			p.change(func() { delete(p.types, typeOfBlock) })
			p.says(2, good)
		}, "", 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.subscribed(t, 2, SubscribeConfig{CheckInterval: second}, func(t *testing.T, s *Session, u *Subscription) {
				began := time.Now()
				tt.do(t, p, s, u)
				if tt.given != "" {
					expect(t, now(t, u), tt.given)
				}
				update, err := u.Next(t.Context())
				if took := time.Since(began).Truncate(time.Millisecond); !errors.Is(err, ErrStale) || took != tt.after || lost(err) != tt.lost ||
					strings.Contains(err.Error(), "1234") || !strings.Contains(err.Error(), `"D1.m1": `) {
					t.Errorf("%v: %v, %v; want %d lost after %v", took, update, err, tt.lost, tt.after)
				}
				p.requests()
				time.Sleep(time.Minute)
				if got := p.requests(); len(got) > 0 { // no check after the end
					t.Errorf("requests %q", got)
				}
				if err := u.Close(); err != nil || len(p.sent(1)) != 1 {
					t.Errorf("%v, deleted %q", err, p.sent(1))
				}
				if _, err := u.Next(t.Context()); !errors.Is(err, ErrStale) || lost(err) != tt.lost {
					t.Error(err)
				}
			})
		})
	}
}

// The first values are held back like the others, and those that come while they are checked
// wait for a check of their own.
func TestSubscribeStale(t *testing.T) {
	for name, tt := range map[string]struct {
		request int
		given   bool
	}{"before the answer": {0, false}, "after the answer": {2, true}} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				p.during(described[tt.request], func() {
					p.types[typeOfBlock][1].typ = 4
					p.send(2, "92 00000002 0007 04d2")
				})
				u, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(2)...)...)
				if !tt.given {
					if u != nil || !errors.Is(err, ErrStale) || len(p.sent(1)) != 1 {
						t.Errorf("%v, deleted %q", err, p.sent(1))
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				expect(t, now(t, u), "0 D1.m0: int16 0; 1 D1.m1: int16 1")
				if _, err := u.Next(t.Context()); !errors.Is(err, ErrStale) || lost(err) != 1 {
					t.Error(err)
				}
			})
		})
	}
}

// blocks is a plant with n data blocks of one type, or each of its own, with an Int a in
// each, and what the CPU is asked for in a check of the blocks from first on.
func blocks(n int, own bool) (p *plant, names []string, check func(first, n int) []string) {
	p = ints(0)
	clear(p.names)
	kind := func(i int) uint32 {
		if own {
			return 0x92000001 + uint32(i)
		}
		return 0x92000001
	}
	for i := range n {
		number := byte(1 + i)
		p.names[number], p.kinds[number] = fmt.Sprintf("D%d", number), kind(i)
		p.types[kind(i)] = []decl{{name: "a", id: 9, typ: 5}}
		p.values[fmt.Sprintf("%d.9", number)] = "00070001"
		names = append(names, fmt.Sprintf("D%d.a", number))
	}
	return p, names, func(first, n int) (all []string) {
		var of []string
		for i := first; i < first+n; i++ {
			all, of = append(all, fmt.Sprintf("8a0e%04x", i+1)), append(of, fmt.Sprintf("%d.1", i+1))
		}
		all = append(all, strings.Join(of, " "))
		for i := first; i < first+n && (own || i == first); i++ {
			all = append(all, fmt.Sprintf("%08x", kind(i)))
		}
		return all
	}
}

// What a check asks for: the variables that changed, or all when it is time for that. There
// is one at a time, and none when nothing has come. These are the numbers in the README.
func TestSubscriptionCheckRequests(t *testing.T) {
	for name, tt := range map[string]struct {
		blocks   int
		own      bool
		together bool // what is asked for then, TestBlocksTogether says
		one, all int
	}{
		"1 block": {1, false, false, 3, 3}, "20 blocks": {20, false, false, 3, 22}, "20 blocks and types": {20, true, false, 3, 41},
		"1 block, all together": {1, false, true, 3, 3}, "20 blocks, all together": {20, true, true, 3, 3},
	} {
		t.Run(name, func(t *testing.T) {
			plant, names, check := blocks(tt.blocks, tt.own)
			plant.together = tt.together
			p := &sender{plant: plant}
			p.bubble(t, func(t *testing.T, s *Session, program *Program) {
				u, err := s.Subscribe(t.Context(), SubscribeConfig{CheckInterval: time.Minute}, variables(t, program, names...)...)
				if err != nil {
					t.Fatal(err)
				}
				_ = now(t, u)
				asked := func(what string, n int, want []string) {
					t.Helper()
					synctest.Wait()
					if got := p.requests(); !tt.together && !slices.Equal(got, want) || len(got) != n {
						t.Errorf("%s: %d requests %q, want %q", what, len(got), got, want)
					}
				}
				first := tt.all
				if tt.together {
					first += 2 // the refusal of one block, and the access level
				}
				asked("first", first, check(0, tt.blocks))
				last := tt.blocks - 1
				p.says(2, fmt.Sprintf("92 %08x 0007 0009", last+1))
				asked("one value", tt.one, check(last, 1))
				p.says(3, "")
				p.says(5, "") // one was missed, and there is nothing to check
				asked("no value", 0, nil)
				values := ""
				for i := range names {
					values += fmt.Sprintf("92 %08x 0007 000a", i+1)
				}
				p.says(6, values)
				asked("all values", tt.all, check(0, tt.blocks))

				// Ten updates during a check have one together.
				p.during(check(last, 1)[1], func() {
					for i := range uint32(10) {
						p.send(8+i, fmt.Sprintf("92 %08x 0007 000b", last+1))
					}
				})
				p.says(7, fmt.Sprintf("92 %08x 0007 000c", last+1))
				asked("values in a check", 2*tt.one, append(check(last, 1), check(last, 1)...))

				time.Sleep(time.Minute)
				asked("nothing", tt.all, check(0, tt.blocks))
				time.Sleep(time.Minute - time.Second)
				asked("nothing, and not long enough", 0, nil)
				time.Sleep(time.Second)
				asked("nothing again", tt.all, check(0, tt.blocks))
			})
		})
	}
}

// When something changes all the time, all variables are checked nevertheless, and the
// updates come with the time of two checks at most.
func TestSubscriptionBusy(t *testing.T) {
	plant, names, _ := blocks(20, false)
	p := &sender{plant: plant}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		u, err := s.Subscribe(t.Context(), SubscribeConfig{CheckInterval: 5 * time.Second, Queue: minQueue}, variables(t, program, names...)...)
		if err != nil {
			t.Fatal(err)
		}
		const trip = 50 * time.Millisecond
		p.change(func() { p.trip = trip })
		go func() {
			for i := range uint32(300) { // 30 seconds
				p.send(2+i, fmt.Sprintf("92 00000001 0007 %04x", i))
				time.Sleep(100 * time.Millisecond)
			}
		}()
		_ = now(t, u)
		changes, slowest := 0, time.Duration(0)
		for changes < 300 {
			update, err := u.Next(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			slowest = max(slowest, time.Since(update.Received))
			changes += len(update.Changes) + update.Dropped
		}
		if slowest > (22+3)*trip || slowest < 22*trip {
			t.Errorf("after %v", slowest)
		}
		all := 0
		for _, r := range p.requests() {
			if r == "8a0e0014" { // the last block, which never changes
				all++
			}
		}
		// The first one, and one every 5 seconds after the last, which takes 1.1. It can be the
		// turn of a value first, some times.
		if all < 4 || all > 6 {
			t.Errorf("%d checks of all", all)
		}
	})
}

// Tags have the sub-area of the areas in the request, which the CPU of the tests holds them
// to. Their area has no name and no type that can change, so a check asks for its type only.
func TestSubscribeTags(t *testing.T) {
	p := &sender{plant: tagged()}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		names := []string{"inputs.Start", "outputs.Lamp", `bit memory."Level.1"`, "bit memory.Row", "bit memory.Pumps[2].y", "D1.x"}
		u, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, names...)...)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, now(t, u), `0 inputs.Start: bool true; 1 outputs.Lamp: uint8 129; 2 bit memory."Level.1": int16 -7; `+
			"3 bit memory.Row: []uint16 [1 2]; 4 bit memory.Pumps[2].y: int16 3; 5 D1.x: int16 5")
		if got, want := p.requests(), []string{"8a0e0001", "1.1", "90010000", "90020000", "90030000", "92020001", "92000001"}; !slices.Equal(got, want) {
			t.Errorf("requests %q, want %q", got, want)
		}
		p.says(2, "92 00000002 000a 82")
		expect(t, now(t, u), "1 outputs.Lamp: uint8 130")
		if got := p.requests(); !slices.Equal(got, []string{"90020000"}) {
			t.Errorf("requests %q", got)
		}
		p.change(func() { p.types[typeMemory][0].id = 14 })
		p.says(3, "92 00000003 0007 0009") // another tag was changed
		expect(t, now(t, u), `2 bit memory."Level.1": int16 9`)
		p.change(func() {
			for i := range p.types[typeMemory] {
				p.types[typeMemory][i].id += 20
			}
		})
		p.says(4, "92 00000003 0007 04d2")
		if _, err := u.Next(t.Context()); !errors.Is(err, ErrStale) || lost(err) != 1 || !strings.Contains(err.Error(), "Level.1") {
			t.Error(err)
		}
	})
}

// A variable without an address of its own is refused before anything is sent, and its parts
// are not. An update has those that changed, each with its name, and no whole.
func TestSubscribeParts(t *testing.T) {
	p := &sender{plant: tagged()}
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		v := variables(t, program, "D1.x", "bit memory.Pumps[2]")
		_, err := s.Subscribe(t.Context(), SubscribeConfig{}, v...)
		if !errors.Is(err, ErrUnsupported) || len(p.sent(0)) > 0 ||
			!strings.HasSuffix(err.Error(), fmt.Sprintf(`"bit memory.Pumps[2]" has no address of its own; subscribe to its %d parts, which Variable.Parts gives`, len(v[1].Parts()))) {
			t.Errorf("%v, %d created", err, len(p.sent(0)))
		}
		u, err := s.Subscribe(t.Context(), SubscribeConfig{}, v[1].Parts()...)
		if err != nil {
			t.Fatal(err)
		}
		update, err := u.Next(t.Context())
		if err != nil || len(update.Changes) != len(v[1].Parts()) {
			t.Errorf("%v, %v", update, err)
		}
		p.says(2, "92 00000001 0007 0008")
		expect(t, now(t, u), "0 "+v[1].Parts()[0].Name()+": int16 8")
	})
}

// A whole array that the CPU refuses has the refusal. Its elements are not asked for.
func TestSubscribeRefusedArray(t *testing.T) {
	p := &sender{plant: tagged()}
	delete(p.values, "area82.11")
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		u, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, "bit memory.Row", "D1.x")...)
		if err != nil {
			t.Fatal(err)
		}
		update, err := u.Next(t.Context())
		if err != nil || !isRefusal(update.Changes[0].Err) || update.Changes[0].Value != nil || update.Changes[0].Parts != 0 || update.Changes[1].Value != int16(5) {
			t.Errorf("%+v, %v", update, err)
		}
		if got := p.requests(); slices.ContainsFunc(got, func(r string) bool { return strings.Contains(r, "82.11") }) {
			t.Errorf("requests %q", got)
		}
	})
}

// A variable that never had a value is not looked at, as Read does not.
func TestSubscriptionWithoutValue(t *testing.T) {
	p := &sender{plant: ints(2)}
	delete(p.values, "1.101")
	p.subscribed(t, 2, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		p.changed()
		p.says(2, "03 00000002")
		expect(t, now(t, u), "1 D1.m1: (the CPU refused a value of the subscription with return value 0x0000000000000003 (code 3))")
		if got := p.requests(); len(got) > 0 {
			t.Errorf("requests %q", got)
		}
		time.Sleep(DefaultCheckInterval + time.Second)
		if got := p.requests(); !slices.Equal(got, described) || u.reason() != nil {
			t.Errorf("requests %q, %v", got, u.reason())
		}
		p.says(3, "92 00000002 0007 04d2") // now it has one
		if _, err := u.Next(t.Context()); !errors.Is(err, ErrStale) || lost(err) != 1 {
			t.Error(err)
		}
	})
}

// What waits for its check when the subscription ends is lost, and counted. What had passed
// it is given, except after Close.
func TestSubscriptionLost(t *testing.T) {
	for name, tt := range map[string]struct {
		end         func(p *sender, s *Session, u *Subscription)
		want        error
		given, lost int
	}{
		"closed":          {func(_ *sender, _ *Session, u *Subscription) { _ = u.Close() }, ErrSubscriptionClosed, 0, 5},
		"session closed":  {func(_ *sender, s *Session, _ *Subscription) { _ = s.Close() }, ErrClosed, 1, 4},
		"connection":      {func(p *sender, _ *Session, _ *Subscription) { _ = p.c.raw.Close() }, ErrDisconnected, 1, 4},
		"a wrong message": {func(p *sender, _ *Session, _ *Subscription) { p.send(2, "") }, ErrProtocol, 1, 4},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sender{plant: ints(2)}
			p.subscribed(t, 2, SubscribeConfig{Queue: 3}, func(t *testing.T, s *Session, u *Subscription) {
				p.says(2, "92 00000001 0007 0007")
				synctest.Wait()
				p.change(func() { p.trip = time.Second })
				p.send(3, "92 00000001 0007 0008")
				synctest.Wait()
				p.send(4, "92 00000001 0007 0009")
				p.send(5, "92 00000001 0007 000a 13 00000002")
				synctest.Wait()
				tt.end(p, s, u)
				synctest.Wait()
				expect(t, queued(u), fmt.Sprintf("%d %[1]d %[1]d", tt.given))
				for range tt.given {
					expect(t, now(t, u), "0 D1.m0: int16 7")
				}
				for range 2 {
					_, err := u.Next(t.Context())
					if !errors.Is(err, tt.want) || lost(err) != tt.lost ||
						!strings.HasSuffix(err.Error(), fmt.Sprintf("; changes that had come and were not given: %d", tt.lost)) {
						t.Errorf("%v; want %d lost", err, tt.lost)
					}
				}
			})
		})
	}
}

// Gaps are told at the end as well, also when there is nothing else to tell.
func TestSubscriptionLostMissed(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		p.change(func() { p.trip = time.Second })
		p.send(3, "92 00000001 0007 0008") // 2 is missing
		p.send(7, "")                      // 4 to 6
		p.send(9, "92 00000001 0007 0009") // 8
		synctest.Wait()
		_ = p.c.raw.Close()
		_, err := u.Next(t.Context())
		if got := (*LostError)(nil); !errors.As(err, &got) || got.Changes != 2 || got.Missed != 5 ||
			!strings.HasSuffix(err.Error(), "; changes that had come and were not given: 2; notifications that the CPU had left out: 5") {
			t.Error(err)
		}
	})
	p = &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		p.send(4, "")
		synctest.Wait()
		_ = u.Close()
		_, err := u.Next(t.Context())
		if got := (*LostError)(nil); !errors.As(err, &got) || got.Changes != 0 || got.Missed != 2 || !errors.Is(err, ErrSubscriptionClosed) {
			t.Error(err)
		}
	})
}

// A gap without a change has nothing to check, but it must not take a value with it that
// came before it and waits behind a check that is under way.
func TestSubscriptionGapBehindValue(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{CheckInterval: time.Second}, func(t *testing.T, s *Session, u *Subscription) {
		p.change(func() { p.trip = 300 * time.Millisecond })
		time.Sleep(time.Second + 50*time.Millisecond) // the check of all has begun, with nothing in the queue
		p.says(2, "92 00000001 0007 0008")
		p.says(5, "")
		synctest.Wait()
		expect(t, queued(u), "0 0 2")
		expect(t, now(t, u), "none")
		time.Sleep(900 * time.Millisecond) // that check is over, and was not for it
		expect(t, now(t, u), "none")
		time.Sleep(900 * time.Millisecond)
		expect(t, now(t, u), "0 D1.m0: int16 8")
		expect(t, now(t, u), " missed 2")
	})
}

// What a full queue takes in memory has a limit, whatever the variables are: a Date has 2
// octets in a notification, and 24 in Go, or 20 where an int has 32 bits.
func TestSubscriptionQueueMemory(t *testing.T) {
	const n = 16000
	each, most := 256+n*24, 43
	if strconv.IntSize == 32 {
		each, most = 256+n*20, 52
	}
	p := ints(1)
	p.types[typeOfBlock] = append(p.types[typeOfBlock], decl{name: "dates", id: 1, typ: 9, dims: []Dimension{{0, n}}})
	_, program := p.browsed(t)
	v := variables(t, program, "D1.dates")
	for _, queue := range []int{most + 1, maxQueue} {
		if _, err := newSubscription(&Session{}, SubscribeConfig{Queue: queue}, v); !errors.Is(err, ErrLimit) || !strings.HasSuffix(err.Error(), fmt.Sprintf("with up to %d octets each, which is more than 16777216 together; the most for these variables is %d", each, most)) {
			t.Errorf("%d: %v", queue, err)
		}
	}
	u, err := newSubscription(&Session{}, SubscribeConfig{Queue: most}, v)
	if err != nil {
		t.Fatal(err)
	}
	u.counter = 1
	memory := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := memory()
	for i := range uint32(100) {
		b := unhex("0400 0000 0000 00" + vlq(uint64(i+1), false) + "01 92 00000001 1003" + vlq(n, false))
		b = append(b, make([]byte, 2*n)...)
		u.receive(wire.Response{Payload: append(b, unhex("00 00000000")...)})
	}
	if last := u.queue[most-1].Changes[0]; last.Err != nil {
		t.Fatal(last.Err)
	}
	if used := memory() - before; len(u.queue) != most || u.err != nil || used > maxQueued+1<<20 || used < maxQueued/2 {
		t.Errorf("%d updates, %v, %d octets", len(u.queue), u.err, used)
	}
	runtime.KeepAlive(u)
}

// The queue has all updates together: those that Next can give, those in a check, and those
// that wait. They are put together only with their like, however slow the check is.
func TestSubscriptionQueueInCheck(t *testing.T) {
	p := &sender{plant: ints(2)}
	p.subscribed(t, 2, SubscribeConfig{Queue: 4}, func(t *testing.T, s *Session, u *Subscription) {
		say := func(number uint32, records string) {
			p.send(number, records)
			synctest.Wait()
		}
		state := func(want string) {
			t.Helper()
			synctest.Wait()
			expect(t, queued(u), want)
		}
		say(2, "92 00000001 0007 0001")
		say(3, "92 00000002 0007 0002")
		state("2 2 2")
		p.change(func() { p.trip = time.Second })
		say(4, "92 00000001 0007 0003")
		say(5, "92 00000002 0007 0004")
		state("2 3 4")
		say(6, "92 00000001 0007 0005") // the two that can be given become one
		state("1 2 4")
		say(8, "92 00000001 0007 0006") // and now two that wait
		state("1 2 4")
		time.Sleep(3 * time.Second)
		state("2 4 4") // one check is over, and the next one is for both
		say(9, "92 00000001 0007 0007")
		say(10, "92 00000002 0007 0008")
		state("1 2 4")
		expect(t, now(t, u), "0 D1.m0: int16 3; 1 D1.m1: int16 2 dropped 1")
		expect(t, now(t, u), "none")
		time.Sleep(3 * time.Second)
		expect(t, now(t, u), "0 D1.m0: int16 6; 1 D1.m1: int16 4 missed 1 dropped 1")
		expect(t, now(t, u), "none")
		time.Sleep(3 * time.Second)
		expect(t, now(t, u), "0 D1.m0: int16 7")
		expect(t, now(t, u), "1 D1.m1: int16 8")
		expect(t, now(t, u), "none")
	})
}

// A notification that only says that one was missed has nothing to check. It waits behind a
// value that has.
func TestSubscriptionMissedInCheck(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		p.change(func() { p.trip = time.Second })
		p.send(2, "92 00000001 0007 0009")
		p.send(4, "")
		expect(t, now(t, u), "none")
		time.Sleep(3 * time.Second)
		expect(t, now(t, u), "0 D1.m0: int16 9")
		expect(t, now(t, u), " missed 1")
		// And it does not wait for a check of something else.
		time.Sleep(DefaultCheckInterval - 3*time.Second + time.Millisecond)
		p.send(6, "")
		expect(t, now(t, u), " missed 1")
		p.send(7, "92 00000001 0007 000a")
		expect(t, now(t, u), "none")
		time.Sleep(7 * time.Second)
		expect(t, now(t, u), "0 D1.m0: int16 10")
	})
}

// A check that gets no answer ends the subscription: there would be no other one.
func TestSubscriptionCheckWithoutAnswer(t *testing.T) {
	for _, silent := range described {
		p := &sender{plant: ints(1)}
		p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
			p.during(silent, func() { p.wait = 2 * maxCheckTime })
			began := time.Now()
			p.send(2, "92 00000001 0007 0009")
			_, err := u.Next(t.Context())
			if took := time.Since(began); took != maxCheckTime || lost(err) != 1 || !errors.Is(err, context.DeadlineExceeded) ||
				errors.Is(err, ErrStale) || !strings.Contains(err.Error(), "the check of the variables took more than 1m0s") || s.Err() != nil {
				t.Errorf("%s: %v after %v; %v", silent, err, took, s.Err())
			}
		})
	}
}

// Close stops a check that is under way.
func TestSubscriptionCloseInCheck(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.subscribed(t, 1, SubscribeConfig{}, func(t *testing.T, s *Session, u *Subscription) {
		p.change(func() { p.trip = time.Second })
		time.Sleep(DefaultCheckInterval + 100*time.Millisecond)
		began := time.Now()
		if err := u.Close(); err != nil {
			t.Error(err)
		}
		if took := time.Since(began); took != 900*time.Millisecond { // the reply that was asked for
			t.Errorf("after %v", took)
		}
		time.Sleep(time.Minute)
		if got := p.requests(); len(got) != 1 {
			t.Errorf("requests %q", got)
		}
	})
}

// The session closes while the subscription starts to be watched: it does not start then.
func TestSubscribeWhileClosing(t *testing.T) {
	p := &sender{plant: ints(1)}
	p.remove = func(uint32) string { return "" }
	p.bubble(t, func(t *testing.T, s *Session, program *Program) {
		p.change(func() {
			p.answered = func(request, payload string) string {
				if request == described[2] { // the last reply that Subscribe waits for
					go func() { _ = s.Close() }()
					p.wait = time.Millisecond
				}
				return payload
			}
		})
		if _, err := s.Subscribe(t.Context(), SubscribeConfig{}, variables(t, program, numbered(1)...)...); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	})
}

// A notification without a change costs next to nothing, and one with values no more than
// these and the update.
func TestSubscriptionAllocations(t *testing.T) {
	p := ints(40)
	_, program := p.browsed(t)
	v := variables(t, program, numbered(40)...)
	u, err := newSubscription(&Session{}, SubscribeConfig{}, v)
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for i := range v {
		all += fmt.Sprintf("92 %08x 0007 %04x", i+1, 1000+i)
	}
	number := uint32(0)
	receive := func(records string) func() {
		tail := unhex(records + "00 00000000")
		return func() {
			number++
			b := append(unhex("0400 0000 0000 00"), unhex(vlq(uint64(number), false)+"00 065b8ba19931a9 00")...)
			u.receive(wire.Response{Payload: append(b, tail...)})
		}
	}
	u.counter = 0
	receive(all)()
	base := testing.AllocsPerRun(100, func() { _ = append(unhex("0400 0000 0000 00"), unhex("05 00 065b8ba19931a9 00")...) })
	if n := testing.AllocsPerRun(200, receive("")) - base; n > 8 {
		t.Errorf("%.0f allocations without a change", n)
	}
	if n := testing.AllocsPerRun(200, receive(all)) - base; n > 40+30 {
		t.Errorf("%.0f allocations for 40 values", n)
	}
	if u.err != nil {
		t.Error(u.err)
	}
}

// Whatever a CPU sends for a subscription, the queue keeps its length and each update has a
// variable once.
func FuzzSubscription(f *testing.F) {
	for _, s := range []string{
		"040000000000 00 01 01 92 00000001 0007 0005 92 00000002 1002 06 0402 41420000 00",
		"040000000000 00 05 01 13 00000001 92 00000002 0007 0006 00",
		"040000000000 00 06 00 01020304050607 01 9b 01 0007 0007 00",
	} {
		b := unhex(s)
		f.Add(append([]byte{byte(len(b))}, b...))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		integer, _ := formOf(5, 0)
		text, _ := formOf(19, 4)
		u, err := newSubscription(&Session{log: slog.New(slog.DiscardHandler)}, SubscribeConfig{Queue: minQueue}, []*Variable{
			{id: 0x8A0E0001, steps: []step{{member: &Member{DataType: 5}}}, form: integer},
			{id: 0x8A0E0001, steps: []step{{member: &Member{DataType: 19, Length: 4}}}, form: text},
		})
		if err != nil {
			t.Fatal(err)
		}
		u.counter = 1
		values := 0
		for len(data) > 0 { // a length and a notification, again and again
			n := min(int(data[0]), len(data)-1)
			u.receive(wire.Response{Payload: data[1 : 1+n]})
			data = data[1+n:]
			values++
			switch n % 4 { // as confirm does at its begin and its end
			case 0:
				u.marked = len(u.queue)
			case 1:
				u.confirmed = u.marked
			}
			if u.confirmed > u.marked || u.marked > len(u.queue) || len(u.queue) > minQueue || u.err != nil && u.ended.Err() == nil {
				t.Fatalf("%d updates, %v", len(u.queue), u.err)
			}
		}
		for i, update := range u.queue {
			seen := map[int]bool{}
			for _, c := range update.Changes {
				if seen[c.Index] || c.Variable != u.variables[c.Index] || (c.Value == nil) == (c.Err == nil) {
					t.Errorf("%+v", c)
				}
				seen[c.Index] = true
			}
			if i == 0 && len(update.Changes) != 2 && update.Dropped == 0 && values == 1 || update.Dropped > 2*values {
				t.Errorf("%+v", update)
			}
		}
	})
}
