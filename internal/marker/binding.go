// SPDX-License-Identifier: MIT

package marker

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"

	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/project"
)

const (
	// BindingName is the name of the member that has the marker of ADR 0006. Its type is
	// Type. It is not Name, so that none of the two is taken for the other one.
	BindingName = "BindingMarker"
	// BindingFormat is its first word: "S7P" and the version.
	BindingFormat uint32 = 0x53375001

	namesFormat = "s7plus-names/1"
)

// Binding returns the marker for the digest of the names and types of a data block
// (Names.Of) and that of the policy.
func Binding(names, policy string) [Words]uint32 {
	sum := sha256.Sum256([]byte("s7plus-marker/1\n" + names + "\n" + policy))
	m := [Words]uint32{BindingFormat}
	for i := range m[1:] {
		m[i+1] = binary.BigEndian.Uint32(sum[4*i:])
	}
	return m
}

// FindBinding returns the member of a data block that has the marker of ADR 0006, or nil.
func FindBinding(b *project.DataBlock) *project.Member {
	i := slices.IndexFunc(b.Members, func(m project.Member) bool { return m.Name == BindingName })
	if i < 0 || b.Members[i].Type.Of != "" || plctype.Text(b.Members[i].Type) != Type {
		return nil
	}
	return &b.Members[i]
}

// Reserved returns the direct members of a data block that are there for a marker of
// either kind, whatever their types are.
func Reserved(b *project.DataBlock) (ms []*project.Member) {
	for i := range b.Members {
		if name := Fold(b.Members[i].Name); name == Fold(Name) || name == Fold(BindingName) {
			ms = append(ms, &b.Members[i])
		}
	}
	return ms
}

// Names works out the digests of what data blocks are made of: names and types, without
// offsets and start values. The documentation of package permit has the exact text.
type Names struct {
	p     *project.Project
	types map[*project.UserType]string // the digest of each
}

// NewNames returns the digests of a project. It is for one goroutine.
func NewNames(p *project.Project) *Names {
	return &Names{p: p, types: map[*project.UserType]string{}}
}

// Of returns the digest for a data block. What Refuses refuses has no useful one.
func (n *Names) Of(b *project.DataBlock) string {
	text := fmt.Appendf(nil, "%s\nblock %s %d %s\n", namesFormat, Counted(b.Name), b.Number, b.Access)
	return hexSum(append(text, n.members(b.Members)...))
}

// members returns a line for each member. What is in a structure or a type is there with
// its digest: written out, types that use each other many times would have no end.
func (n *Names) members(ms []project.Member) (text []byte) {
	for i := range ms {
		t := &ms[i].Type
		text = fmt.Appendf(text, "member %s %d", Counted(ms[i].Name), len(t.Dimensions))
		for _, d := range t.Dimensions {
			text = fmt.Appendf(text, " %d..%d", d.Low, d.High)
		}
		switch {
		case t.Kind == project.KindUser:
			text = fmt.Appendf(text, " struct %s\n", n.ofType(n.p.Type(t.Name)))
		case t.Kind == project.KindStruct:
			text = fmt.Appendf(text, " struct %s\n", hexSum(n.members(t.Members)))
		case t.Of != "":
			text = fmt.Appendf(text, " named %s %s\n", Counted(t.Name), Counted(t.Of))
		case t.Length > 0:
			text = fmt.Appendf(text, " text %s %d\n", Counted(t.Name), t.Length)
		default:
			text = fmt.Appendf(text, " %s %s\n", t.Kind, Counted(t.Name))
		}
	}
	return text
}

func (n *Names) ofType(u *project.UserType) string {
	s, ok := n.types[u]
	if !ok { // project.Read takes no type that contains itself
		s = hexSum(n.members(u.Members))
		n.types[u] = s
	}
	return s
}

// Counted writes a text so that nothing in it can be taken for what follows: the number
// of its octets, a colon, and the octets.
func Counted(s string) string { return strconv.Itoa(len(s)) + ":" + s }
