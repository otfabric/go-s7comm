//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"errors"
	"fmt"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
)

// The server reports the level that it is told to, and refuses nothing at any level.
// So this shows that both sides mean the same request and reply, and nothing about
// what a level allows.
func TestAccess(t *testing.T) {
	for number, want := range map[uint32]plus.AccessLevel{0: plus.AccessUnknown, 1: plus.AccessFull, 3: plus.AccessHMI, 4: plus.AccessNone, 70000: plus.AccessUnknown} {
		t.Run(fmt.Sprint(number), func(t *testing.T) {
			_, session, _ := browse(t, fmt.Sprintf("S7PLUS_LEVEL=%d", number))
			a, err := session.Access(t.Context())
			if err != nil || a.Level != want || a.Number != number {
				t.Errorf("%+v, %v; want %s", a, err, want)
			}
		})
	}
	t.Run("not reported", func(t *testing.T) {
		_, session, _ := browse(t)
		a, err := session.Access(t.Context())
		if a != (plus.Access{}) || !errors.Is(err, plus.ErrNoAccessLevel) {
			t.Errorf("%+v, %v", a, err)
		}
		if _, err := session.Browse(t.Context()); err != nil {
			t.Error(err)
		}
	})
}
