// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/goleak"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/gentest"
	"github.com/otfabric/go-s7comm/internal/gentest/writes"
	"github.com/otfabric/go-s7comm/internal/gentest/writes300"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
	"github.com/otfabric/go-s7comm/typed"
	"github.com/otfabric/go-s7comm/wire"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// latin1 is the code page that the author of s7-ground-truth assumed.
func latin1(r rune) (byte, bool) { return byte(r), r >= 0xA0 && r <= 0xFF }

// read makes a project of one source file.
func read(t testing.TB, src string) *project.Project {
	t.Helper()
	p, err := project.Read(project.Input{Name: "a.db", Data: []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// load reads files of this repository, the manifest first.
func load(t testing.TB, manifest string, patterns ...string) gentest.Source {
	t.Helper()
	s, err := gentest.Load("..", manifest, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// db is the source of a data block with standard access.
func db(name, members string) string {
	return "DATA_BLOCK " + name + " { S7_Optimized_Access := 'FALSE' } STRUCT " + members + " END_STRUCT; END_DATA_BLOCK\n"
}

// brief is db for a data block that says what is retentive: nothing.
func brief(name, members string) string {
	return strings.Replace(db(name, members), "} STRUCT", "} NON_RETAIN STRUCT", 1)
}

// numbered is a manifest for a family that numbers data blocks from 1 on.
func numbered(family project.Family, names ...string) *project.Manifest {
	m := &project.Manifest{Name: "m.json", Source: "a test", Family: family}
	for i, name := range names {
		m.Blocks = append(m.Blocks, project.ManifestBlock{Name: name, Number: i + 1})
	}
	return m
}

func must(t testing.TB, p *project.Project, m *project.Manifest, o twin.Options) *twin.Twin {
	t.Helper()
	tw, err := twin.New(p, m, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { shut(t, tw) })
	return tw
}

// shut closes a twin, which has to end all that it has.
func shut(t testing.TB, tw *twin.Twin) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := tw.Close(ctx); err != nil {
		t.Error(err)
	}
}

// dial serves a twin on the loopback interface, and returns a client of it.
func dial(t testing.TB, tw *twin.Twin) *client.Client {
	t.Helper()
	return connect(t, serve(t, tw))
}

// serve serves a twin on the loopback interface, and returns the port.
func serve(t testing.TB, tw *twin.Twin) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- tw.Server().Serve(context.Background(), ln) }()
	t.Cleanup(func() {
		shut(t, tw)
		if err := <-done; !errors.Is(err, server.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	return ln.Addr().(*net.TCPAddr).Port
}

func newClient(t testing.TB, port int) *client.Client {
	c := client.New("127.0.0.1", client.WithPort(port), client.WithRackSlot(0, 2), client.WithTimeout(time.Minute))
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func connect(t testing.TB, port int) *client.Client {
	t.Helper()
	c := newClient(t, port)
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c
}

func memory(t testing.TB, tw *twin.Twin, area server.Area, number, size int) []byte {
	t.Helper()
	b, err := tw.Server().Read(area, number, 0, size)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Export of the engineering, model, twin, generated code: every data block of
// s7-ground-truth with a layout has the bytes that its author expects, from the project
// alone, and every value comes out over TCP. One value is refused, see the package startval.
func TestTruth(t *testing.T) {
	const refused = ".StrEscapes"
	newer, older, err := gentest.Projects("..")
	if err != nil {
		t.Fatal(err)
	}
	newBlocks, oldBlocks := gentest.Blocks(t, "..")
	blocks, values := 0, 0
	for _, set := range []struct {
		gentest.Source
		blocks  []gentest.Block
		unknown []string
	}{
		{newer, newBlocks, []string{"GT_String_Std.StrEscapes"}},
		{older, oldBlocks, []string{"GT_String_300_Std.StrEscapes"}},
	} {
		o := twin.Options{CodePage: latin1}
		_, err := twin.New(set.Project, set.Manifest, o)
		var incomplete *twin.IncompleteError
		if !errors.Is(err, twin.ErrIncomplete) || !errors.As(err, &incomplete) {
			t.Fatalf("strict: %v", err)
		}
		o.ZeroUnknown = true
		tw := must(t, set.Project, set.Manifest, o)
		var unknown []string
		for _, u := range tw.Report().Unused {
			unknown = append(unknown, u.Block+"."+u.Path)
		}
		if !slices.Equal(unknown, set.unknown) || !slices.Equal(incomplete.Unused, tw.Report().Unused) {
			t.Errorf("not understood: %q, and strict %v", unknown, incomplete)
		}
		c := dial(t, tw)
		for _, b := range set.blocks {
			if got, want := memory(t, tw, server.AreaDB, b.Block.Number, len(b.Image)), b.Without(refused).Image; !bytes.Equal(got, want) {
				t.Errorf("%s:\n%x, want\n%x", b.Block.Name, got, want)
			}
			// What the twin does not know the program can put there. All else is that of the
			// project: it was just compared.
			if err := tw.Server().Write(server.AreaDB, b.Block.Number, 0, b.Image); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Server().Read(server.AreaDB, b.Block.Number, 0, len(b.Image)+1); !errors.Is(err, server.ErrOutOfRange) {
				t.Errorf("%s is longer: %v", b.Block.Name, err)
			}
			b.Compare(t.Context(), t, c)
			blocks, values = blocks+1, values+b.Values
		}
	}
	if blocks != 25 || values != 533 {
		t.Errorf("%d values in %d data blocks compared", values, blocks)
	}
}

func yes(context.Context, typed.Operation) error { return nil }

// Writes of generated code work from end to end with a twin of an S7-300, with every bit of
// the data block compared. The place of each value and its bytes are worked out by hand.
func TestGeneratedWrites(t *testing.T) {
	src := load(t, "gen/testdata/writes300/manifest.json", "gen/testdata/writes300/*.xml")
	tw := must(t, src.Project, src.Manifest, twin.Options{Events: func(e twin.Event) { t.Errorf("an event: %+v", e) }})
	image := []byte{0x41, 0x48, 0, 0, 1, 0, 0x7F, 0xFF, 0xFF, 0xFF}
	for _, w := range []uint32{0x53374D02, 0xAD9F8D3C, 0xAB2619AF, 0xE514BDB9, 0x878909CA} {
		image = binary.BigEndian.AppendUint32(image, w)
	}
	c := dial(t, tw)
	check := func(name string, o typed.Outcome, err error, at int, value ...byte) {
		t.Helper()
		if o != typed.OutcomeAcknowledged || err != nil {
			t.Errorf("%s: %s, %v", name, o, err)
		}
		copy(image[at:], value)
		if got := memory(t, tw, server.AreaDB, 21, 30); !bytes.Equal(got, image) {
			t.Errorf("%s:\n%x, want\n%x", name, got, image)
		}
	}
	check("the start values", typed.OutcomeAcknowledged, nil, 0)
	if err := errors.Join(writes300.Pump.Block().Check(t.Context(), c), writes300.Pump.Block().CheckMarker(t.Context(), c)); err != nil {
		t.Fatal(err)
	}
	wr := typed.NewWriter(c, yes)
	o, err := writes300.PumpSetpointWritable.Write(t.Context(), wr, 25.5)
	check("Setpoint", o, err, 0, 0x41, 0xCC, 0, 0)
	o, err = writes300.PumpEnableWritable.Write(t.Context(), wr, false)
	check("Enable", o, err, 4, 0)
	o, err = writes300.PumpLimitsHighWritable.Write(t.Context(), wr, -2)
	check("Limits.High", o, err, 6, 0xFF, 0xFE)

	// Another project in the controller has another marker.
	if err := tw.Server().Write(server.AreaDB, 21, 29, []byte{0}); err != nil {
		t.Fatal(err)
	}
	image[29] = 0
	if o, err := writes300.PumpSetpointWritable.Write(t.Context(), wr, 1); o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrMarker) {
		t.Errorf("another marker: %s, %v", o, err)
	}
	check("a refused write", typed.OutcomeAcknowledged, nil, 0)
}

// A twin of a family that is not recorded telling the length of a data block does not tell
// it, so generated code writes nothing. An option turns it on, and an event says so.
func TestGeneratedWritesOfOtherFamilies(t *testing.T) {
	src := load(t, "gen/testdata/writes/manifest.json", "gen/testdata/writes/*.xml", "gen/testdata/writes/*.udt")
	tw := must(t, src.Project, src.Manifest, twin.Options{Events: func(e twin.Event) { t.Errorf("an event: %+v", e) }})
	c := dial(t, tw)
	if err := writes.Drive.Block().CheckMarker(t.Context(), c); err != nil {
		t.Errorf("the marker: %v", err)
	}
	o, err := writes.DriveSetpointWritable.Write(t.Context(), typed.NewWriter(c, yes), 1)
	if o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrUnverified) {
		t.Errorf("a write without the length: %s, %v", o, err)
	}
	if got := memory(t, tw, server.AreaDB, 20, 102); !bytes.Equal(got, gentest.DriveStart()) {
		t.Errorf("the data block has\n%x, want\n%x", got, gentest.DriveStart())
	}

	events := make(chan twin.Event, 2)
	tw = must(t, src.Project, src.Manifest, twin.Options{BlockLengths: true, Events: func(e twin.Event) { events <- e }})
	c = dial(t, tw)
	gentest.WriteDriveFrom(t.Context(), t, c, gentest.DriveStart())
	if err := tw.Server().Write(server.AreaDB, 20, 0, gentest.DriveImage()); err != nil {
		t.Fatal(err)
	}
	gentest.WriteDrive(t.Context(), t, c)
	shut(t, tw)
	close(events)
	var got []string
	for e := range events {
		got = append(got, e.Kind.String()+": "+e.Text)
	}
	if want := []string{"BehaviourAssumed: it tells the length of its data blocks, lists them and says how many there are; no recording shows that an S7-1500 does"}; !slices.Equal(got, want) {
		t.Errorf("events %q", got)
	}
}

// Each family tells the length of a data block or does not, as the table says, and with the
// option each does. The event comes when nothing recorded says so.
func TestFamilies(t *testing.T) {
	const src = "DATA_BLOCK A STRUCT a : Int; END_STRUCT; END_DATA_BLOCK\n"
	blockOf := func(family project.Family) (*project.Project, *project.Manifest) {
		if family == project.FamilyS7300 || family == project.FamilyS7400 {
			return read(t, src), numbered(family, "A") // whose sources do not name the access
		}
		m := numbered(family, "A")
		if family == "" {
			m.Family = "" // of a manifest that no file has
		}
		return read(t, db("A", "a : Int;")), m
	}
	for family, tells := range map[project.Family]bool{
		project.FamilyS7300: true, project.FamilyS7400: false, project.FamilyS71200: false, project.FamilyS71500: false, "S7-2000": false, "": false,
	} {
		for _, assumed := range []bool{false, true} {
			t.Run(fmt.Sprint(family, assumed), func(t *testing.T) {
				var events []twin.Event
				p, m := blockOf(family)
				tw := must(t, p, m, twin.Options{BlockLengths: assumed, Events: func(e twin.Event) { events = append(events, e) }})
				c := dial(t, tw)
				info, err := c.GetBlockInfo(t.Context(), model.BlockDB, 1)
				if tells || assumed {
					if err != nil || info.Number != 1 || info.MC7Size != 2 || info.Language != model.BlockLangDB {
						t.Errorf("block information %+v, %v", info, err)
					}
					if list, err := c.ListBlocks(t.Context(), model.BlockDB); err != nil || len(list) != 1 || list[0].Number != 1 {
						t.Errorf("list %+v, %v", list, err)
					}
				} else if err == nil {
					t.Errorf("it tells %+v", info)
				}
				shut(t, tw) // the event has been told now
				want := 0
				if assumed && !tells {
					want = 1
				}
				if len(events) != want {
					t.Errorf("events %+v", events)
				}
				for _, e := range events {
					if name := string(family); e.Kind != twin.BehaviourAssumed || !strings.Contains(e.Text, name) || name == "" && !strings.Contains(e.Text, "not given") {
						t.Errorf("event %+v", e)
					}
				}
			})
		}
	}
	// Without a manifest nothing says which family it is.
	p := read(t, "DATA_BLOCK A STRUCT a : Int; END_STRUCT; END_DATA_BLOCK")
	if got := must(t, p, nil, twin.Options{}).Report().Omitted; len(got) != 1 {
		t.Errorf("omitted %+v", got)
	}
	if s := twin.EventKind(99).String(); s != "EventKind(99)" {
		t.Error(s)
	}
}

// A data block with 65,536 bytes is there, and what tells lengths has no place for its own.
func TestLongestBlock(t *testing.T) {
	p := read(t, db("Long", "a : Array[0..32767] of Int;")+db("Odd", "a : Byte;"))
	tw := must(t, p, numbered(project.FamilyS7300, "Long", "Odd"), twin.Options{})
	c := dial(t, tw)
	if n := len(memory(t, tw, server.AreaDB, 1, 65536)); n != 65536 {
		t.Error(n)
	}
	want := []twin.Limited{{Name: "Long", Why: "no client can learn its length: 65536 bytes do not fit the block information. So the list of the data blocks does not have it, and their number does not count it"}}
	if r := tw.Report(); !slices.Equal(r.Limited, want) || r.Omitted != nil {
		t.Errorf("%+v", r)
	}
	if list, err := c.ListBlocks(t.Context(), model.BlockDB); err != nil || len(list) != 1 || list[0].Number != 2 {
		t.Errorf("list %+v, %v", list, err)
	}
	if n, err := c.BlockCounts(t.Context()); err != nil || n[model.BlockDB] != 1 {
		t.Errorf("count %+v, %v", n, err)
	}
	if _, err := c.GetBlockInfo(t.Context(), model.BlockDB, 1); err == nil {
		t.Error("it tells the length")
	}
	if info, err := c.GetBlockInfo(t.Context(), model.BlockDB, 2); err != nil || info.MC7Size != 1 {
		t.Errorf("%+v, %v", info, err)
	}
	// A twin that tells no length has nothing to say about this one.
	if r := must(t, p, numbered(project.FamilyS71500, "Long", "Odd"), twin.Options{}).Report(); r.Limited != nil || r.Omitted != nil {
		t.Errorf("%+v", r)
	}
}

const plantTags = `<?xml version="1.0" encoding="utf-8"?><Document><Engineering version="V18" /><SW.Tags.PlcTagTable ID="0"><AttributeList><Name>T</Name></AttributeList><ObjectList>%s</ObjectList></SW.Tags.PlcTagTable></Document>`

// tags is a project with PLC tags, each a name, a type and an address.
func tags(t testing.TB, list ...[3]string) *project.Project {
	t.Helper()
	var b strings.Builder
	for i, tag := range list {
		fmt.Fprintf(&b, `<SW.Tags.PlcTag ID="%d" CompositionName="Tags"><AttributeList><DataTypeName>%s</DataTypeName><LogicalAddress>%s</LogicalAddress><Name>%s</Name></AttributeList></SW.Tags.PlcTag>`, i+1, tag[1], tag[2], tag[0])
	}
	p, err := project.Read(project.Input{Name: "tags.xml", Data: fmt.Appendf(nil, plantTags, b.String())})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A path in a type is not one in the data block, which can have a member of that name.
func TestReportNamesTheType(t *testing.T) {
	p := read(t, "TYPE T STRUCT speed : \"Gone\"; END_STRUCT; END_TYPE\n"+db("A", "speed : Int; axis : \"T\";"))
	want := []twin.Omitted{{Name: "A", Why: "no offsets (missing-type): T speed Gone"}}
	if got := must(t, p, nil, twin.Options{}).Report().Omitted; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Start values and data blocks with a limited function are on one budget.
func TestReportBytesOfAllEntries(t *testing.T) {
	p, m := read(t, brief("A", "a : Array[0..32767] of Int := [1, x, y];")), numbered(project.FamilyS7300, "A")
	r := must(t, p, m, twin.Options{ZeroUnknown: true}).Report()
	if len(r.Unused) == 0 || len(r.Limited) != 1 || len(r.Omitted) != 0 {
		t.Fatalf("%+v", r)
	}
	n := len(r.Limited[0].Name) + len(r.Limited[0].Why)
	for _, u := range r.Unused {
		n += len(u.Path) + len(u.Start)
	}
	must(t, p, m, twin.Options{ZeroUnknown: true, Limits: twin.Limits{ReportBytes: n}})
	if _, err := twin.New(p, m, twin.Options{ZeroUnknown: true, Limits: twin.Limits{ReportBytes: n - 1}}); !errors.Is(err, twin.ErrLimit) {
		t.Errorf("one byte over: %v", err)
	}
}

// What the plant of package gen becomes: its data blocks, the areas as far as its tags
// reach, and what has no place, with the reason.
func TestPlant(t *testing.T) {
	src := load(t, "gen/testdata/plant/manifest.json", "gen/testdata/plant/*.db", "gen/testdata/plant/*.udt", "gen/testdata/plant/*.xml")
	tw := must(t, src.Project, src.Manifest, twin.Options{ZeroUnknown: true})
	var got []string
	for _, o := range tw.Report().Omitted {
		got = append(got, o.Name+": "+o.Why)
	}
	slices.Sort(got)
	want := []string{
		`Legacy: no offsets (missing-type): Valve UT_Valve`,
		`Level now: "%IW64:P" is past the process image, and classic S7comm reads that`,
		`Lost: no address, or one that is not understood or does not fit its type: ""`,
		`Recipe: no offsets (optimized): optimized access: the controller arranges the members`,
		`Spare: no number: the sources do not have it, or give it to several data blocks; a manifest can give it`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("omitted\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if l := tw.Report().Limited; l != nil {
		t.Errorf("limited %+v", l)
	}
	areas(t, tw, map[server.Area]int{server.AreaInputs: 66, server.AreaOutputs: 2, server.AreaMerkers: 24, server.AreaTimers: 12, server.AreaCounters: 8})
}

// areas checks how many bytes each area has, and that they are zero.
func areas(t *testing.T, tw *twin.Twin, sizes map[server.Area]int) {
	t.Helper()
	for _, a := range []server.Area{server.AreaInputs, server.AreaOutputs, server.AreaMerkers, server.AreaTimers, server.AreaCounters} {
		size := sizes[a]
		if size == 0 {
			if _, err := tw.Server().Read(a, 0, 0, 0); !errors.Is(err, server.ErrUnknownArea) {
				t.Errorf("%s is there: %v", a, err)
			}
			continue
		}
		if b := memory(t, tw, a, 0, size); !bytes.Equal(b, make([]byte, size)) {
			t.Errorf("%s: %x", a, b)
		}
		if _, err := tw.Server().Read(a, 0, 0, size+1); !errors.Is(err, server.ErrOutOfRange) {
			t.Errorf("%s is larger than %d: %v", a, size, err)
		}
	}
}

// An area ends with its last tag of a known length, or where an option says. What starts in
// it and may reach further is there with less, and what starts after it is not there. The
// option is named only where it can help.
func TestAreas(t *testing.T) {
	p := tags(t, [3]string{"bit", "Bool", "%M9.7"}, [3]string{"last", "Array[0..3] of Int", "%M27.0"}, [3]string{"next", "Array[0..3] of Int", "%M28.0"}, [3]string{"real", "Real", "%MD10"},
		[3]string{"long", "LReal", "%M20.0"}, [3]string{"in", "Int", "%IW0"}, [3]string{"none", "Array[0..3] of Int", "%Q0.0"}, [3]string{"timer", "Timer", "%T9"}, [3]string{"wrong", "Int", "%MD0"})
	const (
		unknown = `the length of its type "Array[0..3] of Int" is not known here`
		advice  = "; Options.Areas can give the size of the area"
		wrong   = `no address, or one that is not understood or does not fit its type: "%MD0"`
	)
	tw := must(t, p, nil, twin.Options{})
	want := twin.Report{
		Omitted: []twin.Omitted{
			{Name: "next", Why: `"%M28.0" is after the 28 bytes of the area` + advice},
			{Name: "none", Why: unknown + ", so it gives the area no size, and nothing else does" + advice},
			{Name: "wrong", Why: wrong},
		},
		Limited: []twin.Limited{{Name: "last", Why: unknown + `: it starts at "%M27.0" in the 28 bytes of the area, and nothing says whether all of it is there` + advice}},
	}
	if got := tw.Report(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want\n%+v", got, want)
	}
	areas(t, tw, map[server.Area]int{server.AreaMerkers: 28, server.AreaInputs: 2, server.AreaTimers: 20})

	// A size that is given counts, also when tags reach further.
	tw = must(t, p, nil, twin.Options{Areas: twin.AreaSizes{Outputs: 3, Markers: 28, Timers: 9, Counters: 1}})
	want = twin.Report{
		Omitted: []twin.Omitted{{Name: "next", Why: `"%M28.0" is after the 28 bytes that Options.Areas gives the area`}, {Name: "timer", Why: `"%T9" is after the 18 bytes that Options.Areas gives the area`}, {Name: "wrong", Why: wrong}},
		Limited: []twin.Limited{
			{Name: "last", Why: unknown + `: it starts at "%M27.0" in the 28 bytes that Options.Areas gives the area, and nothing says whether all of it is there`},
			{Name: "none", Why: unknown + `: it starts at "%Q0.0" in the 3 bytes that Options.Areas gives the area, and nothing says whether all of it is there`},
		},
	}
	if got := tw.Report(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want\n%+v", got, want)
	}
	areas(t, tw, map[server.Area]int{server.AreaInputs: 2, server.AreaOutputs: 3, server.AreaMerkers: 28, server.AreaTimers: 18, server.AreaCounters: 2})

	// A tag up to the end, one past it by a byte, and one that starts there.
	for size, want := range map[int]twin.Report{
		28: {},
		27: {Limited: []twin.Limited{{Name: "long", Why: `"%M20.0" starts in the 27 bytes that Options.Areas gives the area and ends after them: the rest is not there`}}},
		21: {Limited: []twin.Limited{{Name: "long", Why: `"%M20.0" starts in the 21 bytes that Options.Areas gives the area and ends after them: the rest is not there`}}},
		20: {Omitted: []twin.Omitted{{Name: "long", Why: `"%M20.0" is after the 20 bytes that Options.Areas gives the area`}}},
	} {
		p := tags(t, [3]string{"long", "LReal", "%M20.0"})
		if got := must(t, p, nil, twin.Options{Areas: twin.AreaSizes{Markers: size}}).Report(); !reflect.DeepEqual(got, want) {
			t.Errorf("%d: %+v", size, got)
		}
	}

	// Clients write to them.
	c := dial(t, tw)
	if err := c.WriteArea(t.Context(), model.Address{Area: model.AreaMerkers, Start: 3, Size: 1}, []byte{0x5A}); err != nil {
		t.Error(err)
	}
	if b := memory(t, tw, server.AreaMerkers, 0, 4); b[3] != 0x5A {
		t.Errorf("%x", b)
	}

	// The report is a copy.
	r := tw.Report()
	r.Omitted[0].Name, r.Limited[0].Name = "changed", "changed"
	if r := tw.Report(); r.Omitted[0].Name != "next" || r.Limited[0].Name != "last" {
		t.Errorf("changed: %+v", r)
	}
}

// A start value that is not understood makes no twin, and the error has all of them. With
// the option they are zero and in the report.
func TestStartValues(t *testing.T) {
	src := db("A", `a : Int := 5; b : Int := 'x'; c : Bool := TRUE; d : IEC_TIMER; e : String[4] := 'ü'; f : Date := D#1990-01-03; g : Char;`) + db("B", "a : Array[0..1] of Int := [3(1)];")
	p, m := read(t, src), numbered(project.FamilyS71500, "A", "B")
	want := []string{
		`A.b := "'x'": not a form that is known for the type`,
		`A.d: what is where in the type is not known`,
		`A.e := "'ü'": not a form that is known for the type: 'ü' needs the code page of the project`,
		`B.a[0]: a value for a whole array or structure is not taken apart`,
		`B.a[1]: a value for a whole array or structure is not taken apart`,
	}
	list := func(us []twin.Unused) (out []string) {
		for _, u := range us {
			out = append(out, u.String())
		}
		return out
	}
	tw, err := twin.New(p, m, twin.Options{})
	var incomplete *twin.IncompleteError
	if tw != nil || !errors.Is(err, twin.ErrIncomplete) || !errors.As(err, &incomplete) || !slices.Equal(list(incomplete.Unused), want) {
		t.Fatalf("%v, %v", tw, err)
	}
	if text := err.Error(); text != "twin: start values that are not understood: 5 of them\n\t"+strings.Join(want, "\n\t") {
		t.Errorf("%s", text)
	}
	tw = must(t, p, m, twin.Options{ZeroUnknown: true})
	r := tw.Report()
	if !slices.Equal(list(r.Unused), want) || r.Omitted != nil {
		t.Errorf("%+v", r)
	}
	// a, b, c with a byte after it, d with 16 bytes, e, f, g
	image := slices.Concat([]byte{0, 5, 0, 0, 1, 0}, make([]byte, 16), make([]byte, 6), []byte{0, 2}, []byte{0x20})
	if got := memory(t, tw, server.AreaDB, 1, len(image)); !bytes.Equal(got, image) {
		t.Errorf("%x, want\n%x", got, image)
	}
	if got := memory(t, tw, server.AreaDB, 2, 4); !bytes.Equal(got, make([]byte, 4)) {
		t.Errorf("%x", got)
	}
	r.Unused[0].Block = "changed"
	if tw.Report().Unused[0].Block != "A" {
		t.Error("the report is not a copy")
	}
	// With a code page the character is known.
	tw = must(t, p, m, twin.Options{ZeroUnknown: true, CodePage: latin1})
	if got := list(tw.Report().Unused); slices.Contains(got, want[2]) || len(got) != 4 {
		t.Errorf("%q", got)
	}
}

// A start value for something that the data block does not have is one that is not
// understood, and has no path. The error names twenty of a long list.
func TestManyStartValues(t *testing.T) {
	p := read(t, "DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } STRUCT a : Array[1..21] of IEC_TIMER; END_STRUCT; BEGIN b := 5; END_DATA_BLOCK")
	_, err := twin.New(p, numbered(project.FamilyS71500, "A"), twin.Options{})
	var incomplete *twin.IncompleteError
	if !errors.As(err, &incomplete) || len(incomplete.Unused) != 22 || incomplete.Unused[0].Path != "" {
		t.Fatalf("%v", err)
	}
	text := err.Error()
	if !strings.HasSuffix(text, "\n\tand 2 more") || strings.Count(text, "\n") != 21 || !strings.Contains(text, "A := \"b 5\": no value of the data block belongs to it") {
		t.Errorf("%s", text)
	}
	for n, want := range map[int]error{22: nil, 21: twin.ErrLimit} {
		tw, err := twin.New(p, numbered(project.FamilyS71500, "A"), twin.Options{ZeroUnknown: true, Limits: twin.Limits{Unused: n}})
		if !errors.Is(err, want) {
			t.Errorf("a limit of %d: %v", n, err)
		}
		if tw != nil {
			shut(t, tw)
		}
	}
	// The limits count all data blocks together.
	p = read(t, db("A", "a : IEC_TIMER; b : IEC_TIMER;")+db("B", "c : IEC_TIMER;"))
	m := numbered(project.FamilyS71500, "A", "B")
	for l, want := range map[twin.Limits]error{{Unused: 3}: twin.ErrIncomplete, {Unused: 2}: twin.ErrLimit, {ReportBytes: 3}: twin.ErrIncomplete, {ReportBytes: 2}: twin.ErrLimit} {
		if _, err := twin.New(p, m, twin.Options{Limits: l}); !errors.Is(err, want) {
			t.Errorf("%+v: %v", l, err)
		}
	}
}

// What the project does not know about a type is not lost when a data block is made of the
// type itself.
func TestStartValuesOfATypeAreNotLost(t *testing.T) {
	const udt = `<Document><Engineering version="V18" /><SW.Types.PlcStruct ID="0"><AttributeList><Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="None">` +
		`<Member Name="a" Datatype="Array[0..1] of Int"><Subelement Path="0"><StartValue>5</StartValue></Subelement><Subelement Path="7"><StartValue>9</StartValue></Subelement></Member>` +
		`</Section></Sections></Interface><Name>U</Name></AttributeList></SW.Types.PlcStruct></Document>`
	for _, of := range []string{`"U"`, `Array[0..1] of "U"`, `STRUCT u : "U"; END_STRUCT;`} {
		p, err := project.Read(project.Input{Name: "u.xml", Data: []byte(udt)}, project.Input{Name: "a.db", Data: []byte("DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } " + of + " BEGIN END_DATA_BLOCK")})
		if err != nil {
			t.Fatal(err)
		}
		m := numbered(project.FamilyS71500, "A")
		var incomplete *twin.IncompleteError
		if _, err := twin.New(p, m, twin.Options{}); !errors.As(err, &incomplete) || len(incomplete.Unused) != 1 {
			t.Errorf("%s: %v", of, err)
		}
		if got := memory(t, must(t, p, m, twin.Options{ZeroUnknown: true}), server.AreaDB, 1, 4); !bytes.Equal(got, []byte{0, 5, 0, 0}) {
			t.Errorf("%s: %x", of, got)
		}
	}
}

// The work of New grows with the project. What it allocates shows that: 29 structures with
// long names in each other and 64 KiB of bits took 32 GB before, 1,000 data blocks with long
// names 6 GB, and a list that a limit ends 1 GB.
func TestBudget(t *testing.T) {
	long := strings.Repeat("N", 1000)
	nest := func(members string) string {
		return "x : Int; " + strings.Repeat(long+" : Struct ", 29) + members + strings.Repeat(" END_STRUCT;", 29)
	}
	const std = " { S7_Optimized_Access := 'FALSE' } STRUCT "
	bits := "DATA_BLOCK A" + std + nest("b : Array[0..15,0..32000] of Bool;") + " END_STRUCT; BEGIN x := 1; END_DATA_BLOCK"
	timers := db("A", nest("b : Array[0..3999] of IEC_TIMER;"))
	var many strings.Builder
	var names []string
	for i := range 1000 {
		names = append(names, fmt.Sprint(long, i))
		many.WriteString(db(names[i], "a : Int;"))
	}
	for name, tc := range map[string]struct {
		src    string
		m      *project.Manifest
		limits twin.Limits
		want   error
		most   uint64
	}{
		"bits":             {bits, numbered(project.FamilyS71500, "A"), twin.Limits{}, nil, 4 << 20},
		"unused":           {timers, numbered(project.FamilyS71500, "A"), twin.Limits{Unused: 10}, twin.ErrLimit, 4 << 20},
		"bytes of paths":   {timers, numbered(project.FamilyS71500, "A"), twin.Limits{ReportBytes: 1 << 20}, twin.ErrLimit, 8 << 20},
		"many data blocks": {many.String(), numbered(project.FamilyS71500, names...), twin.Limits{}, nil, 32 << 20},
	} {
		p := read(t, tc.src)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		tw, err := twin.New(p, tc.m, twin.Options{Limits: tc.limits})
		runtime.ReadMemStats(&after)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if got := after.TotalAlloc - before.TotalAlloc; got > tc.most {
			t.Errorf("%s: %d bytes allocated", name, got)
		}
		if tw != nil {
			shut(t, tw)
		}
	}
}

// Clients cannot write to a data block with write protection, whichever format says so. The
// program can.
func TestReadOnly(t *testing.T) {
	const xml = `<?xml version="1.0" encoding="utf-8"?><Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList>` +
		`<Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static"><Member Name="a" Datatype="Int"><StartValue>7</StartValue></Member></Section></Sections></Interface>` +
		`<IsWriteProtectedInAS>%s</IsWriteProtectedInAS><MemoryLayout>Standard</MemoryLayout><Name>A</Name><Number>1</Number><ProgrammingLanguage>DB</ProgrammingLanguage></AttributeList></SW.Blocks.GlobalDB></Document>`
	const source = "DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } %s STRUCT a : Int := 7; END_STRUCT; END_DATA_BLOCK"
	for name, tc := range map[string]struct {
		file, text string
		refused    bool
	}{
		"source":            {"a.db", fmt.Sprintf(source, "READ_ONLY"), true},
		"source without it": {"a.db", fmt.Sprintf(source, "NON_RETAIN"), false},
		"export":            {"a.xml", fmt.Sprintf(xml, "true"), true},
		"export without it": {"a.xml", fmt.Sprintf(xml, "False"), false},
		"export with 1":     {"a.xml", fmt.Sprintf(xml, "1"), true},
		"export, spaces":    {"a.xml", fmt.Sprintf(xml, " true "), true},
		"export, no value":  {"a.xml", fmt.Sprintf(xml, ""), true},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := project.Read(project.Input{Name: tc.file, Data: []byte(tc.text)})
			if err != nil {
				t.Fatal(err)
			}
			tw := must(t, p, numbered(project.FamilyS71200, "A"), twin.Options{})
			err = dial(t, tw).WriteDB(t.Context(), 1, 0, []byte{1, 2})
			want := []byte{1, 2}
			if tc.refused {
				want = []byte{0, 7}
				var refusal *wire.S7Error
				if !errors.As(err, &refusal) || refusal.Code != wire.RetCodeAccessFault {
					t.Errorf("a write: %v", err)
				}
			} else if err != nil {
				t.Errorf("a write: %v", err)
			}
			if got := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(got, want) {
				t.Errorf("%x", got)
			}
			if err := tw.Server().Write(server.AreaDB, 1, 0, []byte{3, 4}); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestIdentity(t *testing.T) {
	p := read(t, db("A", "a : Int;"))
	m := numbered(project.FamilyS71500, "A")
	got, err := dial(t, must(t, p, m, twin.Options{})).Identify(t.Context())
	if err != nil || got.OrderNumber != twin.Name || got.SystemName != twin.Name || got.ModuleName != twin.Name || got.ModuleType != twin.Name || got.FWVersion != "" {
		t.Errorf("%+v, %v", got, err)
	}
	got, err = dial(t, must(t, p, m, twin.Options{Identity: model.DeviceInfo{ModuleName: "Pump station"}})).Identify(t.Context())
	if err != nil || got.ModuleName != "Pump station" || got.OrderNumber != "" || got.SystemName != "" {
		t.Errorf("%+v, %v", got, err)
	}
}

// Each limit at it, and one over it.
func TestLimits(t *testing.T) {
	blocks, m := read(t, brief("A", "a : Array[1..10] of Byte;")+brief("B", "a : Array[1..6] of Byte;")), numbered(project.FamilyS71500, "A", "B")
	timers, one := read(t, brief("A", "a : Array[1..2] of IEC_TIMER;")), numbered(project.FamilyS71500, "A")
	declared, lost := read(t, "DATA_BLOCK A { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK"), tags(t, [3]string{"m", "Int", "%MD0"})
	marks := tags(t, [3]string{"m", "Int", "%MW10"}, [3]string{"c", "Counter", "%C3"}) // 12 bytes and 8
	for name, tc := range map[string]struct {
		p     *project.Project
		m     *project.Manifest
		o     twin.Options
		wrong bool
	}{
		"blocks":                 {blocks, m, twin.Options{Limits: twin.Limits{Blocks: 2}}, false},
		"blocks, one over":       {blocks, m, twin.Options{Limits: twin.Limits{Blocks: 1}}, true},
		"block bytes":            {blocks, m, twin.Options{Limits: twin.Limits{BlockBytes: 16}}, false},
		"block bytes, one over":  {blocks, m, twin.Options{Limits: twin.Limits{BlockBytes: 15}}, true},
		"tags":                   {marks, nil, twin.Options{Limits: twin.Limits{AreaBytes: 20}}, false},
		"tags, one over":         {marks, nil, twin.Options{Limits: twin.Limits{AreaBytes: 19}}, true},
		"areas":                  {blocks, m, twin.Options{Limits: twin.Limits{AreaBytes: 15}, Areas: twin.AreaSizes{Inputs: 1, Outputs: 2, Markers: 4, Timers: 1, Counters: 3}}, false},
		"areas, one over":        {blocks, m, twin.Options{Limits: twin.Limits{AreaBytes: 14}, Areas: twin.AreaSizes{Inputs: 1, Outputs: 2, Markers: 4, Timers: 1, Counters: 3}}, true},
		"a tag beside an area":   {marks, nil, twin.Options{Limits: twin.Limits{AreaBytes: 28}, Areas: twin.AreaSizes{Outputs: 8}}, false},
		"the same, one over":     {marks, nil, twin.Options{Limits: twin.Limits{AreaBytes: 27}, Areas: twin.AreaSizes{Outputs: 8}}, true},
		"the default":            {blocks, m, twin.Options{Areas: twin.AreaSizes{Markers: 1 << 20}}, false},
		"the default, one over":  {blocks, m, twin.Options{Areas: twin.AreaSizes{Markers: 1<<20 + 1}}, true},
		"unused":                 {timers, one, twin.Options{ZeroUnknown: true, Limits: twin.Limits{Unused: 2}}, false},
		"unused, one over":       {timers, one, twin.Options{ZeroUnknown: true, Limits: twin.Limits{Unused: 1}}, true},
		"paths":                  {timers, one, twin.Options{ZeroUnknown: true, Limits: twin.Limits{ReportBytes: 8}}, false},
		"paths, one over":        {timers, one, twin.Options{ZeroUnknown: true, Limits: twin.Limits{ReportBytes: 7}}, true},
		"declared":               {declared, one, twin.Options{Limits: twin.Limits{ReportBytes: 78}}, false},
		"declared, one over":     {declared, one, twin.Options{Limits: twin.Limits{ReportBytes: 77}}, true},
		"no number":              {blocks, one, twin.Options{Limits: twin.Limits{ReportBytes: 97}}, false},
		"no number, one over":    {blocks, one, twin.Options{Limits: twin.Limits{ReportBytes: 96}}, true},
		"a tag that is omitted":  {lost, nil, twin.Options{Limits: twin.Limits{ReportBytes: 75}}, false},
		"the same tag, over":     {lost, nil, twin.Options{Limits: twin.Limits{ReportBytes: 74}}, true},
		"a limited block":        {read(t, brief("A", "a : Array[0..32767] of Int;")), numbered(project.FamilyS7300, "A"), twin.Options{Limits: twin.Limits{ReportBytes: 162}}, false},
		"the same block, over":   {read(t, brief("A", "a : Array[0..32767] of Int;")), numbered(project.FamilyS7300, "A"), twin.Options{Limits: twin.Limits{ReportBytes: 161}}, true},
		"assumed":                {read(t, db("A", "a : Int;")), one, twin.Options{Limits: twin.Limits{ReportBytes: 74}}, false},
		"assumed, one over":      {read(t, db("A", "a : Int;")), one, twin.Options{Limits: twin.Limits{ReportBytes: 73}}, true},
		"timers that would wrap": {blocks, m, twin.Options{Areas: twin.AreaSizes{Timers: int(^uint(0) >> 1)}}, true},
	} {
		tw, err := twin.New(tc.p, tc.m, tc.o)
		if errors.Is(err, twin.ErrLimit) != tc.wrong || (err == nil) == tc.wrong {
			t.Errorf("%s: %v", name, err)
		}
		if tw != nil {
			shut(t, tw)
		}
	}
	// No tag reaches further than the default permits.
	far := []string{"%I65535.0", "%Q65535.0", "%M65535.0"}
	var list [][3]string
	for _, a := range far {
		list = append(list, [3]string{a, "WString[16382]", a})
	}
	must(t, tags(t, append(list, [3]string{"t", "Timer", "%T65535"}, [3]string{"c", "Counter", "%C65535"})...), nil, twin.Options{})
}

func TestErrors(t *testing.T) {
	p := read(t, db("A", "a : Int;"))
	m := numbered(project.FamilyS71500, "A")
	with := func(change func(b *project.ManifestBlock)) *project.Manifest {
		m := numbered(project.FamilyS71500, "A")
		change(&m.Blocks[0])
		return m
	}
	for name, tc := range map[string]struct {
		p    *project.Project
		m    *project.Manifest
		o    twin.Options
		want error
	}{
		"no project":         {nil, m, twin.Options{}, twin.ErrOptions},
		"an area below zero": {p, m, twin.Options{Areas: twin.AreaSizes{Outputs: -1}}, twin.ErrOptions},
		"a server option":    {p, m, twin.Options{Server: server.Config{MaxPDUSize: 1}}, twin.ErrOptions},
		"a long name":        {p, m, twin.Options{Identity: model.DeviceInfo{OrderNumber: strings.Repeat("x", 21)}}, twin.ErrOptions},
		"another size":       {p, with(func(b *project.ManifestBlock) { b.Size = 4 }), twin.Options{}, project.ErrConflict},
		"a block too many":   {p, with(func(b *project.ManifestBlock) { b.Name = "B" }), twin.Options{}, project.ErrManifest},
		"a number too large": {p, with(func(b *project.ManifestBlock) { b.Number = 65536 }), twin.Options{}, server.ErrUnknownArea},
		"an area too large":  {p, m, twin.Options{Areas: twin.AreaSizes{Inputs: server.MaxAreaSize + 1}, Limits: twin.Limits{AreaBytes: server.MaxAreaSize + 1}}, server.ErrOutOfRange},
	} {
		if tw, err := twin.New(tc.p, tc.m, tc.o); tw != nil || !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Close ends a twin with clients on it, more than once and from several goroutines, and
// one that never served. TestMain sees a goroutine that is left.
func TestClose(t *testing.T) {
	p, m := read(t, db("A", "a : Int;")), numbered(project.FamilyS71500, "A")
	tw := must(t, p, m, twin.Options{BlockLengths: true, Events: func(twin.Event) { panic("in the program") }})
	c := dial(t, tw)
	done := make(chan error)
	for range 4 {
		go func() { done <- tw.Close(context.Background()) }()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if r, err := c.ReadDB(t.Context(), 1, 0, 2); err == nil && r.Err() == nil {
		t.Error("a closed twin answers")
	}
	if err := tw.Server().ListenAndServe(t.Context(), "127.0.0.1:0"); !errors.Is(err, server.ErrServerClosed) {
		t.Errorf("a closed twin serves: %v", err)
	}
}

// What the program does not return from is named, and Close can be called again.
func TestCloseStillRunning(t *testing.T) {
	p, m := read(t, db("A", "a : Int;")), numbered(project.FamilyS71500, "A")
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		tw, err := twin.New(p, m, twin.Options{BlockLengths: true, Events: func(twin.Event) { <-release }})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err = tw.Close(ctx)
		if !errors.Is(err, twin.ErrStillRunning) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "Options.Events") {
			t.Errorf("%v", err)
		}
		close(release)
		if err := tw.Close(t.Context()); err != nil {
			t.Error(err)
		}
	})

	// The same for a function that the server calls.
	inside, release := make(chan struct{}), make(chan struct{})
	tw := must(t, p, m, twin.Options{Server: server.Config{CheckRead: func(server.Item) byte {
		close(inside)
		<-release
		return wire.RetCodeSuccess
	}}})
	c := dial(t, tw)
	answered := make(chan error, 1)
	go func() {
		r, err := c.ReadDB(context.Background(), 1, 0, 2)
		if err == nil {
			err = r.Err()
		}
		answered <- err
	}()
	<-inside
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := tw.Close(ctx); !errors.Is(err, twin.ErrStillRunning) || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "1 calls of a function of Options.Server") {
		t.Errorf("%v", err)
	}
	close(release)
	shut(t, tw)
	if err := <-answered; err == nil {
		t.Error("a read was answered after Close")
	}
}

// hanging is a listener whose Close does not return before release is closed.
type hanging struct {
	net.Listener
	release chan struct{}
}

func (h hanging) Close() error {
	<-h.release
	return h.Listener.Close()
}

// The context bounds the wait for functions and not the end of the server: that takes the
// CloseTimeout of the server when a listener hangs, and Close says that something is left.
func TestCloseHangingListener(t *testing.T) {
	const timeout = 200 * time.Millisecond
	tw := must(t, read(t, db("A", "a : Int;")), numbered(project.FamilyS71500, "A"), twin.Options{Server: server.Config{CloseTimeout: timeout}})
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := hanging{inner, make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- tw.Server().Serve(context.Background(), ln) }()
	c := client.New("127.0.0.1", client.WithPort(inner.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 2), client.WithTimeout(time.Minute))
	if err := c.Connect(t.Context()); err != nil { // the server has the listener now
		t.Fatal(err)
	}
	_ = c.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	err = tw.Close(ctx)
	if took := time.Since(start); took < timeout {
		t.Errorf("Close took %s", took)
	}
	if !errors.Is(err, twin.ErrStillRunning) || !strings.Contains(err.Error(), "of the Close of a listener") {
		t.Errorf("%v", err)
	}
	close(ln.release)
	shut(t, tw)
	if err := <-done; !errors.Is(err, server.ErrServerClosed) {
		t.Errorf("serve: %v", err)
	}
}

// An array that is too large for a data block has no place, also on a platform where the
// product of its limits is a small number again. go test with GOARCH=386 runs this too.
func TestLayout32(t *testing.T) {
	for _, of := range []string{"Array[0..8191,0..16383] of DWord", "Array[0..4095,0..16383] of DWord", "Array[0..16383,0..8191] of LWord"} {
		p := read(t, db("A", "x : Int := 1; a : "+of+";"))
		tw := must(t, p, numbered(project.FamilyS71500, "A"), twin.Options{})
		if got := tw.Report().Omitted; len(got) != 1 || !strings.Contains(got[0].Why, "an array of more than 65536 bytes") {
			t.Errorf("%s: %+v", of, got)
		}
	}
}
