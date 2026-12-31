// SPDX-License-Identifier: MIT

package twin

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/otfabric/go-s7comm/internal/startval"
	"github.com/otfabric/go-s7comm/server"
)

// DefaultCycle is how often a scenario sets its signals when it does not say so.
const DefaultCycle = 100 * time.Millisecond

// scenarioTask is the name of the signals among the tasks.
const scenarioTask = "scenario"

// Scenario is what the values of a twin do over time, from a JSON file:
//
//	{
//	  "version": 1,
//	  "cycle": "100ms",
//	  "values": {"Press.Name": "Press 1", "Press.Limits.High": 80},
//	  "signals": [
//	    {"symbol": "Press.Temperature", "form": "sine", "min": 20, "max": 60, "period": "30s"},
//	    {"symbol": "Press.Parts", "form": "counter", "from": 0, "to": 9999, "step": 1, "every": "2s"},
//	    {"symbol": "Press.State", "form": "steps", "points": [{"at": "0s", "value": 1}, {"at": "5s", "value": 3}], "repeat": "60s"}
//	  ]
//	}
//
// A name is one of a value in a data block, or of a PLC tag, as for [Get]. "values" are set
// over the start values of the project, by [New], a simulated restart and another project: they
// are start values too. A signal is set in every cycle, the
// first at the time zero, also when a client wrote the value. All signals are set at one
// moment. The value of a signal depends on the time, [Twin.Now], and on nothing else:
//
//	constant  "value"
//	steps     "points" with "at" and "value", the first at 0s; "repeat" begins again after that time
//	ramp      from "from" to "to" within "over", and stays there or, with "repeat": true, begins again
//	sine      between "min" and "max" with "period", from the middle upwards
//	toggle    FALSE and TRUE in turn, each for "every"
//	counter   "from", and "step" more after each "every", as far as "to", and again
//	noise     between "min" and "max", another one after each "every", from "seed"
//
// A ramp, a sine, a counter and noise are for numbers, and are rounded for a type with whole
// ones; those have at most 53 bits here. Both ends are checked by [New], and no value is
// beyond them. A counter reaches "to" when the steps lead there as the file has the numbers,
// in decimal: from 0 to 0.3 by 0.1 has 0.3. Otherwise it ends before.
//
// A value is true or false for a Bool; a number for a number, a whole one for an integer or a
// bit string. A Real and an LReal have the nearest value to a number with a point or an
// exponent, and one without has to be exact: 16777217 is no Real. It is a text for a String,
// WString, Char or WChar; a text such as "1.5s" for a time or a time of day; and one such as
// "2026-01-31T08:00:00Z" for a date. Z stands for the clock of the controller, which has no
// time zone.
//
// Things that go wrong are in "faults", in the words of [Fault]:
//
//	"faults": [
//	  {"name": "not now", "kind": "refuse", "code": "0x03", "symbols": ["Press.Limits"], "operations": ["write"], "from": "20s", "until": "30s"},
//	  {"name": "slow", "kind": "delay", "delay": "2s", "areas": ["DB"], "after": 10, "times": 1},
//	  {"name": "power", "kind": "restart", "from": "5m"}
//	]
//
// The kinds are refuse, delay, silence, lose answer, disconnect, cut answer, unreachable, stop and
// restart. Another project is not one of them: [Twin.SetFault] has that. The areas are DB, I,
// Q, M, T and C, and the operations read, write and other.
//
// The format is that of go-ads where the thing is the same. A name in the file that is not
// known here is an error, and so are the parts of that format that are for ADS.
type Scenario struct {
	cycle   time.Duration
	values  []given
	signals []signal
	faults  []Fault
}

// ScenarioLimits bound what [ParseScenario] reads. A field that is not positive is the
// default. The levels of a scenario have no limit to set: the format has four, and what is
// deeper is an error where it begins.
type ScenarioLimits struct {
	Size    int // of the file in bytes; 1 MiB
	Values  int // in "values"; 10,000
	Signals int // 10,000
	Points  int // of all signals together; 50,000
	Faults  int // 1000
	Names   int // in "symbols", "areas" and "operations" of all faults together; 1000
}

// given is a name with its value: a bool, a json.Number or a text.
type given struct {
	name  string
	value any
}

type signal struct {
	symbol, form string
	value        any
	points       []point
	repeat       time.Duration
	every        time.Duration
	// wave gives a number between low and high.
	wave      func(time.Duration) float64
	low, high float64
}

type point struct {
	at    time.Duration
	value any
}

// ParseScenario reads a scenario. A name in the format that is not known, one that is there
// twice, a form without one of its parts, and numbers that do not fit each other are errors
// that match [ErrScenario]. Whether the scenario fits a project is checked by [New]. More than
// the limits allow is an [ErrLimit].
func ParseScenario(b []byte, l ScenarioLimits) (*Scenario, error) {
	for _, f := range []struct {
		field *int
		usual int
	}{{&l.Size, 1 << 20}, {&l.Values, 10_000}, {&l.Signals, 10_000}, {&l.Points, 50_000}, {&l.Faults, 1000}, {&l.Names, 1000}} {
		if *f.field <= 0 {
			*f.field = f.usual
		}
	}
	if len(b) > l.Size {
		return nil, fmt.Errorf("%w: a scenario of more than the %d bytes of ScenarioLimits.Size", ErrLimit, l.Size)
	}
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("%w: it is not UTF-8", ErrScenario)
	}
	r := &reader{data: bytes.TrimPrefix(b, []byte("\uFEFF")), limits: l}
	r.dec = json.NewDecoder(bytes.NewReader(r.data))
	r.dec.UseNumber()
	s, err := r.scenario()
	if err == nil {
		if _, end := r.dec.Token(); !errors.Is(end, io.EOF) {
			err = errors.New("there is something after the end")
		}
	}
	if errors.Is(err, ErrLimit) {
		return nil, err
	}
	if err != nil {
		line := 1 + bytes.Count(r.data[:min(int(r.dec.InputOffset()), len(r.data))], []byte("\n"))
		return nil, fmt.Errorf("%w: line %d: %w", ErrScenario, line, err)
	}
	return s, nil
}

// reader reads the JSON token by token: nothing is made of what the format does not have.
type reader struct {
	data   []byte
	dec    *json.Decoder
	limits ScenarioLimits // what is left of them
}

func (r *reader) scenario() (*Scenario, error) {
	s := &Scenario{cycle: DefaultCycle}
	version := ""
	err := r.object(func(name string) (err error) {
		switch name {
		case "version":
			var n json.Number
			n, err = of[json.Number](r, "a number")
			version = n.String()
		case "cycle":
			s.cycle, err = r.period()
			if err == nil && s.cycle < MinPeriod {
				err = fmt.Errorf("a cycle of less than %v", MinPeriod)
			}
		case "values":
			err = r.object(func(name string) error {
				if err := count(&r.limits.Values, "Values"); err != nil {
					return err
				}
				v, err := r.scalar()
				s.values = append(s.values, given{name, v})
				return err
			})
		case "signals":
			err = r.list(func() error {
				if err := count(&r.limits.Signals, "Signals"); err != nil {
					return err
				}
				g, err := r.signal()
				s.signals = append(s.signals, g)
				return err
			})
		case "faults":
			names := map[string]bool{}
			err = r.list(func() error {
				if err := count(&r.limits.Faults, "Faults"); err != nil {
					return err
				}
				f, err := r.fault()
				if err == nil && names[f.Name] {
					err = fmt.Errorf("there are two faults with the name %.80q", f.Name)
				}
				names[f.Name] = true
				s.faults = append(s.faults, f)
				return err
			})
		default:
			err = unknown(name)
		}
		return err
	})
	if err == nil && version != "1" {
		err = fmt.Errorf("version %.20q; this package reads version 1", version)
	}
	return s, err
}

func unknown(name string) error { return fmt.Errorf("%.80q is not known here", name) }

func count(left *int, name string) error {
	if *left--; *left < 0 {
		return fmt.Errorf("%w: a scenario with more than ScenarioLimits.%s allows", ErrLimit, name)
	}
	return nil
}

// fields are the parts that a form has, and needs unless they end with "?".
var fields = map[string]string{
	"constant": "value", "steps": "points repeat?", "ramp": "from to over repeat?", "sine": "min max period",
	"toggle": "every", "counter": "from to step every", "noise": "min max every seed",
}

// numbers are the parts of a signal that are for a wave.
type numbers struct {
	from, to, step, min, max float64
	exact                    [3]string // from, to and step as the file has them
	over, period             time.Duration
	seed                     uint64
}

func (r *reader) signal() (signal, error) {
	var g signal
	var n numbers
	var repeat any
	var has []string
	err := r.object(func(name string) (err error) {
		has = append(has, name)
		switch name {
		case "symbol":
			g.symbol, err = of[string](r, "a text")
		case "form":
			g.form, err = of[string](r, "a text")
		case "value":
			g.value, err = r.scalar()
		case "points":
			err = r.list(func() error {
				if err := count(&r.limits.Points, "Points"); err != nil {
					return err
				}
				p, err := r.point()
				g.points = append(g.points, p)
				return err
			})
		case "repeat": // a time for steps, true or false for a ramp
			repeat, err = r.scalar()
		case "from":
			n.from, n.exact[0], err = r.float()
		case "to":
			n.to, n.exact[1], err = r.float()
		case "step":
			n.step, n.exact[2], err = r.float()
		case "min":
			n.min, _, err = r.float()
		case "max":
			n.max, _, err = r.float()
		case "over":
			n.over, err = r.period()
		case "period":
			n.period, err = r.period()
		case "every":
			g.every, err = r.period()
		case "seed":
			var text json.Number
			if text, err = of[json.Number](r, "a number"); err == nil {
				if n.seed, err = strconv.ParseUint(text.String(), 10, 64); err != nil {
					err = errors.New(`"seed" is a whole number of 0 to 18446744073709551615`)
				}
			}
		default:
			err = unknown(name)
		}
		return err
	})
	if err != nil {
		return g, err
	}
	want, ok := fields[g.form]
	switch {
	case g.symbol == "":
		return g, errors.New(`a signal without "symbol"`)
	case !ok:
		return g, fmt.Errorf("%.80q: the form %.80q is not known", g.symbol, g.form)
	}
	allowed := []string{"symbol", "form"}
	for _, name := range strings.Fields(want) {
		short, optional := strings.CutSuffix(name, "?")
		if !optional && !slices.Contains(has, short) {
			return g, fmt.Errorf("%.80q: a %s needs %q", g.symbol, g.form, short)
		}
		allowed = append(allowed, short)
	}
	for _, name := range has {
		if !slices.Contains(allowed, name) {
			return g, fmt.Errorf("%.80q: a %s has no %q", g.symbol, g.form, name)
		}
	}
	if err := g.check(&n, repeat); err != nil {
		return g, fmt.Errorf("%.80q: %w", g.symbol, err)
	}
	return g, nil
}

var (
	kindsByName = map[string]FaultKind{}
	areasByName = map[string]server.Area{server.AreaDB.String(): server.AreaDB}
	operations  = map[string]server.Operation{}
)

func init() {
	for k, name := range faultNames {
		if k != FaultProject {
			kindsByName[name] = k
		}
	}
	for _, u := range units {
		areasByName[u.area.String()] = u.area
	}
	for o := server.OperationRead; o <= server.OperationOther; o++ {
		operations[o.String()] = o
	}
}

func (r *reader) fault() (Fault, error) {
	var f Fault
	whole := func(name string) (int, error) {
		text, err := of[json.Number](r, "a number")
		if err != nil {
			return 0, err
		}
		n, err := strconv.ParseUint(text.String(), 10, 31)
		if err != nil {
			return 0, fmt.Errorf("%q is a whole number of 0 to %d", name, math.MaxInt32)
		}
		return int(n), nil
	}
	err := r.object(func(name string) (err error) {
		switch name {
		case "name":
			f.Name, err = of[string](r, "a text")
		case "kind":
			f.Kind, err = named(r, "kind", kindsByName)
		case "code":
			var text string
			if text, err = of[string](r, `a text such as "0x03"`); err == nil {
				var n uint64
				if n, err = strconv.ParseUint(text, 0, 8); err != nil {
					err = fmt.Errorf(`the code %.80q is no text such as "0x03"`, text)
				}
				f.Code = byte(n)
			}
		case "delay":
			f.Delay, err = r.period()
		case "symbols":
			err = r.names(func() error {
				name, err := of[string](r, "a text")
				f.Symbols = append(f.Symbols, name)
				return err
			})
		case "areas":
			err = r.names(func() error {
				a, err := named(r, "area", areasByName)
				f.Areas = append(f.Areas, a)
				return err
			})
		case "operations":
			err = r.names(func() error {
				o, err := named(r, "operation", operations)
				f.Operations = append(f.Operations, o)
				return err
			})
		case "from":
			f.From, err = r.duration()
		case "until":
			f.Until, err = r.period()
		case "after":
			f.After, err = whole(name)
		case "times":
			f.Times, err = whole(name)
		default:
			err = unknown(name)
		}
		return err
	})
	if err == nil {
		err = f.check()
	}
	return f, err
}

// names reads a list for a fault. An empty one says nothing, and it would mean everything.
func (r *reader) names(each func() error) error {
	n := 0
	err := r.list(func() error {
		n++
		if err := count(&r.limits.Names, "Names"); err != nil {
			return err
		}
		return each()
	})
	if err == nil && n == 0 {
		err = errors.New("an empty list")
	}
	return err
}

func named[T any](r *reader, what string, all map[string]T) (T, error) {
	name, err := of[string](r, "a text")
	v, ok := all[name]
	if err == nil && !ok {
		err = fmt.Errorf("the %s %.80q is not known", what, name)
	}
	return v, err
}

func (r *reader) point() (point, error) {
	var p point
	at := false
	err := r.object(func(name string) (err error) {
		switch name {
		case "at":
			at = true
			p.at, err = r.duration()
		case "value":
			p.value, err = r.scalar()
		default:
			err = unknown(name)
		}
		return err
	})
	if err == nil && (!at || p.value == nil) {
		err = errors.New(`a point needs "at" and "value"`)
	}
	return p, err
}

// object reads an object, and calls each after every name in it, to read the value.
func (r *reader) object(each func(name string) error) error {
	if d, err := r.dec.Token(); err != nil || d != json.Delim('{') {
		return errorOr(err, "an object expected")
	}
	seen := map[string]bool{}
	for r.dec.More() {
		t, err := r.dec.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string) // the decoder takes nothing else for a name
		if seen[name] {
			return fmt.Errorf("%.80q is there twice", name)
		}
		seen[name] = true
		if err := each(name); err != nil {
			return err
		}
	}
	_, err := r.dec.Token()
	return err
}

func (r *reader) list(each func() error) error {
	if d, err := r.dec.Token(); err != nil || d != json.Delim('[') {
		return errorOr(err, "a list expected")
	}
	for r.dec.More() {
		if err := each(); err != nil {
			return err
		}
	}
	_, err := r.dec.Token()
	return err
}

func errorOr(err error, otherwise string) error {
	if err == nil {
		err = errors.New(otherwise)
	}
	return err
}

// scalar reads a value that has no parts.
func (r *reader) scalar() (any, error) {
	t, err := r.dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := t.(type) {
	case bool, json.Number:
		return v, nil
	case string:
		if strings.ContainsRune(v, utf8.RuneError) {
			return nil, errors.New("a text with half of a character, or with U+FFFD") // the decoder makes the one of the other
		}
		return v, nil
	}
	return nil, errors.New("one value expected: true, false, a number or a text")
}

func of[T any](r *reader, what string) (T, error) {
	x, err := r.scalar()
	v, ok := x.(T)
	if err == nil && !ok {
		err = errors.New(what + " expected")
	}
	return v, err
}

// float reads a number, and returns its text too.
func (r *reader) float() (float64, string, error) {
	n, err := of[json.Number](r, "a number")
	if err != nil {
		return 0, "", err
	}
	f, err := startval.Float(n.String(), 64)
	_, digits, _, _ := startval.Decimal(n.String())
	if err != nil || f == 0 && digits != "" {
		return 0, "", fmt.Errorf("%.80s is too large, or too near to zero", n)
	}
	return f, n.String(), nil
}

func (r *reader) duration() (time.Duration, error) {
	text, err := of[string](r, `a time such as "1.5s"`)
	if err != nil {
		return 0, err
	}
	d, err := parseDuration(text)
	if err == nil && (d < 0 || d > maxTime) {
		err = fmt.Errorf("%.80q is not in 0s to %v", text, maxTime)
	}
	return d, err
}

// period is duration for one that is not zero.
func (r *reader) period() (time.Duration, error) {
	d, err := r.duration()
	if err == nil && d == 0 {
		err = errors.New("a time of zero")
	}
	return d, err
}

// check compares the parts of a signal with each other, and makes its wave. A product is
// converted before it is added, so that every processor rounds it in the same way.
func (g *signal) check(n *numbers, repeat any) error {
	part := func(at, of time.Duration) float64 { return float64(at%of) / float64(of) }
	switch g.form {
	case "steps":
		if repeat != nil {
			text, _ := repeat.(string)
			d, err := parseDuration(text)
			if err != nil || d <= 0 || d > maxTime {
				return errors.New(`"repeat" of steps is a time such as "20s"`)
			}
			g.repeat = d
		}
		if len(g.points) == 0 {
			return errors.New("steps without points")
		}
		for i, p := range g.points {
			if i == 0 && p.at != 0 || i > 0 && p.at <= g.points[i-1].at || g.repeat > 0 && p.at >= g.repeat {
				return fmt.Errorf(`point %d: the times begin with 0s, grow, and end before "repeat"`, i+1)
			}
		}
	case "ramp":
		again, ok := repeat.(bool)
		switch {
		case repeat != nil && !ok:
			return errors.New(`"repeat" of a ramp is true or false`)
		case math.IsInf(n.to-n.from, 0):
			return errWide
		}
		g.low, g.high = min(n.from, n.to), max(n.from, n.to)
		g.wave = func(at time.Duration) float64 {
			if !again && at >= n.over {
				return n.to
			}
			return n.from + float64((n.to-n.from)*part(at, n.over))
		}
	case "counter":
		steps, exact, err := stepsOf(n.exact)
		if err != nil {
			return err
		}
		if math.IsInf(n.to-n.from, 0) {
			return errWide
		}
		g.low, g.high = min(n.from, n.to), max(n.from, n.to)
		g.wave = func(at time.Duration) float64 {
			i := int64(at/g.every) % (steps + 1)
			if exact && i == steps {
				return n.to // the sum can be next to it
			}
			return n.from + float64(float64(i)*n.step)
		}
	case "sine", "noise":
		switch {
		case n.min > n.max:
			return errors.New(`"min" is more than "max"`)
		case math.IsInf(n.max-n.min, 0):
			return errWide
		}
		g.low, g.high = n.min, n.max
		if g.form == "sine" {
			half := (n.max - n.min) / 2
			g.wave = func(at time.Duration) float64 {
				return n.min + half + float64(half*sine(part(at, n.period)))
			}
			return nil
		}
		g.wave = func(at time.Duration) float64 {
			return n.min + float64((n.max-n.min)*random(n.seed, uint64(at/g.every)))
		}
	}
	return nil
}

// stepsOf returns how many steps lead from the first number to the second, at most, and
// whether they lead right there. It counts with the decimal numbers of the file: as float64,
// 0.3 / 0.1 is less than 3.
func stepsOf(texts [3]string) (n int64, exact bool, err error) {
	var x [3]*big.Int // times 10 to the power of exponents
	var exponents [3]int
	for i, text := range texts {
		if x[i], exponents[i], err = decimal(text); err != nil {
			return 0, false, err
		}
	}
	least := slices.Min(exponents[:])
	for i := range x {
		x[i].Mul(x[i], new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponents[i]-least)), nil))
	}
	way, step := x[1].Sub(x[1], x[0]), x[2]
	if step.Sign() != 0 && way.Sign() != -step.Sign() {
		steps, rest := way.QuoRem(way, step, new(big.Int))
		if steps.BitLen() <= 53 {
			return steps.Int64(), rest.Sign() == 0, nil
		}
	}
	return 0, false, errors.New(`"step" does not lead from "from" to "to" in less than 2^53 steps`)
}

// mostDigits bounds the work for the numbers of a counter. Any float64 has fewer.
const mostDigits = 1000

// decimal returns a number of the file as digits and a power of ten. The number is one that
// float took, so its power is small.
func decimal(text string) (digits *big.Int, exponent int, err error) {
	sign, all, power, _ := startval.Decimal(text)
	if len(all) > mostDigits {
		return nil, 0, fmt.Errorf("%.20s... has more than %d digits", text, mostDigits)
	}
	if all == "" {
		return new(big.Int), 0, nil
	}
	digits, _ = new(big.Int).SetString(sign+all, 10)
	return digits, power - len(all), nil
}

var errWide = errors.New("its numbers are too far apart")

// sine returns the sine of a part of the circle, from 0 to less than 1. math.Sin has
// another last bit on some processors than on others, and a scenario has one result.
func sine(part float64) float64 {
	switch { // to -1/4 to 1/4, without rounding
	case part > 0.75:
		part--
	case part > 0.25:
		part = 0.5 - part
	}
	x := float64(2 * math.Pi * part) // converted, or some processors round it only later
	square, rest := x*x, 0.0
	for n := 24.0; n > 0; n -= 2 { // x - x * x*x/(2*3) * (1 - x*x/(4*5) * (1 - ...
		rest = square * (1 - rest) / (n * (n + 1))
	}
	return x - float64(x*rest)
}

// random returns number n of a sequence, at least 0 and less than 1. It is SplitMix64
// (https://prng.di.unimi.it/splitmix64.c), which can begin anywhere, as in go-ads: one
// scenario has the same noise in both.
func random(seed, n uint64) float64 {
	z := seed + (n+1)*0x9e3779b97f4a7c15
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return float64((z^z>>31)>>11) / (1 << 53)
}

// form gives the bytes of a signal at a time.
type form struct {
	value value
	at    func(time.Duration) []byte
}

// fit compares the scenario with a project, puts its values over the start values, and makes its
// signals. A mistake is found here, and not when its time comes. What does not fit is an error, or
// is left out and in the report when strict is false.
func (s *Scenario) fit(g *program, c *content, strict bool) error {
	k := compiler{store: g.store, left: c.limits.ScenarioBytes}
	left := func(what, name string, err error) error {
		if strict || errors.Is(err, ErrLimit) {
			return misfit(what, err)
		}
		m := Missing{Name: name, For: what, Why: err.Error()}
		c.report.Missing = append(c.report.Missing, m)
		return c.said(m.Name+m.For, m.Why)
	}
	data := map[key][]byte{} // of the areas, with a key without a place
	for _, a := range g.content.Areas {
		data[key{area: a.Area, db: a.DB}] = a.Data
	}
	seen := map[key]bool{}
	for _, x := range s.values {
		v, err := g.settable(x.name)
		if err == nil && seen[v.key] {
			err = twice(x.name)
		}
		var b []byte
		if err == nil {
			seen[v.key] = true
			b, err = k.literal(v, x.name, x.value)
		}
		if err != nil {
			if err := left("values", x.name, err); err != nil {
				return err
			}
			continue
		}
		span := v.span(b)
		to := data[key{area: v.area, db: v.db}][span.Start:]
		if span.Mask != nil {
			to[0] = to[0]&^span.Mask[0] | span.Data[0]&span.Mask[0]
			continue
		}
		copy(to, span.Data)
	}
	if len(s.signals) > c.limits.Values {
		return fmt.Errorf("%w: %d signals, and Limits.Values is %d", ErrLimit, len(s.signals), c.limits.Values)
	}
	clear(seen)
	for i := range s.signals {
		x := &s.signals[i]
		v, err := g.settable(x.symbol)
		if err == nil && seen[v.key] {
			err = twice(x.symbol)
		}
		var f form
		if err == nil {
			seen[v.key] = true
			f, err = k.form(x, v)
		}
		if err != nil {
			if err := left(fmt.Sprintf("signal %d", i+1), x.symbol, err); err != nil {
				return err
			}
			continue
		}
		g.signals = append(g.signals, f)
	}
	return nil
}

// begin adds the signals as a task, and the faults. New calls it with t.mu held.
func (s *Scenario) begin(t *Twin) error {
	if s == nil {
		return nil
	}
	if len(s.signals) > 0 {
		t.tasks = append(t.tasks, &Task{t: t, name: scenarioTask, order: orderSignals, period: s.cycle, on: true})
	}
	for i, f := range s.faults {
		if err := t.setFaultLocked(f, nil); err != nil {
			return misfit(fmt.Sprintf("fault %d", i+1), err)
		}
	}
	return nil
}

func twice(name string) error {
	return fmt.Errorf("%.80q: there is one before it for the same place", name)
}

func misfit(what string, err error) error {
	if errors.Is(err, ErrLimit) {
		return err
	}
	return fmt.Errorf("%w: %s: %w", ErrScenario, what, err)
}

type compiler struct {
	*store
	left int // of Limits.ScenarioBytes
}

func (c *compiler) literal(v value, name string, x any) ([]byte, error) {
	if c.left -= v.size; c.left < 0 {
		return nil, fmt.Errorf("%w: the values of the scenario have more bytes than Limits.ScenarioBytes", ErrLimit)
	}
	b, err := c.store.literal(v, x)
	if err != nil {
		return nil, bad(name, err)
	}
	return b, nil
}

func (c *compiler) form(g *signal, v value) (form, error) {
	switch g.form {
	case "constant":
		b, err := c.literal(v, g.symbol, g.value)
		return form{v, func(time.Duration) []byte { return b }}, err
	case "steps":
		data := make([][]byte, len(g.points))
		for i, p := range g.points {
			var err error
			if data[i], err = c.literal(v, g.symbol, p.value); err != nil {
				return form{}, fmt.Errorf("point %d: %w", i+1, err)
			}
		}
		return form{v, func(at time.Duration) []byte {
			if g.repeat > 0 {
				at %= g.repeat
			}
			i, found := slices.BinarySearchFunc(g.points, at, func(p point, at time.Duration) int { return cmp.Compare(p.at, at) })
			if !found {
				i-- // the first is at 0
			}
			return data[i]
		}}, nil
	case "toggle":
		if !v.typ.Bool() {
			return form{}, bad(g.symbol, fmt.Errorf("a toggle is for a Bool, and it is a %s", v.base))
		}
		states := [2][]byte{{0}, {1}}
		return form{v, func(at time.Duration) []byte { return states[at/g.every%2] }}, nil
	}
	whole, ok := v.number()
	if !ok {
		return form{}, bad(g.symbol, fmt.Errorf("a %s is for numbers, and it is a %s", g.form, v.base))
	}
	for _, x := range []float64{g.low, g.high} {
		if whole {
			if x = math.Round(x) + 0; math.Abs(x) >= 1<<53 { // + 0: there is no -0 among whole numbers
				return form{}, bad(g.symbol, fmt.Errorf("a %s has no whole numbers of 2^53 and more", g.form))
			}
		}
		if _, err := c.literal(v, g.symbol, json.Number(strconv.FormatFloat(x, map[bool]byte{true: 'f', false: 'g'}[whole], -1, 64))); err != nil {
			return form{}, err
		}
	}
	return form{v, func(at time.Duration) []byte { return v.near(min(max(g.wave(at), g.low), g.high)) }}, nil
}
