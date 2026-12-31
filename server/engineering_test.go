// SPDX-License-Identifier: MIT

package server_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

func engineeringPair(t *testing.T, cfg server.Config) (*server.Server, *client.Client) {
	t.Helper()
	srv, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(context.Background(), ln) }()
	c := client.New("127.0.0.1", client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 2), client.WithTimeout(5*time.Second))
	t.Cleanup(func() { _ = c.Close(); _ = srv.Close(); <-done })
	if err := c.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func record(t *testing.T, d wire.BlockInfoData) []byte {
	t.Helper()
	b, err := wire.EncodeBlockInfoRecord(d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Without values the services are not served, as before v0.28.0.
func TestEngineeringServicesNotServedWithoutValues(t *testing.T) {
	srv, c := engineeringPair(t, server.Config{})
	ctx := context.Background()
	check := func(name string, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", name, err, want)
		}
	}
	_, err := c.GetCPUState(ctx)
	check("state", err, "0x8104")
	_, err = c.BlockCounts(ctx)
	check("counts", err, "0x8104")
	// Each service on its own: blocks do not enable the lists.
	if err := srv.SetBlocks(nil); err != nil {
		t.Fatal(err)
	}
	counts, err := c.BlockCounts(ctx)
	if err != nil || len(counts) != 7 || counts[model.BlockDB] != 0 {
		t.Errorf("counts of no blocks: %v, %v", counts, err)
	}
	_, err = c.ListBlocks(ctx, model.BlockDB)
	check("list of no blocks", err, "0xD20E")
	_, err = c.GetBlockInfo(ctx, model.BlockDB, 1)
	check("info of no block", err, "0xD209")
	_, err = c.GetCPUState(ctx)
	check("state", err, "0x8104")
	if err := srv.SetCPUState(model.CPUStateRun, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err = c.ReadDiagBuffer(ctx)
	check("a list it does not hold", err, "0xD402")
	_, err = c.UploadBlock(ctx, model.BlockDB, 1)
	check("upload", err, "class=0x81 code=0x04")
}

func TestEngineeringValuesReadBack(t *testing.T) {
	srv, c := engineeringPair(t, server.Config{})
	ctx := context.Background()
	want := model.DeviceInfo{
		OrderNumber: "6ES7 315-2EH14-0AB0", FWVersion: "V3.2.7", SystemName: "Line 4", ModuleName: "PLC_1", PlantID: "Plant",
		Copyright: "Test values", SerialNumber: "S C-X4U421302009", ModuleType: "CPU 315-2 PN/DP", CPUType: "CPU 315-2 PN/DP", MemoryCardSerial: strings.Repeat("M", 32),
	}
	if err := srv.SetIdentity(want); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Identify(ctx); err != nil || *got != want {
		t.Errorf("identity %+v, %v\nwant %+v", got, err, want)
	}
	for _, s := range []model.CPUState{model.CPUStateRun, model.CPUStateStop, model.CPUStateStartup, model.CPUStateHold} {
		if err := srv.SetCPUState(s, time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
		if got, err := c.GetCPUState(ctx); err != nil || got != s {
			t.Errorf("state %s, %v, want %s", got, err, s)
		}
	}
	// 500 entries of the diagnostic buffer, in packets.
	diag := bytes.Repeat([]byte{0x43, 0x02, 0xFF, 0x68, 0xC7, 0, 0, 0, 8, 0x14, 0x77, 0x14, 0x16, 0x02, 0x08, 0x23, 0x08, 0x10, 0x26, 0x42}, 500)
	diag[499*20+1] = 0x99
	if err := srv.SetSZL(wire.SZLDiagBuffer, 0, server.SZLList{ID: wire.SZLDiagBuffer, RecordSize: 20, Records: diag}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.ReadDiagBuffer(ctx); err != nil || got.TotalCount != 500 || got.Entries[499].EventID != 0x4399 {
		t.Errorf("diagnostic buffer: %v, %v", got, err)
	}
	// Protection level 2, as the recorded record has it.
	prot := make([]byte, 40)
	prot[1], prot[7] = 4, 2
	if err := srv.SetSZL(wire.SZLProtectionInfo, 4, server.SZLList{ID: wire.SZLProtectionInfo, Index: 4, RecordSize: 40, Records: prot}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetProtectionLevel(ctx); err != nil || got != model.ProtectionRead {
		t.Errorf("protection %v, %v", got, err)
	}

	var blocks []server.Block
	for n := 300; n > 0; n-- { // the order given is the order listed
		blocks = append(blocks, server.Block{Type: wire.BlockTypeDB, Number: n, Info: record(t, wire.BlockInfoData{Flags: 1, Language: 5, SubBlockType: 0x0A, Number: n, MC7Size: 2 * n,
			Author: "OTFABRIC", Family: "TEST", Name: "DB", Version: "1.2", Checksum: uint16(n)})})
	}
	blocks = append(blocks, server.Block{Type: wire.BlockTypeOB, Number: 1, Info: record(t, wire.BlockInfoData{Language: 1, SubBlockType: 8, Number: 1})})
	if err := srv.SetBlocks(blocks); err != nil {
		t.Fatal(err)
	}
	if got, err := c.BlockCounts(ctx); err != nil || got[model.BlockDB] != 300 || got[model.BlockOB] != 1 || got[model.BlockFC] != 0 {
		t.Errorf("counts %v, %v", got, err)
	}
	list, err := c.ListBlocks(ctx, model.BlockDB)
	if err != nil || len(list) != 300 || list[0].Number != 300 || list[299].Number != 1 || list[0].Language != model.BlockLangDB {
		t.Errorf("list of %d, %v", len(list), err)
	}
	if got, err := c.GetBlockInfo(ctx, model.BlockDB, 77); err != nil || got.MC7Size != 154 || got.Author != "OTFABRIC" || got.Version != "1.2" || got.CheckSum != 77 {
		t.Errorf("info %+v, %v", got, err)
	}
}

func TestEngineeringValuesRefused(t *testing.T) {
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for name, l := range map[string]server.SZLList{
		"no record size":     {Records: make([]byte, 4)},
		"size below 0":       {RecordSize: -1},
		"record size":        {RecordSize: 1 << 16},
		"part of a record":   {RecordSize: 4, Records: make([]byte, 6)},
		"too long":           {RecordSize: 1 << 8, Records: make([]byte, 1<<16)},
		"another count":      {RecordSize: 4, Records: make([]byte, 8), Count: 3},
		"count out of range": {RecordSize: 4, Count: 1 << 16},
		"count below 0":      {RecordSize: 4, Count: -1},
	} {
		if srv.SetSZL(1, 0, l) == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for name, d := range map[string]model.DeviceInfo{
		"order number": {OrderNumber: strings.Repeat("6", 21)},
		"text":         {PlantID: strings.Repeat("P", 33)},
		"no V":         {FWVersion: "3.2.7"},
		"two parts":    {FWVersion: "V3.2"},
		"too large":    {FWVersion: "V3.2.256"},
	} {
		if srv.SetIdentity(d) == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if srv.SetCPUState(model.CPUStateUnknown, time.Now()) == nil || srv.SetCPUState(model.CPUStateRun, time.Date(1901, 1, 1, 0, 0, 0, 0, time.UTC)) == nil {
		t.Error("CPU state: no error")
	}
	ok := server.Block{Type: wire.BlockTypeDB, Number: 1, Info: make([]byte, wire.BlockInfoSize)}
	for name, b := range map[string]server.Block{
		"type":           {Type: 0x30, Number: 1, Info: ok.Info},
		"number below 0": {Type: ok.Type, Number: -1, Info: ok.Info},
		"number":         {Type: ok.Type, Number: 1 << 16, Info: ok.Info},
		"no info":        {Type: ok.Type, Number: 2},
		"twice":          ok,
	} {
		if srv.SetBlocks([]server.Block{ok, b}) == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Values change while clients read: each answer is one of the values, whole.
func TestEngineeringValuesChangeWhileServing(t *testing.T) {
	srv, c := engineeringPair(t, server.Config{MaxPDUSize: server.MinPDUSize})
	set := func(v byte) {
		if err := srv.SetSZL(wire.SZLDiagBuffer, 0, server.SZLList{ID: wire.SZLDiagBuffer, RecordSize: 20, Records: bytes.Repeat([]byte{v}, 20*(20+int(v)))}); err != nil {
			t.Error(err)
		}
	}
	set(0)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for v := byte(0); ; v = (v + 1) % 50 {
			select {
			case <-stop:
				return
			default:
				set(v)
				runtime.Gosched() // the client has its turn on one processor too
			}
		}
	}()
	for range 200 {
		raw, err := c.ReadDiagBufferRaw(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		recs := raw[4:]
		if len(recs) != 20*(20+int(recs[0])) || bytes.Count(recs, recs[:1]) != len(recs) {
			t.Fatalf("an answer mixes two values: %d bytes of %d", len(recs), recs[0])
		}
	}
	close(stop)
	<-done
}

func TestEngineeringRequestsAreReported(t *testing.T) {
	events := make(chan server.RequestEvent, 16)
	srv, c := engineeringPair(t, server.Config{OnRequest: func(ev server.RequestEvent) { events <- ev }})
	<-events // setup
	if err := srv.SetBlocks(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetBlockInfo(context.Background(), model.BlockFC, 5); err == nil {
		t.Fatal("info of a block that is not there")
	}
	if ev := <-events; ev.Outcome != server.OutcomeNoData || !ev.Userdata || ev.Group != wire.UserdataGroupBlock || ev.Subfunction != wire.UserdataBlockInfo || ev.Outcome.String() != "no-data" {
		t.Errorf("event %+v", ev)
	}
	var s7 *wire.S7Error
	if _, err := c.Identify(context.Background()); !errors.As(err, &s7) {
		t.Errorf("identity: %v", err)
	}
	if ev := <-events; ev.Outcome != server.OutcomeNotServed {
		t.Errorf("event %+v", ev)
	}
}
