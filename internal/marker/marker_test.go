// SPDX-License-Identifier: MIT

package marker_test

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/internal/marker"
)

const (
	digest = "bb337525069a1a44fbf3744afb876188c36b963b0489dedfb270d3b8ccf99917"
	policy = "07123e1f482356c415f684407a3b8723e10b2cbbc0b8fcd6282c49d37c9c1abc"
)

// The value was worked out with another program:
//
//	printf 's7-marker/2\n%s\n%s' bb33…9917 0712…1abc | shasum -a 256 | cut -c1-32
const want = "53374d02" + "6fa6f85cc969a30b05d0369220ae7190"

func TestMarker(t *testing.T) {
	good, err := hex.DecodeString(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := marker.Compare(good, digest, policy); err != nil {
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
		"another version": {change(3, 1), "version 1"},
		"the first byte":  {change(4, good[4]^0x80), "another layout"},
		"the last bit":    {change(19, good[19]^1), "another layout"},
	} {
		if err := marker.Compare(test.b, digest, policy); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := marker.Compare(good, digest[1:]+"0", policy); err == nil {
		t.Error("the marker of another digest")
	}
	if err := marker.Compare(good, digest, policy[1:]+"0"); err == nil {
		t.Error("the marker of another policy")
	}
}
