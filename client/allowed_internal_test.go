// SPDX-License-Identifier: MIT

package client

import (
	"errors"
	"testing"

	"github.com/otfabric/go-s7comm/wire"
)

// TestAllowedOnShortRequests checks the table on requests too short to name
// their function: they are checked as function 0 or group 0, and a request
// without a header is not one the client builds.
func TestAllowedOnShortRequests(t *testing.T) {
	o := &options{}
	if err := o.allowed([]byte{0x32, 0x01}); err != nil {
		t.Errorf("no table: %v", err)
	}
	WithAllowedJobs(wire.FuncReadVar)(o)
	WithAllowedUserdata(wire.UserdataGroupCPU)(o)
	if err := o.allowed([]byte{0x32}); err != nil {
		t.Errorf("one octet: %v", err)
	}
	var na *NotAllowedError
	if err := o.allowed([]byte{0x32, 0x01}); !errors.As(err, &na) || na.Function != 0 {
		t.Errorf("job without parameter: %v", err)
	}
	if err := o.allowed([]byte{0x32, 0x07, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}); !errors.As(err, &na) || !na.Userdata || na.Group != 0 {
		t.Errorf("short user data: %v", err)
	}
	if err := o.allowed(append(make([]byte, 0, 20), 0x32, 0x07, 0, 0, 0, 0, 0, 0, 0, 0, 0x00, 0x01, 0x12, 0x04, 0x11, 0x44, 0x01, 0x00)); err != nil {
		t.Errorf("allowed group: %v", err)
	}
	if err := o.allowed([]byte{0x32, 0x01, 0, 0, 0, 0, 0, 0, 0, 0, wire.FuncReadVar}); err != nil {
		t.Errorf("allowed job: %v", err)
	}
	o.allowedJobs = nil
	if err := o.allowed([]byte{0x32, 0x01, 0, 0, 0, 0, 0, 0, 0, 0, wire.FuncWriteVar}); err != nil {
		t.Errorf("no job table: %v", err)
	}
	o.allowedUserdata = nil
	if err := o.allowed([]byte{0x32, 0x07}); err != nil {
		t.Errorf("no user data table: %v", err)
	}
}
