//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/internal/gentest"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
)

// serveTwin makes a simulated controller and serves it until the test ends.
func serveTwin(t *testing.T, src gentest.Source, o twin.Options) (*twin.Twin, int) {
	t.Helper()
	tw, err := twin.New(src.Project, src.Manifest, o)
	if err != nil {
		t.Fatal(err)
	}
	port := serve(t, tw.Server())
	t.Cleanup(func() { // before the one of serve
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := tw.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return tw, port
}

// read is the expectation that a client reads these bytes of a data block.
func read(number, offset int, want []byte) map[string]any {
	return map[string]any{
		"operation": "read", "area": map[string]any{"type": "db", "number": number}, "offset": offset, "length": len(want),
		"result": map[string]any{"hex": hex.EncodeToString(want)},
	}
}

// runFixtureIn runs a fixture of this suite with a client, and returns what it saw.
func runFixtureIn(t *testing.T, ref serverEndpoint, port int, name string, areas, expectations []map[string]any) []seenStep {
	t.Helper()
	dir := t.TempDir()
	file := writeFixture(t, dir, name, areas, expectations)
	doc := runClientIn(t, dir, ref, port, "run-fixture", "--fixture", "/fixtures/"+file)
	var res struct {
		Steps []seenStep `json:"steps"`
	}
	if err := json.Unmarshal(doc.Result, &res); err != nil || doc.Outcome != OutcomeSuccess || len(res.Steps) != len(expectations) {
		t.Fatalf("%s %s %s: %d steps of %d, %v", doc.Outcome, doc.NativeError, doc.Error, len(res.Steps), len(expectations), err)
	}
	return res.Steps
}

// TestTwinReferenceClients makes simulated controllers from the sources of s7-ground-truth,
// and reads every byte of their data blocks with clients that others wrote. The bytes have
// to be those that the ground truth has, which are not of this module. What the clients
// identify is a simulated controller.
func TestTwinReferenceClients(t *testing.T) {
	refs := referenceClients(t)
	newer, older, err := gentest.Projects("..")
	if err != nil {
		t.Fatal(err)
	}
	newBlocks, oldBlocks := gentest.Blocks(t, "..")
	latin1 := func(r rune) (byte, bool) { return byte(r), r >= 0xA0 && r <= 0xFF }
	for _, set := range []struct {
		name string
		gentest.Source
		blocks []gentest.Block
		tells  bool // the length of a data block
	}{{"s7-1500", newer, newBlocks, false}, {"s7-300", older, oldBlocks, true}} {
		tw, port := serveTwin(t, set.Source, twin.Options{CodePage: latin1, ZeroUnknown: true})
		if n := len(tw.Report().Unused); n != 1 { // StrEscapes
			t.Fatalf("%s: %d start values are not understood", set.name, n)
		}
		const most = 200 // bytes of one read
		var areas, reads []map[string]any
		bytesRead := 0
		for _, b := range set.blocks {
			b = b.Without(".StrEscapes")
			areas = append(areas, map[string]any{"type": "db", "number": b.Block.Number, "size": len(b.Image), "access": "read-only", "dataBase64": base64.StdEncoding.EncodeToString(b.Image)})
			for at := 0; at < len(b.Image); at += most {
				reads = append(reads, read(b.Block.Number, at, b.Image[at:min(at+most, len(b.Image))]))
			}
			bytesRead += len(b.Image)
		}
		for _, ref := range refs {
			t.Run(set.name+"/"+ref.Name, func(t *testing.T) {
				for i, step := range runFixtureIn(t, ref, port, set.name, areas, reads) {
					if want := reads[i]["result"].(map[string]any)["hex"]; step.Outcome != OutcomeSuccess || step.BytesHex != want {
						t.Errorf("%v at %v: %s %s, want %s", reads[i]["area"], reads[i]["offset"], step.Outcome, step.BytesHex, want)
					}
				}
				t.Logf("%d bytes of %d data blocks", bytesRead, len(set.blocks))

				doc := runClient(t, ref, port, "identity")
				var id struct{ OrderCode, SystemName, ModuleName string }
				if err := json.Unmarshal(doc.Result, &id); err != nil || doc.Outcome != OutcomeSuccess {
					t.Fatalf("identity: %s %s, %v", doc.Outcome, doc.Error, err)
				}
				for _, name := range []string{id.OrderCode, id.SystemName, id.ModuleName} {
					if strings.TrimRight(name, " \x00") != twin.Name {
						t.Errorf("identity %+v", id)
					}
				}

				for _, b := range set.blocks[:3] {
					doc := runClient(t, ref, port, "block-info", "--type", "DB", "--number", strconv.Itoa(b.Block.Number))
					if !set.tells {
						if doc.Outcome == OutcomeSuccess {
							t.Errorf("%s: the length is told: %s", b.Block.Name, doc.Result)
						}
						continue
					}
					var info struct{ Number, MC7Size int }
					if err := json.Unmarshal(doc.Result, &info); err != nil || info.Number != b.Block.Number || info.MC7Size != len(b.Image) {
						t.Errorf("%s: %s %s, want %d bytes (%v)", b.Block.Name, doc.Outcome, doc.Result, len(b.Image), err)
					}
				}
			})
		}
	}
}

// TestTwinReferenceClientsWrite writes to a simulated controller with clients that others
// wrote: one data block takes it, and one with write protection refuses it with 0x03.
func TestTwinReferenceClientsWrite(t *testing.T) {
	refs := referenceClients(t)
	p, err := project.Read(project.Input{Name: "two.db", Data: []byte(`DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } STRUCT a : Int := 7; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } READ_ONLY STRUCT a : Int := 9; END_STRUCT; END_DATA_BLOCK`)})
	if err != nil {
		t.Fatal(err)
	}
	src := gentest.Source{Project: p, Manifest: &project.Manifest{Family: project.FamilyS71200, Blocks: []project.ManifestBlock{{Name: "A", Number: 1}, {Name: "B", Number: 2}}}}
	write := func(number int, operation, result string) map[string]any {
		return map[string]any{"operation": operation, "area": map[string]any{"type": "db", "number": number}, "offset": 0, "data": map[string]any{"hex": "0102"}, "result": result}
	}
	areas := []map[string]any{
		{"type": "db", "number": 1, "size": 2, "access": "read-write", "dataBase64": base64.StdEncoding.EncodeToString([]byte{0, 7})},
		{"type": "db", "number": 2, "size": 2, "access": "read-only", "dataBase64": base64.StdEncoding.EncodeToString([]byte{0, 9})},
	}
	steps := []map[string]any{
		read(1, 0, []byte{0, 7}), write(1, "write", "accepted"), read(1, 0, []byte{1, 2}),
		read(2, 0, []byte{0, 9}), write(2, "rejected-write", "address-out-of-range"), read(2, 0, []byte{0, 9}),
	}
	for _, ref := range refs {
		t.Run(ref.Name, func(t *testing.T) {
			tw, port := serveTwin(t, src, twin.Options{})
			for i, got := range runFixtureIn(t, ref, port, "write", areas, steps) {
				want, bytesHex := OutcomeSuccess, ""
				if r, ok := steps[i]["result"].(map[string]any); ok {
					bytesHex = r["hex"].(string)
				}
				if steps[i]["operation"] == "rejected-write" {
					want = OutcomeWriteProtected
				}
				if got.Outcome != want && !refusedAs(ref.Name, got.Outcome, want) || bytesHex != "" && got.BytesHex != bytesHex {
					t.Errorf("step %d: %+v, want %s %s", i, got, want, bytesHex)
				}
			}
			for number, want := range map[int][]byte{1: {1, 2}, 2: {0, 9}} {
				if b, err := tw.Server().Read(server.AreaDB, number, 0, 2); err != nil || !bytes.Equal(b, want) {
					t.Errorf("DB%d has %x, %v", number, b, err)
				}
			}
		})
	}
}

// seesReset reports whether Snap7's client says of a connection that ends that it was reset,
// where it says at other times that nothing came. Which one depends on a race in the client:
// TMsgSocket::WaitForData sets the error "reset" when the end is there already as it begins
// to wait, and runs into its timeout else. The server closes in the ordinary way in both
// cases. It is so for the two faults that end the connection without a part of an answer.
func seesReset(ref string, fault twin.FaultKind, got seenStep) bool {
	return ref == "native" && (fault == twin.FaultDisconnect || fault == twin.FaultRestart) &&
		got.Outcome == OutcomeTransportFailure && strings.HasSuffix(strings.TrimSpace(got.Error), "TCP : Connection reset by peer")
}

// TestSeesReset has what is let through beside the timeout, and that nothing else is.
func TestSeesReset(t *testing.T) {
	const reset = " ISO : An error occurred during recv TCP : Connection reset by peer"
	step := func(o Outcome, text string) seenStep { return seenStep{Outcome: o, Error: text} }
	for _, tt := range []struct {
		ref   string
		fault twin.FaultKind
		got   seenStep
		want  bool
	}{
		{"native", twin.FaultDisconnect, step(OutcomeTransportFailure, reset), true},
		{"native", twin.FaultRestart, step(OutcomeTransportFailure, reset), true},
		{"native", twin.FaultCutAnswer, step(OutcomeTransportFailure, reset), false},
		{"native", twin.FaultSilence, step(OutcomeTransportFailure, reset), false},
		{"python", twin.FaultDisconnect, step(OutcomeTransportFailure, reset), false},
		{"native", twin.FaultDisconnect, step(OutcomeTransportFailure, "TCP : Connection refused"), false},
		{"native", twin.FaultDisconnect, step(OutcomeSuccess, reset), false},
	} {
		if seesReset(tt.ref, tt.fault, tt.got) != tt.want {
			t.Errorf("%s %s %+v: want %t", tt.ref, tt.fault, tt.got, tt.want)
		}
	}
}

// TestTwinReferenceClientsFaults has what clients that others wrote make of a fault that comes
// with their write, and whether the write took effect. The next client is served as before.
func TestTwinReferenceClientsFaults(t *testing.T) {
	refs := referenceClients(t)
	source := func(text string) *project.Project {
		p, err := project.Read(project.Input{Name: "a.db", Data: []byte("DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } STRUCT " + text + " END_STRUCT; END_DATA_BLOCK")})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	m := &project.Manifest{Family: project.FamilyS7300, Blocks: []project.ManifestBlock{{Name: "A", Number: 1}}}
	src := gentest.Source{Project: source("a : Int := 7;"), Manifest: m}
	step := func(operation, field string, value any, result any) map[string]any {
		return map[string]any{"operation": operation, "area": map[string]any{"type": "db", "number": 1}, "offset": 0, field: value, "result": result}
	}
	const timeout Outcome = "timeout"
	for _, tt := range []struct {
		fault          twin.Fault
		native, python Outcome
		holds          []byte // the data block after it
	}{
		{twin.Fault{Name: "refused", Kind: twin.FaultRefuse, Code: 0x03}, outcomeRefused, OutcomeWriteProtected, []byte{0, 7}},
		{twin.Fault{Name: "late", Kind: twin.FaultDelay, Delay: time.Second}, OutcomeSuccess, OutcomeSuccess, []byte{1, 2}},
		{twin.Fault{Name: "never", Kind: twin.FaultSilence}, timeout, timeout, []byte{0, 7}},
		{twin.Fault{Name: "done and the answer lost", Kind: twin.FaultLoseAnswer}, timeout, timeout, []byte{1, 2}},
		{twin.Fault{Name: "disconnected", Kind: twin.FaultDisconnect}, timeout, OutcomeTransportFailure, []byte{0, 7}},
		{twin.Fault{Name: "disconnected in the answer", Kind: twin.FaultCutAnswer}, timeout, OutcomeTransportFailure, []byte{1, 2}},
		{twin.Fault{Name: "restart", Kind: twin.FaultRestart}, timeout, OutcomeTransportFailure, []byte{0, 7}},
		// A client that looks at nothing writes into the other project, and hears that it
		// worked. Generated code compares the data block before a write (ADR 0004).
		{twin.Fault{Name: "another project", Kind: twin.FaultProject, Project: source("b : Int := 5;"), Manifest: m}, OutcomeSuccess, OutcomeSuccess, []byte{1, 2}},
	} {
		for _, ref := range refs {
			t.Run(tt.fault.Name+"/"+ref.Name, func(t *testing.T) {
				t.Parallel() // some of them wait for 5 seconds
				tw, port := serveTwin(t, src, twin.Options{})
				fault := tt.fault
				fault.Operations, fault.Times = []server.Operation{server.OperationWrite}, 1
				if err := tw.SetFault(fault); err != nil {
					t.Fatal(err)
				}
				want := tt.native
				if ref.Name == "python" {
					want = tt.python
				}
				area := func(b []byte) []map[string]any {
					return []map[string]any{{"type": "db", "number": 1, "size": 2, "access": "read-write", "dataBase64": base64.StdEncoding.EncodeToString(b)}}
				}
				got := runFixtureIn(t, ref, port, "fault", area([]byte{0, 7}), []map[string]any{step("write", "data", map[string]any{"hex": "0102"}, "accepted")})[0]
				asWanted := got.Outcome == want || seesReset(ref.Name, fault.Kind, got)
				if !asWanted || tw.FaultCount(fault.Name) != 1 {
					t.Errorf("%s %s, want %s; the fault came %d times", got.Outcome, got.Error, want, tw.FaultCount(fault.Name))
				}
				after := runFixtureIn(t, ref, port, "after", area(tt.holds), []map[string]any{step("read", "length", 2, map[string]any{"hex": hex.EncodeToString(tt.holds)})})[0]
				if after.Outcome != OutcomeSuccess || after.BytesHex != hex.EncodeToString(tt.holds) {
					t.Errorf("the next client: %s %s %s, want %x", after.Outcome, after.Error, after.BytesHex, tt.holds)
				}
			})
		}
	}
}
