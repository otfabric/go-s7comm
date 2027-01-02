//go:build interop

// SPDX-License-Identifier: MIT

package harness

import (
	"crypto/sha256"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	plant "github.com/otfabric/go-s7comm/plus/internal/gentest/harness"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
	"github.com/otfabric/go-s7comm/plus/typed"
)

// bound is a name in the generated code, with the value that a fixture declares for it.
type bound struct {
	name  typed.Readable
	value any // or nil, when the server has no value for it
}

// generated has the names of the kept code for each fixture that declares them. The code is
// from files in the form of TIA Portal, which we wrote after the fixtures.
var generated = map[string][]bound{
	"scalars": {
		{plant.ScalarsBool0, true}, {plant.ScalarsBool1, false}, {plant.ScalarsByte, uint8(0xA5)}, {plant.ScalarsWord, uint16(0xBEEF)},
		{plant.ScalarsInt, int16(-1234)}, {plant.ScalarsDWord, uint32(0xDEADBEEF)}, {plant.ScalarsDInt, int32(-123456789)}, {plant.ScalarsReal, float32(3.5)},
		{plant.ScalarsLReal, -2.25}, {plant.ScalarsUSInt, uint8(200)}, {plant.ScalarsUInt, uint16(60000)}, {plant.ScalarsUDInt, uint32(4000000000)},
		{plant.ScalarsSInt, int8(-5)}, {plant.ScalarsULInt, uint64(1<<64 - 1)}, {plant.ScalarsLInt, int64(-1 << 63)}, {plant.ScalarsLWord, uint64(0x123456789ABCDEF0)},
		{plant.ScalarsString, "hello"}, {plant.ScalarsWString, "wäh"}, {plant.ScalarsChar, byte('C')},
	},
	"structures": {
		{plant.PlantInts, [4]int16{1, -2, 300, -400}}, {plant.PlantMatrix, [2][2]int32{{10, -20}, {30, -70000}}}, {plant.PlantFlags, [10]bool{0: true, 9: true}},
		{plant.PlantPump, plant.PlantDBPump{On: true, Drive: plant.PlantDBPumpDrive{Speed: -2.5}}}, {plant.PlantValves, [2]plant.UTValve{{Open: false, Code: 1}, {Open: true, Code: 12}}},
		{typed.Part(plant.PlantInts, func(a *[4]int16) *int16 { return &a[0] }), int16(1)}, {typed.Part(plant.PlantMatrix, func(a *[2][2]int32) *int32 { return &a[1][0] }), int32(30)},
		{typed.Part(plant.Plant, func(a *plant.PlantDB) *uint16 { return &a.Valves[1].Code }), uint16(12)},
	},
	"areas": {{plant.Alarm, true}, {plant.Level, int16(-7)}, {plant.Start, true}, {plant.Lamp, uint8(129)}},
	// The types are a recording of a CPU, by the word of others, and the values are not. The
	// server has one value for each array, and refuses the other parts.
	"recorded-structures": {
		{plant.RecordedFlagArr, nil}, {plant.RecordedFlagWordArr, nil}, {plant.RecordedFlagMatrix, nil},
		{typed.Part(plant.RecordedFlagArr, func(a *[3]plant.RecordedDBFlagArr) *bool { return &a[1].Flag }), true},
		{typed.Part(plant.RecordedFlagWordArr, func(a *[3]plant.RecordedDBFlagWordArr) *uint16 { return &a[2].Code }), uint16(12)},
		{typed.Part(plant.RecordedFlagMatrix, func(a *[2][3]plant.RecordedDBFlagMatrix) *uint8 { return &a[1][2].Tag }), uint8(0x7F)},
	},
}

// The names of generated code against both servers: each fits, and has the value of the
// fixture in its Go type. What has an address of its own comes with a subscription too. What a
// server lacks is in the table servers: one has no structures and no tags, and the other no
// recorded types. Both are simulators with shared sources.
func TestGenerated(t *testing.T) {
	dir := directory(t)
	testserver.Need(t)
	for _, s := range servers {
		for fixture, names := range generated {
			if s.unsupported[fixture] != nil {
				continue
			}
			t.Run(s.name+"/"+fixture, func(t *testing.T) {
				image := os.Getenv(s.image)
				if image == "" {
					testserver.Missing(t, "image of "+s.name, errors.New(s.image+" is not set; make plus-harness sets it"))
				}
				address, pin := start(t, image, dir, fixture)
				session, err := plus.Dial(t.Context(), address, plus.Config{PinnedSHA256: [][sha256.Size]byte{pin}, OpenTimeout: time.Minute})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = session.Close() }()
				s.typed(t, session, names)
			})
		}
	}
}

func (s server) typed(t *testing.T, session *plus.Session, names []bound) {
	program, err := session.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var all, single []typed.Readable
	for _, n := range names {
		all = append(all, n.name)
	}
	b, err := typed.Bind(program, all...)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range b.Variables() {
		_, array := v.Array()
		if names[i].value != nil && v.Parts() == nil && !array {
			single = append(single, all[i])
		}
	}
	values, err := b.Read(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	s.compare(t, values, names)

	b, err = typed.Bind(program, single...)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := b.Subscribe(t.Context(), session, plus.SubscribeConfig{Cycle: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	update, err := sub.Next(t.Context())
	if err != nil {
		t.Error(err)
	}
	s.compare(t, update.Values, slices.DeleteFunc(slices.Clone(names), func(n bound) bool { return !slices.Contains(single, n.name) }))
	if err := sub.Close(); err != nil {
		t.Error(err)
	}
}

// compare calls From of each name, and compares the type of its value too.
func (s server) compare(t *testing.T, values typed.Values, names []bound) {
	t.Helper()
	if len(names) < 3 {
		t.Errorf("%d names", len(names))
	}
	for _, n := range names {
		out := reflect.ValueOf(n.name).MethodByName("From").Call([]reflect.Value{reflect.ValueOf(values)})
		got, err := out[0].Interface(), out[1].Interface()
		refused := (*plus.RefusedError)(nil)
		switch {
		case s.name == "plus-python" && n.name.Name() == "Scalars.Char": // a known difference: it sends a Byte
			if e, _ := err.(error); !errors.Is(e, plus.ErrValue) || got != byte(0) {
				t.Errorf("%s: %v, %v", n.name.Name(), got, err)
			}
		case n.value == nil:
			if e, _ := err.(error); !errors.As(e, &refused) {
				t.Errorf("%s: %v, %v", n.name.Name(), got, err)
			}
		case err != nil || got != n.value:
			t.Errorf("%s: %T %v, %v; want %v", n.name.Name(), got, got, err, n.value)
		}
	}
}
