// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/project"
)

var (
	// errDiffers: the CPU lists the name, and describes it otherwise than the project.
	errDiffers = errors.New("the CPU does not fit the project")
	// errNotCompared: the project does not say enough about the name.
	errNotCompared = errors.New("the project does not say what the CPU should have")
)

// bind returns the variables of a CPU for names of a project, in their order. It
// only reads what it is given and sends nothing. The variables are for Session.Read;
// module plus has nothing that writes.
//
// A name is written as in the project, with the capitals of the project:
// Motor.Axis[2].Speed. A name with a point or a bracket in it is in quotation marks,
// "Data block.1".Speed, and any other can be. One with a quotation mark in it is
// refused.
//
// Every step from the data block to the value is compared: the number of the block
// when the project has it, and of each member the name, the data type, the limits of
// an array and the length of a text. When one name does not fit there are no
// variables, and the error has every name that does not, with both sides. It matches
// plus.ErrName when the CPU does not list the name, errDiffers when it describes it
// otherwise, and errNotCompared when the project does not say enough.
//
// No error means that these names fit, and not that the CPU runs this project. The
// CPU sends no names of user types, so another type with the same members fits. The
// order of members is not compared, nor are members that only the CPU has: a read
// uses the numbers that this CPU gave. And bind knows the CPU only as Browse found
// it. Session.Read looks again after each read, and gives plus.ErrStale when that
// has changed: then browse and bind again. Both together are a best-effort
// consistency check and no atomic guarantee.
func bind(p *project.Project, program *plus.Program, names ...string) ([]*plus.Variable, error) {
	variables, errs := make([]*plus.Variable, len(names)), make([]error, len(names))
	for i, name := range names {
		v, err := fit(p, program, name)
		if err != nil {
			errs[i] = fmt.Errorf("%q: %w", name, err)
		}
		variables[i] = v
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return variables, nil
}

func fit(p *project.Project, program *plus.Program, name string) (*plus.Variable, error) {
	block, path, other := find(name, p.Blocks, func(b project.DataBlock) string { return b.Name })
	if block == nil {
		return nil, missing(errNotCompared, "project has", "data block", name, other)
	}
	found, _, other := find(name, program.Blocks, func(b plus.Block) string {
		if b.Class != plus.ClassDataBlock {
			return ""
		}
		return b.Name
	})
	declared := block.Members
	switch {
	case isProtected(block):
		return nil, fmt.Errorf("%w: the data block has know-how protection, so the export can lack members", errNotCompared)
	case block.Of != nil && (block.Of.Kind != project.KindUser || len(block.Of.Dimensions) > 0):
		return nil, fmt.Errorf("%w: the data block is one of a function block, of a type of the system or of an array", errNotCompared)
	case block.Of != nil:
		declared = membersOf(p, *block.Of)
	}
	switch {
	case found == nil:
		return nil, missing(plus.ErrName, "CPU lists", "data block", name, other)
	case found.Err != nil:
		return nil, found.Err
	case block.Number != 0 && int64(block.Number) != int64(found.Number):
		return nil, fmt.Errorf("%w: the data block is DB%d in the project and DB%d in the CPU", errDiffers, block.Number, found.Number)
	}
	for in := found.Type; path != ""; {
		path = strings.TrimPrefix(path, ".")
		m, rest, other := find(path, declared, func(m project.Member) string { return m.Name })
		if m == nil {
			return nil, missing(errNotCompared, "project has", "member", path, other)
		}
		var members []plus.Member
		if in != nil {
			members = in.Members
		}
		c, _, other := find(path, members, func(m plus.Member) string { return m.Name })
		if c == nil {
			return nil, missing(plus.ErrName, "CPU lists", "member", path, other)
		}
		if c.Err != nil {
			return nil, fmt.Errorf("member %q: %w", c.Name, c.Err)
		}
		want, err := declaration(m.Type)
		if err != nil {
			return nil, fmt.Errorf("member %q: %w", m.Name, err)
		}
		if got := description(c); got != want {
			return nil, fmt.Errorf("%w: member %q is %s in the project and %s in the CPU", errDiffers, m.Name, want, got)
		}
		// The limits are the same on both sides, so Variable can check the index.
		if strings.HasPrefix(rest, "[") {
			_, rest, _ = strings.Cut(rest, "]")
		}
		path, declared, in = rest, membersOf(p, m.Type), c.Struct
	}
	return program.Variable(name)
}

// find returns the one of all whose name path begins with, and what of path is behind
// it. When there is none, other is a name that differs in capitals only: STEP 7 takes
// the two for the same, and module plus does not.
func find[T any](path string, all []T, nameOf func(T) string) (found *T, rest, other string) {
	for i := range all {
		name := nameOf(all[i])
		if rest, ok := cutName(path, name); ok {
			return &all[i], rest, ""
		}
		if _, ok := cutName(strings.ToLower(path), strings.ToLower(name)); ok {
			other = name
		}
	}
	return nil, "", other
}

// cutName returns what is behind name at the start of path. It takes a path apart as
// Program.Variable does, so both mean the same member.
func cutName(path, name string) (rest string, ok bool) {
	if strings.Contains(name, `"`) {
		return "", false
	}
	rest, ok = strings.CutPrefix(path, `"`+name+`"`)
	if !ok && !strings.ContainsAny(name, ".[") {
		rest, ok = strings.CutPrefix(path, name)
	}
	return rest, ok && (rest == "" || rest[0] == '.' || rest[0] == '[')
}

func missing(kind error, sideHas, what, path, other string) error {
	if other != "" {
		return fmt.Errorf("%w: the %s the %s %q with these capitals, and not as in %q", kind, sideHas, what, other, path)
	}
	return fmt.Errorf("%w: the %s no %s for %q", kind, sideHas, what, path)
}

// isProtected reports whether the export says that the block has know-how protection.
// Any value but false counts.
func isProtected(b *project.DataBlock) bool {
	return slices.Contains(b.Keywords, "KNOW_HOW_PROTECT") || slices.ContainsFunc(b.Attributes, func(a project.Attribute) bool {
		return strings.EqualFold(a.Name, "IsKnowHowProtected") && !strings.EqualFold(a.Value, "false")
	})
}

func membersOf(p *project.Project, t project.Type) []project.Member {
	if t.Kind == project.KindUser {
		return p.Type(t.Name).Members // Read has found it, or the kind is another
	}
	return t.Members
}

// declaration writes a type of the project as description does one of the CPU.
func declaration(t project.Type) (string, error) {
	switch {
	case t.Kind == project.KindMissing:
		return "", fmt.Errorf("%w: the export lacks the type %q", errNotCompared, t.Name)
	case t.Of != "":
		return "", fmt.Errorf("%w: nothing shows how a CPU describes the named value type %q", errNotCompared, t.Name)
	case t.LengthText != "":
		return "", fmt.Errorf("%w: the length %q is not known", errNotCompared, t.LengthText)
	case t.Kind == project.KindStruct, t.Kind == project.KindUser: // the CPU does not tell them apart
		t.Name = "Struct"
	}
	var limits []string
	for _, d := range t.Dimensions {
		if d.Text != "" {
			return "", fmt.Errorf("%w: the limits [%s] are not known", errNotCompared, d.Text)
		}
		limits = append(limits, fmt.Sprintf("%d..%d", d.Low, d.High))
	}
	return typeText(t.Name, t.Length, limits), nil
}

func description(m *plus.Member) string {
	var limits []string
	for _, d := range m.Dimensions {
		limits = append(limits, fmt.Sprintf("%d..%d", d.Lower, int64(d.Lower)+int64(d.Count)-1))
	}
	return typeText(m.DataType.String(), int(m.Length), limits)
}

// typeText is for example Array[1..2, 0..4] of String[8].
func typeText(name string, length int, limits []string) string {
	if length != 0 {
		name += fmt.Sprintf("[%d]", length)
	}
	if limits != nil {
		name = "Array[" + strings.Join(limits, ", ") + "] of " + name
	}
	return name
}
