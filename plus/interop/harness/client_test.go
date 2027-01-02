//go:build interop

// SPDX-License-Identifier: MIT

package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

var errAbsent = errors.New("nothing of that name is there")

// client does the steps of a fixture with module plus, and notes what comes of each.
type client struct {
	address string
	pin     [sha256.Size]byte
	fixture *fixture
	server  server

	log     bytes.Buffer // of the session, at the level debug
	session *plus.Session
	program *plus.Program // what Browse found, or nil
	failed  error         // why there is no program

	step    int
	results []result
}

// note adds the outcome for one name of the step.
func (c *client) note(name string, value any, err error, w want) {
	c.results = append(c.results, result{place{c.step, name}, outcome{value, err}, w})
}

// ask does every step in one session, as far as the steps do not say otherwise, and then
// reads the arrays and structures as a whole.
func ask(ctx context.Context, address string, pin [sha256.Size]byte, f *fixture, s server) []result {
	c := &client{address: address, pin: pin, fixture: f, server: s, step: -1}
	c.open(ctx)
	for i, s := range f.steps {
		if c.session == nil {
			break // it is noted, and that fails
		}
		c.step = i
		c.do(ctx, s)
	}
	if c.session != nil {
		c.step = len(f.steps)
		c.wholes(ctx)
		c.note("the session, at the end", nil, c.session.Err(), want{})
		c.note("close", nil, c.session.Close(), want{})
	}
	return c.results
}

func (c *client) dial(ctx context.Context, pin [sha256.Size]byte, log *slog.Logger) (*plus.Session, error) {
	return plus.Dial(ctx, c.address, plus.Config{PinnedSHA256: [][sha256.Size]byte{pin}, Logger: log, OpenTimeout: time.Minute})
}

func (c *client) open(ctx context.Context) {
	var err error
	c.log.Reset()
	c.session, err = c.dial(ctx, c.pin, slog.New(slog.NewTextHandler(&c.log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	c.program, c.failed = nil, nil
	c.note("open", nil, err, want{})
}

// browse returns the program, which is asked for once in a session.
func (c *client) browse(ctx context.Context) (*plus.Program, error) {
	if c.program == nil && c.failed == nil {
		c.program, c.failed = c.session.Browse(ctx)
	}
	return c.program, c.failed
}

// levels has what the fixtures call the access level of each number, and what module
// plus does. 0 is no level in a document of Siemens: the fixtures take it for full
// access, and module plus says that it is not known.
var levels = map[uint32]struct {
	word string
	plus plus.AccessLevel
}{0: {"full", plus.AccessUnknown}, 1: {"full", plus.AccessFull}, 2: {"read", plus.AccessRead}, 3: {"hmi", plus.AccessHMI}, 4: {"none", plus.AccessNone}}

func (c *client) do(ctx context.Context, s step) {
	switch s.Operation + " " + s.Outcome {
	case "list-blocks refused", "wrong-certificate certificate-refused":
	default:
		if s.Operation == "wrong-certificate" || s.Outcome != "" && s.Outcome != "success" {
			c.note(s.Operation, nil, fmt.Errorf("the outcome %q is not known to this suite", s.Outcome), want{})
			return
		}
	}
	switch s.Operation {
	case "session":
		info, device := c.session.Info(), c.fixture.Server.Device
		if c.server.trimmed {
			device = regexp.MustCompile(` *; *`).ReplaceAllString(strings.TrimSpace(device), ";")
		}
		c.note("device", info.Device, nil, want{value: device})
		c.note("version of TLS", info.TLSVersion, nil, want{value: uint16(tls.VersionTLS13)})
		c.note("certificate", sha256.Sum256(info.Certificate.Raw), nil, want{value: c.pin})
		c.note("certificate checked", info.CertificateChecked, nil, want{value: true})
	case "access-level":
		number := c.fixture.Server.AccessLevel
		level := levels[number]
		c.note("level of the fixture", s.Access, nil, want{value: level.word})
		a, err := c.session.Access(ctx)
		c.note("level", a, err, want{value: plus.Access{Level: level.plus, Number: number}})
	case "wrong-certificate":
		pin := c.pin
		pin[0] ^= 1
		other, err := c.dial(ctx, pin, nil)
		if err == nil {
			_ = other.Close()
		}
		c.note("another certificate", nil, err, want{is: plus.ErrCertificate})
		if refused := (*plus.CertificateError)(nil); errors.As(err, &refused) {
			c.note("certificate in the error", refused.SHA256, nil, want{value: c.pin})
		}
	case "reconnect":
		c.note("close", nil, c.session.Close(), want{})
		c.open(ctx)
	case "list-blocks":
		c.listBlocks(ctx, s)
	case "browse":
		c.members(ctx, s)
	case "read":
		p, err := c.browse(ctx)
		c.read(ctx, "", c.session, p, err, s.Values)
	case "concurrent-read":
		c.concurrentRead(ctx, s)
	case "type-by-number":
		c.typeByNumber(ctx, s.Block)
	default:
		c.note(s.Operation, nil, errors.New("the operation is not known to this suite"), want{})
	}
}

// listBlocks compares the data blocks, and the other blocks beside them.
func (c *client) listBlocks(ctx context.Context, s step) {
	expected := want{refusal: true, is: plus.ErrAuthenticationRequired}
	if s.Outcome != "refused" {
		all := []string{}
		for _, b := range s.Blocks {
			all = append(all, fmt.Sprintf("%d %s", b.Number, b.Name))
		}
		expected = want{value: all}
	}
	p, err := c.browse(ctx)
	if err != nil {
		c.note("data blocks", nil, err, expected)
		return
	}
	data, others, otherNames := []string{}, []string{}, []string{}
	for _, b := range p.Blocks {
		if b.Class == plus.ClassDataBlock {
			data = append(data, fmt.Sprintf("%d %s", b.Number, b.Name))
		} else {
			others = append(others, fmt.Sprintf("%08X %d %d %s", b.ID, b.Class, b.Number, b.Name))
		}
	}
	for _, b := range c.fixture.Server.OtherBlocks {
		otherNames = append(otherNames, fmt.Sprintf("%s %d %d %s", b.Object, b.Class, b.Number, b.Name))
	}
	c.note("data blocks", data, nil, expected)
	c.note("other blocks", others, nil, want{value: otherNames})
}

// found is a member as Browse found it, or an element of one.
type found struct {
	name string
	got  outcome
}

// flat lists the members of a type with the names that a fixture gives them: those of
// structures, and every element of an array. The value is the type, with the declared length
// of a text. A member that is not understood is there too, with its error.
func flat(prefix string, t *plus.Type) (all []found) {
	for _, m := range t.Members {
		for _, n := range indices(m.Dimensions) {
			n = prefix + m.Name + n
			if m.Struct != nil {
				all = append(all, flat(n+".", m.Struct)...)
				continue
			}
			all = append(all, found{n, outcome{typeName(strings.ToUpper(m.DataType.String()), m.Length), m.Err}})
		}
	}
	return all
}

func typeName(typ string, length uint16) string {
	if length == 0 {
		return typ
	}
	return fmt.Sprintf("%s[%d]", typ, length)
}

// members compares the types of everything that Browse found: no member is missing, and
// there is none more.
func (c *client) members(ctx context.Context, s step) {
	p, err := c.browse(ctx)
	if err != nil {
		c.note("browse", nil, err, want{})
		return
	}
	lengths := map[string]uint16{} // that the server declares
	for _, b := range c.fixture.Server.Blocks {
		for _, m := range b.Members {
			lengths[b.Name+"."+m.Name] = m.Length
		}
	}
	var all []found
	for _, b := range p.Blocks {
		switch {
		case b.Err != nil:
			c.note(b.Name, nil, b.Err, want{})
		case b.Type != nil:
			all = append(all, flat(b.Name+".", b.Type)...)
		}
	}
	for _, a := range p.Areas {
		if a.Type != nil { // one without tags may be refused
			all = append(all, flat(a.Name+".", a.Type)...)
		}
	}
	got := map[string]outcome{}
	for _, f := range all {
		if _, twice := got[f.name]; twice {
			c.note(f.name, "a second one", nil, want{is: errAbsent})
		}
		got[f.name] = f.got
	}
	for _, m := range s.Members {
		o, ok := got[m.Name]
		if !ok {
			o.err = errAbsent
		}
		delete(got, m.Name)
		plain, _, _ := strings.Cut(m.Name, "[")
		c.note(m.Name, o.value, o.err, want{value: typeName(m.Type, lengths[plain])})
	}
	for _, f := range all {
		if o, more := got[f.name]; more {
			c.note(f.name, o.value, o.err, want{is: errAbsent})
			delete(got, f.name)
		}
	}
}

// reading is the outcome for one name, and the number of its parts: those that are known
// before, and those that were asked for.
type reading struct {
	outcome
	planned, parts int
}

// get asks for everything with these names in one call.
func get(ctx context.Context, s *plus.Session, p *plus.Program, names []string) []reading {
	got := make([]reading, len(names))
	var all []*plus.Variable
	var index []int
	for i, n := range names {
		variable, err := p.Variable(n)
		if err != nil {
			got[i].err = err
			continue
		}
		got[i].planned = len(variable.Parts())
		all, index = append(all, variable), append(index, i)
	}
	if len(all) > 0 {
		results, err := s.Read(ctx, all...)
		for j, i := range index {
			if err != nil {
				got[i].err = err
			} else {
				got[i].outcome, got[i].parts = outcome{results[j].Value, results[j].Err}, results[j].Parts
			}
		}
	}
	return got
}

// read asks for all values in one call.
func (c *client) read(ctx context.Context, who string, s *plus.Session, p *plus.Program, err error, values []value) {
	var names []string
	for _, v := range values {
		names = append(names, v.Name)
	}
	var got []reading
	if err == nil {
		got = get(ctx, s, p, names)
	}
	for i, v := range values {
		if err != nil {
			c.note(who+v.Name, nil, err, v.want)
			continue
		}
		c.note(who+v.Name, got[i].value, got[i].err, v.want)
	}
	if who == "" && err == nil {
		c.subscribe(ctx, s, p, names, got)
	}
}

// subscribe asks for the first values of subscriptions to what was read, and has the server
// delete them. Each value has to be the one that Read gave, which the fixture or the server's
// declaration was compared with, or the same kind of error. No fixture has a change of a value.
func (c *client) subscribe(ctx context.Context, s *plus.Session, p *plus.Program, names []string, got []reading) {
	type expected struct {
		variable *plus.Variable
		want     want
	}
	var all []expected
	for i, r := range got {
		v, err := p.Variable(names[i])
		if err != nil {
			continue // read has that
		}
		e := expected{v, want{value: r.value}}
		refused := (*plus.RefusedError)(nil)
		switch {
		case r.planned > 0: // it has no address of its own
			_, err := s.Subscribe(ctx, plus.SubscribeConfig{}, v)
			c.note(names[i]+", subscribed", nil, err, want{is: plus.ErrUnsupported})
			continue
		case r.parts > 0 || errors.As(r.err, &refused): // or the server refused that one
			e.want = want{refusal: true}
		case r.err != nil:
			e.want = want{is: plus.ErrValue} // the only other error that a value has here
		}
		all = append(all, e)
	}
	for some := range slices.Chunk(all, 20) { // so that they fit in a request
		var variables []*plus.Variable
		for _, e := range some {
			variables = append(variables, e.variable)
		}
		where := "subscription from " + some[0].variable.Name()
		sub, err := s.Subscribe(ctx, plus.SubscribeConfig{Cycle: 100 * time.Millisecond}, variables...)
		if !slices.ContainsFunc(some, func(e expected) bool { return !e.want.refusal && e.want.is == nil }) {
			c.note(where, nil, err, want{refusal: true}) // not one value, so there is none
			continue
		}
		if err != nil {
			c.note(where, nil, err, want{})
			continue
		}
		update, err := sub.Next(ctx)
		c.note(where, len(update.Changes), err, want{value: len(some)})
		for _, change := range update.Changes {
			c.note(change.Variable.Name()+", subscribed", change.Value, change.Err, some[change.Index].want)
		}
		c.note(where+", close", nil, sub.Close(), want{})
	}
}

// concurrentRead reads in sessions that are open at the same time, beside the first one.
func (c *client) concurrentRead(ctx context.Context, s step) {
	c.note("clients", s.Clients > 1, nil, want{value: true})
	others := make([]*client, s.Clients)
	for i := range others {
		session, err := c.dial(ctx, c.pin, nil)
		if err != nil {
			c.note(fmt.Sprintf("client %d: open", i), nil, err, want{})
			return
		}
		defer func() { _ = session.Close() }()
		others[i] = &client{step: c.step, session: session}
	}
	var wg sync.WaitGroup
	for i, o := range others {
		wg.Go(func() {
			p, err := o.browse(ctx)
			o.read(ctx, fmt.Sprintf("client %d: ", i), o.session, p, err, s.Values)
		})
	}
	wg.Wait()
	for _, o := range others {
		c.results = append(c.results, o.results...)
	}
}

// typeByNumber looks at the type of one block, and at how the server gave the types:
// module plus asks for each by its id, and for all at once only when that is refused.
// Without the second look, a fault in the first way would not show.
func (c *client) typeByNumber(ctx context.Context, number uint32) {
	var expected []string
	for _, b := range c.fixture.Server.Blocks {
		if b.Number == number {
			for _, m := range b.Members {
				expected = append(expected, m.Name+" "+m.Type)
			}
		}
	}
	p, err := c.browse(ctx)
	if err != nil {
		c.note("type", nil, err, want{value: expected})
		return
	}
	for _, b := range p.Blocks {
		if b.Class == plus.ClassDataBlock && b.Number == number {
			var got []string
			if b.Type != nil {
				for _, f := range flat("", b.Type) {
					got = append(got, fmt.Sprintf("%s %s", f.name, f.got.value))
				}
			}
			c.note("type", got, b.Err, want{value: expected})
		}
	}
	c.note("all types at once", strings.Contains(c.log.String(), `msg="s7commplus: asked for all at once" what=types`), nil, want{value: c.server.together})
}
