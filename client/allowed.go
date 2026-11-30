// SPDX-License-Identifier: MIT

package client

import (
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/wire"
)

// ErrNotAllowed is matched by the error of a call whose request the
// client's own configuration does not allow (WithAllowedJobs,
// WithAllowedUserdata). Nothing was sent and the session is unchanged.
var ErrNotAllowed = errors.New("request not allowed by the client's configuration")

// NotAllowedError names the request that WithAllowedJobs or
// WithAllowedUserdata refused. It matches ErrNotAllowed.
type NotAllowedError struct {
	// Userdata is true for a user data request: Group is its function
	// group. For a job, Function is its function code.
	Userdata bool
	Function byte
	Group    byte
}

func (e *NotAllowedError) Error() string {
	if e.Userdata {
		return fmt.Sprintf("user data function group 0x%X: %v", e.Group, ErrNotAllowed)
	}
	return fmt.Sprintf("job %s (0x%02X): %v", wire.FunctionCodeString(e.Function), e.Function, ErrNotAllowed)
}

// Unwrap returns ErrNotAllowed.
func (e *NotAllowedError) Unwrap() error { return ErrNotAllowed }

// newAllowList is the set of codes; a nil set means no restriction.
func newAllowList(codes []byte) *[256]bool {
	var l [256]bool
	for _, c := range codes {
		l[c] = true
	}
	return &l
}

// WithAllowedJobs restricts the jobs a connected client sends to the listed
// function codes (wire.FuncReadVar, wire.FuncWriteVar, wire.FuncUploadStart,
// wire.FuncUpload, wire.FuncUploadEnd). A call whose request is a job outside
// the list returns a *NotAllowedError before anything is sent; the session
// stays open. Setup Communication, which Connect sends, is not restricted.
// Without this option every job is allowed; with it and no codes, none is.
// UploadBlock needs all three upload codes and is refused before Start
// Upload unless they are allowed. The table applies to this client only: the
// scan helpers (Discover, ProbeRackSlots, CompareRead) take none.
func WithAllowedJobs(codes ...byte) Option {
	return func(o *options) { o.allowedJobs = newAllowList(codes) }
}

// WithAllowedUserdata restricts the user data requests a connected client
// sends to the listed function groups (wire.UserdataGroupCPU for SZL reads,
// wire.UserdataGroupBlock for the block list and block information), with
// the same semantics as WithAllowedJobs.
func WithAllowedUserdata(groups ...byte) Option {
	return func(o *options) { o.allowedUserdata = newAllowList(groups) }
}

// allowed checks an encoded request against the client's tables. The
// request has an S7 header of 10 octets: a job's function code follows it,
// and a user data request's function group is the low nibble of the sixth
// octet of its parameter. A request too short to hold either is checked as
// function 0 or group 0.
func (o *options) allowed(req []byte) error {
	if len(req) < 2 {
		return nil
	}
	param := req[min(len(req), wire.S7HeaderSize):]
	if wire.ROSCTR(req[1]).IsUserdata() {
		if o.allowedUserdata == nil {
			return nil
		}
		var group byte
		if len(param) > 5 {
			group = param[5] & 0x0F
		}
		if !o.allowedUserdata[group] {
			return &NotAllowedError{Userdata: true, Group: group}
		}
		return nil
	}
	if o.allowedJobs == nil {
		return nil
	}
	var fn byte
	if len(param) > 0 {
		fn = param[0]
	}
	if !o.allowedJobs[fn] {
		return &NotAllowedError{Function: fn}
	}
	return nil
}

// allowedJob checks one job function code against WithAllowedJobs.
func (o *options) allowedJob(fn byte) error {
	if o.allowedJobs != nil && !o.allowedJobs[fn] {
		return &NotAllowedError{Function: fn}
	}
	return nil
}
