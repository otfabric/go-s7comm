// SPDX-License-Identifier: MIT

package marker_test

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/internal/marker"
)

const digest = "bb337525069a1a44fbf3744afb876188c36b963b0489dedfb270d3b8ccf99917"

// The value was worked out with another program:
//
//	printf 's7-marker/1\n%s' bb33…9917 | shasum -a 256 | cut -c1-32
const want = "53374d01" + "0961536ddaece3a229165b27f0c1f226"

func TestMarker(t *testing.T) {
	good, err := hex.DecodeString(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := marker.Compare(good, digest); err != nil {
		t.Error(err)
	}
	change := func(at int, to byte) []byte {
		b := append([]byte(nil), good...)
		b[at] = to
		return b
	}
	for name, test := range map[string]struct {
		b    []byte
		want string
	}{
		"nothing":         {nil, "0 bytes"},
		"too long":        {append(change(0, 'S'), 0), "21 bytes"},
		"zeros":           {make([]byte, marker.Size), "no marker"},
		"another version": {change(3, 2), "version 2"},
		"the first byte":  {change(4, good[4]^0x80), "another layout"},
		"the last bit":    {change(19, good[19]^1), "another layout"},
	} {
		if err := marker.Compare(test.b, digest); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := marker.Compare(good, digest[1:]+"0"); err == nil {
		t.Error("the marker of another digest")
	}
}
