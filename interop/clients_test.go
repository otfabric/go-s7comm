//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// The clients of the references (Snap7's and python-snap7's own, contract 1.2 of
// the harness) against package server of this commit, in this process. They are
// the independent evidence for the server: this module's client shares its codec.

// clientDocument is what the harness's `client <operation>` prints.
type clientDocument struct {
	SchemaVersion string          `json:"schemaVersion"`
	Document      string          `json:"document"`
	Outcome       Outcome         `json:"outcome"`
	Error         string          `json:"error"`
	NativeError   string          `json:"nativeError"`
	Result        json.RawMessage `json:"result"`
}

// seenStep is what a client saw for one step of a fixture, or one item of it.
type seenStep struct {
	Operation   string         `json:"operation"`
	Outcome     Outcome        `json:"outcome"`
	BytesHex    string         `json:"bytesHex"`
	Items       []seenStep     `json:"items"`
	Clients     []seenStep     `json:"clients"`
	PDUSize     int            `json:"pduSize"`
	BlockCounts map[string]int `json:"blockCounts"`
	Error       string         `json:"error"`
}

const (
	outcomeRefused           Outcome = "refused"            // by the CPU; nativeError has the code
	outcomeClientUnsupported Outcome = "client-unsupported" // the library has no way to do it
)

// referenceClients returns the references that run as clients, their images pulled.
func referenceClients(t *testing.T) []serverEndpoint {
	t.Helper()
	if os.Getenv("SNAP_INTEROP_MANAGED") == "0" {
		t.Skip("SNAP_INTEROP_MANAGED=0: the clients run in containers of this suite")
	}
	var out []serverEndpoint
	for _, s := range newHarness(t).servers {
		if s.Name != otfabric && s.Name != pythonStock { // our own image has no client role; the client of the other is python's
			out = append(out, s)
		}
	}
	return out
}

// serve runs srv on a port of the loopback interface until the test ends.
func serve(t *testing.T, srv *server.Server) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		if err := <-done; err != nil && !errors.Is(err, server.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	return ln.Addr().(*net.TCPAddr).Port
}

// runClient runs one operation of a reference's client against 127.0.0.1:port of
// this host. A client needs no capability.
func runClient(t *testing.T, ref serverEndpoint, port int, operation string, args ...string) clientDocument {
	t.Helper()
	fixtures, err := filepath.Abs(filepath.Join("testdata", "fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	return runClientIn(t, fixtures, ref, port, operation, args...)
}

// runClientIn is runClient with another directory for /fixtures.
func runClientIn(t *testing.T, fixtures string, ref serverEndpoint, port int, operation string, args ...string) clientDocument {
	t.Helper()
	host := []string{"--network", "host"}
	target := "127.0.0.1"
	if runtime.GOOS != "linux" {
		// Docker Desktop: the host network is that of its virtual machine, and
		// this name reaches the loopback interface of the real host.
		host, target = nil, "host.docker.internal"
	}
	cmd := append([]string{"run", "--rm", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "-v", fixtures + ":/fixtures:ro"}, host...)
	cmd = append(cmd, getenv(ref.ImageEnv, ref.DefaultImage), "client", operation, "--host", target, "--port", strconv.Itoa(port))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer
	c := exec.CommandContext(ctx, "docker", append(cmd, args...)...)
	c.Stdout, c.Stderr = &stdout, &stderr
	runErr := c.Run() // a refusal is a non-zero exit with a document
	var doc clientDocument
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("%s client %s: %v, %v\n%s%s", ref.Name, operation, runErr, err, stdout.Bytes(), stderr.Bytes())
	}
	if doc.Document != "client-result" || !strings.HasPrefix(doc.SchemaVersion, "1.") {
		t.Fatalf("%s client %s: document %q %q", ref.Name, operation, doc.Document, doc.SchemaVersion)
	}
	return doc
}

// fixtureServer is a server with the memory of a compiled fixture. Its blocks are
// the fixture's data blocks.
func fixtureServer(t *testing.T, file string) *server.Server {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "fixtures", file))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Server struct {
			PDUSize int `json:"pduSize"`
		} `json:"server"`
		Areas []struct {
			Type       string `json:"type"`
			Number     int    `json:"number"`
			Size       int    `json:"size"`
			Access     string `json:"access"`
			DataBase64 string `json:"dataBase64"`
		} `json:"areas"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Config{MaxPDUSize: doc.Server.PDUSize})
	if err != nil {
		t.Fatal(err)
	}
	areas := map[string]server.Area{"markers": server.AreaMerkers, "inputs": server.AreaInputs, "outputs": server.AreaOutputs}
	var blocks []server.Block
	for _, a := range doc.Areas {
		data, err := base64.StdEncoding.DecodeString(a.DataBase64)
		if err != nil || len(data) != a.Size {
			t.Fatalf("%s: %s %d: %d bytes of %d, %v", file, a.Type, a.Number, len(data), a.Size, err)
		}
		opts := server.AreaOptions{ReadOnly: a.Access == "read-only"}
		area, ok := areas[a.Type]
		switch {
		case a.Type == "db":
			err = srv.RegisterDB(a.Number, data, opts)
			blocks = append(blocks, testBlock(t, wire.BlockTypeDB, wire.BlockInfoData{SubBlockType: 0x0A, Language: 5, Number: a.Number, MC7Size: a.Size}))
		case ok:
			err = srv.RegisterArea(area, data, opts)
		default:
			err = fmt.Errorf("unknown area %q", a.Type)
		}
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	if err := srv.SetBlocks(blocks); err != nil {
		t.Fatal(err)
	}
	return srv
}

func testBlock(t *testing.T, typ byte, d wire.BlockInfoData) server.Block {
	t.Helper()
	info, err := wire.EncodeBlockInfoRecord(d)
	if err != nil {
		t.Fatal(err)
	}
	return server.Block{Type: typ, Number: d.Number, Info: info}
}

// TestReferenceClientsMatrix runs every fixture with the references' clients.
func TestReferenceClientsMatrix(t *testing.T) {
	refs := referenceClients(t)
	fixtures, err := loadAllFixtures(filepath.Join("testdata", "fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	filter := os.Getenv("SNAP_INTEROP_FIXTURE")
	for _, fx := range fixtures {
		if filter != "" && fx.ID != filter {
			continue
		}
		for _, ref := range refs {
			t.Run(fx.ID+"/"+ref.Name, func(t *testing.T) {
				t.Parallel()
				doc := runClient(t, ref, serve(t, fixtureServer(t, fx.Filename)), "run-fixture", "--fixture", "/fixtures/"+fx.Filename)
				if doc.Outcome != OutcomeSuccess {
					t.Fatalf("not run: %s %s %s", doc.Outcome, doc.NativeError, doc.Error)
				}
				var res struct {
					Fixture string     `json:"fixture"`
					Steps   []seenStep `json:"steps"`
				}
				if err := json.Unmarshal(doc.Result, &res); err != nil {
					t.Fatal(err)
				}
				if res.Fixture != fx.ID || len(res.Steps) != len(fx.Expectations) {
					t.Fatalf("ran %q with %d steps, want %q with %d", res.Fixture, len(res.Steps), fx.ID, len(fx.Expectations))
				}
				judgeFixture(t, ref.Name, fx, res.Steps)
			})
		}
	}
}

// noMultiItem lists the fixtures python-snap7's client cannot run in full: it has
// no job of several items with an outcome for each item.
var noMultiItem = []string{"multi-item-read", "multi-item-read-only", "multi-item-write", "word-lengths"}

func judgeFixture(t *testing.T, ref string, fx *CompiledFixture, steps []seenStep) {
	t.Helper()
	unsupported := 0
	for i, exp := range fx.Expectations {
		// The codes of package server are the Siemens ones, as for the otfabric
		// image.
		if want, ok := knownDifferences[fmt.Sprintf("%s/%s/%d", otfabric, fx.ID, i)]; ok {
			exp.WantOutcome = want
		}
		for j := range exp.Items {
			if want, ok := knownDifferences[fmt.Sprintf("%s/%s/%d.%d", otfabric, fx.ID, i, j)]; ok {
				exp.Items = slices.Clone(exp.Items)
				exp.Items[j].WantOutcome = want
			}
		}
		got := steps[i]
		if got.Outcome == outcomeClientUnsupported {
			if ref != "python" || !slices.Contains(noMultiItem, fx.ID) {
				t.Errorf("step %d %s: the client cannot do it: %s", i, exp.Operation, got.Error)
			}
			unsupported++
			if strings.Contains(exp.Operation, "write") {
				break // what follows reads what this step would have written
			}
			continue
		}
		if err := judgeStep(ref, exp, got); err != nil {
			t.Errorf("step %d %s: %v (%s)", i, exp.Operation, err, got.Error)
		}
	}
	if unsupported > 0 && !t.Failed() {
		t.Skipf("%d steps not supported by the client; the ones before and between passed", unsupported)
	}
}

// refusedAs reports whether a client can only have seen want as got: Snap7's
// client has no name for the item code 0x03 and calls it refused by the CPU.
func refusedAs(ref string, got, want Outcome) bool {
	return ref == "native" && got == outcomeRefused && want == OutcomeWriteProtected
}

func judgeStep(ref string, exp Expectation, got seenStep) error {
	if got.Operation != exp.Operation {
		return fmt.Errorf("the client reports %s", got.Operation)
	}
	seen := []seenStep{got}
	if exp.Operation == "concurrent-read" {
		if seen = got.Clients; len(seen) < 2 {
			return fmt.Errorf("%d clients", len(seen))
		}
	}
	for _, s := range seen {
		if s.Outcome != exp.WantOutcome && !refusedAs(ref, s.Outcome, exp.WantOutcome) {
			return fmt.Errorf("got %s, want %s", s.Outcome, exp.WantOutcome)
		}
		if exp.HasBytes && s.BytesHex != hex.EncodeToString(exp.WantBytes) {
			return fmt.Errorf("got %s, want %x", s.BytesHex, exp.WantBytes)
		}
	}
	if got.PDUSize != exp.NegotiatedPDU {
		return fmt.Errorf("PDU size %d, want %d", got.PDUSize, exp.NegotiatedPDU)
	}
	for k, want := range exp.BlockCounts {
		if n, ok := got.BlockCounts[k]; !ok || n != want {
			return fmt.Errorf("%d blocks of type %s, want %d", n, k, want)
		}
	}
	if len(got.Items) != len(exp.Items) {
		return fmt.Errorf("%d items, want %d", len(got.Items), len(exp.Items))
	}
	for j, it := range exp.Items {
		if s := got.Items[j]; s.Outcome != it.WantOutcome && !refusedAs(ref, s.Outcome, it.WantOutcome) || it.HasBytes && s.BytesHex != hex.EncodeToString(it.WantBytes) {
			return fmt.Errorf("item %d: got %s %s, want %s %x", j, s.Outcome, s.BytesHex, it.WantOutcome, it.WantBytes)
		}
	}
	return nil
}

// TestReferenceClientsEngineering gives the server values and compares them with
// what the references' clients decode.
func TestReferenceClientsEngineering(t *testing.T) {
	refs := referenceClients(t)
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	// 200 entries of a diagnostic buffer: an answer of nine packets.
	diag := make([]byte, 0, 200*20)
	for i := range 200 {
		diag = append(diag, 0x43, byte(i), 0xFF, 0x68, 0xC7, 0, 0, 0, 8, 0x14, 0x77, 0x14, 0x16, 0x02, 0x08, 0x23, 0x08, 0x10, 0x26, 0x42)
	}
	prot := make([]byte, 40)
	for i, v := range []byte{4, 1, 2, 3, 1, 2} { // index, then the five words
		prot[2*i+1] = v
	}
	blocks := []server.Block{
		testBlock(t, wire.BlockTypeOB, wire.BlockInfoData{Language: 1, SubBlockType: 8, Number: 1}),
		testBlock(t, wire.BlockTypeOB, wire.BlockInfoData{Language: 1, SubBlockType: 8, Number: 35}),
		testBlock(t, wire.BlockTypeFB, wire.BlockInfoData{Language: 4, SubBlockType: 0x0E, Number: 65535}),
		testBlock(t, wire.BlockTypeDB, wire.BlockInfoData{
			Flags: 1, Language: 5, SubBlockType: 0x0A, Number: 77, LoadMemory: 300, MC7Size: 154, SSBLength: 28, LocalData: 6,
			Author: "OTFABRIC", Family: "TEST", Name: "RECIPE", Version: "1.2", Checksum: 0xBEEF,
			CodeTime: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), InterfaceTime: time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC),
		}),
	}
	var fcs []int
	for n := 300; n > 0; n-- { // a list of several packets, not in order
		blocks = append(blocks, testBlock(t, wire.BlockTypeFC, wire.BlockInfoData{Language: 2, SubBlockType: 0x0C, Number: n}))
		fcs = append([]int{n}, fcs...)
	}
	if err := errors.Join(
		srv.SetIdentity(model.DeviceInfo{
			OrderNumber: "6ES7 315-2EH14-0AB0", FWVersion: "V3.2.7", SystemName: "Line 4", ModuleName: "PLC_1", PlantID: "Plant",
			Copyright: "Test values", SerialNumber: "S C-TEST0000001", ModuleType: "CPU 315-2 PN/DP",
		}),
		srv.SetCPUState(model.CPUStateStop, time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)),
		srv.SetSZL(wire.SZLDiagBuffer, 0, server.SZLList{ID: wire.SZLDiagBuffer, RecordSize: 20, Records: diag}),
		srv.SetSZL(wire.SZLProtectionInfo, 4, server.SZLList{ID: wire.SZLProtectionInfo, Index: 4, RecordSize: 40, Records: prot}),
		srv.SetBlocks(blocks),
	); err != nil {
		t.Fatal(err)
	}
	port := serve(t, srv)

	for _, tc := range []struct {
		name, operation string
		args            []string
		outcome         Outcome
		want            map[string]any // fields of the result; nil when refused
	}{
		{"identity", "identity", nil, OutcomeSuccess, map[string]any{
			"orderCode": "6ES7 315-2EH14-0AB0", "version": "3.2.7", "systemName": "Line 4", "moduleName": "PLC_1",
			"copyright": "Test values", "serialNumber": "S C-TEST0000001", "moduleTypeName": "CPU 315-2 PN/DP",
		}},
		{"state", "state", nil, OutcomeSuccess, map[string]any{"state": "stop"}},
		{"protection", "protection", nil, OutcomeSuccess, map[string]any{
			"levelSelector": 1, "levelParameter": 2, "levelValid": 3, "modeSelector": 1, "startupSwitch": 2,
		}},
		{"blocks", "blocks", nil, OutcomeSuccess, map[string]any{"counts": map[string]any{"OB": 2, "FB": 1, "FC": 300, "DB": 1, "SFB": 0, "SFC": 0, "SDB": 0}}},
		{"list of several packets", "block-list", []string{"--type", "FC"}, OutcomeSuccess, map[string]any{"type": "FC", "numbers": fcs}},
		{"list of one packet", "block-list", []string{"--type", "OB"}, OutcomeSuccess, map[string]any{"type": "OB", "numbers": []int{1, 35}}},
		{"list of a type without blocks", "block-list", []string{"--type", "SFB"}, outcomeRefused, nil},
		{"block info", "block-info", []string{"--type", "DB", "--number", "77"}, OutcomeSuccess, map[string]any{
			"type": "DB", "number": 77, "language": 5, "flags": 1, "mc7Size": 154, "loadSize": 300, "localData": 6, "sbbLength": 28,
			"checksum": 0xBEEF, "version": 0x12, "author": "OTFABRIC", "family": "TEST", "header": "RECIPE",
		}},
		{"info of a missing block", "block-info", []string{"--type", "DB", "--number", "78"}, outcomeRefused, nil},
		{"list in nine packets", "szl", []string{"--id", "0x00A0"}, OutcomeSuccess, map[string]any{
			"id": 0x00A0, "index": 0, "recordLength": 20, "recordCount": 200, "dataHex": hex.EncodeToString(diag),
		}},
		{"missing list", "szl", []string{"--id", "0x9999"}, outcomeRefused, nil},
	} {
		for _, ref := range refs {
			t.Run(tc.name+"/"+ref.Name, func(t *testing.T) {
				doc := runClient(t, ref, port, tc.operation, tc.args...)
				if doc.Outcome != tc.outcome {
					t.Fatalf("got %s %s %s, want %s", doc.Outcome, doc.NativeError, doc.Error, tc.outcome)
				}
				if tc.want == nil {
					return
				}
				var got map[string]any
				if err := json.Unmarshal(doc.Result, &got); err != nil {
					t.Fatal(err)
				}
				wants := maps.Clone(tc.want)
				if tc.name == "block info" && ref.Name == "native" { // python-snap7 does not decode the dates in full
					wants["codeDate"], wants["interfaceDate"] = "2026/12/30", "2024/02/29"
				}
				for k, want := range wants {
					g := got[k]
					if s, ok := g.(string); ok {
						g = strings.TrimRight(s, " \x00") // the lists pad with either
					}
					a, _ := json.Marshal(g)
					b, _ := json.Marshal(want)
					if !bytes.Equal(a, b) {
						t.Errorf("%s: got %s, want %s", k, a, b)
					}
				}
			})
		}
	}
}
