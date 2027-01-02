// SPDX-License-Identifier: MIT

package testserver_test

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus/internal/testserver"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// What TypeObject writes is what the decoder reads from the recordings.
func TestTypeObject(t *testing.T) {
	members := []testserver.Member{
		{Name: "Scalar", Member: wire.Member{ID: 9, Type: 5, Flags: 0xA80, Checksum: 0x11223344}},
		{Name: "Text", Member: wire.Member{ID: 10, Type: 19, Flags: 0xA80, Length: 20}},
		{Name: "Row", Member: wire.Member{ID: 11, Type: 6, Flags: 0xA80, Dimensions: []wire.Dimension{{Lower: -1, Count: 5}}}},
		{Name: "Texts", Member: wire.Member{ID: 12, Type: 62, Flags: 0xA80, Length: 4, Dimensions: []wire.Dimension{{Lower: 0, Count: 2}}}},
		{Name: "Matrix", Member: wire.Member{ID: 13, Type: 7, Flags: 0xE80, Dimensions: []wire.Dimension{{Lower: 1, Count: 2}, {Lower: -3, Count: 3}}}},
		{Name: "Struct", Member: wire.Member{ID: 14, Type: 17, Flags: 0xA80, Struct: 0x91000001}},
		{Name: "Structs", Member: wire.Member{ID: 15, Type: 17, Flags: 0xA80, Struct: 0x91000002, Dimensions: []wire.Dimension{{Lower: 0, Count: 2}}}},
		{Name: "Grid", Member: wire.Member{ID: 16, Type: 17, Flags: 0xA80, Struct: 0x91000003, Dimensions: []wire.Dimension{{Lower: 0, Count: 2}, {Lower: 0, Count: 3}}}},
	}
	for name, all := range map[string][]testserver.Member{"none": nil, "every layout": members} {
		payload, err := hex.DecodeString(strings.ReplaceAll("00 00000219 05"+testserver.TypeObject(0x92000001, all)+"00000000", " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		objects, err := wire.DecodeExplore(payload)
		if err != nil || len(objects) != 1 || objects[0].ID != 0x92000001 || len(objects[0].Members) != len(all) {
			t.Fatalf("%s: %+v, %v", name, objects, err)
		}
		for i, m := range all {
			got := objects[0].Members[i]
			got.Flags &= 0xFFF // without the layout
			if objects[0].Names[i] != m.Name || !reflect.DeepEqual(got, m.Member) {
				t.Errorf("%s is %+v, want %+v", m.Name, got, m.Member)
			}
		}
	}
}
