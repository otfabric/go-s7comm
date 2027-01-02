// SPDX-License-Identifier: MIT

package project

import (
	"errors"
	"strconv"
	"strings"
)

// The types of the TIA Portal Information System V20, section "Data types", in one
// place: names, lengths, and the controllers that have them. docs/DATA-TYPES.md has the
// same types for a reader, and a test compares the two.

// controllers are CPU families.
type controllers uint8

const (
	onOld  controllers = 1 << iota // S7-300 and S7-400
	on1200                         // S7-1200
	on1500                         // S7-1500

	onNew = on1200 | on1500
	onAll = onOld | onNew
)

// cpus has the families that a manifest can name.
var cpus = map[Family]controllers{FamilyS7300: onOld, FamilyS7400: onOld, FamilyS71200: on1200, FamilyS71500: on1500}

// knownType is a type that needs no declaration in the sources.
type knownType struct {
	name string // as TIA Portal shows it
	// base is the elementary type that has the values, when that is another one.
	base string
	// size is the length in bytes. It is 0 for a string, whose length is declared, and for
	// a type with a base.
	size Offset
	on   controllers
	kind Kind   // KindSystem for one whose members Siemens does not document
	also string // another name for it
}

var knownTypes = []knownType{
	{name: "Bool", size: 1, on: onAll}, // in bytes, and one bit of it: elementaryBits
	{name: "Byte", size: 1, on: onAll},
	{name: "Word", size: 2, on: onAll},
	{name: "DWord", size: 4, on: onAll},
	{name: "LWord", size: 8, on: on1500},
	{name: "SInt", size: 1, on: onNew},
	{name: "Int", size: 2, on: onAll},
	{name: "DInt", size: 4, on: onAll},
	{name: "USInt", size: 1, on: onNew},
	{name: "UInt", size: 2, on: onNew},
	{name: "UDInt", size: 4, on: onNew},
	{name: "LInt", size: 8, on: on1500},
	{name: "ULInt", size: 8, on: on1500},
	{name: "Real", size: 4, on: onAll},
	{name: "LReal", size: 8, on: onNew},
	{name: "S5Time", size: 2, on: onOld | on1500},
	{name: "Time", size: 4, on: onAll},
	{name: "LTime", size: 8, on: on1500},
	{name: "Date", size: 2, on: onAll},
	{name: "Time_Of_Day", also: "TOD", size: 4, on: onAll},
	{name: "LTime_Of_Day", also: "LTOD", size: 8, on: on1500},
	{name: "Date_And_Time", also: "DT", size: 8, on: onOld | on1500},
	{name: "LDT", also: "Date_And_LTime", size: 8, on: on1500},
	{name: "DTL", size: 12, on: onNew},
	{name: "Char", size: 1, on: onAll},
	{name: "WChar", size: 2, on: onNew},
	{name: "String", on: onAll},
	{name: "WString", on: onNew},

	// Hardware data types, with their base type of the page "Hardware data types (derived
	// data types)".
	{name: "HW_ANY", base: "UInt", on: onNew},
	{name: "HW_DEVICE", base: "UInt", on: onNew},
	{name: "HW_DPMASTER", base: "UInt", on: on1500},
	{name: "HW_DPSLAVE", base: "UInt", on: onNew},
	{name: "HW_IO", base: "UInt", on: onNew},
	{name: "HW_IOSYSTEM", base: "UInt", on: onNew},
	{name: "HW_SUBMODULE", base: "UInt", on: onNew},
	{name: "HW_MODULE", base: "UInt", on: on1500},
	{name: "HW_INTERFACE", base: "UInt", on: onNew},
	{name: "HW_IEPORT", base: "UInt", on: onNew},
	{name: "HW_HSC", base: "UInt", on: onNew},
	{name: "HW_PWM", base: "UInt", on: onNew},
	{name: "HW_PTO", base: "UInt", on: onNew},
	{name: "PORT", base: "UInt", on: onNew},
	{name: "RTM", base: "UInt", on: onNew},
	{name: "PIP", base: "UInt", on: on1500},
	{name: "OB_ANY", base: "Int", on: onNew},
	{name: "OB_DELAY", base: "Int", on: onNew},
	{name: "OB_TOD", base: "Int", on: onNew},
	{name: "OB_CYCLIC", base: "Int", on: onNew},
	{name: "OB_ATT", base: "Int", on: onNew},
	{name: "OB_PCYCLE", base: "Int", on: onNew},
	{name: "OB_HWINT", base: "Int", on: onNew},
	{name: "OB_DIAG", base: "Int", on: onNew},
	{name: "OB_TIMEERROR", base: "Int", on: onNew},
	{name: "OB_STARTUP", base: "Int", on: onNew},
	{name: "CONN_ANY", base: "Word", on: onNew},
	{name: "CONN_PRG", base: "Word", on: onNew},
	{name: "CONN_OUC", base: "Word", on: onNew},
	{name: "CONN_R_ID", base: "DWord", on: on1500},
	{name: "DB_ANY", base: "UInt", on: onNew},
	{name: "DB_WWW", base: "UInt", on: onNew},
	{name: "DB_DYN", base: "UInt", on: onNew},
	{name: "C_ALARM_S", base: "DWord", on: onOld},
	{name: "C_ALARM_SD", base: "DWord", on: onOld},
	// Siemens derives these from AOM_IDENT and does not say what that is. In the data
	// blocks of s7-ground-truth an EVENT_ANY takes four bytes with an unsigned number.
	{name: "EVENT_ANY", base: "DWord", on: onNew},
	{name: "EVENT_ATT", base: "DWord", on: onNew},
	{name: "EVENT_HWINT", base: "DWord", on: onNew},
	// Not on those pages. The same data blocks have them with one byte and with an unsigned
	// number of four.
	{name: "OPC_UA_LocalizedTextEncodingMask", base: "Byte", on: onNew},
	{name: "OPC_UA_ByteStringActualLength", base: "UDInt", on: onNew},

	// System data types, with their length of the page "System data types". It does not say
	// where the members lie, or for most which there are.
	{name: "IEC_TIMER", size: 16, on: onNew, kind: KindSystem},
	{name: "IEC_LTIMER", size: 32, on: on1500, kind: KindSystem},
	{name: "IEC_SCOUNTER", size: 3, on: onNew, kind: KindSystem},
	{name: "IEC_USCOUNTER", size: 3, on: onNew, kind: KindSystem},
	{name: "IEC_COUNTER", size: 6, on: onNew, kind: KindSystem},
	{name: "IEC_UCOUNTER", size: 6, on: onNew, kind: KindSystem},
	{name: "IEC_DCOUNTER", size: 12, on: onNew, kind: KindSystem},
	{name: "IEC_UDCOUNTER", size: 12, on: onNew, kind: KindSystem},
	{name: "IEC_LCOUNTER", size: 24, on: on1500, kind: KindSystem},
	{name: "IEC_ULCOUNTER", size: 24, on: on1500, kind: KindSystem},
	{name: "ERROR_STRUCT", also: "ErrorStruct", size: 28, on: onNew, kind: KindSystem},
	{name: "NREF", size: 8, on: onNew, kind: KindSystem},
	{name: "CREF", size: 8, on: onNew, kind: KindSystem},
	{name: "VREF", size: 12, on: onNew, kind: KindSystem},
	{name: "SSL_HEADER", size: 4, on: onOld, kind: KindSystem},
	{name: "CONDITIONS", size: 52, on: on1200, kind: KindSystem},
	{name: "TADDR_Param", size: 8, on: onNew, kind: KindSystem},
	{name: "TCON_Param", size: 64, on: onNew, kind: KindSystem},
	{name: "HSC_Period", size: 12, on: on1200, kind: KindSystem},
	{name: "AssocValues", size: 16, on: onNew, kind: KindSystem},
	{name: "ResolvedSymbol", size: 3, on: on1500, kind: KindSystem},
}

var knownByName = func() map[string]*knownType {
	m := map[string]*knownType{}
	for i := range knownTypes {
		k := &knownTypes[i]
		if k.kind == "" {
			k.kind = KindElementary
		}
		m[fold(k.name)] = k
		if k.also != "" {
			m[fold(k.also)] = k
		}
	}
	return m
}()

// known returns what is known of a type by its name, or nil.
func (t *Type) known() *knownType {
	if t.Kind != KindElementary && t.Kind != KindSystem || t.Of != "" {
		return nil
	}
	return knownByName[fold(t.Name)]
}

// Base returns the name of the elementary type that has the values: UInt for HW_IO, the
// type that a named value type is declared with, and the type itself for all others.
func (t Type) Base() string {
	if t.Of != "" {
		return t.Of
	}
	if k := t.known(); k != nil && k.base != "" {
		return k.base
	}
	return t.Name
}

// lacks reports whether a CPU family does not have a type. An empty family lacks none.
func (f Family) lacks(t *Type) bool {
	on, ok := cpus[f]
	if t.Of != "" {
		return ok && on != on1500 // named value types
	}
	k := t.known()
	return ok && k != nil && k.on&on == 0
}

// elementaryBits returns the size of a value in bits, and what its start is a
// multiple of. SInt and USInt are placed like Byte: Siemens names only Byte and
// Char, and the measured blocks have it so.
func elementaryBits(t *Type) (size, to Offset, ok bool) {
	if t.Kind != KindElementary {
		return 0, 0, false
	}
	switch base := t.Base(); base {
	case "Bool":
		return 1, 1, true
	case "String":
		return Offset(t.Length+2) * 8, 16, t.Length > 0
	case "WString":
		return Offset(2*t.Length+4) * 8, 16, t.Length > 0
	case "Timer", "Counter": // of a tag, whose address says it
		return 0, 0, true
	default:
		k := knownByName[fold(base)]
		if k == nil { // not from Read
			return 0, 0, false
		}
		return k.size * 8, min(k.size*8, 16), true
	}
}

// Size returns how many bytes one value takes, or one element of an array: 1 for a Bool,
// which is one bit of them, and the documented length for a type of the controller such as
// IEC_TIMER. It is 0 when it is not known, and for a structure and a user-defined type,
// whose length a Layout has.
func (t Type) Size() int {
	if t.Kind == KindSystem {
		if k := t.known(); k != nil {
			return int(k.size)
		}
		return 0
	}
	size, _, ok := elementaryBits(&t)
	if !ok {
		return 0
	}
	return int(size+7) / 8
}

// systemBits returns what a type of the controller takes, placed as a structure is: from
// an even byte to an even byte. It is 0 when the length is not known.
func systemBits(t *Type) Offset {
	return align(Offset(t.Size())*8, 16)
}

// namedBases are the types that a named value type can be made of.
var namedBases = map[string]bool{
	"SInt": true, "USInt": true, "Int": true, "UInt": true, "DInt": true, "UDInt": true, "LInt": true, "ULInt": true,
	"Byte": true, "Word": true, "DWord": true, "LWord": true,
}

// NamedType is a named value type (NVT) of an S7-1500: names for values of an integer or a
// bit string. A variable of it can have any value of that type.
type NamedType struct {
	Name       string       `json:"name"`
	Base       string       `json:"base"` // such as USInt
	Values     []NamedValue `json:"values"`
	Default    string       `json:"default,omitempty"` // as written: a name or a value; the first one when it is empty
	Attributes []Attribute  `json:"attributes,omitempty"`
	Pos        Position     `json:"pos"`

	values map[string]int // by folded name
}

// NamedValue is one name of a NamedType.
type NamedValue struct {
	Name  string `json:"name"`
	Value string `json:"value"` // as written
}

// NamedType returns the named value type with a name, or nil.
func (p *Project) NamedType(name string) *NamedType {
	if i, ok := p.named[fold(name)]; ok {
		return &p.NamedTypes[i]
	}
	return nil
}

// namedTypes reads what comes after TYPE, up to END_TYPE, when it declares named value
// types: { attributes } Name : Base ( A := 1, B := 2 ) := A; and more of them. ok is false
// when it declares something else, and then nothing was taken. When one of them is not
// understood, all of the TYPE is left out and reported: pos is where it starts.
func (r *reader) namedTypes(pos Position) (ok bool, err error) {
	if !r.namedAhead() {
		return false, nil
	}
	before, line := r.scanner, r.pos.Line
	issues, count := len(r.p.Issues), len(r.p.NamedTypes)
	for !r.peek().word("END_TYPE") && err == nil {
		err = r.namedType()
	}
	if err == nil {
		r.take()
		r.accept(";")
		return true, nil
	}
	if !errors.Is(err, ErrSyntax) {
		return true, err
	}
	why := err.Error()
	if e := (*Error)(nil); errors.As(err, &e) {
		why = e.Text + " in line " + strconv.Itoa(e.Pos.Line)
	}
	for _, n := range r.p.NamedTypes[count:] {
		delete(r.p.named, fold(n.Name))
		delete(r.texts, "type "+fold(n.Name))
	}
	r.p.Issues, r.p.NamedTypes = r.p.Issues[:issues], r.p.NamedTypes[:count]
	r.scanner, r.pos.Line, r.in = before, line, ""
	names, err := r.leaveType(pos)
	if err != nil {
		return true, err
	}
	for _, name := range names {
		if err := r.part(); err != nil {
			return true, err
		}
		r.lose(pos, "TYPE", name)
	}
	return true, r.issue(pos, ReasonLeftOut, "TYPE with named values "+strconv.Quote(cut(strings.Join(names, ", ")))+": "+cut(why))
}

// namedAhead reports whether the next declaration is Name : Base (.
func (r *reader) namedAhead() bool {
	before := r.scanner
	line := r.pos.Line
	defer func() { r.scanner, r.pos.Line = before, line }()
	if r.peek().is("{") {
		for t := r.take(); !t.is("}"); t = r.take() {
			if t.kind == tokEOF {
				return false
			}
		}
	}
	if t := r.take(); t.kind != tokName && t.kind != tokWord || !r.accept(":") {
		return false
	}
	base := r.take()
	return base.kind == tokWord && r.peek().is("(")
}

// namedType reads one of them and adds it to the project.
func (r *reader) namedType() error {
	if err := r.part(); err != nil {
		return err
	}
	start, issues := r.peek().start, len(r.p.Issues)
	n := NamedType{values: map[string]int{}}
	var err error
	r.in = ""
	if r.peek().is("{") {
		if n.Attributes, err = r.attributes(); err != nil {
			return err
		}
	}
	if n.Name, err = r.name(); err != nil {
		return err
	}
	n.Pos, r.in = r.pos, n.Name
	for i := issues; i < len(r.p.Issues); i++ {
		r.p.Issues[i].In = n.Name // what is before the name is about the type too
	}
	if err := r.expect(":"); err != nil {
		return err
	}
	base := r.take()
	k := knownByName[fold(base.text)]
	if base.kind != tokWord || k == nil || !namedBases[k.name] {
		return r.fail(ErrSyntax, "an integer or a bit string expected, found %s", base.describe())
	}
	n.Base = k.name
	if err := r.expect("("); err != nil {
		return err
	}
	for more := true; more; more = r.accept(",") {
		if err := r.part(); err != nil {
			return err
		}
		var v NamedValue
		if v.Name, err = r.name(); err != nil {
			return err
		}
		if _, twice := n.values[fold(v.Name)]; twice {
			return r.fail(ErrSyntax, "a second value %q", v.Name)
		}
		if err := r.expect(":="); err != nil {
			return err
		}
		if v.Value, err = r.value(",", ")"); err != nil {
			return err
		}
		n.values[fold(v.Name)] = len(n.Values)
		n.Values = append(n.Values, v)
	}
	r.take() // the ) that ended the value
	if r.accept(":=") {
		if n.Default, err = r.value(";"); err != nil {
			return err
		}
	}
	if err := r.expect(";"); err != nil {
		return err
	}
	known, err := r.known("type", n.Name, r.src[start:r.scanner.pos], n.Pos, issues)
	if err == nil && !known {
		r.p.named[fold(n.Name)] = len(r.p.NamedTypes)
		r.p.NamedTypes = append(r.p.NamedTypes, n)
	}
	return err
}
