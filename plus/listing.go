// SPDX-License-Identifier: MIT

package plus

import (
	"errors"
	"fmt"
	"strings"
)

// Listing says how much is known of what Browse asked for: the blocks that the CPU
// listed, or the tags of the areas. It says nothing about what the CPU did not list:
// that there is no such thing, or that it is hidden, cannot be told apart. It says
// nothing about access either.
type Listing string

const (
	// ListingEmpty: the CPU answered, and nothing is in it. That is "the CPU listed
	// none", and not "there are none".
	ListingEmpty Listing = "the CPU listed none"
	// ListingPartial: the CPU refused a part of what Browse asked for, or this package
	// did not understand a part. The error beside it has each part with its reason.
	// Whether there is anything in such a part is not known.
	ListingPartial Listing = "not all that was asked for is known"
	// ListingFull: all that the CPU listed is there and understood.
	ListingFull Listing = "all that the CPU listed"
)

// ListedBlocks says how much of the blocks that the CPU listed is known. The error is
// nil unless there is a ListingPartial. It then has every part that is missing or not
// understood: a block, or a member of a data block. The Err of these has the same
// reason, and errors.Is and errors.As find each of them. The text of the error names
// the first 100 parts, and cuts long names. When several blocks or members have the
// same type, the parts of that type are in it once, with the name of the first.
//
// This package does not ask for the interface of code, so that is no missing part. Nor
// is the type of a technology object that is no data block: it has none here, and
// counts as listed.
func (p *Program) ListedBlocks() (Listing, error) {
	w := partWalker{seen: map[*Type]bool{}}
	for _, b := range p.Blocks {
		w.part(partName{block: true, class: b.Class, name: b.Name}, b.Type, b.Err)
	}
	return w.listing(len(p.Blocks) > 0)
}

// ListedTags is ListedBlocks for the tags of the areas. A part is an area here, or a
// tag, or a member of one. Browse asks for the same areas of every CPU, so an area that
// was refused may have no tags, or not be there.
func (p *Program) ListedTags() (Listing, error) {
	w := partWalker{seen: map[*Type]bool{}}
	found := false
	for _, a := range p.Areas {
		w.part(partName{name: a.Name}, a.Type, a.Err)
		found = found || a.Type != nil && len(a.Type.Members) > 0
	}
	return w.listing(found)
}

// maxNamedParts and maxPartName keep the error small, whatever a CPU sends.
const (
	maxNamedParts = 100
	maxPartName   = 400 // octets of the whole name of a part
)

// partName is the name of a part, not yet written: most of them are not needed.
type partName struct {
	in    *partName // of a member; nil for a block and an area
	block bool
	class Class // of a block
	name  string
}

func (n *partName) String() string {
	text := n.name // of an area: this package gives it
	switch {
	case n.in != nil:
		text = fmt.Sprintf("%s, member %.*q", n.in, maxPartName, n.name)
	case n.block:
		text = fmt.Sprintf("%s %.*q", n.class, maxPartName, n.name)
	}
	if len(text) > maxPartName {
		text = strings.ToValidUTF8(text[:maxPartName], "") + "..."
	}
	return text
}

// partsError has every part, and names the first ones only in its text.
type partsError []error

func (e partsError) Error() string {
	text := errors.Join(e[:min(len(e), maxNamedParts)]...).Error()
	if more := len(e) - maxNamedParts; more > 0 {
		text += fmt.Sprintf("\nand %d more", more)
	}
	return text
}

func (e partsError) Unwrap() []error { return e }

// partWalker collects what is missing or not understood. It walks a type once.
type partWalker struct {
	seen map[*Type]bool
	errs []error
}

func (w *partWalker) part(name partName, t *Type, err error) {
	if err != nil {
		if len(w.errs) < maxNamedParts {
			err = fmt.Errorf("%s: %w", &name, err)
		}
		w.errs = append(w.errs, err)
	}
	if t == nil || w.seen[t] {
		return
	}
	w.seen[t] = true
	for _, m := range t.Members {
		if m.Err != nil || m.Struct != nil && !w.seen[m.Struct] {
			w.part(partName{in: &name, name: m.Name}, m.Struct, m.Err)
		}
	}
}

func (w *partWalker) listing(found bool) (Listing, error) {
	switch {
	case len(w.errs) > 0:
		return ListingPartial, partsError(w.errs)
	case found:
		return ListingFull, nil
	}
	return ListingEmpty, nil
}
