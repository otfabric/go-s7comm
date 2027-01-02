// SPDX-License-Identifier: MIT

package project

import "strconv"

// An XML file lists the members of a type again where the type is used, for their start
// values. The type is read from its own file. When the two do not agree, one of the files is
// older than the other, and it is not known which restrictions hold.

// uses compares what the uses of types list with the types.
func (r *reader) uses() error {
	for i := range r.p.Types {
		r.in = r.p.Types[i].Name
		if err := r.usesIn(r.p.Types[i].Members); err != nil {
			return err
		}
	}
	for i := range r.p.Blocks {
		r.in = r.p.Blocks[i].Name
		if err := r.usesIn(r.p.Blocks[i].Members); err != nil {
			return err
		}
	}
	return nil
}

func (r *reader) usesIn(ms []Member) error {
	for i := range ms {
		m := &ms[i]
		r.at = append(r.at, m.Name)
		if err := r.usesIn(m.Type.Members); err != nil {
			return err
		}
		if listed := m.Type.listed; listed != nil {
			m.Type.listed = nil
			if err := r.use(m, listed); err != nil {
				return err
			}
			if err := r.usesIn(listed); err != nil { // types in it
				return err
			}
		}
		r.at = r.at[:len(r.at)-1]
	}
	return nil
}

// use compares what the type of a member is said to have with the type. What no source
// defines, and a type of the controller, is among the issues already.
func (r *reader) use(m *Member, listed []Member) error {
	if m.Type.Kind == KindElementary || m.Type.Kind == KindStruct || r.p.NamedType(m.Type.Name) != nil {
		return r.issue(m.Pos, ReasonLeftOut, "Sections, which only a PLC data type has")
	}
	u := r.p.Type(m.Type.Name)
	if u == nil {
		return nil
	}
	if other := r.differs(u.Members, listed); other != "" {
		return r.issue(m.Pos, ReasonOtherType, cut(u.Name)+" has other members where it is used, from "+strconv.Quote(cut(other))+" on")
	}
	return nil
}

// differs returns the name of the first member that is not the same in a type and where it
// is used, or "". The types in of are resolved, and those in listed are as written.
func (r *reader) differs(of, listed []Member) string {
	for i := range max(len(of), len(listed)) {
		switch {
		case i >= len(listed):
			return of[i].Name
		case i >= len(of) || of[i].Name != listed[i].Name || !r.sameType(&of[i].Type, &listed[i].Type):
			return listed[i].Name
		}
	}
	return ""
}

func (r *reader) sameType(of, listed *Type) bool {
	if len(of.Dimensions) != len(listed.Dimensions) || (of.Kind == KindStruct) != (listed.Kind == KindStruct) || fold(of.Name) != fold(listed.Name) {
		return false
	}
	for i, d := range listed.Dimensions {
		if d != of.Dimensions[i] && r.p.limits(d) != of.Dimensions[i] {
			return false
		}
	}
	length, text := listed.Length, listed.LengthText
	if n, ok := r.p.number(text); ok && of.LengthText == "" {
		length, text = n, ""
	}
	return length == of.Length && text == of.LengthText && r.differs(of.Members, listed.Members) == ""
}
