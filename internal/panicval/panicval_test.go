// SPDX-License-Identifier: MIT

package panicval

import (
	"errors"
	"fmt"
	"testing"
)

// appValue is an application type whose methods must never be called.
type appValue struct{ t *testing.T }

func (v appValue) String() string { v.t.Error("String of an application value was called"); return "" }
func (v appValue) Error() string  { v.t.Error("Error of an application value was called"); return "" }

func TestString(t *testing.T) {
	var nilMap map[string]int
	runtimeErr := func() (err error) {
		defer func() { err = recover().(error) }()
		nilMap["x"] = 1
		return nil
	}()
	for _, tc := range []struct {
		name string
		v    any
		want string
	}{
		{"nil", nil, "nil"},
		{"string", "boom", "boom"},
		{"int", 42, "42"},
		{"bool", true, "true"},
		{"float", 1.5, "1.5"},
		{"errors.New", errors.New("stored"), "stored"},
		{"fmt.Errorf", fmt.Errorf("wrapped: %w", errors.New("inner")), "wrapped: inner"},
		{"fmt.Errorf two", fmt.Errorf("%w and %w", errors.New("a"), errors.New("b")), "a and b"},
		{"runtime", runtimeErr, "assignment to entry in nil map"},
		{"application value", appValue{t}, "panic value of type panicval.appValue"},
		{"application pointer", &appValue{t}, "panic value of type *panicval.appValue"},
		{"application error", error(appValue{t}), "panic value of type panicval.appValue"},
		{"errors.Join", errors.Join(appValue{t}), "panic value of type *errors.joinError"},
		{"struct", struct{ A int }{1}, "panic value of type struct { A int }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := String(tc.v); got != tc.want {
				t.Errorf("String = %q, want %q", got, tc.want)
			}
		})
	}
}
