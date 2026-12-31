// SPDX-License-Identifier: MIT

package gen

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/otfabric/go-s7comm/project"
)

// policyFormat is in every digest of a policy: another way to work it out needs another
// name.
const policyFormat = "s7-write-policy/1"

// policy works out what a project says about who may write.
type policy struct {
	p      *project.Project
	issues map[string][]project.Issue   // by the folded name of the data block or type
	types  map[*project.UserType]string // the digest of each, "" for one without a restriction
}

func newPolicy(p *project.Project) *policy {
	w := &policy{p: p, issues: map[string][]project.Issue{}, types: map[*project.UserType]string{}}
	for _, i := range p.Issues {
		if i.In != "" || ofFile(i) {
			w.issues[fold(i.In)] = append(w.issues[fold(i.In)], i)
		}
	}
	return w
}

// of returns the digest of what the project says about who may write to a data
// block: all that Generate refuses a value for, except its place and its type. So it
// changes when a restriction comes, goes, or moves to another member, also in a type,
// and it does not change with what the defaults say in words.
//
// The layout does not have any of this. Without it a program that was built before a
// restriction came would find its marker, and write.
func (w *policy) of(b *project.DataBlock) string {
	text := fmt.Appendf(nil, "%s\n%s%s", policyFormat, w.own(b.Name, b.Attributes, b.Keywords), w.own("", nil, nil))
	for _, a := range b.Attributes {
		if a.Name == language {
			text = fmt.Appendf(text, "%s %q\n", language, a.Value)
		}
	}
	if b.Of != nil {
		text = append(text, w.members([]project.Member{{Type: *b.Of}})...)
	}
	return hexSum(append(text, w.members(b.Members)...))
}

// own returns the restrictions of a data block or a type itself, with what the project
// did not understand in it: that can be one.
func (w *policy) own(name string, as []project.Attribute, keywords []string) (text []byte) {
	text = restrictionsOf(as, keywords)
	for _, i := range w.issues[fold(name)] {
		text = fmt.Appendf(text, "issue %q %q %q\n", i.Member, i.Reason, i.Text)
	}
	return text
}

// members returns a line for each member with a restriction on it or in it.
func (w *policy) members(ms []project.Member) (text []byte) {
	for i := range ms {
		m := &ms[i]
		own := restrictionsOf(m.Attributes, nil)
		in := ""
		if m.Type.Kind == project.KindUser {
			in = w.ofType(w.p.Type(m.Type.Name))
		} else if n := w.p.NamedType(m.Type.Name); m.Type.Of != "" && n != nil {
			if text := w.own(n.Name, n.Attributes, nil); len(text) > 0 {
				in = hexSum(text)
			}
		} else if inner := w.members(m.Type.Members); len(inner) > 0 {
			in = hexSum(inner)
		}
		if len(own) > 0 || in != "" {
			text = fmt.Appendf(text, "member %q %q %s\n", m.Name, own, in)
		}
	}
	return text
}

// ofType returns the digest of a type. Its name is not in it: a type that is named
// anew restricts the same.
func (w *policy) ofType(u *project.UserType) string {
	if s, ok := w.types[u]; ok {
		return s
	}
	w.types[u] = "in itself" // no layout has such a type
	s := ""
	if text := append(w.own(u.Name, u.Attributes, u.Keywords), w.members(u.Members)...); len(text) > 0 {
		s = hexSum(text)
	}
	w.types[u] = s
	return s
}

// restrictionsOf returns every restriction among attributes and keywords, in an order
// that does not depend on the source.
func restrictionsOf(as []project.Attribute, keywords []string) (text []byte) {
	var lines []string
	for _, a := range as {
		if free, ok := restrictions[fold(a.Name)]; ok && fold(a.Value) != free {
			lines = append(lines, fmt.Sprintf("%s %q\n", fold(a.Name), fold(a.Value)))
		}
	}
	for _, k := range keywords {
		if restricting[k] {
			lines = append(lines, k+"\n")
		}
	}
	slices.Sort(lines)
	for _, l := range slices.Compact(lines) {
		text = append(text, l...)
	}
	return text
}

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
