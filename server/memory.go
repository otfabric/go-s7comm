// SPDX-License-Identifier: MIT

package server

import (
	"errors"
	"fmt"
	"sync"

	"github.com/otfabric/go-s7comm/wire"
)

// Area is a memory area the server can hold.
type Area byte

// Areas a server can register. The other S7 areas are not held: a request
// for them is answered "object not available".
//
// Timers and counters hold two bytes per element, the S5TIME or BCD count
// value as a CPU stores it: element n is at byte 2n of the area for the
// host-side Read and Write. Clients address them by element number with
// the TIMER or COUNTER transport size and read them as OCTET STRING; their
// writes are refused with 0x03, as a recorded CPU 315-2 PN/DP refuses them
// (testdata/captures).
const (
	AreaInputs   Area = wire.AreaInputs  // I (process inputs)
	AreaOutputs  Area = wire.AreaOutputs // Q (process outputs)
	AreaMerkers  Area = wire.AreaMerkers // M (markers)
	AreaDB       Area = wire.AreaDB      // DB (data blocks, by number)
	AreaTimers   Area = wire.AreaTimer   // T (timers)
	AreaCounters Area = wire.AreaCounter // C (counters)
)

// String returns the S7 name of the area ("I", "Q", "M", "DB", "T", "C").
func (a Area) String() string { return wire.AreaString(byte(a)) }

func (a Area) valid() bool {
	switch a {
	case AreaInputs, AreaOutputs, AreaMerkers, AreaDB, AreaTimers, AreaCounters:
		return true
	}
	return false
}

// timerOrCounter reports whether a holds two-byte timer or counter elements.
func (a Area) timerOrCounter() bool { return a == AreaTimers || a == AreaCounters }

// Errors of the host-side memory API.
var (
	// ErrUnknownArea: the area (or DB number) is not registered, or not one the server holds.
	ErrUnknownArea = errors.New("s7 server: area not registered")
	// ErrAreaExists: the area (or DB number) is already registered.
	ErrAreaExists = errors.New("s7 server: area already registered")
	// ErrOutOfRange: the span is not inside the area.
	ErrOutOfRange = errors.New("s7 server: span outside the area")
)

// MaxAreaSize is the largest area: the S7ANY start address is 24 bits in bits.
const MaxAreaSize = wire.MaxS7AnyByteOffset + 1

// AreaOptions are the properties of a registered area.
type AreaOptions struct {
	// ReadOnly makes clients' writes fail with item code 0x03 (Siemens:
	// object access is not allowed), as a recorded S7-1200 answers a write
	// to a write-protected DB. Snap7-based servers send 0x0A for the same
	// case; see ERRORS.md.
	// The host-side Write still changes the area.
	ReadOnly bool
}

type region struct {
	data     []byte
	readOnly bool
}

type areaKey struct {
	area Area
	db   uint16
}

// memory holds the registered areas. One lock guards all of them, so a
// multi-item request sees and changes memory as one step. An area is never
// resized or removed from its map: Server.Replace gives the server another map,
// and a job that has begun goes on with the one that it had (session.read). No
// application code runs while the lock is held.
type memory struct {
	mu      sync.RWMutex
	regions map[areaKey]*region
}

// settle waits until whoever has the lock now has given it back.
func (m *memory) settle() {
	m.mu.Lock()
	defer m.mu.Unlock()
}

func newMemory() *memory {
	return &memory{regions: make(map[areaKey]*region)}
}

func keyOf(area Area, db int) (areaKey, error) {
	if !area.valid() {
		return areaKey{}, fmt.Errorf("%w: area %s", ErrUnknownArea, area)
	}
	if area != AreaDB {
		return areaKey{area: area}, nil
	}
	if db < 1 || db > wire.MaxS7AnyDBNumber {
		return areaKey{}, fmt.Errorf("%w: DB number %d not in 1..%d", ErrUnknownArea, db, wire.MaxS7AnyDBNumber)
	}
	return areaKey{area: area, db: uint16(db)}, nil
}

func (m *memory) register(area Area, db int, data []byte, opts AreaOptions) error {
	key, r, err := newRegion(area, db, data, opts)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.regions[key]; ok {
		return fmt.Errorf("%w: %s", ErrAreaExists, describe(key))
	}
	m.regions[key] = r
	return nil
}

// newRegion returns an area with a copy of data, and its key.
func newRegion(area Area, db int, data []byte, opts AreaOptions) (areaKey, *region, error) {
	key, err := keyOf(area, db)
	if err != nil {
		return key, nil, err
	}
	if len(data) == 0 || len(data) > MaxAreaSize {
		return key, nil, fmt.Errorf("%w: size %d not in 1..%d", ErrOutOfRange, len(data), MaxAreaSize)
	}
	return key, &region{data: append([]byte(nil), data...), readOnly: opts.ReadOnly}, nil
}

func (m *memory) span(area Area, db, start, size int) (*region, error) {
	key, err := keyOf(area, db)
	if err != nil {
		return nil, err
	}
	r, ok := m.regions[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownArea, describe(key))
	}
	if start < 0 || size < 0 || start > len(r.data) || size > len(r.data)-start {
		return nil, fmt.Errorf("%w: %s start %d size %d, area size %d", ErrOutOfRange, describe(key), start, size, len(r.data))
	}
	return r, nil
}

func (m *memory) read(area Area, db, start, size int) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, err := m.span(area, db, start, size)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), r.data[start:start+size]...), nil
}

func (m *memory) write(area Area, db, start int, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.span(area, db, start, len(data))
	if err != nil {
		return err
	}
	copy(r.data[start:], data)
	return nil
}

// Span is bytes to write at a place of an area, for [Server.WriteSpans].
type Span struct {
	Area  Area
	DB    int // the number for AreaDB, and ignored otherwise
	Start int
	Data  []byte
	// Mask has the bits of Data that are written, and is as long as Data. The others keep
	// the value that they have. A nil Mask writes all of them.
	Mask []byte
}

// writeSpans finds every span before it writes the first, under one lock.
func (m *memory) writeSpans(spans []Span) error {
	at := make([]*region, len(spans))
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range spans {
		r, err := m.span(s.Area, s.DB, s.Start, len(s.Data))
		if err == nil && s.Mask != nil && len(s.Mask) != len(s.Data) {
			err = fmt.Errorf("%w: a mask of %d bytes for %d", ErrOutOfRange, len(s.Mask), len(s.Data))
		}
		if err != nil {
			return fmt.Errorf("span %d: %w", i, err)
		}
		at[i] = r
	}
	for i, s := range spans {
		to := at[i].data[s.Start:]
		if s.Mask == nil {
			copy(to, s.Data)
			continue
		}
		for k, bits := range s.Mask {
			to[k] = to[k]&^bits | s.Data[k]&bits
		}
	}
	return nil
}

func describe(k areaKey) string {
	if k.area == AreaDB {
		return fmt.Sprintf("DB%d", k.db)
	}
	return k.area.String()
}
