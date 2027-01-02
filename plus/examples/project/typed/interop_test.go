//go:build interop

// SPDX-License-Identifier: MIT

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/examples/project/typed/plc"
	"github.com/otfabric/go-s7comm/plus/examples/project/typed/truth"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
	"github.com/otfabric/go-s7comm/plus/typed"
)

// start starts the test server of s7commplus-python, in a container. It is a simulator. What
// it says of the types in the data block GT_Array_Opt is a recording of a CPU 1512C-1 PN, by the
// word of the project that published it. The values are ours.
func start(t *testing.T) *testserver.Server {
	t.Helper()
	raw, err := os.ReadFile("../../../internal/wire/testdata/s7commplus-python/recordings.json")
	if err != nil {
		t.Fatal(err)
	}
	var recordings map[string]string
	if err := json.Unmarshal(raw, &recordings); err != nil {
		t.Fatal(err)
	}
	return testserver.Start(t, "../../../interop/testdata/python", true, "S7PLUS_TYPES="+recordings["types_structures"], "S7PLUS_BLOCKS=105=92000069=GT_Array_Opt")
}

// The program itself: generated code, a comparison with the recorded types, and the values.
func TestRun(t *testing.T) {
	s := start(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte(s.Certificate), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err := run(t.Context(), &out, []string{"-ca", ca, "-address", s.Address})
	const want = "DB10.Real = 3.5\nDB10.String = \"hello\"\nGT_Array_Opt.FlagMatrix[1,2].Tag = 127\nGT_Array_Opt.FlagWordArr[2].Code = 12\n"
	if err != nil || out.String() != want {
		t.Errorf("%v\n%s", err, out.String())
	}
}

// Every name of the kept code. The whole structures fit in both directions: the recording has
// no member more. Two have no value: the server sends a Char as a Byte, and it refuses all
// parts of FlagWordArr but one, so there is no array with that one.
func TestEveryName(t *testing.T) {
	s := start(t)
	session, err := plus.Dial(t.Context(), s.Address, plus.Config{PinnedSHA256: [][sha256.Size]byte{s.Pin}, OpenTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	program, err := session.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	names := []typed.Readable{
		plc.DB10Bool0, plc.DB10Bool1, plc.DB10Byte, plc.DB10Char, plc.DB10Word, plc.DB10Int, plc.DB10DWord, plc.DB10DInt, plc.DB10Real, plc.DB10LReal,
		plc.DB10USInt, plc.DB10UInt, plc.DB10UDInt, plc.DB10SInt, plc.DB10ULInt, plc.DB10LInt, plc.DB10LWord, plc.DB10String, plc.DB10WString,
		plc.GTArrayOptFlagArr, plc.GTArrayOptFlagWordArr, plc.GTArrayOptFlagMatrix,
	}
	bound, err := typed.Bind(program, names...)
	if err != nil {
		t.Fatal(err)
	}
	values, err := bound.Read(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		r, ok := values.Result(name)
		refused := (*plus.RefusedError)(nil)
		switch name.Name() {
		case "DB10.Char":
			ok = ok && errors.Is(r.Err, plus.ErrValue)
		case "GT_Array_Opt.FlagWordArr":
			ok = ok && errors.As(r.Err, &refused) && r.Value == nil
		default:
			ok = ok && r.Err == nil
		}
		if !ok {
			t.Errorf("%s: %+v", name.Name(), r)
		}
	}
	flags, err1 := plc.GTArrayOptFlagArr.From(values)
	matrix, err2 := plc.GTArrayOptFlagMatrix.From(values)
	number, err3 := plc.DB10Int.From(values)
	if err := errors.Join(err1, err2, err3); err != nil || flags != [3]plc.GTArrayOptDBFlagArr{{}, {Flag: true}, {}} || number != -1234 ||
		matrix != [2][3]plc.GTArrayOptDBFlagMatrix{{{}, {Flag: true}, {Tag: 0x20}}, {{Flag: true, Tag: 0xC0}, {Tag: 0xFE}, {Flag: true, Tag: 0x7F}}} {
		t.Errorf("%v, %+v, %+v, %d", err, flags, matrix, number)
	}
}

// The names of a public source against types that a CPU sent, by the word of others. Twelve
// arrays fit. The recording lacks UdtMatrix, and the types of two others are cut out of it:
// that is no match.
func TestRecordedBlock(t *testing.T) {
	s := start(t)
	session, err := plus.Dial(t.Context(), s.Address, plus.Config{PinnedSHA256: [][sha256.Size]byte{s.Pin}, OpenTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	program, err := session.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bound, err := typed.Bind(program, truth.GTArrayOptIntArr, truth.GTArrayOptWordArr, truth.GTArrayOptRealArr, truth.GTArrayOptDIntMatrix, truth.GTArrayOptUSInt3D,
		truth.GTArrayOptByteArr, truth.GTArrayOptCharArr, truth.GTArrayOptStrArr, truth.GTArrayOptWStrArr, truth.GTArrayOptTimeArr, truth.GTArrayOptBoolArr, truth.GTArrayOptBoolMatrix)
	if err != nil || len(bound.Variables()) != 12 {
		t.Error(err)
	}
	if _, err := typed.Bind(program, truth.GTArrayOptUdtMatrix); !errors.Is(err, plus.ErrName) {
		t.Error(err)
	}
	for _, name := range []typed.Readable{truth.GTArrayOptStructArr, truth.GTArrayOptUdtArr} {
		refused := (*plus.RefusedError)(nil)
		if _, err := typed.Bind(program, name); !errors.As(err, &refused) {
			t.Errorf("%s: %v", name.Name(), err)
		}
	}
}
