// SPDX-License-Identifier: MIT

// Package marker has the rules for what may be written to a data block, and the markers
// that stand for them in a controller. Each thing is here once, because several packages
// need the same answer.
//
//   - Refuses, Find and Follow are the rules of ADR 0004, and Policy has what a project says
//     about who may write. Packages gen and permit ask them.
//   - Of is the marker of a layout (ADR 0004): five double words at the end of a data
//     block, which say for which layout, with which restrictions, a client may write to it.
//     Package gen compares it with the project, and package typed with the controller.
//   - Binding is the marker of a description by names (ADR 0006), for data blocks that
//     have no layout.
//
// A marker finds accidents. It is no signature: everybody can compute it.
package marker

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	// Name is that of the member, and Type is its type.
	Name = "LayoutMarker"
	Type = "Array[0..4] of DWord"
	// Words and Size are its length, in double words and in bytes.
	Words = 5
	Size  = 4 * Words
	// Format is the first word: "S7M" and the version. Code that knows a version
	// refuses every other one. Version 1 did not have the policy and was never released.
	Format uint32 = 0x53374D02
)

// Of returns the marker for the digest of a layout (project.Layout.Digest) and that of
// the policy: the restrictions that the project has for writes to the data block.
func Of(digest, policy string) [Words]uint32 {
	sum := sha256.Sum256([]byte("s7-marker/2\n" + digest + "\n" + policy))
	m := [Words]uint32{Format}
	for i := range m[1:] {
		m[i+1] = binary.BigEndian.Uint32(sum[4*i:])
	}
	return m
}

// Compare says why the bytes of a data block are not the marker for a layout and a policy.
func Compare(b []byte, digest, policy string) error {
	if len(b) != Size {
		return fmt.Errorf("%d bytes, and a marker has %d", len(b), Size)
	}
	want := Of(digest, policy)
	switch first := binary.BigEndian.Uint32(b); {
	case first>>8 != Format>>8:
		return errors.New("there is no marker")
	case first != Format:
		return fmt.Errorf("a marker of version %d, and this is for version %d", first&0xFF, Format&0xFF)
	}
	for i, w := range want {
		if binary.BigEndian.Uint32(b[4*i:]) != w {
			return errors.New("the marker of another layout, or of one with other restrictions")
		}
	}
	return nil
}

// Entered reports whether the start values of a marker, as the sources write them, are
// these words.
func Entered(starts []string, want [Words]uint32) bool {
	return slices.EqualFunc(starts, want[:], func(s string, w uint32) bool {
		got, ok := doubleWord(s)
		return ok && got == w
	})
}

// Text writes the words of a marker as a person enters them in TIA Portal.
func Text(words [Words]uint32) string {
	var out []string
	for _, w := range words {
		out = append(out, fmt.Sprintf("16#%08X", w))
	}
	return strings.Join(out, ", ")
}

// doubleWord reads a start value such as 16#53374D01.
func doubleWord(s string) (uint32, bool) {
	s = strings.ToUpper(strings.ReplaceAll(s, "_", ""))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "DWORD#"), "DW#")
	base := 10
	if hex, ok := strings.CutPrefix(s, "16#"); ok {
		s, base = hex, 16
	}
	n, err := strconv.ParseUint(s, base, 32)
	return uint32(n), err == nil
}
