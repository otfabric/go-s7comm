// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// What a request does when its context ends, when the CPU answers something
// else, when the connection is lost, and when others want to send one too.

// framesOf is a reply in frames of size octets.
func framesOf(f wire.Function, seq uint16, payload []byte, size int) [][]byte {
	b := binary.BigEndian.AppendUint16([]byte{0x32, 0, 0}, uint16(f))
	b = append(binary.BigEndian.AppendUint16(append(b, 0, 0), seq), 0)
	return wire.Frames(2, append(b, payload...), size)
}

// slow has a limit for closing too that is not reached, for a CPU that answers Close.
func slow() Config {
	cfg := pinned()
	cfg.CloseTimeout = time.Minute
	return cfg
}

// cancelled calls Browse, cancels it when the CPU has the request, and checks
// that it returns at once.
func cancelled(t *testing.T, s *Session, asked <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { <-asked; cancel() }()
	if _, err := s.Browse(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// A late reply is dropped, however it looks, and the session goes on with the
// next numbers. A reply that is not the one to the request ends the session.
func TestLateReply(t *testing.T) {
	large := unhex(programOf(strings.Repeat("a1 8a120001 9412 00 00 a3 8169 0015 14 4142434445464748494a4142434445464748494a a2", 40000)))
	small := unhex(programOf(dataBlock(1)))
	event := append(unhex("72fe0010"), make([]byte, 16)...)
	reply := func(payload []byte, size int) func(*cpu, request) {
		return func(c *cpu, r request) {
			for _, f := range framesOf(r.function, r.sequence, payload, size) {
				c.send(f)
			}
		}
	}
	for name, tt := range map[string]struct {
		send func(*cpu, request)
		want error // with which the session ends, or nil
	}{
		"in many frames": {reply(small, 1), nil},
		"with system events between the frames": {func(c *cpu, r request) {
			for _, f := range framesOf(r.function, r.sequence, small, 20) {
				c.send(event)
				c.send(f)
			}
		}, nil},
		"large":      {reply(large, 0xFFFF), nil},
		"refused":    {reply(unhex(refused), 900), nil},
		"unreadable": {reply([]byte{0xFF}, 900), nil},
		"an error":   {func(c *cpu, r request) { c.send(framesOf(0x04B1, r.sequence, unhex(refused), 900)[0]) }, nil},
		"of another function": {func(c *cpu, r request) {
			c.send(framesOf(wire.FuncDeleteObject, r.sequence, small, 900)[0])
			c.drain()
		}, ErrProtocol},
		"with another number": {func(c *cpu, r request) {
			c.send(framesOf(r.function, r.sequence+1, small, 900)[0])
			c.drain()
		}, ErrProtocol},
		"twice": {func(c *cpu, r request) {
			f := framesOf(r.function, r.sequence, small, 900)[0]
			c.send(append(bytes.Clone(f), f...))
			c.drain()
		}, ErrProtocol},
		"over the limit": {func(c *cpu, r request) {
			reply(make([]byte, maxBrowseMessage), 0xFFFF)(c, r)
			c.drain()
		}, ErrLimit},
		"not there, and the connection lost": {func(*cpu, request) {}, ErrDisconnected},
	} {
		t.Run(name, func(t *testing.T) {
			asked, answer := make(chan struct{}), make(chan struct{})
			next := make(chan request, 1)
			s := opened(t, slow(), func(c *cpu) {
				r := c.expect(wire.FuncExplore)
				close(asked)
				<-answer
				tt.send(c, r)
				if tt.want != nil {
					return
				}
				n := c.expect(wire.FuncExplore)
				next <- n
				c.reply(n, programOf(dataBlock(1)))
				project{}.serve(c)
			})
			cancelled(t, s, asked)
			if s.Err() != nil {
				t.Errorf("the session ended with the context: %v", s.Err())
			}
			close(answer)
			if tt.want != nil {
				waitDone(t, s)
				if _, err := s.Browse(t.Context()); !errors.Is(err, tt.want) || !errors.Is(s.Err(), tt.want) {
					t.Errorf("%v, and the session with %v; want %v", err, s.Err(), tt.want)
				}
				return
			}
			p, err := s.Browse(t.Context())
			if err != nil || len(p.Blocks) != 1 || s.Err() != nil {
				t.Fatalf("%+v, %v; the session: %v", p, err, s.Err())
			}
			// Both counters have gone one further, as if there had been no cancel.
			if n := <-next; n.sequence != 4 || !bytes.Equal(n.payload, wire.Explore(4, testSession, wire.ProgramID, 2, wire.AttrName, wire.AttrNumber)[14:]) {
				t.Errorf("the next request: %+v", n)
			}
		})
	}
}

// The same function check holds when nobody cancelled.
func TestReplyOfAnotherFunction(t *testing.T) {
	s := opened(t, pinned(), func(c *cpu) {
		c.reply(c.expect(wire.FuncExplore), programOf(dataBlock(1)))
		r := c.expect(wire.FuncGetMultiVariables)
		r.function = wire.FuncDeleteObject
		c.reply(r, "00")
		c.drain()
	})
	if p, err := s.Browse(t.Context()); p != nil || !errors.Is(err, ErrProtocol) || !errors.Is(s.Err(), ErrProtocol) {
		t.Errorf("%+v, %v; the session: %v", p, err, s.Err())
	}
}

// The larger limit is for the reply to Browse only, a late one included.
func TestLimitGoesDownAgain(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late %v", late), func(t *testing.T) {
			asked, answer, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
			s := opened(t, pinned(), func(c *cpu) {
				r := c.expect(wire.FuncExplore)
				close(asked)
				<-answer
				c.reply(r, refused)
				if !late {
					c.reply(c.expect(wire.FuncGetVarSubStreamed), refused)
				}
				<-over
				for range 2 {
					c.send(append(unhex("7202ffff"), make([]byte, 0xFFFF)...))
				}
				c.drain()
			})
			if late {
				cancelled(t, s, asked)
				close(answer)
			} else {
				close(answer)
				if _, err := s.Browse(t.Context()); err == nil {
					t.Error("not refused")
				}
			}
			close(over)
			waitDone(t, s)
			if !errors.Is(s.Err(), ErrLimit) {
				t.Error(s.Err())
			}
		})
	}
}

// The number of a request has 16 bits. After the last one comes 0.
func TestSequenceWraps(t *testing.T) {
	var got []uint16
	done := make(chan struct{})
	s, err := Dial(t.Context(), startCPU(t, 1024, func(c *cpu) {
		defer close(done)
		c.open()
		for {
			r, err := c.read()
			if err != nil {
				return
			}
			got = append(got, r.sequence)
			answer := refused
			if r.function == wire.FuncExplore && binary.BigEndian.Uint32(r.payload) == wire.ProgramID {
				answer = programOf(dataBlock(1))
			}
			c.reply(r, answer)
		}
	}), slow())
	if err != nil {
		t.Fatal(err)
	}
	s.turn <- struct{}{}
	s.sequence = 0xFFFD
	<-s.turn
	if _, err := s.Browse(t.Context()); err != nil { // nine requests
		t.Error(err)
	}
	_ = s.Close()
	<-done
	if want := []uint16{0xFFFD, 0xFFFE, 0xFFFF, 0, 1, 2, 3, 4, 5, 6}; !slices.Equal(got, want) {
		t.Errorf("%x, want %x", got, want)
	}
}

// Close after a cancel waits for the late reply, so that the CPU is asked to
// delete the session. When the reply does not come, Close has its limit.
func TestCancelThenClose(t *testing.T) {
	t.Run("late reply", func(t *testing.T) {
		asked, answer, deleted := make(chan struct{}), make(chan struct{}), make(chan bool, 1)
		s := opened(t, slow(), func(c *cpu) {
			r := c.expect(wire.FuncExplore)
			close(asked)
			<-answer
			c.reply(r, programOf(""))
			r, err := c.read()
			deleted <- err == nil && r.function == wire.FuncDeleteObject
			c.reply(r, "00")
			c.drain()
		})
		cancelled(t, s, asked)
		time.AfterFunc(10*time.Millisecond, func() { close(answer) })
		_ = s.Close()
		if !<-deleted || s.Err() != ErrClosed {
			t.Errorf("not deleted, or %v", s.Err())
		}
	})
	t.Run("no reply", func(t *testing.T) {
		cfg := pinned()
		cfg.CloseTimeout = 100 * time.Millisecond
		asked := make(chan struct{})
		s := opened(t, cfg, func(c *cpu) { c.expect(wire.FuncExplore); close(asked); c.drain() })
		cancelled(t, s, asked)
		start := time.Now()
		_ = s.Close()
		if d := time.Since(start); d < cfg.CloseTimeout || d > 10*time.Second || s.Err() != ErrClosed {
			t.Errorf("Close took %s: %v", d, s.Err())
		}
	})
	t.Run("connection lost", func(t *testing.T) {
		asked, lost := make(chan struct{}), make(chan struct{})
		s := opened(t, slow(), func(c *cpu) { c.expect(wire.FuncExplore); close(asked); <-lost })
		cancelled(t, s, asked)
		close(lost)
		waitDone(t, s)
		_ = s.Close()
		if !errors.Is(s.Err(), ErrDisconnected) {
			t.Error(s.Err())
		}
	})
}

// A CPU that takes nothing any more. The end of the context ends the session
// then, since a part of the request may have been sent.
func TestCancelWhileWriting(t *testing.T) {
	for name, until := range map[string]func(context.Context) (context.Context, context.CancelFunc){
		"deadline": func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 20*time.Millisecond)
		},
		"cancel": func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			time.AfterFunc(20*time.Millisecond, cancel)
			return ctx, cancel
		},
	} {
		t.Run(name, func(t *testing.T) {
			client, server := net.Pipe() // a write waits for its read
			release := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				iso, err := cotp.Accept(context.Background(), server, cotp.ServerConfig{MaxTPDULength: 1024})
				must(err)
				raw := newTSDUConn(iso)
				defer func() { _ = raw.Close() }()
				(&cpu{t: t, raw: raw, stream: raw, in: wire.NewReader(raw, 1<<20)}).open()
				<-release
			})
			defer wg.Wait()
			defer close(release)
			s, err := Open(t.Context(), client, slow())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := until(t.Context())
			defer cancel()
			ended := make(chan error, 1)
			go func() { _, err := s.Browse(ctx); ended <- err }()
			select {
			case err = <-ended:
			case <-time.After(20 * time.Second):
				t.Fatal("Browse goes on after its context has ended")
			}
			if !errors.Is(err, ctx.Err()) || !errors.Is(err, ErrDisconnected) || !strings.Contains(err.Error(), "half written") {
				t.Error(err)
			}
			if s.Err() != errHalfWritten {
				t.Errorf("the session: %v", s.Err())
			}
			if _, err := s.Browse(t.Context()); !errors.Is(err, errHalfWritten) {
				t.Errorf("the next one: %v", err)
			}
			start := time.Now()
			_ = s.Close()
			if d := time.Since(start); d > 10*time.Second || s.Err() != errHalfWritten {
				t.Errorf("Close took %s: %v", d, s.Err())
			}
		})
	}
}

// A context that ends while a request is being written, which then goes
// through, does not end the session.
func TestCancelDuringWrite(t *testing.T) {
	s := opened(t, pinned(), func(c *cpu) { c.ignore() })
	s.writeGrace = time.Minute
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 200 {
		if err := s.write(ctx, [][]byte{{0}}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Err() != nil {
		t.Error(s.Err())
	}
}

// A connection that fails while a request is sent, without any cancel.
func TestWriteFails(t *testing.T) {
	s := opened(t, pinned(), func(c *cpu) { c.drain() })
	_ = s.transport.Close()
	if _, err := s.Browse(t.Context()); !errors.Is(err, ErrDisconnected) || !errors.Is(s.Err(), ErrDisconnected) {
		t.Errorf("%v; the session: %v", err, s.Err())
	}
}

// A reply that came before the session ended counts, whatever is seen first.
func TestWaitReplyBeforeTheEnd(t *testing.T) {
	s := &Session{done: make(chan struct{}), err: ErrDisconnected}
	close(s.done)
	for range 64 {
		x := &exchange{reply: make(chan wire.Response, 1)}
		x.reply <- wire.Response{Sequence: 7}
		if r, err := s.wait(t.Context(), x); r.Sequence != 7 || err != nil {
			t.Fatal(r, err)
		}
	}
	if _, err := s.wait(t.Context(), &exchange{}); err != ErrDisconnected {
		t.Error(err)
	}
}

// Many callers on one session, with contexts that end at any moment, and Close
// at any moment. The CPU answers each request with something that depends on
// it, and checks that they come one after the other.
func TestManyAtOnce(t *testing.T) {
	const blocks = 3
	kind := func(block uint32) uint32 { return 1000 + block }
	for round := range 6 {
		closed := round%2 == 0
		s := opened(t, slow(), func(c *cpu) {
			last, reads, deleted := uint16(2), uint32(0), false
			for {
				r, err := c.read()
				if err != nil {
					return
				}
				if last++; r.sequence != last || deleted {
					t.Errorf("request %d after %d, session deleted: %v", r.sequence, last-1, deleted)
				}
				if rand.IntN(10) == 0 {
					time.Sleep(time.Duration(rand.IntN(400)) * time.Microsecond)
				}
				answer, want := refused, []byte(nil)
				reads++
				switch r.function {
				case wire.FuncDeleteObject:
					deleted, answer, want = true, "00", wire.DeleteSession(0, testSession, 1)
				case wire.FuncGetMultiVariables:
					block := uint32(r.payload[11])
					answer, want = typeID(kind(block)), wire.ReadTypeID(0, testSession, 0x8A0E0000|block, reads)
				default:
					id := binary.BigEndian.Uint32(r.payload)
					want = wire.Explore(0, testSession, id, reads)
					switch {
					case id == wire.ProgramID:
						want = wire.Explore(0, testSession, id, reads, wire.AttrName, wire.AttrNumber)
						answer = programOf(dataBlock(1) + dataBlock(2) + dataBlock(3))
					case id > 1000 && id <= 1000+blocks: // as many members as the number of the block
						answer = typeWith(id, slices.Repeat([]string{intMember()}, int(id-1000))...)
					}
				}
				if !bytes.Equal(r.payload, want[14:]) {
					t.Errorf("%s %x, want %x", r.function, r.payload, want[14:])
				}
				c.reply(r, answer)
			}
		})
		s.writeGrace = time.Minute
		check := func(p *Program) {
			for i, b := range p.Blocks {
				if n := uint32(i + 1); b.Err != nil || b.Number != n || b.Type == nil || b.Type.ID != kind(n) || len(b.Type.Members) != int(n) {
					t.Errorf("block %d: %+v", n, b)
				}
			}
			for _, a := range p.Areas {
				if refused := (*RefusedError)(nil); !errors.As(a.Err, &refused) {
					t.Errorf("%+v", a)
				}
			}
			if len(p.Blocks) != blocks {
				t.Errorf("%d blocks", len(p.Blocks))
			}
		}
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				for range 40 {
					ctx, cancel := context.WithTimeout(t.Context(), time.Duration(rand.IntN(12000))*time.Microsecond)
					p, err := s.Browse(ctx)
					cancel()
					switch {
					case err == nil:
						check(p)
					case errors.Is(err, context.DeadlineExceeded), closed && errors.Is(err, ErrClosed):
					default:
						t.Error(err)
					}
				}
			})
		}
		if closed {
			time.Sleep(time.Duration(rand.IntN(20)) * time.Millisecond)
			for range 2 {
				wg.Go(func() { _ = s.Close() })
			}
		}
		wg.Wait()
		if closed {
			if s.Err() != ErrClosed {
				t.Error(s.Err())
			}
			continue
		}
		p, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		check(p)
	}
}
