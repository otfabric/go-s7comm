// SPDX-License-Identifier: MIT

package permit

import (
	"errors"

	"github.com/otfabric/go-s7comm/project"
)

// MarkerName is the name of the member that a data block with values to write has. It is a
// direct member, anywhere in the data block, of type Array[0..4] of DWord.
const MarkerName = "BindingMarker"

// Read returns the permission to write the values with these names.
func Read(fingerprint string, names []string, export ...project.Input) (*Permit, error) {
	return nil, errors.New("permit: not there yet")
}

// Marker returns the start values for the member BindingMarker of a data block.
func Marker(block string, export ...project.Input) ([5]uint32, error) {
	return [5]uint32{}, errors.New("permit: not there yet")
}
