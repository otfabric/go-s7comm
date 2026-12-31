// SPDX-License-Identifier: MIT

// Package marker has the marker of a layout: five double words at the end of a data
// block, which say for which layout, with which restrictions, a client may write to it
// (ADR 0004). Package gen
// compares it with the project and package typed with the controller, so it is here
// once. It finds accidents. It is no signature: everybody can compute it.
package marker

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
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
