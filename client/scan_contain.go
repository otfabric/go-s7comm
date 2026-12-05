// SPDX-License-Identifier: MIT

package client

import (
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/internal/panicval"
)

// errScanCallbackExited is the failure of application code (a Dialer, or a
// method of the connection a Dialer returned) that ended its goroutine with
// runtime.Goexit.
var errScanCallbackExited = errors.New("application code ended its goroutine (runtime.Goexit)")

// scanCallbackFailure is the failure of application code that did not
// return normally: the Dialer of Connect, or of a scan candidate. r is what recover returned in the deferred
// function that saw it: the panic value, or nil after runtime.Goexit (a
// panic(nil) recovers as a *runtime.PanicNilError, never nil).
//
// Connect runs the Dialer on a goroutine of its own and returns such a
// failure as its error. The scan helpers (Discover, ProbeRackSlots,
// CompareRead) run application code on goroutines of their own: such a
// failure fails its candidate only, and the scan goes on with the others.
func scanCallbackFailure(r any) error {
	if r == nil {
		return errScanCallbackExited
	}
	return fmt.Errorf("application code panicked: %s", panicval.String(r))
}
