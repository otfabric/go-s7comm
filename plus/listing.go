// SPDX-License-Identifier: MIT

package plus

import (
	"errors"
	"fmt"
)

// Listing says how much of what the CPU listed is in a Program. It says nothing about
// what the CPU did not list: that there is no such thing, or that it is hidden, cannot
// be told apart. It says nothing about access either.
type Listing string

const (
	// ListingEmpty: the CPU gave its list, and nothing is in it. That is "the CPU
	// listed none", and not "there are none".
	ListingEmpty Listing = "the CPU listed none"
	// ListingPartial: the CPU refused a part of what it listed, or this package did
	// not understand a part. The error beside it has each part with its reason.
	ListingPartial Listing = "the CPU listed more than is known"
	// ListingFull: all that the CPU listed is there and understood.
	ListingFull Listing = "all that the CPU listed"
)

// ListedBlocks says how much of the blocks that the CPU listed is in p. The error is
// nil unless there is a ListingPartial. It then has every part that is missing or not
// understood: a block, or a member of a data block. The Err of these has the same
// reason, and errors.Is and errors.As find each of them. The text of the error names
// the first 100 parts.
//
// This package does not ask for the interface of code, so that is no missing part.
func (p *Program) ListedBlocks() (Listing, error) {
	w := partWalker{seen: map[*Type]bool{}}
	for _, b := range p.Blocks {
		w.part(fmt.Sprintf("%s %.*q", b.Class, maxPartName, b.Name), b.Type, b.Err)
	}
	return w.listing(len(p.Blocks) > 0)
}

// ListedTags is ListedBlocks for the tags of the areas. A part is an area here, or a
// tag, or a member of one.
func (p *Program) ListedTags() (Listing, error) {
	w := partWalker{seen: map[*Type]bool{}}
	found := false
	for _, a := range p.Areas {
		w.part(a.Name, a.Type, a.Err)
		found = found || a.Type != nil && len(a.Type.Members) > 0
	}
	return w.listing(found)
}

// partWalker collects what is missing or not understood. A type that several members
// have is walked once, so its parts have the name of the first one.
type partWalker struct {
	seen map[*Type]bool
	errs []error
}

// maxNamedParts and maxPartName keep the error small, whatever a CPU sends.
const (
	maxNamedParts = 100
	maxPartName   = 200
)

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

func (w *partWalker) part(name string, t *Type, err error) {
	if err != nil {
		if len(w.errs) < maxNamedParts {
			err = fmt.Errorf("%s: %w", name, err)
		}
		w.errs = append(w.errs, err)
	}
	if t == nil || w.seen[t] {
		return
	}
	w.seen[t] = true
	for _, m := range t.Members {
		if m.Err != nil || m.Struct != nil && !w.seen[m.Struct] {
			w.part(fmt.Sprintf("%s, member %.*q", name, maxPartName, m.Name), m.Struct, m.Err)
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
