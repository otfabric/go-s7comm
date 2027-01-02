// SPDX-License-Identifier: MIT

// Package project reads the data blocks and user-defined types of a Siemens PLC
// project from files that TIA Portal exported.
//
// It works offline: it takes bytes, opens no file and no connection, and runs
// nothing of the program. It says what the files say and where, and it lists what
// it did not understand ([Project.Issues]) instead of leaving it out in silence.
//
// Two formats are read. The source files .db and .udt, which "Generate source from
// blocks" writes, have no block numbers and no offsets. The XML files of TIA Portal
// Openness also have the block numbers, and the tag tables with their addresses.
// [Project.Layout] computes the offsets of a block with standard access, and a
// [Manifest] gives a number, and offsets to compare with. Nothing in the files
// tells whether a controller runs this project.
//
// This package is experimental: its API may change in a minor release.
package project

import (
	"errors"
	"fmt"
	"strconv"
)

// The kinds of errors of Read, for errors.Is. A *Error says where.
var (
	// ErrSyntax: the text is not what TIA Portal writes.
	ErrSyntax = errors.New("not a TIA Portal source")
	// ErrLimit: a source is larger than this package takes.
	ErrLimit = errors.New("limit exceeded")
	// ErrConflict: two sources define one name differently.
	ErrConflict = errors.New("conflicting definitions")
	// ErrManifest: a manifest is not well formed, or does not fit the project.
	ErrManifest = errors.New("manifest")
)

// The limits of Read, over all sources together where that applies.
const (
	MaxBytes    = 64 << 20  // of all sources
	MaxParts    = 500_000   // blocks, types, members, tags, attributes, dimensions and start values
	MaxDepth    = 32        // of structures and types in each other
	MaxElements = 1 << 27   // of one array
	MaxName     = 1024      // bytes of a name
	MaxText     = 64 * 1024 // bytes of a start value or of an attribute
	maxDims     = 6         // of an array, as Siemens documents
)

// Error is an error at a line of a source.
type Error struct {
	Pos  Position
	Text string
	Err  error // ErrSyntax, ErrLimit, ErrConflict or ErrManifest
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v: %s", e.Pos, e.Err, e.Text) }

// Unwrap returns the kind of the error.
func (e *Error) Unwrap() error { return e.Err }

// Position is a line of a source. Lines count from 1.
type Position struct {
	Source string `json:"source"`
	Line   int    `json:"line"`
}

func (p Position) String() string { return p.Source + ":" + strconv.Itoa(p.Line) }

// Project is what the sources say.
type Project struct {
	Sources []Source    `json:"sources"`
	Types   []UserType  `json:"types"`  // in the order of the sources
	Blocks  []DataBlock `json:"blocks"` // in the order of the sources
	Tables  []TagTable  `json:"tables"` // in the order of the sources
	// NamedTypes are the named value types of an S7-1500, in the order of the sources.
	NamedTypes []NamedType `json:"namedTypes,omitempty"`
	Issues     []Issue     `json:"issues"` // what was not understood or left out

	types     map[string]int // by folded name
	named     map[string]int
	blocks    map[string]int
	tags      map[string]*Tag
	constants map[string]*Constant
	numbers   map[int]int // how many blocks say that they have the number
}

// Source is one file that was read.
type Source struct {
	Name   string `json:"name"`
	Format string `json:"format"`         // FormatSource or FormatXML
	Tool   string `json:"tool,omitempty"` // the version of TIA Portal that a FormatXML file names, such as V18
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

// The formats of a source.
const (
	FormatSource = "tia-source"   // .db and .udt, and .scl without its program
	FormatXML    = "openness-xml" // the XML files of TIA Portal Openness
)

// Header is what a block and a type have before their members.
type Header struct {
	Title      string      `json:"title,omitempty"`
	Author     string      `json:"author,omitempty"`
	Family     string      `json:"family,omitempty"`
	HeaderName string      `json:"headerName,omitempty"` // of NAME, which is not the name of the block
	Version    string      `json:"version,omitempty"`
	Comment    string      `json:"comment,omitempty"`
	Attributes []Attribute `json:"attributes,omitempty"`
	Keywords   []string    `json:"keywords,omitempty"` // such as NON_RETAIN and READ_ONLY
}

// Attribute is one entry of a list in braces, as written.
type Attribute struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// UserType is a PLC data type (UDT).
type UserType struct {
	Name string `json:"name"`
	Header
	Members []Member `json:"members"`
	// Starts are values for elements of arrays and for members of other types,
	// which only a FormatXML file gives one by one.
	Starts []StartValue `json:"starts,omitempty"`
	Pos    Position     `json:"pos"`

	starts startIndex
}

// Access says how a data block can be addressed.
type Access string

const (
	// AccessStandard: every member has a fixed offset.
	AccessStandard Access = "standard"
	// AccessOptimized: no member has one, and classic S7comm cannot read them.
	AccessOptimized Access = "optimized"
	// AccessUnspecified: the source does not say. The sources for an S7-300 or
	// S7-400 do not, whose blocks all have standard access.
	AccessUnspecified Access = "unspecified"
)

// DataBlock is a data block. It has members of its own, or is of a type.
type DataBlock struct {
	Name string `json:"name"`
	Header
	Number  int          `json:"number,omitempty"` // 0 when the source does not say
	Access  Access       `json:"access"`
	Of      *Type        `json:"of,omitempty"` // of a block that is declared of a type, a function block or an array
	Members []Member     `json:"members,omitempty"`
	Starts  []StartValue `json:"starts,omitempty"` // those after BEGIN, and as in UserType
	Pos     Position     `json:"pos"`

	starts startIndex
}

// Member is one variable of a block, a type or a structure.
type Member struct {
	Name       string      `json:"name"`
	Type       Type        `json:"type"`
	Start      string      `json:"start,omitempty"` // as written
	Comment    string      `json:"comment,omitempty"`
	Attributes []Attribute `json:"attributes,omitempty"`
	Retain     bool        `json:"retain,omitempty"` // declared in a VAR RETAIN section
	Pos        Position    `json:"pos"`
}

// Attribute returns the value of an attribute, such as ExternalWritable.
func (m *Member) Attribute(name string) (value string, ok bool) {
	return attribute(m.Attributes, name)
}

// Kind says what a type is.
type Kind string

const (
	KindElementary Kind = "elementary" // a value of its own: Type.Name as TIA Portal shows it, such as Time_Of_Day
	KindStruct     Kind = "struct"     // Type.Members
	KindUser       Kind = "user"       // a type of the sources: Project.Type
	KindMissing    Kind = "missing"    // a name in quotation marks that no source defines: a type, or a function block
	KindSystem     Kind = "system"     // a type of the controller, such as IEC_TIMER, whose members the sources do not have
)

// Type is the type of a member. With Dimensions it is an array, and the other
// fields describe one element.
type Type struct {
	Kind       Kind        `json:"kind"`
	Name       string      `json:"name,omitempty"`
	Of         string      `json:"of,omitempty"`         // the type of the values, when Name is a NamedType
	Length     int         `json:"length,omitempty"`     // of a String or WString, 254 when not declared; 0 when not known
	LengthText string      `json:"lengthText,omitempty"` // the constant that has the length, when its value is not known
	Dimensions []Dimension `json:"dimensions,omitempty"`
	Members    []Member    `json:"members,omitempty"`

	listed []Member // those that the source gives a type where it is used, until resolve compared them
}

// Dimension has the limits of one index of an array. When a limit is not a
// number but a constant whose value is not known, Text has both as written, and
// Low and High are 0.
type Dimension struct {
	Low  int    `json:"low"`
	High int    `json:"high"`
	Text string `json:"text,omitempty"`
}

// StartValue is a value for one variable of a block or type, given apart from the
// declaration of its member.
type StartValue struct {
	Path string   `json:"path"` // such as Motor[2].Speed
	Text string   `json:"text"` // the value as written
	Pos  Position `json:"pos"`

	steps []step
}

// Reason says why something is among the issues.
type Reason string

const (
	ReasonLeftOut     Reason = "left-out"     // a part of the source that is no data block and no structure; in a block or type also one that has its name
	ReasonMissingType Reason = "missing-type" // no source defines the type
	ReasonSystemType  Reason = "system-type"  // the type belongs to the controller
	ReasonConstant    Reason = "constant"     // a limit or length is a constant, whose value the sources do not have as a number
	ReasonAttribute   Reason = "attribute"    // an attribute or a value of one that is not known here
	ReasonStart       Reason = "start"        // a start value without a single variable that it is for
	ReasonNumber      Reason = "number"       // several blocks have the number, also one that was left out
	ReasonAddress     Reason = "address"      // a tag without an address, or with one that is not understood or does not fit its type
	ReasonOtherType   Reason = "other-type"   // the use of a type lists other members than the type has: one of the two is from another time
	ReasonProtected   Reason = "protected"    // the block has know-how protection: the source can lack members

	// In the notes of a layout:
	ReasonOptimized Reason = "optimized" // the block has optimized access
	ReasonAccess    Reason = "access"    // the source does not say which access the block has
	ReasonFamily    Reason = "family"    // the CPU family of the manifest does not have the type
	ReasonNoSize    Reason = "no-size"   // a structure without members
	ReasonTooLarge  Reason = "too-large" // more than a block with standard access can hold
	ReasonNotGiven  Reason = "not-given" // the manifest does not give an offset that is needed
)

// Issue is something in a source that the model does not explain.
type Issue struct {
	Pos    Position `json:"pos"`
	In     string   `json:"in,omitempty"`     // the block or type
	Member string   `json:"member,omitempty"` // the path in it
	Reason Reason   `json:"reason"`
	Text   string   `json:"text"` // of the source
}

func (i Issue) String() string {
	s := i.Pos.String() + ": " + string(i.Reason) + ": "
	if i.In != "" {
		s += strconv.Quote(i.In) + " "
	}
	if i.Member != "" {
		s += i.Member + " "
	}
	return s + i.Text
}

// Type returns the user-defined type of that name, or nil. Upper and lower case
// are the same, as in TIA Portal.
func (p *Project) Type(name string) *UserType {
	if i, ok := p.types[fold(name)]; ok {
		return &p.Types[i]
	}
	return nil
}

// Tag returns the PLC tag of that name from any of the tables, or nil. Upper and
// lower case are the same.
func (p *Project) Tag(name string) *Tag { return p.tags[fold(name)] }

// Constant returns the user constant of that name from any of the tables, or nil.
// Upper and lower case are the same.
func (p *Project) Constant(name string) *Constant { return p.constants[fold(name)] }

// Block returns the data block of that name, or nil. Upper and lower case are the
// same.
func (p *Project) Block(name string) *DataBlock {
	if i, ok := p.blocks[fold(name)]; ok {
		return &p.Blocks[i]
	}
	return nil
}
