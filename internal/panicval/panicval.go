// SPDX-License-Identifier: MIT

// Package panicval renders the value of a recovered panic for a log line
// or an error without calling a method of the application's types.
//
// A panic value raised by application code may be of an application type
// whose String, Error, Format or LogValue method is itself application
// code: it may block, panic again or call back into the library. The
// server renders the value where it cannot wait for the application, so it
// renders only what needs no such call.
package panicval

import (
	"fmt"
	"reflect"
)

// String returns a rendering of v that calls no method of an application
// type:
//   - a string, a bool or a number is rendered as its value;
//   - an error of the Go runtime, of errors.New or of fmt.Errorf is
//     rendered by its Error method, which returns text stored when the
//     error was made;
//   - any other value is rendered as its type, for example
//     "panic value of type *app.Fault". An errors.Join error is one: its
//     Error method calls Error of each error it joins.
func String(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case string:
		return x
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64, complex64, complex128:
		return fmt.Sprint(x)
	case error:
		if storedText(reflect.TypeOf(x)) {
			return x.Error()
		}
	}
	return fmt.Sprintf("panic value of type %T", v)
}

// storedText reports whether the Error method of an error of type t only
// returns text stored in the value: an error of package runtime, an
// errors.New error, or a fmt.Errorf error.
func storedText(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.PkgPath() {
	case "runtime":
		return true
	case "errors":
		return t.Name() == "errorString"
	case "fmt":
		return t.Name() == "wrapError" || t.Name() == "wrapErrors"
	}
	return false
}
