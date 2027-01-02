// SPDX-License-Identifier: MIT

// Package cputest has a CPU for tests: it runs a TIA Portal project in this process, and answers
// the requests of package plus over TLS. What it sends has the form that the tests of package
// plus hold against recordings. It is no evidence for what a CPU does.
package cputest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
	"github.com/otfabric/go-s7comm/project"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func unhex(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	must(err)
	return b
}

// A CPU gives the numbers of the data types. Bool has two, and the last is that of a data block
// with optimized access.
var numbers = func() map[string]byte {
	all := map[string]byte{}
	for i := range 256 {
		all[plus.DataType(i).String()] = byte(i)
	}
	return all
}()

// Block is a block of the CPU.
type Block struct {
	ID, Number uint32
	Name       string
	Class      plus.Class
	Kind       uint32 // the id of its type
}

// cpu is a CPU made from a project: it lists what that has, and has a value for everything.
// It fails the test for every request that does not read, or is no part of a session or of a
// subscription.
type CPU struct {
	t      testing.TB
	Blocks []*Block
	areas  map[uint32]uint32 // the types, by the id of the area
	next   uint32            // the id of the next type

	mu               sync.Mutex
	Types            map[uint32][]testserver.Member
	Values           map[string]string // the value on the wire, by address, such as 8a0e0001.9.0
	Want             map[string]any    // the one in Go, by the name
	Address          map[string]string // by the name
	Log              []string          // the values that were asked for, a request each
	Created, Deleted int               // subscriptions
	conn             *conn
}

func (p *CPU) Change(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

// newCPU is a CPU that runs the project.
func New(t testing.TB, from *project.Project) *CPU {
	t.Helper()
	p := &CPU{t: t, areas: map[uint32]uint32{}, next: 0x92010000, Types: map[uint32][]testserver.Member{},
		Values: map[string]string{}, Want: map[string]any{}, Address: map[string]string{}}
	for i := range from.Blocks {
		b, members := &from.Blocks[i], from.Blocks[i].Members
		if b.Of != nil {
			if b.Of.Kind != project.KindUser {
				continue
			}
			members = from.Type(b.Of.Name).Members
		}
		number := uint32(b.Number)
		if number == 0 {
			number = uint32(100 + i)
		}
		own := &Block{0x8A0E0000 | number, number, b.Name, plus.ClassDataBlock, 0}
		own.Kind = p.add(from, members, fmt.Sprintf("%08x", own.ID), quoted(b.Name), 9)
		p.Blocks = append(p.Blocks, own)
	}
	for id, area := range map[uint32]struct {
		name string
		at   project.Area
		kind uint32
	}{80: {"inputs", project.AreaInput, 0x90010000}, 81: {"outputs", project.AreaOutput, 0x90020000}, 82: {"bit memory", project.AreaMemory, 0x90030000}} {
		var members []project.Member
		for _, table := range from.Tables {
			for _, tag := range table.Tags {
				if tag.State == project.StateGiven && tag.At.Area == area.at && !tag.At.Peripheral {
					members = append(members, project.Member{Name: tag.Name, Type: tag.Type})
				}
			}
		}
		if len(members) > 0 {
			kind := p.add(from, members, fmt.Sprintf("%08x", id), area.name, 9)
			p.Types[area.kind], p.areas[id] = p.Types[kind], area.kind
			delete(p.Types, kind)
		}
	}
	return p
}

// quoted returns a name as package plus takes it.
func quoted(name string) string {
	if strings.ContainsAny(name, ".[") {
		return `"` + name + `"`
	}
	return name
}

// dtl has the members of a DTL.
var dtl = []project.Member{}

func init() {
	for _, m := range []string{"YEAR UInt", "MONTH USInt", "DAY USInt", "WEEKDAY USInt", "HOUR USInt", "MINUTE USInt", "SECOND USInt", "NANOSECOND UDInt"} {
		name, typ, _ := strings.Cut(m, " ")
		dtl = append(dtl, project.Member{Name: name, Type: project.Type{Kind: project.KindElementary, Name: typ}})
	}
}

// add gives the CPU a type, and the values of its members at an address. first is the number
// of the first member.
func (p *CPU) add(from *project.Project, members []project.Member, address, name string, first uint32) uint32 {
	kind := p.next
	p.next++
	var all []testserver.Member
	for i, m := range members {
		c := testserver.Member{Name: m.Name, Member: wire.Member{ID: first + uint32(i), Flags: 0xA80, Length: uint16(m.Type.Length)}}
		total, row := uint32(1), uint32(1)
		for _, d := range m.Type.Dimensions {
			row = uint32(d.High - d.Low + 1)
			total *= row
			c.Dimensions = append(c.Dimensions, wire.Dimension{Lower: int32(d.Low), Count: row})
		}
		c.Type = numbers[m.Type.Name]
		var inner []project.Member
		switch m.Type.Kind {
		case project.KindUser:
			inner = from.Type(m.Type.Name).Members
		case project.KindStruct:
			inner = m.Type.Members
		case project.KindSystem, project.KindMissing: // one of the two ways in which a CPU could describe it
			inner = []project.Member{{Name: "ET", Type: project.Type{Kind: project.KindElementary, Name: "Time"}}}
		default:
			if m.Type.Name == "DTL" {
				inner = dtl
			}
		}
		if inner != nil && m.Type.Name != "DTL" {
			c.Type = numbers["Struct"]
		}
		at, full := fmt.Sprintf("%s.%d", address, c.ID), name+"."+quoted(m.Name)
		var whole string
		for n := range min(total, 24) { // the first elements of a long array
			at, full := at, full
			if len(c.Dimensions) > 0 {
				position := n
				if m.Type.Name == "Bool" && len(c.Dimensions) > 1 {
					position = n/row*((row+7)/8*8) + n%row
				}
				at += fmt.Sprintf(".%d", position)
				index, rest := make([]string, len(c.Dimensions)), n
				for k := len(index) - 1; k >= 0; k-- {
					d := c.Dimensions[k]
					index[k], rest = fmt.Sprint(int(d.Lower)+int(rest%d.Count)), rest/d.Count
				}
				full += "[" + strings.Join(index, ",") + "]"
			}
			if inner == nil {
				one, value := p.value(m.Type.Name, m.Type.Length)
				p.Values[at], p.Want[full], p.Address[full] = one, value, at
				whole += one[4:]
				continue
			}
			if len(c.Dimensions) > 0 {
				at += ".1"
			}
			if id := p.add(from, inner, at, full, 9); c.Struct == 0 {
				c.Struct = id
			} else { // the same type as that of the first element
				delete(p.Types, id)
			}
			if m.Type.Name == "DTL" {
				p.Want[full] = time.Date(2000+p.part(full, "YEAR"), time.Month(p.part(full, "MONTH")), p.part(full, "DAY"),
					p.part(full, "HOUR"), p.part(full, "MINUTE"), p.part(full, "SECOND"), p.part(full, "NANOSECOND"), time.UTC)
			}
		}
		if inner == nil && total <= 24 && len(c.Dimensions) == 1 && slices.Contains([]string{"Int", "Word", "Real", "DWord", "Byte"}, m.Type.Name) {
			p.Values[at] = "10" + p.Values[at+".0"][2:4] + hex.EncodeToString([]byte{byte(total)}) + whole
			p.Address[full] = at
		}
		all = append(all, c)
	}
	p.Types[kind] = all
	return kind
}

// part changes the value of a part of a DTL to one that is allowed there, and returns it. The
// year is without its first two digits.
func (p *CPU) part(name, part string) int {
	at := p.Address[name+"."+part]
	n := len(p.Want) % 12
	switch part {
	case "YEAR":
		p.Values[at] = fmt.Sprintf("0003%04x", 2000+n)
	case "NANOSECOND":
		p.Values[at] = fmt.Sprintf("0004%02x", n)
	default:
		n++
		p.Values[at] = fmt.Sprintf("0002%02x", n)
	}
	delete(p.Want, name+"."+part)
	return n
}

// value returns another value of a type each time, as far as the type has so many: on the
// wire, and in Go.
func (p *CPU) value(typ string, length int) (string, any) {
	n := (len(p.Values)+1)%50 + 1
	u, s, day := uint32(n), fmt.Sprintf("s%d", n%10), time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)
	switch typ {
	case "Bool":
		return fmt.Sprintf("0001%02x", n/2%2), n/2%2 == 1
	case "Byte":
		return fmt.Sprintf("000a%02x", n), uint8(n)
	case "USInt", "Char":
		return fmt.Sprintf("0002%02x", n), uint8(n)
	case "SInt":
		return fmt.Sprintf("0006%02x", 0x100-n), int8(-n)
	case "Word", "HW_IO", "HW_PWM", "CONN_OUC":
		return fmt.Sprintf("000b%04x", n), uint16(n)
	case "UInt":
		return fmt.Sprintf("0003%04x", n), uint16(n)
	case "Int", "OB_ANY":
		return fmt.Sprintf("0007%04x", 0x10000-n), int16(-n)
	case "DWord", "EVENT_ANY":
		return fmt.Sprintf("000c%08x", n), u
	case "UDInt":
		return fmt.Sprintf("0004%02x", n), u
	case "DInt":
		return fmt.Sprintf("0008%02x", n), int32(n)
	case "LWord":
		return fmt.Sprintf("000d%016x", n), uint64(n)
	case "ULInt":
		return fmt.Sprintf("0005%02x", n), uint64(n)
	case "LInt":
		return fmt.Sprintf("0009%02x", n), int64(n)
	case "Real":
		f := float32(n) + 0.5
		return fmt.Sprintf("000e%08x", math.Float32bits(f)), f
	case "LReal":
		f := float64(n) + 0.25
		return fmt.Sprintf("000f%016x", math.Float64bits(f)), f
	case "S5Time": // in 10 ms
		return fmt.Sprintf("000b%04x", n%10), time.Duration(n%10) * 10 * time.Millisecond
	case "Time":
		return fmt.Sprintf("0008%02x", n), time.Duration(n) * time.Millisecond
	case "LTime":
		return fmt.Sprintf("0011%02x", n), time.Duration(n)
	case "Time_Of_Day":
		return fmt.Sprintf("0004%02x", n), time.Duration(n) * time.Millisecond
	case "LTime_Of_Day":
		return fmt.Sprintf("0005%02x", n), time.Duration(n)
	case "Date":
		return fmt.Sprintf("0003%04x", n), day.AddDate(0, 0, n)
	case "Date_And_Time":
		return "100208 2611051230450125", time.Date(2026, 11, 5, 12, 30, 45, 12*int(time.Millisecond), time.UTC)
	case "LDT":
		return fmt.Sprintf("0010%016x", n), time.Unix(0, int64(n)).UTC()
	case "WChar":
		return fmt.Sprintf("0003%04x", 0x65E5), '日'
	case "String":
		return fmt.Sprintf("1002 %s %02x%02x%x%s", vlq(length+2), length, len(s), s, strings.Repeat("00", length-len(s))), s
	case "WString":
		text := fmt.Sprintf("1003 %s %04x%04x", vlq(length+2), length, len(s))
		for _, r := range s {
			text += fmt.Sprintf("%04x", r)
		}
		return text + strings.Repeat("0000", length-len(s)), s
	}
	p.t.Fatalf("no value for the type %s", typ)
	return "", nil
}

func vlq(n int) string {
	if n < 0x80 {
		return fmt.Sprintf("%02x", n)
	}
	return fmt.Sprintf("%02x%02x", 0x80|n>>7, n&0x7F)
}

// long writes a number in five groups of seven bits.
func long(n uint32) string {
	s := ""
	for i := 4; i > 0; i-- {
		s += fmt.Sprintf("%02x", 0x80|n>>(7*i)&0x7F)
	}
	return s + fmt.Sprintf("%02x", n&0x7F)
}

// identity is the certificate of the CPU, with its digest.
var identity = sync.OnceValues(func() (tls.Certificate, [sha256.Size]byte) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CPU"}, NotBefore: time.Unix(0, 0), NotAfter: time.Now().AddDate(1, 0, 0), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	must(err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, sha256.Sum256(der)
})

// Browsed opens a session with the CPU over a pipe, and browses. All ends with the test.
func (p *CPU) Browsed(t testing.TB) (*plus.Session, *plus.Program) {
	t.Helper()
	_, pin := identity()
	client, server := net.Pipe()
	var wg sync.WaitGroup
	wg.Go(func() { p.accept(server) })
	s, err := plus.Open(t.Context(), client, plus.Config{PinnedSHA256: [][sha256.Size]byte{pin}, OpenTimeout: time.Minute, CloseTimeout: 10 * time.Second})
	must(err)
	t.Cleanup(func() {
		closed(t, s.Close())
		wg.Wait()
	})
	program, err := s.Browse(t.Context())
	must(err)
	p.Change(func() { p.Log = nil })
	return s, program
}

func closed(t testing.TB, err error) {
	if err != nil {
		t.Errorf("the session: %v", err)
	}
}

// Listen takes sessions at the address that it returns, one after the other, until the test
// ends. The certificate of the CPU, in PEM, is its own authority.
func (p *CPU) Listen(t testing.TB) (address string, certificate []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			p.accept(c)
		}
	})
	t.Cleanup(func() {
		_ = l.Close()
		wg.Wait()
	})
	cert, _ := identity()
	return l.Addr().String(), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
}

func (p *CPU) accept(c net.Conn) {
	iso, err := cotp.Accept(context.Background(), c, cotp.ServerConfig{LocalSelector: []byte("SIMATIC-ROOT-HMI"), MaxTPDULength: 1024})
	must(err)
	raw := &stream{Conn: iso}
	defer func() { _ = raw.Close() }()
	(&conn{p: p, stream: raw, in: wire.NewReader(raw, 1<<20)}).serve(raw)
}

// conn is the other end of the connection.
type conn struct {
	p      *CPU
	stream net.Conn
	in     *wire.Reader
	last   wire.Function
}

type request struct {
	version  byte
	function wire.Function
	sequence uint16
	payload  []byte
}

const (
	session = 0x3B3
	// The ids of subscriptions begin with this.
	firstSubscription = 0x70001040
	refused           = "d180b3a08086b9ff89 00000000"
)

func (c *conn) read() (request, error) {
	m, err := c.in.Next()
	if err != nil {
		return request{}, err
	}
	r := request{m.Version, wire.Function(binary.BigEndian.Uint16(m.Data[3:])), binary.BigEndian.Uint16(m.Data[7:]), m.Data[14:]}
	last := c.last
	c.last = r.function
	ok := false
	switch r.function {
	case wire.FuncExplore, wire.FuncGetMultiVariables, wire.FuncGetVarSubStreamed, wire.FuncDeleteObject:
		ok = true
	case wire.FuncInitSSL:
		ok = last == 0
	case wire.FuncCreateObject: // the session, or a subscription in the object for that
		ok = last == wire.FuncInitSSL || bytes.HasPrefix(r.payload, unhex("000005c7"))
	case wire.FuncSetMultiVariables: // completes the session
		ok = last == wire.FuncCreateObject && bytes.HasPrefix(r.payload, unhex("000003b3 01 01 8232 01"))
	}
	if !ok {
		c.p.t.Errorf("%s with %x, after %s, does not read", r.function, r.payload, last)
	}
	return r, nil
}

func (c *conn) send(version byte, data string) {
	for _, f := range wire.Frames(version, unhex(data), 0xFFFF) {
		_, _ = c.stream.Write(f)
	}
}

func (c *conn) reply(r request, payload string) {
	c.send(r.version, fmt.Sprintf("320000 %04x 0000 %04x 00", uint16(r.function), r.sequence)+payload)
}

func (c *conn) serve(raw *stream) {
	r, err := c.read()
	if err != nil {
		return
	}
	c.reply(r, "00 00000000")
	cert, _ := identity()
	secured := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}})
	if secured.Handshake() != nil {
		return
	}
	c.stream, c.in = secured, wire.NewReader(secured, 1<<20)
	c.p.Change(func() { c.p.conn = c })
	for setup := []string{"00 02 8733 8b47 a1 00000120 821f 00 00 a3 8232 0017 0000013a 823b 0004 05 823f 0015 04 74657374 00 a2 00000000", "00 00000000"}; ; {
		if r, err = c.read(); err != nil {
			return
		}
		if len(setup) > 0 {
			c.reply(r, setup[0])
			setup = setup[1:]
			continue
		}
		var payload, first string
		c.p.Change(func() { payload, first = c.p.answer(r) })
		c.reply(r, payload)
		if first != "" {
			c.send(wire.Version2, first)
		}
	}
}

// answer returns the reply to a request, and what the CPU sends behind it.
func (p *CPU) answer(r request) (payload, first string) {
	id := binary.BigEndian.Uint32(append(bytes.Clone(r.payload), 0, 0, 0, 0))
	switch r.function {
	case wire.FuncExplore:
		if id == wire.ProgramID {
			list := ""
			for _, b := range p.Blocks {
				list += b.object()
			}
			return fmt.Sprintf("00 %08x 05 a1 %08x 00 00 00 %s a2 00000000", id, id, list), ""
		}
		for _, b := range p.Blocks {
			if b.ID == id {
				return fmt.Sprintf("00 %08x 05 %s 00000000", id, b.object()), ""
			}
		}
		if members, ok := p.Types[id]; ok {
			return "00 00000219 05 " + testserver.TypeObject(id, members) + " 00000000", ""
		}
	case wire.FuncGetMultiVariables:
		return p.read(addresses(r.payload[4:])), ""
	case wire.FuncCreateObject:
		_, list, _ := bytes.Cut(r.payload, unhex("a3 8818 20 04"))
		p.Created++
		records := ""
		for i, item := range subscribed(list) {
			if v, ok := p.Values[item]; ok {
				records += fmt.Sprintf("92 %08x ", i+1) + v
			} else {
				records += fmt.Sprintf("13 %08x ", i+1)
			}
		}
		return "00 01" + long(firstSubscription) + "05 00000000", notification(1, records)
	case wire.FuncDeleteObject:
		if id == session {
			return "00 000003b3 00000000", ""
		}
		p.Deleted++
		return "00" + long(id) + "05 00000000", ""
	}
	return refused, ""
}

func (b *Block) object() string {
	number := fmt.Sprintf("a3 9359 0003 %04x", b.Number)
	if b.Number == 0 {
		number = ""
	}
	return fmt.Sprintf("a1 %08x %s 00 00 a3 8169 0015 %s %x %s a2 ", b.ID, vlq(int(b.Class)), vlq(len(b.Name)), b.Name, number)
}

// notification is one of the only subscription.
func notification(number int, records string) string {
	return fmt.Sprintf("33 %08x 0400 0000 0000 00 %02x 01", firstSubscription, number) + records + "00 00000000"
}

func (p *CPU) Notify(number int, records string) {
	var c *conn
	p.Change(func() { c = p.conn })
	c.send(wire.Version2, notification(number, records))
}

func (p *CPU) read(items []string) string {
	good, bad, value := "", "", "00"
	for i, item := range items {
		if id, isKind := strings.CutSuffix(item, ".kind"); isKind {
			for _, b := range p.Blocks {
				if fmt.Sprintf("%08x", b.ID) == id {
					good += fmt.Sprintf("%02x 0012 %08x", i+1, b.Kind)
				}
			}
		} else if v, ok := p.Values[item]; ok {
			good += fmt.Sprintf("%02x ", i+1) + v
		} else {
			bad, value = bad+fmt.Sprintf("%02x c181d1d0808ba3ffc3", i+1), "9089f0808082b48013"
		}
	}
	if !strings.Contains(strings.Join(items, " "), ".kind") {
		p.Log = append(p.Log, strings.Join(items, " "))
	}
	return value + good + "00" + bad + "00 05 00000000"
}

// list takes numbers of variable length from a request.
type list []byte

func (l *list) next() (n uint32) {
	for {
		b := (*l)[0]
		*l = (*l)[1:]
		if n = n<<7 | uint32(b&0x7F); b < 0x80 {
			return n
		}
	}
}

// address takes an address, which has so many numbers behind the block.
func (l *list) address(block, numbers uint32) string {
	sub := l.next()
	s := fmt.Sprintf("%08x", block)
	if numbers == 1 && sub == 2550 {
		if n := l.next(); n != 1 {
			s += fmt.Sprintf(".%d", n)
			return s
		}
		return s + ".kind"
	}
	for range numbers {
		s += fmt.Sprintf(".%d", l.next())
	}
	return s
}

// addresses returns those in a request for values.
func addresses(payload []byte) (all []string) {
	l := list(payload)
	count := l.next()
	l.next()
	for range count {
		l.next() // the checksum
		block := l.next()
		all = append(all, l.address(block, l.next()-1))
	}
	return all
}

// subscribed returns the addresses in a request for a subscription.
func subscribed(payload []byte) (all []string) {
	l := list(payload)
	l.next() // how many numbers
	l.next()
	l.next()
	for range l.next() {
		numbers := l.next() & 0xFFFF
		l.next()
		l.next()
		block := l.next()
		l.next() // the checksum
		all = append(all, l.address(block, numbers-1))
	}
	return all
}

// stream is the one under TLS, over the connection of COTP.
type stream struct {
	*cotp.Conn
	rest []byte
}

func (s *stream) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		var err error
		if s.rest, err = s.ReadTSDU(context.Background()); err != nil {
			return 0, err
		}
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *stream) Write(p []byte) (int, error) {
	for rest := range slices.Chunk(p, 1000) {
		if err := s.WriteTSDU(context.Background(), rest); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (s *stream) SetDeadline(time.Time) error      { return nil }
func (s *stream) SetReadDeadline(time.Time) error  { return nil }
func (s *stream) SetWriteDeadline(time.Time) error { return nil }
