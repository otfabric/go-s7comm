// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
)

func scenario(t testing.TB, format string, args ...any) *twin.Scenario {
	t.Helper()
	s, err := twin.ParseScenario(fmt.Appendf(nil, format, args...), twin.ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// signalOf is a scenario with one signal.
func signalOf(t testing.TB, cycle, symbol, form string) *twin.Scenario {
	t.Helper()
	return scenario(t, `{"version": 1, "cycle": %q, "signals": [{"symbol": %q, "form": %s}]}`, cycle, symbol, form)
}

// The values of each form at each cycle, worked out by hand.
func TestForms(t *testing.T) {
	src := db("D", "b : Bool; i : Int; r : Real; w : Word; s : String[8]; ti : Time; us : USInt; lr : LReal;")
	half := math.Sqrt(3) / 2
	for _, tc := range []struct {
		symbol, form string
		want         []any
	}{
		{"D.i", `"constant", "value": -7`, []any{int16(-7), int16(-7)}},
		{"D.s", `"constant", "value": "on"`, []any{"on", "on"}},
		{"D.ti", `"steps", "points": [{"at": "0s", "value": "1.5s"}, {"at": "1500ms", "value": "-2ms"}, {"at": "3s", "value": "0s"}]`,
			[]any{1500 * time.Millisecond, 1500 * time.Millisecond, -2 * time.Millisecond, time.Duration(0), time.Duration(0), time.Duration(0)}},
		{"D.b", `"steps", "points": [{"at": "0s", "value": true}, {"at": "2s", "value": false}], "repeat": "3s"`, []any{true, true, false, true, true, false, true}},
		{"D.r", `"ramp", "from": 1, "to": -3, "over": "4s"`, []any{float32(1), float32(0), float32(-1), float32(-2), float32(-3), float32(-3)}},
		{"D.r", `"ramp", "from": 1, "to": -3, "over": "4s", "repeat": true`, []any{float32(1), float32(0), float32(-1), float32(-2), float32(1), float32(0)}},
		{"D.r", `"ramp", "from": 1, "to": -3, "over": "4s", "repeat": false`, []any{float32(1), float32(0), float32(-1), float32(-2), float32(-3), float32(-3)}},
		{"D.i", `"ramp", "from": 0, "to": 5, "over": "4s"`, []any{int16(0), int16(1), int16(3), int16(4), int16(5)}}, // 1.25, 2.5, 3.75
		{"D.i", `"sine", "min": -10, "max": 30, "period": "4s"`, []any{int16(10), int16(30), int16(10), int16(-10), int16(10)}},
		{"D.r", `"sine", "min": -1, "max": 1, "period": "6s"`, []any{float32(0), float32(half), float32(half), float32(0), float32(-half), float32(-half), float32(0)}},
		{"D.b", `"toggle", "every": "2s"`, []any{false, false, true, true, false, false, true}},
		{"D.w", `"counter", "from": 3, "to": 8, "step": 2, "every": "1s"`, []any{uint16(3), uint16(5), uint16(7), uint16(3), uint16(5)}},
		{"D.i", `"counter", "from": 1, "to": -1, "step": -1, "every": "2s"`, []any{int16(1), int16(1), int16(0), int16(0), int16(-1), int16(-1), int16(1)}},
		{"D.i", `"counter", "from": 1, "to": 1, "step": 5, "every": "1s"`, []any{int16(1), int16(1)}},
		{"D.us", `"counter", "from": 254.6, "to": 255, "step": 0.4, "every": "1s"`, []any{uint8(255), uint8(255)}},
		{"D.r", `"noise", "min": 2, "max": 2, "every": "1s", "seed": 0`, []any{float32(2), float32(2)}},
		// The first three numbers of SplitMix64 with the seed 0, by its own C code:
		// e220a8397b1dcdaf, 6e789e6aa1b965f4, 06c45d188009454f.
		{"D.lr", `"noise", "min": 0, "max": 1, "every": "2s", "seed": 0`, []any{float64(0xe220a8397b1dcdaf>>11) / (1 << 53), float64(0xe220a8397b1dcdaf>>11) / (1 << 53), float64(0x6e789e6aa1b965f4>>11) / (1 << 53),
			float64(0x6e789e6aa1b965f4>>11) / (1 << 53), float64(0x06c45d188009454f>>11) / (1 << 53)}},
	} {
		tw, _ := moved(t, src, twin.Options{Scenario: signalOf(t, "1s", tc.symbol, tc.form)}, "D")
		var got []any
		read := func(s *twin.Step) error {
			switch tc.want[0].(type) {
			case bool:
				got = append(got, twin.Get[bool](s, tc.symbol))
			case int16:
				got = append(got, twin.Get[int16](s, tc.symbol))
			case uint8:
				got = append(got, twin.Get[uint8](s, tc.symbol))
			case uint16:
				got = append(got, twin.Get[uint16](s, tc.symbol))
			case float32:
				got = append(got, twin.Get[float32](s, tc.symbol))
			case float64:
				got = append(got, twin.Get[float64](s, tc.symbol))
			case string:
				got = append(got, twin.Get[string](s, tc.symbol))
			case time.Duration:
				got = append(got, twin.Get[time.Duration](s, tc.symbol))
			}
			return nil
		}
		if _, err := tw.Every("read", time.Second, read); err != nil {
			t.Fatal(err)
		}
		advance(t, tw, time.Duration(len(tc.want)-1)*time.Second)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.form, got, tc.want)
		}
	}
}

// The values that are set once go over the start values, and a client can write them. A
// signal is set in each cycle over what a client wrote.
func TestScenarioValues(t *testing.T) {
	src := db("D", `b : Bool := TRUE; x : Bool; i : Int := 5; c : Char; wc : WChar; s : String[4]; ws : WString[4]; t : Time; tod : Time_Of_Day; d : Date;
		dt : Date_And_Time; dtl : DTL; r : Real; h : LWord; k : Int := 3;`)
	s := scenario(t, `%s{"version": 1, "values": {"D.b": false, "D.x": true, "d.i": -6, "D.c": "\u00e4", "D.wc": "\u20ac", "D.s": "\u00e4b", "D.ws": "", "D.t": "-1.5s", "D.tod": "8h", "D.d": "2026-12-31T00:00:00Z",
		"D.dt": "2026-12-31T23:59:59.999Z", "D.dtl": "2026-12-31T23:59:59.123456789Z", "D.r": 1e-3, "D.h": 18446744073709551615},
		"signals": [{"symbol": "D.k", "form": "constant", "value": 9}]}`+"\n ", "\uFEFF")
	tw, _ := moved(t, src, twin.Options{Scenario: s, CodePage: latin1}, "D")
	check := func(k int16) {
		t.Helper()
		if err := once(t, tw, func(s *twin.Step) error {
			got := []any{twin.Get[bool](s, "D.b"), twin.Get[bool](s, "D.x"), twin.Get[int16](s, "D.i"), twin.Get[byte](s, "D.c"), twin.Get[rune](s, "D.wc"), twin.Get[string](s, "D.s"), twin.Get[string](s, "D.ws"),
				twin.Get[time.Duration](s, "D.t"), twin.Get[time.Duration](s, "D.tod"), twin.Get[time.Time](s, "D.d"), twin.Get[time.Time](s, "D.dt"), twin.Get[time.Time](s, "D.dtl"), twin.Get[float32](s, "D.r"), twin.Get[uint64](s, "D.h"), twin.Get[int16](s, "D.k")}
			want := []any{false, true, int16(-6), byte(0xE4), '\u20ac', "\u00e4b", "", -1500 * time.Millisecond, 8 * time.Hour, time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
				time.Date(2026, 12, 31, 23, 59, 59, 999e6, time.UTC), time.Date(2026, 12, 31, 23, 59, 59, 123456789, time.UTC), float32(1e-3), uint64(math.MaxUint64), k}
			if !slices.Equal(got, want) {
				t.Errorf("%v\nwant\n%v", got, want)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	at := int(offsetOf(t, src, "k"))
	if b := memory(t, tw, server.AreaDB, 1, at+2); b[at+1] != 3 { // the first cycle is one of the clock
		t.Errorf("k is % x before the first Advance", b[at:])
	}
	check(9)
	if err := dial(t, tw).WriteDB(t.Context(), 1, at, []byte{0, 1}); err != nil {
		t.Fatal(err)
	}
	check(1) // the usual cycle is 100 ms
	advance(t, tw, 100*time.Millisecond-1)
	check(1)
	advance(t, tw, 1)
	check(9)
}

const twoSignals = `{"version": 1, "signals": [{"symbol": "D.i", "form": "constant", "value": 1}, {"symbol": "D.r", "form": %s}]}`

// What is wrong with the file alone is found by ParseScenario.
func TestParseScenarioErrors(t *testing.T) {
	steps := func(points string) string { return `"steps", "points": ` + points }
	form := func(s string) string { return fmt.Sprintf(twoSignals, s) }
	for src, want := range map[string]string{
		``: "line 1: EOF", `{`: "unexpected end", `[]`: "an object expected", `null`: "an object expected", `1`: "an object expected",
		`{}`: `version ""`, `{"version": 2}`: `version "2"`, `{"version": "1"}`: "a number expected", `{"version": 1.0}`: `version "1.0"`,
		`{"version": 1} 2`: "after the end", `{"version": 1}}`: "after the end", `{"version": 1}` + "\x00": "after the end",
		`{"version": 1, "version": 1}`: `"version" is there twice`, `{"version": 1, "Version": 1}`: `"Version" is not known`, `{"version": 1, "": 1}`: `"" is not known`,
		"{\n\"version\": 1,\n\"methods\": [],\n\n\"values\": {}}\n\n": `line 3: "methods" is not known`, `{"version": 1, "persistent": {}}`: "not known", `{"version": 1, "methods": []}`: "not known",
		`{"version": 1, "cycle": 5}`: "a time such as", `{"version": 1, "cycle": "5"}`: "no time", `{"version": 1, "cycle": "999us"}`: "less than 1ms", `{"version": 1, "cycle": "0s"}`: "zero",
		`{"version": 1, "cycle": "-1s"}`: "not in", `{"version": 1, "cycle": "876001h"}`: "not in", `{"version": 1, "cycle": "9999999h"}`: "no time", `{"version": 1, "cycle": "1.0000000001s"}`: "parts of a nanosecond",
		`{"version": 1, "values": []}`: "an object expected", `{"version": 1, "values": {"a": null}}`: "one value expected", `{"version": 1, "values": {"a": [1]}}`: "one value expected", `{"version": 1, "values": {"a": {}}}`: "one value expected",
		`{"version": 1, "values": {"a": 1, "a": 1}}`: "twice", `{"version": 1, "values": {"a": "\ud800"}}`: "half of a character", `{"version": 1, "values": {"a": 01}}`: "invalid", `{"version": 1, "values": {"a": 1,}}`: "invalid", `{"version": 1, "values": {"a" 1}}`: "invalid",
		`{"version": 1, "values": {"a": 1`: "unexpected end", `{"version": 1, "signals": [{"symbol": "a"`: "unexpected end", `{"version": 1, "signals": [`: "unexpected end", `{"version": 1, "signals": {}}`: "a list expected",
		`{"version": 1, "signals": [{}]}`: `without "symbol"`, `{"version": 1, "signals": [{"symbol": "a"}]}`: `the form "" is not known`, `{"version": 1, "signals": [{"symbol": 1}]}`: "a text expected", `{"version": 1, "signals": [1]}`: "an object expected",
		"{\"version\": 1, \"values\": {\"a\": \"\xff\"}}": "not UTF-8", strings.Repeat(`[`, 1<<19): "an object expected", `{"version":` + strings.Repeat(`[`, 1<<19): "one value expected",
		form(`"wave"`): `"D.r": the form "wave" is not known`, form(`true`): "a text expected", form(`"constant"`): `a constant needs "value"`, form(`"constant", "value": 1, "min": 1`): `a constant has no "min"`,
		form(`"constant", "value": null`): "one value expected", form(`"constant", "other": 1`): `"other" is not known`,
		form(`"toggle"`): `needs "every"`, form(`"toggle", "every": "0s"`): "zero", form(`"toggle", "every": "2s", "repeat": true`): `no "repeat"`,
		form(`"steps"`): `needs "points"`, form(steps(`[]`)): "without points", form(steps(`1`)): "a list expected", form(steps(`[1]`)): "an object expected",
		form(steps(`[{"at": "1s", "value": 1}]`)): "point 1", form(steps(`[{"at": "0s", "value": 1}, {"at": "0s", "value": 1}]`)): "point 2", form(steps(`[{"at": "0s", "value": 1}, {"at": "2s", "value": 1}, {"at": "1s", "value": 1}]`)): "point 3",
		form(steps(`[{"at": "0s"}]`)): `needs "at" and "value"`, form(steps(`[{"value": 1}]`)): `needs "at" and "value"`, form(steps(`[{"at": "0s", "value": 1, "x": 1}]`)): `"x" is not known`, form(steps(`[{"at": "0s", "value": 1}`)): "invalid",
		form(steps(`[{"at": "0s", "value": 1}, {"at": "1s", "value": 1}], "repeat": "1s"`)): "point 2", form(steps(`[{"at": "0s", "value": 1}], "repeat": true`)): `"repeat" of steps`, form(steps(`[{"at": "0s", "value": 1}], "repeat": "0s"`)): `"repeat" of steps`,
		form(steps(`[{"at": "0s", "value": 1}], "repeat": "876001h"`)): `"repeat" of steps`,
		form(`"ramp", "from": 1, "to": 2`):                             `needs "over"`, form(`"ramp", "from": 1, "to": 2, "over": "1s", "repeat": "2s"`): "true or false", form(`"ramp", "from": "1", "to": 2, "over": "1s"`): "a number expected",
		form(`"ramp", "from": -1e308, "to": 1e308, "over": "1s"`): "too far apart", form(`"ramp", "from": 1e309, "to": 1, "over": "1s"`): "too large", form(`"ramp", "from": -1e-400, "to": 1, "over": "1s"`): "too near to zero",
		form(`"sine", "min": 2, "max": 1, "period": "1s"`): `"min" is more than "max"`, form(`"sine", "min": 1, "max": 2, "period": "0s"`): "zero", form(`"sine", "min": -1e308, "max": 1e308, "period": "1s"`): "too far apart",
		form(`"noise", "min": 2, "max": 1, "every": "1s", "seed": 1`): `"min" is more`, form(`"noise", "min": 1, "max": 2, "every": "1s"`): `needs "seed"`, form(`"noise", "min": 1, "max": 2, "every": "1s", "seed": -1`): `"seed" is a whole number`,
		form(`"noise", "min": 1, "max": 2, "every": "1s", "seed": 18446744073709551616`): `"seed" is a whole number`, form(`"noise", "min": 1, "max": 2, "every": "1s", "seed": "1"`): "a number expected",
		form(`"counter", "from": 1, "to": 2, "step": 0, "every": "1s"`): `"step" does not lead`, form(`"counter", "from": 1, "to": 1, "step": 0, "every": "1s"`): `"step" does not lead`, form(`"counter", "from": 1, "to": 2, "step": -1, "every": "1s"`): `"step" does not lead`,
		form(`"counter", "from": 0, "to": 9007199254740992, "step": 1, "every": "1s"`): `"step" does not lead`, form(`"counter", "from": -1e308, "to": 1e308, "step": 1, "every": "1s"`): `"step" does not lead`,
		form(`"counter", "from": -1e308, "to": 1e308, "step": 1e308, "every": "1s"`): "too far apart", form(`"counter", "from": 2, "to": 1, "step": 0.1, "every": "1s"`): `"step" does not lead`,
		form(`"counter", "from": 0, "to": 1` + strings.Repeat("1", 1000) + `e-1000, "step": 1, "every": "1s"`): "more than 1000 digits",
	} {
		s, err := twin.ParseScenario([]byte(src), twin.ScenarioLimits{})
		if want == "unexpected end" && err != nil && strings.HasSuffix(err.Error(), "EOF") {
			want = "EOF" // the words of encoding/json, which are others in Go 1.26 than in 1.27
		}
		if s != nil || !errors.Is(err, twin.ErrScenario) || !strings.Contains(err.Error(), want) || len(err.Error()) > 400 {
			t.Errorf("%.200s: %.400v, want %s", src, err, want)
		}
	}
	for _, ok := range []string{
		`{"version": 1}`, `{"signals": [], "version": 1, "values": {}}`, form(`"noise", "min": 1, "max": 1, "every": "1ns", "seed": 18446744073709551615`), form(`"ramp", "from": 0e-999, "to": -0.0, "over": "1ns"`),
		form(`"counter", "from": 0, "to": 9007199254740991, "step": 1, "every": "1s"`), form(`"counter", "from": -0e999999999999, "to": -1` + strings.Repeat("1", 999) + `000e-1002, "step": -0.0` + strings.Repeat("0", 2000) + `1e2001, "every": "1s"`), form(steps(`[{"at": "0s", "value": 1}, {"at": "1s", "value": 1}], "repeat": "1000000001ns"`)), form(steps(`[{"at": "0s", "value": 1}, {"at": "1.000000001s", "value": 1}], "repeat": "876000h"`)), `{"version": 1, "cycle": "1ms"}`, `{"version": 1, "cycle": "876000h"}`,
	} {
		if _, err := twin.ParseScenario([]byte(ok), twin.ScenarioLimits{}); err != nil {
			t.Errorf("%.200s: %v", ok, err)
		}
	}
}

// What does not fit the project is found by New, and there is no twin.
func TestScenarioDoesNotFit(t *testing.T) {
	src := db("D", `b : Bool; i : Int; u : USInt; r : Real; lr : LReal; li : LInt; ul : ULInt; s : String[4]; c : Char; w : WChar; t : Time; s5 : S5Time; d : Date; dt : Date_And_Time; a : Array[0..1] of Int; tm : IEC_COUNTER; LayoutMarker : Array[0..4] of DWord;`)
	p, m := read(t, src), numbered(project.FamilyS71500, "D")
	for name, tc := range map[string]struct {
		src, want string
	}{
		"no such name":        {`"values": {"D.x": 1}`, "values: twin: value: "},
		"no such symbol":      {`"signals": [{"symbol": "D.x", "form": "constant", "value": 1}]`, "signal 1: twin: value: "},
		"the marker":          {`"values": {"D.LayoutMarker[0]": 1}`, "layout marker"},
		"the marker, always":  {`"signals": [{"symbol": "D.LayoutMarker[0]", "form": "constant", "value": 1}]`, "layout marker"},
		"twice":               {`"values": {"D.i": 1, "d.I": 1}`, "for the same place"},
		"two signals":         {`"signals": [{"symbol": "D.i", "form": "constant", "value": 1}, {"symbol": "\"D\".i", "form": "constant", "value": 1}]`, "signal 2: \"\\\"D\\\".i\": there is one before it"},
		"an array":            {`"values": {"D.a": 1}`, ""},
		"a system type":       {`"values": {"D.tm": 1}`, ""},
		"a number for a Bool": {`"values": {"D.b": 1}`, "a Bool is true or false, and not 1"},
		"a Bool for an Int":   {`"values": {"D.i": true}`, "a Int is a number"},
		"a text for an Int":   {`"values": {"D.i": "1"}`, "is a number"},
		"a fraction":          {`"values": {"D.i": 1.5}`, "1.5 is no whole number that a Int has"},
		"a whole fraction":    {`"values": {"D.i": 1.0}`, "no whole number"},
		"above the range":     {`"values": {"D.i": 32768}`, "no whole number"},
		"below the range":     {`"values": {"D.u": -1}`, "no whole number"},
		"far above":           {`"values": {"D.ul": 18446744073709551616}`, "no whole number"},
		"too large a Real":    {`"values": {"D.r": 1e39}`, ""},
		"no such Real":        {`"values": {"D.r": 16777217}`, "16777217 is no number that a Real has"},
		"no such LReal":       {`"signals": [{"symbol": "D.lr", "form": "steps", "points": [{"at": "0s", "value": -9007199254740993}]}]`, "is no number that a LReal has"},
		"a long Real":         {`"values": {"D.r": 1` + strings.Repeat("0", 400) + `}`, ""},
		"too small a Real":    {`"values": {"D.r": 1e-60}`, ""},
		"a long text":         {`"values": {"D.s": "abcde"}`, ""},
		"no code page":        {`"values": {"D.s": "\u00e4"}`, "Options.CodePage"},
		"a number for a text": {`"values": {"D.s": 1}`, "a String is a text, and not 1"},
		"two characters":      {`"values": {"D.c": "ab"}`, "one character"},
		"no character":        {`"values": {"D.w": ""}`, "one character"},
		"a wide character":    {`"values": {"D.w": "\ud83d\ude00"}`, ""},
		"a Char not in page":  {`"values": {"D.c": "\u00e4"}`, "Options.CodePage"},
		"a number for a Time": {`"values": {"D.t": 5}`, "a time such as"},
		"no Time":             {`"values": {"D.t": "5"}`, "no time such as"},
		"half a millisecond":  {`"values": {"D.t": "1.0005s"}`, ""},
		"a long S5Time":       {`"values": {"D.s5": "9991s"}`, ""},
		"a number for a date": {`"values": {"D.dt": 5}`, "2026-01-31T08:00:00Z"},
		"a time zone":         {`"values": {"D.dt": "2026-01-01T00:00:00+01:00"}`, "no time such as"},
		"no such day":         {`"values": {"D.dt": "2026-02-30T00:00:00Z"}`, "no time such as"},
		"a small fraction":    {`"values": {"D.dt": "2026-02-28T00:00:00.0000000001Z"}`, "parts of a nanosecond"},
		"a date with a clock": {`"values": {"D.d": "2026-02-28T01:00:00Z"}`, ""},
		"a bad point":         {`"signals": [{"symbol": "D.i", "form": "steps", "points": [{"at": "0s", "value": 1}, {"at": "1s", "value": 32768}]}]`, "point 2"},
		"a toggle of an Int":  {`"signals": [{"symbol": "D.i", "form": "toggle", "every": "1s"}]`, "a toggle is for a Bool"},
		"a ramp of a Bool":    {`"signals": [{"symbol": "D.b", "form": "ramp", "from": 0, "to": 1, "over": "1s"}]`, "a ramp is for numbers"},
		"a ramp of a Char":    {`"signals": [{"symbol": "D.c", "form": "ramp", "from": 0, "to": 1, "over": "1s"}]`, "a ramp is for numbers"},
		"a ramp of a WChar":   {`"signals": [{"symbol": "D.w", "form": "ramp", "from": 0, "to": 1, "over": "1s"}]`, "a ramp is for numbers"},
		"a ramp of a Time":    {`"signals": [{"symbol": "D.t", "form": "ramp", "from": 0, "to": 1, "over": "1s"}]`, "a ramp is for numbers"},
		"a ramp of a date":    {`"signals": [{"symbol": "D.dt", "form": "ramp", "from": 0, "to": 1, "over": "1s"}]`, "a ramp is for numbers"},
		"a sine too high":     {`"signals": [{"symbol": "D.i", "form": "sine", "min": 0, "max": 32767.5, "period": "1s"}]`, "32768 is no whole number"},
		"a sine too low":      {`"signals": [{"symbol": "D.u", "form": "sine", "min": -0.6, "max": 5, "period": "1s"}]`, "-1 is no whole number"},
		"noise of a Real":     {`"signals": [{"symbol": "D.r", "form": "noise", "min": 0, "max": 1e39, "every": "1s", "seed": 1}]`, ""},
		"2^53":                {`"signals": [{"symbol": "D.li", "form": "ramp", "from": 0, "to": 9007199254740992, "over": "1s"}]`, "2^53"},
		"-2^53":               {`"signals": [{"symbol": "D.li", "form": "ramp", "from": 0, "to": -9007199254740992, "over": "1s"}]`, "2^53"},
	} {
		s := scenario(t, `{"version": 1, %s}`, tc.src)
		tw, err := twin.New(p, m, twin.Options{Scenario: s, ZeroUnknown: true})
		if tw != nil || !errors.Is(err, twin.ErrScenario) || !strings.Contains(err.Error(), tc.want) || len(err.Error()) > 400 {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, src := range []string{
		`"signals": [{"symbol": "D.i", "form": "sine", "min": -32768.4, "max": 32767.4, "period": "7ms"}]`, `"signals": [{"symbol": "D.u", "form": "noise", "min": -0.4, "max": 255.4, "every": "1ms", "seed": 1}]`,
		`"signals": [{"symbol": "D.li", "form": "ramp", "from": -9007199254740991, "to": 9007199254740991, "over": "1s", "repeat": true}]`, `"signals": [{"symbol": "D.ul", "form": "counter", "from": 0, "to": 9007199254740991, "step": 1, "every": "1ns"}]`,
		`"signals": [{"symbol": "D.lr", "form": "sine", "min": -8e307, "max": 8e307, "period": "9ms"}]`, `"signals": [{"symbol": "D.r", "form": "noise", "min": -3.4e38, "max": 3.4e38, "every": "1ms", "seed": 7}]`,
	} {
		tw := must(t, p, m, twin.Options{Scenario: scenario(t, `{"version": 1, "cycle": "1ms", %s}`, src), Simulated: true, ZeroUnknown: true})
		advance(t, tw, 5*time.Second)
	}
}

// -0.5 is rounded to -0, which has to be a 0.
func TestScenarioMinusZero(t *testing.T) {
	tw, _ := moved(t, db("D", "u : USInt := 5;"), twin.Options{Scenario: signalOf(t, "1s", "D.u", `"ramp", "from": -0.4, "to": -0.1, "over": "1s"`)}, "D")
	advance(t, tw, time.Second)
	if b := memory(t, tw, server.AreaDB, 1, 1); b[0] != 0 {
		t.Errorf("% x", b)
	}
}

// Each limit, at it and one over.
func TestScenarioLimits(t *testing.T) {
	src := `{"version": 1, "values": {"D.a": 1, "D.b": 1}, "signals": [{"symbol": "D.a", "form": "constant", "value": 1}, {"symbol": "D.b", "form": "steps", "points": [{"at": "0s", "value": 1}, {"at": "1s", "value": 1}]}, {"symbol": "D.c", "form": "steps", "points": [{"at": "0s", "value": 1}]}]}`
	at := twin.ScenarioLimits{Size: len(src), Values: 2, Signals: 3, Points: 3}
	s, err := twin.ParseScenario([]byte(src), at)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*twin.ScenarioLimits){
		"Size": func(l *twin.ScenarioLimits) { l.Size-- }, "Values": func(l *twin.ScenarioLimits) { l.Values-- }, "Signals": func(l *twin.ScenarioLimits) { l.Signals-- }, "Points": func(l *twin.ScenarioLimits) { l.Points-- },
	} {
		l := at
		change(&l)
		if s, err := twin.ParseScenario([]byte(src), l); s != nil || !errors.Is(err, twin.ErrLimit) || !strings.Contains(err.Error(), "ScenarioLimits."+name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	p, m := read(t, db("D", "a : Int; b : Int; c : Int;")), numbered(project.FamilyS71500, "D")
	// Two values, a constant and three points of 2 bytes, and two signals in a cycle.
	fits := twin.Limits{Values: 3, ScenarioBytes: 12, Tasks: 1, Steps: 3}
	tw := must(t, p, m, twin.Options{Scenario: s, Limits: fits, Simulated: true})
	advance(t, tw, 0)
	if err := tw.Advance(t.Context(), 100*time.Millisecond); err != nil {
		t.Error(err)
	}
	if err := tw.Advance(t.Context(), 200*time.Millisecond); !errors.Is(err, twin.ErrLimit) {
		t.Error(err)
	}
	if _, err := tw.Every("a", time.Second, func(*twin.Step) error { return nil }); !errors.Is(err, twin.ErrLimit) {
		t.Errorf("a scenario is one of the tasks: %v", err)
	}
	for name, l := range map[string]twin.Limits{"Values": {Values: 2}, "ScenarioBytes": {ScenarioBytes: 11}} {
		if tw, err := twin.New(p, m, twin.Options{Scenario: s, Limits: l}); tw != nil || !errors.Is(err, twin.ErrLimit) || !strings.Contains(err.Error(), "Limits."+name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A small file that asks for much is refused before it has taken much, in New too: 50,000
// points of a WString with 16,382 characters would be 1.6 GB.
func TestScenarioBudget(t *testing.T) {
	p, m := read(t, db("D", "s : WString[16382];")), numbered(project.FamilyS71500, "D")
	var b strings.Builder
	b.WriteString(`{"version":1,"signals":[{"symbol":"D.s","form":"steps","points":[{"at":"0s","value":""}`)
	n := 1
	for ; b.Len() < 1<<20-60; n++ {
		fmt.Fprintf(&b, `,{"at":"%dns","value":""}`, n)
	}
	b.WriteString(`]}]}`)
	src := []byte(b.String())
	if n < 30_000 {
		t.Fatalf("%d points", n)
	}
	used := func(fn func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		fn()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	var s *twin.Scenario
	var err error
	if n := used(func() { s, err = twin.ParseScenario(src, twin.ScenarioLimits{}) }); err != nil || n > 64<<20 {
		t.Errorf("ParseScenario takes %d MiB, %v", n>>20, err)
	}
	if n := used(func() { _, err = twin.New(p, m, twin.Options{Scenario: s}) }); !errors.Is(err, twin.ErrLimit) || n > 80<<20 {
		t.Errorf("New takes %d MiB, %v", n>>20, err)
	}
	deep := bytes.Repeat([]byte(`{"values":`), 100_000)
	if n := used(func() { _, err = twin.ParseScenario(deep, twin.ScenarioLimits{}) }); err == nil || n > 1<<20 {
		t.Errorf("a deep file takes %d KiB, %v", n>>10, err)
	}
}

// everyForm has each form for LReal and for Int, a task that fails, one that a client and a
// step both set, and much that is due at one moment.
const everyForm = `{"version": 1, "cycle": "7ms", "values": {"D.z": 5}, "signals": [
	{"symbol": "D.a", "form": "sine", "min": -3.7, "max": 60.1, "period": "3.3s"},
	{"symbol": "D.b", "form": "noise", "min": -1.1, "max": 1e6, "every": "13ms", "seed": 18446744073709551615},
	{"symbol": "D.c", "form": "ramp", "from": 10.1, "to": -7.3, "over": "1.7s", "repeat": true},
	{"symbol": "D.d", "form": "ramp", "from": 1e-3, "to": 1e9, "over": "1.7s"},
	{"symbol": "D.e", "form": "counter", "from": 0.1, "to": 3.05, "step": 0.1, "every": "20ms"},
	{"symbol": "D.f", "form": "steps", "points": [{"at": "0s", "value": 1.5}, {"at": "0.4s", "value": -2}, {"at": "900ms", "value": 1e300}], "repeat": "1.1s"},
	{"symbol": "D.g", "form": "sine", "min": -100, "max": 100, "period": "1s"},
	{"symbol": "D.h", "form": "noise", "min": 0, "max": 9, "every": "7ms", "seed": 3},
	{"symbol": "D.i", "form": "counter", "from": 100, "to": -100, "step": -7, "every": "15ms"},
	{"symbol": "D.t", "form": "toggle", "every": "14ms"}]}`

// 100 runs have the same bytes after each move of the clock, and the same events with the
// same numbers. The digest is also the same on arm64, amd64 and 386. The moves are of random
// lengths in half of the runs, which changes nothing.
func TestScenarioIsDeterministic(t *testing.T) {
	src := db("D", "a : LReal; b : LReal; c : LReal; d : LReal; e : LReal; f : LReal; g : Int; h : Int; i : Int; t : Bool; x : LReal; y : Int; z : Int;")
	p, m := read(t, src), numbered(project.FamilyS71500, "D")
	s := scenario(t, everyForm)
	run := func(n int) string {
		got := &events{}
		tw := must(t, p, m, twin.Options{Scenario: s, Simulated: true, Events: got.add})
		sum := sha256.New()
		task := func(name string, period time.Duration, fn func(*twin.Step) error) *twin.Task {
			k, err := tw.Every(name, period, fn)
			if err != nil {
				t.Fatal(err)
			}
			return k
		}
		task("filter", 7*time.Millisecond, func(s *twin.Step) error {
			x := twin.Get[float64](s, "D.x")
			twin.Set(s, "D.x", x+float64((twin.Get[float64](s, "D.b")-x)/8))
			return nil
		})
		fails := task("fails", 14*time.Millisecond, func(s *twin.Step) error {
			twin.Set(s, "D.y", twin.Get[int16](s, "D.y")+twin.Get[int16](s, "D.h"))
			switch s.Count() % 5 {
			case 2:
				return fmt.Errorf("at %d", twin.Get[int16](s, "D.i"))
			case 4:
				panic("at " + s.Time().String())
			}
			return nil
		})
		task("mends", 35*time.Millisecond, func(s *twin.Step) error { return fails.Start() })
		task("sees", 7*time.Millisecond, func(s *twin.Step) error {
			b, err := tw.Server().Read(server.AreaDB, 1, 0, 70)
			if err != nil {
				return err
			}
			_ = binary.Write(sum, binary.BigEndian, s.Time())
			sum.Write(b)
			return nil
		})
		for at, move := 0, n%2*3; at < 1000; move = move*7%11 + 1 {
			if n%2 == 0 {
				move = 1000
			}
			_ = tw.Advance(t.Context(), time.Duration(min(move, 1000-at))*time.Millisecond)
			at += move
		}
		if err := tw.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(got.all) < 10 {
			t.Fatalf("%d events", len(got.all))
		}
		sum.Write([]byte(got.String()))
		return fmt.Sprintf("%x", sum.Sum(nil)[:8])
	}
	for n := range 100 {
		if got := run(n); got != "a518ab475b0f809b" {
			t.Fatalf("run %d: %s", n, got)
		}
	}
}

// A short file can have a number whose exponent asks for a lot of work, and strconv reads only
// the first digits of a long exponent. So a number that is far from every float64 is refused
// before anything is worked out with it, wherever it is.
func TestNumbersFarFromAFloat64(t *testing.T) {
	small, large := "0."+strings.Repeat("0", 9999)+"1", "1"+strings.Repeat("0", 9999)
	far := []string{small + "e100000000", small + "e+99999999999999999999999", "-" + small + "e9223372036854775807", large + "e-100000000", large + "e-99999999999999999999999", large + "e-9223372036854775808",
		"1e401", "1e-401", "1e309", "1e-400", "1e2147483648", "1e-2147483649", "1e99999999999999999999999", small, large, strings.Repeat("9", 1<<19)}
	fields := []string{`"counter", "from": %s, "to": 1, "step": 1, "every": "1s"`, `"counter", "from": 0, "to": %s, "step": 1, "every": "1s"`, `"counter", "from": 0, "to": 1, "step": %s, "every": "1s"`,
		`"ramp", "from": 0, "to": %s, "over": "1s"`, `"sine", "min": 0, "max": %s, "period": "1s"`, `"noise", "min": %s, "max": 1, "every": "1s", "seed": 1`}
	var before, after runtime.MemStats
	for _, number := range far {
		for _, field := range fields {
			src := fmt.Appendf(nil, `{"version": 1, "signals": [{"symbol": "D.r", "form": %s}]}`, fmt.Sprintf(field, number))
			runtime.ReadMemStats(&before)
			_, err := twin.ParseScenario(src, twin.ScenarioLimits{})
			runtime.ReadMemStats(&after)
			if !errors.Is(err, twin.ErrScenario) || !strings.Contains(err.Error(), "too large, or too near to zero") || len(err.Error()) > 300 {
				t.Errorf("%.40s of %d characters in %.20s: %.300v", number, len(number), field, err)
			}
			if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20+20*uint64(len(src)) {
				t.Errorf("%.40s in %.20s takes %d KiB for %d", number, field, n>>10, len(src)>>10)
			}
		}
		s := scenario(t, `{"version": 1, "values": {"D.r": %s}}`, number)
		if tw, err := twin.New(read(t, db("D", "r : LReal;")), numbered(project.FamilyS71500, "D"), twin.Options{Scenario: s}); tw != nil || !errors.Is(err, twin.ErrScenario) {
			t.Errorf("%.40s as a value: %.300v", number, err)
		}
	}
	// These are written in the same way, and are 1, 0 and -0.
	for number, want := range map[string]float64{small + "e10000": 1, large + "e-9999": 1, "1" + strings.Repeat("0", 100_000) + "e-100000": 1, "0e999999999": 0, "0.000e-99999999999999999999999": 0, "-0.0e+99999999999999999999": math.Copysign(0, -1)} {
		for _, src := range []string{`"signals": [{"symbol": "D.r", "form": "counter", "from": %s, "to": %[1]s, "step": 1, "every": "1s"}]`, `"values": {"D.r": %s}`} {
			tw, _ := moved(t, db("D", "r : LReal;"), twin.Options{Scenario: scenario(t, `{"version": 1, `+src+`}`, number)}, "D")
			advance(t, tw, 0)
			if got := math.Float64frombits(binary.BigEndian.Uint64(memory(t, tw, server.AreaDB, 1, 8))); got != want || math.Signbit(got) != math.Signbit(want) {
				t.Errorf("%.40s: %v, want %v", number, got, want)
			}
		}
	}
}

func FuzzParseScenario(f *testing.F) {
	f.Add([]byte(everyForm))
	for _, number := range []string{"0." + strings.Repeat("0", 9999) + "1e100000000", "1" + strings.Repeat("0", 9999) + "e-100000000", "0e999999999", "1e99999999999999999999", "-0"} {
		f.Add(fmt.Appendf(nil, `{"version": 1, "values": {"D.a": %s}, "signals": [{"symbol": "D.a", "form": "counter", "from": 0, "to": %[1]s, "step": 1, "every": "1s"}, {"symbol": "D.b", "form": "counter", "from": %[1]s, "to": 1, "step": %[1]s, "every": "1s"}]}`, number))
	}
	f.Add([]byte(`{"version": 1, "values": {"D.t": "1.5s", "D.s": "x", "D.d": "2026-01-31T08:00:00Z"}}`))
	f.Add([]byte(`{"version": 1, "faults": [{"name": "a", "kind": "refuse", "code": "0x03", "symbols": ["D.a", "D"], "operations": ["read"], "from": "1s", "until": "2s"}, {"name": "b", "kind": "delay", "delay": "1s", "areas": ["M", "DB"], "after": 1, "times": 2}, {"name": "c", "kind": "restart", "from": "1h"}, {"name": "d", "kind": "stop", "from": "1s"}, {"name": "e", "kind": "unreachable", "until": "1s"}]}`))
	p, m := read(f, db("D", "a : LReal; b : Real; c : Int; d : Date_And_Time; e : USInt; f : LInt; g : Int; h : Word; i : ULInt; t : Time; s : String[4]; z : Bool;")), numbered(project.FamilyS71500, "D")
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := twin.ParseScenario(b, twin.ScenarioLimits{})
		if err != nil {
			if !errors.Is(err, twin.ErrScenario) && !errors.Is(err, twin.ErrLimit) {
				t.Error(err)
			}
			return
		}
		tw, err := twin.New(p, m, twin.Options{Scenario: s, Simulated: true, CPUState: true, Limits: twin.Limits{Steps: 200_000}})
		if err != nil {
			if !errors.Is(err, twin.ErrScenario) && !errors.Is(err, twin.ErrLimit) {
				t.Error(err)
			}
			return
		}
		defer shut(t, tw)
		for _, d := range []time.Duration{0, time.Second, 3 * time.Hour, 80 * 365 * 24 * time.Hour} {
			if err := tw.Advance(t.Context(), d); err != nil && !errors.Is(err, twin.ErrLimit) {
				t.Error(err)
			}
		}
		// Every number is one: no NaN and no infinity.
		if err := tw.Advance(t.Context(), 0); err != nil {
			t.Error(err)
		}
		at := must2(tw.Server().Read(server.AreaDB, 1, 0, 12))
		if x, y := math.Float64frombits(binary.BigEndian.Uint64(at)), math.Float32frombits(binary.BigEndian.Uint32(at[8:])); math.IsNaN(x-x) || math.IsNaN(float64(y-y)) {
			t.Errorf("%v, %v", x, y)
		}
	})
}

func must2[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A counter reaches "to" when the decimal numbers of the file lead there, though their
// float64 do not: 0.3 / 0.1 is less than 3 and 3 * 0.1 is more than 0.3. It stops before
// when they do not.
func TestCounterReachesItsEnd(t *testing.T) {
	src := db("D", "l : LReal; r : Real;")
	for _, tc := range []struct {
		from, to, step string
		steps          int
		last           float64
	}{
		{"0", "0.3", "0.1", 3, 0.3}, {"0", "0.7", "0.1", 7, 0.7}, {"0", "0.6", "0.2", 3, 0.6}, {"0", "2.4", "0.8", 3, 2.4}, {"1", "1.3", "0.1", 3, 1.3}, {"0", "1", "0.1", 10, 1}, {"0", "0.9", "0.3", 3, 0.9},
		{"0.3", "0", "-0.1", 3, 0}, {"-0.1", "0.2", "1E-1", 3, 0.2}, {"0", "3e-1", "10e-2", 3, 0.3}, {"0.00", "0.30", "0.1000", 3, 0.3}, {"0", "300", "1e+2", 3, 300}, {"0", "1e-30", "2.5e-31", 4, 1e-30},
		{"0", "0.3", "0.2", 1, 0.2}, {"0", "0.29999999999999999999", "0.1", 2, 0.2}, {"0", "1", "0.3", 3, 0.8999999999999999}, {"5", "5", "1", 0, 5}, {"5", "5.5", "1", 0, 5},
		{"0", "0.30000000000000000001", "0.1", 3, 0.3}, // it ends before, by less than the sum is beyond
	} {
		form := fmt.Sprintf(`"form": "counter", "from": %s, "to": %s, "step": %s, "every": "1s"`, tc.from, tc.to, tc.step)
		tw, _ := moved(t, src, twin.Options{Scenario: scenario(t, `{"version": 1, "cycle": "1s", "signals": [{"symbol": "D.l", %s}, {"symbol": "D.r", %[1]s}]}`, form)}, "D")
		var got []float64
		var last float32
		if _, err := tw.Every("read", time.Second, func(s *twin.Step) error {
			if got = append(got, twin.Get[float64](s, "D.l")); len(got) == tc.steps+1 {
				last = twin.Get[float32](s, "D.r")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		advance(t, tw, time.Duration(tc.steps+1)*time.Second)
		first, _ := strconv.ParseFloat(tc.from, 64)
		if got[tc.steps] != tc.last || last != float32(tc.last) || got[tc.steps+1] != first || tc.steps > 0 && got[1] == first {
			t.Errorf("%s: %v and %v, want %v after %d steps", form, got, last, tc.last, tc.steps)
		}
	}
}

// The sum for a value of a wave can be beyond its ends. The value is not.
func TestWavesStayBetweenTheirEnds(t *testing.T) {
	tw, _ := moved(t, db("D", "low : LReal; high : LReal;"), twin.Options{Scenario: scenario(t, `{"version": 1, "cycle": "1s", "signals": [
		{"symbol": "D.low", "form": "sine", "min": 26, "max": 40.1, "period": "4s"}, {"symbol": "D.high", "form": "sine", "min": 15.2, "max": 55.6, "period": "4s"}]}`)}, "D")
	// The sum is 25.999999999999996 at 3 s, and 55.60000000000001 at 1 s.
	for at, name := range map[time.Duration]string{time.Second: "D.high", 3 * time.Second: "D.low"} {
		advance(t, tw, (at-tw.Now()+4*time.Second)%(4*time.Second))
		if err := tw.Do(t.Context(), func(s *twin.Step) error {
			if got := twin.Get[float64](s, name); got != map[string]float64{"D.high": 55.6, "D.low": 26}[name] {
				t.Errorf("%s: %v", name, got)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
}

// A number without a point or an exponent is exactly that one. Others are the nearest one.
func TestNumbersOfAReal(t *testing.T) {
	src := db("D", "r : Real; l : LReal;")
	for text, want := range map[string]float64{
		"16777216": 16777216, "-16777218": -16777218, "1267650600228229401496703205376": 1 << 100, "-0": math.Copysign(0, -1),
		"16777217.0": 16777216, "1.6777217e7": 16777216, "0.1": float64(float32(0.1)),
	} {
		tw, _ := moved(t, src, twin.Options{Scenario: scenario(t, `{"version": 1, "values": {"D.r": %s}}`, text)}, "D")
		if got := float64(math.Float32frombits(binary.BigEndian.Uint32(memory(t, tw, server.AreaDB, 1, 4)))); got != want || math.Signbit(got) != math.Signbit(want) {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
	tw, _ := moved(t, src, twin.Options{Scenario: scenario(t, `{"version": 1, "values": {"D.l": 9007199254740992}}`)}, "D")
	if got := math.Float64frombits(binary.BigEndian.Uint64(memory(t, tw, server.AreaDB, 1, 12)[4:])); got != 1<<53 {
		t.Error(got)
	}
}

// Two names can have bytes or bits in common that are not all of both, as %MB0 and %M0.1.
// That is allowed. The later one goes over the earlier: signals and values in the order of
// the file, then the steps, and in a step the order of its calls of Set.
func TestTagsThatOverlap(t *testing.T) {
	p := tags(t, [3]string{"whole", "Byte", "%MB0"}, [3]string{"bit", "Bool", "%M0.1"})
	whole, bit := `{"symbol": "whole", "form": "constant", "value": %d}`, `{"symbol": "bit", "form": "constant", "value": %v}`
	for _, tc := range []struct {
		signals string
		want    byte
	}{
		{fmt.Sprintf(whole+","+bit, 0, true), 0x02}, {fmt.Sprintf(bit+","+whole, true, 0), 0x00},
		{fmt.Sprintf(whole+","+bit, 0xFF, false), 0xFD}, {fmt.Sprintf(bit+","+whole, false, 0xFF), 0xFF},
	} {
		tw := must(t, p, nil, twin.Options{Simulated: true, Scenario: scenario(t, `{"version": 1, "signals": [%s]}`, tc.signals)})
		advance(t, tw, 0)
		if b := memory(t, tw, server.AreaMerkers, 0, 1); b[0] != tc.want {
			t.Errorf("%s: %#x, want %#x", tc.signals, b[0], tc.want)
		}
	}
	for src, want := range map[string]byte{`"whole": 0, "bit": true`: 0x02, `"bit": true, "whole": 0`: 0x00} {
		tw := must(t, p, nil, twin.Options{Simulated: true, Scenario: scenario(t, `{"version": 1, "values": {%s}}`, src)})
		if b := memory(t, tw, server.AreaMerkers, 0, 1); b[0] != want {
			t.Errorf("%s: %#x, want %#x", src, b[0], want)
		}
		for _, first := range []string{"whole", "bit"} {
			if err := tw.Do(t.Context(), func(s *twin.Step) error {
				if first == "bit" {
					twin.Set(s, "bit", true)
				}
				twin.Set(s, "whole", byte(0))
				if first == "whole" {
					twin.Set(s, "bit", true)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if b := memory(t, tw, server.AreaMerkers, 0, 1); b[0] != map[string]byte{"whole": 0x02, "bit": 0x00}[first] {
				t.Errorf("%s first: %#x", first, b[0])
			}
		}
	}
}
