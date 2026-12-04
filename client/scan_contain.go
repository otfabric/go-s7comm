// SPDX-License-Identifier: MIT

package client

import (
	"errors"
	"fmt"
)

// errScanCallbackExited is the failure of a scan candidate whose application
// code (its Dialer, or a method of the connection the Dialer returned) ended
// its goroutine with runtime.Goexit.
var errScanCallbackExited = errors.New("application code ended its goroutine (runtime.Goexit)")

// scanCallbackFailure is the failure of a scan candidate whose application
// code did not return normally. r is what recover returned in the deferred
// function that saw it: the panic value, or nil after runtime.Goexit (a
// panic(nil) recovers as a *runtime.PanicNilError, never nil).
//
// The scan helpers (Discover, ProbeRackSlots, CompareRead) run application
// code on goroutines of their own: such a failure fails its candidate only,
// and the scan goes on with the others.
func scanCallbackFailure(r any) error {
	if r == nil {
		return errScanCallbackExited
	}
	return fmt.Errorf("application code panicked: %v", r)
}
